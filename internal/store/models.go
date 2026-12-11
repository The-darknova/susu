package store

import "time"

// TaskStatus represents a lane in the agent-factory Kanban state machine.
type TaskStatus string

const (
	StatusIntake      TaskStatus = "INTAKE"
	StatusPlanning    TaskStatus = "PLANNING"
	StatusReady       TaskStatus = "READY"
	StatusRunning     TaskStatus = "RUNNING"
	StatusBuilding    TaskStatus = "BUILDING"
	StatusVerifying   TaskStatus = "VERIFYING"
	StatusStaticAudit TaskStatus = "STATIC_AUDIT"
	StatusLiveProof   TaskStatus = "LIVE_PROOF"
	StatusAuditing    TaskStatus = "AUDITING"
	StatusHumanGate   TaskStatus = "HUMAN_GATE"
	StatusDone        TaskStatus = "DONE"
	StatusMerged      TaskStatus = "MERGED"
	StatusBlocked     TaskStatus = "BLOCKED"
	StatusCancelled   TaskStatus = "CANCELLED"
)

// IsTerminalDone reports whether a task status represents completed work.
func IsTerminalDone(s TaskStatus) bool {
	return s == StatusDone || s == StatusMerged
}

// TaskKind classifies the workflow and evidence contract routed by the Planner.
type TaskKind string

const (
	TaskKindAuto      TaskKind = "auto"
	TaskKindQuick     TaskKind = "quick"
	TaskKindResearch  TaskKind = "research"
	TaskKindDocs      TaskKind = "docs"
	TaskKindSystemOps TaskKind = "system_ops"
	TaskKindCoding    TaskKind = "coding"
)

// ProjectType governs how live proof verification executes for coding tasks.
type ProjectType string

const (
	ProjectAuto ProjectType = "auto"
	ProjectWeb  ProjectType = "web"
	ProjectAPI  ProjectType = "api"
	ProjectCLI  ProjectType = "cli"
)

// AgentVendor identifies which CLI runtime executes a stage.
type AgentVendor string

const (
	AgentAgy  AgentVendor = "agy"
	AgentGrok AgentVendor = "grok"
)

// Task represents a single card on the Kanban board.
type Task struct {
	ID              string      `json:"id"`
	Title           string      `json:"title"`
	Goal            string      `json:"goal"`
	RepoPath        string      `json:"repo_path"`
	TaskKind        TaskKind    `json:"task_kind"`
	ProjectType     ProjectType `json:"project_type"`
	Status          TaskStatus  `json:"status"`
	SubStage        string      `json:"sub_stage"`
	NeedsAudit      bool        `json:"needs_audit"`
	ResultMarkdown  string      `json:"result_markdown"`
	Priority        int         `json:"priority"`
	BranchName      string      `json:"branch_name"`
	WorktreePath    string      `json:"worktree_path"`
	BaseBranch      string      `json:"base_branch"`
	HeadSHA         string      `json:"head_sha"`
	BuilderAgent    AgentVendor `json:"builder_agent"`
	AuditorAgent    AgentVendor `json:"auditor_agent"`
	SpecJSON        string      `json:"spec_json"`
	OwnedFilesJSON  string      `json:"owned_files_json"`
	DependsOnJSON   string      `json:"depends_on_json"`
	ParentID        string      `json:"parent_id"`
	TimeoutProfile  string      `json:"timeout_profile"`
	FixLoops        int         `json:"fix_loops"`
	MaxFixLoops     int         `json:"max_fix_loops"`
	LastFailureHash string      `json:"last_failure_hash"`
	LastError       string      `json:"last_error"`
	PRURL           string      `json:"pr_url"`
	HumanNote       string      `json:"human_note"`
	IssueRef        string      `json:"issue_ref"`
	IssueClaimed    bool        `json:"issue_claimed"`
	CreatedAt       time.Time   `json:"created_at"`
	UpdatedAt       time.Time   `json:"updated_at"`
}

// TaskMessage represents one turn in a card's threaded Human Gate and Planner conversation.
type TaskMessage struct {
	ID           int64     `json:"id"`
	TaskID       string    `json:"task_id"`
	Role         string    `json:"role"`
	ActionType   string    `json:"action_type"`
	Content      string    `json:"content"`
	MetadataJSON string    `json:"metadata_json"`
	CreatedAt    time.Time `json:"created_at"`
}

// TaskRun records one agent or deterministic runner execution for a task.
type TaskRun struct {
	ID              int64     `json:"id"`
	TaskID          string    `json:"task_id"`
	Stage           string    `json:"stage"`
	Agent           string    `json:"agent"`
	Model           string    `json:"model"`
	ExitCode        int       `json:"exit_code"`
	DurationMS      int64     `json:"duration_ms"`
	InputTokens     int64     `json:"input_tokens"`
	OutputTokens    int64     `json:"output_tokens"`
	CacheReadTokens int64     `json:"cache_read_tokens"`
	TotalTokens     int64     `json:"total_tokens"`
	Summary         string    `json:"summary"`
	RawOutputPath   string    `json:"raw_output_path"`
	CreatedAt       time.Time `json:"created_at"`
}

// Event represents an immutable log/telemetry entry broadcast over SSE.
type Event struct {
	ID          int64     `json:"id"`
	TaskID      string    `json:"task_id"`
	Level       string    `json:"level"`
	Stage       string    `json:"stage"`
	Message     string    `json:"message"`
	PayloadJSON string    `json:"payload_json"`
	CreatedAt   time.Time `json:"created_at"`
}

// EvidenceRecord holds the verified proof manifest bound to a commit SHA.
type EvidenceRecord struct {
	TaskID       string    `json:"task_id"`
	CommitSHA    string    `json:"commit_sha"`
	ManifestJSON string    `json:"manifest_json"`
	Verified     bool      `json:"verified"`
	VerifiedAt   time.Time `json:"verified_at"`
}

// CreateTaskInput defines the fields accepted when adding a new task card.
type CreateTaskInput struct {
	Title          string
	Goal           string
	RepoPath       string
	TaskKind       TaskKind
	ProjectType    ProjectType
	NeedsAudit     *bool
	SubStage       string
	Priority       int
	BuilderAgent   AgentVendor
	MaxFixLoops    int
	DependsOn      []string
	ParentID       string
	TimeoutProfile string
	IssueRef       string
	IssueClaimed   bool
}
