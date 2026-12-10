package adapters

import "github.com/danny/agent-factory/internal/store"

// TaskSpec is the structured output produced by the Planner agent.
type TaskSpec struct {
	Summary            string   `json:"summary"`
	ProjectType        string   `json:"project_type"`
	AcceptanceCriteria []string `json:"acceptance_criteria"`
	OwnedFiles         []string `json:"owned_files"`
	VerifyCommands     []string `json:"verify_commands"`
	DevCommand         string   `json:"dev_command"`
	DevReadyURL        string   `json:"dev_ready_url"`
	E2EInstructions    string   `json:"e2e_instructions"`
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
}

// RunResult captures the raw and parsed result of a headless agent run.
type RunResult struct {
	ExitCode   int
	DurationMS int64
	RawLogPath string
	ResultJSON string
	RawText    string
}
