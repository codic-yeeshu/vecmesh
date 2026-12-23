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

func TestSearchRankingAndCalleeDedup(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "rank.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	tx, err := st.BeginTx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Long definition of TraceImpact where the name appears once.
	longDef := "func (s *Store) TraceImpact(ctx context.Context) {\n" +
		"  // line 1\n  // line 2\n  // line 3\n  // line 4\n  // line 5\n" +
		"  // line 6\n  // line 7\n  // line 8\n  // line 9\n  // line 10\n" +
		"  Helper(); Helper(); Helper()\n}"
	if err := tx.ReplaceFile(ctx,
		FileRecord{Path: "query.go", ContentHash: "hq", Language: "go", SizeBytes: len(longDef), LastCommitSHA: "s1"},
		[]SymbolRecord{
			{Name: "TraceImpact", Qualified: "store.Store.TraceImpact", Kind: "method", StartLine: 1, EndLine: 13, Exported: true},
			{Name: "Helper", Qualified: "store.Helper", Kind: "func", StartLine: 15, EndLine: 17, Exported: true},
		},
		[]EdgeRecord{
			{SrcSymbolIndex: 0, DstName: "Helper", EdgeType: "CALLS", FilePath: "query.go", Line: 11},
			{SrcSymbolIndex: 0, DstName: "Helper", EdgeType: "CALLS", FilePath: "query.go", Line: 12},
			{SrcSymbolIndex: 0, DstName: "Helper", EdgeType: "CALLS", FilePath: "query.go", Line: 13},
		},
		[]ChunkRecord{
			{SymbolIndex: 0, ContentHash: "cq1", StartLine: 1, EndLine: 13, Text: longDef},
			{SymbolIndex: 1, ContentHash: "cq2", StartLine: 15, EndLine: 17, Text: "func Helper() {}"},
		},
	); err != nil {
		t.Fatal(err)
	}
	// Short struct + handler + test that repeat TraceImpact densely (would beat longDef under raw BM25).
	if err := tx.ReplaceFile(ctx,
		FileRecord{Path: "server.go", ContentHash: "hs", Language: "go", SizeBytes: 120, LastCommitSHA: "s1"},
		[]SymbolRecord{
			{Name: "TraceImpactInput", Qualified: "mcp.TraceImpactInput", Kind: "struct", StartLine: 1, EndLine: 2, Exported: true},
			{Name: "handleTraceImpact", Qualified: "mcp.handleTraceImpact", Kind: "method", StartLine: 4, EndLine: 6, Exported: false},
		},
		nil,
		[]ChunkRecord{
			{SymbolIndex: 0, ContentHash: "cs1", StartLine: 1, EndLine: 2, Text: "type TraceImpactInput struct { TraceImpact string }"},
			{SymbolIndex: 1, ContentHash: "cs2", StartLine: 4, EndLine: 6, Text: "func handleTraceImpact() { TraceImpact(); TraceImpact() }"},
		},
	); err != nil {
		t.Fatal(err)
	}
	if err := tx.ReplaceFile(ctx,
		FileRecord{Path: "query_test.go", ContentHash: "ht", Language: "go", SizeBytes: 80, LastCommitSHA: "s1"},
		[]SymbolRecord{
			{Name: "TestTraceImpact", Qualified: "store.TestTraceImpact", Kind: "func", StartLine: 1, EndLine: 3, Exported: true},
		},
		nil,
		[]ChunkRecord{
			{SymbolIndex: 0, ContentHash: "ct1", StartLine: 1, EndLine: 3, Text: "func TestTraceImpact() { TraceImpact(); TraceImpact(); TraceImpact() }"},
		},
	); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := st.ResolveEdges(ctx); err != nil {
		t.Fatal(err)
	}

	// 1. Exact symbol definition must rank #1 despite being longer than short structs/handlers/tests.
	hits, err := st.SearchFTS(ctx, "TraceImpact", 5)
	if err != nil {
		t.Fatalf("SearchFTS: %v", err)
	}
	if len(hits) < 3 {
		t.Fatalf("expected >=3 hits, got %d", len(hits))
	}
	if hits[0].SymbolName != "store.Store.TraceImpact" {
		t.Fatalf("expected store.Store.TraceImpact ranked #1, got #1=%q (#2=%q #3=%q)",
			hits[0].SymbolName, hits[1].SymbolName, hits[2].SymbolName)
	}
	if hits[1].SymbolName != "mcp.TraceImpactInput" {
		t.Fatalf("expected prefix match TraceImpactInput #2, got %q", hits[1].SymbolName)
	}

	// 2. Downstream callees called on 3 different lines must be deduplicated to 1 row.
	imp, err := st.TraceImpact(ctx, "TraceImpact", 2)
	if err != nil {
		t.Fatalf("TraceImpact: %v", err)
	}
	if len(imp.Callees) != 1 || imp.Callees[0].Name != "Helper" {
		t.Fatalf("expected 1 deduplicated Helper callee, got %+v", imp.Callees)
	}
}
