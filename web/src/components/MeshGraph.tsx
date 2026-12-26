import React, { useEffect, useMemo, useRef, useState } from 'react';
import type { CrossEdge, RepoNode } from '../types';

interface MeshGraphProps {
  repos: RepoNode[];
  edges: CrossEdge[];
  selectedRepo: string;
  onSelectRepo: (repo: string) => void;
  onDeleteManualLink?: (id: string) => void;
  manualLinkIds: Set<string>;
}

interface Point {
  x: number;
  y: number;
}

const VIEW_W = 920;
const VIEW_H = 440;
const NODE_W = 164;
const NODE_H = 66;
const HUB_X = VIEW_W / 2;
const HUB_Y = VIEW_H / 2;

function protocolColor(protocol: string, confidence: string): string {
  if (confidence === 'manual') return 'var(--il-plum)';
  switch (protocol.toLowerCase()) {
    case 'http':
    case 'rest':
      return 'var(--accent)';
    case 'grpc':
    case 'rpc':
      return 'var(--il-blue)';
    case 'queue':
    case 'event':
      return 'var(--il-green)';
    case 'db':
    case 'sql':
      return 'var(--il-gold)';
    case 'graphql':
      return 'var(--il-plum)';
    default:
      return 'var(--s2)';
  }
}

function initialLayout(repos: RepoNode[]): Record<string, Point> {
  const pos: Record<string, Point> = {};
  const count = repos.length;
  if (count === 0) return pos;
  if (count === 1) {
    pos[repos[0].name] = { x: HUB_X, y: HUB_Y };
    return pos;
  }
  if (count === 2) {
    pos[repos[0].name] = { x: VIEW_W * 0.27, y: HUB_Y };
    pos[repos[1].name] = { x: VIEW_W * 0.73, y: HUB_Y };
    return pos;
  }

  // Elliptical mesh layout with generous horizontal breathing room around the central mesh ring.
  const rx = Math.min(325, 195 + count * 22);
  const ry = Math.min(148, 108 + count * 8);
  repos.forEach((repo, i) => {
    const angle = (2 * Math.PI * i) / count - Math.PI / 2;
    pos[repo.name] = {
      x: HUB_X + rx * Math.cos(angle),
      y: HUB_Y + ry * Math.sin(angle),
    };
  });
  return pos;
}

// Clip a ray from center (cx, cy) toward (tx, ty) to the rounded-card boundary with padding.
function rectAnchor(cx: number, cy: number, tx: number, ty: number): Point {
  const dx = tx - cx;
  const dy = ty - cy;
  if (dx === 0 && dy === 0) return { x: cx, y: cy };
  const hw = NODE_W / 2 + 6;
  const hh = NODE_H / 2 + 6;
  const scale = Math.min(
    dx !== 0 ? hw / Math.abs(dx) : Infinity,
    dy !== 0 ? hh / Math.abs(dy) : Infinity
  );
  return { x: cx + dx * scale, y: cy + dy * scale };
}

export default function MeshGraph({
  repos,
  edges,
  selectedRepo,
  onSelectRepo,
  onDeleteManualLink,
  manualLinkIds,
}: MeshGraphProps) {
  const svgRef = useRef<SVGSVGElement | null>(null);
  const [positions, setPositions] = useState<Record<string, Point>>(() => initialLayout(repos));
  const [dragging, setDragging] = useState<{ name: string; offsetX: number; offsetY: number } | null>(null);
  const [hoveredRepo, setHoveredRepo] = useState<string>('');
  const [selectedEdgeId, setSelectedEdgeId] = useState<string>('');
  const [protoFilter, setProtoFilter] = useState<string>('all');
  const [animate, setAnimate] = useState<boolean>(true);

  const repoKey = useMemo(() => repos.map((r) => r.name).sort().join('|'), [repos]);

  useEffect(() => {
    setPositions((prev) => {
      const defaults = initialLayout(repos);
      const next: Record<string, Point> = {};
      for (const r of repos) {
        next[r.name] = prev[r.name] || defaults[r.name];
      }
      return next;
    });
  }, [repoKey, repos]);

  const protocols = useMemo(() => {
    const set = new Set<string>();
    edges.forEach((e) => set.add(e.protocol));
    return Array.from(set).sort();
  }, [edges]);

  const visibleEdges = useMemo(() => {
    if (protoFilter === 'all') return edges;
    return edges.filter((e) => e.protocol === protoFilter);
  }, [edges, protoFilter]);

  const edgeCountsByRepo = useMemo(() => {
    const counts: Record<string, { in: number; out: number }> = {};
    repos.forEach((r) => {
      counts[r.name] = { in: 0, out: 0 };
    });
    edges.forEach((e) => {
      if (counts[e.src_repo]) counts[e.src_repo].out += 1;
      if (counts[e.dst_repo]) counts[e.dst_repo].in += 1;
    });
    return counts;
  }, [repos, edges]);

  // Group edges between the same unordered pair so parallel & bidirectional links curve into clean lanes.
  const routedEdges = useMemo(() => {
    const pairBuckets = new Map<string, CrossEdge[]>();
    for (const e of visibleEdges) {
      const pairKey = [e.src_repo, e.dst_repo].sort().join('::');
      const list = pairBuckets.get(pairKey) || [];
      list.push(e);
      pairBuckets.set(pairKey, list);
    }

    return visibleEdges.map((e) => {
      const sPos = positions[e.src_repo];
      const dPos = positions[e.dst_repo];
      if (!sPos || !dPos) return null;

      // Self-loop fallback if a repo links to itself.
      if (e.src_repo === e.dst_repo) {
        const x = sPos.x;
        const y = sPos.y - NODE_H / 2 - 4;
        const path = `M ${x - 24} ${y} C ${x - 42} ${y - 68}, ${x + 42} ${y - 68}, ${x + 24} ${y}`;
        return {
          edge: e,
          path,
          labelX: x,
          labelY: y - 54,
          color: protocolColor(e.protocol, e.confidence),
          duration: 2.8,
        };
      }

      const pairKey = [e.src_repo, e.dst_repo].sort().join('::');
      const siblings = pairBuckets.get(pairKey) || [e];
      const laneIdx = siblings.findIndex((x) => x.id === e.id);
      const laneCount = siblings.length;

      // Compute stable normal vector using canonical pair ordering so A->B and B->A fan cleanly apart.
      const canonical = e.src_repo < e.dst_repo;
      const dx = dPos.x - sPos.x;
      const dy = dPos.y - sPos.y;
      const dist = Math.hypot(dx, dy) || 1;
      const nx = -dy / dist;
      const ny = dx / dist;

      // Give even single edges a gentle organic mesh arc (with clearance around the center MESH ring).
      let curveOffset: number;
      if (laneCount === 1) {
        const midX = (sPos.x + dPos.x) / 2;
        const midY = (sPos.y + dPos.y) / 2;
        const midToHub = Math.hypot(HUB_X - midX, HUB_Y - midY);
        if (midToHub < 55) {
          // Route opposite-side links cleanly outside the central MESH emblem.
          curveOffset = canonical ? -88 : 88;
        } else {
          const toHubDot = (HUB_X - midX) * nx + (HUB_Y - midY) * ny;
          const sign = toHubDot >= 0 ? 1 : -1;
          curveOffset = sign * Math.min(46, Math.max(24, dist * 0.14));
        }
      } else {
        const centered = laneIdx - (laneCount - 1) / 2;
        const spread = centered * 48 + (centered === 0 ? 18 : 0);
        curveOffset = canonical ? spread : -spread;
      }

      const ctrlX = (sPos.x + dPos.x) / 2 + nx * curveOffset;
      const ctrlY = (sPos.y + dPos.y) / 2 + ny * curveOffset;

      const start = rectAnchor(sPos.x, sPos.y, ctrlX, ctrlY);
      const end = rectAnchor(dPos.x, dPos.y, ctrlX, ctrlY);

      const path = `M ${start.x.toFixed(1)} ${start.y.toFixed(1)} Q ${ctrlX.toFixed(1)} ${ctrlY.toFixed(1)} ${end.x.toFixed(1)} ${end.y.toFixed(1)}`;
      // Quadratic Bezier midpoint at t=0.5
      const labelX = 0.25 * start.x + 0.5 * ctrlX + 0.25 * end.x;
      const labelY = 0.25 * start.y + 0.5 * ctrlY + 0.25 * end.y;
      const duration = Math.max(1.8, Math.min(4.2, dist / 145));

      return {
        edge: e,
        path,
        labelX,
        labelY,
        color: protocolColor(e.protocol, e.confidence),
        duration,
      };
    });
  }, [visibleEdges, positions]);

  const activeFocusRepo = hoveredRepo || selectedRepo;

  const selectedEdge = useMemo(
    () => edges.find((e) => e.id === selectedEdgeId) || null,
    [edges, selectedEdgeId]
  );

  const selectedRepoObj = useMemo(
    () => repos.find((r) => r.name === selectedRepo) || null,
    [repos, selectedRepo]
  );

  const toSvgCoords = (clientX: number, clientY: number): Point => {
    const svg = svgRef.current;
    if (!svg) return { x: HUB_X, y: HUB_Y };
    const rect = svg.getBoundingClientRect();
    return {
      x: ((clientX - rect.left) / rect.width) * VIEW_W,
      y: ((clientY - rect.top) / rect.height) * VIEW_H,
    };
  };

  const onNodePointerDown = (name: string, e: React.PointerEvent<SVGGElement>) => {
    e.stopPropagation();
    const p = toSvgCoords(e.clientX, e.clientY);
    const cur = positions[name] || { x: HUB_X, y: HUB_Y };
    (e.currentTarget as SVGGElement).setPointerCapture(e.pointerId);
    setDragging({ name, offsetX: p.x - cur.x, offsetY: p.y - cur.y });
  };

  const onSvgPointerMove = (e: React.PointerEvent<SVGSVGElement>) => {
    if (!dragging) return;
    const p = toSvgCoords(e.clientX, e.clientY);
    const nx = Math.max(NODE_W / 2 + 16, Math.min(VIEW_W - NODE_W / 2 - 16, p.x - dragging.offsetX));
    const ny = Math.max(NODE_H / 2 + 16, Math.min(VIEW_H - NODE_H / 2 - 16, p.y - dragging.offsetY));
    setPositions((prev) => ({ ...prev, [dragging.name]: { x: nx, y: ny } }));
  };

  const onSvgPointerUp = () => {
    if (dragging) setDragging(null);
  };

  const resetLayout = () => {
    setPositions(initialLayout(repos));
    setSelectedEdgeId('');
    setProtoFilter('all');
    onSelectRepo('');
  };

  if (repos.length === 0) {
    return (
      <div className="mesh-card">
        <div className="empty-state">
          No repositories in this workspace yet. Add repositories with <code>vecmesh add</code> and run sync to populate the service mesh.
        </div>
      </div>
    );
  }

  return (
    <div className="mesh-card">
      <div className="mesh-toolbar">
        <div className="mesh-filters">
          <button
            type="button"
            className={`proto-chip ${protoFilter === 'all' ? 'active' : ''}`}
            onClick={() => setProtoFilter('all')}
          >
            All ({edges.length})
          </button>
          {protocols.map((proto) => (
            <button
              type="button"
              key={proto}
              className={`proto-chip ${protoFilter === proto ? 'active' : ''}`}
              onClick={() => setProtoFilter(proto === protoFilter ? 'all' : proto)}
            >
              <span className="proto-swatch" style={{ background: protocolColor(proto, 'auto') }} />
              {proto}
            </button>
          ))}
        </div>

        <div className="actions">
          <button type="button" className="btn ghost sm" onClick={() => setAnimate((v) => !v)}>
            {animate ? 'Pause Flow' : 'Resume Flow'}
          </button>
          <button type="button" className="btn ghost sm" onClick={resetLayout}>
            Reset Layout
          </button>
        </div>
      </div>

      <div className="mesh-stage">
        <div className="mesh-caption">
          service mesh · drag nodes to rearrange · click node or link to inspect
        </div>

        <svg
          ref={svgRef}
          className="mesh-svg"
          viewBox={`0 0 ${VIEW_W} ${VIEW_H}`}
          onPointerMove={onSvgPointerMove}
          onPointerUp={onSvgPointerUp}
          onPointerLeave={onSvgPointerUp}
          onClick={() => {
            setSelectedEdgeId('');
            onSelectRepo('');
          }}
        >
          <defs>
            <filter id="packetGlow" x="-60%" y="-60%" width="220%" height="220%">
              <feGaussianBlur stdDeviation="2.5" result="blur" />
              <feMerge>
                <feMergeNode in="blur" />
                <feMergeNode in="SourceGraphic" />
              </feMerge>
            </filter>
            <filter id="cardShadow" x="-15%" y="-15%" width="130%" height="145%">
              <feDropShadow dx="0" dy="4" stdDeviation="6" floodColor="#000000" floodOpacity="0.16" />
            </filter>
            <marker
              id="meshArrow"
              viewBox="0 0 10 10"
              refX="8.5"
              refY="5"
              markerWidth="6"
              markerHeight="6"
              orient="auto-start-reverse"
            >
              <path d="M 0 1.5 L 8.5 5 L 0 8.5 z" fill="context-stroke" />
            </marker>
          </defs>

          {/* Subtle Mesh Fabric Orbit Ring in the Center */}
          {repos.length >= 2 && (
            <g opacity={0.45} pointerEvents="none">
              <circle
                cx={HUB_X}
                cy={HUB_Y}
                r={58}
                fill="none"
                stroke="var(--line-strong)"
                strokeWidth={1}
                strokeDasharray="4 6"
                className={`mesh-hub-orbit ${animate ? '' : 'paused'}`}
              />
              <circle
                cx={HUB_X}
                cy={HUB_Y}
                r={22}
                fill="var(--card)"
                stroke="var(--line)"
                strokeWidth={1}
              />
              <text
                x={HUB_X}
                y={HUB_Y + 3.5}
                textAnchor="middle"
                fill="var(--muted)"
                fontFamily="var(--font-mono)"
                fontSize="9"
                letterSpacing="0.08em"
              >
                MESH
              </text>
            </g>
          )}

          {/* Soft passive mesh web connecting repos to center fabric when there are few/no edges yet */}
          {repos.length >= 2 &&
            repos.map((r) => {
              const p = positions[r.name];
              if (!p) return null;
              return (
                <line
                  key={`fabric-${r.name}`}
                  x1={p.x}
                  y1={p.y}
                  x2={HUB_X}
                  y2={HUB_Y}
                  stroke="var(--line)"
                  strokeWidth={1}
                  strokeDasharray="2 6"
                  opacity={0.55}
                  pointerEvents="none"
                />
              );
            })}

          {/* Curved Animated Mesh Edges */}
          {routedEdges.map((item) => {
            if (!item) return null;
            const { edge: e, path, labelX, labelY, color, duration } = item;
            const isSelected = selectedEdgeId === e.id;
            const isConnected =
              activeFocusRepo !== '' && (e.src_repo === activeFocusRepo || e.dst_repo === activeFocusRepo);
            const dimmed =
              (activeFocusRepo !== '' && !isConnected) || (selectedEdgeId !== '' && !isSelected);
            const emphasized = isSelected || isConnected;
            const pathId = `mesh-edge-${e.id.replace(/[^a-zA-Z0-9_-]/g, '_')}`;

            return (
              <g
                key={e.id}
                className="mesh-edge-group"
                opacity={dimmed ? 0.16 : 1}
                onClick={(ev) => {
                  ev.stopPropagation();
                  setSelectedEdgeId(isSelected ? '' : e.id);
                }}
              >
                {/* Invisible wide hit-area for effortless clicking */}
                <path d={path} fill="none" stroke="transparent" strokeWidth={16} />

                {/* Base curved track */}
                <path
                  id={pathId}
                  d={path}
                  fill="none"
                  stroke={color}
                  strokeWidth={emphasized ? 2.4 : 1.7}
                  strokeOpacity={emphasized ? 0.45 : 0.28}
                  markerEnd="url(#meshArrow)"
                />

                {/* Animated directional signal stream */}
                <path
                  d={path}
                  fill="none"
                  stroke={color}
                  strokeWidth={emphasized ? 2.4 : 1.6}
                  strokeLinecap="round"
                  className={`mesh-edge-flow ${emphasized ? 'highlighted' : ''} ${animate ? '' : 'paused'}`}
                  markerEnd="url(#meshArrow)"
                />

                {/* Traveling glowing data packet along the Bezier curve */}
                {animate && !dimmed && (
                  <circle r={emphasized ? 4.2 : 3.2} fill={color} filter="url(#packetGlow)">
                    <animateMotion
                      dur={`${emphasized ? (duration * 0.72).toFixed(2) : duration.toFixed(2)}s`}
                      repeatCount="indefinite"
                      rotate="auto"
                    >
                      <mpath href={`#${pathId}`} />
                    </animateMotion>
                  </circle>
                )}

                {/* Midpoint protocol badge */}
                <g transform={`translate(${labelX.toFixed(1)}, ${labelY.toFixed(1)})`}>
                  <rect
                    x={-28}
                    y={-11}
                    width={56}
                    height={22}
                    rx={11}
                    fill="var(--card)"
                    stroke={emphasized ? color : 'var(--line-strong)'}
                    strokeWidth={emphasized ? 1.4 : 1}
                  />
                  <text
                    x={0}
                    y={3.5}
                    textAnchor="middle"
                    fill={emphasized ? color : 'var(--muted)'}
                    fontFamily="var(--font-mono)"
                    fontSize="10"
                    fontWeight={emphasized ? 600 : 500}
                  >
                    {e.protocol}
                  </text>
                </g>
              </g>
            );
          })}

          {/* Interactive Service Node Cards */}
          {repos.map((r) => {
            const p = positions[r.name];
            if (!p) return null;
            const isSelected = selectedRepo === r.name;
            const isHovered = hoveredRepo === r.name;
            const isConnectedToFocus =
              activeFocusRepo === '' ||
              activeFocusRepo === r.name ||
              visibleEdges.some(
                (e) =>
                  (e.src_repo === activeFocusRepo && e.dst_repo === r.name) ||
                  (e.dst_repo === activeFocusRepo && e.src_repo === r.name)
              );
            const counts = edgeCountsByRepo[r.name] || { in: 0, out: 0 };
            const statusColor = r.indexed ? 'var(--good)' : 'var(--il-gold)';
            const subText = r.indexed
              ? `${r.branch}@${(r.last_ast_sha || 'main').slice(0, 7)}`
              : 'not synced yet';

            return (
              <g
                key={r.name}
                transform={`translate(${p.x - NODE_W / 2}, ${p.y - NODE_H / 2})`}
                className={`mesh-node-group ${dragging?.name === r.name ? 'dragging' : ''}`}
                opacity={isConnectedToFocus ? 1 : 0.34}
                onPointerDown={(ev) => onNodePointerDown(r.name, ev)}
                onPointerEnter={() => setHoveredRepo(r.name)}
                onPointerLeave={() => setHoveredRepo((cur) => (cur === r.name ? '' : cur))}
                onClick={(ev) => {
                  ev.stopPropagation();
                  setSelectedEdgeId('');
                  onSelectRepo(isSelected ? '' : r.name);
                }}
              >
                {/* Breathing selection / active pulse ring */}
                {(isSelected || isHovered) && (
                  <rect
                    x={-5}
                    y={-5}
                    width={NODE_W + 10}
                    height={NODE_H + 10}
                    rx={19}
                    fill="none"
                    stroke="var(--accent)"
                    strokeWidth={1.6}
                    className={`mesh-pulse-ring ${animate ? '' : 'paused'}`}
                  />
                )}

                {/* Main Service Card */}
                <rect
                  x={0}
                  y={0}
                  width={NODE_W}
                  height={NODE_H}
                  rx={15}
                  fill="var(--card)"
                  stroke={isSelected || isHovered ? 'var(--accent)' : 'var(--line-strong)'}
                  strokeWidth={isSelected ? 2 : 1.2}
                  filter="url(#cardShadow)"
                />

                {/* Top accent bar for active selection */}
                {isSelected && (
                  <rect
                    x={16}
                    y={0}
                    width={NODE_W - 32}
                    height={3}
                    rx={1.5}
                    fill="var(--accent)"
                  />
                )}

                {/* Status LED */}
                <circle cx={17} cy={22} r={4.2} fill={statusColor} />

                {/* Repo Name */}
                <text
                  x={28}
                  y={26}
                  fill="var(--text)"
                  fontFamily="var(--font-text)"
                  fontSize="13.5"
                  fontWeight="600"
                >
                  {r.name.length > 14 ? `${r.name.slice(0, 13)}…` : r.name}
                </text>

                {/* Branch / SHA Mono Subtitle */}
                <text
                  x={16}
                  y={44}
                  fill="var(--muted)"
                  fontFamily="var(--font-mono)"
                  fontSize="10.5"
                >
                  {subText}
                </text>

                {/* Compact In/Out Mesh Traffic Counter */}
                <text
                  x={NODE_W - 12}
                  y={55}
                  textAnchor="end"
                  fill="var(--muted)"
                  fontFamily="var(--font-mono)"
                  fontSize="9.5"
                >
                  {`${counts.out}↗ ${counts.in}↙`}
                </text>
              </g>
            );
          })}
        </svg>
      </div>

      {/* Live Selection Inspector Strip */}
      <div className="mesh-inspector">
        {selectedEdge ? (
          <>
            <div>
              <div className="actions" style={{ marginBottom: 4 }}>
                <strong>
                  {selectedEdge.src_repo} → {selectedEdge.dst_repo}
                </strong>
                <span className="pill accent">{selectedEdge.protocol}</span>
                <span className="pill">
                  {selectedEdge.confidence} · {selectedEdge.source}
                </span>
              </div>
              <div className="meta mono">{selectedEdge.detail}</div>
            </div>
            <div className="actions">
              {selectedEdge.confidence === 'manual' &&
                manualLinkIds.has(selectedEdge.id) &&
                onDeleteManualLink && (
                  <button
                    type="button"
                    className="btn danger sm"
                    onClick={() => {
                      onDeleteManualLink(selectedEdge.id);
                      setSelectedEdgeId('');
                    }}
                  >
                    Delete Manual Link
                  </button>
                )}
              <button type="button" className="btn ghost sm" onClick={() => setSelectedEdgeId('')}>
                Close
              </button>
            </div>
          </>
        ) : selectedRepoObj ? (
          <>
            <div>
              <div className="actions" style={{ marginBottom: 4 }}>
                <strong>{selectedRepoObj.name}</strong>
                <span className={`pill ${selectedRepoObj.indexed ? 'ok' : 'warn'}`}>
                  {selectedRepoObj.indexed
                    ? `${selectedRepoObj.branch}@${selectedRepoObj.last_ast_sha.slice(0, 7)}`
                    : 'unindexed'}
                </span>
                <span className="pill">{selectedRepoObj.contract_count} contracts</span>
                <span className="pill">{selectedRepoObj.symbol_count} symbols</span>
              </div>
              <div className="meta">{selectedRepoObj.role || selectedRepoObj.path}</div>
            </div>
            <button type="button" className="btn ghost sm" onClick={() => onSelectRepo('')}>
              Clear Selection
            </button>
          </>
        ) : (
          <div className="meta">
            Showing <strong>{repos.length}</strong> repositories and{' '}
            <strong>{visibleEdges.length}</strong> active mesh link
            {visibleEdges.length === 1 ? '' : 's'}. Click any service card or animated edge to inspect contracts and filter dependencies.
          </div>
        )}
      </div>
    </div>
  );
}
