export interface SyncJob {
  job_id: string;
  stage: string;
  cursor: string;
  status: string;
  tokens_used: number;
  last_error: string;
  updated_at: string;
}

export interface RepoNode {
  name: string;
  path: string;
  branch: string;
  role: string;
  indexed: boolean;
  last_ast_sha: string;
  last_summary_sha: string;
  file_count: number;
  symbol_count: number;
  edge_count: number;
  chunk_count: number;
  contract_count: number;
  vec_count: number;
  feature_count: number;
  commit_count: number;
  note_count: number;
  stale_note_count: number;
  embedding_model: string;
  embedding_dims: string;
  jobs: SyncJob[];
}

export interface CrossEdge {
  id: string;
  src_repo: string;
  dst_repo: string;
  protocol: string;
  detail: string;
  confidence: string;
  source: string;
}

export interface FeatureItem {
  repo: string;
  id: string;
  domain: string;
  title: string;
  summary_md: string;
  entry_files: string[];
  updated_sha: string;
  updated_at: string;
}

export interface PinnedFile {
  path: string;
  content_hash: string;
}

export interface AgentNote {
  id: string;
  repo: string;
  scope: string;
  title: string;
  body_md: string;
  pinned_files: PinnedFile[];
  status: 'verified' | 'needs_review' | 'obsolete';
  updated_at: string;
}

export interface WorkspaceGraph {
  workspace: string;
  sync_provider: string;
  repos: RepoNode[];
  edges: CrossEdge[];
  features: FeatureItem[];
}

export interface MachineConfigView {
  default_workspace: string;
  use_default_workspace: boolean;
  embedding_provider: string;
  embedding_model: string;
  embedding_dims: number;
  summarizer_provider: string;
  summarizer_model: string;
  ollama_host: string;
  openai_base_url: string;
  gemini_key_configured: boolean;
  openai_key_configured: boolean;
}

export interface WorkspaceConfigView {
  name: string;
  sync: {
    provider: string;
    bucket: string;
    endpoint: string;
    region: string;
    prefix: string;
    encryption: string;
    auto_push: boolean;
  };
  policy: {
    recent_merges: number;
    diff_jump_threshold: number;
    daily_token_budget: number;
  };
}

export interface StreamEvent {
  time: string;
  kind: string;
  message: string;
}
