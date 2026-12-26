# VecMesh — Fast Context Guide for AI Coding Agents

> **Purpose:** Read this single file first to understand the entire `vecmesh` codebase, architecture, build/test commands, and safety invariants in under 2 minutes without scanning dozens of files.
>
> **Before modifying code or proposing design changes**, also read [AGENTS.md](../AGENTS.md) and [docs/DECISIONS.md](./DECISIONS.md).

---

## 1. What VecMesh Is (30-Second Summary)

**VecMesh** (`vecmesh`) is a **single-binary Go CLI + `stdio` MCP server + embedded React control plane** that indexes one or more local git repositories against `origin/main` into isolated per-repo SQLite databases (`FTS5` + `sqlite-vec` + AST call graph + cross-repo contracts + LLM feature summaries + hash-pinned agent notes).

- **Zero idle RAM:** `vecmesh mcp` runs on-demand over `stdio` (~20–40 MB active, 0 MB idle). Background sync (`vecmesh sync --bg`) spawns a detached `nice`-throttled worker (`vecmesh worker`) that exits when done. No Docker, Postgres, Neo4j, or always-on daemon.
- **Non-invasive git reads:** Never checks out branches or edits the user's working tree. Reads directly from git objects (`git cat-file --batch`, `git diff-tree`, `git show`) against `origin/main` (or configured branch).
- **Pure `main` index + drift footer:** Local uncommitted branch edits are never written to SQLite. Instead, every MCP response appends a lightweight (`<20 ms`) `[vecmesh]` footer listing locally modified files so agents know when to read disk directly.
- **Optional encrypted BYO cloud sync:** Default provider is `none` (100% local). Optional `s3 | r2 | gcs | minio` snapshots compress with `zstd` and client-side encrypt with `age` (`~/.vecmesh/keys/identity.age`).

---

## 2. Repository & Package Map

```text
vecmesh/
├── cmd/vecmesh/          # CLI entrypoint (stdlib flag): init, add, sync, worker, reembed, link, push, pull, ui, config, mcp, status
├── internal/
│   ├── config/           # ~/.vecmesh/config.yaml & workspaces/<ws>/workspace.yaml loaders, validation, 0700/0600 perms
│   ├── git/              # Non-invasive git object/history reader (NUL-delimited log, cat-file --batch, .vecmeshignore & secret filter)
│   ├── extract/          # Tree-sitter SymbolExtractor (Go, TS/TSX/JS/JSX, Python) + ContractExtractor (HTTP/gRPC/GraphQL/SQL/Prisma/OpenAPI)
│   ├── store/            # Per-repo SQLite (schema v3: files, symbols, edges, chunks, chunks_fts, chunks_vec, contracts, features, commit_log, agent_notes, sync_jobs) + Hybrid RRF + lazy ATTACH/DETACH
│   ├── ai/               # Stdlib net/http Embedder & Summarizer (Gemini, OpenAI-compatible, Ollama) with retries & no-redirect hardening
│   ├── curated/          # Append-only JSONL stores (curated/notes.jsonl, curated/links.jsonl) with deterministic (id, updated_at, deleted) merge
│   ├── mesh/             # Cross-repo contract normalizer & matcher building workspaces/<ws>/workspace-links.db
│   ├── sync/             # Track A (fast AST + FTS5 + contracts + mesh rebuild) & Track B (embeddings, Day-0 features, commit walker, detached worker)
│   ├── mcp/              # Official Go MCP SDK stdio server (7 tools, ServerOptions.Instructions, self-directing drift footer)
│   ├── cloud/            # Local X25519 age crypto, zstd snapshot pipeline, pure-Go AWS SigV4 S3/R2/GCS/MinIO client, 3-way curated merge
│   └── ui/               # Loopback-only HTTP REST + SSE server (CSRF-guarded) + //go:embed all:dist SPA handler
├── web/                  # React 19 + TypeScript + Vite 6 Control Plane (compiles into gitignored internal/ui/dist/)
│   ├── index.html        # Entry HTML, Geist fonts, anti-flash theme initializer
│   └── src/
│       ├── main.tsx      # React root mount
│       ├── App.tsx       # Thin shell: workspace selector, SSE stream, Light/Dark toggle, rail, topbar, tab routing
│       ├── api.ts        # Typed fetch() helper
│       ├── types.ts      # Shared API response TypeScript interfaces
│       ├── styles.css    # Light & Dark design tokens, static 100dvh shell, inner scroll, animated mesh CSS
│       ├── components/
│       │   ├── Icons.tsx     # Compact inline SVG icons
│       │   └── MeshGraph.tsx # Draggable service cards, curved multi-lane Bezier links, animated packets & inspector
│       └── tabs/
│           ├── OverviewTab.tsx  # Workspace hero, KPI strip, repo cards, resizable right-side Live Event Stream
│           ├── GraphTab.tsx     # MeshGraph canvas, manual link form, resolved links list
│           ├── NotesTab.tsx     # Filter pills, pinned finding form, notes triage, synthesized features
│           └── SettingsTab.tsx  # Cloud sync (workspace.yaml) & machine AI config (~/.vecmesh/config.yaml)
└── docs/                 # PRODUCT.md, ARCHITECTURE.md, DECISIONS.md, ROADMAP.md, CONVENTIONS.md, JOURNEY.md, AGENT_GUIDE.md
```

---

## 3. Data & Storage Flow

```text
Local Git Repos (origin/main — never touched)
   │
   ▼  internal/git (cat-file --batch + secret/.vecmeshignore filter)
internal/extract (Tree-sitter symbols + API/schema contracts)
   │
   ├──► Track A (fast, $0):  ~/.vecmesh/workspaces/<ws>/data/<repo>.db (SQLite + FTS5)
   │                         ~/.vecmesh/workspaces/<ws>/workspace-links.db (internal/mesh)
   │
   ├──► Track B (optional):  internal/ai (Gemini / OpenAI / Ollama)
   │                         → chunks_vec (sqlite-vec), features, commit_log, ReverifyNotes
   │
   ├──► Curated (append-only): curated/notes.jsonl & curated/links.jsonl (3-way ID merge)
   │
   └──► Consumers:
        ├─ internal/mcp   → stdio MCP server (lazy ATTACH peer DBs + <20ms drift footer)
        ├─ internal/ui    → localhost HTTP REST + SSE + embedded React SPA
        └─ internal/cloud → VACUUM INTO → zstd → age → S3/R2/GCS/MinIO
```

---

## 4. Essential Build, Test & Verification Commands

> **Critical:** `mattn/go-sqlite3` requires `-tags sqlite_fts5` for every `go build` and `go test` invocation.

```bash
# Build embedded React UI + single Go binary (outputs bin/vecmesh; dist/ assets stay gitignored)
make build

# Run full Go test suite with race detector (all 12 packages, 100% offline)
go test -tags sqlite_fts5 -race -count=1 ./...

# Type-check & build frontend only
./web/node_modules/.bin/tsc -p web/tsconfig.json --noEmit
npm --prefix web run build

# Safe isolated smoke test (never pollutes user's ~/.vecmesh)
VECMESH_HOME=/tmp/vecmesh-test ./bin/vecmesh init demo
VECMESH_HOME=/tmp/vecmesh-test ./bin/vecmesh add /path/to/repo --workspace demo
VECMESH_HOME=/tmp/vecmesh-test ./bin/vecmesh sync --workspace demo --ast-only
VECMESH_HOME=/tmp/vecmesh-test ./bin/vecmesh ui -addr 127.0.0.1:7337
```

---

## 5. Task Routing: Where to Look First

| If you need to... | Start in |
| :--- | :--- |
| Add/modify a CLI subcommand or flag | `cmd/vecmesh/main.go` |
| Add a new language AST or contract extractor | `internal/extract/` (`extract.go`, `*_extractor.go`, `contracts.go`) |
| Change SQLite tables, indexes, FTS/vector search, or BFS impact trace | `internal/store/` (`store.go`, `query.go`, `intel.go`, `contracts.go`) |
| Change git object reading, commit diffs, or ignore/secret rules | `internal/git/` (`git.go`, `ignore.go`) |
| Add/fix an AI embedding or summarization provider | `internal/ai/` (`ai.go`, `gemini.go`, `openai.go`, `ollama.go`) |
| Change cross-repo contract matching or `workspace-links.db` | `internal/mesh/mesh.go` & `internal/curated/links.go` |
| Add/modify MCP tools, server instructions, or drift footer | `internal/mcp/server.go` |
| Change cloud encryption, S3 SigV4, or push/pull merge logic | `internal/cloud/` (`crypto.go`, `provider.go`, `sync.go`) |
| Change Control Plane REST/SSE API or security headers | `internal/ui/` (`server.go`, `embed.go`) |
| Edit a specific Control Plane UI tab or theme | `web/src/tabs/<Tab>.tsx`, `web/src/components/MeshGraph.tsx`, `web/src/styles.css` |

---

## 6. Using VecMesh's MCP Server (When Connected as an Agent)

If you are connected to `vecmesh mcp` while working on a user's workspace, prefer VecMesh tools before broad grep scans:

| MCP Tool | Use It For |
| :--- | :--- |
| `get_workspace_overview` | First call in a multi-repo workspace: list repos, roles, indexed SHAs, and cross-repo edges. |
| `search_context` | Hybrid `FTS5` + vector code search (`include_linked=true` spans linked services). |
| `trace_impact` | Bounded caller/callee impact analysis (`cross_repo=true` follows up to 2 lazy-`ATTACH` service hops). |
| `get_feature` | Read synthesized module architecture docs and verified agent notes for a domain/repo. |
| `save_finding` | Pin a non-obvious invariant to specific file paths (auto-flagged `needs_review` if those files change). |
| `link_repos` | Persist a manual cross-repo edge to `curated/links.jsonl` and rebuild `workspace-links.db`. |
| `sync_status` | Check indexed SHAs, embedding model/dim alignment, and recent sync job health. |

**Always read the `[vecmesh]` drift footer at the bottom of every MCP response:**
- `working tree matches index` → indexed `file:line` citations match disk.
- `STALE ON DISK: N file(s) differ locally (...)` → read those live files from disk before trusting indexed snippets or editing.

---

## 7. Key Invariants & Gotchas

1. **Never touch user repos:** Keep git operations read-only against git objects; never run `git checkout` in user repos.
2. **Preserve security boundaries:** Keep `internal/ui` loopback-only + CSRF-checked, never leak raw API keys from `/api/config`, keep `internal/ai` & `internal/cloud` redirect-blocked, keep git args NUL/SHA-validated with `--literal-pathspecs`, and maintain `0700`/`0600` local file permissions.
3. **Never commit compiled SPA assets:** `internal/ui/dist/*` is gitignored except `.gitkeep`; `make build` rebuilds and embeds assets into `bin/vecmesh`.
4. **Update `docs/JOURNEY.md`** on every meaningful commit, and record new architectural trade-offs in `docs/DECISIONS.md`.
