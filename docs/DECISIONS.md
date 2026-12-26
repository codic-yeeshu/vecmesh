# Architecture Decision Records (ADRs)

This file captures every major architectural decision made during the design of **VecMesh**, including rejected alternatives and trade-offs. **Read this before proposing structural changes.**

---

### ADR-001: Single Binary in Go + Embedded SQLite (vs. External DB Stack)
* **Decision:** Build VecMesh as a single Go binary using embedded SQLite (`FTS5` + `sqlite-vec` + relational graph tables).
* **Alternatives Rejected:** PostgreSQL + `pgvector` + Neo4j (Docker Compose), Python daemon + Chroma/Qdrant.
* **Why:** An 8 GB laptop running an IDE, browser, and coding agent cannot spare 1–3 GB of RAM for background databases. Embedded SQLite delivers sub-5 ms local queries, single-file cloud snapshots, native multi-repo `ATTACH DATABASE`, and ~0 MB idle RAM.
* **Trade-off:** Native `tree-sitter` and `sqlite-vec` bindings require CGO; mitigated by building precompiled release binaries via GoReleaser in CI.

---

### ADR-002: Solo Multi-Machine First, Read-Only Team Pull Later
* **Decision:** Target solo developers working across multiple machines in v1, with clean read-only snapshot pulling for small teams later.
* **Alternatives Rejected:** Real-time multi-user read/write team server from Day 1.
* **Why:** Eliminates distributed write locks, auth servers, and server hosting costs while still delivering immediate multi-machine portability over plain S3/R2 buckets.
* **Trade-off:** Concurrent multi-developer writes to the same cloud bucket are deferred past v1.

---

### ADR-003: On-Demand `stdio` MCP + Detached Sync Worker (No Persistent Daemon)
* **Decision:** Run `vecmesh mcp` on-demand over `stdio` (spawned by the coding agent) and run `vecmesh sync` as a detached, `nice`-throttled background worker that exits when done (with an optional OS timer). `vecmesh ui` runs only when opened.
* **Alternatives Rejected:** Always-running `vecmeshd` background daemon polling git continuously.
* **Why:** Guarantees **0 MB idle RAM** and zero surprise background CPU spikes during calls or heavy local builds.
* **Trade-off:** Syncing is triggered explicitly (`vecmesh sync`), via git hook, or via an opt-in OS schedule rather than instantaneous push webhooks.

---

### ADR-004: Non-Invasive Local `origin/main` Sync (No CI Access Required)
* **Decision:** Sync locally via `git fetch origin main` and read blobs via `git show` or a hidden read-only worktree under `~/.vecmesh/`.
* **Alternatives Rejected:** Requiring GitHub Actions workflows on `main` merge, or indexing the developer's dirty working tree.
* **Why:** Developers on corporate repos frequently lack CI admin rights, yet already have git read access over SSH/VPN. Reading `origin/main` without touching the working tree keeps the index clean and never disturbs active feature branches.

---

### ADR-005: Pure `main` Index + Fast Local Drift Hint
* **Decision:** Keep the SQLite DB 100% synced to `origin/main` and append a fast (<20 ms) `git diff --name-only <indexed_sha>` drift hint to MCP responses instead of indexing uncommitted local branch changes.
* **Alternatives Rejected:** Per-branch SQLite delta overlay DBs or in-memory Tree-sitter re-parsing of dirty files on every query.
* **Why:** Current feature edits are already in the coding agent's active conversation context; a 1-line drift footer handles multi-chat feature branches at ~1% of the engineering complexity.

---

### ADR-006: Day-0 Snapshot Baseline + Two-Track Sync + Diff-Jump Fallback
* **Decision:** Onboard existing large repos (1,000+ commits) by indexing the current `origin/main` HEAD snapshot once (AST + bottom-up module summaries) plus a shallow window of the last ~20 merge commits. Going forward, run Track A (single AST/vector diff jump) + Track B (commit-by-commit merge summaries with a fallback diff-jump if >50 merges behind) under a configurable token/cost cap.
* **Alternatives Rejected:** Replaying git history from commit #1, or lazy-only summarization on first query.
* **Why:** Replaying 1,000+ historical commits wastes hours and tokens on deleted/rewritten code, while a snapshot baseline + shallow window gives immediate high-signal context at minimal cost.

---

### ADR-007: Machine-Local AI Providers + Explicit Embedding Space Isolation
* **Decision:** Store AI provider preferences and API keys in machine-local `~/.vecmesh/config.yaml` (freely swappable per machine). Default the API embedding profile to **`gemini-embedding-2` at `1536` dimensions** (configurable to `768` for ultra-compact workspaces or local Ollama models), and track `embedding_provider`, `embedding_model`, and `embedding_dims` inside each repo's `meta` table.
* **Why:** Summarization LLMs produce plain text and can be freely swapped per machine (e.g., Gemini API on an 8 GB MacBook, local Ollama on a desktop). Embedding vectors from different models live in incompatible coordinate spaces and cannot be mixed; isolating vectors in `chunks_vec` lets `vecmesh reembed` swap embedding models cleanly from stored `chunks.text` without re-parsing ASTs or re-summarizing features. Choosing `1536` dims hits the MRL quality ceiling while cutting SQLite file size, RAM footprint, scan latency, and cloud snapshot size in half compared to `3072`.

---

### ADR-008: Hybrid Cross-Repo Linking + Lazy SQLite `ATTACH`
* **Decision:** Keep one SQLite DB per repo (`data/<repo>.db`) and link microservices via `workspace-links.db` populated from (1) protocol specs (OpenAPI/Proto/GraphQL), (2) normalized Tree-sitter HTTP/queue patterns, (3) `workspace.yaml` URL/env overrides, and (4) chat-driven `link_repos` MCP calls. Cross-repo queries lazily `ATTACH DATABASE` read-only and detach afterward.
* **Alternatives Rejected:** One monolithic SQLite DB for all microservices, or purely LLM-guessed cross-repo edges.
* **Why:** Per-repo DBs stay small, fast to snapshot/sync independently, and cleanly isolated, while hybrid extraction + manual/chat overrides cover both documented specs and messy real-world REST calls.

---

### ADR-009: Self-Healing File-Pinned Agent Findings
* **Decision:** Expose a `save_finding` MCP tool that persists discoveries pinned to `(file_path, content_hash)`. During `vecmesh sync`, any finding whose pinned file hash changed on `main` is automatically flagged `needs_review` (and optionally re-verified against the diff).
* **Alternatives Rejected:** Unstructured free-form agent memory notes without code anchors.
* **Why:** Unanchored memory turns stale and poisons future agent chats. Content-hash pinning turns tribal knowledge into self-healing documentation.

---

### ADR-010: Split Derived Snapshots vs. Curated JSONL for Configurable Cloud Sync
* **Decision:** Make cloud sync toggleable per workspace (`none | s3 | r2 | gcs | minio`, default `none`), always compressed (`zstd`) and client-side encrypted (`age`). Store **derived snapshots** (`<repo>-<sha>.db.zst.age`, newest-SHA-wins) separately from **curated knowledge** (`notes.jsonl.age`, `links.jsonl.age`, merged by ID).
* **Alternatives Rejected:** Pushing a single monolithic `.db` containing both derived index and curated notes, or continuous WAL streaming (Litestream).
* **Why:** Splitting derived vs. curated state guarantees two machines syncing different commits or saving different findings never clobber each other's learned notes, and requires zero always-on replication daemon.

---

### ADR-011: Pure-Go Stdlib AWS SigV4 S3 Client + `klauspost/compress/zstd` + `filippo.io/age`
* **Decision:** Implement the S3-compatible `StorageProvider` (`s3 | r2 | gcs | minio`) using ~150 lines of Go stdlib `net/http` + `AWS4-HMAC-SHA256` (SigV4) path-style requests instead of importing `aws-sdk-go-v2`, paired with `github.com/klauspost/compress/zstd` and `filippo.io/age` for real `zstd` compression and X25519 `age` client-side encryption.
* **Alternatives Rejected:** Importing the full `aws-sdk-go-v2` + `aws-sdk-go-v2/service/s3` module graph (~20+ transitive packages) for 4 object operations (`Get`, `Put`, `Delete`), or shelling out to external `aws`/`age`/`zstd` binaries.
* **Why:** VecMesh only needs single-object `GET`/`PUT`/`DELETE` against S3-compatible endpoints. Stdlib SigV4 works uniformly across AWS S3, Cloudflare R2, GCS S3-interop, and MinIO, keeps the single binary lean and fast to compile, blocks cross-origin redirects (`http.ErrUseLastResponse`), and enables 100% offline socket-free `http.RoundTripper` unit tests.
* **Trade-off:** Multipart uploads (>5 GiB single-object S3 limit) are not needed for compact SQLite snapshots (bounded at 256 MiB); if multi-gigabyte snapshots are ever required, add multipart upload support later.

---

### ADR-012: Native GitHub Actions CGO Release Matrix (vs. GoReleaser OSS)
* **Decision:** Build and publish cross-platform single binaries (`darwin/arm64`, `darwin/amd64`, `linux/amd64`, `linux/arm64`) using native GitHub Actions runners (`.github/workflows/release.yml`) with `-ldflags` version injection, unified SHA-256 `checksums.txt`, manual `dry_run` dispatch, and a local `make release-snapshot` dry-run target — rather than GoReleaser OSS. Keep CI (`.github/workflows/ci.yml`) triggered only on `pull_request` to `main` (plus `workflow_dispatch`) so merged PRs never double-run CI.
* **Alternatives Rejected:** GoReleaser OSS on a single Linux runner with `osxcross` Docker cross-compilation, or paid GoReleaser Pro `--split`/`--merge`.
* **Why:** VecMesh depends on CGO (`mattn/go-sqlite3`, 4 Tree-sitter C grammars, and `sqlite-vec`) plus a Vite React SPA build (`//go:embed`). Compiling on native `macos-15`, `ubuntu-24.04`, and `ubuntu-24.04-arm` runners is 100% free, requires zero custom Docker cross-toolchains, lets native targets execute real binary smoke tests before publishing, and produces the exact `vecmesh_<version>_<os>_<arch>.tar.gz` + `checksums.txt` artifacts needed for a Homebrew tap formula later.
* **Trade-off:** Updating a Homebrew tap formula will be a small explicit workflow step (or separate PR) instead of GoReleaser's built-in `brews:` block.
