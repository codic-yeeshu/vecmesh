package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/codic-yeeshu/vecmesh/internal/config"
	"github.com/codic-yeeshu/vecmesh/internal/git"
	"github.com/codic-yeeshu/vecmesh/internal/store"
)

const Version = "0.1.0"

const serverInstructions = "VecMesh indexes origin/main (not uncommitted local edits) into a fast AST call graph and FTS5 index. Prefer search_context and trace_impact before broad grep/find scans. Always check the [vecmesh] footer at the bottom of each response: if it reports STALE ON DISK files, read those live files from disk before relying on indexed snippets or editing."

type Server struct {
	home      string
	workspace string
	cwd       string
}

type SearchContextInput struct {
	Query string `json:"query" jsonschema:"Keyword or symbol query to search in the indexed codebase"`
	Repo  string `json:"repo,omitempty" jsonschema:"Optional repository name inside the workspace; defaults to current repo or all repos"`
	Limit int    `json:"limit,omitempty" jsonschema:"Maximum number of results to return (default 10, max 50)"`
}

type TraceImpactInput struct {
	SymbolOrFile string `json:"symbol_or_file" jsonschema:"Symbol name, qualified name, or repository-relative file path to trace"`
	Repo         string `json:"repo,omitempty" jsonschema:"Repository name inside the workspace; defaults to current repo or sole repo"`
	Depth        int    `json:"depth,omitempty" jsonschema:"Maximum call-graph hop depth (default 2, max 5)"`
}

type SyncStatusInput struct {
	Workspace string `json:"workspace,omitempty" jsonschema:"Optional workspace name; defaults to active workspace"`
}

func New(home, workspace, cwd string) *Server {
	return &Server{home: home, workspace: workspace, cwd: cwd}
}

// Build creates a configured MCP server ready to run on StdioTransport or InMemoryTransport.
func (s *Server) Build() *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "vecmesh",
		Version: Version,
	}, &mcp.ServerOptions{
		Instructions: serverInstructions,
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_context",
		Description: "Search indexed origin/main symbols and code chunks (FTS5 BM25 with exact-symbol boost). Prefer this before broad grep scans; check the [vecmesh] footer for any locally modified files before editing.",
	}, s.handleSearchContext)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "trace_impact",
		Description: "Trace multi-hop upstream callers (blast radius) and downstream callees for a symbol or file before refactoring. Check the [vecmesh] footer for locally modified files.",
	}, s.handleTraceImpact)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "sync_status",
		Description: "Check workspace repositories, indexed commit SHAs, file/symbol/chunk counts, sync job status, and local working-tree drift.",
	}, s.handleSyncStatus)

	return srv
}

func (s *Server) RunStdio(ctx context.Context) error {
	return s.Build().Run(ctx, &mcp.StdioTransport{})
}

func (s *Server) handleSearchContext(ctx context.Context, _ *mcp.CallToolRequest, in SearchContextInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.Query) == "" {
		return nil, nil, fmt.Errorf("query is required")
	}
	ws, cwdRepo, err := config.ResolveWorkspace(s.home, s.workspace, s.cwd)
	if err != nil {
		return nil, nil, err
	}
	repos, err := selectRepos(ws, in.Repo, cwdRepo, true)
	if err != nil {
		return nil, nil, err
	}

	limit := in.Limit
	if limit <= 0 {
		limit = 10
	}

	var b strings.Builder
	var footers []string
	totalHits := 0

	for _, repo := range repos {
		st, err := store.OpenReadOnly(ctx, config.RepoDBPath(s.home, ws.Name, repo.Name))
		if err != nil {
			fmt.Fprintf(&b, "### %s (not indexed yet — run `vecmesh sync`)\n\n", repo.Name)
			continue
		}
		hits, searchErr := st.SearchFTS(ctx, in.Query, limit)
		sha, _ := st.GetMeta(ctx, "last_ast_sha")
		st.Close()
		if searchErr != nil {
			return nil, nil, searchErr
		}

		footers = append(footers, formatDriftFooter(ctx, repo, sha))
		if len(hits) == 0 {
			continue
		}
		fmt.Fprintf(&b, "### %s (%d hits)\n\n", repo.Name, len(hits))
		for _, h := range hits {
			totalHits++
			header := fmt.Sprintf("- `%s:%d-%d`", h.FilePath, h.StartLine, h.EndLine)
			if h.SymbolName != "" {
				header += fmt.Sprintf(" — **%s** (%s)", h.SymbolName, h.SymbolKind)
			}
			b.WriteString(header + "\n")
			b.WriteString("```\n" + truncateLines(h.Snippet, 25) + "\n```\n")
		}
		b.WriteString("\n")
	}

	if totalHits == 0 {
		fmt.Fprintf(&b, "No indexed matches for %q in workspace %q.\n", in.Query, ws.Name)
	}
	appendFooters(&b, footers)
	return textResult(b.String()), nil, nil
}

func (s *Server) handleTraceImpact(ctx context.Context, _ *mcp.CallToolRequest, in TraceImpactInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.SymbolOrFile) == "" {
		return nil, nil, fmt.Errorf("symbol_or_file is required")
	}
	ws, cwdRepo, err := config.ResolveWorkspace(s.home, s.workspace, s.cwd)
	if err != nil {
		return nil, nil, err
	}
	repos, err := selectRepos(ws, in.Repo, cwdRepo, false)
	if err != nil {
		return nil, nil, err
	}
	repo := repos[0]

	st, err := store.OpenReadOnly(ctx, config.RepoDBPath(s.home, ws.Name, repo.Name))
	if err != nil {
		return nil, nil, fmt.Errorf("repo %q is not indexed yet (run `vecmesh sync`): %w", repo.Name, err)
	}
	defer st.Close()

	imp, err := st.TraceImpact(ctx, in.SymbolOrFile, in.Depth)
	if err != nil {
		return nil, nil, err
	}
	sha, _ := st.GetMeta(ctx, "last_ast_sha")

	var b strings.Builder
	fmt.Fprintf(&b, "## Impact Trace: `%s` in `%s`\n\n", in.SymbolOrFile, repo.Name)
	if len(imp.Targets) == 0 {
		fmt.Fprintf(&b, "No matching symbol or file found for %q.\n", in.SymbolOrFile)
	} else {
		b.WriteString("### Targets\n")
		for _, t := range imp.Targets {
			fmt.Fprintf(&b, "- **%s** (%s) — `%s:%d-%d`\n", t.Qualified, t.Kind, t.FilePath, t.StartLine, t.EndLine)
		}

		b.WriteString("\n### Upstream Callers (Blast Radius)\n")
		if len(imp.Callers) == 0 {
			b.WriteString("- *(none found)*\n")
		} else {
			for _, c := range imp.Callers {
				fmt.Fprintf(&b, "- [hop %d] **%s** (%s) `%s` at `%s:%d`\n", c.Depth, c.Qualified, c.Kind, c.EdgeType, c.FilePath, c.CallLine)
			}
		}

		b.WriteString("\n### Downstream Callees\n")
		if len(imp.Callees) == 0 {
			b.WriteString("- *(none found)*\n")
		} else {
			for _, c := range imp.Callees {
				fmt.Fprintf(&b, "- [hop %d] **%s** (%s) `%s` → `%s:%d-%d`\n", c.Depth, c.Qualified, c.Kind, c.EdgeType, c.FilePath, c.StartLine, c.EndLine)
			}
		}
	}

	appendFooters(&b, []string{formatDriftFooter(ctx, repo, sha)})
	return textResult(b.String()), nil, nil
}

func (s *Server) handleSyncStatus(ctx context.Context, _ *mcp.CallToolRequest, in SyncStatusInput) (*mcp.CallToolResult, any, error) {
	wsName := in.Workspace
	if wsName == "" {
		wsName = s.workspace
	}
	ws, _, err := config.ResolveWorkspace(s.home, wsName, s.cwd)
	if err != nil {
		return nil, nil, err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "## Workspace `%s` (cloud sync: `%s`)\n\n", ws.Name, ws.Sync.Provider)
	if len(ws.Repos) == 0 {
		b.WriteString("No repositories registered. Run `vecmesh add <path>`.\n")
		return textResult(b.String()), nil, nil
	}

	var footers []string
	for _, repo := range ws.Repos {
		fmt.Fprintf(&b, "### %s (`%s`, branch `%s`)\n", repo.Name, repo.Path, repo.Branch)
		if repo.Role != "" {
			fmt.Fprintf(&b, "- Role: %s\n", repo.Role)
		}
		st, err := store.OpenReadOnly(ctx, config.RepoDBPath(s.home, ws.Name, repo.Name))
		if err != nil {
			b.WriteString("- Status: not indexed yet (`vecmesh sync`)\n\n")
			continue
		}
		stats, statsErr := st.Stats(ctx)
		jobs, _ := st.ListSyncJobs(ctx, 3)
		st.Close()
		if statsErr != nil {
			fmt.Fprintf(&b, "- Status: error reading stats: %v\n\n", statsErr)
			continue
		}
		fmt.Fprintf(&b, "- `last_ast_sha`: `%s`\n", shortOrNone(stats.LastASTSHA))
		fmt.Fprintf(&b, "- `last_summary_sha`: `%s`\n", shortOrNone(stats.LastSummarySHA))
		fmt.Fprintf(&b, "- Indexed: %d files, %d symbols, %d edges (%d resolved), %d chunks\n",
			stats.FileCount, stats.SymbolCount, stats.EdgeCount, stats.ResolvedEdges, stats.ChunkCount)
		vecStatus := "not initialized (FTS5-only)"
		if stats.HasVecTable {
			vecStatus = fmt.Sprintf("ready (%s dims=%s)", stats.EmbeddingModel, stats.EmbeddingDims)
		}
		fmt.Fprintf(&b, "- Vector index: %s\n", vecStatus)
		if len(jobs) > 0 {
			j := jobs[0]
			fmt.Fprintf(&b, "- Latest job: `%s` stage=%s status=%s updated=%s\n", j.JobID, j.Stage, j.Status, j.UpdatedAt)
		}
		b.WriteString("\n")
		footers = append(footers, formatDriftFooter(ctx, repo, stats.LastASTSHA))
	}

	appendFooters(&b, footers)
	return textResult(b.String()), nil, nil
}

func selectRepos(ws config.WorkspaceConfig, explicit, cwdRepo string, allowAll bool) ([]config.RepoConfig, error) {
	if len(ws.Repos) == 0 {
		return nil, fmt.Errorf("workspace %q has no repositories registered", ws.Name)
	}
	if explicit != "" {
		r, ok := ws.FindRepo(explicit)
		if !ok {
			return nil, fmt.Errorf("repo %q not found in workspace %q", explicit, ws.Name)
		}
		return []config.RepoConfig{r}, nil
	}
	if cwdRepo != "" {
		if r, ok := ws.FindRepo(cwdRepo); ok {
			return []config.RepoConfig{r}, nil
		}
	}
	if len(ws.Repos) == 1 || allowAll {
		return ws.Repos, nil
	}
	names := make([]string, len(ws.Repos))
	for i, r := range ws.Repos {
		names[i] = r.Name
	}
	return nil, fmt.Errorf("multiple repos in workspace (%s); specify 'repo'", strings.Join(names, ", "))
}

func formatDriftFooter(ctx context.Context, repo config.RepoConfig, sha string) string {
	short := shortOrNone(sha)
	driftCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()

	files, err := git.LocalDrift(driftCtx, repo.Path, sha)
	if err != nil {
		return fmt.Sprintf("[vecmesh] %s Indexed %s@%s — local drift check unavailable; verify live files on disk before editing.", repo.Name, repo.Branch, short)
	}
	if len(files) == 0 {
		return fmt.Sprintf("[vecmesh] %s Indexed %s@%s — working tree matches index (verify live lines before editing).", repo.Name, repo.Branch, short)
	}
	shown := files
	suffix := ""
	if len(shown) > 5 {
		shown = shown[:5]
		suffix = ", ..."
	}
	noun := "files differ"
	if len(files) == 1 {
		noun = "file differs"
	}
	return fmt.Sprintf("[vecmesh] %s Indexed %s@%s — STALE ON DISK: %d %s locally (%s%s). Read these live files before relying on their indexed snippets or editing.",
		repo.Name, repo.Branch, short, len(files), noun, strings.Join(shown, ", "), suffix)
}

func appendFooters(b *strings.Builder, footers []string) {
	if len(footers) == 0 {
		return
	}
	b.WriteString("\n---\n")
	for _, f := range footers {
		b.WriteString(f + "\n")
	}
}

func textResult(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: strings.TrimSpace(s)},
		},
	}
}

func truncateLines(s string, maxLines int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) <= maxLines {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[:maxLines], "\n") + fmt.Sprintf("\n// ... (%d more lines)", len(lines)-maxLines)
}

func shortOrNone(sha string) string {
	if sha == "" {
		return "none"
	}
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
