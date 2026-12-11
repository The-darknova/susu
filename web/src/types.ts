export type TaskKind = "auto" | "quick" | "research" | "docs" | "system_ops" | "coding";

export type TaskStatus =
  | "INTAKE"
  | "PLANNING"
  | "READY"
  | "RUNNING"
  | "BUILDING"
  | "VERIFYING"
  | "STATIC_AUDIT"
  | "LIVE_PROOF"
  | "AUDITING"
  | "HUMAN_GATE"
  | "DONE"
  | "MERGED"
  | "BLOCKED"
  | "CANCELLED";

export interface Task {
  id: string;
  title: string;
  goal: string;
  repo_path: string;
  task_kind: TaskKind;
  project_type: string;
  status: TaskStatus;
  sub_stage?: string;
  needs_audit?: boolean;
  result_markdown?: string;
  priority: number;
  branch_name: string;
  worktree_path: string;
  base_branch: string;
  head_sha: string;
  builder_agent: string;
  auditor_agent: string;
  spec_json: string;
  owned_files_json: string;
  depends_on_json?: string;
  parent_id?: string;
  timeout_profile?: string;
  fix_loops: number;
  max_fix_loops: number;
  last_error: string;
  pr_url: string;
  human_note: string;
  issue_ref?: string;
  issue_claimed?: boolean;
  created_at: string;
  updated_at: string;
}

export interface TaskMessage {
  id: number;
  task_id: string;
  role: string;
  action_type: string;
  content: string;
  metadata_json: string;
  created_at: string;
}

export interface TaskEvent {
  id: number;
  task_id: string;
  level: string;
  stage: string;
  message: string;
  created_at: string;
}

export interface QuotaBucket {
  family: string;
  window: string;
  remaining_pct: number;
  resets_at: string;
}

export interface QuotaResponse {
  paused: boolean;
  active_workers: number;
  quota: {
    fetched_at: string;
    buckets?: QuotaBucket[];
    gemini_five_hour_pct: number;
    gemini_weekly_pct: number;
    claude_gpt_five_hour_pct: number;
    claude_gpt_weekly_pct: number;
    fetch_error?: string;
  };
}

export interface TaskRun {
  id: number;
  task_id: string;
  stage: string;
  agent: string;
  model: string;
  exit_code: number;
  duration_ms: number;
  input_tokens?: number;
  output_tokens?: number;
  cache_read_tokens?: number;
  total_tokens?: number;
  summary: string;
  raw_output_path: string;
  created_at: string;
}

export interface StageTarget {
  vendor: string;
  model: string;
  max_turns: number;
  timeout: string;
  idle_timeout?: string;
}

export interface StageRule {
  enforce_cross_lab: boolean;
  instructions?: string;
  primary: StageTarget;
  fallback: StageTarget;
  cross_lab_fallback?: StageTarget;
}

export interface VendorSpec {
  bin: string;
  default_model?: string;
  schema_mode?: string;
}

export interface StagesConfigResponse {
  path: string;
  config: {
    quota: {
      min_agy_pct: number;
      max_concurrency: number;
      max_fix_loops: number;
    };
    vendors?: Record<string, VendorSpec>;
    stages: Record<string, StageRule>;
  };
  default_instructions?: Record<string, string>;
}

export interface PlannedSubtask {
  key: string;
  title: string;
  goal: string;
  depends_on: string[];
  owned_files?: string[];
  acceptance_criteria?: string[];
  task_id?: string;
}

export interface TaskSpec {
  summary?: string;
  task_kind?: TaskKind;
  needs_audit?: boolean;
  repo_path?: string;
  guidelines?: string[];
  checklist?: string[];
  project_type?: string;
  acceptance_criteria?: string[];
  owned_files?: string[];
  verify_commands?: string[];
  dev_command?: string;
  dev_ready_url?: string;
  e2e_instructions?: string;
  subtasks?: PlannedSubtask[];
}

export interface CommandOutcome {
  command: string;
  exit_code: number;
  duration_ms: number;
  output_tail: string;
}

export interface ProposedAction {
  id: string;
  command: string;
  rationale: string;
  risk: string;
  rollback?: string;
  status?: string;
}

export interface ChecklistItem {
  item: string;
  passed: boolean;
  notes?: string;
}

export interface SubtaskEvidenceSummary {
  task_id: string;
  title: string;
  status: string;
  summary?: string;
  result_markdown?: string;
}

export interface EvidenceManifest {
  task_id: string;
  task_kind?: TaskKind;
  commit_sha: string;
  project_type: string;
  target_url: string;
  captured_at: string;
  screenshots: Array<{ name: string; path: string; sha256: string; note: string }>;
  video?: { path: string; sha256: string; duration_sec: number };
  console_errors_count: number;
  network_errors_count: number;
  checks: string[];
  summary?: string;
  result_markdown?: string;
  sources?: string[];
  artifact_hashes?: Record<string, string>;
  commands_run?: CommandOutcome[];
  proposed_actions?: ProposedAction[];
  checklist_results?: ChecklistItem[];
  subtask_summaries?: SubtaskEvidenceSummary[];
  verify_summary?: string;
  terminal_outputs?: CommandOutcome[];
}

export type StageTone = "blue" | "violet" | "cyan" | "amber" | "emerald" | "red" | "slate";

export type ThemeMode = "dark" | "light";

export type FilterMode = "all" | "active" | "human" | "blocked" | "merged";

export type SseStatus = "live" | "connecting" | "offline";

export interface ToastItem {
  id: number;
  tone: "info" | "success" | "error";
  message: string;
}
