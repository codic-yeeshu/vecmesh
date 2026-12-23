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
	if strings.HasPrefix(branch, "-") || strings.ContainsAny(branch, "\x00\n\r") {
		return Target{}, fmt.Errorf("invalid branch name %q", branch)
	}
	hasOrigin := refExists(ctx, repoPath, "refs/remotes/origin/"+branch) || hasRemote(ctx, repoPath, "origin")

	if fetch && hasOrigin {
		if _, err := runGit(ctx, repoPath, "fetch", "--quiet", "origin", "--", branch); err != nil {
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
	if !IsValidSHA(sha) {
		return false
	}
	_, err := runGit(ctx, repoPath, "cat-file", "-e", sha+"^{commit}")
	return err == nil
}

// ListFiles returns all regular file paths at commit sha (excluding submodules/symlinks).
func ListFiles(ctx context.Context, repoPath, sha string) ([]string, error) {
	if !IsValidSHA(sha) {
		return nil, fmt.Errorf("invalid commit SHA %q", sha)
	}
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
	if !IsValidSHA(fromSHA) || !IsValidSHA(toSHA) {
		return nil, fmt.Errorf("invalid commit SHA range %q..%q", fromSHA, toSHA)
	}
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

// ReadBlob reads a single file blob from sha without touching the working tree,
// streaming with a hard MaxFileBytes cap to prevent memory exhaustion.
func ReadBlob(ctx context.Context, repoPath, sha, path string) ([]byte, error) {
	if !IsValidSHA(sha) {
		return nil, fmt.Errorf("invalid commit SHA %q", sha)
	}
	if path == "" || strings.ContainsAny(path, "\x00\r\n") {
		return nil, fmt.Errorf("invalid blob path %q", path)
	}
	cmd := exec.CommandContext(ctx, "git", "-C", repoPath, "show", sha+":"+path)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("git show stdout pipe: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start git show %s:%s: %w", sha, path, err)
	}
	out, readErr := io.ReadAll(io.LimitReader(stdout, int64(MaxFileBytes)+1))
	truncated := len(out) > MaxFileBytes
	if truncated {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, fmt.Errorf("read git show %s:%s: %w", sha, path, readErr)
	}
	if truncated {
		return nil, fmt.Errorf("blob %s exceeds %d bytes", path, MaxFileBytes)
	}
	if waitErr != nil {
		return nil, fmt.Errorf("git show %s:%s: %w (%s)", sha, path, waitErr, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// StreamBlobs streams blobs at commit sha via a single `git cat-file --batch` process,
// skipping files over maxBytes, containing control newlines (preventing batch stdin injection),
// or containing NUL bytes (binary).
func StreamBlobs(ctx context.Context, repoPath, sha string, paths []string, maxBytes int, fn func(path string, content []byte) error) error {
	if len(paths) == 0 {
		return nil
	}
	if !IsValidSHA(sha) {
		return fmt.Errorf("invalid commit SHA %q", sha)
	}
	if maxBytes <= 0 {
		maxBytes = MaxFileBytes
	}

	safePaths := make([]string, 0, len(paths))
	for _, p := range paths {
		if p == "" || strings.ContainsAny(p, "\x00\r\n") {
			continue
		}
		safePaths = append(safePaths, p)
	}
	if len(safePaths) == 0 {
		return nil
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
		for _, p := range safePaths {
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
	for _, p := range safePaths {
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
	if !IsValidSHA(indexedSHA) {
		return nil, fmt.Errorf("invalid commit SHA %q", indexedSHA)
	}
	out, err := runGit(ctx, repoPath, "diff", "--name-only", indexedSHA, "--")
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

// IsValidSHA checks that s is a 40-character hexadecimal git commit hash (blocks CLI option injection).
func IsValidSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// FirstParentCommits returns commits in chronological (oldest-first) order along the first-parent
// chain. If fromSHA is empty, returns up to limit recent commits ending at toSHA.
func FirstParentCommits(ctx context.Context, repoPath, fromSHA, toSHA string, limit int) ([]CommitInfo, error) {
	if !IsValidSHA(toSHA) {
		return nil, fmt.Errorf("invalid target commit SHA %q", toSHA)
	}
	revRange := toSHA
	if fromSHA != "" {
		if !IsValidSHA(fromSHA) || !CommitExists(ctx, repoPath, fromSHA) {
			return nil, ErrCommitNotFound
		}
		revRange = fromSHA + ".." + toSHA
	}
	// Use NUL (%x00) delimiters exclusively — git commit headers/messages cannot contain NUL bytes.
	const logFmt = "--format=%H%x00%P%x00%an%x00%cI%x00%s%x00"
	var args []string
	if limit > 0 && fromSHA == "" {
		args = []string{"log", "--first-parent", "-n", strconv.Itoa(limit), logFmt, revRange, "--"}
	} else {
		args = []string{"log", "--first-parent", "--reverse", logFmt, revRange, "--"}
	}

	out, err := runGit(ctx, repoPath, args...)
	if err != nil {
		return nil, fmt.Errorf("git log %s: %w", revRange, err)
	}
	fields := bytes.Split(out, []byte{0})
	var commits []CommitInfo
	for i := 0; i+4 < len(fields); i += 5 {
		sha := strings.TrimSpace(string(fields[i]))
		if !IsValidSHA(sha) {
			continue
		}
		parent := ""
		if parents := strings.Fields(string(fields[i+1])); len(parents) > 0 && IsValidSHA(parents[0]) {
			parent = parents[0]
		}
		commits = append(commits, CommitInfo{
			SHA:         sha,
			ParentSHA:   parent,
			Author:      strings.TrimSpace(string(fields[i+2])),
			CommittedAt: strings.TrimSpace(string(fields[i+3])),
			Title:       strings.TrimSpace(string(fields[i+4])),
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

// CommitDiffSummary returns non-secret changed files and a streaming-bounded diff patch for sha.
// Secret paths (IsSecretPath) and paths excluded by filter are never included in the diff patch.
func CommitDiffSummary(ctx context.Context, repoPath, sha string, filter *IgnoreFilter, maxBytes int) ([]string, string, error) {
	if !IsValidSHA(sha) {
		return nil, "", fmt.Errorf("invalid commit SHA %q", sha)
	}
	if maxBytes <= 0 {
		maxBytes = 12 * 1024
	}
	filesOut, err := runGit(ctx, repoPath, "diff-tree", "-z", "--no-commit-id", "--name-only", "-r", "--root", "-m", "--first-parent", sha)
	if err != nil {
		return nil, "", fmt.Errorf("git diff-tree %s: %w", sha, err)
	}
	const maxCommitDiffPaths = 200
	var allowed []string
	for _, entry := range bytes.Split(filesOut, []byte{0}) {
		p := string(entry)
		if p == "" || strings.ContainsAny(p, "\x00\r\n") || IsSecretPath(p) {
			continue
		}
		if filter != nil && filter.ShouldIgnore(p) {
			continue
		}
		allowed = append(allowed, p)
		if len(allowed) >= maxCommitDiffPaths {
			break
		}
	}
	if len(allowed) == 0 {
		return nil, "", nil
	}

	// --literal-pathspecs prevents filenames like "*" or ":(glob)**" from expanding onto excluded secret files.
	args := append([]string{"-C", repoPath, "--literal-pathspecs", "show", "-m", "--first-parent", "--stat", "--patch", "--format=", sha, "--"}, allowed...)
	cmd := exec.CommandContext(ctx, "git", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return allowed, "", fmt.Errorf("git show stdout pipe: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return allowed, "", fmt.Errorf("start git show %s: %w", sha, err)
	}

	patchOut, readErr := io.ReadAll(io.LimitReader(stdout, int64(maxBytes)+1))
	truncated := len(patchOut) > maxBytes
	if truncated {
		patchOut = patchOut[:maxBytes]
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return allowed, "", fmt.Errorf("read git show %s: %w", sha, readErr)
	}
	if waitErr != nil && !truncated {
		return allowed, "", fmt.Errorf("git show %s: %w (%s)", sha, waitErr, strings.TrimSpace(stderr.String()))
	}
	if truncated {
		patchOut = append(patchOut, []byte("\n... [diff truncated]")...)
	}
	return allowed, string(patchOut), nil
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
