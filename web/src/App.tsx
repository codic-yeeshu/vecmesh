import React, { useCallback, useEffect, useMemo, useState } from 'react';
import type {
  AgentNote,
  CrossEdge,
  MachineConfigView,
  StreamEvent,
  WorkspaceConfigView,
  WorkspaceGraph,
} from './types';

type Tab = 'overview' | 'graph' | 'notes' | 'settings';

async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    ...init,
    headers: { 'Content-Type': 'application/json', ...(init?.headers || {}) },
  });
  const text = await res.text();
  if (!res.ok) {
    throw new Error(text || `HTTP ${res.status}`);
  }
  return text ? (JSON.parse(text) as T) : ({} as T);
}

export default function App() {
  const [workspaces, setWorkspaces] = useState<string[]>([]);
  const [activeWS, setActiveWS] = useState<string>('');
  const [tab, setTab] = useState<Tab>('overview');
  const [graph, setGraph] = useState<WorkspaceGraph | null>(null);
  const [notes, setNotes] = useState<AgentNote[]>([]);
  const [links, setLinks] = useState<CrossEdge[]>([]);
  const [machineCfg, setMachineCfg] = useState<MachineConfigView | null>(null);
  const [wsCfg, setWsCfg] = useState<WorkspaceConfigView | null>(null);
  const [events, setEvents] = useState<StreamEvent[]>([]);
  const [sseConnected, setSseConnected] = useState(false);
  const [busy, setBusy] = useState(false);
  const [toast, setToast] = useState<string>('');
  const [selectedRepo, setSelectedRepo] = useState<string>('');
  const [noteFilter, setNoteFilter] = useState<'all' | 'needs_review' | 'verified'>('all');

  // New note form state
  const [noteTitle, setNoteTitle] = useState('');
  const [noteBody, setNoteBody] = useState('');
  const [noteRepo, setNoteRepo] = useState('');
  const [noteFiles, setNoteFiles] = useState('');

  // New manual link form state
  const [linkSrc, setLinkSrc] = useState('');
  const [linkDst, setLinkDst] = useState('');
  const [linkProto, setLinkProto] = useState('http');
  const [linkDetail, setLinkDetail] = useState('');

  const notify = (msg: string) => {
    setToast(msg);
    setTimeout(() => setToast((cur) => (cur === msg ? '' : cur)), 5000);
  };

  const loadWorkspaceData = useCallback(async (ws: string) => {
    if (!ws) return;
    try {
      const [g, n, l, wc] = await Promise.all([
        api<WorkspaceGraph>(`/api/workspaces/${encodeURIComponent(ws)}/graph`),
        api<AgentNote[]>(`/api/workspaces/${encodeURIComponent(ws)}/notes`),
        api<CrossEdge[]>(`/api/workspaces/${encodeURIComponent(ws)}/links`),
        api<WorkspaceConfigView>(`/api/workspaces/${encodeURIComponent(ws)}/config`),
      ]);
      setGraph(g);
      setNotes(n || []);
      setLinks(l || []);
      setWsCfg(wc);
      if (g.repos.length > 0) {
        setNoteRepo((prev) => prev || g.repos[0].name);
        setLinkSrc((prev) => prev || g.repos[0].name);
        if (g.repos.length > 1) {
          setLinkDst((prev) => prev || g.repos[1].name);
        }
      }
    } catch (err) {
      notify(`Failed loading workspace: ${(err as Error).message}`);
    }
  }, []);

  useEffect(() => {
    (async () => {
      try {
        const [wsList, mc] = await Promise.all([
          api<{ workspaces: string[]; default: string }>('/api/workspaces'),
          api<MachineConfigView>('/api/config'),
        ]);
        setWorkspaces(wsList.workspaces || []);
        setMachineCfg(mc);
        const initial = wsList.default || wsList.workspaces?.[0] || '';
        setActiveWS(initial);
      } catch (err) {
        notify(`Startup error: ${(err as Error).message}`);
      }
    })();
  }, []);

  useEffect(() => {
    if (!activeWS) return;
    loadWorkspaceData(activeWS);

    const es = new EventSource(`/api/workspaces/${encodeURIComponent(activeWS)}/events`);
    es.onopen = () => setSseConnected(true);
    es.onerror = () => setSseConnected(false);
    es.onmessage = (ev) => {
      try {
        const parsed = JSON.parse(ev.data) as StreamEvent;
        setEvents((prev) => [parsed, ...prev].slice(0, 60));
        if (parsed.kind === 'sync_done' || parsed.kind === 'push_done' || parsed.kind === 'pull_done' || parsed.kind === 'updated') {
          loadWorkspaceData(activeWS);
        }
      } catch {
        // ignore heartbeat comments
      }
    };
    return () => {
      es.close();
      setSseConnected(false);
    };
  }, [activeWS, loadWorkspaceData]);

  const staleCount = useMemo(
    () => notes.filter((n) => n.status === 'needs_review').length,
    [notes]
  );

  const triggerAction = async (endpoint: string, body: Record<string, unknown>, label: string) => {
    if (!activeWS) return;
    setBusy(true);
    try {
      const res = await api<{ message: string }>(`/api/workspaces/${encodeURIComponent(activeWS)}/${endpoint}`, {
        method: 'POST',
        body: JSON.stringify(body),
      });
      notify(res.message || `${label} started`);
      await loadWorkspaceData(activeWS);
    } catch (err) {
      notify(`${label} failed: ${(err as Error).message}`);
    } finally {
      setBusy(false);
    }
  };

  const handleCreateNote = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeWS || !noteTitle.trim() || !noteBody.trim()) return;
    try {
      await api(`/api/workspaces/${encodeURIComponent(activeWS)}/notes`, {
        method: 'POST',
        body: JSON.stringify({
          repo: noteRepo,
          title: noteTitle,
          body_md: noteBody,
          pinned_files: noteFiles.split(',').map((s) => s.trim()).filter(Boolean),
        }),
      });
      setNoteTitle('');
      setNoteBody('');
      setNoteFiles('');
      notify('Finding saved to curated/notes.jsonl');
      await loadWorkspaceData(activeWS);
    } catch (err) {
      notify(`Save finding failed: ${(err as Error).message}`);
    }
  };

  const handleUpdateNoteStatus = async (note: AgentNote, status: AgentNote['status']) => {
    if (!activeWS) return;
    try {
      await api(`/api/workspaces/${encodeURIComponent(activeWS)}/notes/${encodeURIComponent(note.id)}`, {
        method: 'PUT',
        body: JSON.stringify({ ...note, status }),
      });
      notify(`Updated note "${note.title}" -> ${status}`);
      await loadWorkspaceData(activeWS);
    } catch (err) {
      notify(`Update note failed: ${(err as Error).message}`);
    }
  };

  const handleDeleteNote = async (id: string) => {
    if (!activeWS) return;
    try {
      await api(`/api/workspaces/${encodeURIComponent(activeWS)}/notes/${encodeURIComponent(id)}`, {
        method: 'DELETE',
      });
      notify('Tombstoned note in curated/notes.jsonl');
      await loadWorkspaceData(activeWS);
    } catch (err) {
      notify(`Delete note failed: ${(err as Error).message}`);
    }
  };

  const handleCreateLink = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeWS || !linkSrc || !linkDst || !linkDetail.trim()) return;
    try {
      await api(`/api/workspaces/${encodeURIComponent(activeWS)}/links`, {
        method: 'POST',
        body: JSON.stringify({
          src_repo: linkSrc,
          dst_repo: linkDst,
          protocol: linkProto,
          detail: linkDetail,
        }),
      });
      setLinkDetail('');
      notify('Saved cross-repo link and rebuilt workspace-links.db');
      await loadWorkspaceData(activeWS);
    } catch (err) {
      notify(`Add link failed: ${(err as Error).message}`);
    }
  };

  const handleDeleteLink = async (id: string) => {
    if (!activeWS) return;
    try {
      await api(`/api/workspaces/${encodeURIComponent(activeWS)}/links/${encodeURIComponent(id)}`, {
        method: 'DELETE',
      });
      notify('Deleted manual link and rebuilt workspace-links.db');
      await loadWorkspaceData(activeWS);
    } catch (err) {
      notify(`Delete link failed: ${(err as Error).message}`);
    }
  };

  const handleSaveSettings = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeWS || !wsCfg || !machineCfg) return;
    try {
      await Promise.all([
        api(`/api/workspaces/${encodeURIComponent(activeWS)}/config`, {
          method: 'PUT',
          body: JSON.stringify(wsCfg),
        }),
        api('/api/config', {
          method: 'PUT',
          body: JSON.stringify(machineCfg),
        }),
      ]);
      notify('Saved workspace & machine settings');
      await loadWorkspaceData(activeWS);
    } catch (err) {
      notify(`Save settings failed: ${(err as Error).message}`);
    }
  };

  // Compute circular node coordinates for the SVG mesh graph.
  const graphNodes = useMemo(() => {
    const repos = graph?.repos || [];
    const cx = 420;
    const cy = 190;
    const r = repos.length <= 1 ? 0 : Math.min(135, 70 + repos.length * 16);
    return repos.map((repo, i) => {
      const angle = (2 * Math.PI * i) / Math.max(repos.length, 1) - Math.PI / 2;
      return {
        ...repo,
        x: cx + r * Math.cos(angle),
        y: cy + r * Math.sin(angle),
      };
    });
  }, [graph]);

  const filteredNotes = useMemo(() => {
    if (noteFilter === 'all') return notes;
    return notes.filter((n) => n.status === noteFilter);
  }, [notes, noteFilter]);

  return (
    <div className="layout">
      <aside className="sidebar">
        <div className="brand">
          <h1>VecMesh</h1>
          <span className={`pill ${sseConnected ? 'ok' : 'warn'}`}>
            {sseConnected ? 'SSE Live' : 'Offline'}
          </span>
        </div>

        <div className="field">
          <label>Workspace</label>
          <select value={activeWS} onChange={(e) => setActiveWS(e.target.value)}>
            {workspaces.length === 0 && <option value="">(no workspaces)</option>}
            {workspaces.map((w) => (
              <option key={w} value={w}>{w}</option>
            ))}
          </select>
        </div>

        <nav className="nav">
          <button className={tab === 'overview' ? 'active' : ''} onClick={() => setTab('overview')}>
            <span>Overview & Sync</span>
            <span className="pill">{graph?.repos?.length ?? 0}</span>
          </button>
          <button className={tab === 'graph' ? 'active' : ''} onClick={() => setTab('graph')}>
            <span>Mesh Graph</span>
            <span className="pill">{graph?.edges?.length ?? 0}</span>
          </button>
          <button className={tab === 'notes' ? 'active' : ''} onClick={() => setTab('notes')}>
            <span>Features & Notes</span>
            {staleCount > 0 ? <span className="pill warn">{staleCount} stale</span> : <span className="pill">{notes.length}</span>}
          </button>
          <button className={tab === 'settings' ? 'active' : ''} onClick={() => setTab('settings')}>
            <span>Settings</span>
            <span className="pill">{wsCfg?.sync.provider || 'none'}</span>
          </button>
        </nav>

        <div className="meta" style={{ marginTop: 'auto' }}>
          Localhost-only control plane<br />
          0 MB idle RAM when closed
        </div>
      </aside>

      <main className="main">
        {toast && <div className="toast">{toast}</div>}

        {tab === 'overview' && (
          <>
            <div className="header">
              <div>
                <h2>Workspace: {activeWS || 'None'}</h2>
                <div className="meta">
                  Cloud Sync: <code>{graph?.sync_provider || 'none'}</code> · Cross-repo links: <strong>{graph?.edges?.length ?? 0}</strong>
                </div>
              </div>
              <div className="actions">
                <button className="btn primary" disabled={busy || !activeWS} onClick={() => triggerAction('sync', { ast_only: true }, 'AST Sync')}>
                  Sync AST ($0)
                </button>
                <button className="btn" disabled={busy || !activeWS} onClick={() => triggerAction('sync', { ast_only: false }, 'Full Sync')}>
                  Sync + AI
                </button>
                <button className="btn" disabled={busy || !activeWS || wsCfg?.sync.provider === 'none'} onClick={() => triggerAction('push', {}, 'Cloud Push')}>
                  Push Cloud
                </button>
                <button className="btn" disabled={busy || !activeWS || wsCfg?.sync.provider === 'none'} onClick={() => triggerAction('pull', {}, 'Cloud Pull')}>
                  Pull Cloud
                </button>
              </div>
            </div>

            <div className="grid">
              {(graph?.repos || []).map((r) => (
                <div className="card" key={r.name}>
                  <h3>
                    <span>{r.name}</span>
                    <span className={`pill ${r.indexed ? 'ok' : 'warn'}`}>
                      {r.indexed ? `${r.branch}@${r.last_ast_sha.slice(0, 7)}` : 'unindexed'}
                    </span>
                  </h3>
                  <div className="meta">{r.role || r.path}</div>
                  <div className="stats-row">
                    <span className="stat-chip">{r.file_count} files</span>
                    <span className="stat-chip">{r.symbol_count} syms</span>
                    <span className="stat-chip">{r.contract_count} contracts</span>
                    <span className="stat-chip">{r.vec_count}/{r.chunk_count} vecs</span>
                    <span className="stat-chip">{r.feature_count} feats</span>
                    <span className="stat-chip">{r.note_count} notes</span>
                  </div>
                  {r.jobs?.length > 0 && (
                    <div className="meta">
                      Latest job: <code>{r.jobs[0].stage}</code> ({r.jobs[0].status}, {r.jobs[0].tokens_used} tok)
                    </div>
                  )}
                </div>
              ))}
            </div>

            <div className="events-box">
              <div className="meta" style={{ marginBottom: 6 }}>Live SSE Sync & Cloud Event Stream</div>
              {events.length === 0 ? (
                <div className="event-line">Waiting for events… trigger Sync, Push, or Pull above.</div>
              ) : (
                events.map((ev, idx) => (
                  <div className="event-line" key={idx}>
                    <span>[{ev.time}]</span> <strong>{ev.kind}</strong>: {ev.message}
                  </div>
                ))
              )}
            </div>
          </>
        )}

        {tab === 'graph' && (
          <>
            <div className="header">
              <h2>Cross-Repo Dependency & Contract Graph</h2>
              {selectedRepo && (
                <button className="btn" onClick={() => setSelectedRepo('')}>Clear filter ({selectedRepo})</button>
              )}
            </div>

            <div className="graph-wrap">
              <svg viewBox="0 0 840 380" width="100%" height="360">
                <defs>
                  <marker id="arrow" viewBox="0 0 10 10" refX="22" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
                    <path d="M 0 0 L 10 5 L 0 10 z" fill="#38bdf8" />
                  </marker>
                </defs>
                {(graph?.edges || []).map((e) => {
                  const s = graphNodes.find((n) => n.name === e.src_repo);
                  const d = graphNodes.find((n) => n.name === e.dst_repo);
                  if (!s || !d) return null;
                  const dimmed = selectedRepo && e.src_repo !== selectedRepo && e.dst_repo !== selectedRepo;
                  return (
                    <g key={e.id} opacity={dimmed ? 0.15 : 0.85}>
                      <line x1={s.x} y1={s.y} x2={d.x} y2={d.y} stroke={e.confidence === 'manual' ? '#a78bfa' : '#38bdf8'} strokeWidth={2} markerEnd="url(#arrow)" />
                      <text x={(s.x + d.x) / 2} y={(s.y + d.y) / 2 - 6} fill="#8b9bb4" fontSize="11" textAnchor="middle">
                        {e.protocol}
                      </text>
                    </g>
                  );
                })}
                {graphNodes.map((n) => (
                  <g key={n.name} style={{ cursor: 'pointer' }} onClick={() => setSelectedRepo(n.name === selectedRepo ? '' : n.name)}>
                    <circle cx={n.x} cy={n.y} r={30} fill={selectedRepo === n.name ? '#1e3a5f' : '#182032'} stroke="#38bdf8" strokeWidth={selectedRepo === n.name ? 3 : 1.5} />
                    <text x={n.x} y={n.y + 4} fill="#e6edf7" fontSize="12" fontWeight="600" textAnchor="middle">{n.name}</text>
                  </g>
                ))}
              </svg>
            </div>

            <div className="card" style={{ marginBottom: 16 }}>
              <h3>Add Manual Cross-Repo Link</h3>
              <form onSubmit={handleCreateLink}>
                <div className="form-grid">
                  <div className="field">
                    <label>Source Repo</label>
                    <select value={linkSrc} onChange={(e) => setLinkSrc(e.target.value)}>
                      {(graph?.repos || []).map((r) => <option key={r.name} value={r.name}>{r.name}</option>)}
                    </select>
                  </div>
                  <div className="field">
                    <label>Destination Repo</label>
                    <select value={linkDst} onChange={(e) => setLinkDst(e.target.value)}>
                      {(graph?.repos || []).map((r) => <option key={r.name} value={r.name}>{r.name}</option>)}
                    </select>
                  </div>
                  <div className="field">
                    <label>Protocol</label>
                    <select value={linkProto} onChange={(e) => setLinkProto(e.target.value)}>
                      {['http', 'graphql', 'grpc', 'queue', 'db', 'rpc', 'event', 'package', 'other'].map((p) => (
                        <option key={p} value={p}>{p}</option>
                      ))}
                    </select>
                  </div>
                  <div className="field">
                    <label>Detail</label>
                    <input value={linkDetail} onChange={(e) => setLinkDetail(e.target.value)} placeholder="POST /api/orders -> OrderHandler" />
                  </div>
                </div>
                <button className="btn primary" type="submit">Save Link</button>
              </form>
            </div>

            <div className="list">
              {(graph?.edges || [])
                .filter((e) => !selectedRepo || e.src_repo === selectedRepo || e.dst_repo === selectedRepo)
                .map((e) => (
                  <div className="card" key={e.id} style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12 }}>
                    <div>
                      <strong>{e.src_repo} → {e.dst_repo}</strong>{' '}
                      <span className="pill">{e.protocol}</span>{' '}
                      <span className="pill">{e.confidence}/{e.source}</span>
                      <div className="meta" style={{ marginTop: 4 }}>{e.detail}</div>
                    </div>
                    {e.confidence === 'manual' && links.some((l) => l.id === e.id) && (
                      <button className="btn danger" onClick={() => handleDeleteLink(e.id)}>Delete</button>
                    )}
                  </div>
                ))}
            </div>
          </>
        )}

        {tab === 'notes' && (
          <>
            <div className="header">
              <h2>Features & Agent Findings Triage</h2>
              <div className="actions">
                <button className={`btn ${noteFilter === 'all' ? 'primary' : ''}`} onClick={() => setNoteFilter('all')}>All ({notes.length})</button>
                <button className={`btn ${noteFilter === 'needs_review' ? 'primary' : ''}`} onClick={() => setNoteFilter('needs_review')}>Needs Review ({staleCount})</button>
                <button className={`btn ${noteFilter === 'verified' ? 'primary' : ''}`} onClick={() => setNoteFilter('verified')}>Verified</button>
              </div>
            </div>

            <div className="card" style={{ marginBottom: 16 }}>
              <h3>New Pinned Finding</h3>
              <form onSubmit={handleCreateNote}>
                <div className="form-grid">
                  <div className="field">
                    <label>Repo</label>
                    <select value={noteRepo} onChange={(e) => setNoteRepo(e.target.value)}>
                      {(graph?.repos || []).map((r) => <option key={r.name} value={r.name}>{r.name}</option>)}
                    </select>
                  </div>
                  <div className="field">
                    <label>Title</label>
                    <input value={noteTitle} onChange={(e) => setNoteTitle(e.target.value)} placeholder="Stripe idempotency invariant" />
                  </div>
                  <div className="field">
                    <label>Pinned Files (comma-separated)</label>
                    <input value={noteFiles} onChange={(e) => setNoteFiles(e.target.value)} placeholder="orders.go, pay.go" />
                  </div>
                </div>
                <div className="field" style={{ marginBottom: 10 }}>
                  <label>Details (Markdown)</label>
                  <textarea rows={2} value={noteBody} onChange={(e) => setNoteBody(e.target.value)} placeholder="Explain the non-obvious invariant or quirk..." />
                </div>
                <button className="btn primary" type="submit">Save Finding</button>
              </form>
            </div>

            <div className="list" style={{ marginBottom: 24 }}>
              {filteredNotes.map((n) => (
                <div className="card" key={n.id}>
                  <h3>
                    <span>{n.title} <span className="meta">({n.repo})</span></span>
                    <span className={`pill ${n.status === 'verified' ? 'ok' : n.status === 'needs_review' ? 'warn' : 'err'}`}>{n.status}</span>
                  </h3>
                  <p style={{ margin: '6px 0' }}>{n.body_md}</p>
                  <div className="actions">
                    {n.status !== 'verified' && <button className="btn" onClick={() => handleUpdateNoteStatus(n, 'verified')}>Mark Verified</button>}
                    {n.status !== 'obsolete' && <button className="btn" onClick={() => handleUpdateNoteStatus(n, 'obsolete')}>Mark Obsolete</button>}
                    <button className="btn danger" onClick={() => handleDeleteNote(n.id)}>Delete</button>
                  </div>
                </div>
              ))}
              {filteredNotes.length === 0 && <div className="meta">No notes match this filter.</div>}
            </div>

            <h3 style={{ marginBottom: 10 }}>Synthesized Module Features ({graph?.features?.length ?? 0})</h3>
            <div className="grid">
              {(graph?.features || []).map((f) => (
                <div className="card" key={`${f.repo}:${f.id}`}>
                  <h3><span>{f.title}</span><span className="pill">{f.repo}</span></h3>
                  <p className="meta" style={{ whiteSpace: 'pre-wrap' }}>{f.summary_md}</p>
                </div>
              ))}
            </div>
          </>
        )}

        {tab === 'settings' && wsCfg && machineCfg && (
          <form onSubmit={handleSaveSettings}>
            <div className="header">
              <h2>Workspace & Machine Settings</h2>
              <button className="btn primary" type="submit">Save Changes</button>
            </div>

            <div className="card" style={{ marginBottom: 16 }}>
              <h3>Cloud Sync (`workspace.yaml` — Encrypted zstd + age)</h3>
              <div className="form-grid">
                <div className="field">
                  <label>Provider</label>
                  <select value={wsCfg.sync.provider} onChange={(e) => setWsCfg({ ...wsCfg, sync: { ...wsCfg.sync, provider: e.target.value } })}>
                    {['none', 's3', 'r2', 'gcs', 'minio'].map((p) => <option key={p} value={p}>{p}</option>)}
                  </select>
                </div>
                <div className="field">
                  <label>Bucket</label>
                  <input value={wsCfg.sync.bucket} onChange={(e) => setWsCfg({ ...wsCfg, sync: { ...wsCfg.sync, bucket: e.target.value } })} placeholder="my-vecmesh-bucket" />
                </div>
                <div className="field">
                  <label>Endpoint (R2 / MinIO / custom S3)</label>
                  <input value={wsCfg.sync.endpoint} onChange={(e) => setWsCfg({ ...wsCfg, sync: { ...wsCfg.sync, endpoint: e.target.value } })} placeholder="https://<acct>.r2.cloudflarestorage.com" />
                </div>
                <div className="field">
                  <label>Region</label>
                  <input value={wsCfg.sync.region} onChange={(e) => setWsCfg({ ...wsCfg, sync: { ...wsCfg.sync, region: e.target.value } })} placeholder="us-east-1 or auto" />
                </div>
                <div className="field">
                  <label>Daily Token Budget (0 = unlimited)</label>
                  <input type="number" value={wsCfg.policy.daily_token_budget} onChange={(e) => setWsCfg({ ...wsCfg, policy: { ...wsCfg.policy, daily_token_budget: Number(e.target.value) || 0 } })} />
                </div>
              </div>
            </div>

            <div className="card">
              <h3>Machine AI Providers (`~/.vecmesh/config.yaml`)</h3>
              <div className="stats-row">
                <span className={`pill ${machineCfg.gemini_key_configured ? 'ok' : ''}`}>GEMINI_API_KEY: {machineCfg.gemini_key_configured ? 'configured' : 'not set'}</span>
                <span className={`pill ${machineCfg.openai_key_configured ? 'ok' : ''}`}>OPENAI_API_KEY: {machineCfg.openai_key_configured ? 'configured' : 'not set'}</span>
              </div>
              <div className="form-grid">
                <div className="field">
                  <label>Embedding Provider</label>
                  <select value={machineCfg.embedding_provider} onChange={(e) => setMachineCfg({ ...machineCfg, embedding_provider: e.target.value })}>
                    {['gemini', 'openai', 'ollama', 'none'].map((p) => <option key={p} value={p}>{p}</option>)}
                  </select>
                </div>
                <div className="field">
                  <label>Embedding Model</label>
                  <input value={machineCfg.embedding_model} onChange={(e) => setMachineCfg({ ...machineCfg, embedding_model: e.target.value })} />
                </div>
                <div className="field">
                  <label>Embedding Dims</label>
                  <input type="number" value={machineCfg.embedding_dims} onChange={(e) => setMachineCfg({ ...machineCfg, embedding_dims: Number(e.target.value) || 1536 })} />
                </div>
                <div className="field">
                  <label>Summarizer Provider</label>
                  <select value={machineCfg.summarizer_provider} onChange={(e) => setMachineCfg({ ...machineCfg, summarizer_provider: e.target.value })}>
                    {['gemini', 'openai', 'ollama', 'none'].map((p) => <option key={p} value={p}>{p}</option>)}
                  </select>
                </div>
                <div className="field">
                  <label>Summarizer Model</label>
                  <input value={machineCfg.summarizer_model} onChange={(e) => setMachineCfg({ ...machineCfg, summarizer_model: e.target.value })} />
                </div>
                <div className="field">
                  <label>Ollama Host</label>
                  <input value={machineCfg.ollama_host} onChange={(e) => setMachineCfg({ ...machineCfg, ollama_host: e.target.value })} />
                </div>
              </div>
            </div>
          </form>
        )}
      </main>
    </div>
  );
}
