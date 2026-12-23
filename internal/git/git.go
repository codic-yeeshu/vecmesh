package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

const MaxFileBytes = 512 * 1024

var ErrCommitNotFound = errors.New("commit not found in repository")

type Target struct {
	Ref string // e.g. origin/main or main
	SHA string
}

type FileChange struct {
	Status  string // A, M, D, R, C, T
	Path    string
	OldPath string // set on R/C
}

type CommitInfo struct {
	SHA         string
	ParentSHA   string
	Author      string
	CommittedAt string
	Title       string
}

// ResolveTarget optionally fetches origin/<branch> without touching the working tree,
// then resolves origin/<branch> (or local <branch> if no origin remote exists).
func ResolveTarget(ctx context.Context, repoPath, branch string, fetch bool) (Target, error) {
	if branch == "" {
		branch = "main"
	}
	hasOrigin := refExists(ctx, repoPath, "refs/remotes/origin/"+branch) || hasRemote(ctx, repoPath, "origin")

	if fetch && hasOrigin {
		if _, err := runGit(ctx, repoPath, "fetch", "--quiet", "origin", branch); err != nil {
			return Target{}, fmt.Errorf("git fetch origin %s: %w", branch, err)
		}
	}

	candidates := []struct {
		label string
		ref   string
	}{
		{"origin/" + branch, "refs/remotes/origin/" + branch},
		{branch, "refs/heads/" + branch},
	}
	for _, c := range candidates {
		if sha, err := revParse(ctx, repoPath, c.ref); err == nil {
			return Target{Ref: c.label, SHA: sha}, nil
		}
	}
	return Target{}, fmt.Errorf("branch %q not found on origin or locally in %s", branch, repoPath)
}

func CommitExists(ctx context.Context, repoPath, sha string) bool {
	if sha == "" {
		return false
	}
	_, err := runGit(ctx, repoPath, "cat-file", "-e", sha+"^{commit}")
	return err == nil
}

// ListFiles returns all regular file paths at commit sha (excluding submodules/symlinks).
func ListFiles(ctx context.Context, repoPath, sha string) ([]string, error) {
	out, err := runGit(ctx, repoPath, "ls-tree", "-r", "-z", "--full-tree", sha)
	if err != nil {
		return nil, fmt.Errorf("git ls-tree %s: %w", sha, err)
	}
	var files []string
	for _, entry := range bytes.Split(out, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		tab := bytes.IndexByte(entry, '\t')
		if tab < 0 {
			continue
		}
		meta := string(entry[:tab])
		path := string(entry[tab+1:])
		// Format: "<mode> <type> <object>" — keep only regular files (100644, 100755).
		fields := strings.Fields(meta)
		if len(fields) < 2 || fields[1] != "blob" || (fields[0] != "100644" && fields[0] != "100755") {
			continue
		}
		files = append(files, path)
	}
	return files, nil
}

// DiffFiles returns changed, added, deleted, and renamed files between two commits.
func DiffFiles(ctx context.Context, repoPath, fromSHA, toSHA string) ([]FileChange, error) {
	if !CommitExists(ctx, repoPath, fromSHA) {
		return nil, ErrCommitNotFound
	}
	out, err := runGit(ctx, repoPath, "diff", "--name-status", "-z", "-M", fromSHA+".."+toSHA)
	if err != nil {
		return nil, fmt.Errorf("git diff %s..%s: %w", fromSHA, toSHA, err)
	}
	parts := bytes.Split(out, []byte{0})
	var changes []FileChange
	for i := 0; i < len(parts); {
		tok := string(parts[i])
		if tok == "" {
			i++
			continue
		}
		code := tok[:1]
		switch code {
		case "R", "C":
			if i+2 >= len(parts) {
				return changes, nil
			}
			changes = append(changes, FileChange{
				Status:  code,
				OldPath: string(parts[i+1]),
				Path:    string(parts[i+2]),
			})
			i += 3
		default:
			if i+1 >= len(parts) {
				return changes, nil
			}
			changes = append(changes, FileChange{
				Status: code,
				Path:   string(parts[i+1]),
			})
			i += 2
		}
	}
	return changes, nil
}

// ReadBlob reads a single file blob from sha without touching the working tree.
func ReadBlob(ctx context.Context, repoPath, sha, path string) ([]byte, error) {
	out, err := runGit(ctx, repoPath, "show", sha+":"+path)
	if err != nil {
		return nil, fmt.Errorf("git show %s:%s: %w", sha, path, err)
	}
	return out, nil
}

// StreamBlobs streams blobs at commit sha via a single `git cat-file --batch` process,
// skipping files over maxBytes or containing NUL bytes (binary).
func StreamBlobs(ctx context.Context, repoPath, sha string, paths []string, maxBytes int, fn func(path string, content []byte) error) error {
	if len(paths) == 0 {
		return nil
	}
	if maxBytes <= 0 {
		maxBytes = MaxFileBytes
	}

	cmd := exec.CommandContext(ctx, "git", "-C", repoPath, "cat-file", "--batch")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("cat-file stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("cat-file stdout: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start git cat-file: %w", err)
	}

	writeErrCh := make(chan error, 1)
	go func() {
		bw := bufio.NewWriter(stdin)
		var werr error
		for _, p := range paths {
			if _, werr = bw.WriteString(sha + ":" + p + "\n"); werr != nil {
				break
			}
		}
		if werr == nil {
			werr = bw.Flush()
		}
		stdin.Close()
		writeErrCh <- werr
	}()

	br := bufio.NewReaderSize(stdout, 64*1024)
	var cbErr error
	for _, p := range paths {
		header, err := br.ReadString('\n')
		if err != nil {
			cbErr = fmt.Errorf("read cat-file header for %s: %w", p, err)
			break
		}
		header = strings.TrimSuffix(header, "\n")
		if strings.HasSuffix(header, " missing") {
			continue
		}
		fields := strings.Fields(header)
		if len(fields) < 3 {
			cbErr = fmt.Errorf("unexpected cat-file header %q for %s", header, p)
			break
		}
		objType := fields[1]
		size, err := strconv.Atoi(fields[2])
		if err != nil || size < 0 {
			cbErr = fmt.Errorf("invalid cat-file size %q for %s", fields[2], p)
			break
		}

		if objType != "blob" || size > maxBytes {
			if _, err := io.CopyN(io.Discard, br, int64(size)+1); err != nil {
				cbErr = fmt.Errorf("discard oversized blob %s: %w", p, err)
				break
			}
			continue
		}

		buf := make([]byte, size)
		if _, err := io.ReadFull(br, buf); err != nil {
			cbErr = fmt.Errorf("read blob %s: %w", p, err)
			break
		}
		// Consume trailing newline added by cat-file --batch.
		if _, err := br.ReadByte(); err != nil {
			cbErr = fmt.Errorf("read blob delimiter %s: %w", p, err)
			break
		}
		if isBinary(buf) {
			continue
		}
		if err := fn(p, buf); err != nil {
			cbErr = err
			break
		}
	}

	// Drain or terminate child cleanly if callback stopped early.
	if cbErr != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	<-writeErrCh

	if cbErr != nil {
		return cbErr
	}
	if waitErr != nil {
		return fmt.Errorf("git cat-file --batch: %w (%s)", waitErr, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// LocalDrift returns file paths differing between the user's working tree and indexedSHA.
func LocalDrift(ctx context.Context, repoPath, indexedSHA string) ([]string, error) {
	if indexedSHA == "" {
		return nil, nil
	}
	out, err := runGit(ctx, repoPath, "diff", "--name-only", indexedSHA)
	if err != nil {
		return nil, fmt.Errorf("git diff --name-only %s: %w", indexedSHA, err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var files []string
	for _, l := range lines {
		if l = strings.TrimSpace(l); l != "" {
			files = append(files, l)
		}
	}
	return files, nil
}

// FirstParentCommits returns commits in chronological (oldest-first) order along the first-parent
// chain. If fromSHA is empty, returns up to limit recent commits ending at toSHA.
func FirstParentCommits(ctx context.Context, repoPath, fromSHA, toSHA string, limit int) ([]CommitInfo, error) {
	revRange := toSHA
	if fromSHA != "" {
		if !CommitExists(ctx, repoPath, fromSHA) {
			return nil, ErrCommitNotFound
		}
		revRange = fromSHA + ".." + toSHA
	}
	args := []string{"log", "--first-parent", "--reverse", "--format=%H%x1f%P%x1f%an%x1f%cI%x1f%s%x1e"}
	if limit > 0 && fromSHA == "" {
		// Combine -n <limit> on newest commits, then reverse in Go so we get the last N oldest-first.
		args = []string{"log", "--first-parent", "-n", strconv.Itoa(limit), "--format=%H%x1f%P%x1f%an%x1f%cI%x1f%s%x1e", revRange}
	} else {
		args = append(args, revRange)
	}

	out, err := runGit(ctx, repoPath, args...)
	if err != nil {
		return nil, fmt.Errorf("git log %s: %w", revRange, err)
	}
	var commits []CommitInfo
	for _, rec := range bytes.Split(out, []byte{0x1e}) {
		rec = bytes.TrimSpace(rec)
		if len(rec) == 0 {
			continue
		}
		parts := strings.Split(string(rec), "\x1f")
		if len(parts) < 5 {
			continue
		}
		parent := ""
		if parents := strings.Fields(parts[1]); len(parents) > 0 {
			parent = parents[0]
		}
		commits = append(commits, CommitInfo{
			SHA:         parts[0],
			ParentSHA:   parent,
			Author:      parts[2],
			CommittedAt: parts[3],
			Title:       parts[4],
		})
	}
	// If we queried newest-first with -n, reverse into oldest-first chronological order.
	if limit > 0 && fromSHA == "" {
		for i, j := 0, len(commits)-1; i < j; i, j = i+1, j-1 {
			commits[i], commits[j] = commits[j], commits[i]
		}
	}
	return commits, nil
}

// CommitDiffSummary returns the changed file list and a bounded diff patch for a commit.
func CommitDiffSummary(ctx context.Context, repoPath, sha string, maxBytes int) ([]string, string, error) {
	if maxBytes <= 0 {
		maxBytes = 12 * 1024
	}
	filesOut, err := runGit(ctx, repoPath, "diff-tree", "--no-commit-id", "--name-only", "-r", "--root", sha)
	if err != nil {
		return nil, "", fmt.Errorf("git diff-tree %s: %w", sha, err)
	}
	var files []string
	for _, line := range strings.Split(strings.TrimSpace(string(filesOut)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			files = append(files, line)
		}
	}

	patchOut, err := runGit(ctx, repoPath, "show", "--stat", "--patch", "--format=", sha)
	if err != nil {
		return files, "", fmt.Errorf("git show %s: %w", sha, err)
	}
	if len(patchOut) > maxBytes {
		patchOut = append(patchOut[:maxBytes], []byte("\n... [diff truncated]")...)
	}
	return files, string(patchOut), nil
}

func isBinary(data []byte) bool {
	n := len(data)
	if n > 8192 {
		n = 8192
	}
	return bytes.IndexByte(data[:n], 0) >= 0
}

func hasRemote(ctx context.Context, repoPath, name string) bool {
	out, err := runGit(ctx, repoPath, "remote")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == name {
			return true
		}
	}
	return false
}

func refExists(ctx context.Context, repoPath, ref string) bool {
	_, err := runGit(ctx, repoPath, "show-ref", "--verify", "--quiet", ref)
	return err == nil
}

func revParse(ctx context.Context, repoPath, ref string) (string, error) {
	out, err := runGit(ctx, repoPath, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func runGit(ctx context.Context, repoPath string, args ...string) ([]byte, error) {
	fullArgs := append([]string{"-C", repoPath}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}
