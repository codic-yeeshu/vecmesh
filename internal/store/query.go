package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"unicode"
)

type SearchHit struct {
	ChunkID    int64
	FilePath   string
	StartLine  int
	EndLine    int
	SymbolName string
	SymbolKind string
	Signature  string
	Snippet    string
	Score      float64
}

type ImpactNode struct {
	SymbolID  int64
	Name      string
	Qualified string
	Kind      string
	FilePath  string
	StartLine int
	EndLine   int
	EdgeType  string
	CallLine  int
	Depth     int
}

type ImpactResult struct {
	Targets  []SymbolRecord
	Callers  []ImpactNode
	Callees  []ImpactNode
	Imports  []string
}

// SearchFTS runs BM25 full-text search over chunks_fts joined with chunks and symbols.
func (s *Store) SearchFTS(ctx context.Context, rawQuery string, limit int) ([]SearchHit, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	ftsQuery := sanitizeFTSQuery(rawQuery)
	if ftsQuery == "" {
		return nil, nil
	}

	qLower := strings.ToLower(strings.TrimSpace(rawQuery))
	qEsc := escapeLike(qLower)

	rows, err := s.db.QueryContext(ctx, `
		SELECT c.id, c.file_path, c.start_line, c.end_line,
		       COALESCE(sym.qualified, sym.name, ''),
		       COALESCE(sym.kind, ''),
		       COALESCE(sym.signature, ''),
		       c.text,
		       bm25(chunks_fts, 2.0, 1.0) AS score
		FROM chunks_fts
		JOIN chunks c ON c.id = chunks_fts.rowid
		LEFT JOIN symbols sym ON sym.id = c.symbol_id
		WHERE chunks_fts MATCH ?
		ORDER BY
			CASE
				WHEN LOWER(sym.name) = ? OR LOWER(sym.qualified) = ? THEN 0
				WHEN LOWER(sym.qualified) LIKE ? ESCAPE '\' THEN 1
				WHEN LOWER(sym.name) LIKE ? ESCAPE '\' THEN 2
				WHEN LOWER(sym.name) LIKE ? ESCAPE '\' THEN 3
				ELSE 4
			END ASC,
			CASE
				WHEN c.file_path LIKE '%\_test.go' ESCAPE '\'
				  OR c.file_path LIKE '%.test.%'
				  OR c.file_path LIKE '%.spec.%' THEN 1
				ELSE 0
			END ASC,
			score ASC,
			c.start_line ASC
		LIMIT ?`,
		ftsQuery,
		qLower, qLower,
		"%."+qEsc,
		qEsc+"%",
		"%"+qEsc+"%",
		limit)
	if err != nil {
		return nil, fmt.Errorf("fts search %q: %w", rawQuery, err)
	}
	defer rows.Close()

	var hits []SearchHit
	for rows.Next() {
		var h SearchHit
		if err := rows.Scan(&h.ChunkID, &h.FilePath, &h.StartLine, &h.EndLine,
			&h.SymbolName, &h.SymbolKind, &h.Signature, &h.Snippet, &h.Score); err != nil {
			return nil, err
		}
		hits = append(hits, h)
	}
	return hits, rows.Err()
}

// TraceImpact finds matching symbols (by symbol name, qualified name, or file path)
// and traverses incoming callers and outgoing callees up to maxDepth hops via recursive SQL CTEs.
func (s *Store) TraceImpact(ctx context.Context, target string, maxDepth int) (ImpactResult, error) {
	if maxDepth <= 0 {
		maxDepth = 2
	}
	if maxDepth > 5 {
		maxDepth = 5
	}

	var res ImpactResult
	targets, err := s.findTargetSymbols(ctx, target)
	if err != nil {
		return res, err
	}
	res.Targets = targets
	if len(targets) == 0 {
		return res, nil
	}

	placeholders := make([]string, len(targets))
	args := make([]any, len(targets)+1)
	for i, t := range targets {
		placeholders[i] = "?"
		args[i] = t.ID
	}
	inClause := strings.Join(placeholders, ",")
	args[len(targets)] = maxDepth

	// Incoming callers (blast radius: who calls/renders/implements these targets).
	callerSQL := fmt.Sprintf(`
		WITH RECURSIVE upstream(sym_id, edge_type, call_file, call_line, depth, visited) AS (
			SELECT e.src_symbol_id, e.edge_type, e.file_path, e.line, 1,
			       ',' || e.dst_symbol_id || ',' || e.src_symbol_id || ','
			FROM edges e
			WHERE e.dst_symbol_id IN (%s)
			UNION ALL
			SELECT e.src_symbol_id, e.edge_type, e.file_path, e.line, u.depth + 1,
			       u.visited || e.src_symbol_id || ','
			FROM edges e
			JOIN upstream u ON e.dst_symbol_id = u.sym_id
			WHERE u.depth < ?
			  AND instr(u.visited, ',' || e.src_symbol_id || ',') = 0
		)
		SELECT DISTINCT s.id, s.name, s.qualified, s.kind, s.file_path, s.start_line, s.end_line,
		       u.edge_type, u.call_line, MIN(u.depth) AS min_depth
		FROM upstream u
		JOIN symbols s ON s.id = u.sym_id
		GROUP BY s.id, u.edge_type, u.call_line
		ORDER BY min_depth ASC, s.file_path ASC, u.call_line ASC
		LIMIT 100`, inClause)

	callers, err := scanImpactNodes(ctx, s.db, callerSQL, args...)
	if err != nil {
		return res, fmt.Errorf("trace callers for %q: %w", target, err)
	}
	res.Callers = callers

	// Outgoing callees (dependencies: what these targets call/render/implement).
	calleeSQL := fmt.Sprintf(`
		WITH RECURSIVE downstream(sym_id, edge_type, call_line, depth, visited) AS (
			SELECT e.dst_symbol_id, e.edge_type, e.line, 1,
			       ',' || e.src_symbol_id || ',' || e.dst_symbol_id || ','
			FROM edges e
			WHERE e.src_symbol_id IN (%s) AND e.dst_symbol_id IS NOT NULL
			UNION ALL
			SELECT e.dst_symbol_id, e.edge_type, e.line, d.depth + 1,
			       d.visited || e.dst_symbol_id || ','
			FROM edges e
			JOIN downstream d ON e.src_symbol_id = d.sym_id
			WHERE d.depth < ?
			  AND e.dst_symbol_id IS NOT NULL
			  AND instr(d.visited, ',' || e.dst_symbol_id || ',') = 0
		)
		SELECT s.id, s.name, s.qualified, s.kind, s.file_path, s.start_line, s.end_line,
		       d.edge_type, MIN(d.call_line) AS first_call_line, MIN(d.depth) AS min_depth
		FROM downstream d
		JOIN symbols s ON s.id = d.sym_id
		GROUP BY s.id, d.edge_type
		ORDER BY min_depth ASC, s.file_path ASC, s.start_line ASC
		LIMIT 100`, inClause)

	callees, err := scanImpactNodes(ctx, s.db, calleeSQL, args...)
	if err != nil {
		return res, fmt.Errorf("trace callees for %q: %w", target, err)
	}
	res.Callees = callees

	return res, nil
}

func (s *Store) findTargetSymbols(ctx context.Context, target string) ([]SymbolRecord, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, nil
	}

	// 1. Exact file_path match (returns all symbols declared in that file).
	syms, err := querySymbols(ctx, s.db,
		`SELECT id, file_path, name, qualified, kind, signature, start_line, end_line, exported
		 FROM symbols WHERE file_path = ? ORDER BY start_line ASC`, target)
	if err != nil || len(syms) > 0 {
		return syms, err
	}

	// 2. Exact symbol name or qualified name match.
	syms, err = querySymbols(ctx, s.db,
		`SELECT id, file_path, name, qualified, kind, signature, start_line, end_line, exported
		 FROM symbols WHERE qualified = ? OR name = ? ORDER BY exported DESC, file_path ASC, start_line ASC LIMIT 25`,
		target, target)
	if err != nil || len(syms) > 0 {
		return syms, err
	}

	// 3. Suffix match on file_path or qualified name (e.g. "store.go" or "Store.Open").
	like := "%" + target
	return querySymbols(ctx, s.db,
		`SELECT id, file_path, name, qualified, kind, signature, start_line, end_line, exported
		 FROM symbols WHERE file_path LIKE ? OR qualified LIKE ? ORDER BY file_path ASC, start_line ASC LIMIT 25`,
		like, like)
}

func querySymbols(ctx context.Context, db *sql.DB, q string, args ...any) ([]SymbolRecord, error) {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SymbolRecord
	for rows.Next() {
		var r SymbolRecord
		var exp int
		if err := rows.Scan(&r.ID, &r.FilePath, &r.Name, &r.Qualified, &r.Kind, &r.Signature, &r.StartLine, &r.EndLine, &exp); err != nil {
			return nil, err
		}
		r.Exported = exp != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func scanImpactNodes(ctx context.Context, db *sql.DB, q string, args ...any) ([]ImpactNode, error) {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ImpactNode
	for rows.Next() {
		var n ImpactNode
		if err := rows.Scan(&n.SymbolID, &n.Name, &n.Qualified, &n.Kind, &n.FilePath,
			&n.StartLine, &n.EndLine, &n.EdgeType, &n.CallLine, &n.Depth); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// sanitizeFTSQuery converts an arbitrary user search string into safe quoted FTS5 terms.
func sanitizeFTSQuery(raw string) string {
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, `"`+cur.String()+`"`)
			cur.Reset()
		}
	}
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	if len(tokens) == 0 {
		return ""
	}
	// Prefix match on the final token improves partial identifier searches (e.g. "handlePay").
	last := tokens[len(tokens)-1]
	tokens[len(tokens)-1] = last + "*"
	return strings.Join(tokens, " ")
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
