# VecMesh — Project Journey & Commit Log

A chronological, high-signal engineering log of VecMesh's evolution. Every meaningful commit or milestone adds a concise entry here so any human or AI agent can understand *how* we got to the current state, *what* changed, and *which gotchas* were discovered along the way.

---

## Entry Template (Copy for Every New Commit)

```markdown
### YYYY-MM-DD — `<short-sha>` — `<commit title>`
* **Milestone:** Milestone X
* **What changed:** 1–3 concise bullet points of what was added, modified, or removed.
* **Key files:** `path/to/file.go`, `path/to/test.go`
* **Why / Notes / Gotchas:** Any subtle trade-off, bug fixed, or non-obvious discovery for future agents.
```

---

## Timeline

### 2026-11-27 — `design-lock` — Foundation, Architecture Blueprint & Agent Harness
* **Milestone:** Pre-Milestone 1 (Foundation)
* **What changed:**
  * Completed full design interview (`/grill-me`) locking in all 10 core product & architecture decisions.
  * Selected **`vecmesh`** (`~/.vecmesh/`) as the unique, collision-free project & CLI name.
  * Established the documentation & agent harness foundation: `README.md`, `AGENTS.md`, `docs/PRODUCT.md`, `docs/ARCHITECTURE.md`, `docs/DECISIONS.md`, `docs/ROADMAP.md`, `docs/CONVENTIONS.md`, and `docs/JOURNEY.md`.
* **Key files:** `AGENTS.md`, `README.md`, `docs/PRODUCT.md`, `docs/ARCHITECTURE.md`, `docs/DECISIONS.md`, `docs/ROADMAP.md`, `docs/CONVENTIONS.md`, `docs/JOURNEY.md`
* **Why / Notes / Gotchas:**
  * Critical upfront catches captured in ADRs:
    1. Split derived SQLite snapshots from append-only curated JSONL (`notes.jsonl`, `links.jsonl`) to prevent multi-machine cloud sync data loss (ADR-010).
    2. Isolate embedding model vectors in `chunks_vec` with explicit `meta.embedding_model` tracking so `vecmesh reembed` can switch providers without re-parsing ASTs or re-summarizing features (ADR-007).
    3. Use Day-0 Snapshot Baseline at `origin/main` HEAD + shallow 20-merge window + 50-merge diff-jump fallback so 1,000+ commit repos onboard cleanly (ADR-006).
  * Next step: Initialize `git` repo, Go module (`go.mod`), and begin **Milestone 1**.

### 2026-12-22 — `milestone-1` — Core Local Engine, Tree-sitter Extractors & `stdio` MCP
* **Milestone:** Milestone 1
* **What changed:**
  * Initialized Go module (`github.com/codic-yeeshu/vecmesh`), `Makefile` (`-tags sqlite_fts5`), and installed Ponytail workspace skills/rules under `.agents/`.
  * Implemented machine/workspace config (`internal/config`), non-invasive git reader with `git cat-file --batch` streaming and secret/ignore exclusions (`internal/git`), and SQLite schema v1 with `FTS5` sync triggers, `sqlite-vec` `chunks_vec` helper, clean tombstoning, and recursive CTE `TraceImpact` (`internal/store`).
  * Implemented pluggable `SymbolExtractor` with Tree-sitter grammars for Go, TypeScript/TSX/JS/JSX, and Python (`internal/extract`), Track A full/incremental sync engine (`internal/sync`), `stdio` MCP server (`search_context`, `trace_impact`, `sync_status` + local drift footer in `internal/mcp`), and stdlib `flag` CLI (`cmd/vecmesh`).
* **Key files:** `cmd/vecmesh/main.go`, `internal/config/config.go`, `internal/git/git.go`, `internal/git/ignore.go`, `internal/store/store.go`, `internal/store/query.go`, `internal/extract/{extract,go_extractor,ts_extractor,python_extractor}.go`, `internal/sync/sync.go`, `internal/mcp/server.go`, `Makefile`
* **Why / Notes / Gotchas:**
  * **Build tag required:** `mattn/go-sqlite3` requires `-tags sqlite_fts5` to enable FTS5 virtual tables (`make build` / `make test` include it).
  * **Cold CGO compile time:** Compiling `tree-sitter-typescript` (both `typescript` and `tsx` C grammars) + `go-sqlite3` cold with `-race` takes ~3–4 minutes on first build; subsequent builds hit Go's build cache in seconds.
  * **CLI simplicity:** Used stdlib `flag` instead of Cobra for the 5 subcommands to keep dependencies and binary startup lean.
  * **Edge resolution shortcut:** `Store.ResolveEdges` matches same-file, qualified, and low-ambiguity short symbol names (`COUNT <= 3`) without full type inference; upgrade when language-specific import scoping is needed.

### 2026-12-23 — `m1-query-fixes` — Deduplicate Downstream Callees & Boost Exact Symbol Ranking
* **Milestone:** Milestone 1 (Polish)
* **What changed:**
  * Dropped `d.call_line` from `calleeSQL`'s `GROUP BY` in `internal/store/query.go` (using `MIN(d.call_line)` / `MIN(d.depth)`) so repeated calls to the same callee emit a single row per `(symbol, edge_type)`.
  * Added tiered exact/qualified/prefix/substring `symbols.name` boosting + non-test priority ahead of raw FTS5 `bm25()` in `SearchFTS` so long function definitions rank #1 over short structs/tests.
  * Increased `formatDriftFooter` timeout from `150ms` to `500ms` to eliminate flaky timeouts under heavy parallel `-race` CPU load.
* **Key files:** `internal/store/query.go`, `internal/store/store_test.go`, `internal/mcp/server.go`
* **Why / Notes / Gotchas:**
  * Raw BM25 length normalization penalizes real multi-line symbol definitions when a query term repeats densely in a 3-line struct or test; escaping SQLite `LIKE` wildcards (`%`, `_`, `\`) keeps underscore identifiers (`sync_jobs`) exact.

### 2026-12-23 — `mcp-agent-guidance` — 3-Layer MCP Agent Guidance (Instructions, Tool Descriptions, Self-Directing Footer)
* **Milestone:** Milestone 1 (MCP Polish)
* **What changed:**
  * Added `mcp.ServerOptions{Instructions: ...}` so MCP hosts receive VecMesh usage and drift rules automatically on `initialize`.
  * Tightened `search_context`, `trace_impact`, and `sync_status` tool descriptions with explicit trigger & drift-check hints for hosts that omit top-level server instructions.
  * Upgraded `formatDriftFooter` to self-directing wording (`working tree matches index` when clean vs. `STALE ON DISK: N file(s) differ locally (...)` when dirty) and verified clean, dirty, and `InitializeResult.Instructions` behavior in `internal/mcp/server_test.go`.
* **Key files:** `internal/mcp/server.go`, `internal/mcp/server_test.go`
* **Why / Notes / Gotchas:**
  * Splitting responsibilities across all 3 layers (routing in `Instructions`/tool descriptions, freshness action in the footer) works across all MCP clients with minimal token overhead and avoids banner blindness when clean.

### 2026-12-23 — `milestone-2` — Two-Track Background Intelligence, Hybrid RRF & Self-Healing Notes
* **Milestone:** Milestone 2
* **What changed:**
  * Built pluggable `Embedder` & `Summarizer` interfaces (`internal/ai`) for Gemini (`gemini-embedding-2` via `batchEmbedContents` with L2 normalization + `gemini-3.5-flash-lite` via `v1/interactions` `store: false`), OpenAI-compatible APIs, and local Ollama using Go stdlib `net/http` (zero new dependencies).
  * Implemented append-only `curated/notes.jsonl` with deterministic `(id, updated_at, deleted)` compaction/merging (`internal/curated`) and automatic hash-staleness `needs_review` flagging during sync (`ReverifyNotes`).
  * Upgraded SQLite to schema v2 (`features`, `commit_log`, `agent_notes`) with `chunks_vec` batch upsert/recreation (`RecreateVecTable`), Hybrid RRF (`SearchHybrid`) with graceful FTS5 fallback on model mismatch or offline mode, and non-invasive git history readers (`FirstParentCommits`, `CommitDiffSummary`).
  * Added Track B Day-0 module summarizer + shallow recent commit window + ongoing commit walker with `>diff_jump_threshold` fallback, `daily_token_budget` pausing, `vecmesh reembed`, `vecmesh config`, detached `nice`-throttled `vecmesh sync --bg` / `worker`, and `get_feature` + `save_finding` MCP tools.
* **Key files:** `internal/ai/{ai,gemini,openai,ollama,ai_test}.go`, `internal/curated/{notes,notes_test}.go`, `internal/store/{store,intel,intel_test}.go`, `internal/git/git.go`, `internal/sync/{sync,intel,worker,intel_test}.go`, `internal/mcp/{server,server_test}.go`, `cmd/vecmesh/main.go`
* **Why / Notes / Gotchas:**
  * Used stdlib `net/http` instead of 3 separate vendor AI SDKs to keep the binary lean (~21 MB) and tested providers via in-memory `http.RoundTripper` so tests run offline/socket-free.
  * Used `syscall.Setpriority(PRIO_PROCESS, 0, 10)` inside `vecmesh worker` with `SysProcAttr{Setsid: true}` for zero-dependency detached `nice` throttling on macOS/Linux.
  * `sqlite-vec` `vec0` rows are replaced via `DELETE` + `INSERT` inside a transaction for deterministic idempotency across `reembed` and resumed runs.

### 2026-12-23 — `m2-security-audit` — Security Hardening From Cloudflare Diff Review (11 Findings Fixed)
* **Milestone:** Milestone 2 (Security Hardening)
* **What changed:**
  * Hardened `internal/git/git.go`: switched `FirstParentCommits` to NUL (`%x00`) delimiters, enforced strict 40-char hex `IsValidSHA` validation + branch flag checks, applied `IsSecretPath` + `.vecmeshignore` filtering and `--` path separation in `CommitDiffSummary`, and streamed `git show` through `io.LimitReader` instead of buffering unbounded patches in RAM.
  * Hardened `internal/ai/ai.go`: disabled HTTP redirect following (`http.ErrUseLastResponse`) to block cross-origin `x-goog-api-key` leakage and redirect SSRF.
  * Hardened `internal/mcp/server.go` & `internal/curated/notes.go`: confined `save_finding` disk hashing with Go stdlib `os.OpenRoot` + `Lstat` regular-file & `MaxFileBytes` checks, rejected `.env`/secret/absolute paths, enforced JSONL record/body/title/scope bounds, stamped unpinned/unhashed notes as `needs_review`, gated MCP query embeddings on `HasVecTable` + query length cap + `daily_token_budget`, and framed summaries/findings as untrusted reference data.
  * Hardened `internal/sync/{intel,worker}.go`, `internal/store/intel.go`, `internal/config/config.go`, `cmd/vecmesh/main.go`: switched to unique per-run `sync_jobs` IDs + fail-closed `TokensUsedToday`, removed duplicate `CommitDiffSummary` call, wrapped LLM prompts in `<untrusted_repo_data>`, capped stored summaries, validated `--repo` before spawning workers, and locked local workspace/log/notes permissions to `0700`/`0600`.
* **Key files:** `internal/git/git.go`, `internal/ai/ai.go`, `internal/curated/notes.go`, `internal/store/intel.go`, `internal/sync/{intel,worker}.go`, `internal/mcp/server.go`, `internal/config/config.go`, `cmd/vecmesh/main.go`
* **Why / Notes / Gotchas:**
  * Run with Cloudflare's `security-audit` skill (`diff-review/build-packet.cjs` + independent reviewer + `gate.cjs`). Biggest catch: ASCII `0x1e`/`0x1f` delimiters in `git log` can be spoofed by hostile commit subjects to inject `--output=...` flags into `git show`/`diff-tree`; NUL (`%x00`) + 40-char hex validation eliminates it completely.

### 2026-12-23 — `m2-live-test-fixes` — Merge-Commit Diffs, `sync_status` Dims Mismatch, and HTTP Retries
* **Milestone:** Milestone 2 (Live-Test Bug Fixes)
* **What changed:**
  * Fixed empty merge-commit summaries in `internal/git/git.go` (`CommitDiffSummary`) by passing `-m --first-parent` to both `git diff-tree` and `git show`.
  * Fixed `sync_status` in `internal/mcp/server.go` to check `EmbeddingProvider`, `EmbeddingModel`, and `EmbeddingDims` together (instead of model-only) so dims-only changes (e.g., 1536 → 768 on `gemini-embedding-2`) surface the `MISMATCH` warning.
  * Added 2 lightweight backoff retries (`500ms`, `1.5s`) in `internal/ai/ai.go` (`postJSON`) for transient HTTP/read errors, `429`, and `5xx` (failing fast on `ctx.Done()` and non-429 `3xx`/`4xx`).
  * Added focused regression tests across `internal/git/git_test.go`, `internal/mcp/server_test.go`, and `internal/ai/ai_test.go`.
* **Key files:** `internal/git/git.go`, `internal/git/git_test.go`, `internal/mcp/server.go`, `internal/mcp/server_test.go`, `internal/ai/ai.go`, `internal/ai/ai_test.go`
* **Why / Notes / Gotchas:**
  * Caught during live Gemini API testing: `git diff-tree` and `git show` suppress diff output on merge commits unless `-m` is specified, even when `FirstParentCommits` explicitly walks first-parent merges. Passing `-m --first-parent` diffs each merge commit cleanly against its first parent without duplicating output across parents.

### 2026-12-23 — `repo-wide-security-audit` — Full-Repo Security Hardening (17 Confirmed Findings + 2 Primitives Fixed)
* **Milestone:** Security Hardening (Post-M2 Full-Repo Audit)
* **What changed:**
  * Ran Cloudflare's `security-audit` skill (installed globally in `~/.gemini/config/skills/security-audit/`, not vendored in-repo) in full unit-review mode (3 source units, independent second check, cross-unit pass with 24 stated invariants, OSV dependency check + reachability, `gopkg.in/yaml.v3` parser check, history lens, and chain step).
  * **Git & secret isolation (`internal/git/{git,ignore}.go`):** Blocked newline injection in `StreamBlobs` (`cat-file --batch` stdin), added `--literal-pathspecs` and a 200-path cap to `CommitDiffSummary` (closing wildcard secret-filter bypass and `E2BIG` DoS), enforced `IsValidSHA` across `CommitExists`/`ListFiles`/`DiffFiles`/`ReadBlob`/`StreamBlobs`/`LocalDrift` (plus `--` in `LocalDrift`), streamed `ReadBlob` through `io.LimitReader(MaxFileBytes)`, and capped `IgnoreFilter` at 512 patterns.
  * **Graph & extraction bounds (`internal/store/{store,query}.go`, `internal/extract/extract.go`):** Replaced exponential `UNION ALL` recursive CTEs in `TraceImpact` with bounded level-by-level BFS + `LIMIT 50` target cap + 3s timeout, locked `store.Open` directory/DB/WAL/SHM permissions to `0700`/`0600`, and capped per-chunk bytes (8 KiB), per-file chunks (200), per-file chunk bytes (512 KiB), and container-class header chunking to prevent nested-Python amplification and poison-pill chunks.
  * **Budgets, prompt isolation, notes, & MCP (`internal/ai/`, `internal/curated/notes.go`, `internal/sync/{sync,intel}.go`, `internal/mcp/server.go`, `cmd/vecmesh/main.go`):** Treated `<= 0` provider token counts as invalid (fallback to estimate), enforced workspace-wide `daily_token_budget` across multi-repo sync/reembed and MCP query embeddings (with per-UTC-day query tracking and matching-vec check), randomized `<untrusted_repo_data_<hex>>` tags, skipped already-summarized modules/commits on budget resume, checkpointed `commit_walk` refresh iterations, triggered full sync when `.vecmeshignore` changes, parsed RFC3339Nano UTC timestamps + streaming bounded fold in `curated.LoadNotes`/`MergeNotes`, enforced `IgnoreFilter` in `save_finding`, and locked `sync_status` to server-pinned `s.workspace`.
  * Added focused regression tests across 7 packages (`git`, `store`, `extract`, `ai`, `curated`, `mcp`, `sync`).
* **Key files:** `internal/git/{git,ignore,git_test}.go`, `internal/store/{store,query,intel_test}.go`, `internal/extract/{extract,extract_test}.go`, `internal/ai/{openai,gemini,ollama,ai_test}.go`, `internal/curated/{notes,notes_test}.go`, `internal/sync/{sync,intel,intel_test}.go`, `internal/mcp/{server,server_test}.go`, `cmd/vecmesh/main.go`
* **Why / Notes / Gotchas:**
  * Two highest-ROI catches from the full-repo audit: (1) literal newlines in git tree filenames can smuggle `HEAD:.env` into line-delimited `git cat-file --batch`, and (2) a literal `*` filename passed after `--` to `git show` expands as a wildcard onto `.env` unless `--literal-pathspecs` is set.
  * OSV scan flagged 1 indirect advisory (`GO-2026-5024` in `golang.org/x/sys/windows`), confirmed unreachable because VecMesh is Unix-only today; `gopkg.in/yaml.v3` had 0 defects (owner-only `0600` local config).

### 2026-12-24 — `milestone-3` — Multi-Repo Microservice Federation, Contract Extractors & Lazy SQLite `ATTACH`
* **Milestone:** Milestone 3
* **What changed:**
  * Added pluggable `ContractExtractor` interface and `NormalizeHTTPPath` (`/orders/${id}` ↔ `/orders/:id` ↔ `/orders/{id}` ↔ `/orders/<int:id>` ↔ `[id]` → `/orders/{param}` + base-URL/env-var hint capture) with built-in extractors for TS/JS (Next.js App/Pages Router & Server Actions, Express/Fastify, NestJS, `fetch`/`axios`/tRPC/GraphQL), Go (`net/http`, Gin/Echo/Chi, `http.Client`, gRPC), Python (FastAPI/Flask/Django `urls.py`, `requests`/`httpx`, Kafka/Celery), and protocol specs (OpenAPI/Swagger, `.proto`, `.graphql`, SQL, Prisma) in `internal/extract/contracts.go`.
  * Upgraded per-repo SQLite schema to v3 (`contracts` table with `ON DELETE CASCADE` on `files.path` for automatic tombstoning) and added pinned-connection `Store.TraceAttachedContract` (`ATTACH DATABASE ? AS peer_N` read-only + `defer DETACH DATABASE`) in `internal/store/contracts.go`.
  * Added append-only hardened `curated/links.jsonl` (`internal/curated/links.go`) and `workspace-links.db` builder (`internal/mesh/mesh.go`) matching cross-repo contracts, `workspace.yaml` `base_url_map` hints, and curated manual links with `0700`/`0600` permissions.
  * Added `get_workspace_overview` and `link_repos` MCP tools, upgraded `trace_impact(cross_repo=true)` (up to 2 lazy-`ATTACH` cross-service hops) and `search_context(include_linked=true)`, added `vecmesh link` CLI command, and wired automatic `workspace-links.db` rebuild into `vecmesh sync`.
  * Added unit tests and a 3-repo end-to-end integration test (`web-app` TS → `order-api` Go → `billing-svc` Python) verifying cross-service impact tracing in a single `trace_impact` call.
* **Key files:** `internal/config/config.go`, `internal/store/{store,contracts}.go`, `internal/extract/{extract,contracts,contracts_test}.go`, `internal/curated/{links,links_test}.go`, `internal/mesh/{mesh,mesh_test}.go`, `internal/sync/sync.go`, `internal/mcp/{server,federation_test}.go`, `cmd/vecmesh/main.go`
* **Why / Notes / Gotchas:**
  * Pinned SQLite `ATTACH`/`DETACH` onto a single `*sql.Conn` (`s.db.Conn(ctx)`) because Go's `database/sql` connection pool could otherwise run `DETACH` on a different connection than `ATTACH`.
  * Added `handlerSymbolIndex` so route-registration lines like `r.POST("/api/orders/:id", CreateOrderHandler)` link the contract directly to `CreateOrderHandler` instead of the enclosing `SetupRoutes` wrapper, allowing cross-repo `trace_impact` to follow downstream calls cleanly into hop 2.

### 2026-12-24 — `milestone-4` — Encrypted Cloud Sync (`zstd` + `age` + S3/R2/GCS/MinIO) & Embedded React Control Plane (`vecmesh ui`)
* **Milestone:** Milestone 4 (Cloud Sync + Embedded UI; CI/CD & GoReleaser deferred to next PR)
* **What changed:**
  * Implemented `internal/cloud` (`crypto.go`, `provider.go`, `sync.go`, `cloud_test.go`): local X25519 `age` key management (`~/.vecmesh/keys/identity.age`, `0600`), `zstd` + `age` snapshot compression/encryption with 256 MiB decompression-bomb cap, pure-Go stdlib AWS SigV4 (`AWS4-HMAC-SHA256`) S3-compatible provider (`none | s3 | r2 | gcs | minio`, redirect-blocked), `VACUUM INTO` snapshot export, SHA-256 manifest verification, and deterministic 3-way ID merge for `curated/notes.jsonl.age` & `curated/links.jsonl.age`.
  * Built the React + TypeScript + Vite control plane under `web/` compiling to `internal/ui/dist/` (74 KB gzipped) embedded into the single Go binary via `//go:embed all:dist` (`internal/ui/embed.go`).
  * Implemented localhost-only REST + SSE server (`internal/ui/server.go`, `server_test.go`) with loopback bind enforcement, cross-origin CSRF protection, bounded JSON decoding, live SSE sync/push/pull streaming, interactive SVG mesh graph, `needs_review` notes triage, and workspace/machine settings (masking API keys).
  * Added `vecmesh push`, `vecmesh pull`, `vecmesh ui [--addr 127.0.0.1:7337]`, `vecmesh config set sync.<key> <value>`, and optional `auto_push` in `cmd/vecmesh/main.go`, plus `ADR-011` in `docs/DECISIONS.md`.
* **Key files:** `internal/cloud/{crypto,provider,sync,cloud_test}.go`, `internal/ui/{embed,server,server_test}.go`, `internal/ui/dist/`, `web/`, `internal/config/config.go`, `internal/store/store.go`, `internal/curated/{notes,links}.go`, `cmd/vecmesh/main.go`, `docs/DECISIONS.md`
* **Why / Notes / Gotchas:**
  * Used pure Go stdlib AWS SigV4 instead of `aws-sdk-go-v2` (ADR-011), keeping the dependency graph small (`filippo.io/age` + `klauspost/compress` only) and enabling offline socket-free `RoundTripper` tests.
  * Pulling `filippo.io/age` also bumped indirect `golang.org/x/sys` from `v0.41.0` to `v0.47.0`, closing the earlier unreachable `GO-2026-5024` advisory.

### 2026-12-26 — `ui-redesign-theme-and-mesh` — Light/Dark Theme Redesign (`learnsystem.design`) & Animated Service Mesh Graph
* **Milestone:** Milestone 4 (UI Polish)
* **What changed:**
  * Extracted and applied both Light (`#faf7f2` canvas / `#f3eee6` shell / `#ffffff` borderless cards / `#b4500a` terracotta accent) and Dark (`#1e1f22` canvas / `#25262a` shell / `#2c2d31` cards / `#f08a3c` warm amber accent) themes from `https://learnsystem.design/`, with `Geist` + `Geist Mono` typography, rounded floating rail + pill topbar, `localStorage` persistence, and radial View Transition theme toggle.
  * Replaced the rigid straight-line SVG circle graph with a dedicated interactive `MeshGraph` component (`web/src/MeshGraph.tsx`): dot-grid diagram stage, draggable service node cards, curved multi-lane quadratic Bezier edges (separating parallel/bidirectional links cleanly around a central rotating `MESH` ring), protocol-colored animated flowing dashes + `<animateMotion>` data packets, protocol filter pills, pause/reset controls, and live node/edge inspector strip.
  * Aligned form baselines, guarded empty job pills on Overview cards, and matched `internal/ui/embed.go` fallback styling to the warm graphite palette.
  * Locked outer canvas and rounded shell to `100dvh` (`overflow: hidden`) with pinned sidebar rail and topbar so only the inner `.tab-scroll` pane scrolls across all tabs, and moved the Overview Live Event Stream into a sticky vertical right-hand panel alongside repositories with both a draggable resize divider and an `Extend`/`Compact` width toggle.
* **Key files:** `web/index.html`, `web/src/styles.css`, `web/src/api.ts`, `web/src/App.tsx`, `web/src/components/{Icons,MeshGraph}.tsx`, `web/src/tabs/{Overview,Graph,Notes,Settings}Tab.tsx`, `internal/ui/embed.go`, `docs/JOURNEY.md`
* **Why / Notes / Gotchas:**
  * Zero new npm dependencies added — all mesh animations (`stroke-dashoffset`, `<animateMotion>`, node pulse, hub orbit) and theme switching run on native CSS + SVG + View Transitions API and respect `prefers-reduced-motion`.
  * Opposite-side mesh edges automatically curve outside the center `MESH` emblem (`curveOffset ±88`) so midpoint protocol badges never collide with the center ring.

### 2026-12-26 — `readme-and-agent-guide` — GitHub-Grade README, Dual-Theme SVG Banners & `docs/AGENT_GUIDE.md`
* **Milestone:** Milestone 4 (Documentation Polish)
* **What changed:**
  * Created matching Light & Dark SVG hero banners (`docs/assets/banner-light.svg`, `docs/assets/banner-dark.svg`) rendered adaptively via `<picture>` in `README.md`.
  * Added `docs/AGENT_GUIDE.md` — a concise, high-signal single-file architectural and task-routing reference designed for AI coding agents reading the repo.
  * Upgraded `README.md` with a centered hero + badges, 2×2 capability cards, a dedicated "For AI Coding Agents" callout linking to `docs/AGENT_GUIDE.md`, Why VecMesh, Mermaid architecture diagram, Quick Start + MCP JSON config, MCP Tools table, and complete Documentation Map.
* **Key files:** `README.md`, `docs/AGENT_GUIDE.md`, `docs/assets/banner-dark.svg`, `docs/assets/banner-light.svg`, `docs/JOURNEY.md`
* **Why / Notes / Gotchas:**
  * Used tiny vector SVGs (~2 KB each) with `<picture media="(prefers-color-scheme: ...)">` instead of large PNGs so the banner stays razor-sharp in both GitHub Light and Dark modes without bloating git history.

### 2026-12-26 — `ci-and-release-workflow` — Versioned Single-Binary Builds, PR-Only CI & Native CGO GitHub Releases
* **Milestone:** Milestone 4 (CI/CD & Distribution — GitHub Releases; Homebrew tap next)
* **What changed:**
  * Converted hardcoded `mcpserver.Version` into `-ldflags`-injectable `Version`, `Commit`, and `BuildDate` vars (`internal/mcp/server.go`, `cmd/vecmesh/main.go`, `Makefile`) so `vecmesh version` and MCP server metadata reflect exact SemVer tags.
  * Added `make release-snapshot` (with `/dist/` gitignored) to build, package (`tar.gz` + `checksums.txt`), and smoke-test a versioned single binary locally without tagging or publishing.
  * Added PR-only `.github/workflows/ci.yml` (`pull_request` to `main` + `workflow_dispatch` with concurrency cancellation — never double-runs after merge) testing Web UI + Go `-race` on `ubuntu-24.04` and `macos-15`.
  * Added `.github/workflows/release.yml` building native CGO binaries for `darwin/arm64`, `darwin/amd64`, `linux/amd64`, and `linux/arm64` on SemVer tags (`vX.Y.Z` / prereleases) plus a manual `dry_run: true` dispatch mode that validates all builds and uploads downloadable test artifacts without creating a GitHub Release.
  * Recorded **ADR-012** in `docs/DECISIONS.md` explaining native GitHub Actions CGO release matrix vs. GoReleaser OSS, and updated `docs/ROADMAP.md`.
* **Key files:** `.github/workflows/{ci,release}.yml`, `Makefile`, `internal/mcp/server.go`, `cmd/vecmesh/main.go`, `.gitignore`, `docs/{DECISIONS,ROADMAP,JOURNEY}.md`
* **Why / Notes / Gotchas:**
  * In `release.yml`, `download-artifact` with `pattern: release-*` would also match `release-web-dist` if not scoped cleanly — keep UI artifact named `web-dist-release` (not `release-*`) so `publish` only downloads the 4 `.tar.gz` target artifacts!

### 2026-12-29 — `agent-setup-guide` — End-User AI Agent Setup & MCP Onboarding Runbook (`docs/AGENT_SETUP.md`)
* **Milestone:** Milestone 4 (Documentation & Onboarding)
* **What changed:**
  * Created `docs/AGENT_SETUP.md`, a focused executable runbook for AI coding agents asked by a user to install, configure, sync, and connect VecMesh over MCP on their machine — without needing to read internal codebase architecture or ADRs.
  * Covered preflight questions, GitHub Releases binary install with SHA-256 verification + source build fallback, workspace/AI setup, MCP merge snippets for Claude Code / Antigravity / Cursor / Windsurf / Codex, end-to-end verification, optional encrypted cloud sync (`identity.age` safety rules), and troubleshooting.
  * Updated `README.md` to split the "For AI Coding Agents" section clearly between user setup (`docs/AGENT_SETUP.md`) and repo development (`docs/AGENT_GUIDE.md`), added a copy-paste prompt for users, and updated the Documentation Map.
* **Key files:** `docs/AGENT_SETUP.md`, `README.md`, `docs/JOURNEY.md`
* **Why / Notes / Gotchas:**
  * Keeping user-setup instructions separate from `docs/AGENT_GUIDE.md` prevents third-party agents installing VecMesh from burning context tokens on internal SQLite/Go implementation details.

### 2026-12-29 — `opt-in-default-workspace` — Opt-In Default Workspace Fallback (`use_default_workspace: false` by Default)
* **Milestone:** Milestone 4 (CLI & Multi-Workspace Safety)
* **What changed:**
  * Added `use_default_workspace` (`bool`, default `false`) to `MachineConfig` (`internal/config/config.go`) and stopped `InitWorkspace` from silently hijacking `default_workspace` whenever a new workspace is created.
  * Updated `ResolveWorkspace` to resolve strictly via (1) explicit `--workspace`, (2) unambiguous `cwd` repo match (returning a clear disambiguation error if the same repo belongs to multiple workspaces), and (3) `default_workspace` only when `use_default_workspace` is explicitly `true`; otherwise prints available workspaces and exact commands to pick one or opt in.
  * Added `--workspace <ws>` support to `vecmesh config [show | set ...]` (for workspace-scoped `sync.*`/`policy.*` keys), added `use_default_workspace` / `default_workspace` management to CLI + `/api/config` + `SettingsTab.tsx`, and updated tests and docs.
* **Key files:** `internal/config/{config,config_test}.go`, `cmd/vecmesh/main.go`, `internal/ui/server.go`, `web/src/{types.ts,tabs/SettingsTab.tsx}`, `README.md`, `docs/AGENT_SETUP.md`, `docs/JOURNEY.md`
* **Why / Notes / Gotchas:**
  * Eliminates silent wrong-workspace syncs/pushes when running CLI commands outside a repo (e.g., from `~`) across multi-workspace setups, while preserving full opt-in convenience via `vecmesh config set use_default_workspace true`.

### 2026-12-29 — `setup-and-mcp-workspace-select` — `vecmesh setup` Command & Optional Unpinned MCP Workspace Selection
* **Milestone:** Milestone 4 (Onboarding & Multi-Workspace MCP Ergonomics)
* **What changed:**
  * Added unified `s.resolveWorkspace(in.Workspace)` in `internal/mcp/server.go` and exposed an optional `workspace` parameter across all 7 MCP tools (`search_context`, `trace_impact`, `get_workspace_overview`, `link_repos`, `get_feature`, `save_finding`, `sync_status`): when launched unpinned (`vecmesh mcp`), callers can target any local workspace at runtime (resolving multi-workspace repo ambiguity or outside-repo chats); when launched pinned (`vecmesh mcp --workspace <ws>`), cross-workspace overrides are strictly rejected.
  * Added `vecmesh setup [--workspace <ws>]` (`cmd/vecmesh/setup.go`) printing live machine state (binary path, workspaces, `use_default_workspace`, masked AI key status), ready-to-merge MCP configs, and a concise Architecture & Key Gotchas reference covering daemonless 0-MB RAM, workspace isolation, parallel sessions, additive multi-protocol links, and combined `get_feature` retrieval.
  * Added regression tests (`internal/mcp/workspace_select_test.go`, `cmd/vecmesh/main_test.go`) and updated `README.md` & `docs/AGENT_SETUP.md`.
* **Key files:** `internal/mcp/{server,workspace_select_test}.go`, `cmd/vecmesh/{main,setup,main_test}.go`, `README.md`, `docs/AGENT_SETUP.md`, `docs/JOURNEY.md`
* **Why / Notes / Gotchas:**
  * Unpinned global MCP (`args: ["mcp"]`) gives seamless multi-session auto-detection + runtime chat disambiguation, while pinned MCP (`args: ["mcp", "--workspace", "<ws>"]`) preserves strict single-workspace security isolation.

### 2026-12-30 — `workflow-auto-semver-tag` — One-Click SemVer Bump & Tagging From GitHub Actions Release UI
* **Milestone:** Milestone 4 (Release Automation)
* **What changed:**
  * Upgraded `.github/workflows/release.yml` `workflow_dispatch` with a `bump` dropdown (`patch` | `minor` | `major` | `custom`) that reads existing tags (`fetch-depth: 0`) and computes the next SemVer version automatically (starting from `v0.0.0`, so `minor` → `v0.1.0`).
  * Added fail-fast safety guards in `prepare` when `dry_run: false`: requires `main` branch, blocks existing tags before compiling 4 OS targets, and blocks `*-dryrun` versions.
  * Cleaned dry-run bundle artifact naming to `vecmesh-<version>-bundle`.
* **Key files:** `.github/workflows/release.yml`, `docs/JOURNEY.md`
* **Why / Notes / Gotchas:**
  * Lets you cut and tag every release directly from GitHub Actions UI without manually running `git tag` locally, while `GITHUB_TOKEN` ensures creating the tag in `gh release create` does not double-trigger `on: push: tags:`.
