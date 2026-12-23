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

	// Introduce local uncommitted drift to verify the <20ms drift footer.
	if err := os.WriteFile(filepath.Join(repoDir, "pay.go"), []byte("package shop\nfunc ProcessPayment() { /* local edit */ }\n"), 0o644); err != nil {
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

	// 1. search_context
	searchRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "search_context",
		Arguments: map[string]any{"query": "stripe intent"},
	})
	if err != nil {
		t.Fatalf("search_context: %v", err)
	}
	searchText := extractText(t, searchRes)
	if !strings.Contains(searchText, "pay.go") || !strings.Contains(searchText, "Local drift: 1 modified files (pay.go)") {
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

	// 3. sync_status
	statusRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "sync_status",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("sync_status: %v", err)
	}
	statusText := extractText(t, statusRes)
	if !strings.Contains(statusText, "2 files") || !strings.Contains(statusText, "cloud sync: `none`") {
		t.Fatalf("unexpected sync_status output:\n%s", statusText)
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
