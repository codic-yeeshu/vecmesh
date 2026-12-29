package mcpserver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codic-yeeshu/vecmesh/internal/config"
	"github.com/codic-yeeshu/vecmesh/internal/sync"
)

func TestMCPUnpinnedAndPinnedWorkspaceSelection(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()

	// Create two small git repos: sharedRepo (registered in both alpha & beta) and betaOnlyRepo.
	sharedRepo := t.TempDir()
	betaOnlyRepo := t.TempDir()
	initGitRepoWithFile(t, sharedRepo, "shared.go", "package shared\nfunc SharedGreet() string { return \"hello\" }\n")
	initGitRepoWithFile(t, betaOnlyRepo, "beta.go", "package beta\nfunc BetaOnlyFunc() string { return \"beta\" }\n")

	wsAlpha, err := config.InitWorkspace(home, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	_ = wsAlpha.AddRepo(config.RepoConfig{Name: "shared", Path: sharedRepo, Branch: "main", Role: "Shared lib"})
	_ = config.SaveWorkspace(home, wsAlpha)

	wsBeta, err := config.InitWorkspace(home, "beta")
	if err != nil {
		t.Fatal(err)
	}
	_ = wsBeta.AddRepo(config.RepoConfig{Name: "shared", Path: sharedRepo, Branch: "main", Role: "Shared lib"})
	_ = wsBeta.AddRepo(config.RepoConfig{Name: "beta-svc", Path: betaOnlyRepo, Branch: "main", Role: "Beta service"})
	_ = config.SaveWorkspace(home, wsBeta)

	if _, err := sync.SyncRepo(ctx, home, wsAlpha.Name, wsAlpha.Repos[0], sync.Options{Fetch: false}); err != nil {
		t.Fatal(err)
	}
	for _, r := range wsBeta.Repos {
		if _, err := sync.SyncRepo(ctx, home, wsBeta.Name, r, sync.Options{Fetch: false}); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Unpinned server inside sharedRepo (belongs to BOTH alpha & beta):
	//    - Calling without workspace returns a clear disambiguation error.
	//    - Passing workspace="beta" succeeds and finds BetaOnlyFunc.
	unpinned := New(home, "", sharedRepo)
	if _, _, err := unpinned.handleSearchContext(ctx, nil, SearchContextInput{Query: "BetaOnlyFunc"}); err == nil {
		t.Fatal("expected disambiguation error when shared repo belongs to alpha and beta")
	} else if !strings.Contains(err.Error(), "alpha, beta") {
		t.Fatalf("expected both workspaces in error, got: %v", err)
	}

	res, _, err := unpinned.handleSearchContext(ctx, nil, SearchContextInput{Query: "BetaOnlyFunc", Workspace: "beta"})
	if err != nil {
		t.Fatalf("unpinned search_context with workspace=beta failed: %v", err)
	}
	if !strings.Contains(extractText(t, res), "BetaOnlyFunc") {
		t.Fatalf("expected BetaOnlyFunc in beta results, got:\n%s", extractText(t, res))
	}

	// Unpinned server outside any repo can also select workspaces explicitly across tools.
	outside := t.TempDir()
	unpinnedOut := New(home, "", outside)
	if _, _, err := unpinnedOut.handleTraceImpact(ctx, nil, TraceImpactInput{SymbolOrFile: "BetaOnlyFunc", Workspace: "beta", Repo: "beta-svc"}); err != nil {
		t.Fatalf("unpinned trace_impact with workspace=beta failed: %v", err)
	}
	if _, _, err := unpinnedOut.handleGetFeature(ctx, nil, GetFeatureInput{NameOrDomain: "beta", Workspace: "beta"}); err != nil {
		t.Fatalf("unpinned get_feature with workspace=beta failed: %v", err)
	}
	if _, _, err := unpinnedOut.handleSaveFinding(ctx, nil, SaveFindingInput{
		Title:       "Beta note",
		Body:        "Saved via unpinned MCP workspace param.",
		PinnedFiles: []string{"beta.go"},
		Workspace:   "beta",
		Repo:        "beta-svc",
	}); err != nil {
		t.Fatalf("unpinned save_finding with workspace=beta failed: %v", err)
	}
	if _, _, err := unpinnedOut.handleLinkRepos(ctx, nil, LinkReposInput{
		SrcRepo:   "shared",
		DstRepo:   "beta-svc",
		Protocol:  "http",
		Detail:    "GET /beta",
		Workspace: "beta",
	}); err != nil {
		t.Fatalf("unpinned link_repos with workspace=beta failed: %v", err)
	}

	// 2. Pinned server (`vecmesh mcp --workspace alpha`) MUST strictly reject switching to beta across ALL 7 tools.
	pinned := New(home, "alpha", sharedRepo)
	checks := []struct {
		name string
		fn   func() error
	}{
		{"search_context", func() error {
			_, _, err := pinned.handleSearchContext(ctx, nil, SearchContextInput{Query: "BetaOnlyFunc", Workspace: "beta"})
			return err
		}},
		{"trace_impact", func() error {
			_, _, err := pinned.handleTraceImpact(ctx, nil, TraceImpactInput{SymbolOrFile: "BetaOnlyFunc", Workspace: "beta"})
			return err
		}},
		{"get_workspace_overview", func() error {
			_, _, err := pinned.handleGetWorkspaceOverview(ctx, nil, GetWorkspaceOverviewInput{Workspace: "beta"})
			return err
		}},
		{"link_repos", func() error {
			_, _, err := pinned.handleLinkRepos(ctx, nil, LinkReposInput{SrcRepo: "shared", DstRepo: "beta-svc", Protocol: "http", Detail: "x", Workspace: "beta"})
			return err
		}},
		{"get_feature", func() error {
			_, _, err := pinned.handleGetFeature(ctx, nil, GetFeatureInput{NameOrDomain: "beta", Workspace: "beta"})
			return err
		}},
		{"save_finding", func() error {
			_, _, err := pinned.handleSaveFinding(ctx, nil, SaveFindingInput{Title: "x", Body: "y", Workspace: "beta"})
			return err
		}},
		{"sync_status", func() error {
			_, _, err := pinned.handleSyncStatus(ctx, nil, SyncStatusInput{Workspace: "beta"})
			return err
		}},
	}
	for _, tc := range checks {
		err := tc.fn()
		if err == nil || !strings.Contains(err.Error(), `pinned to workspace "alpha"`) {
			t.Fatalf("%s on pinned server: expected pinned error, got %v", tc.name, err)
		}
	}
}

func initGitRepoWithFile(t *testing.T, dir, filename, content string) {
	t.Helper()
	gitExec := func(args ...string) {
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
	gitExec("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, filename), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	gitExec("add", ".")
	gitExec("commit", "-m", "init")
}
