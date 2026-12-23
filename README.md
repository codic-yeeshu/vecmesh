# VecMesh (`vecmesh`)

> Lightweight, local-first, cloud-portable codebase memory & cross-repo dependency mesh for AI coding agents.

VecMesh indexes your repositories against `origin/main` into compact per-repo SQLite databases (AST call graph + `FTS5` + `sqlite-vec` + LLM feature summaries + self-healing agent findings), links related microservices together, and exposes everything to AI coding agents over **MCP** with **0 MB idle RAM**.

---

## Documentation Map

Start here to understand the entire project in minutes:

| Document | Purpose |
| :--- | :--- |
| [AGENTS.md](./AGENTS.md) | Fast onboarding & non-negotiable rules for AI coding agents and contributors. |
| [docs/PRODUCT.md](./docs/PRODUCT.md) | Vision, problem statement, core differentiators, user workflows, and non-goals. |
| [docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md) | Full technical design: storage layout, SQLite schema, two-track sync, MCP tools, extractors, and embedded UI. |
| [docs/DECISIONS.md](./docs/DECISIONS.md) | Architecture Decision Records (ADR-001 to ADR-010) explaining *why* every major choice was made. |
| [docs/ROADMAP.md](./docs/ROADMAP.md) | Phased 4-milestone build plan with Definition of Done per milestone. |
| [docs/CONVENTIONS.md](./docs/CONVENTIONS.md) | Go + React codebase layout, RAM/performance budgets, and engineering standards. |
| [docs/JOURNEY.md](./docs/JOURNEY.md) | Commit-by-commit build log recording progress, learnings, and gotchas. |

---

## Status

**Phase:** Milestone 1 Complete (Core Local Engine + `stdio` MCP).  
Next up: **Milestone 2** — Gemini `gemini-embedding-2` + `sqlite-vec` hybrid RRF search, background feature/commit summarizer, and self-healing `save_finding` notes. See [docs/ROADMAP.md](./docs/ROADMAP.md).

### Quick Start (Milestone 1)

```bash
make build
./bin/vecmesh init my-workspace
./bin/vecmesh add /path/to/repo --role "Backend API"
./bin/vecmesh sync
./bin/vecmesh status
./bin/vecmesh mcp   # connect from your coding agent over stdio
```
