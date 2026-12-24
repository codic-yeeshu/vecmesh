package curated

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAppendLoadAndMergeLinks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "curated", "links.jsonl")

	l1, err := AppendLink(path, Link{
		ID:        "link_1",
		SrcRepo:   "web-app",
		DstRepo:   "order-api",
		Protocol:  "http",
		Detail:    "POST /api/orders -> CreateOrder",
		UpdatedAt: "2026-12-23T10:00:00Z",
	})
	if err != nil {
		t.Fatalf("AppendLink: %v", err)
	}

	// Fractional timestamp .5Z must beat whole-second Z.
	l1.Detail = "POST /api/v2/orders -> CreateOrderV2"
	l1.UpdatedAt = "2026-12-23T10:00:00.5Z"
	if _, err := AppendLink(path, l1); err != nil {
		t.Fatalf("AppendLink update: %v", err)
	}

	// Deleted link must be excluded when includeDeleted=false.
	if _, err := AppendLink(path, Link{
		ID: "link_del", SrcRepo: "web-app", DstRepo: "legacy", Protocol: "http", Detail: "old", UpdatedAt: "2026-12-23T10:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendLink(path, Link{
		ID: "link_del", SrcRepo: "web-app", DstRepo: "legacy", Protocol: "http", Detail: "old", UpdatedAt: "2026-12-23T11:00:00Z", Deleted: true,
	}); err != nil {
		t.Fatal(err)
	}

	active, err := LoadLinks(path, false)
	if err != nil {
		t.Fatalf("LoadLinks: %v", err)
	}
	if len(active) != 1 || active[0].ID != "link_1" || active[0].Detail != "POST /api/v2/orders -> CreateOrderV2" {
		t.Fatalf("unexpected active links: %+v", active)
	}

	// Owner-only 0600 permissions & validation checks.
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on links.jsonl, got %v (err=%v)", info.Mode().Perm(), err)
	}
	if _, err := AppendLink(path, Link{SrcRepo: "a", DstRepo: "a", Protocol: "http", Detail: "self"}); err == nil {
		t.Fatal("expected self-link to be rejected")
	}
	if _, err := AppendLink(path, Link{SrcRepo: "a", DstRepo: "b", Protocol: "ftp", Detail: "bad proto"}); err == nil {
		t.Fatal("expected unsupported protocol to be rejected")
	}
}
