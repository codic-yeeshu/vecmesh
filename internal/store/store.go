package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	sqlite_vec "github.com/asg017/sqlite-vec-go-bindings/cgo"
	_ "github.com/mattn/go-sqlite3"
)

const SchemaVersion = "3"

func init() {
	sqlite_vec.Auto()
}

type Store struct {
	db       *sql.DB
	path     string
	readOnly bool
}

type FileRecord struct {
	Path          string
	ContentHash   string
	Language      string
	SizeBytes     int
	LastCommitSHA string
}

type SymbolRecord struct {
	ID        int64
	FilePath  string
	Name      string
	Qualified string
	Kind      string
	Signature string
	StartLine int
	EndLine   int
	Exported  bool
}

type EdgeRecord struct {
	SrcSymbolIndex int    // index into the file's Symbols slice during ingestion
	SrcSymbolID    int64  // populated on read
	DstSymbolID    int64  // 0 if unresolved
	DstName        string // callee name or import target
	EdgeType       string // CALLS|IMPORTS|IMPLEMENTS|RENDERS|QUERIES_TABLE
	FilePath       string
	Line           int
}

type ChunkRecord struct {
	ID          int64
	FilePath    string
	SymbolIndex int   // -1 if file-level chunk, else index into file's Symbols slice
	SymbolID    int64 // populated on read
	ContentHash string
	StartLine   int
	EndLine     int
	Text        string
}

type SyncJob struct {
	JobID      string
	Stage      string
	Cursor     string
	Status     string
	TokensUsed int
	LastError  string
	UpdatedAt  string
}

type RepoStats struct {
	FileCount         int
	SymbolCount       int
	EdgeCount         int
	ResolvedEdges     int
	ChunkCount        int
	VecCount          int
	FeatureCount      int
	CommitCount       int
	ContractCount     int
	NoteCount         int
	StaleNoteCount    int
	HasVecTable       bool
	LastASTSHA        string
	LastSummarySHA    string
	EmbeddingProvider string
	EmbeddingModel    string
	EmbeddingDims     string
	Branch            string
}

const schemaV1 = `
CREATE TABLE IF NOT EXISTS meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS files (
	path            TEXT PRIMARY KEY,
	content_hash    TEXT NOT NULL,
	language        TEXT NOT NULL,
	size_bytes      INTEGER NOT NULL,
	last_commit_sha TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS symbols (
	id          INTEGER PRIMARY KEY,
	file_path   TEXT NOT NULL REFERENCES files(path) ON DELETE CASCADE,
	name        TEXT NOT NULL,
	qualified   TEXT NOT NULL,
	kind        TEXT NOT NULL,
	signature   TEXT NOT NULL DEFAULT '',
	start_line  INTEGER NOT NULL,
	end_line    INTEGER NOT NULL,
	exported    INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_symbols_file ON symbols(file_path);
CREATE INDEX IF NOT EXISTS idx_symbols_name ON symbols(name);
CREATE INDEX IF NOT EXISTS idx_symbols_qualified ON symbols(qualified);

CREATE TABLE IF NOT EXISTS edges (
	id            INTEGER PRIMARY KEY,
	src_symbol_id INTEGER NOT NULL REFERENCES symbols(id) ON DELETE CASCADE,
	dst_symbol_id INTEGER,
	dst_name      TEXT NOT NULL,
	edge_type     TEXT NOT NULL,
	file_path     TEXT NOT NULL,
	line          INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_edges_src ON edges(src_symbol_id);
CREATE INDEX IF NOT EXISTS idx_edges_dst ON edges(dst_symbol_id);
CREATE INDEX IF NOT EXISTS idx_edges_dst_name ON edges(dst_name);

CREATE TABLE IF NOT EXISTS chunks (
	id            INTEGER PRIMARY KEY,
	file_path     TEXT NOT NULL REFERENCES files(path) ON DELETE CASCADE,
	symbol_id     INTEGER REFERENCES symbols(id) ON DELETE SET NULL,
	content_hash  TEXT NOT NULL,
	start_line    INTEGER NOT NULL,
	end_line      INTEGER NOT NULL,
	text          TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_chunks_file ON chunks(file_path);
CREATE INDEX IF NOT EXISTS idx_chunks_hash ON chunks(content_hash);

CREATE VIRTUAL TABLE IF NOT EXISTS chunks_fts USING fts5(
	file_path, text, content='chunks', content_rowid='id'
);

CREATE TRIGGER IF NOT EXISTS chunks_ai AFTER INSERT ON chunks BEGIN
	INSERT INTO chunks_fts(rowid, file_path, text) VALUES (new.id, new.file_path, new.text);
END;

CREATE TRIGGER IF NOT EXISTS chunks_ad AFTER DELETE ON chunks BEGIN
	INSERT INTO chunks_fts(chunks_fts, rowid, file_path, text) VALUES ('delete', old.id, old.file_path, old.text);
END;

CREATE TRIGGER IF NOT EXISTS chunks_au AFTER UPDATE ON chunks BEGIN
	INSERT INTO chunks_fts(chunks_fts, rowid, file_path, text) VALUES ('delete', old.id, old.file_path, old.text);
	INSERT INTO chunks_fts(rowid, file_path, text) VALUES (new.id, new.file_path, new.text);
END;

CREATE TABLE IF NOT EXISTS sync_jobs (
	job_id       TEXT PRIMARY KEY,
	stage        TEXT NOT NULL,
	cursor       TEXT NOT NULL DEFAULT '',
	status       TEXT NOT NULL,
	tokens_used  INTEGER NOT NULL DEFAULT 0,
	last_error   TEXT NOT NULL DEFAULT '',
	updated_at   TEXT NOT NULL
);
`

// Open opens (or creates) a writable per-repo SQLite store and runs schema migrations.
func Open(ctx context.Context, dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	// Pre-create DB file with owner-only permissions (0600) so indexed source is never world-readable.
	if f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_RDWR, 0o600); err == nil {
		_ = f.Close()
	}
	_ = os.Chmod(dbPath, 0o600)

	dsn := sqliteDSN(dbPath, false)
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", dbPath, err)
	}
	// Single writer connection prevents SQLITE_BUSY under concurrent goroutines.
	db.SetMaxOpenConns(1)

	if err := applyPragmas(ctx, db, false); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.ExecContext(ctx, schemaV1); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema v1 in %s: %w", dbPath, err)
	}
	if _, err := db.ExecContext(ctx, schemaV2); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema v2 in %s: %w", dbPath, err)
	}
	if _, err := db.ExecContext(ctx, schemaV3); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema v3 in %s: %w", dbPath, err)
	}
	_ = os.Chmod(dbPath, 0o600)
	_ = os.Chmod(dbPath+"-wal", 0o600)
	_ = os.Chmod(dbPath+"-shm", 0o600)

	s := &Store{db: db, path: dbPath}
	if err := s.SetMeta(ctx, "schema_version", SchemaVersion); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// OpenReadOnly opens an existing repo DB in strict read-only mode (for `vecmesh mcp`).
func OpenReadOnly(ctx context.Context, dbPath string) (*Store, error) {
	if _, err := os.Stat(dbPath); err != nil {
		return nil, fmt.Errorf("repo db not found at %s: %w", dbPath, err)
	}
	dsn := sqliteDSN(dbPath, true)
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite ro %s: %w", dbPath, err)
	}
	db.SetMaxOpenConns(4)
	if err := applyPragmas(ctx, db, true); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, path: dbPath, readOnly: true}, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// VacuumInto writes a read-consistent, compacted single-file SQLite snapshot to dstPath (ADR-010).
func (s *Store) VacuumInto(ctx context.Context, dstPath string) error {
	if dstPath == "" {
		return errors.New("vacuum destination path is required")
	}
	_ = os.Remove(dstPath)
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, dstPath); err != nil {
		return fmt.Errorf("vacuum into %s: %w", dstPath, err)
	}
	_ = os.Chmod(dstPath, 0o600)
	return nil
}

func (s *Store) DB() *sql.DB { return s.db }

func sqliteDSN(dbPath string, readOnly bool) string {
	u := url.URL{Scheme: "file", Path: dbPath}
	q := u.Query()
	q.Set("_foreign_keys", "on")
	q.Set("_busy_timeout", "5000")
	if readOnly {
		q.Set("mode", "ro")
	} else {
		q.Set("_journal_mode", "WAL")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func applyPragmas(ctx context.Context, db *sql.DB, readOnly bool) error {
	pragmas := []string{
		"PRAGMA foreign_keys = ON;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA mmap_size = 67108864;",
	}
	if !readOnly {
		pragmas = append(pragmas, "PRAGMA journal_mode = WAL;", "PRAGMA synchronous = NORMAL;")
	}
	for _, p := range pragmas {
		if _, err := db.ExecContext(ctx, p); err != nil {
			return fmt.Errorf("exec %s: %w", p, err)
		}
	}
	return nil
}

func (s *Store) GetMeta(ctx context.Context, key string) (string, error) {
	var val string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get meta %q: %w", key, err)
	}
	return val, nil
}

func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, value,
	)
	if err != nil {
		return fmt.Errorf("set meta %q: %w", key, err)
	}
	return nil
}

// EnsureVecTable creates chunks_vec for the specified embedding dimension using sqlite-vec.
func (s *Store) EnsureVecTable(ctx context.Context, dims int) error {
	if dims <= 0 {
		return fmt.Errorf("invalid embedding dims %d", dims)
	}
	ddl := fmt.Sprintf(`CREATE VIRTUAL TABLE IF NOT EXISTS chunks_vec USING vec0(chunk_id INTEGER PRIMARY KEY, embedding float[%d])`, dims)
	if _, err := s.db.ExecContext(ctx, ddl); err != nil {
		return fmt.Errorf("create chunks_vec(%d): %w", dims, err)
	}
	return s.SetMeta(ctx, "embedding_dims", strconv.Itoa(dims))
}

func (s *Store) HasVecTable(ctx context.Context) bool {
	var name string
	err := s.db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name='chunks_vec'`).Scan(&name)
	return err == nil && name == "chunks_vec"
}

// Tx provides batched transactional ingestion for files, symbols, edges, and chunks.
type Tx struct {
	tx     *sql.Tx
	hasVec bool
}

func (s *Store) BeginTx(ctx context.Context) (*Tx, error) {
	hasVec := s.HasVecTable(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	return &Tx{tx: tx, hasVec: hasVec}, nil
}

func (t *Tx) Commit() error   { return t.tx.Commit() }
func (t *Tx) Rollback() error { return t.tx.Rollback() }

// DeleteFile tombstones a file and all cascaded symbols, edges, chunks, FTS5 rows, and vector rows.
func (t *Tx) DeleteFile(ctx context.Context, filePath string) error {
	// Clear incoming edges pointing to symbols in this file so they don't hold stale dst_symbol_id.
	if _, err := t.tx.ExecContext(ctx,
		`UPDATE edges SET dst_symbol_id = NULL WHERE dst_symbol_id IN (SELECT id FROM symbols WHERE file_path = ?)`,
		filePath,
	); err != nil {
		return fmt.Errorf("clear incoming edges for %s: %w", filePath, err)
	}
	if t.hasVec {
		if _, err := t.tx.ExecContext(ctx,
			`DELETE FROM chunks_vec WHERE chunk_id IN (SELECT id FROM chunks WHERE file_path = ?)`,
			filePath,
		); err != nil {
			return fmt.Errorf("delete chunks_vec for %s: %w", filePath, err)
		}
	}
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM files WHERE path = ?`, filePath); err != nil {
		return fmt.Errorf("delete file %s: %w", filePath, err)
	}
	return nil
}

// ReplaceFile atomically replaces a file's indexed symbols, edges, and chunks inside the current tx.
func (t *Tx) ReplaceFile(ctx context.Context, file FileRecord, symbols []SymbolRecord, edges []EdgeRecord, chunks []ChunkRecord) error {
	if err := t.DeleteFile(ctx, file.Path); err != nil {
		return err
	}

	if _, err := t.tx.ExecContext(ctx,
		`INSERT INTO files(path, content_hash, language, size_bytes, last_commit_sha) VALUES (?, ?, ?, ?, ?)`,
		file.Path, file.ContentHash, file.Language, file.SizeBytes, file.LastCommitSHA,
	); err != nil {
		return fmt.Errorf("insert file %s: %w", file.Path, err)
	}

	symIDs := make([]int64, len(symbols))
	for i, sym := range symbols {
		exp := 0
		if sym.Exported {
			exp = 1
		}
		res, err := t.tx.ExecContext(ctx,
			`INSERT INTO symbols(file_path, name, qualified, kind, signature, start_line, end_line, exported)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			file.Path, sym.Name, sym.Qualified, sym.Kind, sym.Signature, sym.StartLine, sym.EndLine, exp,
		)
		if err != nil {
			return fmt.Errorf("insert symbol %s in %s: %w", sym.Name, file.Path, err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("symbol last insert id: %w", err)
		}
		symIDs[i] = id
	}

	for _, e := range edges {
		if e.SrcSymbolIndex < 0 || e.SrcSymbolIndex >= len(symIDs) {
			continue
		}
		if _, err := t.tx.ExecContext(ctx,
			`INSERT INTO edges(src_symbol_id, dst_symbol_id, dst_name, edge_type, file_path, line)
			 VALUES (?, NULL, ?, ?, ?, ?)`,
			symIDs[e.SrcSymbolIndex], e.DstName, e.EdgeType, file.Path, e.Line,
		); err != nil {
			return fmt.Errorf("insert edge %s in %s: %w", e.DstName, file.Path, err)
		}
	}

	for _, ch := range chunks {
		var symID any
		if ch.SymbolIndex >= 0 && ch.SymbolIndex < len(symIDs) {
			symID = symIDs[ch.SymbolIndex]
		}
		if _, err := t.tx.ExecContext(ctx,
			`INSERT INTO chunks(file_path, symbol_id, content_hash, start_line, end_line, text)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			file.Path, symID, ch.ContentHash, ch.StartLine, ch.EndLine, ch.Text,
		); err != nil {
			return fmt.Errorf("insert chunk in %s: %w", file.Path, err)
		}
	}
	return nil
}

// ResolveEdges links unresolved edges.dst_name to matching symbols.id (preferring same-file, then unique repo-wide match).
// shortcut: simple name/qualified matching without full type inference; upgrade when language LSP or import-scoped resolution is needed.
func (s *Store) ResolveEdges(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin resolve edges: %w", err)
	}
	defer tx.Rollback()

	stmts := []string{
		// 1. Prefer exact symbol match within the same file.
		`UPDATE edges
		 SET dst_symbol_id = (
		     SELECT s.id FROM symbols s
		     WHERE s.file_path = edges.file_path
		       AND (s.name = edges.dst_name OR s.qualified = edges.dst_name)
		       AND s.id != edges.src_symbol_id
		     LIMIT 1
		 )
		 WHERE dst_symbol_id IS NULL AND edge_type != 'IMPORTS'`,

		// 2. Match exact qualified name anywhere in the repo.
		`UPDATE edges
		 SET dst_symbol_id = (
		     SELECT s.id FROM symbols s
		     WHERE s.qualified = edges.dst_name AND s.id != edges.src_symbol_id
		     ORDER BY s.exported DESC, s.id ASC
		     LIMIT 1
		 )
		 WHERE dst_symbol_id IS NULL AND edge_type != 'IMPORTS'`,

		// 3. Match short symbol name when unambiguous or uniquely exported across the repo.
		`UPDATE edges
		 SET dst_symbol_id = (
		     SELECT s.id FROM symbols s
		     WHERE s.name = edges.dst_name AND s.id != edges.src_symbol_id
		     ORDER BY s.exported DESC, s.id ASC
		     LIMIT 1
		 )
		 WHERE dst_symbol_id IS NULL
		   AND edge_type != 'IMPORTS'
		   AND (SELECT COUNT(*) FROM symbols s WHERE s.name = edges.dst_name AND s.id != edges.src_symbol_id) <= 3`,
	}

	for _, q := range stmts {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("resolve edges: %w", err)
		}
	}
	return tx.Commit()
}

func (s *Store) UpsertSyncJob(ctx context.Context, job SyncJob) error {
	if job.UpdatedAt == "" {
		job.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sync_jobs(job_id, stage, cursor, status, tokens_used, last_error, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(job_id) DO UPDATE SET
		   stage = excluded.stage,
		   cursor = excluded.cursor,
		   status = excluded.status,
		   tokens_used = excluded.tokens_used,
		   last_error = excluded.last_error,
		   updated_at = excluded.updated_at`,
		job.JobID, job.Stage, job.Cursor, job.Status, job.TokensUsed, job.LastError, job.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert sync job %s: %w", job.JobID, err)
	}
	return nil
}

func (s *Store) ListSyncJobs(ctx context.Context, limit int) ([]SyncJob, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT job_id, stage, cursor, status, tokens_used, last_error, updated_at
		 FROM sync_jobs ORDER BY updated_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list sync jobs: %w", err)
	}
	defer rows.Close()
	var jobs []SyncJob
	for rows.Next() {
		var j SyncJob
		if err := rows.Scan(&j.JobID, &j.Stage, &j.Cursor, &j.Status, &j.TokensUsed, &j.LastError, &j.UpdatedAt); err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (s *Store) Stats(ctx context.Context) (RepoStats, error) {
	var st RepoStats
	queries := []struct {
		sql string
		dst *int
	}{
		{`SELECT COUNT(*) FROM files`, &st.FileCount},
		{`SELECT COUNT(*) FROM symbols`, &st.SymbolCount},
		{`SELECT COUNT(*) FROM edges`, &st.EdgeCount},
		{`SELECT COUNT(*) FROM edges WHERE dst_symbol_id IS NOT NULL`, &st.ResolvedEdges},
		{`SELECT COUNT(*) FROM chunks`, &st.ChunkCount},
	}
	for _, q := range queries {
		if err := s.db.QueryRowContext(ctx, q.sql).Scan(q.dst); err != nil {
			return st, fmt.Errorf("stats %s: %w", q.sql, err)
		}
	}
	st.HasVecTable = s.HasVecTable(ctx)
	if st.HasVecTable {
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chunks_vec`).Scan(&st.VecCount)
	}
	if s.hasTable(ctx, "features") {
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM features`).Scan(&st.FeatureCount)
	}
	if s.hasTable(ctx, "commit_log") {
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM commit_log`).Scan(&st.CommitCount)
	}
	if s.hasTable(ctx, "contracts") {
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM contracts`).Scan(&st.ContractCount)
	}
	if s.hasTable(ctx, "agent_notes") {
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_notes`).Scan(&st.NoteCount)
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_notes WHERE status = 'needs_review'`).Scan(&st.StaleNoteCount)
	}
	st.LastASTSHA, _ = s.GetMeta(ctx, "last_ast_sha")
	st.LastSummarySHA, _ = s.GetMeta(ctx, "last_summary_sha")
	st.EmbeddingProvider, _ = s.GetMeta(ctx, "embedding_provider")
	st.EmbeddingModel, _ = s.GetMeta(ctx, "embedding_model")
	st.EmbeddingDims, _ = s.GetMeta(ctx, "embedding_dims")
	st.Branch, _ = s.GetMeta(ctx, "branch")
	return st, nil
}
