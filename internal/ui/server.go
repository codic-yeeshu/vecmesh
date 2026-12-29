package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/codic-yeeshu/vecmesh/internal/ai"
	"github.com/codic-yeeshu/vecmesh/internal/cloud"
	"github.com/codic-yeeshu/vecmesh/internal/config"
	"github.com/codic-yeeshu/vecmesh/internal/curated"
	"github.com/codic-yeeshu/vecmesh/internal/mesh"
	"github.com/codic-yeeshu/vecmesh/internal/store"
	vmsync "github.com/codic-yeeshu/vecmesh/internal/sync"
)

const maxJSONBodyBytes = 256 * 1024

type StreamEvent struct {
	Time    string `json:"time"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// Server serves the embedded React control plane and REST + SSE API on localhost only (ADR-003).
type Server struct {
	home     string
	provider func(config.SyncConfig) (cloud.StorageProvider, error)

	mu   sync.Mutex
	subs map[string]map[chan StreamEvent]struct{}
}

func New(home string) *Server {
	return &Server{
		home:     home,
		provider: cloud.NewProvider,
		subs:     make(map[string]map[chan StreamEvent]struct{}),
	}
}

func (s *Server) publish(wsName, kind, msg string) {
	ev := StreamEvent{
		Time:    time.Now().Format("15:04:05"),
		Kind:    kind,
		Message: msg,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.subs[wsName] {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (s *Server) subscribe(wsName string) (chan StreamEvent, func()) {
	ch := make(chan StreamEvent, 32)
	s.mu.Lock()
	if s.subs[wsName] == nil {
		s.subs[wsName] = make(map[chan StreamEvent]struct{})
	}
	s.subs[wsName][ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		delete(s.subs[wsName], ch)
		close(ch)
		s.mu.Unlock()
	}
}

// ValidateLoopbackAddr guarantees `vecmesh ui` only binds to loopback interfaces (127.0.0.1 / localhost / ::1).
func ValidateLoopbackAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid ui listen address %q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("refusing to bind vecmesh ui to non-loopback host %q (use 127.0.0.1:<port>)", host)
	}
	return nil
}

// Handler returns the complete HTTP handler (REST + SSE + embedded React SPA).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/workspaces", s.handleWorkspaces)
	mux.HandleFunc("/api/config", s.handleMachineConfig)
	mux.HandleFunc("/api/workspaces/", s.handleWorkspaceSubroutes)
	mux.Handle("/", staticHandler())

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		// Guard mutating endpoints against cross-origin browser CSRF / DNS rebinding.
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
			if origin := r.Header.Get("Origin"); origin != "" && !isLoopbackOrigin(origin) {
				http.Error(w, "forbidden cross-origin request", http.StatusForbidden)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

// ListenAndServe starts the local HTTP server until ctx is cancelled.
func (s *Server) ListenAndServe(ctx context.Context, addr string) error {
	if addr == "" {
		addr = "127.0.0.1:7337"
	}
	if err := ValidateLoopbackAddr(addr); err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return srv.Shutdown(shutCtx)
	case err := <-errCh:
		return err
	}
}

func isLoopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	h := u.Hostname()
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) handleWorkspaces(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	list, err := config.ListWorkspaces(s.home)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if list == nil {
		list = []string{}
	}
	mc, _ := config.LoadMachineConfig(s.home)
	writeJSON(w, map[string]any{
		"workspaces": list,
		"default":    mc.DefaultWorkspace,
	})
}

func (s *Server) handleMachineConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		mc, err := config.LoadMachineConfig(s.home)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// Never return raw API keys over HTTP.
		writeJSON(w, map[string]any{
			"default_workspace":     mc.DefaultWorkspace,
			"use_default_workspace": mc.UseDefaultWorkspace,
			"embedding_provider":    mc.AI.EmbeddingProvider,
			"embedding_model":       mc.AI.EmbeddingModel,
			"embedding_dims":        mc.AI.EmbeddingDims,
			"summarizer_provider":   mc.AI.SummarizerProvider,
			"summarizer_model":      mc.AI.SummarizerModel,
			"ollama_host":           mc.AI.EffectiveOllamaHost(),
			"openai_base_url":       mc.AI.EffectiveOpenAIBaseURL(),
			"gemini_key_configured": mc.AI.EffectiveGeminiKey() != "",
			"openai_key_configured": mc.AI.EffectiveOpenAIKey() != "",
		})
	case http.MethodPut:
		var in struct {
			DefaultWorkspace    string `json:"default_workspace"`
			UseDefaultWorkspace *bool  `json:"use_default_workspace"`
			EmbeddingProvider   string `json:"embedding_provider"`
			EmbeddingModel     string `json:"embedding_model"`
			EmbeddingDims      int    `json:"embedding_dims"`
			SummarizerProvider string `json:"summarizer_provider"`
			SummarizerModel    string `json:"summarizer_model"`
			OllamaHost         string `json:"ollama_host"`
			OpenAIBaseURL      string `json:"openai_base_url"`
		}
		if err := readJSON(w, r, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mc, err := config.LoadMachineConfig(s.home)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if in.DefaultWorkspace != "" {
			if err := config.ValidateSlug("workspace name", in.DefaultWorkspace); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mc.DefaultWorkspace = in.DefaultWorkspace
		}
		if in.UseDefaultWorkspace != nil {
			mc.UseDefaultWorkspace = *in.UseDefaultWorkspace
		}
		if in.EmbeddingProvider != "" {
			mc.AI.EmbeddingProvider = in.EmbeddingProvider
		}
		if in.EmbeddingModel != "" {
			mc.AI.EmbeddingModel = in.EmbeddingModel
		}
		if in.EmbeddingDims > 0 {
			mc.AI.EmbeddingDims = in.EmbeddingDims
		}
		if in.SummarizerProvider != "" {
			mc.AI.SummarizerProvider = in.SummarizerProvider
		}
		if in.SummarizerModel != "" {
			mc.AI.SummarizerModel = in.SummarizerModel
		}
		mc.AI.OllamaHost = in.OllamaHost
		mc.AI.OpenAIBaseURL = in.OpenAIBaseURL
		if err := config.SaveMachineConfig(s.home, mc); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"status": "saved"})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleWorkspaceSubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/workspaces/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}
	wsName := parts[0]
	if err := config.ValidateSlug("workspace name", wsName); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ws, err := config.LoadWorkspace(s.home, wsName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	resource := parts[1]
	subID := ""
	if len(parts) >= 3 {
		subID = parts[2]
	}

	switch resource {
	case "graph":
		s.handleGraph(w, r, ws)
	case "events":
		s.handleEvents(w, r, ws)
	case "sync":
		s.handleSync(w, r, ws)
	case "push":
		s.handlePush(w, r, ws)
	case "pull":
		s.handlePull(w, r, ws)
	case "notes":
		s.handleNotes(w, r, ws, subID)
	case "links":
		s.handleLinks(w, r, ws, subID)
	case "config":
		s.handleWorkspaceConfig(w, r, ws)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) handleGraph(w http.ResponseWriter, r *http.Request, ws config.WorkspaceConfig) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()

	type repoView struct {
		Name           string          `json:"name"`
		Path           string          `json:"path"`
		Branch         string          `json:"branch"`
		Role           string          `json:"role"`
		Indexed        bool            `json:"indexed"`
		LastASTSHA     string          `json:"last_ast_sha"`
		LastSummarySHA string          `json:"last_summary_sha"`
		FileCount      int             `json:"file_count"`
		SymbolCount    int             `json:"symbol_count"`
		EdgeCount      int             `json:"edge_count"`
		ChunkCount     int             `json:"chunk_count"`
		ContractCount  int             `json:"contract_count"`
		VecCount       int             `json:"vec_count"`
		FeatureCount   int             `json:"feature_count"`
		CommitCount    int             `json:"commit_count"`
		NoteCount      int             `json:"note_count"`
		StaleNoteCount int             `json:"stale_note_count"`
		EmbeddingModel string          `json:"embedding_model"`
		EmbeddingDims  string          `json:"embedding_dims"`
		Jobs           []store.SyncJob `json:"jobs"`
	}
	type featureView struct {
		Repo       string   `json:"repo"`
		ID         string   `json:"id"`
		Domain     string   `json:"domain"`
		Title      string   `json:"title"`
		SummaryMD  string   `json:"summary_md"`
		EntryFiles []string `json:"entry_files"`
		UpdatedSHA string   `json:"updated_sha"`
		UpdatedAt  string   `json:"updated_at"`
	}

	repos := make([]repoView, 0, len(ws.Repos))
	features := make([]featureView, 0)
	for _, repo := range ws.Repos {
		rv := repoView{Name: repo.Name, Path: repo.Path, Branch: repo.Branch, Role: repo.Role, Jobs: []store.SyncJob{}}
		st, err := store.OpenReadOnly(ctx, config.RepoDBPath(s.home, ws.Name, repo.Name))
		if err == nil {
			if stats, err := st.Stats(ctx); err == nil {
				rv.Indexed = stats.LastASTSHA != ""
				rv.LastASTSHA = stats.LastASTSHA
				rv.LastSummarySHA = stats.LastSummarySHA
				rv.FileCount = stats.FileCount
				rv.SymbolCount = stats.SymbolCount
				rv.EdgeCount = stats.EdgeCount
				rv.ChunkCount = stats.ChunkCount
				rv.ContractCount = stats.ContractCount
				rv.VecCount = stats.VecCount
				rv.FeatureCount = stats.FeatureCount
				rv.CommitCount = stats.CommitCount
				rv.NoteCount = stats.NoteCount
				rv.StaleNoteCount = stats.StaleNoteCount
				rv.EmbeddingModel = stats.EmbeddingModel
				rv.EmbeddingDims = stats.EmbeddingDims
			}
			if jobs, err := st.ListSyncJobs(ctx, 5); err == nil && jobs != nil {
				rv.Jobs = jobs
			}
			if feats, err := st.FindFeatures(ctx, "", 30); err == nil {
				for _, f := range feats {
					features = append(features, featureView{
						Repo: repo.Name, ID: f.ID, Domain: f.Domain, Title: f.Title,
						SummaryMD: f.SummaryMD, EntryFiles: f.EntryFiles, UpdatedSHA: f.UpdatedSHA, UpdatedAt: f.UpdatedAt,
					})
				}
			}
			st.Close()
		}
		repos = append(repos, rv)
	}

	var edges []mesh.CrossEdge
	if ls, err := mesh.OpenReadOnly(ctx, config.WorkspaceLinksDBPath(s.home, ws.Name)); err == nil {
		edges, _ = ls.ListCrossEdges(ctx)
		ls.Close()
	}

	type edgeView struct {
		ID         string `json:"id"`
		SrcRepo    string `json:"src_repo"`
		DstRepo    string `json:"dst_repo"`
		Protocol   string `json:"protocol"`
		Detail     string `json:"detail"`
		Confidence string `json:"confidence"`
		Source     string `json:"source"`
	}
	edgeViews := make([]edgeView, 0, len(edges))
	for _, e := range edges {
		edgeViews = append(edgeViews, edgeView{
			ID: e.ID, SrcRepo: e.SrcRepo, DstRepo: e.DstRepo,
			Protocol: e.Protocol, Detail: e.Detail, Confidence: e.Confidence, Source: e.Source,
		})
	}

	writeJSON(w, map[string]any{
		"workspace":     ws.Name,
		"sync_provider": ws.Sync.Provider,
		"repos":         repos,
		"edges":         edgeViews,
		"features":      features,
	})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request, ws config.WorkspaceConfig) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, unsub := s.subscribe(ws.Name)
	defer unsub()

	send := func(ev StreamEvent) {
		b, _ := json.Marshal(ev)
		fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}
	send(StreamEvent{Time: time.Now().Format("15:04:05"), Kind: "connected", Message: fmt.Sprintf("Subscribed to workspace %q", ws.Name)})

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			send(ev)
		case <-ticker.C:
			fmt.Fprint(w, ": heartbeat\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request, ws config.WorkspaceConfig) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		ASTOnly bool `json:"ast_only"`
		Full    bool `json:"full"`
		NoFetch bool `json:"no_fetch"`
	}
	_ = readJSON(w, r, &in)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		s.publish(ws.Name, "sync_start", fmt.Sprintf("Syncing %d repo(s) (ast_only=%v)", len(ws.Repos), in.ASTOnly))

		var emb ai.Embedder
		var sum ai.Summarizer
		if !in.ASTOnly {
			if mc, err := config.LoadMachineConfig(s.home); err == nil {
				emb, _ = ai.NewEmbedder(mc.AI)
				sum, _ = ai.NewSummarizer(mc.AI)
			}
		}

		for _, repo := range ws.Repos {
			res, err := vmsync.SyncRepo(ctx, s.home, ws.Name, repo, vmsync.Options{
				Fetch:     !in.NoFetch,
				ForceFull: in.Full,
			})
			if err != nil {
				s.publish(ws.Name, "sync_error", fmt.Sprintf("[%s] AST error: %v", repo.Name, err))
				continue
			}
			s.publish(ws.Name, "sync_progress", fmt.Sprintf("[%s] AST %s: +%d files, %d syms, %d contracts",
				repo.Name, res.Mode, res.FilesIndexed, res.Symbols, res.Contracts))

			if !in.ASTOnly && emb != nil {
				if er, err := vmsync.EmbedRepo(ctx, s.home, ws.Name, repo, emb, ws.Policy.DailyTokenBudget); err == nil && er.ChunksEmbedded > 0 {
					s.publish(ws.Name, "sync_progress", fmt.Sprintf("[%s] embedded +%d chunks (~%d tok)", repo.Name, er.ChunksEmbedded, er.TokensUsed))
				}
			}
			if !in.ASTOnly && sum != nil {
				if sr, err := vmsync.SummarizeRepo(ctx, s.home, ws.Name, repo, sum, ws.Policy); err == nil && sr.Mode != "noop" {
					s.publish(ws.Name, "sync_progress", fmt.Sprintf("[%s] track-b %s: %d feats, %d commits", repo.Name, sr.Mode, sr.FeaturesUpdated, sr.CommitsLogged))
				}
			}
		}
		if rb, err := mesh.RebuildWorkspaceLinks(ctx, s.home, ws); err == nil {
			s.publish(ws.Name, "sync_done", fmt.Sprintf("Sync finished (%d cross-repo edges)", rb.TotalEdges))
		} else {
			s.publish(ws.Name, "sync_done", "Sync finished")
		}
	}()

	writeJSON(w, map[string]string{"message": fmt.Sprintf("Sync started for %q", ws.Name)})
}

func (s *Server) handlePush(w http.ResponseWriter, r *http.Request, ws config.WorkspaceConfig) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	prov, err := s.provider(ws.Sync)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	res, err := cloud.PushWorkspace(r.Context(), s.home, ws, prov)
	if err != nil {
		s.publish(ws.Name, "push_error", err.Error())
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	msg := fmt.Sprintf("Pushed %d snapshot(s), merged %d notes & %d links (%d bytes)",
		res.SnapshotsUploaded, res.NotesMerged, res.LinksMerged, res.BytesUploaded)
	s.publish(ws.Name, "push_done", msg)
	writeJSON(w, map[string]any{"message": msg, "result": res})
}

func (s *Server) handlePull(w http.ResponseWriter, r *http.Request, ws config.WorkspaceConfig) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	prov, err := s.provider(ws.Sync)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	res, err := cloud.PullWorkspace(r.Context(), s.home, ws, prov)
	if err != nil {
		s.publish(ws.Name, "pull_error", err.Error())
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	msg := fmt.Sprintf("Restored %d snapshot(s), merged %d notes & %d links (%d bytes)",
		res.SnapshotsRestored, res.NotesMerged, res.LinksMerged, res.BytesDownloaded)
	s.publish(ws.Name, "pull_done", msg)
	writeJSON(w, map[string]any{"message": msg, "result": res})
}

func (s *Server) handleNotes(w http.ResponseWriter, r *http.Request, ws config.WorkspaceConfig, id string) {
	notesPath := config.CuratedNotesPath(s.home, ws.Name)
	switch r.Method {
	case http.MethodGet:
		notes, err := curated.LoadNotes(notesPath, false)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if notes == nil {
			notes = []curated.Note{}
		}
		writeJSON(w, notes)
	case http.MethodPost:
		var in struct {
			Repo        string   `json:"repo"`
			Scope       string   `json:"scope"`
			Title       string   `json:"title"`
			BodyMD      string   `json:"body_md"`
			PinnedFiles []string `json:"pinned_files"`
		}
		if err := readJSON(w, r, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if _, ok := ws.FindRepo(in.Repo); !ok {
			http.Error(w, fmt.Sprintf("repo %q not found", in.Repo), http.StatusBadRequest)
			return
		}
		var pinned []curated.PinnedFile
		for _, p := range in.PinnedFiles {
			if p = strings.TrimSpace(p); p != "" {
				pinned = append(pinned, curated.PinnedFile{Path: p})
			}
		}
		status := curated.StatusNeedsReview
		if len(pinned) > 0 {
			status = curated.StatusVerified
		}
		note, err := curated.AppendNote(notesPath, curated.Note{
			Repo: in.Repo, Scope: in.Scope, Title: in.Title, BodyMD: in.BodyMD, PinnedFiles: pinned, Status: status,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.rematerializeRepoNotes(r.Context(), ws, note.Repo)
		s.publish(ws.Name, "updated", fmt.Sprintf("Saved finding %q", note.Title))
		writeJSON(w, note)
	case http.MethodPut:
		if id == "" {
			http.Error(w, "note id required", http.StatusBadRequest)
			return
		}
		var in curated.Note
		if err := readJSON(w, r, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		in.ID = id
		in.UpdatedAt = ""
		updated, err := curated.AppendNote(notesPath, in)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.rematerializeRepoNotes(r.Context(), ws, updated.Repo)
		s.publish(ws.Name, "updated", fmt.Sprintf("Updated finding %q -> %s", updated.Title, updated.Status))
		writeJSON(w, updated)
	case http.MethodDelete:
		if id == "" {
			http.Error(w, "note id required", http.StatusBadRequest)
			return
		}
		existing, err := curated.LoadNotes(notesPath, false)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		var target *curated.Note
		for i := range existing {
			if existing[i].ID == id {
				target = &existing[i]
				break
			}
		}
		if target == nil {
			http.NotFound(w, r)
			return
		}
		tomb := *target
		tomb.Deleted = true
		tomb.UpdatedAt = ""
		if _, err := curated.AppendNote(notesPath, tomb); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.rematerializeRepoNotes(r.Context(), ws, target.Repo)
		s.publish(ws.Name, "updated", fmt.Sprintf("Deleted finding %q", target.Title))
		writeJSON(w, map[string]string{"status": "deleted"})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) rematerializeRepoNotes(ctx context.Context, ws config.WorkspaceConfig, repoName string) {
	notes, err := curated.LoadNotes(config.CuratedNotesPath(s.home, ws.Name), false)
	if err != nil {
		return
	}
	dbPath := config.RepoDBPath(s.home, ws.Name, repoName)
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		return
	}
	defer st.Close()
	_ = st.MaterializeNotes(ctx, repoName, notes)
}

func (s *Server) handleLinks(w http.ResponseWriter, r *http.Request, ws config.WorkspaceConfig, id string) {
	linksPath := config.CuratedLinksPath(s.home, ws.Name)
	switch r.Method {
	case http.MethodGet:
		links, err := curated.LoadLinks(linksPath, false)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if links == nil {
			links = []curated.Link{}
		}
		writeJSON(w, links)
	case http.MethodPost:
		var in struct {
			SrcRepo  string `json:"src_repo"`
			DstRepo  string `json:"dst_repo"`
			Protocol string `json:"protocol"`
			Detail   string `json:"detail"`
		}
		if err := readJSON(w, r, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if _, ok := ws.FindRepo(in.SrcRepo); !ok {
			http.Error(w, fmt.Sprintf("src_repo %q not found", in.SrcRepo), http.StatusBadRequest)
			return
		}
		if _, ok := ws.FindRepo(in.DstRepo); !ok {
			http.Error(w, fmt.Sprintf("dst_repo %q not found", in.DstRepo), http.StatusBadRequest)
			return
		}
		link, err := curated.AppendLink(linksPath, curated.Link{
			SrcRepo: in.SrcRepo, DstRepo: in.DstRepo, Protocol: in.Protocol, Detail: in.Detail, Source: "ui",
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_, _ = mesh.RebuildWorkspaceLinks(r.Context(), s.home, ws)
		s.publish(ws.Name, "updated", fmt.Sprintf("Added link %s -> %s", link.SrcRepo, link.DstRepo))
		writeJSON(w, link)
	case http.MethodDelete:
		if id == "" {
			http.Error(w, "link id required", http.StatusBadRequest)
			return
		}
		existing, err := curated.LoadLinks(linksPath, false)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		var target *curated.Link
		for i := range existing {
			if existing[i].ID == id {
				target = &existing[i]
				break
			}
		}
		if target == nil {
			http.NotFound(w, r)
			return
		}
		tomb := *target
		tomb.Deleted = true
		tomb.UpdatedAt = ""
		if _, err := curated.AppendLink(linksPath, tomb); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_, _ = mesh.RebuildWorkspaceLinks(r.Context(), s.home, ws)
		s.publish(ws.Name, "updated", fmt.Sprintf("Deleted link %s", id))
		writeJSON(w, map[string]string{"status": "deleted"})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleWorkspaceConfig(w http.ResponseWriter, r *http.Request, ws config.WorkspaceConfig) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]any{
			"name": ws.Name,
			"sync": map[string]any{
				"provider":   ws.Sync.Provider,
				"bucket":     ws.Sync.Bucket,
				"endpoint":   ws.Sync.Endpoint,
				"region":     ws.Sync.Region,
				"prefix":     ws.Sync.Prefix,
				"encryption": ws.Sync.Encryption,
				"auto_push":  ws.Sync.AutoPush,
			},
			"policy": map[string]any{
				"recent_merges":       ws.Policy.RecentMerges,
				"diff_jump_threshold": ws.Policy.DiffJumpThreshold,
				"daily_token_budget":  ws.Policy.DailyTokenBudget,
			},
		})
	case http.MethodPut:
		var in struct {
			Sync struct {
				Provider string `json:"provider"`
				Bucket   string `json:"bucket"`
				Endpoint string `json:"endpoint"`
				Region   string `json:"region"`
				Prefix   string `json:"prefix"`
				AutoPush bool   `json:"auto_push"`
			} `json:"sync"`
			Policy struct {
				RecentMerges      int `json:"recent_merges"`
				DiffJumpThreshold int `json:"diff_jump_threshold"`
				DailyTokenBudget  int `json:"daily_token_budget"`
			} `json:"policy"`
		}
		if err := readJSON(w, r, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		switch strings.ToLower(strings.TrimSpace(in.Sync.Provider)) {
		case "", "none", "s3", "r2", "gcs", "minio":
			if in.Sync.Provider == "" {
				ws.Sync.Provider = "none"
			} else {
				ws.Sync.Provider = strings.ToLower(strings.TrimSpace(in.Sync.Provider))
			}
		default:
			http.Error(w, fmt.Sprintf("invalid sync.provider %q", in.Sync.Provider), http.StatusBadRequest)
			return
		}
		ws.Sync.Bucket = strings.TrimSpace(in.Sync.Bucket)
		ws.Sync.Endpoint = strings.TrimSpace(in.Sync.Endpoint)
		ws.Sync.Region = strings.TrimSpace(in.Sync.Region)
		ws.Sync.Prefix = strings.TrimSpace(in.Sync.Prefix)
		ws.Sync.AutoPush = in.Sync.AutoPush
		if in.Policy.RecentMerges > 0 {
			ws.Policy.RecentMerges = in.Policy.RecentMerges
		}
		if in.Policy.DiffJumpThreshold > 0 {
			ws.Policy.DiffJumpThreshold = in.Policy.DiffJumpThreshold
		}
		if in.Policy.DailyTokenBudget >= 0 {
			ws.Policy.DailyTokenBudget = in.Policy.DailyTokenBudget
		}
		if err := config.SaveWorkspace(s.home, ws); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.publish(ws.Name, "updated", "Updated workspace settings")
		writeJSON(w, map[string]string{"status": "saved"})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
