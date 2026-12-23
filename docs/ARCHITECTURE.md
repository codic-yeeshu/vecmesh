# VecMesh — Technical Architecture

This document defines the full technical blueprint for **VecMesh** (`vecmesh`). Every major design trade-off is backed by an ADR in [DECISIONS.md](./DECISIONS.md).

---

## 1. High-Level System Architecture

```mermaid
flowchart TD
    Agent["Coding Agent (Antigravity / Claude / Cursor)"] -->|stdio MCP| MCP["Go Binary: vecmesh mcp (~20-40 MB)"]
    User["Developer Browser"] -->|REST + SSE| UI["Go Binary: vecmesh ui (Embedded React)"]
    CLI["CLI: vecmesh sync / push / pull"] --> Worker["Detached Sync Worker (nice, exits on done)"]

    subgraph Local["Local State (~/.vecmesh/)"]
        MCfg["config.yaml (Machine LLM & API keys)"]
        WCfg["workspaces/<ws>.yaml (Repos & Sync Config)"]
        RepoDB1["web-app.db (SQLite + FTS5 + sqlite-vec)"]
        RepoDB2["order-api.db (SQLite + FTS5 + sqlite-vec)"]
        RepoDB3["billing-svc.db (SQLite + FTS5 + sqlite-vec)"]
        LinksDB["workspace-links.db (Cross-Repo Contracts)"]
        Curated["curated/notes.jsonl & links.jsonl"]
    end

    subgraph Git["Private / Corporate Git Repos (No CI Required)"]
        GitMain["git fetch origin main (Read-Only Worktree / git show)"]
    end

    subgraph Cloud["Optional BYO Cloud Storage (S3 / R2 / GCS / MinIO)"]
        Manifest["manifest.json"]
        Snap["Encrypted zstd Snapshots (<repo>-<sha>.db.zst.age)"]
        CloudCurated["curated/notes.jsonl.age & links.jsonl.age"]
    end

    Worker -->|Non-invasive fetch| GitMain
    Worker -->|Updates| RepoDB1
    Worker -->|Updates| RepoDB2
    Worker -->|Updates| LinksDB
    Worker -->|Re-verifies| Curated
    MCP -->|Read-only + Lazy ATTACH| RepoDB1
    MCP -->|Lazy ATTACH| RepoDB2
    MCP -->|Lazy ATTACH| RepoDB3
    MCP -->|Reads| LinksDB
    MCP -->|save_finding / link_repos| Curated
    UI --> Local
    CLI <-->|"vecmesh push / pull (when enabled)"| Cloud
```

---

## 2. Tech Stack & Runtime Budget

| Layer | Technology | Rationale |
| :--- | :--- | :--- |
| **Core CLI / MCP / Worker** | **Go** (single static-ish binary) | Fast startup, low RAM, goroutines for throttled background pipelines, easy contributor onboarding. |
| **Storage Engine** | **SQLite** + `FTS5` + `sqlite-vec` | Zero external DB server, single-file portability, memory-mapped reads (`mmap`), native `ATTACH DATABASE` for multi-repo federation. |
| **AST Parsing** | **Tree-sitter** (Go bindings) | Fast, error-tolerant multi-language parsing for symbols, imports, call edges, and framework routes. |
| **Agent Protocol** | **MCP over `stdio`** | Native standard for coding agents; **0 MB idle RAM** when no chat is active. |
| **Embedded Web UI** | **React + Vite** bundled via `//go:embed` | Served on-demand by `vecmesh ui` over **REST + SSE**; zero Node.js runtime needed on end-user machines. |
| **Cloud Sync** | **S3-compatible SDK (`aws-sdk-go-v2`)** + `zstd` + `age` | Works uniformly across AWS S3, Cloudflare R2, MinIO, and GCS S3-interop with client-side encryption. |
| **Release Pipeline** | **GoReleaser + GitHub Actions matrix** | Prebuilt binaries for macOS (arm64/amd64), Linux, and Windows so users never need CGO toolchains locally. |

### Memory & Resource Targets
* **Idle:** `0 MB` RAM (no always-running daemon).
* **Active `vecmesh mcp`:** `20–40 MB` RAM (read-only SQLite + `mmap`; linked DBs attached only for the duration of cross-repo queries).
* **Background `vecmesh sync`:** `< 200 MB` RAM peak (runs with `nice`, streams files in small batches, exits cleanly when queue empties).

---

## 3. Storage Layout (Local & Cloud)

### Local Directory (`~/.vecmesh/`)

```text
~/.vecmesh/
├── config.yaml                          # Machine-local: API keys, Ollama URL, active LLM/embedding prefs
├── keys/
│   └── identity.age                     # Local client-side encryption key (never uploaded)
└── workspaces/
    └── acme-platform/
        ├── workspace.yaml               # Repos, sync provider, URL mappings, token/cost caps
        ├── workspace-links.db           # Materialized cross-repo edges (contracts + curated links)
        ├── curated/
        │   ├── notes.jsonl              # Append-only findings (ID-keyed, 3-way mergeable)
        │   └── links.jsonl              # Manual & chat-declared cross-repo links & repo roles
        ├── data/
        │   ├── web-app.db               # Per-repo derived SQLite DB
        │   ├── order-api.db
        │   └── billing-svc.db
        └── worktrees/                   # Hidden read-only git worktrees (optional cache)
```

### Configuration Split (Machine vs. Workspace)

* **`~/.vecmesh/config.yaml` (Machine-local, never synced to cloud):**
  * Provider credentials (`GEMINI_API_KEY`, `OPENAI_API_KEY`, `OLLAMA_HOST`).
  * Machine-specific summarizer LLM choice (e.g., Gemini API on an 8 GB laptop, local Ollama on a desktop).
  * Preferred embedding provider/model (default: Gemini `gemini-embedding-2` at **`1536`** dimensions; configurable to `768` for ultra-compact multi-repo setups or local Ollama models).
* **`~/.vecmesh/workspaces/<ws>/workspace.yaml` (Workspace-scoped):**
  * Registered repos (`name`, local `path`, `branch` default `main`, optional `role`).
  * Cloud sync config (`provider: none | s3 | r2 | gcs | minio`, `bucket`, `encryption: age`, `auto_push: false`).
  * Sync policy (`recent_merges: 20`, `diff_jump_threshold: 50`, `daily_token_budget`).
  * Manual cross-repo URL/env hints (`base_url_map`).

### Cloud Bucket Layout (When `sync.provider != none`)

```text
s3://<bucket>/workspaces/<workspace>/
├── manifest.json                        # repo -> { latest_sha, snapshot_key, embedding_model, sha256, updated_at }
├── snapshots/
│   ├── web-app-<sha>.db.zst.age         # Immutable derived DB snapshot (newest-SHA-wins)
│   └── order-api-<sha>.db.zst.age
└── curated/
    ├── notes.jsonl.age                  # Merged by (id, updated_at, deleted) on push/pull
    └── links.jsonl.age
```

**Push / Pull Semantics:**
* **Derived snapshots:** Safe `VACUUM INTO` → `zstd` → `age` encrypt → upload keyed by `<repo>-<sha>`. Newest commit SHA on `main` wins; older snapshots can be garbage-collected by retention count.
* **Curated JSONL:** On `push` or `pull`, fetch remote JSONL, merge records deterministically by `(id, updated_at, tombstone)`, write back, and re-materialize into local SQLite (`agent_notes`, `workspace-links.db`).

---

## 4. SQLite Schema Blueprint

### Per-Repo Database (`data/<repo>.db`)

```sql
-- Metadata & embedding space tracking
CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
-- Keys: schema_version, repo_name, branch, last_ast_sha, last_summary_sha,
--       embedding_provider, embedding_model, embedding_dims

-- Indexed files at last_ast_sha
CREATE TABLE files (
    path            TEXT PRIMARY KEY,
    content_hash    TEXT NOT NULL,
    language        TEXT NOT NULL,
    size_bytes      INTEGER NOT NULL,
    last_commit_sha TEXT NOT NULL
);

-- AST symbols
CREATE TABLE symbols (
    id          INTEGER PRIMARY KEY,
    file_path   TEXT NOT NULL REFERENCES files(path) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    qualified   TEXT NOT NULL,
    kind        TEXT NOT NULL, -- func|method|class|interface|component|route|model|type
    signature   TEXT,
    start_line  INTEGER NOT NULL,
    end_line    INTEGER NOT NULL,
    exported    INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_symbols_file ON symbols(file_path);
CREATE INDEX idx_symbols_name ON symbols(name);

-- Structural dependency / call edges
CREATE TABLE edges (
    id            INTEGER PRIMARY KEY,
    src_symbol_id INTEGER NOT NULL REFERENCES symbols(id) ON DELETE CASCADE,
    dst_symbol_id INTEGER,            -- NULL if unresolved external symbol
    dst_name      TEXT NOT NULL,
    edge_type     TEXT NOT NULL,      -- CALLS|IMPORTS|IMPLEMENTS|RENDERS|QUERIES_TABLE
    file_path     TEXT NOT NULL,
    line          INTEGER NOT NULL
);
CREATE INDEX idx_edges_src ON edges(src_symbol_id);
CREATE INDEX idx_edges_dst ON edges(dst_symbol_id);

-- AST-bounded code chunks (text retained for FTS5 and fast `vecmesh reembed`)
CREATE TABLE chunks (
    id            INTEGER PRIMARY KEY,
    file_path     TEXT NOT NULL REFERENCES files(path) ON DELETE CASCADE,
    symbol_id     INTEGER REFERENCES symbols(id) ON DELETE SET NULL,
    content_hash  TEXT NOT NULL,
    start_line    INTEGER NOT NULL,
    end_line      INTEGER NOT NULL,
    text          TEXT NOT NULL
);
CREATE INDEX idx_chunks_hash ON chunks(content_hash);

-- Full-text keyword search (BM25)
CREATE VIRTUAL TABLE chunks_fts USING fts5(
    file_path, text, content='chunks', content_rowid='id'
);

-- Vector search (sqlite-vec; dims match meta.embedding_dims, default 1536 for gemini-embedding-2)
-- Created dynamically when embedding model is initialized:
-- CREATE VIRTUAL TABLE chunks_vec USING vec0(chunk_id INTEGER PRIMARY KEY, embedding float[DIMS]);

-- LLM-synthesized feature & domain documentation
CREATE TABLE features (
    id               TEXT PRIMARY KEY,
    domain           TEXT NOT NULL,
    title            TEXT NOT NULL,
    summary_md       TEXT NOT NULL,
    entry_files_json TEXT NOT NULL,
    updated_sha      TEXT NOT NULL,
    updated_at       TEXT NOT NULL
);

-- Commit-by-commit architectural history
CREATE TABLE commit_log (
    sha                   TEXT PRIMARY KEY,
    parent_sha            TEXT,
    author                TEXT,
    committed_at          TEXT NOT NULL,
    title                 TEXT NOT NULL,
    impact_summary_md     TEXT NOT NULL,
    affected_modules_json TEXT NOT NULL
);

-- Service boundary contracts (used to build workspace-links.db)
CREATE TABLE contracts (
    id                INTEGER PRIMARY KEY,
    direction         TEXT NOT NULL, -- provides|consumes
    protocol          TEXT NOT NULL, -- http|graphql|grpc|queue|db|package
    method            TEXT,          -- GET|POST|PUBLISH|SUBSCRIBE|RPC|etc.
    normalized_target TEXT NOT NULL, -- e.g. /api/v1/orders/{param} or topic:order.created
    symbol_id         INTEGER REFERENCES symbols(id) ON DELETE SET NULL,
    file_path         TEXT NOT NULL,
    line              INTEGER NOT NULL,
    schema_snippet    TEXT
);

-- Materialized view of curated/notes.jsonl for fast local querying
CREATE TABLE agent_notes (
    id                TEXT PRIMARY KEY,
    scope             TEXT NOT NULL, -- repo|feature|symbol
    title             TEXT NOT NULL,
    body_md           TEXT NOT NULL,
    pinned_files_json TEXT NOT NULL, -- [{ "path": "...", "content_hash": "..." }]
    status            TEXT NOT NULL, -- verified|needs_review|obsolete
    updated_at        TEXT NOT NULL
);

-- Resumable background job checkpoints
CREATE TABLE sync_jobs (
    job_id       TEXT PRIMARY KEY,
    stage        TEXT NOT NULL,      -- ast|embed|baseline_summary|commit_walk|reverify_notes
    cursor       TEXT,
    status       TEXT NOT NULL,      -- pending|running|paused|done|failed
    tokens_used  INTEGER NOT NULL DEFAULT 0,
    last_error   TEXT,
    updated_at   TEXT NOT NULL
);
```

### Workspace Federation Database (`workspace-links.db`)

```sql
CREATE TABLE repo_roles (
    repo_name   TEXT PRIMARY KEY,
    description TEXT NOT NULL,
    tags_json   TEXT NOT NULL DEFAULT '[]'
);

CREATE TABLE cross_edges (
    id              TEXT PRIMARY KEY,
    src_repo        TEXT NOT NULL,
    src_contract_id INTEGER,
    dst_repo        TEXT NOT NULL,
    dst_contract_id INTEGER,
    protocol        TEXT NOT NULL,
    detail          TEXT NOT NULL,
    confidence      TEXT NOT NULL, -- exact|normalized|manual|llm
    source          TEXT NOT NULL  -- auto|workspace_yaml|chat
);
CREATE INDEX idx_cross_src ON cross_edges(src_repo);
CREATE INDEX idx_cross_dst ON cross_edges(dst_repo);
```

---

## 5. Two-Track Sync & Resumable Background Worker

### Non-Invasive Git Access
* Runs `git fetch origin <branch>` inside the repo (uses existing SSH/HTTPS/VPN corporate credentials).
* Reads blobs directly via `git show <sha>:<path>` (or a hidden read-only worktree under `~/.vecmesh/workspaces/<ws>/worktrees/<repo>`).
* **Never** checks out branches or alters untracked/modified files in the developer's working directory.

### Day-0 Onboarding (Existing Repo with 1,000+ Commits)
1. **Stage 1 — Instant Structural Baseline (seconds, $0):** Parse current `origin/main` snapshot via Tree-sitter → populate `files`, `symbols`, `edges`, `contracts`, `chunks`, and `chunks_fts`. Repo is immediately queryable.
2. **Stage 2 — Throttled Embeddings & Bottom-Up Summaries (minutes, resumable):** Embed `chunks` (cached by `content_hash`), then summarize bottom-up (key files → modules → `features`), honoring `daily_token_budget`.
3. **Stage 3 — Shallow Recent History Window:** Walk the last `N` first-parent merges (`git rev-list --first-parent -n 20 origin/main`) to capture recent decisions and refactors.

### Ongoing Incremental Sync (`vecmesh sync`)
* **Track A (Structural + Vector Jump):** `git diff --name-status <last_ast_sha>..origin/main` once. Purge deleted/renamed rows cleanly (tombstoning), re-parse and re-embed only modified files/chunks, and rebuild `workspace-links.db`.
* **Track B (Commit-by-Commit Feature Memory):**
  * List first-parent merges in `<last_summary_sha>..origin/main`.
  * If `count <= 50` (configurable): walk each merge sequentially in the background queue, checkpointing `sync_jobs` after each commit.
  * If `count > 50`: **diff-jump fallback**—skip intermediate commits and re-summarize only modules changed between `<last_summary_sha>` and `origin/main`.
* **Self-Healing Notes Pass:** Compare each `agent_notes.pinned_files_json` content hash against updated `files.content_hash`. Any note whose pinned file changed flips to `needs_review` (and optionally runs a targeted LLM check against the diff to auto-update or mark `obsolete`).

### Embedding Model Swap (`vecmesh reembed`)
* If `config.embedding_model != meta.embedding_model`:
  * MCP queries immediately degrade gracefully to **FTS5 + AST Graph + Feature Docs + Notes** (zero downtime, zero corrupted vector math).
  * `vecmesh reembed` drops/recreates `chunks_vec` with the new dimensions and re-embeds directly from the stored `chunks.text` table without re-parsing ASTs or re-running LLM summaries.

---

## 6. MCP Server Interface (`vecmesh mcp`)

* Transport: `stdio` (primary, 0 MB idle RAM).
* Every tool response appends a lightweight local-drift footer when the current working directory has changes relative to `last_ast_sha`:
  ```text
  [vecmesh] Indexed: main@a1b2c3d | Local drift: 3 modified files (src/orders/pay.ts, ...)
  ```

| Tool | Inputs | Behavior |
| :--- | :--- | :--- |
| `get_workspace_overview` | `workspace?` | Returns all repos in the workspace, their roles, indexed SHAs, and high-level cross-repo connections. |
| `search_context` | `query`, `repo?`, `include_linked?`, `limit?` | Hybrid search: BM25 (`FTS5`) + `sqlite-vec` via Reciprocal Rank Fusion (RRF), enriched with matching `features` and verified `agent_notes`. Gracefully falls back to `FTS5`-only if offline or embeddings disabled. |
| `trace_impact` | `symbol_or_file`, `repo`, `depth?`, `cross_repo?` | Recursive SQL CTE over `edges` up to `depth` hops. When `cross_repo=true`, checks `workspace-links.db` and lazily `ATTACH`es linked repo DBs (read-only) to trace downstream API/queue consumers, then detaches. |
| `get_feature` | `name_or_domain`, `repo?` | Returns synthesized `features.summary_md`, entry files, recent `commit_log` entries, and pinned `agent_notes`. |
| `save_finding` | `title`, `body`, `pinned_files[]`, `repo`, `scope?` | Computes current `content_hash` for each pinned file, appends record to `curated/notes.jsonl`, and materializes into `agent_notes`. |
| `link_repos` | `src_repo`, `dst_repo`, `protocol`, `detail` | Persists a chat-declared cross-repo link or repo role to `curated/links.jsonl` and refreshes `workspace-links.db`. |
| `sync_status` | `workspace?` | Reports `last_ast_sha`, `last_summary_sha`, active/paused `sync_jobs`, stale notes count, and cloud sync state. |

---

## 7. Pluggable Extractor Architecture (v1)

Two Go interfaces decouple parsing from storage and sync:

```go
type SymbolExtractor interface {
    Languages() []string
    Extract(filePath string, content []byte) (ExtractResult, error)
}

type ContractExtractor interface {
    Name() string
    Matches(filePath string, language string) bool
    ExtractContracts(filePath string, content []byte, syms []Symbol) ([]Contract, error)
}
```

### v1 Built-In Support
* **TypeScript / JavaScript:** React components & hooks, Next.js App/Pages Router routes & Server Actions, Express / Fastify / NestJS routes, `fetch` / `axios` / tRPC / GraphQL client calls.
* **Go:** Packages, structs, interfaces, methods, `net/http`, Gin, Echo, Chi routes, `http.Client`, gRPC server/client stubs.
* **Python:** Modules, classes, functions, Django `urls.py` / DRF views / ORM models, FastAPI / Flask decorators, `requests` / `httpx` / Celery / Kafka handlers.
* **Protocol Specs (Language-Agnostic):** OpenAPI / Swagger, Protobuf (`.proto`), GraphQL (`.graphql`), SQL / Prisma schemas.

---

## 8. Embedded React Control Plane (`vecmesh ui`)

* Served locally by Go (`net/http`) with static assets bundled via `//go:embed`.
* **API Surface:**
  * `GET /api/workspaces`, `GET /api/workspaces/:ws/graph` — workspace overview & cross-repo graph JSON.
  * `GET /api/workspaces/:ws/events` (**SSE**) — live streaming sync worker progress, commit walk status, and token usage.
  * `POST /api/workspaces/:ws/sync`, `POST /api/workspaces/:ws/push`, `POST /api/workspaces/:ws/pull` — trigger background operations.
  * `GET/POST/PUT/DELETE /api/workspaces/:ws/notes` & `/links` — manage `agent_notes` (including `needs_review` triage) and manual cross-repo links.
  * `GET/PUT /api/config` & `/api/workspaces/:ws/config` — toggle cloud sync provider (`none | s3 | r2 | gcs | minio`) and machine LLM/embedding providers.
