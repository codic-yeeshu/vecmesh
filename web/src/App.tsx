import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import MeshGraph from './MeshGraph';
import type {
  AgentNote,
  CrossEdge,
  MachineConfigView,
  StreamEvent,
  WorkspaceConfigView,
  WorkspaceGraph,
} from './types';

type Tab = 'overview' | 'graph' | 'notes' | 'settings';
type Theme = 'light' | 'dark';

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

function getInitialTheme(): Theme {
  const attr = document.documentElement.getAttribute('data-theme');
  if (attr === 'light' || attr === 'dark') return attr;
  try {
    const saved = localStorage.getItem('vecmesh-theme');
    if (saved === 'light' || saved === 'dark') return saved;
  } catch {
    // ignore storage failures
  }
  return window.matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
}

// Compact crisp inline icons (zero icon-pack bloat).
function IconOverview() {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round">
      <rect x="3" y="3" width="7" height="7" rx="1.5" />
      <rect x="14" y="3" width="7" height="7" rx="1.5" />
      <rect x="3" y="14" width="7" height="7" rx="1.5" />
      <rect x="14" y="14" width="7" height="7" rx="1.5" />
    </svg>
  );
}

function IconMesh() {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round">
      <circle cx="5" cy="12" r="2.5" />
      <circle cx="19" cy="6" r="2.5" />
      <circle cx="19" cy="18" r="2.5" />
      <path d="M7.3 11.1 16.7 7" />
      <path d="M7.3 12.9 16.7 17" />
      <path d="M19 8.5v7" />
    </svg>
  );
}

function IconNotes() {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round">
      <path d="M4 5.5A2.5 2.5 0 0 1 6.5 3H20v18H6.5A2.5 2.5 0 0 1 4 18.5v-13Z" />
      <path d="M8 7h8" />
      <path d="M8 11h8" />
      <path d="M8 15h5" />
    </svg>
  );
}

function IconSettings() {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round">
      <circle cx="12" cy="12" r="3" />
      <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.08a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.08a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1Z" />
    </svg>
  );
}

function IconSun() {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round">
      <circle cx="12" cy="12" r="4" />
      <path d="M12 2v2m0 16v2M4.93 4.93l1.41 1.41m11.32 11.32 1.41 1.41M2 12h2m16 0h2M4.93 19.07l1.41-1.41m11.32-11.32 1.41-1.41" />
    </svg>
  );
}

function IconMoon() {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round">
      <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79Z" />
    </svg>
  );
}

function BrandMark() {
  return (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
      <circle cx="6" cy="17" r="2.2" />
      <circle cx="18" cy="17" r="2.2" />
      <circle cx="12" cy="6" r="2.2" />
      <path d="M7.5 15.2 10.9 8" />
      <path d="M16.5 15.2 13.1 8" />
      <path d="M8.3 17h7.4" />
    </svg>
  );
}

export default function App() {
  const [theme, setTheme] = useState<Theme>(getInitialTheme);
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
  const [toast, setToast] = useState<{ msg: string; error?: boolean } | null>(null);
  const [selectedRepo, setSelectedRepo] = useState<string>('');
  const [noteFilter, setNoteFilter] = useState<'all' | 'needs_review' | 'verified'>('all');
  const [streamWidth, setStreamWidth] = useState<number>(320);
  const [resizingStream, setResizingStream] = useState<boolean>(false);
  const splitRef = useRef<HTMLDivElement | null>(null);

  const handleStreamResizeStart = (e: React.PointerEvent<HTMLDivElement>) => {
    e.preventDefault();
    const startX = e.clientX;
    const startW = streamWidth;
    const containerW = splitRef.current?.getBoundingClientRect().width || 960;
    const maxW = Math.max(360, Math.min(680, Math.floor(containerW * 0.62)));
    setResizingStream(true);

    const onMove = (ev: PointerEvent) => {
      const delta = startX - ev.clientX;
      setStreamWidth(Math.max(250, Math.min(maxW, Math.round(startW + delta))));
    };
    const onUp = () => {
      setResizingStream(false);
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
    };
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
  };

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

  const notify = useCallback((msg: string, error = false) => {
    setToast({ msg, error });
    setTimeout(() => setToast((cur) => (cur?.msg === msg ? null : cur)), 5000);
  }, []);

  const toggleTheme = (e: React.MouseEvent<HTMLButtonElement>) => {
    const next: Theme = theme === 'dark' ? 'light' : 'dark';
    const root = document.documentElement;
    root.style.setProperty('--theme-x', `${e.clientX}px`);
    root.style.setProperty('--theme-y', `${e.clientY}px`);

    const apply = () => {
      root.setAttribute('data-theme', next);
      setTheme(next);
      try {
        localStorage.setItem('vecmesh-theme', next);
      } catch {
        // ignore storage failures
      }
    };

    const docWithVT = document as Document & {
      startViewTransition?: (cb: () => void) => { finished: Promise<void> };
    };
    if (
      typeof docWithVT.startViewTransition === 'function' &&
      !window.matchMedia('(prefers-reduced-motion: reduce)').matches
    ) {
      root.setAttribute('data-theme-switching', '');
      const vt = docWithVT.startViewTransition(apply);
      vt.finished.finally(() => root.removeAttribute('data-theme-switching'));
    } else {
      apply();
    }
  };

  const loadWorkspaceData = useCallback(
    async (ws: string) => {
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
          } else {
            setLinkDst((prev) => prev || g.repos[0].name);
          }
        }
      } catch (err) {
        notify(`Failed loading workspace: ${(err as Error).message}`, true);
      }
    },
    [notify]
  );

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
        notify(`Startup error: ${(err as Error).message}`, true);
      }
    })();
  }, [notify]);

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
        if (
          parsed.kind === 'sync_done' ||
          parsed.kind === 'push_done' ||
          parsed.kind === 'pull_done' ||
          parsed.kind === 'updated'
        ) {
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

  const manualLinkIds = useMemo(() => new Set(links.map((l) => l.id)), [links]);

  const totals = useMemo(() => {
    const repos = graph?.repos || [];
    return {
      repos: repos.length,
      indexed: repos.filter((r) => r.indexed).length,
      symbols: repos.reduce((sum, r) => sum + r.symbol_count, 0),
      contracts: repos.reduce((sum, r) => sum + r.contract_count, 0),
      edges: graph?.edges?.length ?? 0,
      vecs: repos.reduce((sum, r) => sum + r.vec_count, 0),
      chunks: repos.reduce((sum, r) => sum + r.chunk_count, 0),
    };
  }, [graph]);

  const triggerAction = async (endpoint: string, body: Record<string, unknown>, label: string) => {
    if (!activeWS) return;
    setBusy(true);
    try {
      const res = await api<{ message: string }>(
        `/api/workspaces/${encodeURIComponent(activeWS)}/${endpoint}`,
        {
          method: 'POST',
          body: JSON.stringify(body),
        }
      );
      notify(res.message || `${label} started`);
      await loadWorkspaceData(activeWS);
    } catch (err) {
      notify(`${label} failed: ${(err as Error).message}`, true);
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
          pinned_files: noteFiles
            .split(',')
            .map((s) => s.trim())
            .filter(Boolean),
        }),
      });
      setNoteTitle('');
      setNoteBody('');
      setNoteFiles('');
      notify('Finding saved to curated/notes.jsonl');
      await loadWorkspaceData(activeWS);
    } catch (err) {
      notify(`Save finding failed: ${(err as Error).message}`, true);
    }
  };

  const handleUpdateNoteStatus = async (note: AgentNote, status: AgentNote['status']) => {
    if (!activeWS) return;
    try {
      await api(
        `/api/workspaces/${encodeURIComponent(activeWS)}/notes/${encodeURIComponent(note.id)}`,
        {
          method: 'PUT',
          body: JSON.stringify({ ...note, status }),
        }
      );
      notify(`Updated note "${note.title}" → ${status}`);
      await loadWorkspaceData(activeWS);
    } catch (err) {
      notify(`Update note failed: ${(err as Error).message}`, true);
    }
  };

  const handleDeleteNote = async (id: string) => {
    if (!activeWS) return;
    try {
      await api(
        `/api/workspaces/${encodeURIComponent(activeWS)}/notes/${encodeURIComponent(id)}`,
        { method: 'DELETE' }
      );
      notify('Tombstoned note in curated/notes.jsonl');
      await loadWorkspaceData(activeWS);
    } catch (err) {
      notify(`Delete note failed: ${(err as Error).message}`, true);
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
      notify(`Add link failed: ${(err as Error).message}`, true);
    }
  };

  const handleDeleteLink = async (id: string) => {
    if (!activeWS) return;
    try {
      await api(
        `/api/workspaces/${encodeURIComponent(activeWS)}/links/${encodeURIComponent(id)}`,
        { method: 'DELETE' }
      );
      notify('Deleted manual link and rebuilt workspace-links.db');
      await loadWorkspaceData(activeWS);
    } catch (err) {
      notify(`Delete link failed: ${(err as Error).message}`, true);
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
      notify(`Save settings failed: ${(err as Error).message}`, true);
    }
  };

  const filteredNotes = useMemo(() => {
    if (noteFilter === 'all') return notes;
    return notes.filter((n) => n.status === noteFilter);
  }, [notes, noteFilter]);

  return (
    <div className="shell-wrap">
      <div className="shell">
        <aside className="rail">
          <div className="brand-row">
            <div className="brand-mark">
              <BrandMark />
            </div>
            <div>
              <h1 className="brand-title">VecMesh</h1>
              <div className="brand-sub">Control Plane</div>
            </div>
          </div>

          <div className="rail-section">
            <div className="label-mono" style={{ paddingLeft: 10 }}>
              Navigation
            </div>
            <nav className="nav">
              <button
                type="button"
                className={`nav-item ${tab === 'overview' ? 'active' : ''}`}
                onClick={() => setTab('overview')}
              >
                <span className="nav-left">
                  <IconOverview />
                  <span>Overview</span>
                </span>
                <span className="nav-count">{graph?.repos?.length ?? 0}</span>
              </button>

              <button
                type="button"
                className={`nav-item ${tab === 'graph' ? 'active' : ''}`}
                onClick={() => setTab('graph')}
              >
                <span className="nav-left">
                  <IconMesh />
                  <span>Mesh Graph</span>
                </span>
                <span className="nav-count">{graph?.edges?.length ?? 0}</span>
              </button>

              <button
                type="button"
                className={`nav-item ${tab === 'notes' ? 'active' : ''}`}
                onClick={() => setTab('notes')}
              >
                <span className="nav-left">
                  <IconNotes />
                  <span>Features & Notes</span>
                </span>
                {staleCount > 0 ? (
                  <span className="nav-count warn">{staleCount}</span>
                ) : (
                  <span className="nav-count">{notes.length}</span>
                )}
              </button>

              <button
                type="button"
                className={`nav-item ${tab === 'settings' ? 'active' : ''}`}
                onClick={() => setTab('settings')}
              >
                <span className="nav-left">
                  <IconSettings />
                  <span>Settings</span>
                </span>
                <span className="nav-count">{wsCfg?.sync.provider || 'none'}</span>
              </button>
            </nav>
          </div>

          <div className="rail-foot">
            <div className="label-mono">Local Runtime</div>
            <div className="rail-foot-note">
              Loopback-only HTTP UI · 0 MB idle RAM when closed · Pure <code>origin/main</code> index
            </div>
          </div>
        </aside>

        <main className="content-col">
          {/* Two-part Floating Topbar */}
          <header className="topbar">
            <div className="topbar-left">
              <div className="ws-pill">
                <span className="label-mono">Workspace</span>
                <select
                  aria-label="Active workspace"
                  value={activeWS}
                  onChange={(e) => {
                    setActiveWS(e.target.value);
                    setSelectedRepo('');
                  }}
                >
                  {workspaces.length === 0 && <option value="">(no workspaces)</option>}
                  {workspaces.map((w) => (
                    <option key={w} value={w}>
                      {w}
                    </option>
                  ))}
                </select>
              </div>
              <span className="pill">
                sync: <strong>{graph?.sync_provider || 'none'}</strong>
              </span>
            </div>

            <div className="top-actions">
              <span className="sse-status" title="Server-Sent Events live stream">
                <span className={`status-dot ${sseConnected ? 'live' : 'warn'}`} />
                {sseConnected ? 'SSE Live' : 'Offline'}
              </span>

              <button
                type="button"
                className="icon-btn"
                data-theme-toggle=""
                aria-label={`Switch to ${theme === 'dark' ? 'light' : 'dark'} theme`}
                title={`Switch to ${theme === 'dark' ? 'light' : 'dark'} theme`}
                onClick={toggleTheme}
              >
                {theme === 'dark' ? <IconSun /> : <IconMoon />}
              </button>

              <button
                type="button"
                className="btn primary sm"
                disabled={busy || !activeWS}
                onClick={() => triggerAction('sync', { ast_only: true }, 'AST Sync')}
              >
                Sync AST ($0)
              </button>
            </div>
          </header>

          {toast && (
            <div className={`toast ${toast.error ? 'error' : ''}`} style={{ flexShrink: 0 }}>
              <span>{toast.msg}</span>
              <button type="button" className="btn ghost sm" onClick={() => setToast(null)}>
                Dismiss
              </button>
            </div>
          )}

          <div className="tab-scroll">
          {tab === 'overview' && (
            <>
              <section className="hero-card">
                <div>
                  <div className="eyebrow">
                    <span>Workspace Context Engine</span>
                    <span>·</span>
                    <span className="mono">{activeWS || 'uninitialized'}</span>
                  </div>
                  <h2 className="page-title">{activeWS || 'No Active Workspace'}</h2>
                  <p className="hero-sub">
                    Deterministic AST symbol graph, cross-repo service contracts, and optional encrypted snapshots — synced non-invasively against <code>origin/main</code>.
                  </p>
                </div>

                <div className="actions">
                  <button
                    type="button"
                    className="btn primary"
                    disabled={busy || !activeWS}
                    onClick={() => triggerAction('sync', { ast_only: true }, 'AST Sync')}
                  >
                    Sync AST ($0)
                  </button>
                  <button
                    type="button"
                    className="btn accent"
                    disabled={busy || !activeWS}
                    onClick={() => triggerAction('sync', { ast_only: false }, 'Full Sync')}
                  >
                    Sync + AI
                  </button>
                  <button
                    type="button"
                    className="btn"
                    disabled={busy || !activeWS || wsCfg?.sync.provider === 'none'}
                    onClick={() => triggerAction('push', {}, 'Cloud Push')}
                  >
                    Push Cloud
                  </button>
                  <button
                    type="button"
                    className="btn"
                    disabled={busy || !activeWS || wsCfg?.sync.provider === 'none'}
                    onClick={() => triggerAction('pull', {}, 'Cloud Pull')}
                  >
                    Pull Cloud
                  </button>
                </div>
              </section>

              <div className="overview-split" ref={splitRef}>
                <div className="overview-left">
                  <section className="metrics-strip">
                    <div className="metric-card">
                      <span className="label-mono">Repositories</span>
                      <div className="metric-value">
                        {totals.indexed}/{totals.repos}
                      </div>
                      <span className="metric-foot">Indexed on main</span>
                    </div>
                    <div className="metric-card">
                      <span className="label-mono">AST Symbols</span>
                      <div className="metric-value">{totals.symbols.toLocaleString()}</div>
                      <span className="metric-foot">{totals.contracts} API & schema contracts</span>
                    </div>
                    <div className="metric-card">
                      <span className="label-mono">Mesh Links</span>
                      <div className="metric-value">{totals.edges}</div>
                      <span className="metric-foot">Cross-repo dependency edges</span>
                    </div>
                    <div className="metric-card">
                      <span className="label-mono">Vector Coverage</span>
                      <div className="metric-value">
                        {totals.chunks > 0 ? `${Math.round((totals.vecs / totals.chunks) * 100)}%` : '0%'}
                      </div>
                      <span className="metric-foot">
                        {totals.vecs}/{totals.chunks} chunks embedded
                      </span>
                    </div>
                  </section>

                  <section className="grid-2">
                    {(graph?.repos || []).map((r) => (
                      <article className="repo-card" key={r.name}>
                        <div className="repo-head">
                          <div>
                            <h3 className="repo-name">{r.name}</h3>
                            <div className="meta">{r.role || r.path}</div>
                          </div>
                          <span className={`pill ${r.indexed ? 'ok' : 'warn'}`}>
                            {r.indexed ? `${r.branch}@${r.last_ast_sha.slice(0, 7)}` : 'unindexed'}
                          </span>
                        </div>

                        <div className="stats-row">
                          <span className="stat-chip">
                            <strong>{r.file_count}</strong> files
                          </span>
                          <span className="stat-chip">
                            <strong>{r.symbol_count}</strong> syms
                          </span>
                          <span className="stat-chip">
                            <strong>{r.contract_count}</strong> contracts
                          </span>
                          <span className="stat-chip">
                            <strong>
                              {r.vec_count}/{r.chunk_count}
                            </strong>{' '}
                            vecs
                          </span>
                          <span className="stat-chip">
                            <strong>{r.feature_count}</strong> feats
                          </span>
                          <span className="stat-chip">
                            <strong>{r.note_count}</strong> notes
                          </span>
                        </div>

                        {r.jobs?.find((j) => j.stage) && (() => {
                          const job = r.jobs.find((j) => j.stage)!;
                          return (
                            <div className="meta">
                              Latest job: <code>{job.stage}</code> · {job.status} ({job.tokens_used} tok)
                            </div>
                          );
                        })()}
                      </article>
                    ))}
                    {(graph?.repos || []).length === 0 && (
                      <div className="empty-state" style={{ gridColumn: '1 / -1' }}>
                        No repositories registered in this workspace yet. Run <code>vecmesh add</code> from your CLI.
                      </div>
                    )}
                  </section>
                </div>

                <div
                  className={`split-handle ${resizingStream ? 'dragging' : ''}`}
                  role="separator"
                  aria-orientation="vertical"
                  aria-label="Resize event stream panel"
                  title="Drag to resize Live Event Stream"
                  onPointerDown={handleStreamResizeStart}
                />

                <aside className="overview-right" style={{ width: `${streamWidth}px` }}>
                  <section className="events-panel">
                    <div className="section-head" style={{ marginBottom: 0 }}>
                      <div>
                        <h3 className="section-title">Live Event Stream</h3>
                        <div className="meta">Sync & encrypted cloud SSE</div>
                      </div>
                      <div className="actions" style={{ gap: 6 }}>
                        <span className={`pill ${sseConnected ? 'ok' : 'warn'}`}>
                          {sseConnected ? 'live' : 'offline'}
                        </span>
                        <button
                          type="button"
                          className="btn ghost sm"
                          title={streamWidth > 400 ? 'Compact panel width' : 'Extend panel width'}
                          onClick={() => setStreamWidth((w) => (w > 400 ? 320 : 520))}
                        >
                          {streamWidth > 400 ? 'Compact' : 'Extend'}
                        </button>
                      </div>
                    </div>

                    <div className="events-box">
                      {events.length === 0 ? (
                        <div className="event-empty">
                          Waiting for events… trigger Sync, Push, or Pull above to stream real-time logs here.
                        </div>
                      ) : (
                        events.map((ev, idx) => (
                          <div className="event-item" key={idx}>
                            <div className="event-meta">
                              <span className="event-kind">{ev.kind}</span>
                              <span>{ev.time}</span>
                            </div>
                            <div className="event-msg">{ev.message}</div>
                          </div>
                        ))
                      )}
                    </div>
                  </section>
                </aside>
              </div>
            </>
          )}

          {tab === 'graph' && (
            <>
              <section className="hero-card">
                <div>
                  <div className="eyebrow">Interactive Service Topology</div>
                  <h2 className="page-title">Cross-Repo Dependency Mesh</h2>
                  <p className="hero-sub">
                    Contract-inferred and curated edges linking repositories across HTTP, gRPC, queues, and schemas. Drag any service card to adjust layout or click an edge to inspect details.
                  </p>
                </div>
                {selectedRepo && (
                  <button type="button" className="btn ghost" onClick={() => setSelectedRepo('')}>
                    Clear filter ({selectedRepo})
                  </button>
                )}
              </section>

              <MeshGraph
                repos={graph?.repos || []}
                edges={graph?.edges || []}
                selectedRepo={selectedRepo}
                onSelectRepo={setSelectedRepo}
                onDeleteManualLink={handleDeleteLink}
                manualLinkIds={manualLinkIds}
              />

              <section className="card">
                <div className="section-head">
                  <div>
                    <h3 className="section-title">Add Manual Cross-Repo Link</h3>
                    <div className="meta">
                      Saved to append-only <code>curated/links.jsonl</code> and merged into <code>workspace-links.db</code>
                    </div>
                  </div>
                </div>
                <form onSubmit={handleCreateLink}>
                  <div className="form-grid">
                    <div className="field">
                      <label>Source Repo</label>
                      <select value={linkSrc} onChange={(e) => setLinkSrc(e.target.value)}>
                        {(graph?.repos || []).map((r) => (
                          <option key={r.name} value={r.name}>
                            {r.name}
                          </option>
                        ))}
                      </select>
                    </div>
                    <div className="field">
                      <label>Destination Repo</label>
                      <select value={linkDst} onChange={(e) => setLinkDst(e.target.value)}>
                        {(graph?.repos || []).map((r) => (
                          <option key={r.name} value={r.name}>
                            {r.name}
                          </option>
                        ))}
                      </select>
                    </div>
                    <div className="field">
                      <label>Protocol</label>
                      <select value={linkProto} onChange={(e) => setLinkProto(e.target.value)}>
                        {['http', 'graphql', 'grpc', 'queue', 'db', 'rpc', 'event', 'package', 'other'].map((p) => (
                          <option key={p} value={p}>
                            {p}
                          </option>
                        ))}
                      </select>
                    </div>
                    <div className="field">
                      <label>Contract Detail</label>
                      <input
                        value={linkDetail}
                        onChange={(e) => setLinkDetail(e.target.value)}
                        placeholder="POST /api/orders -> OrderHandler"
                      />
                    </div>
                  </div>
                  <button className="btn primary" type="submit" disabled={!linkSrc || !linkDst || !linkDetail.trim()}>
                    Save Link
                  </button>
                </form>
              </section>

              <section className="card">
                <div className="section-head">
                  <h3 className="section-title">
                    Resolved Mesh Links ({(graph?.edges || []).filter((e) => !selectedRepo || e.src_repo === selectedRepo || e.dst_repo === selectedRepo).length})
                  </h3>
                </div>
                <div className="list">
                  {(graph?.edges || [])
                    .filter((e) => !selectedRepo || e.src_repo === selectedRepo || e.dst_repo === selectedRepo)
                    .map((e) => (
                      <div
                        className="card-subtle"
                        key={e.id}
                        style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}
                      >
                        <div>
                          <div className="actions" style={{ marginBottom: 4 }}>
                            <strong>
                              {e.src_repo} → {e.dst_repo}
                            </strong>
                            <span className="pill accent">{e.protocol}</span>
                            <span className="pill">
                              {e.confidence}/{e.source}
                            </span>
                          </div>
                          <div className="meta mono">{e.detail}</div>
                        </div>
                        {e.confidence === 'manual' && manualLinkIds.has(e.id) && (
                          <button type="button" className="btn danger sm" onClick={() => handleDeleteLink(e.id)}>
                            Delete
                          </button>
                        )}
                      </div>
                    ))}
                  {(graph?.edges || []).length === 0 && (
                    <div className="empty-state">
                      No cross-repo links resolved yet. Sync repos or add a manual link above.
                    </div>
                  )}
                </div>
              </section>
            </>
          )}

          {tab === 'notes' && (
            <>
              <section className="hero-card">
                <div>
                  <div className="eyebrow">Curated Knowledge & Module Synthesis</div>
                  <h2 className="page-title">Features & Agent Findings</h2>
                  <p className="hero-sub">
                    Pin non-obvious invariants to specific files. VecMesh automatically flags notes as <code>needs_review</code> when pinned file hashes drift on <code>main</code>.
                  </p>
                </div>
                <div className="actions">
                  <button
                    type="button"
                    className={`btn sm ${noteFilter === 'all' ? 'primary' : 'ghost'}`}
                    onClick={() => setNoteFilter('all')}
                  >
                    All ({notes.length})
                  </button>
                  <button
                    type="button"
                    className={`btn sm ${noteFilter === 'needs_review' ? 'primary' : 'ghost'}`}
                    onClick={() => setNoteFilter('needs_review')}
                  >
                    Needs Review ({staleCount})
                  </button>
                  <button
                    type="button"
                    className={`btn sm ${noteFilter === 'verified' ? 'primary' : 'ghost'}`}
                    onClick={() => setNoteFilter('verified')}
                  >
                    Verified
                  </button>
                </div>
              </section>

              <section className="card">
                <div className="section-head">
                  <h3 className="section-title">New Pinned Finding</h3>
                </div>
                <form onSubmit={handleCreateNote}>
                  <div className="form-grid">
                    <div className="field">
                      <label>Repository</label>
                      <select value={noteRepo} onChange={(e) => setNoteRepo(e.target.value)}>
                        {(graph?.repos || []).map((r) => (
                          <option key={r.name} value={r.name}>
                            {r.name}
                          </option>
                        ))}
                      </select>
                    </div>
                    <div className="field">
                      <label>Title</label>
                      <input
                        value={noteTitle}
                        onChange={(e) => setNoteTitle(e.target.value)}
                        placeholder="Stripe idempotency invariant"
                      />
                    </div>
                    <div className="field">
                      <label>Pinned Files (comma-separated)</label>
                      <input
                        value={noteFiles}
                        onChange={(e) => setNoteFiles(e.target.value)}
                        placeholder="orders.go, pay.go"
                      />
                    </div>
                  </div>
                  <div className="field" style={{ marginBottom: 14 }}>
                    <label>Details (Markdown)</label>
                    <textarea
                      rows={2}
                      value={noteBody}
                      onChange={(e) => setNoteBody(e.target.value)}
                      placeholder="Explain the non-obvious invariant or quirk..."
                    />
                  </div>
                  <button className="btn primary" type="submit" disabled={!noteTitle.trim() || !noteBody.trim()}>
                    Save Finding
                  </button>
                </form>
              </section>

              <section className="card">
                <div className="section-head">
                  <h3 className="section-title">Agent Notes ({filteredNotes.length})</h3>
                </div>
                <div className="list">
                  {filteredNotes.map((n) => (
                    <article className="card-subtle" key={n.id}>
                      <div className="repo-head" style={{ marginBottom: 8 }}>
                        <div>
                          <strong style={{ fontSize: 15 }}>{n.title}</strong>{' '}
                          <span className="pill">{n.repo}</span>
                        </div>
                        <span
                          className={`pill ${
                            n.status === 'verified' ? 'ok' : n.status === 'needs_review' ? 'warn' : 'err'
                          }`}
                        >
                          {n.status}
                        </span>
                      </div>
                      <p style={{ margin: '0 0 12px', fontSize: 14 }}>{n.body_md}</p>
                      <div className="actions">
                        {n.status !== 'verified' && (
                          <button type="button" className="btn sm" onClick={() => handleUpdateNoteStatus(n, 'verified')}>
                            Mark Verified
                          </button>
                        )}
                        {n.status !== 'obsolete' && (
                          <button type="button" className="btn sm" onClick={() => handleUpdateNoteStatus(n, 'obsolete')}>
                            Mark Obsolete
                          </button>
                        )}
                        <button type="button" className="btn danger sm" onClick={() => handleDeleteNote(n.id)}>
                          Delete
                        </button>
                      </div>
                    </article>
                  ))}
                  {filteredNotes.length === 0 && (
                    <div className="empty-state">No notes match this filter.</div>
                  )}
                </div>
              </section>

              <section className="card">
                <div className="section-head">
                  <h3 className="section-title">Synthesized Module Features ({graph?.features?.length ?? 0})</h3>
                </div>
                {(graph?.features || []).length > 0 ? (
                  <div className="grid-2">
                    {(graph?.features || []).map((f) => (
                      <article className="card-subtle" key={`${f.repo}:${f.id}`}>
                        <div className="repo-head" style={{ marginBottom: 6 }}>
                          <strong>{f.title}</strong>
                          <span className="pill">{f.repo}</span>
                        </div>
                        <p className="meta" style={{ whiteSpace: 'pre-wrap', margin: 0 }}>
                          {f.summary_md}
                        </p>
                      </article>
                    ))}
                  </div>
                ) : (
                  <div className="empty-state">
                    No synthesized module features yet. Run <strong>Sync + AI</strong> to generate module-level summaries.
                  </div>
                )}
              </section>
            </>
          )}

          {tab === 'settings' && wsCfg && machineCfg && (
            <form onSubmit={handleSaveSettings} className="tab-stack">
              <section className="hero-card">
                <div>
                  <div className="eyebrow">Configuration & Encrypted Cloud Sync</div>
                  <h2 className="page-title">Workspace & Machine Settings</h2>
                  <p className="hero-sub">
                    Cloud sync is strictly optional and encrypted client-side with <code>zstd</code> + <code>age</code>. API keys remain in your shell environment and are never returned to the browser.
                  </p>
                </div>
                <button className="btn primary" type="submit">
                  Save Changes
                </button>
              </section>

              <section className="card">
                <div className="section-head">
                  <h3 className="section-title">
                    Cloud Sync (<code>workspace.yaml</code>)
                  </h3>
                </div>
                <div className="form-grid">
                  <div className="field">
                    <label>Provider</label>
                    <select
                      value={wsCfg.sync.provider}
                      onChange={(e) => setWsCfg({ ...wsCfg, sync: { ...wsCfg.sync, provider: e.target.value } })}
                    >
                      {['none', 's3', 'r2', 'gcs', 'minio'].map((p) => (
                        <option key={p} value={p}>
                          {p}
                        </option>
                      ))}
                    </select>
                  </div>
                  <div className="field">
                    <label>Bucket</label>
                    <input
                      value={wsCfg.sync.bucket}
                      onChange={(e) => setWsCfg({ ...wsCfg, sync: { ...wsCfg.sync, bucket: e.target.value } })}
                      placeholder="my-vecmesh-bucket"
                    />
                  </div>
                  <div className="field">
                    <label>Endpoint (R2 / MinIO / custom S3)</label>
                    <input
                      value={wsCfg.sync.endpoint}
                      onChange={(e) => setWsCfg({ ...wsCfg, sync: { ...wsCfg.sync, endpoint: e.target.value } })}
                      placeholder="https://<acct>.r2.cloudflarestorage.com"
                    />
                  </div>
                  <div className="field">
                    <label>Region</label>
                    <input
                      value={wsCfg.sync.region}
                      onChange={(e) => setWsCfg({ ...wsCfg, sync: { ...wsCfg.sync, region: e.target.value } })}
                      placeholder="us-east-1 or auto"
                    />
                  </div>
                  <div className="field">
                    <label>Daily Token Budget (0 = unlimited)</label>
                    <input
                      type="number"
                      value={wsCfg.policy.daily_token_budget}
                      onChange={(e) =>
                        setWsCfg({
                          ...wsCfg,
                          policy: { ...wsCfg.policy, daily_token_budget: Number(e.target.value) || 0 },
                        })
                      }
                    />
                  </div>
                </div>
              </section>

              <section className="card">
                <div className="section-head">
                  <h3 className="section-title">
                    Machine AI Providers (<code>~/.vecmesh/config.yaml</code>)
                  </h3>
                  <div className="actions">
                    <span className={`pill ${machineCfg.gemini_key_configured ? 'ok' : ''}`}>
                      GEMINI_API_KEY: {machineCfg.gemini_key_configured ? 'configured' : 'not set'}
                    </span>
                    <span className={`pill ${machineCfg.openai_key_configured ? 'ok' : ''}`}>
                      OPENAI_API_KEY: {machineCfg.openai_key_configured ? 'configured' : 'not set'}
                    </span>
                  </div>
                </div>
                <div className="form-grid">
                  <div className="field">
                    <label>Embedding Provider</label>
                    <select
                      value={machineCfg.embedding_provider}
                      onChange={(e) => setMachineCfg({ ...machineCfg, embedding_provider: e.target.value })}
                    >
                      {['gemini', 'openai', 'ollama', 'none'].map((p) => (
                        <option key={p} value={p}>
                          {p}
                        </option>
                      ))}
                    </select>
                  </div>
                  <div className="field">
                    <label>Embedding Model</label>
                    <input
                      value={machineCfg.embedding_model}
                      onChange={(e) => setMachineCfg({ ...machineCfg, embedding_model: e.target.value })}
                    />
                  </div>
                  <div className="field">
                    <label>Embedding Dims</label>
                    <input
                      type="number"
                      value={machineCfg.embedding_dims}
                      onChange={(e) =>
                        setMachineCfg({ ...machineCfg, embedding_dims: Number(e.target.value) || 1536 })
                      }
                    />
                  </div>
                  <div className="field">
                    <label>Summarizer Provider</label>
                    <select
                      value={machineCfg.summarizer_provider}
                      onChange={(e) => setMachineCfg({ ...machineCfg, summarizer_provider: e.target.value })}
                    >
                      {['gemini', 'openai', 'ollama', 'none'].map((p) => (
                        <option key={p} value={p}>
                          {p}
                        </option>
                      ))}
                    </select>
                  </div>
                  <div className="field">
                    <label>Summarizer Model</label>
                    <input
                      value={machineCfg.summarizer_model}
                      onChange={(e) => setMachineCfg({ ...machineCfg, summarizer_model: e.target.value })}
                    />
                  </div>
                  <div className="field">
                    <label>Ollama Host</label>
                    <input
                      value={machineCfg.ollama_host}
                      onChange={(e) => setMachineCfg({ ...machineCfg, ollama_host: e.target.value })}
                    />
                  </div>
                </div>
              </section>
            </form>
          )}
          </div>
        </main>
      </div>
    </div>
  );
}
