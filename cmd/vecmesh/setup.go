package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/codic-yeeshu/vecmesh/internal/config"
	mcpserver "github.com/codic-yeeshu/vecmesh/internal/mcp"
)

func cmdSetup(home string, args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	wsFlag := fs.String("workspace", "", "pre-fill examples with a specific workspace name")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		exe = "vecmesh"
	} else if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return writeSetupGuide(os.Stdout, home, exe, strings.TrimSpace(*wsFlag))
}

func writeSetupGuide(w io.Writer, home, exePath, explicitWS string) error {
	mc, _ := config.LoadMachineConfig(home)
	workspaces, _ := config.ListWorkspaces(home)

	sampleWS := explicitWS
	if sampleWS == "" {
		if mc.DefaultWorkspace != "" {
			sampleWS = mc.DefaultWorkspace
		} else if len(workspaces) > 0 {
			sampleWS = workspaces[0]
		} else {
			sampleWS = "my-workspace"
		}
	}

	fmt.Fprintf(w, "# VecMesh Setup & Integration Guide (%s)\n\n", mcpserver.Version)

	fmt.Fprintln(w, "## 1. Detected Machine State")
	fmt.Fprintf(w, "- Binary path:            %s\n", exePath)
	if strings.Contains(exePath, string(filepath.Separator)+"bin"+string(filepath.Separator)) || strings.HasPrefix(exePath, os.TempDir()) {
		fmt.Fprintln(w, "  (Tip: move/copy this binary to ~/.local/bin/vecmesh or /usr/local/bin/vecmesh so MCP paths stay stable.)")
	}
	fmt.Fprintf(w, "- Data directory:         %s (outside your git repos)\n", home)
	fmt.Fprintf(w, "- use_default_workspace:  %v", mc.UseDefaultWorkspace)
	if mc.DefaultWorkspace != "" {
		fmt.Fprintf(w, " (default_workspace=%q)", mc.DefaultWorkspace)
	}
	fmt.Fprintln(w)
	if len(workspaces) == 0 {
		fmt.Fprintln(w, "- Workspaces:             (none yet — run 'vecmesh init' below)")
	} else {
		var parts []string
		for _, name := range workspaces {
			if ws, err := config.LoadWorkspace(home, name); err == nil {
				parts = append(parts, fmt.Sprintf("%s (%d repos)", name, len(ws.Repos)))
			} else {
				parts = append(parts, name)
			}
		}
		fmt.Fprintf(w, "- Workspaces:             %s\n", strings.Join(parts, ", "))
	}
	fmt.Fprintf(w, "- AI providers:           embed=%s/%s (%d dims), summarize=%s/%s\n",
		mc.AI.EmbeddingProvider, mc.AI.EmbeddingModel, mc.AI.EmbeddingDims,
		mc.AI.SummarizerProvider, mc.AI.SummarizerModel)
	fmt.Fprintf(w, "- API keys in env:        GEMINI_API_KEY=%s, OPENAI_API_KEY=%s, OLLAMA_HOST=%s\n\n",
		boolStatus(mc.AI.EffectiveGeminiKey() != ""),
		boolStatus(mc.AI.EffectiveOpenAIKey() != ""),
		mc.AI.EffectiveOllamaHost())

	fmt.Fprintln(w, "## 2. Initialize a Workspace, Add Repos & Sync")
	fmt.Fprintln(w, "Put repositories that communicate with each other (frontend + APIs + workers) in the SAME workspace:")
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  %s init %s\n", exePath, sampleWS)
	fmt.Fprintf(w, "  %s add /abs/path/to/repo-a --workspace %s --role \"Short role description\"\n", exePath, sampleWS)
	fmt.Fprintf(w, "  %s add /abs/path/to/repo-b --workspace %s --role \"Short role description\"\n", exePath, sampleWS)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Sync (choose $0 local AST+FTS5+contracts OR full AI with vectors + module summaries):")
	fmt.Fprintf(w, "  %s sync --workspace %s --ast-only    # $0, instant, works offline (add --no-fetch if no remote)\n", exePath, sampleWS)
	fmt.Fprintf(w, "  %s sync --workspace %s --bg          # full sync with detached low-priority AI worker\n", exePath, sampleWS)
	fmt.Fprintf(w, "  %s status --workspace %s\n", exePath, sampleWS)
	fmt.Fprintf(w, "  %s ui                                # optional web dashboard at http://127.0.0.1:7337\n\n", exePath)

	fmt.Fprintln(w, "## 3. Connect Your Coding Agent via MCP (Merge — Never Overwrite Existing Config)")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Option A — Recommended Global Config (auto-detects workspace by open folder + allows runtime selection):")
	fmt.Fprintln(w, "  Antigravity / Cursor (~/.cursor/mcp.json) / Windsurf (~/.codeium/windsurf/mcp_config.json):")
	fmt.Fprintf(w, "  {\n    \"mcpServers\": {\n      \"vecmesh\": {\n        \"command\": %q,\n        \"args\": [\"mcp\"]\n      }\n    }\n  }\n\n", exePath)
	fmt.Fprintf(w, "  Claude Code:\n    claude mcp add vecmesh -- %q mcp\n\n", exePath)
	fmt.Fprintf(w, "  OpenAI Codex (~/.codex/config.toml):\n    [mcp_servers.vecmesh]\n    command = %q\n    args = [\"mcp\"]\n\n", exePath)

	fmt.Fprintln(w, "Option B — Strictly Pinned Workspace (project-local .mcp.json or hard single-workspace isolation):")
	fmt.Fprintf(w, "  Pass \"args\": [\"mcp\", \"--workspace\", %q]\n", sampleWS)
	fmt.Fprintln(w, "  When pinned, that MCP process is locked to that workspace and rejects cross-workspace tool overrides.")
	fmt.Fprintln(w)

	fmt.Fprintln(w, "## 4. Optional: Manual Mesh Links & Encrypted BYO Cloud Sync")
	fmt.Fprintf(w, "  %s link <src-repo> <dst-repo> --workspace %s --protocol http --detail \"POST /api/orders -> OrderHandler\"\n", exePath, sampleWS)
	fmt.Fprintf(w, "  %s config set sync.provider r2 --workspace %s        # none | s3 | r2 | gcs | minio\n", exePath, sampleWS)
	fmt.Fprintf(w, "  %s config set sync.bucket <bucket> --workspace %s\n", exePath, sampleWS)
	fmt.Fprintf(w, "  %s config set sync.endpoint <url> --workspace %s\n", exePath, sampleWS)
	fmt.Fprintf(w, "  %s push --workspace %s   # zstd + age encrypted; back up ~/.vecmesh/keys/identity.age (NEVER commit!)\n\n", exePath, sampleWS)

	fmt.Fprintln(w, "## 5. Architecture & Key Gotchas (Read Before Operating)")
	fmt.Fprintln(w, "- Zero idle RAM / no daemon: VecMesh stores all state outside your repos in ~/.vecmesh/workspaces/<ws>/.")
	fmt.Fprintln(w, "  'vecmesh sync' writes SQLite DBs and exits; 'vecmesh mcp' runs on demand over stdio; 'vecmesh ui' shows")
	fmt.Fprintln(w, "  'Offline' only until at least one workspace exists.")
	fmt.Fprintln(w, "- Workspace isolation & per-repo DBs: Every repo has its own data/<repo>.db. Only repos inside the SAME")
	fmt.Fprintln(w, "  workspace cross-link in workspace-links.db (lazy SQLite ATTACH during cross_repo queries).")
	fmt.Fprintln(w, "- Parallel sessions & multi-workspace safety: Multiple AI sessions can run in parallel on different workspaces.")
	fmt.Fprintln(w, "  use_default_workspace defaults to false so running commands outside a repo never silently hits the wrong")
	fmt.Fprintln(w, "  workspace. If one repo belongs to 2+ workspaces, VecMesh never guesses alphabetically — pass --workspace <ws>")
	fmt.Fprintln(w, "  in CLI, or pass workspace=\"<ws>\" on MCP tool calls (when vecmesh mcp is launched unpinned).")
	fmt.Fprintln(w, "  To opt into default fallback: vecmesh config set default_workspace <ws> && vecmesh config set use_default_workspace true.")
	fmt.Fprintln(w, "- Multi-protocol mesh links are additive: HTTP, GraphQL, gRPC, queues, DB, and manual WebSocket/event links")
	fmt.Fprintln(w, "  all coexist between the same pair of repos. Adding a manual link never disables auto-extracted contracts.")
	fmt.Fprintln(w, "- AI summaries vs. self-healing findings: AI feature/commit summaries live in per-repo SQLite (derived);")
	fmt.Fprintln(w, "  save_finding notes live in append-only curated/notes.jsonl (merged by ID across machines) and are materialized")
	fmt.Fprintln(w, "  into SQLite. Calling MCP get_feature returns BOTH AI feature summaries, recent commits, AND pinned agent")
	fmt.Fprintln(w, "  findings (with [verified]/[needs_review] status) in one response.")
	fmt.Fprintln(w, "- Pure origin/main index + drift footer: VecMesh never touches your working tree. Check the [vecmesh] footer")
	fmt.Fprintln(w, "  at the bottom of every MCP response — if files are listed under STALE ON DISK, read those live files first.")
	fmt.Fprintln(w, "- Never print or commit secrets: Keep GEMINI_API_KEY, OPENAI_API_KEY, S3 keys, and ~/.vecmesh/keys/identity.age")
	fmt.Fprintln(w, "  out of git and config files.")
	return nil
}

func boolStatus(ok bool) string {
	if ok {
		return "configured"
	}
	return "not set"
}
