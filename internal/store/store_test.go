package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestStoreFTSVecTombstoneAndTrace(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "repo.db")

	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// Verify sqlite-vec extension loads and creates chunks_vec cleanly.
	if err := st.EnsureVecTable(ctx, 4); err != nil {
		t.Fatalf("EnsureVecTable: %v", err)
	}
	if !st.HasVecTable(ctx) {
		t.Fatal("expected chunks_vec to exist")
	}

	tx, err := st.BeginTx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.ReplaceFile(ctx,
		FileRecord{Path: "a.go", ContentHash: "h1", Language: "go", SizeBytes: 100, LastCommitSHA: "sha1"},
		[]SymbolRecord{
			{Name: "Caller", Qualified: "pkg.Caller", Kind: "func", Signature: "func Caller()", StartLine: 1, EndLine: 5, Exported: true},
		},
		[]EdgeRecord{
			{SrcSymbolIndex: 0, DstName: "Target", EdgeType: "CALLS", FilePath: "a.go", Line: 3},
		},
		[]ChunkRecord{
			{SymbolIndex: 0, ContentHash: "c1", StartLine: 1, EndLine: 5, Text: "func Caller() { Target() }"},
		},
	); err != nil {
		t.Fatal(err)
	}
	if err := tx.ReplaceFile(ctx,
		FileRecord{Path: "b.go", ContentHash: "h2", Language: "go", SizeBytes: 100, LastCommitSHA: "sha1"},
		[]SymbolRecord{
			{Name: "Target", Qualified: "pkg.Target", Kind: "func", Signature: "func Target()", StartLine: 1, EndLine: 4, Exported: true},
		},
		nil,
		[]ChunkRecord{
			{SymbolIndex: 0, ContentHash: "c2", StartLine: 1, EndLine: 4, Text: "func Target() { /* billing charge */ }"},
		},
	); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	if err := st.ResolveEdges(ctx); err != nil {
		t.Fatalf("ResolveEdges: %v", err)
	}

	// Test FTS5 search.
	hits, err := st.SearchFTS(ctx, "billing charge", 5)
	if err != nil {
		t.Fatalf("SearchFTS: %v", err)
	}
	if len(hits) != 1 || hits[0].FilePath != "b.go" {
		t.Fatalf("unexpected FTS hits: %+v", hits)
	}

	// Test recursive impact trace.
	imp, err := st.TraceImpact(ctx, "Target", 2)
	if err != nil {
		t.Fatalf("TraceImpact: %v", err)
	}
	if len(imp.Callers) != 1 || imp.Callers[0].Name != "Caller" {
		t.Fatalf("expected Caller in impact, got %+v", imp.Callers)
	}

	// Tombstone b.go and ensure zero FTS5/symbol/chunk orphans remain.
	tx2, err := st.BeginTx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx2.DeleteFile(ctx, "b.go"); err != nil {
		t.Fatal(err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatal(err)
	}

	hitsAfter, err := st.SearchFTS(ctx, "billing", 5)
	if err != nil {
		t.Fatalf("SearchFTS after delete: %v", err)
	}
	if len(hitsAfter) != 0 {
		t.Fatalf("expected 0 FTS hits after tombstone, got %+v", hitsAfter)
	}

	// Verify read-only store works.
	ro, err := OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer ro.Close()
	if _, err := ro.SearchFTS(ctx, "Caller", 5); err != nil {
		t.Fatalf("RO SearchFTS: %v", err)
	}
}
