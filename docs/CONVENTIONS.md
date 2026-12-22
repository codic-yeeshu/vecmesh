# VecMesh — Engineering & Coding Conventions

Standards and guardrails for humans and AI coding agents contributing to VecMesh.

---

## 1. Repository Layout

```text
vecmesh/
├── AGENTS.md                   # Agent onboarding & architectural invariants
├── README.md                   # Project overview
├── docs/                       # Product, Architecture, ADRs, Roadmap, Journey
├── cmd/
│   └── vecmesh/                # CLI entrypoint (Cobra or clean flag router)
├── internal/
│   ├── config/                 # Machine config (~/.vecmesh/config.yaml) & workspace.yaml
│   ├── git/                    # Non-invasive git fetch, diff, rev-list, blob reader
│   ├── store/                  # SQLite per-repo DB, migrations, FTS5, sqlite-vec, lazy ATTACH
│   ├── extract/                # SymbolExtractor & ContractExtractor interfaces + language adapters
│   ├── ai/                     # Pluggable Embedder & Summarizer (Gemini, OpenAI, Ollama)
│   ├── sync/                   # Two-track sync engine, resumable job worker, staleness re-verifier
│   ├── mesh/                   # Cross-repo contract matching & workspace-links.db builder
│   ├── curated/                # JSONL append/merge logic for notes.jsonl & links.jsonl
│   ├── cloud/                  # S3/R2/GCS/MinIO adapter, zstd compression, age encryption
│   ├── mcp/                    # stdio MCP server, tool handlers, local drift footer
│   └── ui/                     # REST + SSE handlers + //go:embed React dist assets
├── web/                        # React + TypeScript + Vite source for embedded control plane
└── testdata/                   # Fixture mini-repos (TS/Go/Python + cross-repo contracts)
```

---

## 2. Go Engineering Standards

* **Explicit Errors with Context:** Always wrap errors with `fmt.Errorf("sync %s: %w", repo, err)`. Never silently swallow errors.
* **Context Propagation:** Pass `context.Context` through all git, SQLite, AI API, and cloud operations so Ctrl-C / timeouts cancel cleanly and checkpoint state.
* **SQLite Hygiene:**
  * Always enable `PRAGMA foreign_keys = ON;`, `PRAGMA journal_mode = WAL;`, and `PRAGMA busy_timeout = 5000;`.
  * Wrap multi-table file updates (e.g., deleting old symbols/chunks and inserting new ones for a changed file) in a single transaction so crashes never leave half-indexed files.
  * Open DBs in **read-only mode** inside `vecmesh mcp` except when executing explicit write tools (`save_finding`, `link_repos`).
  * Keep schema migrations strictly versioned and forward-compatible via `meta.schema_version`.
* **Memory Discipline:**
  * Stream files during indexing rather than loading whole repositories into memory.
  * Batch embedding API calls (e.g., 32–100 chunks per request) and release buffers promptly.
  * Always `DETACH DATABASE` linked repo DBs immediately after cross-repo MCP queries finish.

---

## 3. Ignore & Security Hygiene

* Always honor `.gitignore` plus a default ignore list (`.git/`, `node_modules/`, `vendor/`, `dist/`, `build/`, `.next/`, `__pycache__/`, `*.lock`, `package-lock.json`, minified bundles, binaries, files > 512 KB).
* Support an optional `.vecmeshignore` per repository.
* **Never index secret files:** Hard-exclude `.env`, `.env.*`, `*.pem`, `*.key`, `id_rsa*`, `credentials.json`, and `*.age` keys regardless of `.gitignore`.
* **Never upload machine-local files:** `~/.vecmesh/config.yaml` and `~/.vecmesh/keys/identity.age` must never leave the local machine.

---

## 4. Testing Expectations

* **Unit tests** for every extractor (Tree-sitter symbol/edge/contract fixtures in `testdata/`), URL normalizer, JSONL 3-way merger, and drift detector.
* **Integration tests** using real temporary git repositories (`git init`, commits, merges, renames, deletes) to prove:
  * Non-invasive sync never alters uncommitted working-tree files.
  * Deleted/renamed files leave zero orphaned symbols, chunks, or vectors.
  * `agent_notes` pinned to modified files flip to `needs_review` automatically.
  * Multi-repo `trace_impact(cross_repo=true)` resolves cross-service edges accurately.
* Run `go test ./...` before every commit.

---

## 5. Commit & Journey Log Convention

* Use concise, imperative commit messages prefixed by scope, e.g.:
  * `feat(git): implement non-invasive origin/main blob reader`
  * `fix(store): purge orphaned FTS5 rows on file rename`
  * `docs(adr): record SQLite WAL configuration choice`
* **Mandatory:** Append a brief summary entry to [docs/JOURNEY.md](./JOURNEY.md) on every meaningful commit or completed milestone step.
