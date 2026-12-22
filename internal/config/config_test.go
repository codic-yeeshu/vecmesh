package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInitAddAndResolveWorkspace(t *testing.T) {
	home := t.TempDir()
	repoDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	ws, err := InitWorkspace(home, "acme")
	if err != nil {
		t.Fatalf("InitWorkspace: %v", err)
	}
	if ws.Sync.Provider != "none" || ws.Policy.RecentMerges != 20 {
		t.Fatalf("unexpected defaults: %+v", ws)
	}

	if err := ws.AddRepo(RepoConfig{Name: "api", Path: repoDir, Role: "Go REST API"}); err != nil {
		t.Fatalf("AddRepo: %v", err)
	}
	if err := SaveWorkspace(home, ws); err != nil {
		t.Fatalf("SaveWorkspace: %v", err)
	}

	subDir := filepath.Join(repoDir, "cmd", "server")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	resolved, repoName, err := ResolveWorkspace(home, "", subDir)
	if err != nil {
		t.Fatalf("ResolveWorkspace: %v", err)
	}
	if resolved.Name != "acme" || repoName != "api" {
		t.Fatalf("got workspace=%q repo=%q, want acme/api", resolved.Name, repoName)
	}

	// Reject path traversal in workspace/repo names.
	if _, err := InitWorkspace(home, "../escape"); err == nil {
		t.Fatal("expected error for traversal workspace name")
	}
	if err := ws.AddRepo(RepoConfig{Name: "bad/name", Path: repoDir}); err == nil {
		t.Fatal("expected error for slash in repo name")
	}
}
