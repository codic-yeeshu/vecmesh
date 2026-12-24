package mesh

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/codic-yeeshu/vecmesh/internal/config"
	"github.com/codic-yeeshu/vecmesh/internal/curated"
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

func writeFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRebuildWorkspaceLinksAutoBaseURLAndCurated(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	webDir := t.TempDir()
	orderDir := t.TempDir()
	billingDir := t.TempDir()

	// Repo 1: web-app (TS) calls ORDER_API_URL/api/orders/${id} and ORDER_API_URL/health
	runGit(t, webDir, "init", "-b", "main")
	writeFile(t, webDir, "src/api.ts", `
export async function submitOrder(id: string) {
  return fetch(`+"`${process.env.ORDER_API_URL}/api/orders/${id}`"+`, { method: 'POST' });
}
export async function pingOrders() {
  return fetch(`+"`${process.env.ORDER_API_URL}/health`"+`);
}
`)
	runGit(t, webDir, "add", ".")
	runGit(t, webDir, "commit", "-m", "init web")

	// Repo 2: order-api (Go) exposes POST /api/orders/:id and GET /health, and calls billing-svc
	runGit(t, orderDir, "init", "-b", "main")
	writeFile(t, orderDir, "routes.go", `package orders
import "net/http"
func Register(r *Router) {
	r.POST("/api/orders/:id", CreateOrderHandler)
	http.HandleFunc("GET /health", Health)
}
func CreateOrderHandler() {
	chargeBilling()
}
func chargeBilling() {
	_, _ = http.NewRequest("POST", "https://billing.internal/internal/charge", nil)
}
`)
	runGit(t, orderDir, "add", ".")
	runGit(t, orderDir, "commit", "-m", "init order-api")

	// Repo 3: billing-svc (Python FastAPI) also exposes /health AND /internal/charge
	runGit(t, billingDir, "init", "-b", "main")
	writeFile(t, billingDir, "app.py", `
@app.get("/health")
def health():
    return {"ok": True}

@app.post("/internal/charge")
def charge_card():
    return {"charged": True}
`)
	runGit(t, billingDir, "add", ".")
	runGit(t, billingDir, "commit", "-m", "init billing-svc")

	ws, err := config.InitWorkspace(home, "acme")
	if err != nil {
		t.Fatal(err)
	}
	ws.BaseURLMap = map[string]string{
		"ORDER_API_URL":            "order-api",
		"https://billing.internal": "billing-svc",
	}
	_ = ws.AddRepo(config.RepoConfig{Name: "web-app", Path: webDir, Branch: "main", Role: "Next.js frontend"})
	_ = ws.AddRepo(config.RepoConfig{Name: "order-api", Path: orderDir, Branch: "main", Role: "Go orders API"})
	_ = ws.AddRepo(config.RepoConfig{Name: "billing-svc", Path: billingDir, Branch: "main", Role: "Python billing service"})
	if err := config.SaveWorkspace(home, ws); err != nil {
		t.Fatal(err)
	}

	for _, r := range ws.Repos {
		if _, err := sync.SyncRepo(ctx, home, ws.Name, r, sync.Options{Fetch: false}); err != nil {
			t.Fatalf("SyncRepo %s: %v", r.Name, err)
		}
	}

	if _, err := curated.AppendLink(config.CuratedLinksPath(home, ws.Name), curated.Link{
		SrcRepo:  "web-app",
		DstRepo:  "billing-svc",
		Protocol: "event",
		Detail:   "Webhook receipt notification",
		Source:   "chat",
	}); err != nil {
		t.Fatal(err)
	}

	rb, err := RebuildWorkspaceLinks(ctx, home, ws)
	if err != nil {
		t.Fatalf("RebuildWorkspaceLinks: %v", err)
	}
	// Auto edges: web-app -> order-api (POST /api/orders/{param}), web-app -> order-api (GET /health via base_url_map), order-api -> billing-svc (POST /internal/charge)
	if rb.AutoEdges != 3 || rb.ManualEdges != 1 || rb.TotalEdges != 4 {
		t.Fatalf("unexpected rebuild counts: %+v", rb)
	}

	// Verify 0600 permissions on workspace-links.db.
	linksDBPath := config.WorkspaceLinksDBPath(home, ws.Name)
	info, err := os.Stat(linksDBPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on workspace-links.db, got %v (err=%v)", info.Mode().Perm(), err)
	}

	ls, err := OpenReadOnly(ctx, linksDBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ls.Close()

	// Verify base_url_map routed web-app /health ONLY to order-api (not billing-svc!).
	out, _, err := ls.EdgesForRepo(ctx, "web-app")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range out {
		if e.Protocol == "http" && e.DstRepo == "billing-svc" {
			t.Fatalf("base_url_map failed to disambiguate /health: got %+v", e)
		}
	}
}
