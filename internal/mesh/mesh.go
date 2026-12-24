package mesh

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "github.com/mattn/go-sqlite3"

	"github.com/codic-yeeshu/vecmesh/internal/config"
	"github.com/codic-yeeshu/vecmesh/internal/curated"
	"github.com/codic-yeeshu/vecmesh/internal/store"
)

const linksSchema = `
CREATE TABLE IF NOT EXISTS repo_roles (
	repo_name   TEXT PRIMARY KEY,
	description TEXT NOT NULL,
	tags_json   TEXT NOT NULL DEFAULT '[]'
);

CREATE TABLE IF NOT EXISTS cross_edges (
	id              TEXT PRIMARY KEY,
	src_repo        TEXT NOT NULL,
	src_contract_id INTEGER NOT NULL DEFAULT 0,
	dst_repo        TEXT NOT NULL,
	dst_contract_id INTEGER NOT NULL DEFAULT 0,
	protocol        TEXT NOT NULL,
	detail          TEXT NOT NULL,
	confidence      TEXT NOT NULL,
	source          TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_cross_src ON cross_edges(src_repo);
CREATE INDEX IF NOT EXISTS idx_cross_dst ON cross_edges(dst_repo);
CREATE INDEX IF NOT EXISTS idx_cross_src_contract ON cross_edges(src_repo, src_contract_id);
CREATE INDEX IF NOT EXISTS idx_cross_dst_contract ON cross_edges(dst_repo, dst_contract_id);
`

type CrossEdge struct {
	ID            string
	SrcRepo       string
	SrcContractID int64
	DstRepo       string
	DstContractID int64
	Protocol      string
	Detail        string
	Confidence    string // exact|normalized|manual|llm
	Source        string // auto|workspace_yaml|chat
}

type RepoRole struct {
	RepoName    string
	Description string
}

type RebuildResult struct {
	AutoEdges   int
	ManualEdges int
	TotalEdges  int
}

type LinksStore struct {
	db *sql.DB
}

func linksDSN(dbPath string, readOnly bool) string {
	u := url.URL{Scheme: "file", Path: dbPath}
	q := url.Values{}
	if readOnly {
		q.Set("mode", "ro")
		q.Set("_query_only", "true")
	} else {
		q.Set("_journal_mode", "WAL")
	}
	q.Set("_busy_timeout", "5000")
	u.RawQuery = q.Encode()
	return u.String()
}

func openWritable(ctx context.Context, dbPath string) (*LinksStore, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, fmt.Errorf("create links db dir: %w", err)
	}
	if f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_RDWR, 0o600); err == nil {
		_ = f.Close()
	}
	_ = os.Chmod(dbPath, 0o600)

	db, err := sql.Open("sqlite3", linksDSN(dbPath, false))
	if err != nil {
		return nil, fmt.Errorf("open workspace-links.db: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, linksSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init workspace-links schema: %w", err)
	}
	_ = os.Chmod(dbPath, 0o600)
	_ = os.Chmod(dbPath+"-wal", 0o600)
	_ = os.Chmod(dbPath+"-shm", 0o600)
	return &LinksStore{db: db}, nil
}

// OpenReadOnly opens workspace-links.db in strict read-only mode (for vecmesh mcp).
func OpenReadOnly(ctx context.Context, dbPath string) (*LinksStore, error) {
	if _, err := os.Stat(dbPath); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", linksDSN(dbPath, true))
	if err != nil {
		return nil, fmt.Errorf("open workspace-links.db read-only: %w", err)
	}
	return &LinksStore{db: db}, nil
}

func (l *LinksStore) Close() error {
	if l == nil || l.db == nil {
		return nil
	}
	return l.db.Close()
}

// RebuildWorkspaceLinks materializes workspace-links.db from all indexed repo contracts,
// workspace.yaml repo roles & base_url_map hints, and curated/links.jsonl (ADR-008).
func RebuildWorkspaceLinks(ctx context.Context, home string, ws config.WorkspaceConfig) (RebuildResult, error) {
	var res RebuildResult

	type repoContracts struct {
		repo      string
		contracts []store.ContractRecord
	}
	all := make([]repoContracts, 0, len(ws.Repos))
	validRepos := make(map[string]bool, len(ws.Repos))
	for _, r := range ws.Repos {
		validRepos[r.Name] = true
		st, err := store.OpenReadOnly(ctx, config.RepoDBPath(home, ws.Name, r.Name))
		if err != nil {
			continue
		}
		cs, _ := st.ListContracts(ctx)
		st.Close()
		if len(cs) > 0 {
			all = append(all, repoContracts{repo: r.Name, contracts: cs})
		}
	}

	// Build provider lookup index: (protocol, normalized_target) -> list of (repo, contract).
	type providerEntry struct {
		repo     string
		contract store.ContractRecord
	}
	providers := make(map[string][]providerEntry)
	for _, rc := range all {
		for _, c := range rc.contracts {
			if c.Direction != "provides" {
				continue
			}
			key := c.Protocol + "|" + c.NormalizedTarget
			providers[key] = append(providers[key], providerEntry{repo: rc.repo, contract: c})
		}
	}

	// Normalize base_url_map keys (case-insensitive env var or URL prefix -> target repo slug).
	baseHints := make(map[string]string, len(ws.BaseURLMap))
	for k, v := range ws.BaseURLMap {
		nk := strings.ToLower(strings.TrimRight(strings.TrimSpace(k), "/"))
		nv := strings.TrimSpace(v)
		if nk != "" && nv != "" {
			baseHints[nk] = nv
		}
	}

	var edges []CrossEdge
	seenEdge := make(map[string]bool)

	for _, rc := range all {
		for _, cons := range rc.contracts {
			if cons.Direction != "consumes" {
				continue
			}
			key := cons.Protocol + "|" + cons.NormalizedTarget
			cands := providers[key]
			if len(cands) == 0 {
				continue
			}

			// Optional target repo disambiguation via workspace.yaml base_url_map.
			hintedRepo := ""
			if cons.SchemaSnippet != "" {
				h := strings.ToLower(strings.TrimRight(strings.TrimSpace(cons.SchemaSnippet), "/"))
				if target, ok := baseHints[h]; ok {
					hintedRepo = target
				}
			}

			for _, prov := range cands {
				if prov.repo == rc.repo {
					continue
				}
				if hintedRepo != "" && prov.repo != hintedRepo {
					continue
				}
				if !methodsCompatible(cons.Protocol, cons.Method, prov.contract.Method) {
					continue
				}
				conf := "exact"
				if strings.Contains(cons.NormalizedTarget, "{param}") {
					conf = "normalized"
				}
				src := "auto"
				if hintedRepo != "" {
					src = "workspace_yaml"
				}
				detail := formatContractDetail(cons, prov.contract)
				id := deterministicEdgeID(rc.repo, cons.ID, prov.repo, prov.contract.ID, cons.Protocol, detail)
				if seenEdge[id] {
					continue
				}
				seenEdge[id] = true
				edges = append(edges, CrossEdge{
					ID:            id,
					SrcRepo:       rc.repo,
					SrcContractID: cons.ID,
					DstRepo:       prov.repo,
					DstContractID: prov.contract.ID,
					Protocol:      cons.Protocol,
					Detail:        detail,
					Confidence:    conf,
					Source:        src,
				})
				res.AutoEdges++
			}
		}
	}

	// Merge curated/links.jsonl (manual & chat-declared cross-repo links).
	curatedLinks, err := curated.LoadLinks(config.CuratedLinksPath(home, ws.Name), false)
	if err != nil {
		return res, fmt.Errorf("load curated links: %w", err)
	}
	for _, cl := range curatedLinks {
		if !validRepos[cl.SrcRepo] || !validRepos[cl.DstRepo] {
			continue
		}
		if seenEdge[cl.ID] {
			continue
		}
		seenEdge[cl.ID] = true
		edges = append(edges, CrossEdge{
			ID:         cl.ID,
			SrcRepo:    cl.SrcRepo,
			DstRepo:    cl.DstRepo,
			Protocol:   cl.Protocol,
			Detail:     cl.Detail,
			Confidence: "manual",
			Source:     cl.Source,
		})
		res.ManualEdges++
	}
	res.TotalEdges = len(edges)

	ls, err := openWritable(ctx, config.WorkspaceLinksDBPath(home, ws.Name))
	if err != nil {
		return res, err
	}
	defer ls.Close()

	tx, err := ls.db.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM repo_roles`); err != nil {
		return res, err
	}
	for _, r := range ws.Repos {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO repo_roles(repo_name, description, tags_json) VALUES (?, ?, '[]')`,
			r.Name, r.Role,
		); err != nil {
			return res, err
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM cross_edges`); err != nil {
		return res, err
	}
	for _, e := range edges {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO cross_edges(id, src_repo, src_contract_id, dst_repo, dst_contract_id, protocol, detail, confidence, source)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			e.ID, e.SrcRepo, e.SrcContractID, e.DstRepo, e.DstContractID, e.Protocol, e.Detail, e.Confidence, e.Source,
		); err != nil {
			return res, err
		}
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	return res, nil
}

func methodsCompatible(protocol, consMethod, provMethod string) bool {
	cm := strings.ToUpper(strings.TrimSpace(consMethod))
	pm := strings.ToUpper(strings.TrimSpace(provMethod))
	switch protocol {
	case "http":
		if cm == "" || cm == "ANY" || cm == "ALL" || pm == "" || pm == "ANY" || pm == "ALL" {
			return true
		}
		return cm == pm
	case "queue":
		// PUBLISH matches SUBSCRIBE; TASK matches TASK.
		if (cm == "PUBLISH" && pm == "SUBSCRIBE") || (cm == "TASK" && pm == "TASK") {
			return true
		}
		return cm == pm || cm == "" || pm == ""
	default:
		return cm == "" || pm == "" || cm == pm
	}
}

func formatContractDetail(cons, prov store.ContractRecord) string {
	method := cons.Method
	if method == "" || method == "ANY" {
		method = prov.Method
	}
	if method != "" {
		return fmt.Sprintf("%s %s (%s:%d -> %s:%d)", method, cons.NormalizedTarget, cons.FilePath, cons.Line, prov.FilePath, prov.Line)
	}
	return fmt.Sprintf("%s (%s:%d -> %s:%d)", cons.NormalizedTarget, cons.FilePath, cons.Line, prov.FilePath, prov.Line)
}

func deterministicEdgeID(srcRepo string, srcID int64, dstRepo string, dstID int64, proto, detail string) string {
	raw := fmt.Sprintf("%s:%d->%s:%d|%s|%s", srcRepo, srcID, dstRepo, dstID, proto, detail)
	sum := sha256.Sum256([]byte(raw))
	return "edge_" + hex.EncodeToString(sum[:8])
}

func (l *LinksStore) ListCrossEdges(ctx context.Context) ([]CrossEdge, error) {
	rows, err := l.db.QueryContext(ctx,
		`SELECT id, src_repo, src_contract_id, dst_repo, dst_contract_id, protocol, detail, confidence, source
		 FROM cross_edges ORDER BY src_repo ASC, dst_repo ASC, protocol ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanCrossEdges(rows)
}

// EdgesForRepo returns all outbound and inbound cross-repo edges touching repoName.
func (l *LinksStore) EdgesForRepo(ctx context.Context, repoName string) (outbound, inbound []CrossEdge, err error) {
	outRows, err := l.db.QueryContext(ctx,
		`SELECT id, src_repo, src_contract_id, dst_repo, dst_contract_id, protocol, detail, confidence, source
		 FROM cross_edges WHERE src_repo = ? ORDER BY dst_repo ASC, protocol ASC, id ASC LIMIT 100`, repoName)
	if err != nil {
		return nil, nil, err
	}
	outbound, err = scanCrossEdges(outRows)
	outRows.Close()
	if err != nil {
		return nil, nil, err
	}

	inRows, err := l.db.QueryContext(ctx,
		`SELECT id, src_repo, src_contract_id, dst_repo, dst_contract_id, protocol, detail, confidence, source
		 FROM cross_edges WHERE dst_repo = ? ORDER BY src_repo ASC, protocol ASC, id ASC LIMIT 100`, repoName)
	if err != nil {
		return nil, nil, err
	}
	inbound, err = scanCrossEdges(inRows)
	inRows.Close()
	return outbound, inbound, err
}

// LinkedRepos returns distinct neighbor repo names directly linked to repoName (outbound or inbound).
func (l *LinksStore) LinkedRepos(ctx context.Context, repoName string) ([]string, error) {
	out, in, err := l.EdgesForRepo(ctx, repoName)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	for _, e := range out {
		if e.DstRepo != repoName {
			seen[e.DstRepo] = true
		}
	}
	for _, e := range in {
		if e.SrcRepo != repoName {
			seen[e.SrcRepo] = true
		}
	}
	repos := make([]string, 0, len(seen))
	for r := range seen {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	return repos, nil
}

func scanCrossEdges(rows *sql.Rows) ([]CrossEdge, error) {
	var out []CrossEdge
	for rows.Next() {
		var e CrossEdge
		if err := rows.Scan(&e.ID, &e.SrcRepo, &e.SrcContractID, &e.DstRepo, &e.DstContractID, &e.Protocol, &e.Detail, &e.Confidence, &e.Source); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
