package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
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
// and traverses incoming callers and outgoing callees up to maxDepth hops via bounded BFS.
func (s *Store) TraceImpact(ctx context.Context, target string, maxDepth int) (ImpactResult, error) {
	if maxDepth <= 0 {
		maxDepth = 2
	}
	if maxDepth > 5 {
		maxDepth = 5
	}

	qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	var res ImpactResult
	targets, err := s.findTargetSymbols(qCtx, target)
	if err != nil {
		return res, err
	}
	res.Targets = targets
	if len(targets) == 0 {
		return res, nil
	}

	targetIDs := make([]int64, len(targets))
	for i, t := range targets {
		targetIDs[i] = t.ID
	}

	callers, err := bfsImpact(qCtx, s.db, targetIDs, maxDepth, true)
	if err != nil {
		return res, fmt.Errorf("trace callers for %q: %w", target, err)
	}
	res.Callers = callers

	callees, err := bfsImpact(qCtx, s.db, targetIDs, maxDepth, false)
	if err != nil {
		return res, fmt.Errorf("trace callees for %q: %w", target, err)
	}
	res.Callees = callees

	return res, nil
}

// bfsImpact performs level-by-level BFS with a visited-node set and hard result cap (100),
// preventing exponential path blowup on dense or repeated-edge call graphs.
func bfsImpact(ctx context.Context, db *sql.DB, seedIDs []int64, maxDepth int, incoming bool) ([]ImpactNode, error) {
	const maxNodes = 100
	visited := make(map[int64]bool, len(seedIDs))
	frontier := make([]int64, 0, len(seedIDs))
	for _, id := range seedIDs {
		if !visited[id] {
			visited[id] = true
			frontier = append(frontier, id)
		}
	}

	type nodeEdgeKey struct {
		symID    int64
		edgeType string
	}
	seenResult := make(map[nodeEdgeKey]bool)
	var out []ImpactNode

	for depth := 1; depth <= maxDepth && len(frontier) > 0 && len(out) < maxNodes; depth++ {
		placeholders := make([]string, len(frontier))
		args := make([]any, len(frontier)+1)
		for i, id := range frontier {
			placeholders[i] = "?"
			args[i] = id
		}
		inClause := strings.Join(placeholders, ",")
		remaining := maxNodes - len(out)
		args[len(frontier)] = remaining + len(visited)

		var q string
		if incoming {
			q = fmt.Sprintf(`
				SELECT s.id, s.name, s.qualified, s.kind, s.file_path, s.start_line, s.end_line,
				       e.edge_type, MIN(e.line) AS call_line
				FROM edges e
				JOIN symbols s ON s.id = e.src_symbol_id
				WHERE e.dst_symbol_id IN (%s)
				GROUP BY s.id, e.edge_type
				ORDER BY s.file_path ASC, call_line ASC
				LIMIT ?`, inClause)
		} else {
			q = fmt.Sprintf(`
				SELECT s.id, s.name, s.qualified, s.kind, s.file_path, s.start_line, s.end_line,
				       e.edge_type, MIN(e.line) AS call_line
				FROM edges e
				JOIN symbols s ON s.id = e.dst_symbol_id
				WHERE e.src_symbol_id IN (%s) AND e.dst_symbol_id IS NOT NULL
				GROUP BY s.id, e.edge_type
				ORDER BY s.file_path ASC, s.start_line ASC
				LIMIT ?`, inClause)
		}

		rows, err := db.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		var nextFrontier []int64
		for rows.Next() {
			var n ImpactNode
			if err := rows.Scan(
				&n.SymbolID, &n.Name, &n.Qualified, &n.Kind, &n.FilePath,
				&n.StartLine, &n.EndLine, &n.EdgeType, &n.CallLine,
			); err != nil {
				rows.Close()
				return nil, err
			}
			n.Depth = depth
			if visited[n.SymbolID] {
				continue
			}
			key := nodeEdgeKey{symID: n.SymbolID, edgeType: n.EdgeType}
			if !seenResult[key] {
				seenResult[key] = true
				out = append(out, n)
				if len(out) >= maxNodes {
					break
				}
			}
			nextFrontier = append(nextFrontier, n.SymbolID)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()

		dedupNext := nextFrontier[:0]
		for _, id := range nextFrontier {
			if !visited[id] {
				visited[id] = true
				dedupNext = append(dedupNext, id)
			}
		}
		frontier = dedupNext
	}
	return out, nil
}

func (s *Store) findTargetSymbols(ctx context.Context, target string) ([]SymbolRecord, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, nil
	}

	// 1. Exact file_path match (capped to avoid SQLITE_MAX_VARIABLE_NUMBER overflow).
	syms, err := querySymbols(ctx, s.db,
		`SELECT id, file_path, name, qualified, kind, signature, start_line, end_line, exported
		 FROM symbols WHERE file_path = ? ORDER BY start_line ASC LIMIT 50`, target)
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
