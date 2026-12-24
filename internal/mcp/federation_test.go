package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/codic-yeeshu/vecmesh/internal/config"
	"github.com/codic-yeeshu/vecmesh/internal/mesh"
	"github.com/codic-yeeshu/vecmesh/internal/sync"
)

func TestMilestone3MultiRepoFederationEndToEnd(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	webDir := t.TempDir()
	orderDir := t.TempDir()
	billingDir := t.TempDir()

	// Repo 1: web-app (TS) -> calls POST /api/orders/${id}
	runGit(t, webDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(webDir, "checkout.ts"), []byte(`
export function CheckoutPage(id: string) {
  return submitOrder(id);
}
export async function submitOrder(id: string) {
  return fetch(`+"`/api/orders/${id}`"+`, { method: 'POST' });
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, webDir, "add", ".")
	runGit(t, webDir, "commit", "-m", "init web-app")

	// Repo 2: order-api (Go) -> exposes POST /api/orders/:id, calls POST /internal/charge
	runGit(t, orderDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(orderDir, "orders.go"), []byte(`package orders
import "net/http"
func SetupRoutes(r *Router) {
	r.POST("/api/orders/:id", CreateOrderHandler)
}
func CreateOrderHandler() {
	chargeBilling()
}
func chargeBilling() {
	_, _ = http.NewRequest("POST", "https://billing.internal/internal/charge", nil)
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, orderDir, "add", ".")
	runGit(t, orderDir, "commit", "-m", "init order-api")

	// Repo 3: billing-svc (Python) -> exposes POST /internal/charge -> calls settle_stripe
	runGit(t, billingDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(billingDir, "billing.py"), []byte(`
@app.post("/internal/charge")
def charge_card():
    return settle_stripe()

def settle_stripe():
    return {"status": "settled"}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, billingDir, "add", ".")
	runGit(t, billingDir, "commit", "-m", "init billing-svc")

	ws, err := config.InitWorkspace(home, "platform")
	if err != nil {
		t.Fatal(err)
	}
	_ = ws.AddRepo(config.RepoConfig{Name: "web-app", Path: webDir, Branch: "main", Role: "Frontend UI"})
	_ = ws.AddRepo(config.RepoConfig{Name: "order-api", Path: orderDir, Branch: "main", Role: "Orders backend"})
	_ = ws.AddRepo(config.RepoConfig{Name: "billing-svc", Path: billingDir, Branch: "main", Role: "Billing microservice"})
	if err := config.SaveWorkspace(home, ws); err != nil {
		t.Fatal(err)
	}

	for _, r := range ws.Repos {
		if _, err := sync.SyncRepo(ctx, home, ws.Name, r, sync.Options{Fetch: false}); err != nil {
			t.Fatalf("SyncRepo %s: %v", r.Name, err)
		}
	}
	if _, err := mesh.RebuildWorkspaceLinks(ctx, home, ws); err != nil {
		t.Fatalf("RebuildWorkspaceLinks: %v", err)
	}

	srv := New(home, "platform", webDir).Build()
	t1, t2 := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, t1, nil); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "m3-test", Version: "0.3.0"}, nil)
	session, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	// 1. get_workspace_overview lists all 3 repos, roles, contracts, and auto edges.
	ovRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_workspace_overview",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("get_workspace_overview: %v", err)
	}
	ovText := extractText(t, ovRes)
	for _, want := range []string{"web-app", "order-api", "billing-svc", "Frontend UI", "/api/orders/{param}", "/internal/charge"} {
		if !strings.Contains(ovText, want) {
			t.Fatalf("get_workspace_overview missing %q:\n%s", want, ovText)
		}
	}
	// Verify pinned workspace enforcement on get_workspace_overview.
	if res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_workspace_overview",
		Arguments: map[string]any{"workspace": "other-ws"},
	}); err == nil && !res.IsError {
		t.Fatalf("expected get_workspace_overview to reject pinned workspace override, got %+v", res)
	}

	// 2. End-to-end 3-repo trace_impact(cross_repo=true) from frontend CheckoutPage -> order-api -> billing-svc!
	traceRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "trace_impact",
		Arguments: map[string]any{
			"symbol_or_file": "CheckoutPage",
			"repo":           "web-app",
			"cross_repo":     true,
		},
	})
	if err != nil {
		t.Fatalf("trace_impact cross_repo: %v", err)
	}
	traceText := extractText(t, traceRes)
	for _, want := range []string{"Cross-Repo Impact (via lazy SQLite ATTACH)", "order-api", "CreateOrderHandler", "billing-svc", "charge_card", "settle_stripe"} {
		if !strings.Contains(traceText, want) {
			t.Fatalf("cross-repo trace_impact missing %q:\n%s", want, traceText)
		}
	}

	// 3. search_context(include_linked=true) expands from order-api into billing-svc and finds settle_stripe.
	searchRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "search_context",
		Arguments: map[string]any{
			"query":          "settle_stripe",
			"repo":           "order-api",
			"include_linked": true,
		},
	})
	if err != nil {
		t.Fatalf("search_context include_linked: %v", err)
	}
	searchText := extractText(t, searchRes)
	if !strings.Contains(searchText, "### billing-svc") || !strings.Contains(searchText, "settle_stripe") {
		t.Fatalf("expected search_context(include_linked=true) to find settle_stripe in billing-svc:\n%s", searchText)
	}

	// 4. link_repos persists manual link and refreshes workspace-links.db.
	linkRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "link_repos",
		Arguments: map[string]any{
			"src_repo": "web-app",
			"dst_repo": "billing-svc",
			"protocol": "event",
			"detail":   "Checkout subscribes to billing.settled webhook",
		},
	})
	if err != nil {
		t.Fatalf("link_repos: %v", err)
	}
	if linkText := extractText(t, linkRes); !strings.Contains(linkText, "1 manual") {
		t.Fatalf("unexpected link_repos output:\n%s", linkText)
	}
}
