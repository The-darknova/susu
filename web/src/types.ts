export type TaskStatus =
  | "INTAKE"
  | "PLANNING"
  | "READY"
  | "BUILDING"
  | "VERIFYING"
  | "STATIC_AUDIT"
  | "LIVE_PROOF"
  | "HUMAN_GATE"
  | "MERGED"
  | "BLOCKED"
  | "CANCELLED";

export interface Task {
  id: string;
  title: string;
  goal: string;
  repo_path: string;
  project_type: string;
  status: TaskStatus;
  priority: number;
  branch_name: string;
  worktree_path: string;
  base_branch: string;
  head_sha: string;
  builder_agent: string;
  auditor_agent: string;
  spec_json: string;
  owned_files_json: string;
  fix_loops: number;
  max_fix_loops: number;
  last_error: string;
  pr_url: string;
  human_note: string;
  created_at: string;
  updated_at: string;
}

export interface TaskEvent {
  id: number;
  task_id: string;
  level: string;
  stage: string;
  message: string;
  created_at: string;
}

export interface QuotaResponse {
  paused: boolean;
  active_workers: number;
  quota: {
    fetched_at: string;
    gemini_five_hour_pct: number;
    gemini_weekly_pct: number;
    claude_gpt_five_hour_pct: number;
    claude_gpt_weekly_pct: number;
    fetch_error?: string;
  };
}

export interface EvidenceManifest {
  task_id: string;
  commit_sha: string;
  project_type: string;
  target_url: string;
  captured_at: string;
  screenshots: Array<{ name: string; path: string; sha256: string; note: string }>;
  video?: { path: string; sha256: string; duration_sec: number };
  console_errors_count: number;
  network_errors_count: number;
  checks: string[];
}
