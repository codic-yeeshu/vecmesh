package mcpserver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/codic-yeeshu/vecmesh/internal/config"
	"github.com/codic-yeeshu/vecmesh/internal/store"
	"github.com/codic-yeeshu/vecmesh/internal/sync"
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

func TestMCPToolsEndToEndWithDriftFooter(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	repoDir := t.TempDir()

	runGit(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "checkout.go"), []byte("package shop\nfunc Checkout() { ProcessPayment() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "pay.go"), []byte("package shop\nfunc ProcessPayment() { /* stripe intent */ }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "add", ".")
	runGit(t, repoDir, "commit", "-m", "initial")

	ws, err := config.InitWorkspace(home, "shop")
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.AddRepo(config.RepoConfig{Name: "api", Path: repoDir, Branch: "main"}); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveWorkspace(home, ws); err != nil {
		t.Fatal(err)
	}
	if _, err := sync.SyncRepo(ctx, home, "shop", ws.Repos[0], sync.Options{Fetch: false}); err != nil {
		t.Fatal(err)
	}

	srv := New(home, "shop", repoDir).Build()
	t1, t2 := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, t1, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.1.0"}, nil)
	session, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer session.Close()

	// 0. Server instructions sent automatically on initialize.
	initRes := session.InitializeResult()
	if initRes == nil || !strings.Contains(initRes.Instructions, "STALE ON DISK") || !strings.Contains(initRes.Instructions, "search_context") {
		t.Fatalf("expected MCP server instructions on initialize, got %+v", initRes)
	}

	// 1. Clean working-tree footer check before introducing local edits.
	cleanRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "search_context",
		Arguments: map[string]any{"query": "stripe intent"},
	})
	if err != nil {
		t.Fatalf("clean search_context: %v", err)
	}
	cleanText := extractText(t, cleanRes)
	if !strings.Contains(cleanText, "working tree matches index (verify live lines before editing)") {
		t.Fatalf("unexpected clean footer:\n%s", cleanText)
	}

	// Introduce local uncommitted drift to verify the self-directing STALE ON DISK footer.
	if err := os.WriteFile(filepath.Join(repoDir, "pay.go"), []byte("package shop\nfunc ProcessPayment() { /* local edit */ }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. search_context with local drift
	searchRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "search_context",
		Arguments: map[string]any{"query": "stripe intent"},
	})
	if err != nil {
		t.Fatalf("search_context: %v", err)
	}
	searchText := extractText(t, searchRes)
	if !strings.Contains(searchText, "pay.go") || !strings.Contains(searchText, "STALE ON DISK: 1 file differs locally (pay.go)") {
		t.Fatalf("unexpected search_context output:\n%s", searchText)
	}

	// 2. trace_impact
	traceRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "trace_impact",
		Arguments: map[string]any{"symbol_or_file": "ProcessPayment"},
	})
	if err != nil {
		t.Fatalf("trace_impact: %v", err)
	}
	traceText := extractText(t, traceRes)
	if !strings.Contains(traceText, "Checkout") || !strings.Contains(traceText, "checkout.go") {
		t.Fatalf("unexpected trace_impact output:\n%s", traceText)
	}

	// 4. save_finding security checks (reject secret/.env, reject absolute paths, unpinned -> needs_review) & get_feature
	if res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "save_finding",
		Arguments: map[string]any{"title": "Secret", "body": "Probe", "pinned_files": []string{".env"}},
	}); err == nil && !res.IsError {
		t.Fatalf("expected save_finding to reject .env secret file, got %+v", res)
	}
	if res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "save_finding",
		Arguments: map[string]any{"title": "Abs", "body": "Probe", "pinned_files": []string{"/etc/passwd"}},
	}); err == nil && !res.IsError {
		t.Fatalf("expected save_finding to reject absolute path, got %+v", res)
	}
	if res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "save_finding",
		Arguments: map[string]any{"title": "GitCfg", "body": "Probe", "pinned_files": []string{".git/config"}},
	}); err == nil && !res.IsError {
		t.Fatalf("expected save_finding to reject .git/config via IgnoreFilter, got %+v", res)
	}
	unpinnedRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "save_finding",
		Arguments: map[string]any{"title": "Unpinned", "body": "Needs check", "pinned_files": []string{}},
	})
	if err != nil || !strings.Contains(extractText(t, unpinnedRes), "needs_review") {
		t.Fatalf("expected unpinned finding to be needs_review, got res=%+v err=%v", unpinnedRes, err)
	}

	saveRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "save_finding",
		Arguments: map[string]any{
			"title":        "Stripe idempotency",
			"body":         "ProcessPayment requires order_id as idempotency key.",
			"pinned_files": []string{"pay.go"},
			"scope":        "symbol",
		},
	})
	if err != nil {
		t.Fatalf("save_finding: %v", err)
	}
	if saveText := extractText(t, saveRes); !strings.Contains(saveText, "Stripe idempotency") || !strings.Contains(saveText, "verified") {
		t.Fatalf("unexpected save_finding output:\n%s", saveText)
	}

	featRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_feature",
		Arguments: map[string]any{"name_or_domain": "Stripe"},
	})
	if err != nil {
		t.Fatalf("get_feature: %v", err)
	}
	if featText := extractText(t, featRes); !strings.Contains(featText, "Stripe idempotency") {
		t.Fatalf("expected saved finding in get_feature, got:\n%s", featText)
	}

	// 5. sync_status
	statusRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "sync_status",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("sync_status: %v", err)
	}
	statusText := extractText(t, statusRes)
	if !strings.Contains(statusText, "2 files") || !strings.Contains(statusText, "2 notes") || !strings.Contains(statusText, "cloud sync: `none`") {
		t.Fatalf("unexpected sync_status output:\n%s", statusText)
	}

	// 6. sync_status flags dims-only mismatch on the same embedding model.
	st, err := store.Open(ctx, config.RepoDBPath(home, "shop", "api"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RecreateVecTable(ctx, "gemini", "gemini-embedding-2", 4); err != nil {
		st.Close()
		t.Fatal(err)
	}
	st.Close()

	mc, err := config.LoadMachineConfig(home)
	if err != nil {
		t.Fatal(err)
	}
	mc.AI.EmbeddingProvider = "gemini"
	mc.AI.EmbeddingModel = "gemini-embedding-2"
	mc.AI.EmbeddingDims = 1536
	if err := config.SaveMachineConfig(home, mc); err != nil {
		t.Fatal(err)
	}

	mismatchRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "sync_status",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("sync_status mismatch check: %v", err)
	}
	mismatchText := extractText(t, mismatchRes)
	if !strings.Contains(mismatchText, "MISMATCH with config gemini/gemini-embedding-2 dims=1536") {
		t.Fatalf("expected dims mismatch warning in sync_status, got:\n%s", mismatchText)
	}

	// 7. sync_status must not allow overriding a pinned server workspace.
	if res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "sync_status",
		Arguments: map[string]any{"workspace": "other-ws"},
	}); err == nil && !res.IsError {
		t.Fatalf("expected sync_status to reject overriding pinned workspace, got %+v", res)
	}
}

func extractText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatal("empty tool result")
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected *mcp.TextContent, got %T", res.Content[0])
	}
	return tc.Text
}
