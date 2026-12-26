# VecMesh — Execution Roadmap

Build iteratively in 4 focused milestones. Each milestone produces a working, testable tool before moving on.

---

## Milestone 1 — Core Local Engine + `stdio` MCP

**Goal:** A usable single-repo CLI + MCP server that indexes `origin/main` non-invasively into SQLite and answers fast structural & keyword/vector queries with local drift hints.

### Deliverables
* [x] Go module scaffold (`cmd/vecmesh`, `internal/{config,git,store,extract,sync,mcp}`).
* [x] Machine config (`~/.vecmesh/config.yaml`) + workspace config (`workspace.yaml`) + `vecmesh init` / `vecmesh add`.
* [x] Non-invasive git reader (`git fetch origin main` + streaming blob reading via `git cat-file --batch` / diff against `last_ast_sha`).
* [x] SQLite schema v1 (`meta`, `files`, `symbols`, `edges`, `chunks`, `chunks_fts`, `chunks_vec`, `sync_jobs`) with tombstoning for deleted/renamed files.
* [x] Pluggable `SymbolExtractor` with Tree-sitter implementations for **TypeScript/JS**, **Go**, and **Python**.
* [x] `vecmesh sync` (Track A: AST + FTS5 + incremental diff jump).
* [x] `vecmesh mcp` over `stdio` implementing `search_context`, `trace_impact`, and `sync_status` + <20 ms local drift footer.

### Definition of Done
* Running `vecmesh sync` on a real 50k+ LOC repo completes AST + FTS5 indexing in seconds without modifying the working tree.
* A coding agent connected to `vecmesh mcp` can trace callers and search symbols with <50 MB RAM and 0 MB when idle.

---

## Milestone 2 — Two-Track Background Intelligence & Self-Healing Notes

**Goal:** Add semantic embeddings, throttled background Day-0 + commit-by-commit feature summaries, and hash-pinned `save_finding` memory.

### Deliverables
* [x] Pluggable `Embedder` & `Summarizer` interfaces (Gemini API, OpenAI-compatible API, and local Ollama).
* [x] Detached, `nice`-throttled resumable background worker backed by `sync_jobs` (survives sleep/restart, enforces `daily_token_budget`).
* [x] Hybrid RRF retrieval (`FTS5` + `sqlite-vec`) with automatic graceful degradation to `FTS5` when offline or mismatched.
* [x] `vecmesh reembed` command to switch embedding models cleanly from `chunks.text`.
* [x] Day-0 bottom-up module summarizer + shallow recent history window (default: 20 merges) + ongoing Track B commit-by-commit walker (with >50 merge diff-jump fallback).
* [x] `curated/notes.jsonl` + `save_finding` & `get_feature` MCP tools + automatic `needs_review` hash-staleness pass on sync.

### Definition of Done
* Re-syncing after new merges updates only changed chunks/modules and automatically flags any `agent_notes` whose pinned files changed.
* Switching embedding provider triggers clean fallback + background `vecmesh reembed` with zero AST/summary loss.

---

## Milestone 3 — Multi-Repo Microservice Federation & Framework Contracts

**Goal:** Connect frontend, backend, and microservices inside a workspace so agents trace end-to-end cross-service impact seamlessly.

### Deliverables
* [x] Pluggable `ContractExtractor` implementations:
  * **TS/JS:** React, Next.js (App/Pages Router & Server Actions), Express, Fastify, NestJS, `fetch`/`axios`/tRPC.
  * **Go:** `net/http`, Gin, Echo, Chi, `http.Client`, gRPC.
  * **Python:** Django (`urls.py`/DRF), FastAPI, Flask, `requests`/`httpx`/Celery/Kafka.
  * **Specs:** OpenAPI/Swagger, Protobuf, GraphQL, SQL/Prisma schemas.
* [x] Path normalizer (`/orders/${id}` ↔ `/orders/:id` ↔ `/orders/{id}` → `/orders/{param}`) + `workspace.yaml` `base_url_map` hints.
* [x] `workspace-links.db` builder + `curated/links.jsonl` + `link_repos` & `get_workspace_overview` MCP tools.
* [x] Lazy SQLite `ATTACH DATABASE` traversal inside `trace_impact(cross_repo=true)` and `search_context(include_linked=true)`.

### Definition of Done
* An agent inside a frontend repo can trace an API call across into the backend route handler and downstream microservice consumer in one `trace_impact` call.

---

## Milestone 4 — Configurable Cloud Sync, Embedded React UI & Public Release

**Goal:** Portable encrypted BYO cloud sync, lightweight visual control plane, and polished open-source single-binary distribution.

### Deliverables
* [x] Pluggable `StorageProvider` (`none | s3 | r2 | gcs | minio`) switchable anytime via `vecmesh config set`.
* [x] Snapshot pipeline (`VACUUM INTO` → `zstd` → `age` encryption) + `manifest.json` + 3-way ID merge for `curated/*.jsonl` (`vecmesh push` / `vecmesh pull`).
* [x] React + Vite control plane bundled via `//go:embed` (`vecmesh ui`):
  * Live SSE sync monitor & job controls.
  * Interactive cross-repo dependency & contract graph.
  * Feature docs & `agent_notes` viewer/editor (`needs_review` triage).
  * Workspace, cloud sync, and machine provider settings UI.
* [x] GitHub Actions PR CI + cross-platform CGO release workflow (SemVer tags + `dry_run` + local `make release-snapshot`) + end-to-end documentation.
* [ ] Homebrew tap formula (`Formula/vecmesh.rb`) & automated tap updates on release.

### Definition of Done
* Pushing a workspace from Machine A and running `vecmesh pull` on Machine B restores the full multi-repo mesh + merged findings in seconds with zero data loss.
* Single binary launches `vecmesh ui` with zero Node.js dependency.
