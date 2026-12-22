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
