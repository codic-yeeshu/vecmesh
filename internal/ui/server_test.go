package ui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codic-yeeshu/vecmesh/internal/config"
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

func TestUIServerRESTSecurityAndEmbeddedSPA(t *testing.T) {
	home := t.TempDir()
	repoA := t.TempDir()
	repoB := t.TempDir()
	runGit(t, repoA, "init", "-b", "main")
	runGit(t, repoB, "init", "-b", "main")

	ws, err := config.InitWorkspace(home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	_ = ws.AddRepo(config.RepoConfig{Name: "web", Path: repoA, Branch: "main", Role: "Frontend"})
	_ = ws.AddRepo(config.RepoConfig{Name: "api", Path: repoB, Branch: "main", Role: "Backend"})
	_ = config.SaveWorkspace(home, ws)

	t.Setenv("GEMINI_API_KEY", "super-secret-gemini-key")

	srv := New(home)
	h := srv.Handler()

	// 1. ValidateLoopbackAddr rejects non-loopback bind addresses.
	if err := ValidateLoopbackAddr("0.0.0.0:7337"); err == nil {
		t.Fatal("expected ValidateLoopbackAddr to reject 0.0.0.0")
	}
	if err := ValidateLoopbackAddr("127.0.0.1:7337"); err != nil {
		t.Fatalf("expected 127.0.0.1 to pass, got %v", err)
	}

	// 2. Embedded React SPA serves index.html cleanly.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "VecMesh Control Plane") {
		t.Fatalf("expected embedded index.html, got status=%d body=%q", rec.Code, rec.Body.String())
	}

	// 3. GET /api/config must NEVER leak raw API keys.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "super-secret-gemini-key") || !strings.Contains(rec.Body.String(), `"gemini_key_configured":true`) {
		t.Fatalf("unexpected /api/config response: %s", rec.Body.String())
	}

	// 4. Cross-origin POST must be rejected (CSRF / DNS-rebinding guard).
	csrfReq := httptest.NewRequest(http.MethodPost, "/api/workspaces/demo/links", strings.NewReader(`{"src_repo":"web","dst_repo":"api","protocol":"http","detail":"evil"}`))
	csrfReq.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, csrfReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-origin POST, got %d", rec.Code)
	}

	// 5. Notes CRUD & triage roundtrip.
	noteBody, _ := json.Marshal(map[string]any{"repo": "api", "title": "Auth quirk", "body_md": "Checks JWT aud.", "pinned_files": []string{"auth.go"}})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/demo/notes", bytes.NewReader(noteBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST notes failed: %d %s", rec.Code, rec.Body.String())
	}
	var createdNote struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &createdNote)

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/workspaces/demo/notes/"+createdNote.ID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE note failed: %d %s", rec.Code, rec.Body.String())
	}

	// 6. Links CRUD & graph endpoint.
	linkBody, _ := json.Marshal(map[string]any{"src_repo": "web", "dst_repo": "api", "protocol": "http", "detail": "POST /orders"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/demo/links", bytes.NewReader(linkBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST links failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/workspaces/demo/graph", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "POST /orders") || strings.Contains(rec.Body.String(), `"features":null`) {
		t.Fatalf("GET graph missing link or returned null features: %d %s", rec.Code, rec.Body.String())
	}

	// 7. Workspace config PUT toggles cloud provider cleanly.
	cfgBody := `{"sync":{"provider":"r2","bucket":"my-bucket","endpoint":"https://acct.r2.cloudflarestorage.com","region":"auto"},"policy":{"daily_token_budget":50000}}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/workspaces/demo/config", strings.NewReader(cfgBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT workspace config failed: %d %s", rec.Code, rec.Body.String())
	}
	reloaded, err := config.LoadWorkspace(home, "demo")
	if err != nil || reloaded.Sync.Provider != "r2" || reloaded.Sync.Bucket != "my-bucket" || reloaded.Policy.DailyTokenBudget != 50000 {
		t.Fatalf("workspace config not persisted: %+v (err=%v)", reloaded, err)
	}
	_ = filepath.Base(home)
}
