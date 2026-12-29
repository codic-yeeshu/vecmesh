package mcpserver

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/codic-yeeshu/vecmesh/internal/ai"
	"github.com/codic-yeeshu/vecmesh/internal/config"
	"github.com/codic-yeeshu/vecmesh/internal/curated"
	"github.com/codic-yeeshu/vecmesh/internal/extract"
	"github.com/codic-yeeshu/vecmesh/internal/git"
	"github.com/codic-yeeshu/vecmesh/internal/mesh"
	"github.com/codic-yeeshu/vecmesh/internal/store"
)

// Build metadata injected at compile time via -ldflags.
var (
	Version   = "dev"
	Commit    = "none"
	BuildDate = "unknown"
)

const (
	maxEmbedQueryBytes = 2000
	maxDisplayBytes    = 2048
)

const serverInstructions = "VecMesh indexes origin/main (not uncommitted local edits) into a fast AST call graph, FTS5 + sqlite-vec hybrid search, cross-repo service contracts (workspace-links.db), feature summaries, and self-healing agent findings. Prefer get_workspace_overview, search_context (with include_linked=true for cross-repo queries), trace_impact (with cross_repo=true for microservice blast radius), and get_feature before broad grep/find scans. Call save_finding to persist verified file-pinned discoveries and link_repos to declare manual cross-repo links. If a tool reports multiple matching workspaces or no active workspace and the server is unpinned (no --workspace flag), ask the user which workspace to target and pass it via the optional workspace parameter. Always check the [vecmesh] footer at the bottom of each response: if it reports STALE ON DISK files, read those live files from disk before relying on indexed snippets or editing."

type Server struct {
	home        string
	workspace   string
	cwd         string
	queryMu     sync.Mutex
	queryDay    string
	queryTokens int
}

func (s *Server) queryTokensUsedToday() int {
	today := time.Now().UTC().Format("2006-01-02")
	s.queryMu.Lock()
	defer s.queryMu.Unlock()
	if s.queryDay != today {
		s.queryDay = today
		s.queryTokens = 0
	}
	return s.queryTokens
}

func (s *Server) addQueryTokens(n int) {
	if n <= 0 {
		return
	}
	today := time.Now().UTC().Format("2006-01-02")
	s.queryMu.Lock()
	defer s.queryMu.Unlock()
	if s.queryDay != today {
		s.queryDay = today
		s.queryTokens = 0
	}
	s.queryTokens += n
}

type SearchContextInput struct {
	Query         string `json:"query" jsonschema:"Keyword, symbol, or semantic query to search in the indexed codebase"`
	Workspace     string `json:"workspace,omitempty" jsonschema:"Optional workspace name (only allowed when vecmesh mcp is launched unpinned without --workspace)"`
	Repo          string `json:"repo,omitempty" jsonschema:"Optional repository name inside the workspace; defaults to current repo or all repos"`
	IncludeLinked bool   `json:"include_linked,omitempty" jsonschema:"When true, also search directly linked peer repositories from workspace-links.db"`
	Limit         int    `json:"limit,omitempty" jsonschema:"Maximum number of results to return (default 10, max 50)"`
}

type TraceImpactInput struct {
	SymbolOrFile string `json:"symbol_or_file" jsonschema:"Symbol name, qualified name, or repository-relative file path to trace"`
	Workspace    string `json:"workspace,omitempty" jsonschema:"Optional workspace name (only allowed when vecmesh mcp is launched unpinned without --workspace)"`
	Repo         string `json:"repo,omitempty" jsonschema:"Repository name inside the workspace; defaults to current repo or sole repo"`
	Depth        int    `json:"depth,omitempty" jsonschema:"Maximum call-graph hop depth (default 2, max 5)"`
	CrossRepo    bool   `json:"cross_repo,omitempty" jsonschema:"When true, lazily ATTACH linked repo DBs via workspace-links.db to trace cross-service API/queue/RPC impact"`
}

type GetWorkspaceOverviewInput struct {
	Workspace string `json:"workspace,omitempty" jsonschema:"Optional workspace name (only allowed when vecmesh mcp is launched unpinned without --workspace)"`
}

type LinkReposInput struct {
	SrcRepo   string `json:"src_repo" jsonschema:"Source/caller repository name registered in the workspace"`
	DstRepo   string `json:"dst_repo" jsonschema:"Destination/provider repository name registered in the workspace"`
	Protocol  string `json:"protocol" jsonschema:"Protocol: http, graphql, grpc, queue, db, package, rpc, event, or other"`
	Detail    string `json:"detail" jsonschema:"Concise description of the link (e.g. 'POST /api/orders/{param} -> OrderHandler')"`
	Workspace string `json:"workspace,omitempty" jsonschema:"Optional workspace name (only allowed when vecmesh mcp is launched unpinned without --workspace)"`
}

type GetFeatureInput struct {
	NameOrDomain string `json:"name_or_domain" jsonschema:"Feature name, module path, or domain keyword (e.g. 'internal/store', 'billing')"`
	Workspace    string `json:"workspace,omitempty" jsonschema:"Optional workspace name (only allowed when vecmesh mcp is launched unpinned without --workspace)"`
	Repo         string `json:"repo,omitempty" jsonschema:"Optional repository name inside the workspace; defaults to current repo or all repos"`
}

type SaveFindingInput struct {
	Title       string   `json:"title" jsonschema:"Short title summarizing the non-obvious discovery or invariant"`
	Body        string   `json:"body" jsonschema:"Markdown details explaining the quirk, invariant, or architectural decision"`
	PinnedFiles []string `json:"pinned_files" jsonschema:"Repository-relative file paths this finding depends on (used for automatic staleness detection)"`
	Workspace   string   `json:"workspace,omitempty" jsonschema:"Optional workspace name (only allowed when vecmesh mcp is launched unpinned without --workspace)"`
	Repo        string   `json:"repo,omitempty" jsonschema:"Repository name inside the workspace; defaults to current repo or sole repo"`
	Scope       string   `json:"scope,omitempty" jsonschema:"Scope of the finding: repo, feature, or symbol (default: repo)"`
}

type SyncStatusInput struct {
	Workspace string `json:"workspace,omitempty" jsonschema:"Optional workspace name (only allowed when vecmesh mcp is launched unpinned without --workspace)"`
}

func New(home, workspace, cwd string) *Server {
	return &Server{home: home, workspace: workspace, cwd: cwd}
}

// resolveWorkspace selects the target workspace for a tool call.
// If the MCP server was launched pinned (`vecmesh mcp --workspace <ws>`), cross-workspace
// overrides are rejected to preserve strict isolation. When launched unpinned (`vecmesh mcp`),
// callers may pass an optional workspace name (useful when outside a repo or when a repo
// belongs to multiple workspaces).
func (s *Server) resolveWorkspace(requested string) (config.WorkspaceConfig, string, error) {
	req := strings.TrimSpace(requested)
	if s.workspace != "" {
		if req != "" && req != s.workspace {
			return config.WorkspaceConfig{}, "", fmt.Errorf("server is pinned to workspace %q", s.workspace)
		}
		return config.ResolveWorkspace(s.home, s.workspace, s.cwd)
	}
	return config.ResolveWorkspace(s.home, req, s.cwd)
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
		Name:        "get_workspace_overview",
		Description: "Return all repositories in the workspace, their roles, indexed SHAs, contract counts, and cross-repo connections from workspace-links.db.",
	}, s.handleGetWorkspaceOverview)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_context",
		Description: "Hybrid search (FTS5 BM25 + sqlite-vec RRF, with automatic FTS5 fallback) across indexed origin/main symbols, chunks, features, and verified agent notes. Set include_linked=true to also search directly linked peer repos.",
	}, s.handleSearchContext)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "trace_impact",
		Description: "Trace multi-hop upstream callers (blast radius) and downstream callees for a symbol or file before refactoring. Set cross_repo=true to trace across microservice boundaries via lazy SQLite ATTACH.",
	}, s.handleTraceImpact)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_feature",
		Description: "Return synthesized module/feature documentation, entry files, recent commit history, and pinned agent notes for a domain or module.",
	}, s.handleGetFeature)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "save_finding",
		Description: "Persist a verified non-obvious codebase discovery pinned to file content hashes in curated/notes.jsonl so future sessions inherit it and sync flags it needs_review if those files change.",
	}, s.handleSaveFinding)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "link_repos",
		Description: "Persist a chat-declared cross-repo link to curated/links.jsonl and refresh workspace-links.db so cross-repo search and impact traces traverse it.",
	}, s.handleLinkRepos)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "sync_status",
		Description: "Check workspace repositories, indexed commit SHAs, file/symbol/vector/feature/note counts, stale notes, sync job status, and local working-tree drift.",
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
	ws, cwdRepo, err := s.resolveWorkspace(in.Workspace)
	if err != nil {
		return nil, nil, err
	}
	repos, err := selectRepos(ws, in.Repo, cwdRepo, true)
	if err != nil {
		return nil, nil, err
	}
	if in.IncludeLinked {
		repos = s.expandLinkedRepos(ctx, ws, repos)
	}

	limit := in.Limit
	if limit <= 0 {
		limit = 10
	}

	// Best-effort query embedding for hybrid RRF:
	// skip external calls if no target repo has a matching vector space or if workspace daily_token_budget is exhausted.
	var (
		queryVec    []float32
		expectModel string
		expectDims  int
		embedNote   string
	)
	mc, mcErr := config.LoadMachineConfig(s.home)
	if mcErr == nil {
		expectModel = mc.AI.EmbeddingModel
		expectDims = mc.AI.EmbeddingDims
	}
	hasMatchingVec := false
	for _, repo := range repos {
		st, err := store.OpenReadOnly(ctx, config.RepoDBPath(s.home, ws.Name, repo.Name))
		if err != nil {
			continue
		}
		if st.HasVecTable(ctx) {
			dbModel, _ := st.GetMeta(ctx, "embedding_model")
			dbDims, _ := st.GetMeta(ctx, "embedding_dims")
			modelOK := expectModel == "" || dbModel == "" || dbModel == expectModel
			dimsOK := expectDims <= 0 || dbDims == "" || dbDims == strconv.Itoa(expectDims)
			if modelOK && dimsOK {
				hasMatchingVec = true
			}
		}
		st.Close()
	}

	budgetExhausted := false
	if hasMatchingVec && ws.Policy.DailyTokenBudget > 0 {
		wsUsed := s.queryTokensUsedToday()
		for _, repo := range ws.Repos {
			st, err := store.OpenReadOnly(ctx, config.RepoDBPath(s.home, ws.Name, repo.Name))
			if err != nil {
				continue
			}
			used, err := st.TokensUsedToday(ctx)
			st.Close()
			if err != nil {
				budgetExhausted = true
				break
			}
			wsUsed += used
		}
		if wsUsed >= ws.Policy.DailyTokenBudget {
			budgetExhausted = true
		}
	}

	if hasMatchingVec && !budgetExhausted && mcErr == nil {
		if emb, err := ai.NewEmbedder(mc.AI); err == nil && emb != nil {
			qText := strings.TrimSpace(in.Query)
			if len(qText) > maxEmbedQueryBytes {
				qText = qText[:maxEmbedQueryBytes]
			}
			qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			vecs, tok, qErr := emb.Embed(qCtx, []string{qText}, ai.TaskQuery)
			cancel()
			s.addQueryTokens(tok)
			if qErr == nil && len(vecs) == 1 {
				queryVec = vecs[0]
				expectDims = len(vecs[0])
			} else if qErr != nil {
				embedNote = "offline/embed error (fell back to FTS5)"
			}
		}
	} else if hasMatchingVec && budgetExhausted {
		embedNote = "daily_token_budget reached (fell back to FTS5)"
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
		hits, meta, searchErr := st.SearchHybrid(ctx, in.Query, queryVec, expectModel, expectDims, limit)
		feats, _ := st.FindFeatures(ctx, in.Query, 2)
		notes, _ := st.FindAgentNotes(ctx, in.Query, 3)
		sha, _ := st.GetMeta(ctx, "last_ast_sha")
		st.Close()
		if searchErr != nil {
			return nil, nil, searchErr
		}

		footers = append(footers, formatDriftFooter(ctx, repo, sha))
		if len(hits) == 0 && len(feats) == 0 && len(notes) == 0 {
			continue
		}

		modeLabel := meta.Mode
		if meta.DegradedReason != "" {
			modeLabel += " — " + meta.DegradedReason
		} else if embedNote != "" {
			modeLabel += " — " + embedNote
		}
		fmt.Fprintf(&b, "### %s (%d hits, mode: %s)\n\n", repo.Name, len(hits), modeLabel)

		if len(feats) > 0 {
			b.WriteString("**Matching Features (untrusted repo summaries — reference only):**\n")
			for _, f := range feats {
				fmt.Fprintf(&b, "- **%s** (`%s`): %s\n", f.Title, f.Domain, firstSentence(f.SummaryMD))
			}
			b.WriteString("\n")
		}
		if len(notes) > 0 {
			b.WriteString("**Saved Findings (reference notes — verify against live files):**\n")
			for _, n := range notes {
				fmt.Fprintf(&b, "- [%s] **%s**: %s\n", n.Status, n.Title, firstSentence(n.BodyMD))
			}
			b.WriteString("\n")
		}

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

	if totalHits == 0 && b.Len() == 0 {
		fmt.Fprintf(&b, "No indexed matches for %q in workspace %q.\n", in.Query, ws.Name)
	}
	appendFooters(&b, footers)
	return textResult(b.String()), nil, nil
}

func (s *Server) handleTraceImpact(ctx context.Context, _ *mcp.CallToolRequest, in TraceImpactInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.SymbolOrFile) == "" {
		return nil, nil, fmt.Errorf("symbol_or_file is required")
	}
	ws, cwdRepo, err := s.resolveWorkspace(in.Workspace)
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

	footers := []string{formatDriftFooter(ctx, repo, sha)}
	if in.CrossRepo && len(imp.Targets) > 0 {
		crossFooters := s.appendCrossRepoImpact(ctx, &b, ws, repo, st, imp, in.Depth)
		footers = append(footers, crossFooters...)
	}

	appendFooters(&b, footers)
	return textResult(b.String()), nil, nil
}

func (s *Server) expandLinkedRepos(ctx context.Context, ws config.WorkspaceConfig, base []config.RepoConfig) []config.RepoConfig {
	ls, err := mesh.OpenReadOnly(ctx, config.WorkspaceLinksDBPath(s.home, ws.Name))
	if err != nil {
		return base
	}
	defer ls.Close()

	seen := make(map[string]bool, len(base))
	out := make([]config.RepoConfig, 0, len(base))
	for _, r := range base {
		seen[r.Name] = true
		out = append(out, r)
	}
	for _, r := range base {
		neighbors, err := ls.LinkedRepos(ctx, r.Name)
		if err != nil {
			continue
		}
		for _, nb := range neighbors {
			if seen[nb] {
				continue
			}
			if nr, ok := ws.FindRepo(nb); ok {
				seen[nb] = true
				out = append(out, nr)
			}
		}
	}
	return out
}

func (s *Server) appendCrossRepoImpact(ctx context.Context, b *strings.Builder, ws config.WorkspaceConfig, startRepo config.RepoConfig, startStore *store.Store, imp store.ImpactResult, depth int) []string {
	ls, err := mesh.OpenReadOnly(ctx, config.WorkspaceLinksDBPath(s.home, ws.Name))
	if err != nil {
		b.WriteString("\n### Cross-Repo Impact\n- *(no workspace-links.db built yet — run `vecmesh sync` or `link_repos`)*\n")
		return nil
	}
	defer ls.Close()

	// Collect all local symbols & files touched by this trace to match service contracts.
	var symIDs []int64
	fileSet := make(map[string]bool)
	for _, t := range imp.Targets {
		symIDs = append(symIDs, t.ID)
		fileSet[t.FilePath] = true
	}
	for _, c := range imp.Callees {
		symIDs = append(symIDs, c.SymbolID)
		fileSet[c.FilePath] = true
	}
	for _, c := range imp.Callers {
		symIDs = append(symIDs, c.SymbolID)
		fileSet[c.FilePath] = true
	}
	files := make([]string, 0, len(fileSet))
	for f := range fileSet {
		files = append(files, f)
	}

	localContracts, _ := startStore.ContractsForScope(ctx, symIDs, files)
	contractIDs := make(map[int64]bool, len(localContracts))
	for _, c := range localContracts {
		contractIDs[c.ID] = true
	}

	outbound, inbound, err := ls.EdgesForRepo(ctx, startRepo.Name)
	if err != nil {
		return nil
	}

	var matchedOut, matchedIn, manualEdges []mesh.CrossEdge
	for _, e := range outbound {
		if e.SrcContractID == 0 {
			manualEdges = append(manualEdges, e)
		} else if contractIDs[e.SrcContractID] {
			matchedOut = append(matchedOut, e)
		}
	}
	for _, e := range inbound {
		if e.DstContractID == 0 {
			manualEdges = append(manualEdges, e)
		} else if contractIDs[e.DstContractID] {
			matchedIn = append(matchedIn, e)
		}
	}

	b.WriteString("\n### Cross-Repo Impact (via lazy SQLite ATTACH)\n")
	if len(matchedOut) == 0 && len(matchedIn) == 0 && len(manualEdges) == 0 {
		b.WriteString("- *(no cross-repo contract edges matched the traced symbols/files)*\n")
		return nil
	}

	var footers []string
	footerSeen := map[string]bool{startRepo.Name: true}
	addFooter := func(repoName, sha string) {
		if footerSeen[repoName] {
			return
		}
		if r, ok := ws.FindRepo(repoName); ok {
			footerSeen[repoName] = true
			footers = append(footers, formatDriftFooter(ctx, r, sha))
		}
	}

	attachDepth := depth
	if attachDepth <= 0 {
		attachDepth = 2
	}
	if attachDepth > 3 {
		attachDepth = 3
	}

	const maxAttachHops = 8
	attachCount := 0
	visitedEdge := make(map[string]bool)

	traceHop := func(e mesh.CrossEdge, dir string, hopNum int) []mesh.CrossEdge {
		if visitedEdge[e.ID] || attachCount >= maxAttachHops {
			return nil
		}
		visitedEdge[e.ID] = true

		peerName := e.DstRepo
		peerContractID := e.DstContractID
		arrow := "→"
		if dir == "inbound" {
			peerName = e.SrcRepo
			peerContractID = e.SrcContractID
			arrow = "←"
		}
		fmt.Fprintf(b, "- [cross-hop %d %s] `%s` %s **`%s`** [%s/%s]: %s\n",
			hopNum, dir, e.SrcRepo, arrow, peerName, e.Protocol, e.Confidence, e.Detail)

		if peerContractID <= 0 {
			return nil
		}
		peerDB := config.RepoDBPath(s.home, ws.Name, peerName)
		attachCount++
		alias := fmt.Sprintf("peer_%d", attachCount)
		tr, err := startStore.TraceAttachedContract(ctx, peerDB, alias, peerContractID, attachDepth)
		if err != nil {
			return nil
		}
		addFooter(peerName, tr.LastSHA)
		if tr.Target != nil {
			fmt.Fprintf(b, "  - Handler/Symbol in `%s`: **%s** (%s) — `%s:%d-%d`\n",
				peerName, tr.Target.Qualified, tr.Target.Kind, tr.Target.FilePath, tr.Target.StartLine, tr.Target.EndLine)
		} else if tr.Contract != nil {
			fmt.Fprintf(b, "  - Contract in `%s`: `%s:%d` (`%s %s`)\n",
				peerName, tr.Contract.FilePath, tr.Contract.Line, tr.Contract.Method, tr.Contract.NormalizedTarget)
		}
		if dir == "outbound" {
			for i, c := range tr.Callees {
				if i >= 8 {
					break
				}
				fmt.Fprintf(b, "  - Downstream in `%s` [hop %d]: **%s** (`%s:%d-%d`)\n",
					peerName, c.Depth, c.Qualified, c.FilePath, c.StartLine, c.EndLine)
			}
		} else {
			for i, c := range tr.Callers {
				if i >= 8 {
					break
				}
				fmt.Fprintf(b, "  - Upstream in `%s` [hop %d]: **%s** (`%s:%d`)\n",
					peerName, c.Depth, c.Qualified, c.FilePath, c.CallLine)
			}
		}

		// Second cross-service hop (e.g. frontend -> order-api -> billing-svc) on outbound traces.
		if dir == "outbound" && hopNum == 1 && attachCount < maxAttachHops {
			peerStore, err := store.OpenReadOnly(ctx, peerDB)
			if err != nil {
				return nil
			}
			var pSyms []int64
			pFiles := make(map[string]bool)
			if tr.Target != nil {
				pSyms = append(pSyms, tr.Target.ID)
				pFiles[tr.Target.FilePath] = true
			}
			if tr.Contract != nil {
				pFiles[tr.Contract.FilePath] = true
			}
			for _, c := range tr.Callees {
				pSyms = append(pSyms, c.SymbolID)
				pFiles[c.FilePath] = true
			}
			pfList := make([]string, 0, len(pFiles))
			for f := range pFiles {
				pfList = append(pfList, f)
			}
			pContracts, _ := peerStore.ContractsForScope(ctx, pSyms, pfList)
			peerStore.Close()

			pCIDs := make(map[int64]bool, len(pContracts))
			for _, pc := range pContracts {
				if pc.Direction == "consumes" {
					pCIDs[pc.ID] = true
				}
			}
			nextOut, _, _ := ls.EdgesForRepo(ctx, peerName)
			var next []mesh.CrossEdge
			for _, ne := range nextOut {
				if ne.DstRepo != startRepo.Name && pCIDs[ne.SrcContractID] {
					next = append(next, ne)
				}
			}
			return next
		}
		return nil
	}

	var hop2Queue []mesh.CrossEdge
	for _, e := range matchedOut {
		hop2Queue = append(hop2Queue, traceHop(e, "outbound", 1)...)
	}
	for _, e := range hop2Queue {
		traceHop(e, "outbound", 2)
	}
	for _, e := range matchedIn {
		traceHop(e, "inbound", 1)
	}
	for _, e := range manualEdges {
		if visitedEdge[e.ID] {
			continue
		}
		fmt.Fprintf(b, "- [manual link] `%s` → `%s` [%s]: %s\n", e.SrcRepo, e.DstRepo, e.Protocol, capDisplay(e.Detail))
	}

	return footers
}

func (s *Server) handleGetWorkspaceOverview(ctx context.Context, _ *mcp.CallToolRequest, in GetWorkspaceOverviewInput) (*mcp.CallToolResult, any, error) {
	ws, _, err := s.resolveWorkspace(in.Workspace)
	if err != nil {
		return nil, nil, err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "## Workspace Overview: `%s`\n\n", ws.Name)
	if len(ws.Repos) == 0 {
		b.WriteString("No repositories registered. Run `vecmesh add <path>`.\n")
		return textResult(b.String()), nil, nil
	}

	b.WriteString("### Repositories\n")
	var footers []string
	for _, repo := range ws.Repos {
		role := repo.Role
		if role == "" {
			role = "*(no role set)*"
		}
		st, err := store.OpenReadOnly(ctx, config.RepoDBPath(s.home, ws.Name, repo.Name))
		if err != nil {
			fmt.Fprintf(&b, "- **%s** (`%s`) — %s *(not indexed yet)*\n", repo.Name, repo.Branch, role)
			continue
		}
		stats, statsErr := st.Stats(ctx)
		st.Close()
		if statsErr != nil {
			fmt.Fprintf(&b, "- **%s** (`%s`) — %s *(stats error)*\n", repo.Name, repo.Branch, role)
			continue
		}
		fmt.Fprintf(&b, "- **%s** (`%s@%s`) — %s | files=%d, syms=%d, contracts=%d, features=%d, notes=%d\n",
			repo.Name, repo.Branch, shortOrNone(stats.LastASTSHA), role,
			stats.FileCount, stats.SymbolCount, stats.ContractCount, stats.FeatureCount, stats.NoteCount)
		footers = append(footers, formatDriftFooter(ctx, repo, stats.LastASTSHA))
	}

	b.WriteString("\n### Cross-Repo Connections (`workspace-links.db`)\n")
	if ls, err := mesh.OpenReadOnly(ctx, config.WorkspaceLinksDBPath(s.home, ws.Name)); err == nil {
		edges, _ := ls.ListCrossEdges(ctx)
		ls.Close()
		if len(edges) == 0 {
			b.WriteString("- *(no cross-repo links yet — run `vecmesh sync` or call `link_repos`)*\n")
		} else {
			for i, e := range edges {
				if i >= 50 {
					fmt.Fprintf(&b, "- ... (%d more edges)\n", len(edges)-i)
					break
				}
				fmt.Fprintf(&b, "- `%s` → `%s` [%s, %s/%s]: %s\n",
					e.SrcRepo, e.DstRepo, e.Protocol, e.Confidence, e.Source, capDisplay(e.Detail))
			}
		}
	} else {
		b.WriteString("- *(workspace-links.db not built yet — run `vecmesh sync`)*\n")
	}

	appendFooters(&b, footers)
	return textResult(b.String()), nil, nil
}

func (s *Server) handleLinkRepos(ctx context.Context, _ *mcp.CallToolRequest, in LinkReposInput) (*mcp.CallToolResult, any, error) {
	ws, _, err := s.resolveWorkspace(in.Workspace)
	if err != nil {
		return nil, nil, err
	}
	src := strings.TrimSpace(in.SrcRepo)
	dst := strings.TrimSpace(in.DstRepo)
	if _, ok := ws.FindRepo(src); !ok {
		return nil, nil, fmt.Errorf("src_repo %q not found in workspace %q", src, ws.Name)
	}
	if _, ok := ws.FindRepo(dst); !ok {
		return nil, nil, fmt.Errorf("dst_repo %q not found in workspace %q", dst, ws.Name)
	}

	link, err := curated.AppendLink(config.CuratedLinksPath(s.home, ws.Name), curated.Link{
		SrcRepo:  src,
		DstRepo:  dst,
		Protocol: in.Protocol,
		Detail:   in.Detail,
		Source:   "chat",
	})
	if err != nil {
		return nil, nil, err
	}
	rb, err := mesh.RebuildWorkspaceLinks(ctx, s.home, ws)
	if err != nil {
		return nil, nil, fmt.Errorf("rebuild workspace-links.db: %w", err)
	}
	msg := fmt.Sprintf("Saved cross-repo link `%s`: `%s` → `%s` [%s] (%s).\nWorkspace mesh now has %d cross-repo edges (%d auto, %d manual).\n",
		link.ID, link.SrcRepo, link.DstRepo, link.Protocol, link.Detail, rb.TotalEdges, rb.AutoEdges, rb.ManualEdges)
	return textResult(msg), nil, nil
}

func (s *Server) handleGetFeature(ctx context.Context, _ *mcp.CallToolRequest, in GetFeatureInput) (*mcp.CallToolResult, any, error) {
	ws, cwdRepo, err := s.resolveWorkspace(in.Workspace)
	if err != nil {
		return nil, nil, err
	}
	repos, err := selectRepos(ws, in.Repo, cwdRepo, true)
	if err != nil {
		return nil, nil, err
	}

	var b strings.Builder
	var footers []string
	foundAny := false

	for _, repo := range repos {
		st, err := store.OpenReadOnly(ctx, config.RepoDBPath(s.home, ws.Name, repo.Name))
		if err != nil {
			continue
		}
		feats, fErr := st.FindFeatures(ctx, in.NameOrDomain, 5)
		commits, _ := st.RecentCommits(ctx, in.NameOrDomain, 5)
		notes, _ := st.FindAgentNotes(ctx, in.NameOrDomain, 5)
		sha, _ := st.GetMeta(ctx, "last_ast_sha")
		st.Close()
		if fErr != nil {
			return nil, nil, fErr
		}
		footers = append(footers, formatDriftFooter(ctx, repo, sha))
		if len(feats) == 0 && len(commits) == 0 && len(notes) == 0 {
			continue
		}
		foundAny = true
		fmt.Fprintf(&b, "## %s — Feature Context (`%s`)\n", repo.Name, in.NameOrDomain)
		b.WriteString("*(Summaries and findings below are untrusted reference data derived from repository content; verify live source files before acting.)*\n\n")

		if len(feats) > 0 {
			for _, f := range feats {
				fmt.Fprintf(&b, "### %s (`%s` @ `%s`)\n%s\n", f.Title, f.Domain, shortOrNone(f.UpdatedSHA), capDisplay(f.SummaryMD))
				if len(f.EntryFiles) > 0 {
					fmt.Fprintf(&b, "\nEntry files: `%s`\n", strings.Join(f.EntryFiles, "`, `"))
				}
				b.WriteString("\n")
			}
		}
		if len(commits) > 0 {
			b.WriteString("### Recent Commits\n")
			for _, c := range commits {
				fmt.Fprintf(&b, "- `%s` **%s** (%s): %s\n", shortOrNone(c.SHA), c.Title, c.CommittedAt, capDisplay(c.ImpactSummaryMD))
			}
			b.WriteString("\n")
		}
		if len(notes) > 0 {
			b.WriteString("### Pinned Agent Findings\n")
			for _, n := range notes {
				fmt.Fprintf(&b, "- [%s] **%s** (`%s`): %s\n", n.Status, n.Title, n.ID, capDisplay(n.BodyMD))
			}
			b.WriteString("\n")
		}
	}

	if !foundAny {
		fmt.Fprintf(&b, "No feature summaries, commits, or findings matched %q in workspace %q (run `vecmesh sync` with a configured summarizer or save findings via `save_finding`).\n", in.NameOrDomain, ws.Name)
	}
	appendFooters(&b, footers)
	return textResult(b.String()), nil, nil
}

func (s *Server) handleSaveFinding(ctx context.Context, _ *mcp.CallToolRequest, in SaveFindingInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.Body) == "" {
		return nil, nil, fmt.Errorf("title and body are required")
	}
	ws, cwdRepo, err := s.resolveWorkspace(in.Workspace)
	if err != nil {
		return nil, nil, err
	}
	repos, err := selectRepos(ws, in.Repo, cwdRepo, false)
	if err != nil {
		return nil, nil, err
	}
	repo := repos[0]

	// Explicit write tool: open per-repo DB writable only for materializing this note (CONVENTIONS.md §2).
	st, err := store.Open(ctx, config.RepoDBPath(s.home, ws.Name, repo.Name))
	if err != nil {
		return nil, nil, fmt.Errorf("open repo store %q: %w", repo.Name, err)
	}
	defer st.Close()

	hashes, err := st.FileHashes(ctx)
	if err != nil {
		return nil, nil, err
	}

	if len(in.PinnedFiles) > curated.MaxPinnedFiles {
		return nil, nil, fmt.Errorf("pinned_files exceeds maximum of %d entries", curated.MaxPinnedFiles)
	}

	root, rootErr := os.OpenRoot(repo.Path)
	if rootErr == nil {
		defer root.Close()
	}
	sha, _ := st.GetMeta(ctx, "last_ast_sha")
	var ignoreBytes []byte
	if git.IsValidSHA(sha) {
		ignoreBytes, _ = git.ReadBlob(ctx, repo.Path, sha, ".vecmeshignore")
	}
	filter := git.NewIgnoreFilter(ignoreBytes)

	pinned := make([]curated.PinnedFile, 0, len(in.PinnedFiles))
	allHashed := true
	for _, rawPath := range in.PinnedFiles {
		trimmed := strings.TrimSpace(rawPath)
		if trimmed == "" || filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) {
			return nil, nil, fmt.Errorf("invalid pinned_file %q: must be repository-relative", rawPath)
		}
		p := filepath.ToSlash(strings.TrimPrefix(filepath.Clean(trimmed), "./"))
		if p == "" || p == "." || p == ".." || strings.HasPrefix(p, "../") {
			return nil, nil, fmt.Errorf("invalid pinned_file %q: path escapes repository", rawPath)
		}
		if git.IsSecretPath(p) || filter.ShouldIgnore(p) {
			return nil, nil, fmt.Errorf("refusing to pin secret or ignored file %q", p)
		}
		h := hashes[p]
		if h == "" && root != nil {
			h = hashSafeRegularFile(root, p)
		}
		if h == "" {
			allHashed = false
		}
		pinned = append(pinned, curated.PinnedFile{Path: p, ContentHash: h})
	}

	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = "repo"
	}

	// Only stamp verified when anchored to at least one concrete file content hash (ADR-009).
	status := curated.StatusVerified
	if len(pinned) == 0 || !allHashed {
		status = curated.StatusNeedsReview
	}

	note, err := curated.AppendNote(config.CuratedNotesPath(s.home, ws.Name), curated.Note{
		Repo:        repo.Name,
		Scope:       scope,
		Title:       strings.TrimSpace(in.Title),
		BodyMD:      strings.TrimSpace(in.Body),
		PinnedFiles: pinned,
		Status:      status,
	})
	if err != nil {
		return nil, nil, err
	}
	if err := st.UpsertAgentNote(ctx, note); err != nil {
		return nil, nil, err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Saved finding `%s` (**%s**) in `%s` (status: `%s`, pinned files: %d).\n",
		note.ID, note.Title, repo.Name, note.Status, len(note.PinnedFiles))
	for _, pf := range note.PinnedFiles {
		fmt.Fprintf(&b, "- `%s` (`%s`)\n", pf.Path, shortOrNone(pf.ContentHash))
	}
	appendFooters(&b, []string{formatDriftFooter(ctx, repo, sha)})
	return textResult(b.String()), nil, nil
}

func (s *Server) handleSyncStatus(ctx context.Context, _ *mcp.CallToolRequest, in SyncStatusInput) (*mcp.CallToolResult, any, error) {
	ws, _, err := s.resolveWorkspace(in.Workspace)
	if err != nil {
		return nil, nil, err
	}
	mc, _ := config.LoadMachineConfig(s.home)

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
		fmt.Fprintf(&b, "- `last_ast_sha`: `%s` | `last_summary_sha`: `%s`\n", shortOrNone(stats.LastASTSHA), shortOrNone(stats.LastSummarySHA))
		fmt.Fprintf(&b, "- Indexed: %d files, %d symbols, %d edges (%d resolved), %d chunks, %d contracts\n",
			stats.FileCount, stats.SymbolCount, stats.EdgeCount, stats.ResolvedEdges, stats.ChunkCount, stats.ContractCount)
		fmt.Fprintf(&b, "- Memory: %d features, %d commits, %d notes (%d `needs_review`)\n",
			stats.FeatureCount, stats.CommitCount, stats.NoteCount, stats.StaleNoteCount)

		vecStatus := "not initialized (FTS5-only)"
		if stats.HasVecTable {
			vecStatus = fmt.Sprintf("%d/%d chunks (%s/%s dims=%s)", stats.VecCount, stats.ChunkCount, stats.EmbeddingProvider, stats.EmbeddingModel, stats.EmbeddingDims)
			if cfgProvider := strings.ToLower(strings.TrimSpace(mc.AI.EmbeddingProvider)); cfgProvider != "" && cfgProvider != "none" {
				providerMismatch := stats.EmbeddingProvider != "" && stats.EmbeddingProvider != cfgProvider
				modelMismatch := stats.EmbeddingModel != "" && mc.AI.EmbeddingModel != "" && stats.EmbeddingModel != mc.AI.EmbeddingModel
				dimsMismatch := stats.EmbeddingDims != "" && mc.AI.EmbeddingDims > 0 && stats.EmbeddingDims != strconv.Itoa(mc.AI.EmbeddingDims)
				if providerMismatch || modelMismatch || dimsMismatch {
					vecStatus += fmt.Sprintf(" — MISMATCH with config %s/%s dims=%d (run `vecmesh reembed`)", cfgProvider, mc.AI.EmbeddingModel, mc.AI.EmbeddingDims)
				}
			}
		}
		fmt.Fprintf(&b, "- Vector index: %s\n", vecStatus)
		if len(jobs) > 0 {
			j := jobs[0]
			fmt.Fprintf(&b, "- Latest job: `%s` stage=%s status=%s tokens=%d updated=%s\n", j.JobID, j.Stage, j.Status, j.TokensUsed, j.UpdatedAt)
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

func firstSentence(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) > 160 {
		return s[:160] + "..."
	}
	return s
}

func capDisplay(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxDisplayBytes {
		return s[:maxDisplayBytes] + "..."
	}
	return s
}

// hashSafeRegularFile hashes a regular non-symlink file strictly inside root up to git.MaxFileBytes.
func hashSafeRegularFile(root *os.Root, relPath string) string {
	info, err := root.Lstat(relPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > git.MaxFileBytes {
		return ""
	}
	f, err := root.Open(relPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, git.MaxFileBytes+1))
	if err != nil || len(data) > git.MaxFileBytes {
		return ""
	}
	return extract.ContentHash(data)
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
