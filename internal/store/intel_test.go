package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codic-yeeshu/vecmesh/internal/curated"
)

func TestHybridRRFAndGracefulModelMismatchFallback(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "hybrid.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	tx, err := st.BeginTx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.ReplaceFile(ctx,
		FileRecord{Path: "auth.go", ContentHash: "h1", Language: "go", SizeBytes: 60, LastCommitSHA: "s1"},
		[]SymbolRecord{{Name: "VerifyJWT", Qualified: "auth.VerifyJWT", Kind: "func", StartLine: 1, EndLine: 4, Exported: true}},
		nil,
		[]ChunkRecord{{SymbolIndex: 0, ContentHash: "c1", StartLine: 1, EndLine: 4, Text: "func VerifyJWT(tok string) error { /* signature */ }"}},
	); err != nil {
		t.Fatal(err)
	}
	if err := tx.ReplaceFile(ctx,
		FileRecord{Path: "billing.go", ContentHash: "h2", Language: "go", SizeBytes: 60, LastCommitSHA: "s1"},
		[]SymbolRecord{{Name: "ChargeInvoice", Qualified: "billing.ChargeInvoice", Kind: "func", StartLine: 1, EndLine: 4, Exported: true}},
		nil,
		[]ChunkRecord{{SymbolIndex: 0, ContentHash: "c2", StartLine: 1, EndLine: 4, Text: "func ChargeInvoice() error { /* stripe debit */ }"}},
	); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	if err := st.RecreateVecTable(ctx, "gemini", "gemini-embedding-2", 4); err != nil {
		t.Fatalf("RecreateVecTable: %v", err)
	}
	unemb, err := st.UnembeddedChunks(ctx, 10)
	if err != nil || len(unemb) != 2 {
		t.Fatalf("expected 2 unembedded chunks, got %d (err=%v)", len(unemb), err)
	}

	// auth.go -> [1,0,0,0], billing.go -> [0,1,0,0]
	if err := st.UpsertChunkVectors(ctx, []ChunkVector{
		{ChunkID: unemb[0].ID, Embedding: []float32{1, 0, 0, 0}},
		{ChunkID: unemb[1].ID, Embedding: []float32{0, 1, 0, 0}},
	}); err != nil {
		t.Fatalf("UpsertChunkVectors: %v", err)
	}

	// Semantic-only query (word "payment" not in text, but query vector matches billing.go!).
	hits, meta, err := st.SearchHybrid(ctx, "payment", []float32{0, 1, 0, 0}, "gemini-embedding-2", 4, 5)
	if err != nil {
		t.Fatalf("SearchHybrid: %v", err)
	}
	if meta.Mode != "hybrid" || len(hits) == 0 || hits[0].FilePath != "billing.go" {
		t.Fatalf("expected hybrid match on billing.go, got mode=%+v hits=%+v", meta, hits)
	}

	// Model mismatch must degrade gracefully to FTS5-only without corrupting vector math.
	ftsHits, meta2, err := st.SearchHybrid(ctx, "VerifyJWT", []float32{0, 1, 0, 0}, "nomic-embed-text", 768, 5)
	if err != nil {
		t.Fatalf("SearchHybrid mismatch: %v", err)
	}
	if meta2.Mode != "fts5" || !strings.Contains(meta2.DegradedReason, "mismatch") || len(ftsHits) != 1 || ftsHits[0].FilePath != "auth.go" {
		t.Fatalf("expected FTS5 graceful fallback on mismatch, got meta=%+v hits=%+v", meta2, ftsHits)
	}

	// Verify features, commit_log, and agent_notes storage.
	if err := st.UpsertFeature(ctx, FeatureRecord{
		ID: "billing", Domain: "billing", Title: "Billing Module", SummaryMD: "Handles Stripe charges.", EntryFiles: []string{"billing.go"}, UpdatedSHA: "s1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertCommitLog(ctx, CommitRecord{
		SHA: "s1", CommittedAt: "2026-12-23T10:00:00Z", Title: "add billing", ImpactSummaryMD: "Added Stripe charge flow.", AffectedModules: []string{"billing"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAgentNote(ctx, curated.Note{
		ID: "note_1", Scope: "repo", Title: "Stripe quirk", BodyMD: "Retries on 429.", Status: curated.StatusVerified, UpdatedAt: "2026-12-23T10:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	feats, _ := st.FindFeatures(ctx, "billing", 5)
	commits, _ := st.RecentCommits(ctx, "billing", 5)
	notes, _ := st.FindAgentNotes(ctx, "Stripe", 5)
	if len(feats) != 1 || len(commits) != 1 || len(notes) != 1 {
		t.Fatalf("expected 1 feature/commit/note, got %d/%d/%d", len(feats), len(commits), len(notes))
	}
}
