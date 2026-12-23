package sync

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/codic-yeeshu/vecmesh/internal/config"
	"github.com/codic-yeeshu/vecmesh/internal/store"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, string(out))
	}
}

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSyncFullIncrementalRenameDeleteAndCleanWorkingTree(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	bare := t.TempDir()
	work := t.TempDir()

	runGit(t, bare, "init", "--bare", "-b", "main")
	runGit(t, work, "init", "-b", "main")
	runGit(t, work, "remote", "add", "origin", bare)

	writeTestFile(t, work, "orders.go", "package app\nfunc PlaceOrder() { ChargeCard() }\n")
	writeTestFile(t, work, "billing.go", "package app\nfunc ChargeCard() {}\n")
	writeTestFile(t, work, ".env", "API_KEY=secret\n")
	runGit(t, work, "add", ".")
	runGit(t, work, "commit", "-m", "v1")
	runGit(t, work, "push", "-u", "origin", "main")

	ws, err := config.InitWorkspace(home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.AddRepo(config.RepoConfig{Name: "backend", Path: work, Branch: "main"}); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveWorkspace(home, ws); err != nil {
		t.Fatal(err)
	}

	// Dirty working tree on a separate branch must stay untouched.
	runGit(t, work, "checkout", "-b", "feat/local")
	writeTestFile(t, work, "orders.go", "// dirty uncommitted edit\n")

	// 1. Day-0 full sync against origin/main.
	res1, err := SyncRepo(ctx, home, "demo", ws.Repos[0], Options{Fetch: true})
	if err != nil {
		t.Fatalf("full sync: %v", err)
	}
	if res1.Mode != "full" || res1.FilesIndexed != 2 {
		t.Fatalf("unexpected full sync result: %+v", res1)
	}

	// Verify dirty working tree untouched.
	gotDirty, _ := os.ReadFile(filepath.Join(work, "orders.go"))
	if string(gotDirty) != "// dirty uncommitted edit\n" {
		t.Fatalf("working tree altered by sync: %q", string(gotDirty))
	}

	// Verify cross-file call graph works.
	st, err := store.OpenReadOnly(ctx, config.RepoDBPath(home, "demo", "backend"))
	if err != nil {
		t.Fatal(err)
	}
	imp, err := st.TraceImpact(ctx, "ChargeCard", 2)
	st.Close()
	if err != nil || len(imp.Callers) != 1 || imp.Callers[0].Name != "PlaceOrder" {
		t.Fatalf("expected PlaceOrder -> ChargeCard, got %+v (err=%v)", imp, err)
	}

	// 2. Push a new commit to origin/main from a separate clone (rename + delete) while `work` stays on feat/local!
	other := t.TempDir()
	runGit(t, other, "clone", bare, ".")
	runGit(t, other, "mv", "billing.go", "payments.go")
	writeTestFile(t, other, "payments.go", "package app\nfunc ChargeCard() { /* stripe */ }\n")
	runGit(t, other, "rm", "orders.go")
	runGit(t, other, "add", ".")
	runGit(t, other, "commit", "-m", "v2 rename and delete")
	runGit(t, other, "push", "origin", "main")

	// 3. Incremental sync from `work` fetches origin/main without touching feat/local.
	res2, err := SyncRepo(ctx, home, "demo", ws.Repos[0], Options{Fetch: true})
	if err != nil {
		t.Fatalf("incremental sync: %v", err)
	}
	if res2.Mode != "incremental" || res2.FilesIndexed != 1 || res2.FilesDeleted != 2 {
		t.Fatalf("unexpected incremental sync result: %+v", res2)
	}

	st2, err := store.OpenReadOnly(ctx, config.RepoDBPath(home, "demo", "backend"))
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()

	// Deleted orders.go must have zero FTS5 hits; renamed payments.go must match "stripe".
	oldHits, err := st2.SearchFTS(ctx, "PlaceOrder", 5)
	if err != nil || len(oldHits) != 0 {
		t.Fatalf("expected 0 hits for deleted PlaceOrder, got %+v (err=%v)", oldHits, err)
	}
	newHits, err := st2.SearchFTS(ctx, "stripe", 5)
	if err != nil || len(newHits) != 1 || newHits[0].FilePath != "payments.go" {
		t.Fatalf("expected payments.go hit for stripe, got %+v (err=%v)", newHits, err)
	}
}
