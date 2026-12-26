import React, { useMemo, useRef, useState } from 'react';
import type { StreamEvent, WorkspaceConfigView, WorkspaceGraph } from '../types';

interface OverviewTabProps {
  activeWS: string;
  graph: WorkspaceGraph | null;
  wsCfg: WorkspaceConfigView | null;
  events: StreamEvent[];
  sseConnected: boolean;
  busy: boolean;
  onAction: (endpoint: string, body: Record<string, unknown>, label: string) => void;
}

export default function OverviewTab({
  activeWS,
  graph,
  wsCfg,
  events,
  sseConnected,
  busy,
  onAction,
}: OverviewTabProps) {
  const [streamWidth, setStreamWidth] = useState<number>(320);
  const [resizingStream, setResizingStream] = useState<boolean>(false);
  const splitRef = useRef<HTMLDivElement | null>(null);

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

  const cloudDisabled = busy || !activeWS || wsCfg?.sync.provider === 'none';

  return (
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
            onClick={() => onAction('sync', { ast_only: true }, 'AST Sync')}
          >
            Sync AST ($0)
          </button>
          <button
            type="button"
            className="btn accent"
            disabled={busy || !activeWS}
            onClick={() => onAction('sync', { ast_only: false }, 'Full Sync')}
          >
            Sync + AI
          </button>
          <button
            type="button"
            className="btn"
            disabled={cloudDisabled}
            onClick={() => onAction('push', {}, 'Cloud Push')}
          >
            Push Cloud
          </button>
          <button
            type="button"
            className="btn"
            disabled={cloudDisabled}
            onClick={() => onAction('pull', {}, 'Cloud Pull')}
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
            {(graph?.repos || []).map((r) => {
              const latestJob = r.jobs?.find((j) => j.stage);
              return (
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

                  {latestJob && (
                    <div className="meta">
                      Latest job: <code>{latestJob.stage}</code> · {latestJob.status} ({latestJob.tokens_used} tok)
                    </div>
                  )}
                </article>
              );
            })}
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
  );
}
