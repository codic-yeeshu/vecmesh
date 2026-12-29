import React from 'react';
import { api } from '../api';
import type { MachineConfigView, WorkspaceConfigView } from '../types';

const SYNC_PROVIDERS = ['none', 's3', 'r2', 'gcs', 'minio'];
const AI_PROVIDERS = ['gemini', 'openai', 'ollama', 'none'];

interface SettingsTabProps {
  activeWS: string;
  wsCfg: WorkspaceConfigView;
  machineCfg: MachineConfigView;
  onWsCfgChange: (cfg: WorkspaceConfigView) => void;
  onMachineCfgChange: (cfg: MachineConfigView) => void;
  onRefresh: () => Promise<void>;
  notify: (msg: string, error?: boolean) => void;
}

export default function SettingsTab({
  activeWS,
  wsCfg,
  machineCfg,
  onWsCfgChange,
  onMachineCfgChange,
  onRefresh,
  notify,
}: SettingsTabProps) {
  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeWS) return;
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
      await onRefresh();
    } catch (err) {
      notify(`Save settings failed: ${(err as Error).message}`, true);
    }
  };

  return (
    <form onSubmit={handleSave} className="tab-stack">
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
              onChange={(e) => onWsCfgChange({ ...wsCfg, sync: { ...wsCfg.sync, provider: e.target.value } })}
            >
              {SYNC_PROVIDERS.map((p) => (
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
              onChange={(e) => onWsCfgChange({ ...wsCfg, sync: { ...wsCfg.sync, bucket: e.target.value } })}
              placeholder="my-vecmesh-bucket"
            />
          </div>
          <div className="field">
            <label>Endpoint (R2 / MinIO / custom S3)</label>
            <input
              value={wsCfg.sync.endpoint}
              onChange={(e) => onWsCfgChange({ ...wsCfg, sync: { ...wsCfg.sync, endpoint: e.target.value } })}
              placeholder="https://<acct>.r2.cloudflarestorage.com"
            />
          </div>
          <div className="field">
            <label>Region</label>
            <input
              value={wsCfg.sync.region}
              onChange={(e) => onWsCfgChange({ ...wsCfg, sync: { ...wsCfg.sync, region: e.target.value } })}
              placeholder="us-east-1 or auto"
            />
          </div>
          <div className="field">
            <label>Daily Token Budget (0 = unlimited)</label>
            <input
              type="number"
              value={wsCfg.policy.daily_token_budget}
              onChange={(e) =>
                onWsCfgChange({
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
              onChange={(e) => onMachineCfgChange({ ...machineCfg, embedding_provider: e.target.value })}
            >
              {AI_PROVIDERS.map((p) => (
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
              onChange={(e) => onMachineCfgChange({ ...machineCfg, embedding_model: e.target.value })}
            />
          </div>
          <div className="field">
            <label>Embedding Dims</label>
            <input
              type="number"
              value={machineCfg.embedding_dims}
              onChange={(e) =>
                onMachineCfgChange({ ...machineCfg, embedding_dims: Number(e.target.value) || 1536 })
              }
            />
          </div>
          <div className="field">
            <label>Summarizer Provider</label>
            <select
              value={machineCfg.summarizer_provider}
              onChange={(e) => onMachineCfgChange({ ...machineCfg, summarizer_provider: e.target.value })}
            >
              {AI_PROVIDERS.map((p) => (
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
              onChange={(e) => onMachineCfgChange({ ...machineCfg, summarizer_model: e.target.value })}
            />
          </div>
          <div className="field">
            <label>Ollama Host</label>
            <input
              value={machineCfg.ollama_host}
              onChange={(e) => onMachineCfgChange({ ...machineCfg, ollama_host: e.target.value })}
            />
          </div>
          <div className="field">
            <label>Default Workspace Fallback</label>
            <select
              value={machineCfg.use_default_workspace ? 'true' : 'false'}
              onChange={(e) =>
                onMachineCfgChange({ ...machineCfg, use_default_workspace: e.target.value === 'true' })
              }
            >
              <option value="false">false (explicit --workspace or CWD repo)</option>
              <option value="true">true (fallback to default workspace)</option>
            </select>
          </div>
          <div className="field">
            <label>Default Workspace Name</label>
            <input
              value={machineCfg.default_workspace}
              onChange={(e) => onMachineCfgChange({ ...machineCfg, default_workspace: e.target.value })}
              placeholder="my-workspace"
            />
          </div>
        </div>
      </section>
    </form>
  );
}
