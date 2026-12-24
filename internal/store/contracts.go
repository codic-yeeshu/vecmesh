package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// ContractRecord represents a service boundary endpoint, RPC, topic, or schema
// extracted from source code or protocol specs (ARCHITECTURE.md §4).
type ContractRecord struct {
	ID               int64
	Direction        string // provides|consumes
	Protocol         string // http|graphql|grpc|queue|db|package
	Method           string // GET|POST|PUBLISH|SUBSCRIBE|RPC|...
	NormalizedTarget string // e.g. /api/v1/orders/{param} or topic:order.created
	SymbolIndex      int    // -1 if file-level, else index into file's Symbols slice during ingestion
	SymbolID         int64  // populated on read
	FilePath         string
	Line             int
	SchemaSnippet    string // optional hint (e.g., base_url env var or snippet)
}

const schemaV3 = `
CREATE TABLE IF NOT EXISTS contracts (
	id                INTEGER PRIMARY KEY,
	direction         TEXT NOT NULL,
	protocol          TEXT NOT NULL,
	method            TEXT NOT NULL DEFAULT '',
	normalized_target TEXT NOT NULL,
	symbol_id         INTEGER REFERENCES symbols(id) ON DELETE SET NULL,
	file_path         TEXT NOT NULL REFERENCES files(path) ON DELETE CASCADE,
	line              INTEGER NOT NULL,
	schema_snippet    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_contracts_lookup ON contracts(direction, protocol, normalized_target);
CREATE INDEX IF NOT EXISTS idx_contracts_file ON contracts(file_path);
CREATE INDEX IF NOT EXISTS idx_contracts_symbol ON contracts(symbol_id);
`

// ReplaceFileWithContracts atomically replaces a file's symbols, edges, chunks, and service contracts.
func (t *Tx) ReplaceFileWithContracts(ctx context.Context, file FileRecord, symbols []SymbolRecord, edges []EdgeRecord, chunks []ChunkRecord, contracts []ContractRecord) error {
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

	for _, c := range contracts {
		var symID any
		if c.SymbolIndex >= 0 && c.SymbolIndex < len(symIDs) {
			symID = symIDs[c.SymbolIndex]
		}
		if _, err := t.tx.ExecContext(ctx,
			`INSERT INTO contracts(direction, protocol, method, normalized_target, symbol_id, file_path, line, schema_snippet)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			c.Direction, c.Protocol, c.Method, c.NormalizedTarget, symID, file.Path, c.Line, c.SchemaSnippet,
		); err != nil {
			return fmt.Errorf("insert contract %s in %s: %w", c.NormalizedTarget, file.Path, err)
		}
	}
	return nil
}

// ListContracts returns all extracted service contracts for this repository.
func (s *Store) ListContracts(ctx context.Context) ([]ContractRecord, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, direction, protocol, method, normalized_target, COALESCE(symbol_id, 0), file_path, line, schema_snippet
		 FROM contracts ORDER BY id ASC`)
	if err != nil {
		// Older v2 DBs may not yet have the contracts table.
		if strings.Contains(err.Error(), "no such table") {
			return nil, nil
		}
		return nil, fmt.Errorf("list contracts: %w", err)
	}
	defer rows.Close()
	return scanContracts(rows)
}

// ContractsForScope returns contracts matching any of the given symbol IDs or file paths.
func (s *Store) ContractsForScope(ctx context.Context, symbolIDs []int64, filePaths []string) ([]ContractRecord, error) {
	if len(symbolIDs) == 0 && len(filePaths) == 0 {
		return nil, nil
	}
	var conds []string
	var args []any
	if len(symbolIDs) > 0 {
		if len(symbolIDs) > 200 {
			symbolIDs = symbolIDs[:200]
		}
		ph := make([]string, len(symbolIDs))
		for i, id := range symbolIDs {
			ph[i] = "?"
			args = append(args, id)
		}
		conds = append(conds, fmt.Sprintf("symbol_id IN (%s)", strings.Join(ph, ",")))
	}
	if len(filePaths) > 0 {
		if len(filePaths) > 200 {
			filePaths = filePaths[:200]
		}
		ph := make([]string, len(filePaths))
		for i, fp := range filePaths {
			ph[i] = "?"
			args = append(args, fp)
		}
		conds = append(conds, fmt.Sprintf("file_path IN (%s)", strings.Join(ph, ",")))
	}

	q := fmt.Sprintf(
		`SELECT id, direction, protocol, method, normalized_target, COALESCE(symbol_id, 0), file_path, line, schema_snippet
		 FROM contracts WHERE %s ORDER BY id ASC LIMIT 200`,
		strings.Join(conds, " OR "),
	)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, nil
		}
		return nil, fmt.Errorf("query scoped contracts: %w", err)
	}
	defer rows.Close()
	return scanContracts(rows)
}

func scanContracts(rows *sql.Rows) ([]ContractRecord, error) {
	var out []ContractRecord
	for rows.Next() {
		var c ContractRecord
		if err := rows.Scan(&c.ID, &c.Direction, &c.Protocol, &c.Method, &c.NormalizedTarget, &c.SymbolID, &c.FilePath, &c.Line, &c.SchemaSnippet); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

var validAttachAliasRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,31}$`)

// AttachedTraceResult holds a bounded trace resolved inside a lazily ATTACHed peer repo DB.
type AttachedTraceResult struct {
	Contract *ContractRecord
	Target   *SymbolRecord
	Callers  []ImpactNode
	Callees  []ImpactNode
	LastSHA  string
}

// TraceAttachedContract lazily ATTACHes peerDBPath (read-only) onto a single pinned SQLite
// connection, resolves contractID (or fallbackFile) + up to maxDepth hops, and unconditionally
// DETACHes the peer DB before returning (ADR-008, CONVENTIONS.md §2).
func (s *Store) TraceAttachedContract(ctx context.Context, peerDBPath, alias string, contractID int64, maxDepth int) (AttachedTraceResult, error) {
	var res AttachedTraceResult
	if !validAttachAliasRe.MatchString(alias) {
		return res, fmt.Errorf("invalid sqlite attach alias %q", alias)
	}
	if _, err := os.Stat(peerDBPath); err != nil {
		return res, fmt.Errorf("linked repo db %s: %w", peerDBPath, err)
	}
	if maxDepth <= 0 {
		maxDepth = 2
	}
	if maxDepth > 3 {
		maxDepth = 3
	}

	qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	conn, err := s.db.Conn(qCtx)
	if err != nil {
		return res, fmt.Errorf("pin sqlite conn: %w", err)
	}
	defer conn.Close()

	dsn := sqliteDSN(peerDBPath, true)
	if _, err := conn.ExecContext(qCtx, fmt.Sprintf("ATTACH DATABASE ? AS %s", alias), dsn); err != nil {
		return res, fmt.Errorf("attach %s: %w", alias, err)
	}
	defer func() {
		dCtx, dCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer dCancel()
		_, _ = conn.ExecContext(dCtx, fmt.Sprintf("DETACH DATABASE %s", alias))
	}()

	_ = conn.QueryRowContext(qCtx, fmt.Sprintf("SELECT value FROM %s.meta WHERE key = 'last_ast_sha'", alias)).Scan(&res.LastSHA)

	var c ContractRecord
	err = conn.QueryRowContext(qCtx,
		fmt.Sprintf(`SELECT id, direction, protocol, method, normalized_target, COALESCE(symbol_id, 0), file_path, line, schema_snippet
		 FROM %s.contracts WHERE id = ?`, alias), contractID,
	).Scan(&c.ID, &c.Direction, &c.Protocol, &c.Method, &c.NormalizedTarget, &c.SymbolID, &c.FilePath, &c.Line, &c.SchemaSnippet)
	if err != nil {
		if errorsIsNoRows(err) {
			return res, nil
		}
		return res, fmt.Errorf("lookup attached contract %d in %s: %w", contractID, alias, err)
	}
	res.Contract = &c

	var seedIDs []int64
	if c.SymbolID > 0 {
		var sym SymbolRecord
		var exp int
		if err := conn.QueryRowContext(qCtx,
			fmt.Sprintf(`SELECT id, file_path, name, qualified, kind, signature, start_line, end_line, exported
			 FROM %s.symbols WHERE id = ?`, alias), c.SymbolID,
		).Scan(&sym.ID, &sym.FilePath, &sym.Name, &sym.Qualified, &sym.Kind, &sym.Signature, &sym.StartLine, &sym.EndLine, &exp); err == nil {
			sym.Exported = exp != 0
			res.Target = &sym
			seedIDs = []int64{sym.ID}
		}
	}
	if len(seedIDs) == 0 && c.FilePath != "" {
		rows, err := conn.QueryContext(qCtx,
			fmt.Sprintf(`SELECT id, file_path, name, qualified, kind, signature, start_line, end_line, exported
			 FROM %s.symbols WHERE file_path = ? ORDER BY start_line ASC LIMIT 10`, alias), c.FilePath)
		if err == nil {
			for rows.Next() {
				var sym SymbolRecord
				var exp int
				if err := rows.Scan(&sym.ID, &sym.FilePath, &sym.Name, &sym.Qualified, &sym.Kind, &sym.Signature, &sym.StartLine, &sym.EndLine, &exp); err == nil {
					sym.Exported = exp != 0
					if res.Target == nil {
						sCopy := sym
						res.Target = &sCopy
					}
					seedIDs = append(seedIDs, sym.ID)
				}
			}
			rows.Close()
		}
	}
	if len(seedIDs) == 0 {
		return res, nil
	}

	res.Callers, _ = bfsImpactAttached(qCtx, conn, alias, seedIDs, maxDepth, true)
	res.Callees, _ = bfsImpactAttached(qCtx, conn, alias, seedIDs, maxDepth, false)
	return res, nil
}

func bfsImpactAttached(ctx context.Context, conn *sql.Conn, alias string, seedIDs []int64, maxDepth int, incoming bool) ([]ImpactNode, error) {
	const maxNodes = 40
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
		ph := make([]string, len(frontier))
		args := make([]any, len(frontier)+1)
		for i, id := range frontier {
			ph[i] = "?"
			args[i] = id
		}
		inClause := strings.Join(ph, ",")
		args[len(frontier)] = (maxNodes - len(out)) + len(visited)

		var q string
		if incoming {
			q = fmt.Sprintf(`
				SELECT s.id, s.name, s.qualified, s.kind, s.file_path, s.start_line, s.end_line,
				       e.edge_type, MIN(e.line) AS call_line
				FROM %s.edges e
				JOIN %s.symbols s ON s.id = e.src_symbol_id
				WHERE e.dst_symbol_id IN (%s)
				GROUP BY s.id, e.edge_type
				ORDER BY s.file_path ASC, call_line ASC
				LIMIT ?`, alias, alias, inClause)
		} else {
			q = fmt.Sprintf(`
				SELECT s.id, s.name, s.qualified, s.kind, s.file_path, s.start_line, s.end_line,
				       e.edge_type, MIN(e.line) AS call_line
				FROM %s.edges e
				JOIN %s.symbols s ON s.id = e.dst_symbol_id
				WHERE e.src_symbol_id IN (%s) AND e.dst_symbol_id IS NOT NULL
				GROUP BY s.id, e.edge_type
				ORDER BY s.file_path ASC, s.start_line ASC
				LIMIT ?`, alias, alias, inClause)
		}

		rows, err := conn.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		var nextFrontier []int64
		for rows.Next() {
			var n ImpactNode
			if err := rows.Scan(&n.SymbolID, &n.Name, &n.Qualified, &n.Kind, &n.FilePath, &n.StartLine, &n.EndLine, &n.EdgeType, &n.CallLine); err != nil {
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
		rows.Close()
		dedup := nextFrontier[:0]
		for _, id := range nextFrontier {
			if !visited[id] {
				visited[id] = true
				dedup = append(dedup, id)
			}
		}
		frontier = dedup
	}
	return out, nil
}

func errorsIsNoRows(err error) bool {
	return err == sql.ErrNoRows
}
