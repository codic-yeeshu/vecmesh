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

**Phase:** Milestone 4 Core Complete (Encrypted BYO Cloud Sync `s3|r2|gcs|minio` + Embedded React Control Plane `vecmesh ui`).  
Next up: CI/CD & Distribution (GoReleaser + GitHub Actions + Homebrew tap). See [docs/ROADMAP.md](./docs/ROADMAP.md).

### Quick Start

```bash
make build
./bin/vecmesh init my-workspace
./bin/vecmesh add /path/to/web-app --role "Next.js frontend"
./bin/vecmesh add /path/to/order-api --role "Go orders API"
export GEMINI_API_KEY="your-key"   # optional; omit or use ollama for 100% local FTS5/embeddings
./bin/vecmesh sync --bg            # AST + contracts + workspace-links.db + background AI stages
./bin/vecmesh link web-app order-api --protocol http --detail "Checkout -> POST /api/orders"
./bin/vecmesh status
./bin/vecmesh ui                   # open embedded React control plane at http://127.0.0.1:7337
./bin/vecmesh mcp                  # connect from your coding agent over stdio

# Optional encrypted BYO cloud sync (zstd + age)
./bin/vecmesh config set sync.provider r2
./bin/vecmesh config set sync.bucket my-vecmesh-bucket
./bin/vecmesh config set sync.endpoint https://<account>.r2.cloudflarestorage.com
./bin/vecmesh push                 # push encrypted snapshots + 3-way merged curated JSONL
./bin/vecmesh pull                 # restore on another machine (copy ~/.vecmesh/keys/identity.age)
```
