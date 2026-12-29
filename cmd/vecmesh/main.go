package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/codic-yeeshu/vecmesh/internal/ai"
	"github.com/codic-yeeshu/vecmesh/internal/cloud"
	"github.com/codic-yeeshu/vecmesh/internal/config"
	"github.com/codic-yeeshu/vecmesh/internal/curated"
	mcpserver "github.com/codic-yeeshu/vecmesh/internal/mcp"
	"github.com/codic-yeeshu/vecmesh/internal/mesh"
	"github.com/codic-yeeshu/vecmesh/internal/store"
	"github.com/codic-yeeshu/vecmesh/internal/sync"
	"github.com/codic-yeeshu/vecmesh/internal/ui"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "vecmesh: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		printUsage()
		return nil
	}
	home, err := config.HomeDir()
	if err != nil {
		return err
	}

	switch args[0] {
	case "init":
		return cmdInit(home, args[1:])
	case "add":
		return cmdAdd(home, args[1:])
	case "sync":
		return cmdSync(ctx, home, args[1:])
	case "worker":
		return cmdWorker(ctx, home, args[1:])
	case "reembed":
		return cmdReembed(ctx, home, args[1:])
	case "link":
		return cmdLink(ctx, home, args[1:])
	case "push":
		return cmdPush(ctx, home, args[1:])
	case "pull":
		return cmdPull(ctx, home, args[1:])
	case "ui":
		return cmdUI(ctx, home, args[1:])
	case "config":
		return cmdConfig(home, args[1:])
	case "mcp":
		return cmdMCP(ctx, home, args[1:])
	case "status":
		return cmdStatus(ctx, home, args[1:])
	case "setup":
		return cmdSetup(home, args[1:])
	case "version", "--version", "-v":
		fmt.Printf("vecmesh %s (commit %s, built %s)\n", mcpserver.Version, mcpserver.Commit, mcpserver.BuildDate)
		return nil
	case "help", "--help", "-h":
		printUsage()
		return nil
	default:
		printUsage()
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func cmdInit(home string, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: vecmesh init <workspace>")
	}
	ws, err := config.InitWorkspace(home, args[0])
	if err != nil {
		return err
	}
	fmt.Printf("Initialized workspace %q at %s\n", ws.Name, config.WorkspaceDir(home, ws.Name))
	fmt.Printf("Next: vecmesh add <repo-path> --workspace %s --role \"short description\"\n", ws.Name)
	return nil
}

func cmdAdd(home string, args []string) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	wsName := fs.String("workspace", "", "workspace name")
	name := fs.String("name", "", "override repo name (defaults to directory basename)")
	branch := fs.String("branch", "main", "target branch to track")
	role := fs.String("role", "", "short description of the repo's role")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: vecmesh add <repo-path> [--workspace <ws>] [--name <name>] [--branch main] [--role <desc>]")
	}

	cwd, _ := os.Getwd()
	ws, _, err := config.ResolveWorkspace(home, *wsName, cwd)
	if err != nil {
		return err
	}
	repo := config.RepoConfig{
		Name:   *name,
		Path:   fs.Arg(0),
		Branch: *branch,
		Role:   *role,
	}
	if err := ws.AddRepo(repo); err != nil {
		return err
	}
	if err := config.SaveWorkspace(home, ws); err != nil {
		return err
	}
	added := repo
	for _, r := range ws.Repos {
		if (*name != "" && r.Name == *name) || (*name == "" && r.Branch == *branch) {
			added = r
		}
	}
	fmt.Printf("Added repo %q (%s, branch %s) to workspace %q\n", added.Name, added.Path, added.Branch, ws.Name)
	return nil
}

func cmdSync(ctx context.Context, home string, args []string) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	wsName := fs.String("workspace", "", "workspace name")
	repoFilter := fs.String("repo", "", "sync only this repo")
	noFetch := fs.Bool("no-fetch", false, "skip git fetch origin before indexing")
	full := fs.Bool("full", false, "force a full re-index instead of incremental diff")
	astOnly := fs.Bool("ast-only", false, "run Track A AST + FTS5 sync only (skip embeddings and summaries)")
	bg := fs.Bool("bg", false, "run full two-track sync in a detached low-priority background worker")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return err
	}

	cwd, _ := os.Getwd()
	ws, _, err := config.ResolveWorkspace(home, *wsName, cwd)
	if err != nil {
		return err
	}
	if len(ws.Repos) == 0 {
		return fmt.Errorf("workspace %q has no repositories; run 'vecmesh add <path>' first", ws.Name)
	}

	if *bg {
		if *repoFilter != "" {
			if _, ok := ws.FindRepo(*repoFilter); !ok {
				return fmt.Errorf("repo %q not found in workspace %q", *repoFilter, ws.Name)
			}
		}
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("resolve executable: %w", err)
		}
		pid, logPath, err := sync.SpawnBackgroundWorker(exe, home, ws.Name, *repoFilter, *noFetch, *full)
		if err != nil {
			return err
		}
		fmt.Printf("Started background sync worker (pid %d) for workspace %q\nLog: %s\n", pid, ws.Name, logPath)
		return nil
	}

	return runSyncPipeline(ctx, home, ws, *repoFilter, sync.Options{Fetch: !*noFetch, ForceFull: *full}, !*astOnly)
}

func cmdWorker(ctx context.Context, home string, args []string) error {
	sync.LowerPriority()
	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	wsName := fs.String("workspace", "", "workspace name")
	repoFilter := fs.String("repo", "", "sync only this repo")
	noFetch := fs.Bool("no-fetch", false, "skip git fetch origin before indexing")
	full := fs.Bool("full", false, "force a full re-index")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return err
	}
	ws, _, err := config.ResolveWorkspace(home, *wsName, "")
	if err != nil {
		return err
	}
	fmt.Printf("[%s] worker started for workspace %q\n", time.Now().UTC().Format(time.RFC3339), ws.Name)
	if err := runSyncPipeline(ctx, home, ws, *repoFilter, sync.Options{Fetch: !*noFetch, ForceFull: *full}, true); err != nil {
		return err
	}
	fmt.Printf("[%s] worker finished cleanly\n", time.Now().UTC().Format(time.RFC3339))
	return nil
}

func runSyncPipeline(ctx context.Context, home string, ws config.WorkspaceConfig, repoFilter string, opts sync.Options, withAI bool) error {
	var (
		emb ai.Embedder
		sum ai.Summarizer
	)
	if withAI {
		mc, err := config.LoadMachineConfig(home)
		if err != nil {
			return err
		}
		emb, err = ai.NewEmbedder(mc.AI)
		if err != nil {
			return err
		}
		sum, err = ai.NewSummarizer(mc.AI)
		if err != nil {
			return err
		}
	}

	matched := 0
	for _, repo := range ws.Repos {
		if repoFilter != "" && repo.Name != repoFilter {
			continue
		}
		matched++
		res, err := sync.SyncRepo(ctx, home, ws.Name, repo, opts)
		if err != nil {
			return err
		}
		short := res.TargetSHA
		if len(short) > 7 {
			short = short[:7]
		}
		fmt.Printf("[%s] ast %s %s@%s: +%d files, -%d deleted, %d symbols, %d chunks, %d contracts, %d stale notes (%s)\n",
			res.RepoName, res.Mode, res.Ref, short, res.FilesIndexed, res.FilesDeleted, res.Symbols, res.Chunks, res.Contracts, res.StaleNotes, res.Duration.Round(1e6))

		if !withAI {
			continue
		}
		repoBudget := func() (int, bool, error) {
			if ws.Policy.DailyTokenBudget <= 0 {
				return 0, false, nil
			}
			wsUsed, err := sync.WorkspaceTokensUsedToday(ctx, home, ws)
			if err != nil {
				return 0, false, err
			}
			rem := ws.Policy.DailyTokenBudget - wsUsed
			if rem <= 0 {
				return 0, true, nil
			}
			repoUsed := 0
			if st, err := store.OpenReadOnly(ctx, config.RepoDBPath(home, ws.Name, repo.Name)); err == nil {
				repoUsed, _ = st.TokensUsedToday(ctx)
				st.Close()
			}
			return repoUsed + rem, false, nil
		}
		if emb != nil {
			budget, paused, bErr := repoBudget()
			if bErr != nil {
				fmt.Fprintf(os.Stderr, "[%s] embed skipped: %v\n", repo.Name, bErr)
			} else if paused {
				fmt.Printf("[%s] embed (%s/%s): paused (workspace daily_token_budget reached)\n", repo.Name, emb.Provider(), emb.Model())
			} else {
				er, err := sync.EmbedRepo(ctx, home, ws.Name, repo, emb, budget)
				if err != nil {
					fmt.Fprintf(os.Stderr, "[%s] embed skipped: %v\n", repo.Name, err)
				} else if er.ChunksEmbedded > 0 || er.Paused {
					fmt.Printf("[%s] embed (%s/%s): +%d chunks, ~%d tokens (paused=%v)\n",
						repo.Name, emb.Provider(), emb.Model(), er.ChunksEmbedded, er.TokensUsed, er.Paused)
				}
			}
		}
		if sum != nil {
			budget, paused, bErr := repoBudget()
			if bErr != nil {
				fmt.Fprintf(os.Stderr, "[%s] summarize skipped: %v\n", repo.Name, bErr)
			} else if paused {
				fmt.Printf("[%s] track-b paused (%s/%s): workspace daily_token_budget reached\n", repo.Name, sum.Provider(), sum.Model())
			} else {
				pol := ws.Policy
				pol.DailyTokenBudget = budget
				sr, err := sync.SummarizeRepo(ctx, home, ws.Name, repo, sum, pol)
				if err != nil {
					fmt.Fprintf(os.Stderr, "[%s] summarize skipped: %v\n", repo.Name, err)
				} else if sr.Mode != "noop" {
					fmt.Printf("[%s] track-b %s (%s/%s): %d features, %d commits, ~%d tokens (paused=%v)\n",
						repo.Name, sr.Mode, sum.Provider(), sum.Model(), sr.FeaturesUpdated, sr.CommitsLogged, sr.TokensUsed, sr.Paused)
				}
			}
		}
	}
	if matched == 0 {
		return fmt.Errorf("repo %q not found in workspace %q", repoFilter, ws.Name)
	}
	// Refresh workspace-links.db across all repos in the workspace ($0, local SQLite).
	if rb, err := mesh.RebuildWorkspaceLinks(ctx, home, ws); err != nil {
		fmt.Fprintf(os.Stderr, "[mesh] rebuild skipped: %v\n", err)
	} else if rb.TotalEdges > 0 || len(ws.Repos) > 1 {
		fmt.Printf("[mesh] workspace-links.db: %d cross-repo edges (%d auto, %d manual)\n", rb.TotalEdges, rb.AutoEdges, rb.ManualEdges)
	}
	if ws.Sync.AutoPush && ws.Sync.Provider != "" && ws.Sync.Provider != "none" {
		if prov, err := cloud.NewProvider(ws.Sync); err == nil {
			if pr, err := cloud.PushWorkspace(ctx, home, ws, prov); err != nil {
				fmt.Fprintf(os.Stderr, "[cloud] auto_push skipped: %v\n", err)
			} else {
				fmt.Printf("[cloud] auto_push (%s): +%d snapshots, %d notes, %d links (%d bytes)\n",
					prov.Name(), pr.SnapshotsUploaded, pr.NotesMerged, pr.LinksMerged, pr.BytesUploaded)
			}
		}
	}
	return nil
}

func cmdPush(ctx context.Context, home string, args []string) error {
	fs := flag.NewFlagSet("push", flag.ContinueOnError)
	wsName := fs.String("workspace", "", "workspace name")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	ws, _, err := config.ResolveWorkspace(home, *wsName, cwd)
	if err != nil {
		return err
	}
	prov, err := cloud.NewProvider(ws.Sync)
	if err != nil {
		return err
	}
	res, err := cloud.PushWorkspace(ctx, home, ws, prov)
	if err != nil {
		return err
	}
	fmt.Printf("Pushed workspace %q to %s (%s): +%d snapshots (%d skipped), %d notes merged, %d links merged (%d bytes)\n",
		ws.Name, prov.Name(), ws.Sync.Bucket, res.SnapshotsUploaded, res.SnapshotsSkipped, res.NotesMerged, res.LinksMerged, res.BytesUploaded)
	return nil
}

func cmdPull(ctx context.Context, home string, args []string) error {
	fs := flag.NewFlagSet("pull", flag.ContinueOnError)
	wsName := fs.String("workspace", "", "workspace name")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	ws, _, err := config.ResolveWorkspace(home, *wsName, cwd)
	if err != nil {
		return err
	}
	prov, err := cloud.NewProvider(ws.Sync)
	if err != nil {
		return err
	}
	res, err := cloud.PullWorkspace(ctx, home, ws, prov)
	if err != nil {
		return err
	}
	fmt.Printf("Pulled workspace %q from %s (%s): +%d snapshots restored (%d skipped), %d notes merged, %d links merged (%d bytes)\n",
		ws.Name, prov.Name(), ws.Sync.Bucket, res.SnapshotsRestored, res.SnapshotsSkipped, res.NotesMerged, res.LinksMerged, res.BytesDownloaded)
	return nil
}

func cmdUI(ctx context.Context, home string, args []string) error {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:7337", "localhost listen address (must be loopback)")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return err
	}
	if err := ui.ValidateLoopbackAddr(*addr); err != nil {
		return err
	}
	fmt.Printf("VecMesh Control Plane listening on http://%s (Ctrl-C to stop; 0 MB idle RAM when closed)\n", *addr)
	return ui.New(home).ListenAndServe(ctx, *addr)
}

func cmdLink(ctx context.Context, home string, args []string) error {
	fs := flag.NewFlagSet("link", flag.ContinueOnError)
	wsName := fs.String("workspace", "", "workspace name")
	proto := fs.String("protocol", "http", "protocol (http|graphql|grpc|queue|db|package|rpc|event|other)")
	detail := fs.String("detail", "", "link description (e.g. 'POST /api/orders -> OrderService')")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 2 || strings.TrimSpace(*detail) == "" {
		return errors.New("usage: vecmesh link <src-repo> <dst-repo> --detail <description> [--protocol http] [--workspace <ws>]")
	}
	src, dst := fs.Arg(0), fs.Arg(1)

	cwd, _ := os.Getwd()
	ws, _, err := config.ResolveWorkspace(home, *wsName, cwd)
	if err != nil {
		return err
	}
	if _, ok := ws.FindRepo(src); !ok {
		return fmt.Errorf("src repo %q not found in workspace %q", src, ws.Name)
	}
	if _, ok := ws.FindRepo(dst); !ok {
		return fmt.Errorf("dst repo %q not found in workspace %q", dst, ws.Name)
	}

	link, err := curated.AppendLink(config.CuratedLinksPath(home, ws.Name), curated.Link{
		SrcRepo:  src,
		DstRepo:  dst,
		Protocol: *proto,
		Detail:   *detail,
		Source:   "cli",
	})
	if err != nil {
		return err
	}
	rb, err := mesh.RebuildWorkspaceLinks(ctx, home, ws)
	if err != nil {
		return err
	}
	fmt.Printf("Linked %s -> %s [%s] (%s) [id=%s; total edges=%d]\n",
		link.SrcRepo, link.DstRepo, link.Protocol, link.Detail, link.ID, rb.TotalEdges)
	return nil
}

func cmdReembed(ctx context.Context, home string, args []string) error {
	fs := flag.NewFlagSet("reembed", flag.ContinueOnError)
	wsName := fs.String("workspace", "", "workspace name")
	repoFilter := fs.String("repo", "", "reembed only this repo")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return err
	}

	cwd, _ := os.Getwd()
	ws, _, err := config.ResolveWorkspace(home, *wsName, cwd)
	if err != nil {
		return err
	}
	mc, err := config.LoadMachineConfig(home)
	if err != nil {
		return err
	}
	emb, err := ai.NewEmbedder(mc.AI)
	if err != nil {
		return err
	}
	if emb == nil {
		return errors.New("no embedding provider configured; export GEMINI_API_KEY / OPENAI_API_KEY or run 'vecmesh config set ai.embedding_provider ollama'")
	}

	matched := 0
	for _, repo := range ws.Repos {
		if *repoFilter != "" && repo.Name != *repoFilter {
			continue
		}
		matched++
		budget := ws.Policy.DailyTokenBudget
		if budget > 0 {
			wsUsed, err := sync.WorkspaceTokensUsedToday(ctx, home, ws)
			if err != nil {
				return err
			}
			rem := budget - wsUsed
			if rem <= 0 {
				fmt.Printf("[%s] reembed paused: workspace daily_token_budget (%d) reached\n", repo.Name, budget)
				continue
			}
			repoUsed := 0
			if st, err := store.OpenReadOnly(ctx, config.RepoDBPath(home, ws.Name, repo.Name)); err == nil {
				repoUsed, _ = st.TokensUsedToday(ctx)
				st.Close()
			}
			budget = repoUsed + rem
		}
		er, err := sync.ReembedRepo(ctx, home, ws.Name, repo, emb, budget)
		if err != nil {
			return err
		}
		fmt.Printf("[%s] reembed (%s/%s dims=%d): %d chunks, ~%d tokens (paused=%v)\n",
			repo.Name, emb.Provider(), emb.Model(), emb.Dims(), er.ChunksEmbedded, er.TokensUsed, er.Paused)
	}
	if matched == 0 {
		return fmt.Errorf("repo %q not found in workspace %q", *repoFilter, ws.Name)
	}
	return nil
}

func cmdConfig(home string, args []string) error {
	fs := flag.NewFlagSet("config", flag.ContinueOnError)
	wsName := fs.String("workspace", "", "workspace name (for workspace-scoped sync/policy keys)")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return err
	}
	pos := fs.Args()

	mc, err := config.LoadMachineConfig(home)
	if err != nil {
		return err
	}
	if len(pos) == 0 || pos[0] == "show" {
		fmt.Printf("Machine config (%s):\n", config.MachineConfigPath(home))
		fmt.Printf("  use_default_workspace:  %v\n", mc.UseDefaultWorkspace)
		fmt.Printf("  default_workspace:      %s\n", mc.DefaultWorkspace)
		fmt.Printf("  ai.embedding_provider:  %s\n", mc.AI.EmbeddingProvider)
		fmt.Printf("  ai.embedding_model:     %s\n", mc.AI.EmbeddingModel)
		fmt.Printf("  ai.embedding_dims:      %d\n", mc.AI.EmbeddingDims)
		fmt.Printf("  ai.summarizer_provider: %s\n", mc.AI.SummarizerProvider)
		fmt.Printf("  ai.summarizer_model:    %s\n", mc.AI.SummarizerModel)
		fmt.Printf("  ai.ollama_host:         %s\n", mc.AI.EffectiveOllamaHost())
		fmt.Printf("  ai.openai_base_url:     %s\n", mc.AI.EffectiveOpenAIBaseURL())
		fmt.Printf("  gemini_key_configured:  %v\n", mc.AI.EffectiveGeminiKey() != "")
		fmt.Printf("  openai_key_configured:  %v\n", mc.AI.EffectiveOpenAIKey() != "")
		cwd, _ := os.Getwd()
		if ws, _, err := config.ResolveWorkspace(home, *wsName, cwd); err == nil {
			fmt.Printf("\nWorkspace config (%s):\n", config.WorkspaceConfigPath(home, ws.Name))
			fmt.Printf("  sync.provider:          %s\n", ws.Sync.Provider)
			fmt.Printf("  sync.bucket:            %s\n", ws.Sync.Bucket)
			fmt.Printf("  sync.endpoint:          %s\n", ws.Sync.Endpoint)
			fmt.Printf("  sync.region:            %s\n", ws.Sync.Region)
			fmt.Printf("  sync.prefix:            %s\n", ws.Sync.Prefix)
			fmt.Printf("  sync.auto_push:         %v\n", ws.Sync.AutoPush)
			fmt.Printf("  policy.daily_token_budget: %d\n", ws.Policy.DailyTokenBudget)
		} else if *wsName != "" {
			return err
		}
		return nil
	}
	if pos[0] != "set" || len(pos) != 3 {
		return errors.New("usage: vecmesh config [show | set <key> <value>] [--workspace <ws>]")
	}
	key, val := pos[1], pos[2]
	if strings.HasPrefix(key, "sync.") || strings.HasPrefix(key, "policy.") {
		cwd, _ := os.Getwd()
		ws, _, err := config.ResolveWorkspace(home, *wsName, cwd)
		if err != nil {
			return err
		}
		switch key {
		case "sync.provider":
			p := strings.ToLower(strings.TrimSpace(val))
			switch p {
			case "none", "s3", "r2", "gcs", "minio":
				ws.Sync.Provider = p
			default:
				return fmt.Errorf("invalid sync.provider %q (supported: none, s3, r2, gcs, minio)", val)
			}
		case "sync.bucket":
			ws.Sync.Bucket = strings.TrimSpace(val)
		case "sync.endpoint":
			ws.Sync.Endpoint = strings.TrimSpace(val)
		case "sync.region":
			ws.Sync.Region = strings.TrimSpace(val)
		case "sync.prefix":
			ws.Sync.Prefix = strings.TrimSpace(val)
		case "sync.auto_push":
			b, err := strconv.ParseBool(val)
			if err != nil {
				return fmt.Errorf("invalid sync.auto_push %q (use true or false)", val)
			}
			ws.Sync.AutoPush = b
		case "policy.daily_token_budget":
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return fmt.Errorf("invalid policy.daily_token_budget %q", val)
			}
			ws.Policy.DailyTokenBudget = n
		default:
			return fmt.Errorf("unknown workspace config key %q", key)
		}
		if err := config.SaveWorkspace(home, ws); err != nil {
			return err
		}
		fmt.Printf("Updated [%s] %s = %s\n", ws.Name, key, val)
		return nil
	}
	switch key {
	case "use_default_workspace":
		b, err := strconv.ParseBool(val)
		if err != nil {
			return fmt.Errorf("invalid use_default_workspace %q (use true or false)", val)
		}
		mc.UseDefaultWorkspace = b
	case "default_workspace":
		trimmed := strings.TrimSpace(val)
		if trimmed != "" {
			if err := config.ValidateSlug("workspace name", trimmed); err != nil {
				return err
			}
		}
		mc.DefaultWorkspace = trimmed
	case "ai.embedding_provider":
		mc.AI.EmbeddingProvider = val
	case "ai.embedding_model":
		mc.AI.EmbeddingModel = val
	case "ai.embedding_dims":
		dims, err := strconv.Atoi(val)
		if err != nil || dims <= 0 {
			return fmt.Errorf("invalid ai.embedding_dims %q", val)
		}
		mc.AI.EmbeddingDims = dims
	case "ai.summarizer_provider":
		mc.AI.SummarizerProvider = val
	case "ai.summarizer_model":
		mc.AI.SummarizerModel = val
	case "ai.ollama_host":
		mc.AI.OllamaHost = val
	case "ai.openai_base_url":
		mc.AI.OpenAIBaseURL = val
	default:
		return fmt.Errorf("unknown config key %q", key)
	}
	if err := config.SaveMachineConfig(home, mc); err != nil {
		return err
	}
	fmt.Printf("Updated %s = %s\n", key, val)
	if key == "default_workspace" && mc.DefaultWorkspace != "" && !mc.UseDefaultWorkspace {
		fmt.Println("Note: use_default_workspace is currently false; run 'vecmesh config set use_default_workspace true' to enable fallback outside repo directories.")
	}
	if key == "use_default_workspace" && mc.UseDefaultWorkspace && mc.DefaultWorkspace == "" {
		fmt.Println("Note: default_workspace is empty; run 'vecmesh config set default_workspace <workspace>' to pick one.")
	}
	return nil
}

func cmdMCP(ctx context.Context, home string, args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	wsName := fs.String("workspace", "", "workspace name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	return mcpserver.New(home, *wsName, cwd).RunStdio(ctx)
}

func cmdStatus(ctx context.Context, home string, args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	wsName := fs.String("workspace", "", "workspace name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	ws, _, err := config.ResolveWorkspace(home, *wsName, cwd)
	if err != nil {
		return err
	}
	fmt.Printf("Workspace: %s (sync: %s)\n", ws.Name, ws.Sync.Provider)
	for _, r := range ws.Repos {
		st, err := store.OpenReadOnly(ctx, config.RepoDBPath(home, ws.Name, r.Name))
		if err != nil {
			fmt.Printf("  - %-16s %s  (not indexed)\n", r.Name, r.Path)
			continue
		}
		stats, err := st.Stats(ctx)
		st.Close()
		if err != nil {
			fmt.Printf("  - %-16s error: %v\n", r.Name, err)
			continue
		}
		sha := stats.LastASTSHA
		if len(sha) > 7 {
			sha = sha[:7]
		}
		fmt.Printf("  - %-16s %s@%-7s  files=%d syms=%d chunks=%d contracts=%d vecs=%d feats=%d commits=%d notes=%d(stale=%d)\n",
			r.Name, r.Branch, sha, stats.FileCount, stats.SymbolCount, stats.ChunkCount, stats.ContractCount,
			stats.VecCount, stats.FeatureCount, stats.CommitCount, stats.NoteCount, stats.StaleNoteCount)
	}
	if ls, err := mesh.OpenReadOnly(ctx, config.WorkspaceLinksDBPath(home, ws.Name)); err == nil {
		edges, _ := ls.ListCrossEdges(ctx)
		ls.Close()
		fmt.Printf("Cross-repo links: %d\n", len(edges))
	}
	return nil
}

func printUsage() {
	fmt.Print(`vecmesh — local-first codebase intelligence & stdio MCP server (0 MB idle RAM)

VecMesh indexes your git repositories against origin/<branch> into compact per-repo
SQLite databases (Tree-sitter AST symbols, call graph, FTS5 + sqlite-vec hybrid search,
feature/commit summaries, and self-healing agent findings) without ever modifying your
active branch or uncommitted working-tree files.

Core Concepts:
  Workspace   A named group of one or more related repositories stored under
              ~/.vecmesh/workspaces/<name>/ (override with VECMESH_HOME). Each repo
              gets its own isolated SQLite file at data/<repo>.db.
  Sync        Two-track non-invasive sync against origin/<branch>:
              - Track A: AST + FTS5 + hash-pinned note staleness check ($0, seconds).
              - Track B: Batched embeddings (sqlite-vec) + Day-0 module summaries +
                commit-by-commit history (with >50 merge diff-jump fallback & token cap).
              Secrets (.env*, *.pem, *.key, id_rsa*, credentials.json, *.age) are
              always excluded.
  MCP Server  Runs on demand over stdio (0 MB idle RAM) exposing get_workspace_overview,
              search_context, trace_impact (with cross_repo=true lazy ATTACH), get_feature,
              save_finding, link_repos, and sync_status with exact file:line citations and
              a self-directing local-drift footer.

Usage:
  vecmesh <command> [arguments] [flags]

Commands:
  init <workspace>
      Create a new workspace directory and workspace.yaml.

  add <repo-path> [--workspace <ws>] [--name <name>] [--branch main] [--role <desc>]
      Register a local git repository in a workspace.
        --workspace  Target workspace (required outside a registered repo unless use_default_workspace=true)
        --name       Repo alias inside the workspace (defaults to folder basename)
        --branch     Branch to track on origin/locally (default: main)
        --role       Short description of the repo's purpose (shown to agents)

  sync [--workspace <ws>] [--repo <name>] [--no-fetch] [--full] [--ast-only] [--bg]
      Build or incrementally update the AST, vector, and feature/commit index.
        --workspace  Target workspace
        --repo       Sync only a single named repo in the workspace
        --no-fetch   Skip 'git fetch origin <branch>' (index current local ref)
        --full       Force a full re-index instead of incremental git diff
        --ast-only   Run Track A (AST + FTS5 + note staleness) only; skip AI stages
        --bg         Launch a detached low-priority background worker and exit

  reembed [--workspace <ws>] [--repo <name>]
      Drop chunks_vec and re-embed directly from stored chunks.text using the
      current machine embedding model (zero AST re-parse or summary loss).

  link <src-repo> <dst-repo> --detail <desc> [--protocol http] [--workspace <ws>]
      Persist a manual cross-repo link to curated/links.jsonl and rebuild
      workspace-links.db.

  push [--workspace <ws>]
      Snapshot repo DBs (VACUUM INTO -> zstd -> age), 3-way merge curated JSONL,
      and upload to configured cloud storage (s3|r2|gcs|minio).

  pull [--workspace <ws>]
      Download & decrypt newest snapshots from cloud storage, 3-way merge
      curated JSONL, and rebuild workspace-links.db.

  ui [--addr 127.0.0.1:7337]
      Launch the embedded React control plane on localhost (REST + SSE, zero Node.js required).

  config [show | set <key> <value>] [--workspace <ws>]
      Inspect or update machine config (~/.vecmesh/config.yaml) or a workspace's
      cloud sync/policy config (workspace.yaml).
      Machine keys:   use_default_workspace (true|false, default false), default_workspace,
                      ai.embedding_provider, ai.embedding_model, ai.embedding_dims,
                      ai.summarizer_provider, ai.summarizer_model, ai.ollama_host,
                      ai.openai_base_url
      Workspace keys: sync.provider (none|s3|r2|gcs|minio), sync.bucket,
                      sync.endpoint, sync.region, sync.prefix, sync.auto_push,
                      policy.daily_token_budget

  status [--workspace <ws>]
      Show workspace repos, indexed SHAs, AST/vector/feature/commit/note counts.

  setup [--workspace <ws>]
      Print live machine state, ready-to-merge MCP configs, setup commands, and
      key gotchas (for humans or AI coding agents onboarding VecMesh).

  mcp [--workspace <ws>]
      Start the stdio MCP server (stdout is reserved for JSON-RPC messages).
      Omit --workspace for auto-detect + runtime workspace selection; pass
      --workspace <ws> to lock the MCP server strictly to one workspace.

  version
      Print the vecmesh version.

  help
      Show this help message.

Environment:
  VECMESH_HOME     Override base data directory (default: ~/.vecmesh)
  GEMINI_API_KEY   Gemini API key (default: gemini-embedding-2 + gemini-3.5-flash-lite)
  OPENAI_API_KEY   OpenAI-compatible API key (optional OPENAI_BASE_URL)
  OLLAMA_HOST      Local Ollama endpoint (default: http://localhost:11434)

Quick Start:
  vecmesh init acme
  vecmesh add ~/work/order-api --workspace acme --role "Go REST API for orders"
  vecmesh sync --workspace acme --bg
  vecmesh status --workspace acme
  vecmesh mcp --workspace acme
`)
}

// parseFlagsFlexible lets users place flags before or after positional arguments (e.g. `vecmesh add ./repo --role "..."`).
func parseFlagsFlexible(fs *flag.FlagSet, args []string) error {
	var flags, pos []string
	skipNext := false
	for i, a := range args {
		if skipNext {
			flags = append(flags, a)
			skipNext = false
			continue
		}
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if !strings.Contains(name, "=") {
				if f := fs.Lookup(name); f != nil {
					if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !bf.IsBoolFlag() {
						skipNext = true
					}
				}
			}
			continue
		}
		pos = append(pos, a)
	}
	return fs.Parse(append(flags, pos...))
}
