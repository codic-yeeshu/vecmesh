import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { api } from './api';
import {
  BrandMark,
  IconMesh,
  IconMoon,
  IconNotes,
  IconOverview,
  IconSettings,
  IconSun,
} from './components/Icons';
import GraphTab from './tabs/GraphTab';
import NotesTab from './tabs/NotesTab';
import OverviewTab from './tabs/OverviewTab';
import SettingsTab from './tabs/SettingsTab';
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
      } catch (err) {
        notify(`Failed loading workspace: ${(err as Error).message}`, true);
      }
    },
    [notify]
  );

  const refreshActive = useCallback(async () => {
    if (activeWS) await loadWorkspaceData(activeWS);
  }, [activeWS, loadWorkspaceData]);

  useEffect(() => {
    (async () => {
      try {
        const [wsList, mc] = await Promise.all([
          api<{ workspaces: string[]; default: string }>('/api/workspaces'),
          api<MachineConfigView>('/api/config'),
        ]);
        setWorkspaces(wsList.workspaces || []);
        setMachineCfg(mc);
        setActiveWS(wsList.default || wsList.workspaces?.[0] || '');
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

  const triggerAction = useCallback(
    async (endpoint: string, body: Record<string, unknown>, label: string) => {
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
    },
    [activeWS, loadWorkspaceData, notify]
  );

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
              <OverviewTab
                activeWS={activeWS}
                graph={graph}
                wsCfg={wsCfg}
                events={events}
                sseConnected={sseConnected}
                busy={busy}
                onAction={triggerAction}
              />
            )}

            {tab === 'graph' && (
              <GraphTab
                activeWS={activeWS}
                graph={graph}
                links={links}
                selectedRepo={selectedRepo}
                onSelectRepo={setSelectedRepo}
                onRefresh={refreshActive}
                notify={notify}
              />
            )}

            {tab === 'notes' && (
              <NotesTab
                activeWS={activeWS}
                repos={graph?.repos || []}
                notes={notes}
                features={graph?.features || []}
                staleCount={staleCount}
                onRefresh={refreshActive}
                notify={notify}
              />
            )}

            {tab === 'settings' && wsCfg && machineCfg && (
              <SettingsTab
                activeWS={activeWS}
                wsCfg={wsCfg}
                machineCfg={machineCfg}
                onWsCfgChange={setWsCfg}
                onMachineCfgChange={setMachineCfg}
                onRefresh={refreshActive}
                notify={notify}
              />
            )}
          </div>
        </main>
      </div>
    </div>
  );
}
