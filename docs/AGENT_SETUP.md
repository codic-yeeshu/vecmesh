# VecMesh — AI Agent Setup & Integration Runbook

> **Who this file is for:** Any AI coding agent (Antigravity, Claude Code, Cursor, Codex, Windsurf) asked by a user to **install, configure, and connect VecMesh on their machine**.
>
> You do **not** need to read VecMesh's Go/React source code or architecture docs to set it up. Follow Steps 0–5 below in order.
>
> **Tip:** Once the `vecmesh` binary is installed, you can also run **`vecmesh setup`** in the terminal at any time to print live machine state, the resolved absolute binary path, ready-to-merge MCP configs, and key gotchas offline.
>
> *(If you are instead developing or modifying the VecMesh codebase itself, read [docs/AGENT_GUIDE.md](./AGENT_GUIDE.md) and [AGENTS.md](../AGENTS.md).)*

---

## Safety Rules for Agents Running This Setup

1. **Never overwrite existing MCP configs:** Always read and **merge** the `vecmesh` server entry into the user's existing MCP config file.
2. **Never commit or expose secrets:** Never print, log, or commit `GEMINI_API_KEY`, `OPENAI_API_KEY`, cloud S3/R2 credentials, or `~/.vecmesh/keys/identity.age`.
3. **Never modify the user's git working trees:** VecMesh reads `origin/main` (or the configured branch) non-invasively; do not run `git checkout` in the user's project repos.
4. **Always use an absolute binary path** in MCP configs (`which vecmesh`) so GUI IDEs with minimal `PATH` can spawn `vecmesh mcp`.

---

## Step 0 — Ask the User Before Starting

If the user has not already provided these, ask concisely (one short message) before running setup commands:

1. **Workspace name** (e.g., `acme`, `my-app`).
2. **Repository path(s)** to index (plus branch name if not `main`, and a 3–6 word role for each repo, e.g., `"Next.js frontend"`, `"Go orders API"`).
3. **AI mode:**
   - **`$0` Local AST + FTS5 only** (zero API keys, instant, works offline — recommended default if unsure), **or**
   - **Hybrid AI (Vectors + Module Summaries):** Gemini (`GEMINI_API_KEY`), OpenAI-compatible (`OPENAI_API_KEY`), or local Ollama (`OLLAMA_HOST`).
4. **Which coding agent(s) to connect over MCP** (Antigravity, Claude Code, Cursor, Windsurf, Codex).
5. **Cloud sync?** Default is `none` (100% local). Only configure S3/R2/GCS/MinIO if the user explicitly wants multi-machine encrypted sync.

---

## Step 1 — Install the Single `vecmesh` Binary

Check if `vecmesh` is already installed (`command -v vecmesh && vecmesh version`). If not, use **Option A** (prebuilt binary) or **Option B** (build from source).

### Option A — Download Prebuilt Release Binary (Fastest, No Go/Node Needed)

Supported targets on GitHub Releases: `darwin/arm64`, `darwin/amd64`, `linux/amd64`, `linux/arm64`.

```bash
OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
esac

# Fetch latest release tag (requires curl or gh)
TAG="$(curl -fsSL https://api.github.com/repos/codic-yeeshu/vecmesh/releases/latest | grep '"tag_name"' | head -n1 | cut -d'"' -f4)"

# If no release is published yet (TAG is empty), fall back to Option B below.
TMPDIR="$(mktemp -d)"
curl -fsSL "https://github.com/codic-yeeshu/vecmesh/releases/download/${TAG}/vecmesh_${TAG}_${OS}_${ARCH}.tar.gz" -o "${TMPDIR}/vecmesh.tar.gz"
curl -fsSL "https://github.com/codic-yeeshu/vecmesh/releases/download/${TAG}/checksums.txt" -o "${TMPDIR}/checksums.txt"

# Verify SHA-256 checksum
(cd "$TMPDIR" && grep "vecmesh_${TAG}_${OS}_${ARCH}.tar.gz" checksums.txt | sed "s/vecmesh_${TAG}_${OS}_${ARCH}.tar.gz/vecmesh.tar.gz/" | (command -v sha256sum >/dev/null && sha256sum -c - || shasum -a 256 -c -))

# Install binary onto PATH
tar -xzf "${TMPDIR}/vecmesh.tar.gz" -C "$TMPDIR" vecmesh
mkdir -p "$HOME/.local/bin"
mv "${TMPDIR}/vecmesh" "$HOME/.local/bin/vecmesh"
chmod +x "$HOME/.local/bin/vecmesh"
rm -rf "$TMPDIR"

"$HOME/.local/bin/vecmesh" version
```

Ensure `$HOME/.local/bin` is on the user's `PATH` (or install into `/usr/local/bin/vecmesh` if writable).

### Option B — Build from Source (Fallback if No Prebuilt Release Exists Yet)

Requires **Go 1.27+** (with CGO enabled) and **Node.js** (build-time only; end binary has zero Node dependency).

```bash
git clone https://github.com/codic-yeeshu/vecmesh.git /tmp/vecmesh-src
cd /tmp/vecmesh-src
npm --prefix web ci
make build
mkdir -p "$HOME/.local/bin"
cp bin/vecmesh "$HOME/.local/bin/vecmesh"
chmod +x "$HOME/.local/bin/vecmesh"
"$HOME/.local/bin/vecmesh" version
```

> **Note:** Always build with `make build` (not bare `go build`) so the embedded React UI is compiled and `-tags sqlite_fts5` is set.

---

## Step 2 — Initialize Workspace & Register Repositories

```bash
VECMESH="$(command -v vecmesh || echo "$HOME/.local/bin/vecmesh")"

"$VECMESH" init <workspace>

# Register one or more local git repositories:
"$VECMESH" add /abs/path/to/repo-a --workspace <workspace> --role "Short role description"
"$VECMESH" add /abs/path/to/repo-b --workspace <workspace> --branch main --role "Short role description"
```

### Optional — Configure Machine AI Providers (Skip for `$0` AST + FTS5 Mode)

VecMesh defaults to Gemini (`gemini-embedding-2` @ `1536` dims + `gemini-3.5-flash-lite`) when `GEMINI_API_KEY` is present in the environment. To switch providers or set a daily token cap:

```bash
# Example: Local Ollama (100% offline vectors + summaries)
"$VECMESH" config set ai.embedding_provider ollama
"$VECMESH" config set ai.embedding_model nomic-embed-text
"$VECMESH" config set ai.embedding_dims 768
"$VECMESH" config set ai.summarizer_provider ollama
"$VECMESH" config set ai.summarizer_model llama3.2

# Example: OpenAI-compatible API
"$VECMESH" config set ai.embedding_provider openai
"$VECMESH" config set ai.embedding_model text-embedding-3-small
"$VECMESH" config set ai.embedding_dims 1536
"$VECMESH" config set ai.summarizer_provider openai
"$VECMESH" config set ai.summarizer_model gpt-4o-mini

# Example: Disable AI stages permanently ($0 AST + FTS5 only)
"$VECMESH" config set ai.embedding_provider none
"$VECMESH" config set ai.summarizer_provider none

# Optional daily token budget guardrail (0 = unlimited)
"$VECMESH" config set policy.daily_token_budget 200000 --workspace <workspace>
```

API keys are read from environment variables (`GEMINI_API_KEY`, `OPENAI_API_KEY`, `OLLAMA_HOST`) — never written to `config.yaml`.

---

## Step 3 — Run the Initial Sync

```bash
# Fast $0 local AST + FTS5 + cross-repo contracts + workspace-links.db:
"$VECMESH" sync --workspace <workspace> --ast-only

# OR full sync (Track A AST + detached low-priority Track B embeddings & module summaries):
"$VECMESH" sync --workspace <workspace> --bg
```

> If a local repo has no `origin` remote (or the user is offline), add `--no-fetch`.

Check indexing results:

```bash
"$VECMESH" status --workspace <workspace>
```

---

## Step 4 — Connect `vecmesh mcp` to the User's Coding Agent

Resolve the exact binary path first (`VECMESH_BIN="$(command -v vecmesh || echo "$HOME/.local/bin/vecmesh")"`), or run `"$VECMESH_BIN" setup` to print ready-to-merge configs with the resolved path filled in.

**Recommended (Unpinned Global Config — `"args": ["mcp"]`):**
- Works across multiple parallel sessions on different projects: auto-detects the workspace from the open folder (`cwd`).
- If a repo belongs to 2+ workspaces (or the user chats outside a repo), VecMesh never guesses alphabetically — all 7 MCP tools accept an optional `workspace` parameter so the user can tell the agent which workspace to target at runtime.

**Optional (Strictly Pinned Config — `"args": ["mcp", "--workspace", "<workspace>"]`):**
- Use in project-local configs (`.mcp.json` / `.cursor/mcp.json`) or when hard single-workspace isolation is desired (cross-workspace tool calls are rejected when pinned).

### Claude Code
```bash
claude mcp add vecmesh -- "$VECMESH_BIN" mcp
```
*(Or pass `mcp --workspace <workspace>` to pin strictly to one workspace.)*

### Antigravity / Cursor / Windsurf / Generic `stdio` MCP Hosts
- **Cursor:** `~/.cursor/mcp.json` (global) or `<project>/.cursor/mcp.json`
- **Windsurf:** `~/.codeium/windsurf/mcp_config.json`
- **Antigravity / other JSON hosts:** merge into the host's MCP servers JSON file:

```json
{
  "mcpServers": {
    "vecmesh": {
      "command": "/ABSOLUTE/PATH/TO/vecmesh",
      "args": ["mcp"]
    }
  }
}
```

### OpenAI Codex CLI (`~/.codex/config.toml`)
```toml
[mcp_servers.vecmesh]
command = "/ABSOLUTE/PATH/TO/vecmesh"
args = ["mcp"]
```

> **Note:** `vecmesh mcp` runs on-demand over `stdio` (~20–40 MB active, **0 MB idle RAM**). If the user uses API embeddings (`GEMINI_API_KEY` / `OPENAI_API_KEY`) and wants hybrid vector search inside MCP queries, ensure that env var is exported in the user's shell or added to the MCP server's local-only `env` block (never commit keys into a git-tracked `.mcp.json`).

---

## Step 5 — Verify End-to-End

1. **CLI health check:**
   ```bash
   "$VECMESH" status --workspace <workspace>
   ```
   Confirm every repo shows an indexed commit SHA (`last_ast_sha`), non-zero file/symbol counts, and (for multi-repo workspaces) expected cross-repo edges.
2. **MCP connection check:** Ask the user to reload/reconnect MCP in their IDE if needed, then call `sync_status` and `get_workspace_overview` through MCP to confirm live responses and the `[vecmesh]` drift footer.
3. **Optional visual inspection:** The user can open the local embedded web UI anytime:
   ```bash
   "$VECMESH" ui
   # Opens http://127.0.0.1:7337 (localhost-only, 0 MB idle RAM when closed)
   ```

---

## Step 6 — Optional Multi-Repo Links & Encrypted Cloud Sync

### Manual Cross-Repo Links
VecMesh auto-extracts HTTP, gRPC, GraphQL, queue, SQL, and Prisma contracts across repos. For custom/implicit links, add them via CLI (or MCP `link_repos`):
```bash
"$VECMESH" link <src-repo> <dst-repo> --protocol http --detail "Checkout -> POST /api/orders" --workspace <workspace>
```

### Optional Encrypted BYO Cloud Sync (`zstd` + `age`)
Default is `sync.provider = none` (100% local). Only run this if the user wants multi-machine sync over their own S3, Cloudflare R2, GCS (S3-interop), or MinIO bucket:

```bash
"$VECMESH" config set sync.provider r2 --workspace <workspace>              # s3 | r2 | gcs | minio
"$VECMESH" config set sync.bucket my-vecmesh-bucket --workspace <workspace>
"$VECMESH" config set sync.endpoint https://<account>.r2.cloudflarestorage.com --workspace <workspace>
"$VECMESH" config set sync.region auto --workspace <workspace>

# Requires standard S3 credentials in env: AWS_ACCESS_KEY_ID & AWS_SECRET_ACCESS_KEY
"$VECMESH" push --workspace <workspace>
```

> **Critical Key Backup:** The first `vecmesh push` generates a local X25519 `age` key at `~/.vecmesh/keys/identity.age` (`0600`). To run `vecmesh pull` on another machine, the user must securely copy that key file to `~/.vecmesh/keys/identity.age` on the second machine. **Never commit or upload `identity.age` to git or public storage.**

---

## Step 7 — Using VecMesh Effectively & Troubleshooting

### Quick MCP Tool Reference
Once connected, prefer these tools before broad grep scans:
- `get_workspace_overview` — list repos, roles, indexed SHAs, and cross-repo edges.
- `search_context` — hybrid `FTS5` + vector search (`include_linked=true` searches linked services).
- `trace_impact` — caller/callee blast radius (`cross_repo=true` traces up to 2 service hops via lazy SQLite `ATTACH`).
- `get_feature` — read synthesized module summaries and verified notes.
- `save_finding` — pin non-obvious invariants to exact files (auto-flagged `needs_review` if those files change on `main`).
- `link_repos` — record a cross-repo link from chat.
- `sync_status` — check indexed SHAs, embedding alignment, and recent sync jobs.

**Always check the `[vecmesh]` drift footer at the end of every MCP response:**
- `working tree matches index` → line numbers match disk.
- `STALE ON DISK: N file(s) differ locally (...)` → read those live files from disk before trusting snippets or editing.

### Troubleshooting

| Symptom | Fix |
| :--- | :--- |
| `git fetch origin main` fails (no remote or offline) | Run `vecmesh sync --workspace <ws> --no-fetch --ast-only` |
| `sync_status` warns of embedding model/dims `MISMATCH` | Run `vecmesh reembed --workspace <ws>` (re-embeds from stored chunks without re-parsing ASTs) |
| Source build fails with `no such module: fts5` | Build via `make build` (or pass `CGO_ENABLED=1 go build -tags sqlite_fts5 ...`) |
| IDE fails to start `vecmesh mcp` (`ENOENT`) | Replace `"vecmesh"` with the full absolute path from `which vecmesh` in the MCP config |
| Repo index seems behind recent merges | Run `vecmesh sync --workspace <ws> --bg` (or trigger Sync inside `vecmesh ui`) |
