# AGENTS.md — VecMesh Agent & Contributor Harness

Read this file first before making any design or code changes in `vecmesh`.

## What Is VecMesh?

**VecMesh** (`vecmesh`) is a single-binary Go CLI + stdio MCP server + embedded React UI that gives AI coding agents instant, low-RAM, always-fresh context across single or multi-repo microservice codebases—synced non-invasively to `origin/main` without requiring CI access, with optional encrypted BYO cloud snapshots (`s3` / `r2` / `gcs` / `minio`).

## Required Reading Order

1. [docs/PRODUCT.md](./docs/PRODUCT.md) — Product goals, workflows, and explicit non-goals.
2. [docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md) — System design, SQLite schema, two-track sync, and MCP contracts.
3. [docs/DECISIONS.md](./docs/DECISIONS.md) — **Read before proposing architectural changes.** Documents ADR-001 through ADR-010 so settled decisions are not accidentally undone.
4. [docs/ROADMAP.md](./docs/ROADMAP.md) — Current milestone scope and acceptance criteria.
5. [docs/CONVENTIONS.md](./docs/CONVENTIONS.md) — Directory structure, coding style, testing, and RAM budgets.
6. [docs/JOURNEY.md](./docs/JOURNEY.md) — Recent commit history, context, and discovered gotchas.

## Architectural Non-Negotiables

Never violate these invariants without updating [docs/DECISIONS.md](./docs/DECISIONS.md) first:

1. **Zero Idle RAM:** `vecmesh mcp` runs on-demand over `stdio` (~20–40 MB active, 0 MB idle). Background sync runs in a detached low-priority worker (`nice`) that exits upon completion. Do not introduce Docker, Postgres, Neo4j, or always-on background daemons.
2. **Never Touch the User's Working Tree:** Syncing `origin/main` MUST use `git fetch origin main` + git object reads (`git show`) or a hidden read-only worktree under `~/.vecmesh/`. Never run `git checkout` or modify files in the user's active repo directory.
3. **Pure `main` Index + Drift Hint Only:** Do not index uncommitted local branch edits into the SQLite DB. Instead, append a lightweight (<20 ms) `git diff --name-only <indexed_sha>` drift footer to MCP responses.
4. **Split Derived vs. Curated Storage:** Derived code indexes (`<repo>.db`) are deterministic/reproducible and use newest-SHA-wins on cloud sync. Curated knowledge (`curated/notes.jsonl`, `curated/links.jsonl`) is append-only and merged by ID so multi-machine pushes never lose findings.
5. **Per-Repo Isolation + Lazy Federation:** Every repository owns its own SQLite file (`data/<repo>.db`). Cross-repo queries lazily `ATTACH DATABASE` via `workspace-links.db` and detach afterward.
6. **Embedding Space Isolation:** Never mix vectors from different embedding models in `chunks_vec`. Record `embedding_provider`, `embedding_model`, and `embedding_dims` in `meta`, degrade gracefully to `FTS5` + AST graph on mismatch, and re-embed only via explicit `vecmesh reembed`.
7. **Cloud Sync Is Always Optional & Encrypted:** Default workspace sync provider is `none` (100% local). Any cloud push MUST compress (`zstd`) and client-side encrypt (`age`) before upload.
8. **Single Binary Distribution:** The React control plane (`vecmesh ui`) compiles to static assets embedded inside the Go binary via `//go:embed`. End users must never need Node.js installed.

## Harness Rules for Every Task & Commit

* **Stay inside the active milestone** in [docs/ROADMAP.md](./docs/ROADMAP.md) unless explicitly asked to pull work forward.
* **Update `docs/JOURNEY.md` on every meaningful commit** (append a concise entry with date, commit SHA/title, what changed, why, and any gotchas uncovered).
* **Log new trade-offs in `docs/DECISIONS.md`** whenever you introduce a new dependency, schema change, or protocol choice.
* **Keep MCP responses compact and citation-backed:** Every code/context result must include exact `file:line` references and indexed `main` commit SHA so agents verify live files before editing.
