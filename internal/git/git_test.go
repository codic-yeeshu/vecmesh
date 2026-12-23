package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

func TestNonInvasiveFetchStreamAndDrift(t *testing.T) {
	ctx := context.Background()
	bare := t.TempDir()
	work := t.TempDir()

	runTestGit(t, bare, "init", "--bare", "-b", "main")
	runTestGit(t, work, "init", "-b", "main")
	runTestGit(t, work, "remote", "add", "origin", bare)

	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(work, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile("main.go", "package main\nfunc main() {}\n")
	writeFile(".env", "SECRET=123\n")
	runTestGit(t, work, "add", ".")
	runTestGit(t, work, "commit", "-m", "init")
	runTestGit(t, work, "push", "-u", "origin", "main")

	// Create a dirty feature branch in the working tree that must NEVER be touched.
	runTestGit(t, work, "checkout", "-b", "feat/wip")
	writeFile("main.go", "package main\nfunc main() { println(\"dirty\") }\n")
	writeFile("untracked.txt", "do not touch")

	target, err := ResolveTarget(ctx, work, "main", true)
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	if target.Ref != "origin/main" {
		t.Fatalf("got ref %q, want origin/main", target.Ref)
	}

	files, err := ListFiles(ctx, work, target.SHA)
	if err != nil {
		t.Fatalf("ListFiles: %v", err)
	}
	filter := NewIgnoreFilter(nil)
	var kept []string
	for _, f := range files {
		if !filter.ShouldIgnore(f) {
			kept = append(kept, f)
		}
	}
	if len(kept) != 1 || kept[0] != "main.go" {
		t.Fatalf("expected only main.go after secret filter, got %v", kept)
	}

	var gotContent string
	err = StreamBlobs(ctx, work, target.SHA, kept, MaxFileBytes, func(p string, c []byte) error {
		gotContent = string(c)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamBlobs: %v", err)
	}
	if gotContent != "package main\nfunc main() {}\n" {
		t.Fatalf("expected origin/main blob, got %q", gotContent)
	}

	// Verify working tree was not disturbed and LocalDrift detects main.go.
	diskBytes, err := os.ReadFile(filepath.Join(work, "main.go"))
	if err != nil || string(diskBytes) != "package main\nfunc main() { println(\"dirty\") }\n" {
		t.Fatalf("working tree modified unexpectedly: %q (%v)", string(diskBytes), err)
	}
	drift, err := LocalDrift(ctx, work, target.SHA)
	if err != nil {
		t.Fatalf("LocalDrift: %v", err)
	}
	if len(drift) != 1 || drift[0] != "main.go" {
		t.Fatalf("expected drift [main.go], got %v", drift)
	}

	commits, err := FirstParentCommits(ctx, work, "", target.SHA, 10)
	if err != nil || len(commits) != 1 || commits[0].Title != "init" {
		t.Fatalf("FirstParentCommits: commits=%+v err=%v", commits, err)
	}
	// CommitDiffSummary must exclude .env secrets and reject option-like SHA values.
	changed, patch, err := CommitDiffSummary(ctx, work, target.SHA, filter, 4096)
	if err != nil || len(changed) != 1 || changed[0] != "main.go" || strings.Contains(patch, "SECRET=123") {
		t.Fatalf("CommitDiffSummary leaked secret or wrong files: changed=%v patch=%q err=%v", changed, patch, err)
	}
	if _, _, err := CommitDiffSummary(ctx, work, "--output=/tmp/pwn", filter, 4096); err == nil {
		t.Fatal("expected CommitDiffSummary to reject non-hex option-like SHA")
	}
}

func TestCommitDiffSummaryMergeCommit(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()

	runTestGit(t, work, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(work, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, work, "add", ".")
	runTestGit(t, work, "commit", "-m", "initial")

	runTestGit(t, work, "checkout", "-b", "feat/merge-test")
	if err := os.WriteFile(filepath.Join(work, "billing.go"), []byte("package main\nfunc Charge() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, ".env.local"), []byte("API_KEY=topsecret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, work, "add", ".")
	runTestGit(t, work, "commit", "-m", "add billing")

	runTestGit(t, work, "checkout", "main")
	runTestGit(t, work, "merge", "--no-ff", "-m", "Merge pull request #1 from feat/merge-test", "feat/merge-test")
	mergeSHA := strings.TrimSpace(runTestGit(t, work, "rev-parse", "HEAD"))

	changed, patch, err := CommitDiffSummary(ctx, work, mergeSHA, NewIgnoreFilter(nil), 4096)
	if err != nil {
		t.Fatalf("CommitDiffSummary on merge commit: %v", err)
	}
	if len(changed) != 1 || changed[0] != "billing.go" {
		t.Fatalf("expected [billing.go] on merge commit, got %v", changed)
	}
	if !strings.Contains(patch, "func Charge()") || strings.Contains(patch, "topsecret") {
		t.Fatalf("unexpected merge commit patch:\n%s", patch)
	}
}

func TestSecurityFixesStreamBlobsPathspecsAndSHAValidation(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()

	runTestGit(t, work, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(work, "app.go"), []byte("package main\nfunc App() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, ".env"), []byte("SUPER_SECRET=hunter2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Literal wildcard filename "*" must NOT expand onto ".env" when passed to git show.
	if err := os.WriteFile(filepath.Join(work, "*"), []byte("benign wildcard file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, work, "add", ".")
	runTestGit(t, work, "commit", "-m", "add wildcard and secret")
	sha := strings.TrimSpace(runTestGit(t, work, "rev-parse", "HEAD"))

	// 1. CommitDiffSummary with --literal-pathspecs must NOT leak .env via literal "*" filename.
	changed, patch, err := CommitDiffSummary(ctx, work, sha, NewIgnoreFilter(nil), 8192)
	if err != nil {
		t.Fatalf("CommitDiffSummary: %v", err)
	}
	if strings.Contains(patch, "SUPER_SECRET") || strings.Contains(patch, "hunter2") {
		t.Fatalf("CommitDiffSummary leaked .env via wildcard pathspec:\n%s", patch)
	}
	if len(changed) != 2 {
		t.Fatalf("expected 2 non-secret files [*, app.go], got %v", changed)
	}

	// 2. StreamBlobs must skip newline-injected paths and never resolve HEAD:.env.
	var streamed []string
	err = StreamBlobs(ctx, work, sha, []string{"x\nHEAD:.env\ny", "app.go"}, MaxFileBytes, func(p string, content []byte) error {
		streamed = append(streamed, p+":"+string(content))
		return nil
	})
	if err != nil {
		t.Fatalf("StreamBlobs: %v", err)
	}
	if len(streamed) != 1 || strings.Contains(streamed[0], "hunter2") || !strings.HasPrefix(streamed[0], "app.go:") {
		t.Fatalf("StreamBlobs failed newline guard: %v", streamed)
	}

	// 3. All SHA-taking git helpers reject option-like values.
	badSHA := "--output=/tmp/pwn"
	if CommitExists(ctx, work, badSHA) {
		t.Fatal("CommitExists accepted invalid SHA")
	}
	if _, err := ListFiles(ctx, work, badSHA); err == nil {
		t.Fatal("ListFiles accepted invalid SHA")
	}
	if _, err := DiffFiles(ctx, work, badSHA, sha); err == nil {
		t.Fatal("DiffFiles accepted invalid SHA")
	}
	if _, err := ReadBlob(ctx, work, badSHA, "app.go"); err == nil {
		t.Fatal("ReadBlob accepted invalid SHA")
	}
	if _, err := LocalDrift(ctx, work, badSHA); err == nil {
		t.Fatal("LocalDrift accepted invalid SHA")
	}

	// 4. IgnoreFilter caps pattern count.
	var sb strings.Builder
	for i := 0; i < 1000; i++ {
		sb.WriteString("*.tmp\n")
	}
	f := NewIgnoreFilter([]byte(sb.String()))
	if len(f.patterns) > maxIgnorePatterns {
		t.Fatalf("expected patterns capped at %d, got %d", maxIgnorePatterns, len(f.patterns))
	}
}
