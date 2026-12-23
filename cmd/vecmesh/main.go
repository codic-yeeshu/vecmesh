package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/codic-yeeshu/vecmesh/internal/config"
	mcpserver "github.com/codic-yeeshu/vecmesh/internal/mcp"
	"github.com/codic-yeeshu/vecmesh/internal/store"
	"github.com/codic-yeeshu/vecmesh/internal/sync"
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
	case "mcp":
		return cmdMCP(ctx, home, args[1:])
	case "status":
		return cmdStatus(ctx, home, args[1:])
	case "version", "--version", "-v":
		fmt.Printf("vecmesh %s\n", mcpserver.Version)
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

	opts := sync.Options{Fetch: !*noFetch, ForceFull: *full}
	matched := 0
	for _, repo := range ws.Repos {
		if *repoFilter != "" && repo.Name != *repoFilter {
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
		fmt.Printf("[%s] %s %s@%s: +%d files, -%d deleted, %d symbols, %d chunks (%s)\n",
			res.RepoName, res.Mode, res.Ref, short, res.FilesIndexed, res.FilesDeleted, res.Symbols, res.Chunks, res.Duration.Round(1e6))
	}
	if matched == 0 {
		return fmt.Errorf("repo %q not found in workspace %q", *repoFilter, ws.Name)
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
		fmt.Printf("  - %-16s %s@%-7s  files=%d symbols=%d edges=%d(%d resolved) chunks=%d\n",
			r.Name, r.Branch, sha, stats.FileCount, stats.SymbolCount, stats.EdgeCount, stats.ResolvedEdges, stats.ChunkCount)
	}
	return nil
}

func printUsage() {
	fmt.Print(`vecmesh — local-first codebase intelligence & stdio MCP server (0 MB idle RAM)

VecMesh indexes your git repositories against origin/<branch> into compact per-repo
SQLite databases (Tree-sitter AST symbols, call graph, and FTS5 code chunks) without
ever modifying your active branch or uncommitted working-tree files.

Core Concepts:
  Workspace   A named group of one or more related repositories stored under
              ~/.vecmesh/workspaces/<name>/ (override with VECMESH_HOME). Each repo
              gets its own isolated SQLite file at data/<repo>.db.
  Sync        Fetches origin/<branch> non-invasively and reads files directly from
              git objects (git cat-file --batch). First run builds a full Day-0 AST +
              FTS5 baseline; subsequent runs diff only added, modified, renamed, or
              deleted files since last_ast_sha and tombstone stale rows cleanly.
              Secrets (.env*, *.pem, *.key, id_rsa*, credentials.json, *.age) are
              always excluded.
  MCP Server  Runs on demand over stdio for AI coding agents (Antigravity, Claude Code,
              Cursor, etc.) in read-only SQLite mode. Exposes search_context,
              trace_impact, and sync_status with exact file:line citations and a fast
              (<20 ms) local-drift footer showing uncommitted changes vs. indexed main.

Usage:
  vecmesh <command> [arguments] [flags]

Commands:
  init <workspace>
      Create a new workspace directory, workspace.yaml, and set it as default.

  add <repo-path> [--workspace <ws>] [--name <name>] [--branch main] [--role <desc>]
      Register a local git repository in the active workspace.
        --workspace  Target workspace (defaults to CWD match or default_workspace)
        --name       Repo alias inside the workspace (defaults to folder basename)
        --branch     Branch to track on origin/locally (default: main)
        --role       Short description of the repo's purpose (shown to agents)

  sync [--workspace <ws>] [--repo <name>] [--no-fetch] [--full]
      Build or incrementally update the AST + FTS5 index from origin/<branch>.
        --workspace  Target workspace
        --repo       Sync only a single named repo in the workspace
        --no-fetch   Skip 'git fetch origin <branch>' (index current local ref)
        --full       Force a full re-index instead of incremental git diff

  status [--workspace <ws>]
      Show workspace repos, indexed commit SHA, file/symbol/edge/chunk counts, and
      cloud sync mode.

  mcp [--workspace <ws>]
      Start the stdio MCP server (stdout is reserved for JSON-RPC messages).

  version
      Print the vecmesh version.

  help
      Show this help message.

Environment:
  VECMESH_HOME   Override base data directory (default: ~/.vecmesh)

Quick Start:
  vecmesh init acme
  vecmesh add ~/work/order-api --role "Go REST API for orders"
  vecmesh sync
  vecmesh status
  vecmesh mcp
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
