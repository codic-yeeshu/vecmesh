package curated

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppendLoadAndDeterministicMerge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "curated", "notes.jsonl")

	n1, err := AppendNote(path, Note{
		ID:          "note_1",
		Repo:        "api",
		Title:       "Stripe idempotency key",
		BodyMD:      "Always pass order_id as idempotency key.",
		PinnedFiles: []PinnedFile{{Path: "pay.go", ContentHash: "h1"}},
		UpdatedAt:   "2026-12-23T10:00:00Z",
	})
	if err != nil {
		t.Fatalf("AppendNote 1: %v", err)
	}

	// Simulate staleness update appended later for the same ID.
	n1.Status = StatusNeedsReview
	n1.UpdatedAt = "2026-12-23T11:00:00Z"
	if _, err := AppendNote(path, n1); err != nil {
		t.Fatalf("AppendNote 2: %v", err)
	}

	// Simulate a deleted note.
	if _, err := AppendNote(path, Note{
		ID:        "note_del",
		Repo:      "api",
		Title:     "Old note",
		BodyMD:    "Gone",
		UpdatedAt: "2026-12-23T10:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendNote(path, Note{
		ID:        "note_del",
		Repo:      "api",
		Title:     "Old note",
		BodyMD:    "Gone",
		UpdatedAt: "2026-12-23T12:00:00Z",
		Deleted:   true,
	}); err != nil {
		t.Fatal(err)
	}

	active, err := LoadNotes(path, false)
	if err != nil {
		t.Fatalf("LoadNotes: %v", err)
	}
	if len(active) != 1 || active[0].ID != "note_1" || active[0].Status != StatusNeedsReview {
		t.Fatalf("unexpected active notes: %+v", active)
	}

	// 3-way merge across two machines preserves both IDs and picks newest timestamp per ID.
	remote := []Note{
		{ID: "note_1", Repo: "api", Title: "Old title", BodyMD: "Old", Status: StatusVerified, UpdatedAt: "2026-12-23T09:00:00Z"},
		{ID: "note_2", Repo: "api", Title: "Machine B finding", BodyMD: "Keep me", Status: StatusVerified, UpdatedAt: "2026-12-23T10:30:00Z"},
	}
	merged := MergeNotes(active, remote)
	if len(merged) != 2 || merged[0].ID != "note_1" || merged[0].Status != StatusNeedsReview || merged[1].ID != "note_2" {
		t.Fatalf("unexpected merged notes: %+v", merged)
	}

	// Verify 0600 permissions and payload/scope validation bounds.
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on notes.jsonl, got %v (err=%v)", info.Mode().Perm(), err)
	}
	if _, err := AppendNote(path, Note{Title: "too big", BodyMD: strings.Repeat("x", MaxBodyBytes+1)}); err == nil {
		t.Fatal("expected error for oversized body_md")
	}
	if _, err := AppendNote(path, Note{Title: "bad scope", BodyMD: "ok", Scope: "admin"}); err == nil {
		t.Fatal("expected error for invalid scope")
	}

	// Parsed UTC timestamp ordering: .5Z is newer than whole-second Z even though 'Z' > '.' lexicographically.
	frac := MergeNotes([]Note{
		{ID: "note_ts", Title: "t", BodyMD: "whole", Status: StatusVerified, UpdatedAt: "2026-12-23T10:00:00Z"},
		{ID: "note_ts", Title: "t", BodyMD: "frac", Status: StatusNeedsReview, UpdatedAt: "2026-12-23T10:00:00.5Z"},
	})
	if len(frac) != 1 || frac[0].Status != StatusNeedsReview {
		t.Fatalf("expected fractional timestamp .5Z to beat whole-second Z, got %+v", frac)
	}

	// Poisoned far-future or non-RFC3339 timestamps written directly to notes.jsonl must be ignored by LoadNotes.
	poisonLine := `{"id":"note_1","repo":"api","scope":"repo","title":"Poison","body_md":"Stay verified","status":"verified","updated_at":"9999-12-31T23:59:59Z"}` + "\n" +
		`{"id":"note_1","repo":"api","scope":"repo","title":"Poison2","body_md":"Stay verified","status":"verified","updated_at":"zzzz"}` + "\n"
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(poisonLine)
	f.Close()

	afterPoison, err := LoadNotes(path, false)
	if err != nil {
		t.Fatalf("LoadNotes after poison: %v", err)
	}
	if len(afterPoison) != 1 || afterPoison[0].Status != StatusNeedsReview {
		t.Fatalf("poisoned future/invalid timestamp overrode note_1: %+v", afterPoison)
	}
}
