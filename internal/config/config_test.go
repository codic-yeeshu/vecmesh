package config

import (
	"os"
	"path/filepath"
	"strings"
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

	// Default workspace fallback must be disabled by default and InitWorkspace must not set default_workspace.
	mc, err := LoadMachineConfig(home)
	if err != nil {
		t.Fatalf("LoadMachineConfig: %v", err)
	}
	if mc.UseDefaultWorkspace {
		t.Fatal("expected UseDefaultWorkspace to default to false")
	}
	if mc.DefaultWorkspace != "" {
		t.Fatalf("expected InitWorkspace not to set default_workspace, got %q", mc.DefaultWorkspace)
	}

	if err := ws.AddRepo(RepoConfig{Name: "api", Path: repoDir, Role: "Go REST API"}); err != nil {
		t.Fatalf("AddRepo: %v", err)
	}
	if err := SaveWorkspace(home, ws); err != nil {
		t.Fatalf("SaveWorkspace: %v", err)
	}

	// 1. Inside a registered repo subdirectory: resolves automatically via CWD.
	subDir := filepath.Join(repoDir, "cmd", "server")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	resolved, repoName, err := ResolveWorkspace(home, "", subDir)
	if err != nil {
		t.Fatalf("ResolveWorkspace inside repo: %v", err)
	}
	if resolved.Name != "acme" || repoName != "api" {
		t.Fatalf("got workspace=%q repo=%q, want acme/api", resolved.Name, repoName)
	}

	// 2. Outside any registered repo with use_default_workspace=false: must error and list available workspaces.
	outsideDir := t.TempDir()
	if _, _, err := ResolveWorkspace(home, "", outsideDir); err == nil {
		t.Fatal("expected error when running outside any repo with use_default_workspace=false")
	} else {
		msg := err.Error()
		for _, want := range []string{"Available workspaces: acme", "--workspace acme", "use_default_workspace true"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("expected error to contain %q, got:\n%s", want, msg)
			}
		}
	}

	// 3. Explicit --workspace works from anywhere.
	resolved, _, err = ResolveWorkspace(home, "acme", outsideDir)
	if err != nil || resolved.Name != "acme" {
		t.Fatalf("explicit ResolveWorkspace failed: ws=%+v err=%v", resolved, err)
	}

	// 4. Opting in via use_default_workspace=true + default_workspace enables fallback outside repos.
	mc.DefaultWorkspace = "acme"
	mc.UseDefaultWorkspace = true
	if err := SaveMachineConfig(home, mc); err != nil {
		t.Fatal(err)
	}
	resolved, _, err = ResolveWorkspace(home, "", outsideDir)
	if err != nil || resolved.Name != "acme" {
		t.Fatalf("opt-in default workspace fallback failed: ws=%+v err=%v", resolved, err)
	}

	// 5. Creating a second workspace must NOT overwrite existing default_workspace.
	ws2, err := InitWorkspace(home, "beta")
	if err != nil {
		t.Fatalf("InitWorkspace beta: %v", err)
	}
	mcAfter, err := LoadMachineConfig(home)
	if err != nil {
		t.Fatal(err)
	}
	if mcAfter.DefaultWorkspace != "acme" {
		t.Fatalf("InitWorkspace hijacked default_workspace: got %q, want acme", mcAfter.DefaultWorkspace)
	}

	// 6. Same repo in multiple workspaces must return a disambiguation error unless --workspace is passed.
	if err := ws2.AddRepo(RepoConfig{Name: "api", Path: repoDir, Role: "Shared API"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveWorkspace(home, ws2); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ResolveWorkspace(home, "", subDir); err == nil {
		t.Fatal("expected disambiguation error when repo belongs to multiple workspaces")
	} else if !strings.Contains(err.Error(), "acme, beta") {
		t.Fatalf("expected both workspaces listed in error, got: %v", err)
	}

	// Reject path traversal in workspace/repo names.
	if _, err := InitWorkspace(home, "../escape"); err == nil {
		t.Fatal("expected error for traversal workspace name")
	}
	if err := ws.AddRepo(RepoConfig{Name: "bad/name", Path: repoDir}); err == nil {
		t.Fatal("expected error for slash in repo name")
	}
}
