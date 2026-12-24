package cloud

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"filippo.io/age"

	"github.com/codic-yeeshu/vecmesh/internal/config"
	"github.com/codic-yeeshu/vecmesh/internal/curated"
	"github.com/codic-yeeshu/vecmesh/internal/mesh"
	"github.com/codic-yeeshu/vecmesh/internal/store"
	vmsync "github.com/codic-yeeshu/vecmesh/internal/sync"
)

type memProvider struct {
	mu      sync.Mutex
	objects map[string][]byte
}

func newMemProvider() *memProvider {
	return &memProvider{objects: make(map[string][]byte)}
}

func (m *memProvider) Name() string { return "s3" }
func (m *memProvider) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.objects[key]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), b...), nil
}
func (m *memProvider) Put(_ context.Context, key string, data []byte, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key] = append([]byte(nil), data...)
	return nil
}
func (m *memProvider) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
	return nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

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

func TestCryptoRoundTripAndSigV4S3Provider(t *testing.T) {
	home := t.TempDir()
	id, err := LoadOrCreateIdentity(home)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	// Verify 0600 permissions on identity.age.
	info, err := os.Stat(config.IdentityKeyPath(home))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 on identity.age, got %v (err=%v)", info.Mode().Perm(), err)
	}

	plain := []byte(strings.Repeat("vecmesh-sqlite-snapshot-payload-", 200))
	cipher, err := CompressAndEncrypt(plain, id.Recipient())
	if err != nil {
		t.Fatalf("CompressAndEncrypt: %v", err)
	}
	if bytes.Contains(cipher, []byte("vecmesh-sqlite")) {
		t.Fatal("ciphertext leaked plaintext")
	}
	got, err := DecryptAndDecompress(cipher, id, MaxSnapshotPlainBytes)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("DecryptAndDecompress mismatch (err=%v)", err)
	}
	// Wrong key must fail decryption.
	otherID, _ := age.GenerateX25519Identity()
	if _, err := DecryptAndDecompress(cipher, otherID, MaxSnapshotPlainBytes); err == nil {
		t.Fatal("expected decryption failure with wrong age identity")
	}
	// Decompression bomb cap must reject oversized plaintext.
	if _, err := DecryptAndDecompress(cipher, id, 100); err == nil {
		t.Fatal("expected size cap error")
	}

	// Test S3Provider SigV4 signing & redirect blocking without touching network sockets.
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAEXAMPLE")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret-example-key")
	prov, err := NewS3Provider("r2", config.SyncConfig{
		Provider: "r2",
		Bucket:   "my-mesh",
		Endpoint: "https://acct.r2.cloudflarestorage.com",
		Region:   "auto",
	})
	if err != nil {
		t.Fatalf("NewS3Provider: %v", err)
	}
	if err := prov.client.CheckRedirect(nil, nil); err != http.ErrUseLastResponse {
		t.Fatalf("expected redirect blocking, got %v", err)
	}

	stored := make(map[string][]byte)
	prov.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKIAEXAMPLE/") || r.Header.Get("x-amz-content-sha256") == "" {
			return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader("missing sigv4"))}, nil
		}
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			stored[r.URL.Path] = b
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(nil))}, nil
		case http.MethodGet:
			b, ok := stored[r.URL.Path]
			if !ok {
				return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("not found"))}, nil
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b))}, nil
		default:
			return &http.Response{StatusCode: 204, Body: io.NopCloser(bytes.NewReader(nil))}, nil
		}
	})

	ctx := context.Background()
	if err := prov.Put(ctx, "workspaces/demo/manifest.json", []byte(`{"ok":true}`), "application/json"); err != nil {
		t.Fatalf("S3 Put: %v", err)
	}
	dl, err := prov.Get(ctx, "workspaces/demo/manifest.json")
	if err != nil || string(dl) != `{"ok":true}` {
		t.Fatalf("S3 Get: got %q err=%v", string(dl), err)
	}
	if _, err := prov.Get(ctx, "workspaces/demo/missing.json"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestMultiMachinePushAndPullWith3WayCuratedMerge(t *testing.T) {
	ctx := context.Background()
	homeA := t.TempDir()
	homeB := t.TempDir()
	webDir := t.TempDir()
	apiDir := t.TempDir()

	// Create 2 real git repos.
	runGit(t, webDir, "init", "-b", "main")
	_ = os.WriteFile(filepath.Join(webDir, "app.ts"), []byte("export function buy(id: string) { return fetch(`/api/orders/${id}`, { method: 'POST' }); }\n"), 0o644)
	runGit(t, webDir, "add", ".")
	runGit(t, webDir, "commit", "-m", "init web")

	runGit(t, apiDir, "init", "-b", "main")
	_ = os.WriteFile(filepath.Join(apiDir, "orders.go"), []byte("package orders\nfunc Setup(r *R) { r.POST(\"/api/orders/:id\", CreateOrder) }\nfunc CreateOrder() {}\n"), 0o644)
	runGit(t, apiDir, "add", ".")
	runGit(t, apiDir, "commit", "-m", "init api")

	// Machine A sets up workspace, syncs, writes Note A & Link A, and pushes to cloud.
	wsA, _ := config.InitWorkspace(homeA, "acme")
	wsA.Sync.Provider = "s3"
	wsA.Sync.Bucket = "acme-mesh"
	_ = wsA.AddRepo(config.RepoConfig{Name: "web", Path: webDir, Branch: "main", Role: "Frontend"})
	_ = wsA.AddRepo(config.RepoConfig{Name: "api", Path: apiDir, Branch: "main", Role: "Orders API"})
	_ = config.SaveWorkspace(homeA, wsA)

	for _, r := range wsA.Repos {
		if _, err := vmsync.SyncRepo(ctx, homeA, wsA.Name, r, vmsync.Options{Fetch: false}); err != nil {
			t.Fatalf("SyncRepo A %s: %v", r.Name, err)
		}
	}
	_, _ = curated.AppendNote(config.CuratedNotesPath(homeA, wsA.Name), curated.Note{
		ID: "note_a", Repo: "api", Title: "Machine A finding", BodyMD: "Orders require idempotency key.", Status: curated.StatusVerified,
	})
	_, _ = curated.AppendLink(config.CuratedLinksPath(homeA, wsA.Name), curated.Link{
		ID: "link_a", SrcRepo: "web", DstRepo: "api", Protocol: "event", Detail: "Webhook callback", Source: "chat",
	})

	bucket := newMemProvider()
	pushRes, err := PushWorkspace(ctx, homeA, wsA, bucket)
	if err != nil {
		t.Fatalf("PushWorkspace A: %v", err)
	}
	if pushRes.SnapshotsUploaded != 2 || pushRes.NotesMerged != 1 || pushRes.LinksMerged != 1 {
		t.Fatalf("unexpected PushResult: %+v", pushRes)
	}

	// Copy identity.age from Machine A to Machine B (simulating same user's key on second laptop).
	keyBytes, err := os.ReadFile(config.IdentityKeyPath(homeA))
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Dir(config.IdentityKeyPath(homeB)), 0o700)
	_ = os.WriteFile(config.IdentityKeyPath(homeB), keyBytes, 0o600)

	// Machine B initializes workspace with its own local Note B (never synced repos locally!) and pulls.
	wsB, _ := config.InitWorkspace(homeB, "acme")
	wsB.Sync.Provider = "s3"
	wsB.Sync.Bucket = "acme-mesh"
	_ = wsB.AddRepo(config.RepoConfig{Name: "web", Path: webDir, Branch: "main", Role: "Frontend"})
	_ = wsB.AddRepo(config.RepoConfig{Name: "api", Path: apiDir, Branch: "main", Role: "Orders API"})
	_ = config.SaveWorkspace(homeB, wsB)

	_, _ = curated.AppendNote(config.CuratedNotesPath(homeB, wsB.Name), curated.Note{
		ID: "note_b", Repo: "api", Title: "Machine B finding", BodyMD: "Never retry 400s.", Status: curated.StatusVerified,
	})

	pullRes, err := PullWorkspace(ctx, homeB, wsB, bucket)
	if err != nil {
		t.Fatalf("PullWorkspace B: %v", err)
	}
	if pullRes.SnapshotsRestored != 2 || pullRes.NotesMerged != 2 || pullRes.LinksMerged != 1 {
		t.Fatalf("unexpected PullResult: %+v", pullRes)
	}

	// Verify Machine B has BOTH notes materialized in api.db AND rebuilt workspace-links.db!
	stB, err := store.OpenReadOnly(ctx, config.RepoDBPath(homeB, wsB.Name, "api"))
	if err != nil {
		t.Fatalf("open pulled api.db: %v", err)
	}
	statsB, _ := stB.Stats(ctx)
	stB.Close()
	if statsB.SymbolCount == 0 || statsB.NoteCount != 2 {
		t.Fatalf("expected restored symbols & 2 merged notes in Machine B api.db, got %+v", statsB)
	}

	lsB, err := mesh.OpenReadOnly(ctx, config.WorkspaceLinksDBPath(homeB, wsB.Name))
	if err != nil {
		t.Fatalf("open rebuilt workspace-links.db on Machine B: %v", err)
	}
	edgesB, _ := lsB.ListCrossEdges(ctx)
	lsB.Close()
	if len(edgesB) < 2 {
		t.Fatalf("expected auto + manual cross-repo edges on Machine B, got %+v", edgesB)
	}

	// Tampered snapshot ciphertext must fail SHA-256 verification on pull.
	for k := range bucket.objects {
		if strings.HasSuffix(k, ".db.zst.age") {
			bucket.objects[k][0] ^= 0xff
		}
	}
	_ = os.Remove(config.RepoDBPath(homeB, wsB.Name, "api"))
	if _, err := PullWorkspace(ctx, homeB, wsB, bucket); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error on tampered snapshot, got %v", err)
	}
}
