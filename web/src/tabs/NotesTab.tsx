import React, { useEffect, useMemo, useState } from 'react';
import { api } from '../api';
import type { AgentNote, FeatureItem, RepoNode } from '../types';

interface NotesTabProps {
  activeWS: string;
  repos: RepoNode[];
  notes: AgentNote[];
  features: FeatureItem[];
  staleCount: number;
  onRefresh: () => Promise<void>;
  notify: (msg: string, error?: boolean) => void;
}

export default function NotesTab({
  activeWS,
  repos,
  notes,
  features,
  staleCount,
  onRefresh,
  notify,
}: NotesTabProps) {
  const [noteFilter, setNoteFilter] = useState<'all' | 'needs_review' | 'verified'>('all');
  const [noteTitle, setNoteTitle] = useState('');
  const [noteBody, setNoteBody] = useState('');
  const [noteRepo, setNoteRepo] = useState('');
  const [noteFiles, setNoteFiles] = useState('');

  useEffect(() => {
    if (repos.length === 0) return;
    setNoteRepo((prev) => (prev && repos.some((r) => r.name === prev) ? prev : repos[0].name));
  }, [repos]);

  const filteredNotes = useMemo(() => {
    if (noteFilter === 'all') return notes;
    return notes.filter((n) => n.status === noteFilter);
  }, [notes, noteFilter]);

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
      await onRefresh();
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
      await onRefresh();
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
      await onRefresh();
    } catch (err) {
      notify(`Delete note failed: ${(err as Error).message}`, true);
    }
  };

  return (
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
                {repos.map((r) => (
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
          <h3 className="section-title">Synthesized Module Features ({features.length})</h3>
        </div>
        {features.length > 0 ? (
          <div className="grid-2">
            {features.map((f) => (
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
  );
}
