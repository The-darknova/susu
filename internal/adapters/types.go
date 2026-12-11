package adapters

import "github.com/danny/agent-factory/internal/store"

// PlannedSubtask describes one atomic child card proposed by the Planner when decomposing a large task.
type PlannedSubtask struct {
	Key                string   `json:"key"`
	Title              string   `json:"title"`
	Goal               string   `json:"goal"`
	DependsOn          []string `json:"depends_on"`
	TaskKind           string   `json:"task_kind,omitempty"`
	NeedsAudit         *bool    `json:"needs_audit,omitempty"`
	Guidelines         []string `json:"guidelines,omitempty"`
	Checklist          []string `json:"checklist,omitempty"`
	OwnedFiles         []string `json:"owned_files,omitempty"`
	AcceptanceCriteria []string `json:"acceptance_criteria,omitempty"`
	IssueRef           string   `json:"issue_ref,omitempty"`
	TaskID             string   `json:"task_id,omitempty"`
}

// TaskSpec is the structured output produced by the Planner agent.
type TaskSpec struct {
	Summary            string           `json:"summary"`
	TaskKind           string           `json:"task_kind"`
	NeedsAudit         bool             `json:"needs_audit"`
	RepoPath           string           `json:"repo_path,omitempty"`
	Guidelines         []string         `json:"guidelines,omitempty"`
	Checklist          []string         `json:"checklist,omitempty"`
	ProjectType        string           `json:"project_type"`
	AcceptanceCriteria []string         `json:"acceptance_criteria"`
	OwnedFiles         []string         `json:"owned_files"`
	VerifyCommands     []string         `json:"verify_commands"`
	DevCommand         string           `json:"dev_command"`
	DevReadyURL        string           `json:"dev_ready_url"`
	E2EInstructions    string           `json:"e2e_instructions"`
	Subtasks           []PlannedSubtask `json:"subtasks,omitempty"`
}

// ExecutedCommand captures one shell command executed by a non-coding Runner.
type ExecutedCommand struct {
	Command       string `json:"command"`
	ExitCode      int    `json:"exit_code"`
	OutputExcerpt string `json:"output_excerpt"`
}

// ProposedAction describes a privileged or destructive action proposed by system_ops for human approval.
type ProposedAction struct {
	ID        string `json:"id"`
	Command   string `json:"command"`
	Rationale string `json:"rationale"`
	Risk      string `json:"risk"`
	Rollback  string `json:"rollback,omitempty"`
}

// RunnerReport is the structured output produced by non-coding Runners (quick, research, docs, system_ops).
type RunnerReport struct {
	Summary         string            `json:"summary"`
	ResultMarkdown  string            `json:"result_markdown"`
	Sources         []string          `json:"sources,omitempty"`
	Artifacts       []string          `json:"artifacts,omitempty"`
	CommandsRun     []ExecutedCommand `json:"commands_run,omitempty"`
	ProposedActions []ProposedAction  `json:"proposed_actions,omitempty"`
	Notes           string            `json:"notes,omitempty"`
}

// SubtaskDisposition tells the orchestrator how to handle one child task during a Human Gate replan.
type SubtaskDisposition struct {
	TaskID    string   `json:"task_id,omitempty"`
	Key       string   `json:"key,omitempty"`
	Action    string   `json:"action"` // "keep" | "redo" | "revalidate" | "cancel" | "add"
	Title     string   `json:"title,omitempty"`
	Goal      string   `json:"goal,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	DependsOn []string `json:"depends_on,omitempty"`
}

// FinalizerAction describes a deterministic post-completion action requested at the Human Gate.
type FinalizerAction struct {
	Type    string `json:"type"` // "create_pr" | "push_branch" | "merge_local" | "export_file" | "run_approved_cmd" | "mark_done"
	Target  string `json:"target,omitempty"`
	Command string `json:"command,omitempty"`
	Notes   string `json:"notes,omitempty"`
}

// HumanGateDirective is the Planner output when interpreting a human instruction at HUMAN_GATE.
type HumanGateDirective struct {
	Mode              string               `json:"mode"` // "execute_action" | "replan_loop" | "direct_reply"
	ReplyMarkdown     string               `json:"reply_markdown"`
	Actions           []FinalizerAction    `json:"actions,omitempty"`
	UpdatedGuidelines []string             `json:"updated_guidelines,omitempty"`
	UpdatedChecklist  []string             `json:"updated_checklist,omitempty"`
	SubtaskPlan       []SubtaskDisposition `json:"subtask_plan,omitempty"`
}

// BuildReport is the structured output produced by the Builder agent.
type BuildReport struct {
	CommitMessage string   `json:"commit_message"`
	ChangedFiles  []string `json:"changed_files"`
	Summary       string   `json:"summary"`
	E2ETestPath   string   `json:"e2e_test_path"`
	Notes         string   `json:"notes"`
}

// AuditFinding describes one issue raised by the cross-lab Auditor.
type AuditFinding struct {
	Severity    string `json:"severity"`
	File        string `json:"file"`
	Description string `json:"description"`
	FixHint     string `json:"fix_hint"`
}

// AuditVerdict is the fail-closed structured output from Static and Live Proof Auditors.
type AuditVerdict struct {
	Verdict          string         `json:"verdict"`
	Summary          string         `json:"summary"`
	Findings         []AuditFinding `json:"findings"`
	VisualCheckNotes string         `json:"visual_check_notes"`
	Confidence       float64        `json:"confidence"`
}

// RunRequest configures a single headless agent invocation.
type RunRequest struct {
	TaskID              string
	Stage               string
	Vendor              store.AgentVendor
	VendorBin           string
	VendorArgs          []string
	SchemaFlag          string
	SchemaMode          string
	VendorEnv           map[string]string
	Model               string
	WorkDir             string
	Prompt              string
	SchemaJSON          string
	MaxTurns            int
	TimeoutDuration     string
	IdleTimeoutDuration string
	LogDir              string
	OnLine              func(line string)
	OnWarn              func(msg string)
}

// TokenUsage captures input, output, cached, and total tokens reported by an agent CLI.
type TokenUsage struct {
	InputTokens     int64 `json:"input_tokens"`
	OutputTokens    int64 `json:"output_tokens"`
	CacheReadTokens int64 `json:"cache_read_tokens"`
	TotalTokens     int64 `json:"total_tokens"`
}

// RunResult captures the raw and parsed result of a headless agent run.
type RunResult struct {
	ExitCode   int
	DurationMS int64
	RawLogPath string
	ResultJSON string
	RawText    string
	Usage      TokenUsage
}
