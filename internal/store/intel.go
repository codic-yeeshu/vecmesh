package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	sqlite_vec "github.com/asg017/sqlite-vec-go-bindings/cgo"

	"github.com/codic-yeeshu/vecmesh/internal/curated"
)

const schemaV2 = `
CREATE TABLE IF NOT EXISTS features (
	id               TEXT PRIMARY KEY,
	domain           TEXT NOT NULL,
	title            TEXT NOT NULL,
	summary_md       TEXT NOT NULL,
	entry_files_json TEXT NOT NULL DEFAULT '[]',
	updated_sha      TEXT NOT NULL,
	updated_at       TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS commit_log (
	sha                   TEXT PRIMARY KEY,
	parent_sha            TEXT NOT NULL DEFAULT '',
	author                TEXT NOT NULL DEFAULT '',
	committed_at          TEXT NOT NULL,
	title                 TEXT NOT NULL,
	impact_summary_md     TEXT NOT NULL,
	affected_modules_json TEXT NOT NULL DEFAULT '[]'
);
CREATE INDEX IF NOT EXISTS idx_commit_log_time ON commit_log(committed_at DESC);

CREATE TABLE IF NOT EXISTS agent_notes (
	id                TEXT PRIMARY KEY,
	scope             TEXT NOT NULL,
	title             TEXT NOT NULL,
	body_md           TEXT NOT NULL,
	pinned_files_json TEXT NOT NULL DEFAULT '[]',
	status            TEXT NOT NULL,
	updated_at        TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_agent_notes_status ON agent_notes(status);
`

type ChunkVector struct {
	ChunkID   int64
	Embedding []float32
}

type FeatureRecord struct {
	ID         string
	Domain     string
	Title      string
	SummaryMD  string
	EntryFiles []string
	UpdatedSHA string
	UpdatedAt  string
}

type CommitRecord struct {
	SHA             string
	ParentSHA       string
	Author          string
	CommittedAt     string
	Title           string
	ImpactSummaryMD string
	AffectedModules []string
}

type SearchMeta struct {
	Mode           string // "hybrid" | "fts5"
	DegradedReason string
}

func (s *Store) hasTable(ctx context.Context, name string) bool {
	var found string
	err := s.db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&found)
	return err == nil && found == name
}

// RecreateVecTable drops and rebuilds chunks_vec for a new embedding model/dimension (ADR-007).
func (s *Store) RecreateVecTable(ctx context.Context, provider, model string, dims int) error {
	if dims <= 0 {
		return fmt.Errorf("invalid embedding dims %d", dims)
	}
	if _, err := s.db.ExecContext(ctx, `DROP TABLE IF EXISTS chunks_vec`); err != nil {
		return fmt.Errorf("drop chunks_vec: %w", err)
	}
	if err := s.EnsureVecTable(ctx, dims); err != nil {
		return err
	}
	if err := s.SetMeta(ctx, "embedding_provider", provider); err != nil {
		return err
	}
	return s.SetMeta(ctx, "embedding_model", model)
}

func (s *Store) EnsureVecSpace(ctx context.Context, provider, model string, dims int) error {
	if !s.HasVecTable(ctx) {
		return s.RecreateVecTable(ctx, provider, model, dims)
	}
	curModel, _ := s.GetMeta(ctx, "embedding_model")
	curDims, _ := s.GetMeta(ctx, "embedding_dims")
	if curModel != "" && (curModel != model || curDims != strconv.Itoa(dims)) {
		return fmt.Errorf("embedding space mismatch (db=%s/%s, config=%s/%d); run 'vecmesh reembed'", curModel, curDims, model, dims)
	}
	if curModel == "" {
		if err := s.SetMeta(ctx, "embedding_provider", provider); err != nil {
			return err
		}
		if err := s.SetMeta(ctx, "embedding_model", model); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) UpsertChunkVectors(ctx context.Context, items []ChunkVector) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin vector upsert: %w", err)
	}
	defer tx.Rollback()

	for _, it := range items {
		blob, err := sqlite_vec.SerializeFloat32(it.Embedding)
		if err != nil {
			return fmt.Errorf("serialize chunk %d vector: %w", it.ChunkID, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM chunks_vec WHERE chunk_id = ?`, it.ChunkID); err != nil {
			return fmt.Errorf("delete old chunk_vec %d: %w", it.ChunkID, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO chunks_vec(chunk_id, embedding) VALUES (?, ?)`, it.ChunkID, blob); err != nil {
			return fmt.Errorf("insert chunk_vec %d: %w", it.ChunkID, err)
		}
	}
	return tx.Commit()
}

// UnembeddedChunks returns up to limit chunks that do not yet have a vector in chunks_vec.
func (s *Store) UnembeddedChunks(ctx context.Context, limit int) ([]ChunkRecord, error) {
	if limit <= 0 {
		limit = 64
	}
	q := `SELECT id, file_path, COALESCE(symbol_id, 0), content_hash, start_line, end_line, text
	      FROM chunks ORDER BY id ASC LIMIT ?`
	if s.HasVecTable(ctx) {
		q = `SELECT c.id, c.file_path, COALESCE(c.symbol_id, 0), c.content_hash, c.start_line, c.end_line, c.text
		     FROM chunks c
		     WHERE c.id NOT IN (SELECT chunk_id FROM chunks_vec)
		     ORDER BY c.id ASC LIMIT ?`
	}
	rows, err := s.db.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, fmt.Errorf("list unembedded chunks: %w", err)
	}
	defer rows.Close()
	var out []ChunkRecord
	for rows.Next() {
		var c ChunkRecord
		if err := rows.Scan(&c.ID, &c.FilePath, &c.SymbolID, &c.ContentHash, &c.StartLine, &c.EndLine, &c.Text); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SearchHybrid combines FTS5 BM25 and sqlite-vec KNN using Reciprocal Rank Fusion (RRF),
// degrading gracefully to FTS5-only if vectors are unavailable or the embedding model mismatches (ADR-007).
func (s *Store) SearchHybrid(ctx context.Context, rawQuery string, queryVec []float32, expectModel string, expectDims int, limit int) ([]SearchHit, SearchMeta, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	pool := limit * 3
	if pool < 20 {
		pool = 20
	}

	ftsHits, err := s.SearchFTS(ctx, rawQuery, pool)
	if err != nil {
		return nil, SearchMeta{Mode: "fts5"}, err
	}

	if len(queryVec) == 0 {
		return trimHits(ftsHits, limit), SearchMeta{Mode: "fts5"}, nil
	}
	if !s.HasVecTable(ctx) {
		return trimHits(ftsHits, limit), SearchMeta{Mode: "fts5", DegradedReason: "vectors not indexed yet"}, nil
	}
	dbModel, _ := s.GetMeta(ctx, "embedding_model")
	dbDims, _ := s.GetMeta(ctx, "embedding_dims")
	if dbModel != "" && expectModel != "" && (dbModel != expectModel || (expectDims > 0 && dbDims != strconv.Itoa(expectDims))) {
		reason := fmt.Sprintf("embedding mismatch (db=%s/%s, config=%s/%d — run 'vecmesh reembed')", dbModel, dbDims, expectModel, expectDims)
		return trimHits(ftsHits, limit), SearchMeta{Mode: "fts5", DegradedReason: reason}, nil
	}

	vecHits, err := s.searchVec(ctx, queryVec, pool)
	if err != nil {
		return trimHits(ftsHits, limit), SearchMeta{Mode: "fts5", DegradedReason: "vector query failed: " + err.Error()}, nil
	}
	if len(vecHits) == 0 {
		return trimHits(ftsHits, limit), SearchMeta{Mode: "fts5", DegradedReason: "chunks_vec is empty"}, nil
	}

	const rrfK = 60.0
	scores := make(map[int64]float64, len(ftsHits)+len(vecHits))
	byID := make(map[int64]SearchHit, len(ftsHits)+len(vecHits))
	qLower := strings.ToLower(strings.TrimSpace(rawQuery))

	for rank, h := range ftsHits {
		byID[h.ChunkID] = h
		bonus := 0.0
		// Preserve exact symbol definition priority in hybrid fusion.
		symLower := strings.ToLower(h.SymbolName)
		if qLower != "" && (symLower == qLower || strings.HasSuffix(symLower, "."+qLower)) {
			bonus = 0.02
		}
		scores[h.ChunkID] += 1.0/(rrfK+float64(rank+1)) + bonus
	}
	for rank, h := range vecHits {
		if _, ok := byID[h.ChunkID]; !ok {
			byID[h.ChunkID] = h
		}
		scores[h.ChunkID] += 1.0 / (rrfK + float64(rank+1))
	}

	fused := make([]SearchHit, 0, len(byID))
	for id, h := range byID {
		h.Score = scores[id]
		fused = append(fused, h)
	}
	sort.Slice(fused, func(i, j int) bool {
		if fused[i].Score != fused[j].Score {
			return fused[i].Score > fused[j].Score
		}
		return fused[i].ChunkID < fused[j].ChunkID
	})
	return trimHits(fused, limit), SearchMeta{Mode: "hybrid"}, nil
}

func (s *Store) searchVec(ctx context.Context, queryVec []float32, k int) ([]SearchHit, error) {
	blob, err := sqlite_vec.SerializeFloat32(queryVec)
	if err != nil {
		return nil, fmt.Errorf("serialize query vector: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT v.chunk_id, c.file_path, c.start_line, c.end_line,
		       COALESCE(sym.qualified, sym.name, ''),
		       COALESCE(sym.kind, ''),
		       COALESCE(sym.signature, ''),
		       c.text,
		       v.distance
		FROM chunks_vec v
		JOIN chunks c ON c.id = v.chunk_id
		LEFT JOIN symbols sym ON sym.id = c.symbol_id
		WHERE v.embedding MATCH ? AND k = ?
		ORDER BY v.distance ASC`, blob, k)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SearchHit
	for rows.Next() {
		var h SearchHit
		if err := rows.Scan(&h.ChunkID, &h.FilePath, &h.StartLine, &h.EndLine,
			&h.SymbolName, &h.SymbolKind, &h.Signature, &h.Snippet, &h.Score); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func trimHits(hits []SearchHit, limit int) []SearchHit {
	if len(hits) > limit {
		return hits[:limit]
	}
	return hits
}

func (s *Store) FileHashes(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path, content_hash FROM files`)
	if err != nil {
		return nil, fmt.Errorf("read file hashes: %w", err)
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var p, h string
		if err := rows.Scan(&p, &h); err != nil {
			return nil, err
		}
		out[p] = h
	}
	return out, rows.Err()
}

func (s *Store) UpsertFeature(ctx context.Context, f FeatureRecord) error {
	if f.UpdatedAt == "" {
		f.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	filesJSON, err := json.Marshal(f.EntryFiles)
	if err != nil {
		return fmt.Errorf("marshal feature entry_files: %w", err)
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO features(id, domain, title, summary_md, entry_files_json, updated_sha, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   domain = excluded.domain,
		   title = excluded.title,
		   summary_md = excluded.summary_md,
		   entry_files_json = excluded.entry_files_json,
		   updated_sha = excluded.updated_sha,
		   updated_at = excluded.updated_at`,
		f.ID, f.Domain, f.Title, f.SummaryMD, string(filesJSON), f.UpdatedSHA, f.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert feature %s: %w", f.ID, err)
	}
	return nil
}

func (s *Store) FindFeatures(ctx context.Context, query string, limit int) ([]FeatureRecord, error) {
	if !s.hasTable(ctx, "features") {
		return nil, nil
	}
	if limit <= 0 {
		limit = 5
	}
	q := strings.TrimSpace(query)
	var (
		rows interface {
			Next() bool
			Scan(...any) error
			Close() error
			Err() error
		}
		err error
	)
	if q == "" {
		rows, err = s.db.QueryContext(ctx,
			`SELECT id, domain, title, summary_md, entry_files_json, updated_sha, updated_at
			 FROM features ORDER BY domain ASC LIMIT ?`, limit)
	} else {
		pat := "%" + escapeLike(strings.ToLower(q)) + "%"
		rows, err = s.db.QueryContext(ctx,
			`SELECT id, domain, title, summary_md, entry_files_json, updated_sha, updated_at
			 FROM features
			 WHERE LOWER(id) LIKE ? ESCAPE '\'
			    OR LOWER(domain) LIKE ? ESCAPE '\'
			    OR LOWER(title) LIKE ? ESCAPE '\'
			    OR LOWER(summary_md) LIKE ? ESCAPE '\'
			    OR LOWER(entry_files_json) LIKE ? ESCAPE '\'
			 ORDER BY CASE WHEN LOWER(domain) = ? OR LOWER(id) = ? THEN 0 ELSE 1 END, updated_at DESC
			 LIMIT ?`,
			pat, pat, pat, pat, pat, strings.ToLower(q), strings.ToLower(q), limit)
	}
	if err != nil {
		return nil, fmt.Errorf("find features %q: %w", query, err)
	}
	defer rows.Close()

	var out []FeatureRecord
	for rows.Next() {
		var f FeatureRecord
		var filesJSON string
		if err := rows.Scan(&f.ID, &f.Domain, &f.Title, &f.SummaryMD, &filesJSON, &f.UpdatedSHA, &f.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(filesJSON), &f.EntryFiles)
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) UpsertCommitLog(ctx context.Context, c CommitRecord) error {
	modsJSON, err := json.Marshal(c.AffectedModules)
	if err != nil {
		return fmt.Errorf("marshal affected_modules: %w", err)
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO commit_log(sha, parent_sha, author, committed_at, title, impact_summary_md, affected_modules_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(sha) DO UPDATE SET
		   impact_summary_md = excluded.impact_summary_md,
		   affected_modules_json = excluded.affected_modules_json`,
		c.SHA, c.ParentSHA, c.Author, c.CommittedAt, c.Title, c.ImpactSummaryMD, string(modsJSON),
	)
	if err != nil {
		return fmt.Errorf("upsert commit_log %s: %w", c.SHA, err)
	}
	return nil
}

func (s *Store) RecentCommits(ctx context.Context, moduleFilter string, limit int) ([]CommitRecord, error) {
	if !s.hasTable(ctx, "commit_log") {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}
	var (
		rows interface {
			Next() bool
			Scan(...any) error
			Close() error
			Err() error
		}
		err error
	)
	if strings.TrimSpace(moduleFilter) == "" {
		rows, err = s.db.QueryContext(ctx,
			`SELECT sha, parent_sha, author, committed_at, title, impact_summary_md, affected_modules_json
			 FROM commit_log ORDER BY committed_at DESC LIMIT ?`, limit)
	} else {
		pat := "%" + escapeLike(strings.ToLower(strings.TrimSpace(moduleFilter))) + "%"
		rows, err = s.db.QueryContext(ctx,
			`SELECT sha, parent_sha, author, committed_at, title, impact_summary_md, affected_modules_json
			 FROM commit_log
			 WHERE LOWER(affected_modules_json) LIKE ? ESCAPE '\'
			    OR LOWER(title) LIKE ? ESCAPE '\'
			    OR LOWER(impact_summary_md) LIKE ? ESCAPE '\'
			 ORDER BY committed_at DESC LIMIT ?`, pat, pat, pat, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("recent commits: %w", err)
	}
	defer rows.Close()

	var out []CommitRecord
	for rows.Next() {
		var c CommitRecord
		var modsJSON string
		if err := rows.Scan(&c.SHA, &c.ParentSHA, &c.Author, &c.CommittedAt, &c.Title, &c.ImpactSummaryMD, &modsJSON); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(modsJSON), &c.AffectedModules)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) UpsertAgentNote(ctx context.Context, n curated.Note) error {
	pinnedJSON, err := json.Marshal(n.PinnedFiles)
	if err != nil {
		return fmt.Errorf("marshal pinned_files: %w", err)
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO agent_notes(id, scope, title, body_md, pinned_files_json, status, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   scope = excluded.scope,
		   title = excluded.title,
		   body_md = excluded.body_md,
		   pinned_files_json = excluded.pinned_files_json,
		   status = excluded.status,
		   updated_at = excluded.updated_at`,
		n.ID, n.Scope, n.Title, n.BodyMD, string(pinnedJSON), n.Status, n.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert agent_note %s: %w", n.ID, err)
	}
	return nil
}

func (s *Store) MaterializeNotes(ctx context.Context, repoName string, notes []curated.Note) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin materialize notes: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_notes`); err != nil {
		return fmt.Errorf("clear agent_notes: %w", err)
	}
	for _, n := range notes {
		if n.Deleted || (n.Repo != "" && n.Repo != repoName) {
			continue
		}
		pinnedJSON, err := json.Marshal(n.PinnedFiles)
		if err != nil {
			return fmt.Errorf("marshal pinned_files for %s: %w", n.ID, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO agent_notes(id, scope, title, body_md, pinned_files_json, status, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			n.ID, n.Scope, n.Title, n.BodyMD, string(pinnedJSON), n.Status, n.UpdatedAt,
		); err != nil {
			return fmt.Errorf("insert agent_note %s: %w", n.ID, err)
		}
	}
	return tx.Commit()
}

func (s *Store) FindAgentNotes(ctx context.Context, query string, limit int) ([]curated.Note, error) {
	if !s.hasTable(ctx, "agent_notes") {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}
	q := strings.TrimSpace(query)
	var (
		rows interface {
			Next() bool
			Scan(...any) error
			Close() error
			Err() error
		}
		err error
	)
	if q == "" {
		rows, err = s.db.QueryContext(ctx,
			`SELECT id, scope, title, body_md, pinned_files_json, status, updated_at
			 FROM agent_notes ORDER BY CASE status WHEN 'verified' THEN 0 WHEN 'needs_review' THEN 1 ELSE 2 END, updated_at DESC LIMIT ?`, limit)
	} else {
		pat := "%" + escapeLike(strings.ToLower(q)) + "%"
		rows, err = s.db.QueryContext(ctx,
			`SELECT id, scope, title, body_md, pinned_files_json, status, updated_at
			 FROM agent_notes
			 WHERE LOWER(title) LIKE ? ESCAPE '\'
			    OR LOWER(body_md) LIKE ? ESCAPE '\'
			    OR LOWER(pinned_files_json) LIKE ? ESCAPE '\'
			 ORDER BY CASE status WHEN 'verified' THEN 0 WHEN 'needs_review' THEN 1 ELSE 2 END, updated_at DESC
			 LIMIT ?`, pat, pat, pat, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("find agent notes: %w", err)
	}
	defer rows.Close()

	var out []curated.Note
	for rows.Next() {
		var n curated.Note
		var pinnedJSON string
		if err := rows.Scan(&n.ID, &n.Scope, &n.Title, &n.BodyMD, &pinnedJSON, &n.Status, &n.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(pinnedJSON), &n.PinnedFiles)
		out = append(out, n)
	}
	return out, rows.Err()
}

// TokensUsedToday sums sync_jobs.tokens_used updated on the current UTC date.
// Returns an error on query failure so callers fail closed on daily_token_budget checks.
func (s *Store) TokensUsedToday(ctx context.Context) (int, error) {
	todayPrefix := time.Now().UTC().Format("2006-01-02") + "%"
	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(tokens_used), 0) FROM sync_jobs WHERE updated_at LIKE ?`, todayPrefix).Scan(&total); err != nil {
		return 0, fmt.Errorf("query daily token usage: %w", err)
	}
	return total, nil
}
