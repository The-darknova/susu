package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/danny/agent-factory/internal/adapters"
	"github.com/danny/agent-factory/internal/proof"
	"github.com/danny/agent-factory/internal/quota"
	"github.com/danny/agent-factory/internal/store"
	"github.com/danny/agent-factory/internal/worktree"
)

// Config configures the orchestrator daemon.
type Config struct {
	MaxConcurrency int
	MinAgyQuotaPct int
	ConfigPath     string
	WorktreesRoot  string
	EvidenceRoot   string
	LogsRoot       string
	RunnerScript   string
	PollInterval   time.Duration
}

// Orchestrator drives Kanban cards autonomously from INTAKE to HUMAN_GATE.
type Orchestrator struct {
	store  *store.Store
	cfg    Config
	poller *quota.Poller
	router *quota.Router
	ports  *proof.PortPool

	mu      sync.Mutex
	active  map[string]context.CancelFunc
	wakeCh  chan struct{}
}

// New creates an Orchestrator wired with quota polling, port allocation, and persistence.
func New(s *store.Store, cfg Config) *Orchestrator {
	home, _ := os.UserHomeDir()
	if cfg.MaxConcurrency <= 0 {
		cfg.MaxConcurrency = 2
	}
	if cfg.MinAgyQuotaPct <= 0 {
		cfg.MinAgyQuotaPct = 20
	}
	if cfg.WorktreesRoot == "" {
		cfg.WorktreesRoot = filepath.Join(home, ".local", "share", "agent-factory", "worktrees")
	}
	if cfg.EvidenceRoot == "" {
		cfg.EvidenceRoot = filepath.Join(home, ".local", "share", "agent-factory", "evidence")
	}
	if cfg.LogsRoot == "" {
		cfg.LogsRoot = filepath.Join(home, ".local", "share", "agent-factory", "logs")
	}
	if cfg.ConfigPath == "" {
		cfg.ConfigPath = quota.DefaultConfigPath()
	}
	_ = quota.EnsureDefaultConfig(cfg.ConfigPath)
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 3 * time.Second
	}

	return &Orchestrator{
		store:  s,
		cfg:    cfg,
		poller: quota.NewPoller(60 * time.Second),
		router: quota.NewRouter(cfg.MinAgyQuotaPct),
		ports:  proof.NewPortPool(4400, 4499),
		active: make(map[string]context.CancelFunc),
		wakeCh: make(chan struct{}, 4),
	}
}

// EffectiveConfig returns the configured YAML path and loaded stage routing rules.
func (o *Orchestrator) EffectiveConfig(repoPath string) (string, quota.StagesConfig) {
	cfg, _ := quota.LoadEffectiveConfig(o.cfg.ConfigPath, repoPath)
	return o.cfg.ConfigPath, cfg
}

// Wake nudges the dispatch loop immediately after new tasks or user actions.
func (o *Orchestrator) Wake() {
	select {
	case o.wakeCh <- struct{}{}:
	default:
	}
}

// QuotaSnapshot returns the latest cached `agy usage` snapshot.
func (o *Orchestrator) QuotaSnapshot(ctx context.Context) quota.Snapshot {
	return o.poller.Snapshot(ctx)
}

// ActiveCount returns how many cards currently have running workers.
func (o *Orchestrator) ActiveCount() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.active)
}

// EvidenceDir returns the local directory storing artifacts for taskID.
func (o *Orchestrator) EvidenceDir(taskID string) string {
	return filepath.Join(o.cfg.EvidenceRoot, taskID)
}

// Start runs startup crash recovery and then the orchestrator loop until ctx is cancelled.
func (o *Orchestrator) Start(ctx context.Context) {
	o.ReconcileOnStart()
	ticker := time.NewTicker(o.cfg.PollInterval)
	defer ticker.Stop()

	for {
		o.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-o.wakeCh:
		}
	}
}

// ReconcileOnStart recovers tasks left in mid-flight states after an unclean daemon restart.
func (o *Orchestrator) ReconcileOnStart() {
	midFlight, err := o.store.ListTasks(
		store.StatusPlanning,
		store.StatusBuilding,
		store.StatusVerifying,
		store.StatusStaticAudit,
		store.StatusLiveProof,
	)
	if err != nil {
		return
	}
	for _, t := range midFlight {
		if t.WorktreePath != "" {
			if _, statErr := os.Stat(t.WorktreePath); os.IsNotExist(statErr) {
				prev := t.Status
				t.WorktreePath = ""
				_ = o.store.UpdateTask(t)
				t.Status = store.StatusReady
				_ = o.store.UpdateTask(t)
				_ = o.store.AppendEvent(t.ID, "warn", string(store.StatusReady), fmt.Sprintf("Recovered after restart from %s: missing worktree reset to READY", prev), "{}")
				continue
			}
		}
		_ = o.store.AppendEvent(t.ID, "warn", string(t.Status), fmt.Sprintf("Daemon restarted while task was in %s; resuming", t.Status), "{}")
	}
}

func (o *Orchestrator) tick(ctx context.Context) {
	paused, err := o.store.IsPaused()
	if err != nil || paused {
		return
	}

	tasks, err := o.store.ListTasks(
		store.StatusIntake,
		store.StatusReady,
		store.StatusPlanning,
		store.StatusBuilding,
		store.StatusVerifying,
		store.StatusStaticAudit,
		store.StatusLiveProof,
	)
	if err != nil || len(tasks) == 0 {
		return
	}

	// Track currently owned files across all active worktrees to avoid concurrent collisions.
	activeFiles := o.collectActiveOwnedFiles(tasks)

	for _, t := range tasks {
		o.mu.Lock()
		running := o.active[t.ID] != nil
		count := len(o.active)
		o.mu.Unlock()
		if running {
			continue
		}
		if count >= o.cfg.MaxConcurrency {
			break
		}

		// Dependency & file-overlap checks before picking up a READY card.
		if t.Status == store.StatusReady {
			if okDeps, waitID := o.store.AreDependenciesMet(t); !okDeps {
				_ = o.store.AppendEvent(t.ID, "info", string(t.Status), fmt.Sprintf("Waiting for parent task %s to merge", waitID), "{}")
				continue
			}
			candFiles := parseStringSlice(t.OwnedFilesJSON)
			if overlap, file := worktree.HasFileOverlap(activeFiles, candFiles); overlap {
				_ = o.store.AppendEvent(t.ID, "info", string(t.Status), fmt.Sprintf("Waiting for file lock release on %s", file), "{}")
				continue
			}
			activeFiles = append(activeFiles, candFiles...)
		}

		tctx, cancel := context.WithCancel(ctx)
		o.mu.Lock()
		o.active[t.ID] = cancel
		o.mu.Unlock()

		go func(taskCopy store.Task) {
			defer func() {
				cancel()
				o.mu.Lock()
				delete(o.active, taskCopy.ID)
				o.mu.Unlock()
				o.Wake()
			}()
			o.advanceTask(tctx, &taskCopy)
		}(*t)
	}
}

func (o *Orchestrator) collectActiveOwnedFiles(tasks []*store.Task) []string {
	var files []string
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, t := range tasks {
		if o.active[t.ID] != nil || (t.WorktreePath != "" && t.Status != store.StatusReady && t.Status != store.StatusIntake) {
			files = append(files, parseStringSlice(t.OwnedFilesJSON)...)
		}
	}
	return files
}

func (o *Orchestrator) advanceTask(ctx context.Context, t *store.Task) {
	switch t.Status {
	case store.StatusIntake:
		if err := o.store.Transition(t, store.StatusPlanning, "Starting architecture plan"); err != nil {
			return
		}
		o.runPlanning(ctx, t)
	case store.StatusPlanning:
		o.runPlanning(ctx, t)
	case store.StatusReady, store.StatusBuilding:
		o.runBuilding(ctx, t)
	case store.StatusVerifying:
		o.runVerifying(ctx, t)
	case store.StatusStaticAudit:
		o.runStaticAudit(ctx, t)
	case store.StatusLiveProof:
		o.runLiveProofStage(ctx, t)
	}
}

func (o *Orchestrator) runPlanning(ctx context.Context, t *store.Task) {
	snap := o.poller.Snapshot(ctx)
	_, stagesCfg := o.EffectiveConfig(t.RepoPath)
	plan := o.router.SelectForStage("planning", stagesCfg, snap, "", "")

	prompt := fmt.Sprintf(`You are the Principal Architect for agent-factory.
Analyze the repository at %s and decompose the user goal into a crisp executable contract.

USER GOAL:
%s

PROJECT TYPE HINT: %s

RULES:
- Stay strictly read-only and fast during PLANNING: inspect directory layout, package/cargo manifests, and only the relevant source files.
- Do NOT run full builds, test suites, or linters during PLANNING (those run in VERIFYING).

Return STRICT JSON matching the schema:
- summary: concise implementation plan
- project_type: "web", "api", or "cli"
- acceptance_criteria: concrete testable assertions
- owned_files: relative file paths this task is allowed to touch
- verify_commands: deterministic shell commands to build, lint, and test (e.g. ["go test ./...", "bun run build"])
- dev_command: shell command to start the app on port {PORT} if web/api (e.g. "PORT={PORT} bun run dev -- --port {PORT}"), or "" for cli
- dev_ready_url: readiness HTTP URL if web/api (e.g. "http://127.0.0.1:{PORT}"), or "" for cli
- e2e_instructions: short step-by-step instructions for live browser/runtime proof verification`, t.RepoPath, t.Goal, t.ProjectType)

	res, _, err := o.invokeAgentWithFallback(ctx, t, "planning", "PLANNING", stagesCfg, plan, t.RepoPath, prompt, adapters.TaskSpecSchema)
	if err != nil {
		o.blockTask(t, "PLANNING", err.Error())
		return
	}

	var spec adapters.TaskSpec
	if err := json.Unmarshal([]byte(res.ResultJSON), &spec); err != nil {
		o.blockTask(t, "PLANNING", fmt.Sprintf("invalid TaskSpec JSON: %v", err))
		return
	}

	if t.ProjectType == store.ProjectAuto && spec.ProjectType != "" {
		t.ProjectType = store.ProjectType(spec.ProjectType)
	}
	specBytes, _ := json.Marshal(spec)
	ownedBytes, _ := json.Marshal(spec.OwnedFiles)
	t.SpecJSON = string(specBytes)
	t.OwnedFilesJSON = string(ownedBytes)
	t.LastError = ""
	_ = o.store.UpdateTask(t)
	_ = o.store.Transition(t, store.StatusReady, "Architecture contract ready")
}

func (o *Orchestrator) runBuilding(ctx context.Context, t *store.Task) {
	if t.WorktreePath == "" {
		branch, wtPath, baseBranch, err := worktree.Create(t.RepoPath, o.cfg.WorktreesRoot, t.ID, t.Title)
		if err != nil {
			o.blockTask(t, "BUILDING", fmt.Sprintf("worktree setup failed: %v", err))
			return
		}
		t.BranchName = branch
		t.WorktreePath = wtPath
		t.BaseBranch = baseBranch
		_ = o.store.UpdateTask(t)
	}
	if t.Status == store.StatusReady {
		if err := o.store.Transition(t, store.StatusBuilding, "Provisioned worktree "+t.WorktreePath); err != nil {
			return
		}
	}

	snap := o.poller.Snapshot(ctx)
	_, stagesCfg := o.EffectiveConfig(t.RepoPath)
	plan := o.router.SelectForStage("building", stagesCfg, snap, "", t.BuilderAgent)
	t.BuilderAgent = plan.Vendor
	t.AuditorAgent = store.OppositeAgent(plan.Vendor)
	_ = o.store.UpdateTask(t)

	var feedbackBlock string
	if t.HumanNote != "" {
		feedbackBlock += "\nHUMAN REVIEWER FEEDBACK (HIGHEST PRIORITY):\n" + t.HumanNote + "\n"
	}
	if t.LastError != "" {
		feedbackBlock += "\nPREVIOUS FAILURE / AUDIT FINDINGS TO FIX:\n" + t.LastError + "\nFirst inspect `git status` and `git diff` in this worktree and continue from any valid partial work already present instead of discarding progress.\n"
	}

	prompt := fmt.Sprintf(`You are an autonomous Software Engineer working inside an isolated Git worktree at %s.
Implement the task completely and cleanly (production-ready code, tests, no placeholders).

TASK TITLE: %s
GOAL:
%s

SPEC CONTRACT (JSON):
%s
%s
RULES:
1. Only modify files relevant to this task.
2. Run relevant local checks before finishing.
3. Return STRICT JSON matching the BuildReport schema.`, t.WorktreePath, t.Title, t.Goal, t.SpecJSON, feedbackBlock)

	res, usedPlan, err := o.invokeAgentWithFallback(ctx, t, "building", "BUILDING", stagesCfg, plan, t.WorktreePath, prompt, adapters.BuildReportSchema)
	if usedPlan.Vendor != "" && usedPlan.Vendor != t.BuilderAgent {
		t.BuilderAgent = usedPlan.Vendor
		t.AuditorAgent = store.OppositeAgent(usedPlan.Vendor)
		_ = o.store.UpdateTask(t)
	}
	if err != nil {
		o.handleFailureLoop(t, "BUILDING", err.Error())
		return
	}

	var report adapters.BuildReport
	commitMsg := "feat: " + t.Title
	if json.Unmarshal([]byte(res.ResultJSON), &report) == nil && strings.TrimSpace(report.CommitMessage) != "" {
		commitMsg = report.CommitMessage
	}

	headSHA, _, err := worktree.CommitAll(t.WorktreePath, commitMsg)
	if err != nil {
		o.blockTask(t, "BUILDING", fmt.Sprintf("git commit failed: %v", err))
		return
	}
	t.HeadSHA = headSHA
	t.HumanNote = ""
	_ = o.store.UpdateTask(t)
	_ = o.store.Transition(t, store.StatusVerifying, "Committed "+headSHA[:min(8, len(headSHA))])
}

func (o *Orchestrator) runVerifying(ctx context.Context, t *store.Task) {
	var spec adapters.TaskSpec
	_ = json.Unmarshal([]byte(t.SpecJSON), &spec)

	start := time.Now()
	rep := proof.RunVerifyCommands(ctx, t.WorktreePath, spec.VerifyCommands)
	exitCode := 0
	if !rep.Passed {
		exitCode = 1
	}
	_ = o.store.RecordRun(store.TaskRun{
		TaskID:     t.ID,
		Stage:      "VERIFYING",
		Agent:      "deterministic",
		Model:      "shell",
		ExitCode:   exitCode,
		DurationMS: time.Since(start).Milliseconds(),
		Summary:    rep.Summary,
	})

	if !rep.Passed {
		b, _ := json.MarshalIndent(rep, "", "  ")
		o.handleFailureLoop(t, "VERIFYING", string(b))
		return
	}

	t.LastError = ""
	_ = o.store.UpdateTask(t)
	_ = o.store.Transition(t, store.StatusStaticAudit, rep.Summary)
}

func (o *Orchestrator) runStaticAudit(ctx context.Context, t *store.Task) {
	diff, err := worktree.Diff(t.WorktreePath, t.BaseBranch)
	if err != nil {
		o.blockTask(t, "STATIC_AUDIT", fmt.Sprintf("git diff failed: %v", err))
		return
	}
	if len(diff) > 28000 {
		diff = diff[:28000] + "\n... [diff truncated for context limit]"
	}

	snap := o.poller.Snapshot(ctx)
	_, stagesCfg := o.EffectiveConfig(t.RepoPath)
	plan := o.router.SelectForStage("static_audit", stagesCfg, snap, t.BuilderAgent, "")

	prompt := fmt.Sprintf(`You are a hostile Cross-Lab Adversarial Code Auditor (%s reviewing %s work).
Inspect the git diff against the goal and spec contract. Hunt for bugs, security issues, missing edge cases, or spec violations.

GOAL: %s
SPEC CONTRACT:
%s

GIT DIFF:
%s

Return STRICT JSON matching the AuditVerdict schema. Set verdict to "APPROVED" only if ready for live runtime proof; otherwise "REVISE" with concrete file + fix_hint findings.`,
		plan.Vendor, t.BuilderAgent, t.Goal, t.SpecJSON, diff)

	res, _, err := o.invokeAgentWithFallback(ctx, t, "static_audit", "STATIC_AUDIT", stagesCfg, plan, t.WorktreePath, prompt, adapters.AuditVerdictSchema)
	if err != nil {
		o.handleFailureLoop(t, "STATIC_AUDIT", err.Error())
		return
	}

	var verdict adapters.AuditVerdict
	if err := json.Unmarshal([]byte(res.ResultJSON), &verdict); err != nil {
		o.handleFailureLoop(t, "STATIC_AUDIT", fmt.Sprintf("invalid AuditVerdict JSON: %v", err))
		return
	}

	if verdict.Verdict != "APPROVED" {
		b, _ := json.MarshalIndent(verdict, "", "  ")
		if verdict.Verdict == "ESCALATE" {
			o.blockTask(t, "STATIC_AUDIT", string(b))
			return
		}
		o.handleFailureLoop(t, "STATIC_AUDIT", string(b))
		return
	}

	t.LastError = ""
	_ = o.store.UpdateTask(t)
	_ = o.store.Transition(t, store.StatusLiveProof, "Cross-lab static audit approved")
}

func (o *Orchestrator) runLiveProofStage(ctx context.Context, t *store.Task) {
	var spec adapters.TaskSpec
	_ = json.Unmarshal([]byte(t.SpecJSON), &spec)

	headSHA, err := worktree.HeadSHA(t.WorktreePath)
	if err != nil {
		o.blockTask(t, "LIVE_PROOF", fmt.Sprintf("head sha check failed: %v", err))
		return
	}
	t.HeadSHA = headSHA

	var verifyOutcomes []proof.CommandOutcome
	var verifySummary string
	if t.ProjectType == store.ProjectCLI || t.ProjectType == store.ProjectAPI {
		rep := proof.RunVerifyCommands(ctx, t.WorktreePath, spec.VerifyCommands)
		verifyOutcomes = rep.Outcomes
		verifySummary = rep.Summary
	}

	evDir := o.EvidenceDir(t.ID)
	_, err = proof.RunLiveProof(ctx, proof.LiveProofOptions{
		TaskID:             t.ID,
		WorktreePath:       t.WorktreePath,
		ProjectType:        string(t.ProjectType),
		CommitSHA:          headSHA,
		DevCommand:         spec.DevCommand,
		DevReadyURL:        spec.DevReadyURL,
		RunnerScriptPath:   o.cfg.RunnerScript,
		EvidenceDir:        evDir,
		AcceptanceCriteria: spec.AcceptanceCriteria,
		VerifySummary:      verifySummary,
		VerifyOutcomes:     verifyOutcomes,
		Ports:              o.ports,
	})
	if err != nil {
		o.handleFailureLoop(t, "LIVE_PROOF", err.Error())
		return
	}

	// Deterministic fail-closed media & SHA verification before calling the LLM Auditor.
	validated, err := proof.ValidateEvidence(ctx, evDir, headSHA, string(t.ProjectType))
	if err != nil {
		o.handleFailureLoop(t, "LIVE_PROOF", "Evidence integrity failed: "+err.Error())
		return
	}

	// Opposite-model Auditor inspects captured screenshots/evidence and runs optional exploratory browser check.
	snap := o.poller.Snapshot(ctx)
	_, stagesCfg := o.EffectiveConfig(t.RepoPath)
	plan := o.router.SelectForStage("live_proof", stagesCfg, snap, t.BuilderAgent, "")

	var screenshotPaths []string
	for i, sc := range validated.Screenshots {
		if i >= 5 {
			break
		}
		screenshotPaths = append(screenshotPaths, filepath.Join(evDir, sc.Path))
	}

	prompt := fmt.Sprintf(`You are the Final Live Runtime & Visual QA Auditor.
Deterministic Playwright verification just ran on commit %s and recorded:
- Target URL: %s
- Console errors: %d
- Network 5xx errors: %d
- Video duration: %.2fs
- Screenshot files on disk (inspect them if your tools support images): %s
- Checks run: %v

ACCEPTANCE CRITERIA:
%v

E2E INSTRUCTIONS:
%s

If this is a web/UI change and you want to verify additional interactive flows in a real browser, you may use:
  agent-browser --executable-path /usr/sbin/chromium open <url>
  agent-browser snapshot -i
  agent-browser close
(Remember to start/stop any temporary server cleanly if needed, or evaluate the captured evidence directly.)

Return STRICT JSON AuditVerdict:
- "APPROVED" if the runtime behavior, logs, and visual evidence satisfy every acceptance criterion.
- "REVISE" if you find any visual defect, broken flow, or missing criterion.`,
		headSHA, validated.TargetURL, validated.ConsoleErrorsCount, validated.NetworkErrorsCount,
		videoDuration(validated), strings.Join(screenshotPaths, ", "), validated.Checks,
		spec.AcceptanceCriteria, spec.E2EInstructions)

	res, _, err := o.invokeAgentWithFallback(ctx, t, "live_proof", "LIVE_PROOF", stagesCfg, plan, t.WorktreePath, prompt, adapters.AuditVerdictSchema)
	if err != nil {
		o.handleFailureLoop(t, "LIVE_PROOF", err.Error())
		return
	}

	var verdict adapters.AuditVerdict
	if err := json.Unmarshal([]byte(res.ResultJSON), &verdict); err != nil {
		o.handleFailureLoop(t, "LIVE_PROOF", fmt.Sprintf("invalid AuditVerdict JSON: %v", err))
		return
	}
	if verdict.Verdict != "APPROVED" {
		b, _ := json.MarshalIndent(verdict, "", "  ")
		o.handleFailureLoop(t, "LIVE_PROOF", string(b))
		return
	}

	// Re-run fail-closed validator to ensure commit_sha and media were not invalidated during audit.
	finalHead, _ := worktree.HeadSHA(t.WorktreePath)
	validated, err = proof.ValidateEvidence(ctx, evDir, finalHead, string(t.ProjectType))
	if err != nil {
		o.handleFailureLoop(t, "LIVE_PROOF", "Post-audit evidence check failed: "+err.Error())
		return
	}

	manifestJSON, _ := json.Marshal(validated)
	_ = o.store.SaveEvidence(store.EvidenceRecord{
		TaskID:       t.ID,
		CommitSHA:    finalHead,
		ManifestJSON: string(manifestJSON),
		Verified:     true,
	})

	t.LastError = ""
	_ = o.store.UpdateTask(t)
	if err := o.store.Transition(t, store.StatusHumanGate, "Verified evidence ready for human sign-off"); err == nil {
		notifyDesktop("Agent Factory: Ready for Review", fmt.Sprintf("%s (%s) passed audit with video/screenshot proof.", t.Title, t.ID))
	}
}

func (o *Orchestrator) handleFailureLoop(t *store.Task, stage, errMsg string) {
	diffHash := ""
	if t.WorktreePath != "" {
		diffHash = worktree.DiffHash(t.WorktreePath, t.BaseBranch)
	}
	sig := quota.FailureSignature(stage, errMsg, diffHash)
	trip, reason := quota.ShouldTripBreaker(t.FixLoops, t.MaxFixLoops, t.LastFailureHash, sig)

	t.LastFailureHash = sig
	t.LastError = errMsg
	if trip {
		o.blockTask(t, stage, reason+": "+truncate(errMsg, 600))
		return
	}

	t.FixLoops++
	_ = o.store.UpdateTask(t)
	_ = o.store.Transition(t, store.StatusBuilding, fmt.Sprintf("Self-heal loop %d/%d from %s", t.FixLoops, t.MaxFixLoops, stage))
}

func (o *Orchestrator) blockTask(t *store.Task, stage, reason string) {
	t.LastError = reason
	_ = o.store.UpdateTask(t)
	_ = o.store.Transition(t, store.StatusBlocked, fmt.Sprintf("Blocked at %s: %s", stage, truncate(reason, 220)))
	notifyDesktop("Agent Factory: Task Blocked", fmt.Sprintf("%s (%s) blocked at %s", t.Title, t.ID, stage))
}

func (o *Orchestrator) invokeAgentWithFallback(ctx context.Context, t *store.Task, stageKey, stageLabel string, cfg quota.StagesConfig, plan quota.RoutePlan, workDir, prompt, schema string) (*adapters.RunResult, quota.RoutePlan, error) {
	res, err := o.invokeAgent(ctx, t, stageLabel, cfg, plan, workDir, prompt, schema)
	if err == nil || plan.UsedFallback {
		return res, plan, err
	}
	fb, ok := o.router.FallbackForStage(stageKey, cfg, plan)
	if !ok {
		return res, plan, err
	}
	_ = o.store.AppendEvent(t.ID, "warn", stageLabel, fmt.Sprintf("Primary %s/%s failed (%v); switching to fallback %s/%s", plan.Vendor, plan.Model, truncate(err.Error(), 120), fb.Vendor, fb.Model), "{}")
	res2, err2 := o.invokeAgent(ctx, t, stageLabel, cfg, fb, workDir, prompt, schema)
	return res2, fb, err2
}

func (o *Orchestrator) invokeAgent(ctx context.Context, t *store.Task, stage string, cfg quota.StagesConfig, plan quota.RoutePlan, workDir, prompt, schema string) (*adapters.RunResult, error) {
	vSpec, ok := cfg.Vendors[string(plan.Vendor)]
	if !ok {
		vSpec = quota.DefaultVendors()[string(plan.Vendor)]
	}
	_ = o.store.AppendEvent(t.ID, "info", stage, fmt.Sprintf("Starting %s (%s) - %s", plan.Vendor, plan.Model, plan.Reason), "{}")
	res, err := adapters.Run(ctx, adapters.RunRequest{
		TaskID:              t.ID,
		Stage:               stage,
		Vendor:              plan.Vendor,
		VendorBin:           vSpec.Bin,
		VendorArgs:          vSpec.Args,
		SchemaFlag:          vSpec.SchemaFlag,
		SchemaMode:          vSpec.SchemaMode,
		VendorEnv:           vSpec.Env,
		Model:               plan.Model,
		WorkDir:             workDir,
		Prompt:              prompt,
		SchemaJSON:          schema,
		MaxTurns:            plan.MaxTurns,
		TimeoutDuration:     plan.TimeoutDuration,
		IdleTimeoutDuration: plan.IdleTimeoutDuration,
		LogDir:              o.cfg.LogsRoot,
		OnLine: func(line string) {
			if lvl, formatted, keep := adapters.FormatStreamLine(line); keep {
				_ = o.store.AppendEvent(t.ID, lvl, stage, formatted, "{}")
			}
		},
	})

	exitCode := 0
	var dur int64
	var rawLog string
	var summary string
	if res != nil {
		exitCode = res.ExitCode
		dur = res.DurationMS
		rawLog = res.RawLogPath
		summary = truncate(res.ResultJSON, 400)
	}
	if err != nil {
		exitCode = 1
		summary = err.Error()
	}
	_ = o.store.RecordRun(store.TaskRun{
		TaskID:        t.ID,
		Stage:         stage,
		Agent:         string(plan.Vendor),
		Model:         plan.Model,
		ExitCode:      exitCode,
		DurationMS:    dur,
		Summary:       summary,
		RawOutputPath: rawLog,
	})
	return res, err
}

// ApproveTask pushes the verified branch, creates a GitHub PR, cleans up the worktree, and marks MERGED.
func (o *Orchestrator) ApproveTask(ctx context.Context, taskID string) (*store.Task, error) {
	t, err := o.store.GetTask(taskID)
	if err != nil {
		return nil, err
	}
	if t.Status != store.StatusHumanGate {
		return nil, fmt.Errorf("task %s is in %s, expected HUMAN_GATE", taskID, t.Status)
	}

	ev, err := o.store.GetEvidence(taskID)
	if err != nil || !ev.Verified {
		return nil, fmt.Errorf("cannot approve task %s without verified evidence", taskID)
	}
	headSHA, err := worktree.HeadSHA(t.WorktreePath)
	if err != nil || headSHA != ev.CommitSHA {
		return nil, fmt.Errorf("worktree HEAD (%s) does not match verified evidence commit (%s)", headSHA, ev.CommitSHA)
	}

	prBody := fmt.Sprintf("## Goal\n%s\n\n## Verification\n- Cross-lab builder/auditor: `%s` -> `%s`\n- Verified commit: `%s`\n- Video & screenshot evidence verified by `agent-factory`.",
		t.Goal, t.BuilderAgent, t.AuditorAgent, ev.CommitSHA)
	prURL, err := worktree.PushAndCreatePR(t.WorktreePath, t.BranchName, t.BaseBranch, t.Title, prBody)
	if err != nil {
		return nil, err
	}

	t.PRURL = prURL
	_ = worktree.Remove(t.RepoPath, t.WorktreePath)
	t.WorktreePath = ""
	if err := o.store.Transition(t, store.StatusMerged, "Pushed & created PR: "+prURL); err != nil {
		return nil, err
	}
	return t, nil
}

// RejectTask sends a HUMAN_GATE card back to BUILDING with explicit human feedback.
func (o *Orchestrator) RejectTask(taskID, note string) (*store.Task, error) {
	t, err := o.store.GetTask(taskID)
	if err != nil {
		return nil, err
	}
	if t.Status != store.StatusHumanGate && t.Status != store.StatusBlocked {
		return nil, fmt.Errorf("task %s is in %s, cannot request changes", taskID, t.Status)
	}
	t.HumanNote = strings.TrimSpace(note)
	t.FixLoops = 0
	t.LastFailureHash = ""
	if err := o.store.Transition(t, store.StatusBuilding, "Human requested changes: "+truncate(note, 160)); err != nil {
		return nil, err
	}
	o.Wake()
	return t, nil
}

// RetryTask resumes a BLOCKED task from its appropriate stage.
func (o *Orchestrator) RetryTask(taskID string) (*store.Task, error) {
	t, err := o.store.GetTask(taskID)
	if err != nil {
		return nil, err
	}
	if t.Status != store.StatusBlocked {
		return nil, fmt.Errorf("task %s is %s, not BLOCKED", taskID, t.Status)
	}
	t.FixLoops = 0
	t.LastFailureHash = ""
	next := store.StatusBuilding
	if t.SpecJSON == "{}" || t.SpecJSON == "" {
		next = store.StatusPlanning
	}
	if err := o.store.Transition(t, next, "Manual retry triggered"); err != nil {
		return nil, err
	}
	o.Wake()
	return t, nil
}

// AbortTask cancels a task, kills any active worker, and removes its worktree.
func (o *Orchestrator) AbortTask(taskID string) (*store.Task, error) {
	o.mu.Lock()
	if cancel, ok := o.active[taskID]; ok {
		cancel()
		delete(o.active, taskID)
	}
	o.mu.Unlock()

	t, err := o.store.GetTask(taskID)
	if err != nil {
		return nil, err
	}
	if t.WorktreePath != "" {
		_ = worktree.Remove(t.RepoPath, t.WorktreePath)
		t.WorktreePath = ""
	}
	if err := o.store.Transition(t, store.StatusCancelled, "Task aborted"); err != nil {
		return nil, err
	}
	return t, nil
}

func parseStringSlice(raw string) []string {
	var s []string
	_ = json.Unmarshal([]byte(raw), &s)
	return s
}

func videoDuration(m *proof.EvidenceManifest) float64 {
	if m == nil || m.Video == nil {
		return 0
	}
	return m.Video.DurationSec
}

func truncate(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}

func notifyDesktop(title, body string) {
	if _, err := exec.LookPath("notify-send"); err == nil {
		_ = exec.Command("notify-send", title, body).Start()
	}
}
