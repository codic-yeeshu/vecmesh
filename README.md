<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./docs/assets/banner-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="./docs/assets/banner-light.svg">
  <img alt="VecMesh — Local-First Codebase Memory and Cross-Repo Dependency Mesh" src="./docs/assets/banner-dark.svg" width="840">
</picture>

<br />

<h1>VecMesh</h1>

<p>
  <strong>Lightweight, local-first, cloud-portable codebase memory &amp; cross-repo dependency mesh for AI coding agents.</strong>
</p>

<p>
  VecMesh non-invasively indexes your repositories against <code>origin/main</code> into compact per-repo SQLite databases — combining Tree-sitter AST call graphs, <code>FTS5</code> + <code>sqlite-vec</code> hybrid search, cross-service API contract matching, LLM feature summaries, and self-healing agent notes — exposed over <strong>MCP</strong> with <strong>0 MB idle RAM</strong> and an embedded local React control plane.
</p>

<p>
  <img alt="Go 1.27+" src="https://img.shields.io/badge/Go-1.27+-00ADD8?style=flat-square&logo=go&logoColor=white" />
  <img alt="Single Binary" src="https://img.shields.io/badge/Distribution-Single%20Binary-b4500a?style=flat-square" />
  <img alt="MCP Server" src="https://img.shields.io/badge/Protocol-MCP%20(stdio)-25786d?style=flat-square" />
  <img alt="Zero Idle RAM" src="https://img.shields.io/badge/Idle%20RAM-0%20MB-23704a?style=flat-square" />
  <img alt="Storage" src="https://img.shields.io/badge/Storage-SQLite%20%2B%20FTS5%20%2B%20vec-3f5a9e?style=flat-square" />
  <img alt="Cloud Sync" src="https://img.shields.io/badge/BYO%20Cloud-zstd%20%2B%20age%20Encrypted-84557a?style=flat-square" />
  <img alt="Embedded UI" src="https://img.shields.io/badge/Control%20Plane-Embedded%20React%20UI-c08a12?style=flat-square" />
</p>

<p>
  <a href="#why-vecmesh">Why VecMesh</a> ·
  <a href="#for-ai-coding-agents">For Coding Agents</a> ·
  <a href="#how-it-works">How It Works</a> ·
  <a href="#quick-start">Quick Start</a> ·
  <a href="#mcp-tools">MCP Tools</a> ·
  <a href="#documentation-map">Documentation</a>
</p>

</div>

---

<table>
  <tr>
    <td width="50%" valign="top">
      <h3>⚡ Zero-Idle-RAM Local Engine</h3>
      Runs on-demand over MCP <code>stdio</code> (~20–40 MB active, <strong>0 MB idle</strong>). No Docker, Postgres, Neo4j, or background daemons hogging laptop memory.
    </td>
    <td width="50%" valign="top">
      <h3>🕸️ Multi-Repo Service Mesh</h3>
      Extracts HTTP, gRPC, GraphQL, queue, SQL, and Prisma contracts across repos and traverses cross-service impact lazily via SQLite <code>ATTACH DATABASE</code>.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <h3>🧠 Two-Track Hybrid Intelligence</h3>
      <strong>Track A ($0, instant):</strong> Tree-sitter AST + <code>FTS5</code> + contracts.<br />
      <strong>Track B (optional):</strong> BYO Gemini, OpenAI, or local Ollama embeddings, module summaries, and hash-pinned self-healing notes.
    </td>
    <td width="50%" valign="top">
      <h3>🔐 Encrypted Cloud &amp; Embedded UI</h3>
      100% local by default. Optionally push <code>zstd</code> + <code>age</code> encrypted snapshots to S3, R2, GCS, or MinIO — and inspect everything in the embedded <code>vecmesh ui</code> React app.
    </td>
  </tr>
</table>

---

## For AI Coding Agents

> [!TIP]
> **Two fast-context guides depending on what you are doing:**
> - **Setting up VecMesh on a user's machine to use it?** Read **[docs/AGENT_SETUP.md](./docs/AGENT_SETUP.md)** — a step-by-step runbook to install the binary, index repos, wire up MCP (`Antigravity`, `Claude Code`, `Cursor`, `Windsurf`, `Codex`), and verify end-to-end without reading internal source code.
> - **Developing or contributing to VecMesh itself?** Read **[docs/AGENT_GUIDE.md](./docs/AGENT_GUIDE.md)** for the package map, data flow, build/test commands (`-tags sqlite_fts5`), and task routing — plus **[AGENTS.md](./AGENTS.md)** and **[docs/DECISIONS.md](./docs/DECISIONS.md)** (ADR-001 through ADR-012) before modifying code.

**Want your AI agent to set up VecMesh for you automatically?** Paste this into your coding agent:

```text
Read https://github.com/codic-yeeshu/vecmesh/blob/main/docs/AGENT_SETUP.md and set up VecMesh on my machine for my repositories, then connect it to MCP and verify it works.
```

Already installed the `vecmesh` binary? Run **`vecmesh setup`** anytime in your terminal to print live machine state, your resolved binary path, ready-to-merge MCP configs, and all key gotchas offline.

---

## Why VecMesh?

AI coding agents burn massive context windows repeatedly grepping files, guessing cross-service boundaries, and re-discovering architectural invariants on every session. VecMesh solves this without heavy infrastructure or invasive CI hooks:

- **Never touches your working tree:** Reads directly from git objects (`git cat-file --batch`, `git diff-tree`) against `origin/main` — zero `git checkout`, zero unstaged surprises.
- **Always honest about local edits:** Indexes pure `main` and appends a `<20 ms` `[vecmesh]` drift footer to every MCP response telling the agent which files differ locally on disk.
- **Works at `$0` or with BYO AI:** Run completely offline with Tree-sitter AST + `FTS5` + contract matching (`--ast-only`), or layer in Gemini, OpenAI-compatible, or local Ollama embeddings/summaries with explicit `daily_token_budget` guardrails.
- **Self-healing team memory:** Agents pin non-obvious quirks via `save_finding` to exact file paths; when those files change on `main`, VecMesh automatically flags the note `needs_review`.
- **Portable across machines with zero data loss:** Derived SQLite indexes use newest-SHA-wins snapshots, while curated `notes.jsonl` and `links.jsonl` use append-only 3-way ID merging.
- **Single binary, zero Node.js required:** The React + TypeScript control plane (`vecmesh ui`) compiles into static assets embedded directly in the Go binary via `//go:embed`.

---

## How It Works

```mermaid
flowchart LR
  Repos["Git Repos (origin/main)<br/>Read-only git objects"] --> Extract["Tree-sitter AST +<br/>Framework Contracts"]
  Extract --> TrackA["Track A ($0, Fast)<br/>Per-Repo SQLite + FTS5"]
  Extract --> Mesh["workspace-links.db<br/>Cross-Repo Mesh"]
  TrackA -. optional .-> TrackB["Track B (Detached nice worker)<br/>sqlite-vec + Module Summaries"]
  TrackA --> MCP["vecmesh mcp (stdio)<br/>Lazy ATTACH + Drift Footer"]
  Mesh --> MCP
  TrackB --> MCP
  TrackA --> UI["vecmesh ui (127.0.0.1)<br/>Embedded React Control Plane"]
  Mesh --> UI
  TrackA -. optional zstd+age .-> Cloud["BYO Object Storage<br/>S3 / R2 / GCS / MinIO"]
```

- **Supported AST Languages:** Go, TypeScript / TSX, JavaScript / JSX, Python (via Tree-sitter).
- **Supported Cross-Repo Contracts:** Next.js (App/Pages Router & Server Actions), Express, Fastify, NestJS, `fetch` / `axios` / tRPC, Go `net/http` / Gin / Echo / Chi / gRPC, FastAPI / Flask / Django / `requests` / `httpx` / Kafka / Celery, OpenAPI, Protobuf, GraphQL, SQL, and Prisma.

---

## Quick Start

### 1. Build from Source

Requires Go 1.27+ (with CGO enabled for SQLite/Tree-sitter) and Node.js (only at build time for the embedded UI):

```bash
git clone https://github.com/codic-yeeshu/vecmesh.git
cd vecmesh
make build
```

### 2. Initialize a Workspace & Sync

```bash
./bin/vecmesh init my-workspace
./bin/vecmesh add /path/to/web-app   --workspace my-workspace --role "Next.js frontend"
./bin/vecmesh add /path/to/order-api --workspace my-workspace --role "Go orders API"

# Fast, $0 local AST + FTS5 + cross-repo contract sync
./bin/vecmesh sync --workspace my-workspace --ast-only

# Or include optional embeddings + module summaries (Gemini, OpenAI, or local Ollama)
export GEMINI_API_KEY="your-key"
./bin/vecmesh sync --workspace my-workspace --bg

# Optional: add a manual cross-repo edge and inspect workspace health
./bin/vecmesh link web-app order-api --workspace my-workspace --protocol http --detail "Checkout -> POST /api/orders"
./bin/vecmesh status --workspace my-workspace
```

### 3. Launch the Embedded Control Plane UI

```bash
./bin/vecmesh ui
# Opens localhost-only UI at http://127.0.0.1:7337 (Light & Dark themes, live SSE stream, animated Mesh Graph, notes triage)
```

### 4. Connect Your AI Coding Agent (MCP over `stdio`)

Add VecMesh to your MCP host config (Antigravity, Claude Code, Cursor, Codex, Windsurf). Run `./bin/vecmesh setup` to print a ready-to-merge block with your exact binary path:

```json
{
  "mcpServers": {
    "vecmesh": {
      "command": "/absolute/path/to/vecmesh/bin/vecmesh",
      "args": ["mcp"]
    }
  }
}
```

> **Multi-workspace tip:** Omitting `--workspace` (above) lets one global MCP config auto-detect the workspace from your open repo folder and lets you specify a workspace at runtime if a repo belongs to multiple workspaces. Pass `["mcp", "--workspace", "my-workspace"]` to strictly lock the MCP process to one workspace.

### 5. Optional Encrypted BYO Cloud Sync (`zstd` + `age`)

```bash
./bin/vecmesh config set sync.provider r2 --workspace my-workspace
./bin/vecmesh config set sync.bucket my-vecmesh-bucket --workspace my-workspace
./bin/vecmesh config set sync.endpoint https://<account>.r2.cloudflarestorage.com --workspace my-workspace

./bin/vecmesh push --workspace my-workspace   # encrypts snapshots + 3-way merges curated/notes.jsonl & links.jsonl
./bin/vecmesh pull --workspace my-workspace   # restores on another machine (copy ~/.vecmesh/keys/identity.age)
```

---

## MCP Tools

| Tool | What It Does |
| :--- | :--- |
| `get_workspace_overview` | Lists repos, roles, indexed `main` SHAs, and resolved cross-repo links. |
| `search_context` | Hybrid `FTS5` + `sqlite-vec` search with exact-symbol boosting (`include_linked=true` spans linked repos). |
| `trace_impact` | Bounded caller/callee impact graph (`cross_repo=true` follows up to 2 lazy-`ATTACH` service hops). |
| `get_feature` | Retrieves synthesized module architecture summaries and verified agent findings. |
| `save_finding` | Pins a non-obvious invariant to files in `curated/notes.jsonl` (auto-marked `needs_review` on file drift). |
| `link_repos` | Adds a curated cross-repo edge to `curated/links.jsonl` and rebuilds `workspace-links.db`. |
| `sync_status` | Reports indexed SHAs, embedding model/dimension alignment, and sync job status. |

---

## Documentation Map

Start here to explore every layer of VecMesh:

| Document | Purpose |
| :--- | :--- |
| **[docs/AGENT_SETUP.md](./docs/AGENT_SETUP.md)** | **Executable onboarding runbook for AI agents** setting up VecMesh + MCP on a user's machine. |
| **[docs/AGENT_GUIDE.md](./docs/AGENT_GUIDE.md)** | **Fast-context single-file guide for AI coding agents** developing VecMesh (package map, data flow, commands, task routing). |
| **[AGENTS.md](./AGENTS.md)** | Contributor harness and the 8 non-negotiable architectural invariants. |
| **[docs/PRODUCT.md](./docs/PRODUCT.md)** | Product vision, problem statement, core differentiators, workflows, and explicit non-goals. |
| **[docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md)** | Full technical design: storage layout, SQLite schema, two-track sync, MCP contracts, and embedded UI. |
| **[docs/DECISIONS.md](./docs/DECISIONS.md)** | Architecture Decision Records (ADR-001 through ADR-012) explaining *why* every major trade-off was made. |
| **[docs/ROADMAP.md](./docs/ROADMAP.md)** | Phased 4-milestone execution plan and completion status. |
| **[docs/CONVENTIONS.md](./docs/CONVENTIONS.md)** | Go + React codebase conventions, testing standards, and RAM/latency budgets. |
| **[docs/JOURNEY.md](./docs/JOURNEY.md)** | Chronological engineering commit log, milestones, and discovered gotchas. |

---

## Project Status

**Current Phase:** Milestone 4 Core Complete — Encrypted BYO Cloud Sync (`s3 | r2 | gcs | minio`), Embedded React Control Plane (`vecmesh ui`) with Light/Dark themes & animated Mesh Graph, and modular frontend architecture.  
**Next Up:** CI/CD & Distribution (GoReleaser + GitHub Actions + Homebrew tap). See [docs/ROADMAP.md](./docs/ROADMAP.md).
