import React, { useEffect, useMemo, useState } from 'react';
import { api } from '../api';
import MeshGraph from '../components/MeshGraph';
import type { CrossEdge, WorkspaceGraph } from '../types';

const PROTOCOLS = ['http', 'graphql', 'grpc', 'queue', 'db', 'rpc', 'event', 'package', 'other'];

interface GraphTabProps {
  activeWS: string;
  graph: WorkspaceGraph | null;
  links: CrossEdge[];
  selectedRepo: string;
  onSelectRepo: (repo: string) => void;
  onRefresh: () => Promise<void>;
  notify: (msg: string, error?: boolean) => void;
}

export default function GraphTab({
  activeWS,
  graph,
  links,
  selectedRepo,
  onSelectRepo,
  onRefresh,
  notify,
}: GraphTabProps) {
  const [linkSrc, setLinkSrc] = useState('');
  const [linkDst, setLinkDst] = useState('');
  const [linkProto, setLinkProto] = useState('http');
  const [linkDetail, setLinkDetail] = useState('');

  const repos = graph?.repos || [];
  const edges = graph?.edges || [];

  useEffect(() => {
    if (repos.length === 0) return;
    setLinkSrc((prev) => (prev && repos.some((r) => r.name === prev) ? prev : repos[0].name));
    setLinkDst((prev) =>
      prev && repos.some((r) => r.name === prev) ? prev : (repos[1]?.name ?? repos[0].name)
    );
  }, [repos]);

  const manualLinkIds = useMemo(() => new Set(links.map((l) => l.id)), [links]);

  const filteredEdges = useMemo(
    () => edges.filter((e) => !selectedRepo || e.src_repo === selectedRepo || e.dst_repo === selectedRepo),
    [edges, selectedRepo]
  );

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
      await onRefresh();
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
      await onRefresh();
    } catch (err) {
      notify(`Delete link failed: ${(err as Error).message}`, true);
    }
  };

  return (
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
          <button type="button" className="btn ghost" onClick={() => onSelectRepo('')}>
            Clear filter ({selectedRepo})
          </button>
        )}
      </section>

      <MeshGraph
        repos={repos}
        edges={edges}
        selectedRepo={selectedRepo}
        onSelectRepo={onSelectRepo}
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
                {repos.map((r) => (
                  <option key={r.name} value={r.name}>
                    {r.name}
                  </option>
                ))}
              </select>
            </div>
            <div className="field">
              <label>Destination Repo</label>
              <select value={linkDst} onChange={(e) => setLinkDst(e.target.value)}>
                {repos.map((r) => (
                  <option key={r.name} value={r.name}>
                    {r.name}
                  </option>
                ))}
              </select>
            </div>
            <div className="field">
              <label>Protocol</label>
              <select value={linkProto} onChange={(e) => setLinkProto(e.target.value)}>
                {PROTOCOLS.map((p) => (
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
          <h3 className="section-title">Resolved Mesh Links ({filteredEdges.length})</h3>
        </div>
        <div className="list">
          {filteredEdges.map((e) => (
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
          {edges.length === 0 && (
            <div className="empty-state">
              No cross-repo links resolved yet. Sync repos or add a manual link above.
            </div>
          )}
        </div>
      </section>
    </>
  );
}
