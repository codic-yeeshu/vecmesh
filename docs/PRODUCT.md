# VecMesh — Product Specification

## 1. The Problem

When working with AI coding agents on a medium-to-large production codebase, every new conversation starts from zero:

1. **Repeated Cold Starts:** Agents repeatedly run broad `grep`/`find` scans and read dozens of files just to re-learn how a feature works, burning tokens and wall-clock time.
2. **Missing Blast-Radius Visibility:** Even within one repo—and especially across connected frontend, backend, and microservices—agents struggle to see downstream callers, API consumers, queues, and side effects.
3. **Lost Tribal Knowledge:** Valuable discoveries made during one chat (business invariants, subtle quirks, cross-service contracts) vanish when the conversation closes.
4. **CI & Privacy Barriers:** Many developers work on private company repositories where they do not have CI/GitHub Actions admin access, cannot ship source code to third-party SaaS indexers, and cannot spare gigabytes of RAM for Dockerized vector/graph databases on an 8 GB laptop.

---

## 2. What VecMesh Is

**VecMesh** (`vecmesh`) is a single-binary, local-first codebase intelligence engine and MCP server that gives AI coding agents instant, structured, always-fresh project memory.

### Core Capabilities

1. **Whole-Project Context Synced to `origin/main` (No CI Required):**
   * Onboards existing repos (even with 1,000+ commits) via a fast **Day-0 Snapshot Baseline** at `origin/main` HEAD plus a shallow recent history window—never replaying from commit #1.
   * Updates incrementally in a low-priority background worker using your local git credentials without ever touching your active working branch.
2. **Hybrid Code Intelligence (Structure + Semantics + Intent):**
   * **Tree-sitter AST & Call Graph:** Deterministic symbols, callers, imports, and impact paths (free, instant, offline).
   * **Hybrid Search (`FTS5` + `sqlite-vec`):** Fast keyword + semantic retrieval in milliseconds inside embedded SQLite.
   * **Living Feature & Commit Memory:** Background LLM summaries capturing *why* features work the way they do and what recent merges changed.
3. **Self-Healing Agent Findings:**
   * Agents (and developers) save verified non-obvious discoveries via `save_finding`, pinned to file content hashes. When `main` modifies those files later, VecMesh automatically flags or re-verifies the note so knowledge never rots.
4. **Connected Multi-Repo Microservice Mesh:**
   * Groups related repositories (e.g., `web-app`, `order-api`, `billing-svc`) into a **workspace**.
   * Keeps each repo in its own compact SQLite DB and links them via an extracted + chat-editable **Cross-Repo Contract Graph** (REST/OpenAPI, GraphQL, gRPC, queues, shared DBs).
5. **Local Speed + Configurable Encrypted Cloud Portability:**
   * Runs 100% locally by default (`sync.provider: none`).
   * Toggleable per workspace to sync compressed (`zstd`), client-side encrypted (`age`) snapshots to BYO object storage (**AWS S3, Cloudflare R2, GCS, MinIO**) so setting up a new machine takes seconds.
6. **Lightweight & Configurable AI Layer:**
   * ~20–40 MB active MCP RAM, **0 MB idle RAM**.
   * Summarization LLM (Gemini / OpenAI / Anthropic / local Ollama) is freely swappable per machine anytime. Embedding provider (API or local Ollama) is configurable per machine/workspace with targeted `vecmesh reembed`.

---

## 3. How VecMesh Differs From Existing Tools

| Capability | Typical Local Code-Graph MCPs | Hosted SaaS Indexers | **VecMesh** |
| :--- | :--- | :--- | :--- |
| Low RAM / Zero Docker | Yes | N/A (cloud) | **Yes (single Go binary + SQLite)** |
| No CI / GitHub Admin Needed | Partial (often indexes dirty branch) | No (needs GitHub app) | **Yes (non-invasive `git fetch origin main`)** |
| "Why" & Feature Evolution | No (AST only) | Partial | **Yes (Two-Track AST + commit summaries)** |
| Self-Healing Agent Notes | No | No | **Yes (hash-pinned auto-staleness)** |
| Modular Multi-Repo Mesh | Weak / Monolithic | Paid enterprise | **Yes (per-repo SQLite + lazy `ATTACH`)** |
| Portable Without Vendor Lock-In | No (trapped on 1 laptop) | No (vendor cloud) | **Yes (toggleable encrypted BYO S3/R2)** |

---

## 4. Target Users

* **Primary (v1):** Individual software engineers working with AI coding agents across 1–10+ production repos (especially multi-service frontend/backend/microservice stacks) who switch machines or work on memory-constrained laptops (e.g., 8 GB MacBook) and corporate repos without CI admin rights.
* **Secondary (v1.1+):** Small engineering teams sharing read-only encrypted index snapshots and curated findings via a team S3/R2 bucket.

---

## 5. Core CLI & Agent Workflows

```bash
# 1. Create a workspace & register repos
vecmesh init acme-platform
vecmesh add ~/work/web-app --role "Next.js customer storefront"
vecmesh add ~/work/order-api --role "Go REST API for checkout & orders"
vecmesh add ~/work/billing-svc --role "Python FastAPI Stripe billing worker"

# 2. Build Day-0 baseline / catch up from origin/main in background (working tree untouched)
vecmesh sync

# 3. Connect your coding agent via stdio MCP
vecmesh mcp

# 4. Optional: enable encrypted cloud sync anytime (switchable later)
vecmesh config set sync.provider r2 --bucket r2://my-vecmesh/acme-platform
vecmesh push      # upload snapshots + merged curated notes/links
vecmesh pull      # restore workspace on another machine in seconds

# 5. Optional: open the embedded React control plane
vecmesh ui

# 6. Switch embedding provider later without re-parsing or re-summarizing
vecmesh reembed
```

---

## 6. Explicit Non-Goals (v1)

To keep VecMesh focused, fast, and shippable:

* **Not a code editor or coding agent itself** — VecMesh is the memory & map layer that plugs into existing agents (Antigravity, Claude Code, Cursor, Windsurf, Codex).
* **Not an always-running heavy daemon or hosted SaaS** — No centralized VecMesh cloud server, no Docker Compose stack.
* **Not indexing 150 languages on Day 1** — v1 nails TypeScript/JS, Go, Python, and common web/API frameworks deeply behind a pluggable extractor interface.
* **Not indexing uncommitted local feature-branch edits** — `main` stays the clean source of truth; local drift is surfaced via fast metadata hints.
* **Not real-time multi-user collaborative editing** — v1 optimizes for solo multi-machine + small-team snapshot pull, avoiding distributed locking infrastructure.
