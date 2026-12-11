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
	ghclient "github.com/danny/agent-factory/internal/github"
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
	GitHubClient   *ghclient.Client
}

// Orchestrator drives Kanban cards autonomously from INTAKE to HUMAN_GATE.
type Orchestrator struct {
	store  *store.Store
	cfg    Config
	poller *quota.Poller
	router *quota.Router
	ports  *proof.PortPool
	gh     *ghclient.Client

	mu       sync.Mutex
	active   map[string]context.CancelFunc
	parentMu map[string]*sync.Mutex
	wakeCh   chan struct{}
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

	gh := cfg.GitHubClient
	if gh == nil {
		gh = ghclient.New()
	}

	return &Orchestrator{
		store:    s,
		cfg:      cfg,
		poller:   quota.NewPoller(60 * time.Second),
		router:   quota.NewRouter(cfg.MinAgyQuotaPct),
		ports:    proof.NewPortPool(4400, 4499),
		gh:       gh,
		active:   make(map[string]context.CancelFunc),
		parentMu: make(map[string]*sync.Mutex),
		wakeCh:   make(chan struct{}, 4),
	}
}

func (o *Orchestrator) getParentMu(parentID string) *sync.Mutex {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.parentMu == nil {
		o.parentMu = make(map[string]*sync.Mutex)
	}
	m, ok := o.parentMu[parentID]
	if !ok {
		m = &sync.Mutex{}
		o.parentMu[parentID] = m
	}
	return m
}

func (o *Orchestrator) taskWorkDir(t *store.Task) string {
	if strings.TrimSpace(t.RepoPath) != "" {
		if info, err := os.Stat(t.RepoPath); err == nil && info.IsDir() {
			return t.RepoPath
		}
	}
	dir := filepath.Join(o.EvidenceDir(t.ID), "workspace")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

// EffectiveConfig returns the configured YAML path and loaded stage routing rules.
func (o *Orchestrator) EffectiveConfig(repoPath string) (string, quota.StagesConfig) {
	cfg, _ := quota.LoadEffectiveConfig(o.cfg.ConfigPath, repoPath)
	return o.cfg.ConfigPath, cfg
}

// UpdateStageInstructions saves custom instructions for a stage into stages.yaml.
func (o *Orchestrator) UpdateStageInstructions(stage, instructions string) error {
	return quota.SaveStageInstructions(o.cfg.ConfigPath, stage, instructions)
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
		store.StatusRunning,
		store.StatusBuilding,
		store.StatusVerifying,
		store.StatusStaticAudit,
		store.StatusLiveProof,
		store.StatusAuditing,
	)
	if err != nil {
		return
	}
	for _, t := range midFlight {
		if t.WorktreePath != "" {
			if _, statErr := os.Stat(t.WorktreePath); os.IsNotExist(statErr) {
				prev := t.Status
				t.WorktreePath = ""
				if t.TaskKind == store.TaskKindCoding || t.TaskKind == "" || t.TaskKind == store.TaskKindAuto {
					t.Status = store.StatusReady
					t.SubStage = "queued"
				} else {
					t.Status = store.StatusRunning
					t.SubStage = "running"
				}
				_ = o.store.UpdateTask(t)
				_ = o.store.AppendEvent(t.ID, "warn", string(t.Status), fmt.Sprintf("Recovered after restart from %s: missing worktree reset to %s", prev, t.Status), "{}")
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
		store.StatusRunning,
		store.StatusBuilding,
		store.StatusVerifying,
		store.StatusStaticAudit,
		store.StatusLiveProof,
		store.StatusAuditing,
	)
	if err != nil || len(tasks) == 0 {
		return
	}

	// Track currently owned files across all active worktrees to avoid concurrent collisions.
	activeFiles := o.collectActiveOwnedFiles(tasks)
	activeParentCoding := o.collectActiveParentCoding(tasks)

	for _, t := range tasks {
		o.mu.Lock()
		running := o.active[t.ID] != nil
		count := len(o.active)
		o.mu.Unlock()
		if running {
			continue
		}

		// Parent tasks waiting on children do not consume worker slots; reconcile their group state.
		if t.Status == store.StatusRunning && t.SubStage == "waiting_children" {
			o.reconcileParentGroup(ctx, t)
			continue
		}

		if count >= o.cfg.MaxConcurrency {
			break
		}

		// Dependency checks before picking up INTAKE, READY, or child RUNNING cards.
		if t.Status == store.StatusIntake || t.Status == store.StatusReady || (t.Status == store.StatusRunning && t.ParentID != "") {
			if okDeps, _ := o.store.AreDependenciesMet(t); !okDeps {
				continue
			}
		}

		// Serialize Option A coding subtasks sharing the same parent worktree.
		if t.ParentID != "" && t.TaskKind == store.TaskKindCoding {
			if activeParentCoding[t.ParentID] {
				continue
			}
			activeParentCoding[t.ParentID] = true
		}

		if t.Status == store.StatusReady && t.ParentID == "" {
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
		if t.ParentID != "" {
			continue
		}
		if o.active[t.ID] != nil || (t.WorktreePath != "" && t.Status != store.StatusReady && t.Status != store.StatusIntake) {
			files = append(files, parseStringSlice(t.OwnedFilesJSON)...)
		}
	}
	return files
}

func (o *Orchestrator) collectActiveParentCoding(tasks []*store.Task) map[string]bool {
	busy := make(map[string]bool)
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, t := range tasks {
		if t.ParentID == "" || t.TaskKind != store.TaskKindCoding {
			continue
		}
		if o.active[t.ID] != nil || t.Status == store.StatusBuilding || t.Status == store.StatusVerifying || t.Status == store.StatusStaticAudit || t.Status == store.StatusLiveProof {
			busy[t.ParentID] = true
		}
	}
	return busy
}

func (o *Orchestrator) advanceTask(ctx context.Context, t *store.Task) {
	switch t.Status {
	case store.StatusIntake:
		if t.RepoPath != "" && t.IssueRef == "" {
			allIssues := ghclient.ExtractAllIssueRefsFromText(t.Title, t.Goal)
			if len(allIssues) == 1 {
				t.IssueRef = allIssues[0]
				_ = o.store.UpdateTask(t)
			}
		}
		t.SubStage = "planning"
		if err := o.store.Transition(t, store.StatusPlanning, "Starting architecture & workflow plan"); err != nil {
			return
		}
		o.claimLinkedIssue(ctx, t)
		o.runPlanning(ctx, t)
	case store.StatusPlanning:
		o.claimLinkedIssue(ctx, t)
		o.runPlanning(ctx, t)
	case store.StatusReady, store.StatusBuilding:
		if t.TaskKind != store.TaskKindCoding && t.TaskKind != "" && t.TaskKind != store.TaskKindAuto {
			o.runGenericRunner(ctx, t)
		} else {
			o.runBuilding(ctx, t)
		}
	case store.StatusRunning:
		if t.SubStage == "waiting_children" {
			o.reconcileParentGroup(ctx, t)
		} else if t.TaskKind == store.TaskKindCoding {
			o.runBuilding(ctx, t)
		} else {
			o.runGenericRunner(ctx, t)
		}
	case store.StatusVerifying:
		o.runVerifying(ctx, t)
	case store.StatusStaticAudit:
		o.runStaticAudit(ctx, t)
	case store.StatusLiveProof:
		o.runLiveProofStage(ctx, t)
	case store.StatusAuditing:
		o.runGenericAudit(ctx, t)
	}
}

func (o *Orchestrator) claimLinkedIssue(ctx context.Context, t *store.Task) {
	if t == nil || strings.TrimSpace(t.RepoPath) == "" || strings.TrimSpace(t.IssueRef) == "" || t.IssueClaimed {
		return
	}
	_, stagesCfg := o.EffectiveConfig(t.RepoPath)
	if !stagesCfg.GitHub.ShouldCommentOnIssueClaim() {
		return
	}
	body := ghclient.FormatIssueClaimComment(ghclient.ClaimCommentInput{
		TaskID:       t.ID,
		Title:        t.Title,
		BuilderAgent: string(t.BuilderAgent),
		AuditorAgent: string(t.AuditorAgent),
		ProjectType:  string(t.ProjectType),
	})
	if err := o.gh.CommentIssue(ctx, t.RepoPath, t.IssueRef, body); err != nil {
		_ = o.store.AppendEvent(t.ID, "warn", "PLANNING", fmt.Sprintf("Could not post claim comment on GitHub issue %s: %v", t.IssueRef, err), "{}")
		return
	}
	t.IssueClaimed = true
	_ = o.store.UpdateTask(t)
	_ = o.store.AppendEvent(t.ID, "info", "PLANNING", fmt.Sprintf("Claimed GitHub issue %s with status comment", t.IssueRef), "{}")
}

func (o *Orchestrator) runPlanning(ctx context.Context, t *store.Task) {
	snap := o.poller.Snapshot(ctx)
	_, stagesCfg := o.EffectiveConfig(t.RepoPath)
	plan := o.router.SelectForStage("planning", stagesCfg, snap, "", "")

	stageInstr := quota.EffectiveStageInstructions(stagesCfg, "planning")
	decompGuide := ""
	if t.ParentID == "" {
		decompGuide = `
- subtasks: array of 2-6 ordered atomic subtasks when the goal naturally breaks into multiple sequential or parallel steps (or multiple distinct GitHub issues/subsystems).
  * Subtasks stay grouped under this parent card and execute in dependency order (for coding, sharing the parent branch/worktree).
  * Leave subtasks empty ([]) for single-step tasks, simple questions, or focused single-deliverable tasks.
  * Each item needs: key (e.g. "step-1"), title, goal, depends_on (array of earlier subtask keys; [] if none), optional task_kind/needs_audit, guidelines, checklist, owned_files, acceptance_criteria, and issue_ref.`
		if t.RepoPath != "" {
			allIssues := ghclient.ExtractAllIssueRefsFromText(t.Title, t.Goal)
			if len(allIssues) >= 2 {
				decompGuide += fmt.Sprintf("\n\nDETECTED MULTIPLE GITHUB ISSUES (%d): %s\nYou MUST decompose this into %d separate subtasks in `subtasks` (one subtask per issue, with `issue_ref` set on each subtask and `depends_on: []` unless one strictly depends on another).",
					len(allIssues), strings.Join(allIssues, ", "), len(allIssues))
			}
		}
	}

	humanFeedback := ""
	if strings.TrimSpace(t.HumanNote) != "" {
		humanFeedback = "\nHUMAN NOTE / FEEDBACK:\n" + t.HumanNote + "\n"
	}

	workDir := o.taskWorkDir(t)
	prompt := fmt.Sprintf(`%s

TASK KIND HINT: %s
REPOSITORY PATH (optional, empty if non-repo task): %s
WORKING DIRECTORY: %s
PROJECT TYPE HINT: %s
USER GOAL:
%s
%s
Return STRICT JSON matching the TaskSpec schema:
- summary: concise execution plan explaining how this task will be solved
- task_kind: classify the natural-language request into exactly one of:
  * "quick": fast direct answer or lookup (e.g., weather, quick fact, small calculation) -> set needs_audit=false unless verification is warranted
  * "research": multi-source investigation, comparison, or synthesis
  * "docs": writing, editing, or generating documentation, articles, specs, or markdown files
  * "system_ops": OS/Docker/network/homelab troubleshooting or system configuration
  * "coding": software engineering feature, bugfix, or refactor in a Git repository -> set needs_audit=true
- needs_audit: boolean (true when an independent Auditor should verify results against the checklist before Human Gate; always true for "coding")
- repo_path: optional local repository path if coding/docs targets one (preserve "%s" if non-empty, or "" if none)
- guidelines: clear step-by-step instructions for the Runner agents
- checklist: concrete verification checks the Auditor (or Runner) must validate before Human Gate
- project_type: "web", "api", "cli" for coding tasks, or "none" for non-coding tasks
- acceptance_criteria: testable outcomes
- owned_files: relative file paths for coding/docs tasks (or [])
- verify_commands: deterministic build/lint/test commands for coding tasks (or [])
- dev_command: dev server command with {PORT} for web/api coding tasks, or ""
- dev_ready_url: readiness URL with {PORT} for web/api coding tasks, or ""
- e2e_instructions: live browser/runtime verification instructions for coding tasks, or ""%s`,
		stageInstr, t.TaskKind, t.RepoPath, workDir, t.ProjectType, t.Goal, humanFeedback, t.RepoPath, decompGuide)

	res, _, err := o.invokeAgentWithFallback(ctx, t, "planning", "PLANNING", stagesCfg, plan, workDir, prompt, adapters.TaskSpecSchema)
	if err != nil {
		o.blockTask(t, "PLANNING", err.Error())
		return
	}

	var spec adapters.TaskSpec
	if err := json.Unmarshal([]byte(res.ResultJSON), &spec); err != nil {
		o.blockTask(t, "PLANNING", fmt.Sprintf("invalid TaskSpec JSON: %v", err))
		return
	}

	resolvedKind := resolvePlannedKind(t.TaskKind, spec.TaskKind, t.RepoPath)
	t.TaskKind = resolvedKind
	if resolvedKind == store.TaskKindCoding {
		t.NeedsAudit = true
	} else {
		t.NeedsAudit = spec.NeedsAudit
	}

	if t.RepoPath == "" && strings.TrimSpace(spec.RepoPath) != "" {
		cand := filepath.Clean(strings.TrimSpace(spec.RepoPath))
		if info, statErr := os.Stat(cand); statErr == nil && info.IsDir() {
			t.RepoPath = cand
		}
	}
	if t.TaskKind == store.TaskKindCoding && t.ProjectType == store.ProjectAuto && spec.ProjectType != "" && spec.ProjectType != "none" {
		t.ProjectType = store.ProjectType(spec.ProjectType)
	}

	_, _ = o.store.AddTaskMessage(store.TaskMessage{
		TaskID:     t.ID,
		Role:       "planner",
		ActionType: "plan",
		Content:    formatPlanMessage(t.TaskKind, t.NeedsAudit, &spec),
	})

	if t.ParentID == "" && len(spec.Subtasks) >= 2 {
		if o.spawnDecomposedSubtasks(ctx, t, &spec) {
			return
		}
	}

	specBytes, _ := json.Marshal(spec)
	ownedBytes, _ := json.Marshal(spec.OwnedFiles)
	t.SpecJSON = string(specBytes)
	t.OwnedFilesJSON = string(ownedBytes)
	t.LastError = ""
	_ = o.store.UpdateTask(t)

	if t.TaskKind == store.TaskKindCoding {
		if strings.TrimSpace(t.RepoPath) == "" {
			o.blockTask(t, "PLANNING", "coding task requires a valid local repository path (repo_path)")
			return
		}
		if info, statErr := os.Stat(t.RepoPath); statErr != nil || !info.IsDir() {
			o.blockTask(t, "PLANNING", fmt.Sprintf("coding task repo_path is not an existing directory: %s", t.RepoPath))
			return
		}
		t.SubStage = "queued"
		_ = o.store.Transition(t, store.StatusReady, "Architecture contract ready")
		return
	}

	t.SubStage = "running"
	_ = o.store.Transition(t, store.StatusRunning, fmt.Sprintf("Planned %s workflow (audit=%v)", t.TaskKind, t.NeedsAudit))
}

func resolvePlannedKind(hint store.TaskKind, planned, repoPath string) store.TaskKind {
	if hint != "" && hint != store.TaskKindAuto {
		return hint
	}
	switch store.TaskKind(strings.ToLower(strings.TrimSpace(planned))) {
	case store.TaskKindQuick, store.TaskKindResearch, store.TaskKindDocs, store.TaskKindSystemOps, store.TaskKindCoding:
		return store.TaskKind(strings.ToLower(strings.TrimSpace(planned)))
	default:
		if strings.TrimSpace(repoPath) != "" {
			return store.TaskKindCoding
		}
		return store.TaskKindQuick
	}
}

func formatPlanMessage(kind store.TaskKind, needsAudit bool, spec *adapters.TaskSpec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Classified as **%s** (audit: %v)\n\n%s", kind, needsAudit, spec.Summary)
	if len(spec.Guidelines) > 0 {
		b.WriteString("\n\n**Guidelines:**\n- " + strings.Join(spec.Guidelines, "\n- "))
	}
	if len(spec.Checklist) > 0 {
		b.WriteString("\n\n**Verification Checklist:**\n- " + strings.Join(spec.Checklist, "\n- "))
	}
	if len(spec.Subtasks) > 0 {
		b.WriteString(fmt.Sprintf("\n\nDecomposed into %d grouped subtasks.", len(spec.Subtasks)))
	}
	return b.String()
}

func (o *Orchestrator) spawnDecomposedSubtasks(ctx context.Context, parent *store.Task, spec *adapters.TaskSpec) bool {
	ordered, err := TopoSortSubtasks(spec.Subtasks)
	if err != nil {
		_ = o.store.AppendEvent(parent.ID, "warn", "PLANNING", fmt.Sprintf("Subtask decomposition skipped (%v); continuing as single task", err), "{}")
		spec.Subtasks = nil
		return false
	}

	parentDeps := parseStringSlice(parent.DependsOnJSON)
	keyToID := make(map[string]string, len(ordered))
	createdIDs := make([]string, 0, len(ordered))
	createdSummaries := make([]ghclient.DecomposedSubtaskSummary, 0, len(ordered))

	for idx := range ordered {
		st := &ordered[idx]
		var resolvedDeps []string
		if len(st.DependsOn) == 0 {
			resolvedDeps = append(resolvedDeps, parentDeps...)
		} else {
			for _, depKey := range st.DependsOn {
				if depID, ok := keyToID[depKey]; ok {
					resolvedDeps = append(resolvedDeps, depID)
				}
			}
		}

		childGoal := st.Goal
		if len(st.OwnedFiles) > 0 {
			childGoal += "\n\nTarget files:\n- " + strings.Join(st.OwnedFiles, "\n- ")
		}
		if len(st.AcceptanceCriteria) > 0 {
			childGoal += "\n\nAcceptance criteria:\n- " + strings.Join(st.AcceptanceCriteria, "\n- ")
		}

		childKind := resolvePlannedKind(parent.TaskKind, st.TaskKind, parent.RepoPath)
		if st.TaskKind != "" {
			if k := resolvePlannedKind(store.TaskKindAuto, st.TaskKind, parent.RepoPath); k != store.TaskKindAuto {
				childKind = k
			}
		}
		childAudit := parent.NeedsAudit
		if st.NeedsAudit != nil {
			childAudit = *st.NeedsAudit
		}
		if childKind == store.TaskKindCoding {
			childAudit = true
		}

		childIssueRef := ""
		if strings.TrimSpace(st.IssueRef) != "" {
			if ref, ok := ghclient.ParseIssueRef(st.IssueRef); ok {
				childIssueRef = ref.Normalized()
			} else {
				childIssueRef = strings.TrimSpace(st.IssueRef)
			}
		} else if extracted := ghclient.ExtractIssueRefFromText(st.Title, st.Goal); extracted != "" {
			childIssueRef = extracted
		} else {
			childIssueRef = parent.IssueRef
		}
		childIssueClaimed := childIssueRef != "" && childIssueRef == parent.IssueRef && parent.IssueClaimed

		childSubStage := "running"
		if childKind == store.TaskKindCoding {
			childSubStage = "queued"
		}

		child, err := o.store.CreateTask(store.CreateTaskInput{
			Title:          fmt.Sprintf("[%d/%d] %s", idx+1, len(ordered), st.Title),
			Goal:           childGoal,
			RepoPath:       parent.RepoPath,
			TaskKind:       childKind,
			ProjectType:    parent.ProjectType,
			NeedsAudit:     &childAudit,
			SubStage:       childSubStage,
			Priority:       100 - idx,
			BuilderAgent:   parent.BuilderAgent,
			MaxFixLoops:    parent.MaxFixLoops,
			DependsOn:      resolvedDeps,
			ParentID:       parent.ID,
			TimeoutProfile: parent.TimeoutProfile,
			IssueRef:       childIssueRef,
			IssueClaimed:   childIssueClaimed,
		})
		if err != nil {
			_ = o.store.AppendEvent(parent.ID, "warn", "PLANNING", fmt.Sprintf("Failed to spawn subtask %q: %v", st.Key, err), "{}")
			return false
		}

		childGuidelines := st.Guidelines
		if len(childGuidelines) == 0 {
			childGuidelines = spec.Guidelines
		}
		childChecklist := st.Checklist
		if len(childChecklist) == 0 {
			childChecklist = spec.Checklist
		}
		childSpec := adapters.TaskSpec{
			Summary:            st.Title + ": " + st.Goal,
			TaskKind:           string(childKind),
			NeedsAudit:         childAudit,
			RepoPath:           parent.RepoPath,
			Guidelines:         childGuidelines,
			Checklist:          childChecklist,
			ProjectType:        spec.ProjectType,
			AcceptanceCriteria: st.AcceptanceCriteria,
			OwnedFiles:         st.OwnedFiles,
			VerifyCommands:     spec.VerifyCommands,
			DevCommand:         spec.DevCommand,
			DevReadyURL:        spec.DevReadyURL,
			E2EInstructions:    spec.E2EInstructions,
		}
		if len(childSpec.AcceptanceCriteria) == 0 {
			childSpec.AcceptanceCriteria = spec.AcceptanceCriteria
		}
		childSpecBytes, _ := json.Marshal(childSpec)
		childOwnedBytes, _ := json.Marshal(childSpec.OwnedFiles)
		child.SpecJSON = string(childSpecBytes)
		child.OwnedFilesJSON = string(childOwnedBytes)
		_ = o.store.UpdateTask(child)
		_ = o.store.Transition(child, store.StatusPlanning, "Seeded from parent plan")
		if childKind == store.TaskKindCoding {
			_ = o.store.Transition(child, store.StatusReady, "Ready for shared-worktree execution")
		} else {
			_ = o.store.Transition(child, store.StatusRunning, "Ready for runner execution")
		}

		keyToID[st.Key] = child.ID
		st.TaskID = child.ID
		createdIDs = append(createdIDs, child.ID)
		createdSummaries = append(createdSummaries, ghclient.DecomposedSubtaskSummary{
			TaskID: child.ID,
			Title:  child.Title,
		})
	}

	if parent.IssueRef != "" && parent.RepoPath != "" {
		_, stagesCfg := o.EffectiveConfig(parent.RepoPath)
		if stagesCfg.GitHub.ShouldCommentOnIssueClaim() {
			commentBody := ghclient.FormatIssueDecomposedComment(ghclient.DecomposedCommentInput{
				ParentTaskID: parent.ID,
				Summary:      spec.Summary,
				Subtasks:     createdSummaries,
			})
			if err := o.gh.CommentIssue(ctx, parent.RepoPath, parent.IssueRef, commentBody); err != nil {
				_ = o.store.AppendEvent(parent.ID, "warn", "PLANNING", fmt.Sprintf("Could not post subtask plan on GitHub issue %s: %v", parent.IssueRef, err), "{}")
			} else {
				_ = o.store.AppendEvent(parent.ID, "info", "PLANNING", fmt.Sprintf("Posted subtask plan on GitHub issue %s", parent.IssueRef), "{}")
			}
		}
	}

	spec.Subtasks = ordered
	specBytes, _ := json.Marshal(spec)
	parent.SpecJSON = string(specBytes)
	parent.OwnedFilesJSON = "[]"
	parent.LastError = ""
	parent.SubStage = "waiting_children"
	_ = o.store.UpdateTask(parent)
	_ = o.store.Transition(parent, store.StatusRunning, fmt.Sprintf("Grouped %d subtasks under parent: %s", len(createdIDs), strings.Join(createdIDs, ", ")))
	o.Wake()
	return true
}

func (o *Orchestrator) ensureWorktree(t *store.Task) error {
	if t.ParentID != "" {
		pmu := o.getParentMu(t.ParentID)
		pmu.Lock()
		defer pmu.Unlock()

		parent, err := o.store.GetTask(t.ParentID)
		if err != nil {
			return fmt.Errorf("load parent task %s: %w", t.ParentID, err)
		}
		if parent.WorktreePath == "" {
			branch, wtPath, baseBranch, err := worktree.Create(parent.RepoPath, o.cfg.WorktreesRoot, parent.ID, parent.Title)
			if err != nil {
				return err
			}
			parent.BranchName = branch
			parent.WorktreePath = wtPath
			parent.BaseBranch = baseBranch
			_ = o.store.UpdateTask(parent)
		}
		if t.WorktreePath != parent.WorktreePath || t.BranchName != parent.BranchName {
			t.BranchName = parent.BranchName
			t.WorktreePath = parent.WorktreePath
			t.BaseBranch = parent.BaseBranch
			_ = o.store.UpdateTask(t)
		}
		return nil
	}

	if t.WorktreePath == "" {
		branch, wtPath, baseBranch, err := worktree.Create(t.RepoPath, o.cfg.WorktreesRoot, t.ID, t.Title)
		if err != nil {
			return err
		}
		t.BranchName = branch
		t.WorktreePath = wtPath
		t.BaseBranch = baseBranch
		_ = o.store.UpdateTask(t)
	}
	return nil
}

func (o *Orchestrator) runBuilding(ctx context.Context, t *store.Task) {
	if err := o.ensureWorktree(t); err != nil {
		o.blockTask(t, "BUILDING", fmt.Sprintf("worktree setup failed: %v", err))
		return
	}
	if t.Status == store.StatusReady || t.Status == store.StatusRunning {
		t.SubStage = "building"
		if err := o.store.Transition(t, store.StatusBuilding, "Provisioned worktree "+t.WorktreePath); err != nil {
			return
		}
	}

	snap := o.poller.Snapshot(ctx)
	_, stagesCfg := o.EffectiveConfig(t.RepoPath)
	plan := o.router.SelectForStage("building", stagesCfg, snap, "", t.BuilderAgent)
	t.BuilderAgent = plan.Vendor
	t.AuditorAgent = store.OppositeAgent(plan.Vendor)
	t.SubStage = "building"
	_ = o.store.UpdateTask(t)

	var feedbackBlock string
	if t.HumanNote != "" {
		feedbackBlock += "\nHUMAN REVIEWER FEEDBACK (HIGHEST PRIORITY):\n" + t.HumanNote + "\n"
	}
	if t.LastError != "" {
		feedbackBlock += "\nPREVIOUS FAILURE / AUDIT FINDINGS TO FIX:\n" + t.LastError + "\nFirst inspect `git status` and `git diff` in this worktree and continue from any valid partial work already present instead of discarding progress.\n"
	}

	stageInstr := quota.EffectiveStageInstructions(stagesCfg, "building")
	prompt := fmt.Sprintf(`%s

WORKTREE PATH: %s
TASK TITLE: %s
GOAL:
%s

SPEC CONTRACT (JSON):
%s
%s
Return STRICT JSON matching the BuildReport schema.`, stageInstr, t.WorktreePath, t.Title, t.Goal, t.SpecJSON, feedbackBlock)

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

	var headSHA string
	if t.ParentID != "" {
		pmu := o.getParentMu(t.ParentID)
		pmu.Lock()
		headSHA, _, err = worktree.CommitAll(t.WorktreePath, commitMsg)
		if err == nil {
			if parent, pErr := o.store.GetTask(t.ParentID); pErr == nil {
				parent.HeadSHA = headSHA
				_ = o.store.UpdateTask(parent)
			}
		}
		pmu.Unlock()
	} else {
		headSHA, _, err = worktree.CommitAll(t.WorktreePath, commitMsg)
	}
	if err != nil {
		o.blockTask(t, "BUILDING", fmt.Sprintf("git commit failed: %v", err))
		return
	}
	_ = saveCachedBuildReport(o.EvidenceDir(t.ID), headSHA, report)
	t.HeadSHA = headSHA
	if strings.TrimSpace(report.Summary) != "" {
		t.ResultMarkdown = report.Summary
	}
	t.HumanNote = ""
	t.SubStage = "verifying"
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

	_ = saveCachedVerifyReport(o.EvidenceDir(t.ID), t.HeadSHA, rep)
	t.LastError = ""
	_ = o.store.UpdateTask(t)

	// Grouped parent cards skip per-parent static audit and proceed directly to unified Live Proof after all children passed static audit.
	if t.ParentID == "" {
		if children, _ := o.store.ListChildTasks(t.ID); len(children) > 0 {
			t.SubStage = "live_proof"
			_ = o.store.Transition(t, store.StatusLiveProof, rep.Summary)
			return
		}
	}

	t.SubStage = "static_audit"
	_ = o.store.Transition(t, store.StatusStaticAudit, rep.Summary)
}

type cachedVerifyReport struct {
	CommitSHA string             `json:"commit_sha"`
	Report    proof.VerifyReport `json:"report"`
}

type cachedBuildReport struct {
	CommitSHA string               `json:"commit_sha"`
	Report    adapters.BuildReport `json:"report"`
}

type cachedStaticAudit struct {
	CommitSHA string                `json:"commit_sha"`
	Verdict   adapters.AuditVerdict `json:"verdict"`
}

func saveCachedVerifyReport(evDir, commitSHA string, rep proof.VerifyReport) error {
	return saveCachedJSON(filepath.Join(evDir, "verify_report.json"), cachedVerifyReport{CommitSHA: commitSHA, Report: rep})
}

func loadCachedVerifyReport(evDir, commitSHA string) (proof.VerifyReport, bool) {
	raw, err := os.ReadFile(filepath.Join(evDir, "verify_report.json"))
	if err != nil {
		return proof.VerifyReport{}, false
	}
	var cached cachedVerifyReport
	if err := json.Unmarshal(raw, &cached); err != nil {
		return proof.VerifyReport{}, false
	}
	if cached.CommitSHA != commitSHA || !cached.Report.Passed {
		return proof.VerifyReport{}, false
	}
	return cached.Report, true
}

func saveCachedBuildReport(evDir, commitSHA string, rep adapters.BuildReport) error {
	return saveCachedJSON(filepath.Join(evDir, "build_report.json"), cachedBuildReport{CommitSHA: commitSHA, Report: rep})
}

func loadCachedBuildReport(evDir, commitSHA string) (*adapters.BuildReport, bool) {
	raw, err := os.ReadFile(filepath.Join(evDir, "build_report.json"))
	if err != nil {
		return nil, false
	}
	var cached cachedBuildReport
	if err := json.Unmarshal(raw, &cached); err != nil || cached.CommitSHA != commitSHA {
		return nil, false
	}
	return &cached.Report, true
}

func saveCachedStaticAudit(evDir, commitSHA string, v adapters.AuditVerdict) error {
	return saveCachedJSON(filepath.Join(evDir, "static_audit.json"), cachedStaticAudit{CommitSHA: commitSHA, Verdict: v})
}

func loadCachedStaticAudit(evDir, commitSHA string) (*adapters.AuditVerdict, bool) {
	raw, err := os.ReadFile(filepath.Join(evDir, "static_audit.json"))
	if err != nil {
		return nil, false
	}
	var cached cachedStaticAudit
	if err := json.Unmarshal(raw, &cached); err != nil || cached.CommitSHA != commitSHA {
		return nil, false
	}
	return &cached.Verdict, true
}

func saveCachedJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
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

	stageInstr := quota.EffectiveStageInstructions(stagesCfg, "static_audit")
	prompt := fmt.Sprintf(`%s

AUDITOR: %s reviewing %s work.
GOAL: %s
SPEC CONTRACT:
%s

GIT DIFF:
%s

Return STRICT JSON matching the AuditVerdict schema. Set verdict to "APPROVED" only if ready for live runtime proof; otherwise "REVISE" with concrete file + fix_hint findings.`,
		stageInstr, plan.Vendor, t.BuilderAgent, t.Goal, t.SpecJSON, diff)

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

	sha := t.HeadSHA
	if workSHA, sErr := worktree.HeadSHA(t.WorktreePath); sErr == nil && workSHA != "" {
		sha = workSHA
		t.HeadSHA = sha
	}
	if sha != "" {
		_ = saveCachedStaticAudit(o.EvidenceDir(t.ID), sha, verdict)
	}
	t.LastError = ""
	if strings.TrimSpace(t.ResultMarkdown) == "" && strings.TrimSpace(verdict.Summary) != "" {
		t.ResultMarkdown = verdict.Summary
	}

	// Option A: Child coding tasks finish into DONE after static audit; parent runs unified Live Proof on the combined branch.
	if t.ParentID != "" {
		t.SubStage = "completed_subtask"
		_ = o.store.UpdateTask(t)
		_ = o.store.Transition(t, store.StatusDone, "Subtask passed build, verify, and static audit")
		return
	}

	t.SubStage = "live_proof"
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

	evDir := o.EvidenceDir(t.ID)
	var verifyOutcomes []proof.CommandOutcome
	var verifySummary string
	if cachedRep, ok := loadCachedVerifyReport(evDir, headSHA); ok {
		verifyOutcomes = cachedRep.Outcomes
		verifySummary = cachedRep.Summary
	} else {
		rep := proof.RunVerifyCommands(ctx, t.WorktreePath, spec.VerifyCommands)
		verifyOutcomes = rep.Outcomes
		verifySummary = rep.Summary
		if rep.Passed {
			_ = saveCachedVerifyReport(evDir, headSHA, rep)
		}
	}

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

	stagingDir := filepath.Join(os.TempDir(), "agent-factory-evidence-"+t.ID)
	_ = os.RemoveAll(stagingDir)
	_ = os.MkdirAll(stagingDir, 0o755)
	defer os.RemoveAll(stagingDir)

	stageInstr := quota.EffectiveStageInstructions(stagesCfg, "live_proof")
	prompt := fmt.Sprintf(`%s

USER GOAL (WHAT MUST BE PROVED CHANGED):
%s

EXISTING EVIDENCE DIRECTORY (read-only reference):
%s

WRITABLE EVIDENCE STAGING DIRECTORY (save any new feature-proof screenshots as 03-*.png or video as feature-walkthrough.mp4 here - the orchestrator automatically ingests files from this directory):
%s

Deterministic Playwright verification just ran on commit %s and recorded:
- Target URL: %s
- Console errors: %d
- Network 5xx errors: %d
- Video duration: %.2fs
- Screenshot files on disk (inspect them if your tools support images): %s
- Checks run: %v
- Verify summary: %s

ACCEPTANCE CRITERIA:
%v

E2E INSTRUCTIONS:
%s

If this is a web/UI change and you need to demonstrate the changed state or verify additional interactive flows in a real browser, you may use:
  agent-browser --executable-path /usr/sbin/chromium open <url>
  agent-browser snapshot -i
  agent-browser screenshot %s/03-feature-proof.png
  agent-browser close
(Remember to start/stop any temporary server cleanly if needed, and verify every saved screenshot proves the user goal.)

Return STRICT JSON AuditVerdict:
- "APPROVED" if the runtime behavior, logs, and visual evidence clearly prove every acceptance criterion and visibly show the changed feature.
- "REVISE" if you find any visual defect, broken flow, or missing criterion.
- Ensure "summary" is a clear natural language summary explaining what changed, which terminal tests/checks ran, and what the visual/runtime evidence proved.`,
		stageInstr, t.Goal, evDir, stagingDir, headSHA, validated.TargetURL, validated.ConsoleErrorsCount, validated.NetworkErrorsCount,
		videoDuration(validated), strings.Join(screenshotPaths, ", "), validated.Checks, verifySummary,
		spec.AcceptanceCriteria, spec.E2EInstructions, stagingDir)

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

	// Ingest any staged artifacts from sandbox-writable stagingDir, register media, attach narrative & terminal outputs, then re-run fail-closed validator.
	_ = proof.IngestStagedEvidence(stagingDir, evDir)
	_ = proof.RegisterAdditionalEvidence(ctx, evDir)
	narrative := strings.TrimSpace(verdict.Summary)
	if narrative == "" {
		narrative = fmt.Sprintf("Verified %s. %s. Checks: %s.", t.Title, verifySummary, strings.Join(validated.Checks, "; "))
	}
	_ = proof.UpdateEvidenceNarrative(evDir, narrative, verifySummary, verifyOutcomes)
	finalHead, _ := worktree.HeadSHA(t.WorktreePath)
	validated, err = proof.ValidateEvidence(ctx, evDir, finalHead, string(t.ProjectType))
	if err != nil {
		o.handleFailureLoop(t, "LIVE_PROOF", "Post-audit evidence check failed: "+err.Error())
		return
	}

	validated.TaskKind = string(t.TaskKind)
	if t.ParentID == "" {
		if children, _ := o.store.ListChildTasks(t.ID); len(children) > 0 {
			validated.SubtaskSummaries = buildSubtaskEvidenceSummaries(children)
		}
	}
	manifestJSON, _ := json.Marshal(validated)
	_ = o.store.SaveEvidence(store.EvidenceRecord{
		TaskID:       t.ID,
		CommitSHA:    finalHead,
		ManifestJSON: string(manifestJSON),
		Verified:     true,
	})

	t.LastError = ""
	if strings.TrimSpace(narrative) != "" {
		t.ResultMarkdown = narrative
	}
	t.SubStage = "ready_for_review"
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
	t.SubStage = "retrying"
	_ = o.store.UpdateTask(t)
	nextStatus := store.StatusBuilding
	if t.TaskKind != store.TaskKindCoding && t.TaskKind != "" && t.TaskKind != store.TaskKindAuto {
		nextStatus = store.StatusRunning
	}
	_ = o.store.Transition(t, nextStatus, fmt.Sprintf("Self-heal loop %d/%d from %s", t.FixLoops, t.MaxFixLoops, stage))
}

func (o *Orchestrator) blockTask(t *store.Task, stage, reason string) {
	t.LastError = reason
	t.SubStage = "blocked"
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

func applyTimeoutProfile(profile, timeoutStr, idleStr string) (string, string) {
	switch strings.ToLower(strings.TrimSpace(profile)) {
	case "unlimited":
		return "none", "none"
	case "extended":
		return doubleDurationStr(timeoutStr), doubleDurationStr(idleStr)
	default:
		return timeoutStr, idleStr
	}
}

func doubleDurationStr(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "0", "0s", "0m", "0h", "none", "off", "unlimited", "disabled":
		return raw
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return raw
	}
	return (d * 2).String()
}

func (o *Orchestrator) invokeAgent(ctx context.Context, t *store.Task, stage string, cfg quota.StagesConfig, plan quota.RoutePlan, workDir, prompt, schema string) (*adapters.RunResult, error) {
	vSpec, ok := cfg.Vendors[string(plan.Vendor)]
	if !ok {
		vSpec = quota.DefaultVendors()[string(plan.Vendor)]
	}
	effTimeout, effIdle := applyTimeoutProfile(t.TimeoutProfile, plan.TimeoutDuration, plan.IdleTimeoutDuration)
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
		TimeoutDuration:     effTimeout,
		IdleTimeoutDuration: effIdle,
		LogDir:              o.cfg.LogsRoot,
		OnLine: func(line string) {
			if lvl, formatted, keep := adapters.FormatStreamLine(line); keep {
				_ = o.store.AppendEvent(t.ID, lvl, stage, formatted, "{}")
			}
		},
		OnWarn: func(msg string) {
			_ = o.store.AppendEvent(t.ID, "warn", stage, msg, "{}")
		},
	})

	exitCode := 0
	var dur int64
	var rawLog string
	var summary string
	var usage adapters.TokenUsage
	if res != nil {
		exitCode = res.ExitCode
		dur = res.DurationMS
		rawLog = res.RawLogPath
		summary = truncate(res.ResultJSON, 400)
		usage = res.Usage
	}
	if err != nil {
		exitCode = 1
		summary = err.Error()
	}
	_ = o.store.RecordRun(store.TaskRun{
		TaskID:          t.ID,
		Stage:           stage,
		Agent:           string(plan.Vendor),
		Model:           plan.Model,
		ExitCode:        exitCode,
		DurationMS:      dur,
		InputTokens:     usage.InputTokens,
		OutputTokens:    usage.OutputTokens,
		CacheReadTokens: usage.CacheReadTokens,
		TotalTokens:     usage.TotalTokens,
		Summary:         summary,
		RawOutputPath:   rawLog,
	})
	return res, err
}

// ApproveTask pushes the verified branch, creates a structured GitHub PR, posts PR evidence
// and linked-issue completion comments, cleans up the worktree, and marks MERGED.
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

	var spec *adapters.TaskSpec
	if strings.TrimSpace(t.SpecJSON) != "" && t.SpecJSON != "{}" {
		var parsed adapters.TaskSpec
		if json.Unmarshal([]byte(t.SpecJSON), &parsed) == nil {
			spec = &parsed
		}
	}

	evDir := o.EvidenceDir(t.ID)
	buildReport, _ := loadCachedBuildReport(evDir, ev.CommitSHA)
	staticAudit, _ := loadCachedStaticAudit(evDir, ev.CommitSHA)

	var manifest *proof.EvidenceManifest
	if strings.TrimSpace(ev.ManifestJSON) != "" {
		var parsed proof.EvidenceManifest
		if json.Unmarshal([]byte(ev.ManifestJSON), &parsed) == nil {
			manifest = &parsed
		}
	}
	runs, _ := o.store.ListRuns(taskID)

	closeIssue := true
	if strings.TrimSpace(t.ParentID) != "" {
		if parent, pErr := o.store.GetTask(t.ParentID); pErr == nil && strings.TrimSpace(parent.IssueRef) != "" && parent.IssueRef == t.IssueRef {
			closeIssue = false
		}
	}

	prBody := ghclient.FormatPRBody(ghclient.PRBodyInput{
		Task:        t,
		Spec:        spec,
		BuildReport: buildReport,
		StaticAudit: staticAudit,
		Manifest:    manifest,
		CloseIssue:  &closeIssue,
	})
	if err := worktree.Push(t.WorktreePath, t.BranchName); err != nil {
		return nil, err
	}
	prURL, err := o.gh.CreatePR(ctx, t.WorktreePath, t.BranchName, t.BaseBranch, t.Title, prBody)
	if err != nil {
		return nil, err
	}

	_, stagesCfg := o.EffectiveConfig(t.RepoPath)
	if stagesCfg.GitHub.ShouldPostPREvidenceComment() {
		var gistURL string
		var uploadedImgs []ghclient.UploadedImage
		if stagesCfg.GitHub.ShouldUploadEvidenceGist() && manifest != nil && len(manifest.Screenshots) > 0 {
			var gErr error
			gistURL, uploadedImgs, gErr = o.gh.UploadScreenshotsToGist(ctx, t.ID, evDir, manifest.Screenshots)
			if gErr != nil {
				_ = o.store.AppendEvent(t.ID, "warn", "HUMAN_GATE", fmt.Sprintf("Could not upload PR evidence screenshots to gist: %v", gErr), "{}")
			}
		}
		evComment := ghclient.FormatPREvidenceComment(ghclient.EvidenceCommentInput{
			Task:                t,
			StaticAudit:         staticAudit,
			Manifest:            manifest,
			Runs:                runs,
			GistURL:             gistURL,
			UploadedScreenshots: uploadedImgs,
		})
		if cErr := o.gh.CommentPR(ctx, t.RepoPath, prURL, evComment); cErr != nil {
			_ = o.store.AppendEvent(t.ID, "warn", "HUMAN_GATE", fmt.Sprintf("Could not post evidence comment on PR %s: %v", prURL, cErr), "{}")
		} else {
			_ = o.store.AppendEvent(t.ID, "info", "HUMAN_GATE", fmt.Sprintf("Posted verification evidence comment on PR %s", prURL), "{}")
		}
	}

	if strings.TrimSpace(t.IssueRef) != "" && stagesCfg.GitHub.ShouldCommentOnIssuePR() {
		summary := ""
		if manifest != nil && strings.TrimSpace(manifest.Summary) != "" {
			summary = manifest.Summary
		} else if buildReport != nil && strings.TrimSpace(buildReport.Summary) != "" {
			summary = buildReport.Summary
		} else if spec != nil {
			summary = spec.Summary
		}
		issueComment := ghclient.FormatIssuePRReadyComment(ghclient.IssuePRCommentInput{
			TaskID:   t.ID,
			PRURL:    prURL,
			HeadSHA:  ev.CommitSHA,
			Summary:  summary,
			Manifest: manifest,
		})
		if iErr := o.gh.CommentIssue(ctx, t.RepoPath, t.IssueRef, issueComment); iErr != nil {
			_ = o.store.AppendEvent(t.ID, "warn", "HUMAN_GATE", fmt.Sprintf("Could not post PR completion comment on issue %s: %v", t.IssueRef, iErr), "{}")
		} else {
			_ = o.store.AppendEvent(t.ID, "info", "HUMAN_GATE", fmt.Sprintf("Posted PR link and evidence summary on GitHub issue %s", t.IssueRef), "{}")
		}
	}

	t.PRURL = prURL
	_ = worktree.Remove(t.RepoPath, t.WorktreePath)
	t.WorktreePath = ""
	if err := o.store.Transition(t, store.StatusMerged, "Pushed & created PR: "+prURL); err != nil {
		return nil, err
	}
	return t, nil
}

// RejectTask sends a HUMAN_GATE card back to execution with explicit human feedback.
func (o *Orchestrator) RejectTask(taskID, note string) (*store.Task, error) {
	t, err := o.store.GetTask(taskID)
	if err != nil {
		return nil, err
	}
	if t.Status != store.StatusHumanGate && t.Status != store.StatusBlocked {
		return nil, fmt.Errorf("task %s is in %s, cannot request changes", taskID, t.Status)
	}
	trimmed := strings.TrimSpace(note)
	t.HumanNote = trimmed
	t.FixLoops = 0
	t.LastFailureHash = ""
	_, _ = o.store.AddTaskMessage(store.TaskMessage{
		TaskID:     t.ID,
		Role:       "human",
		ActionType: "reject",
		Content:    trimmed,
	})
	next := store.StatusBuilding
	if t.TaskKind != store.TaskKindCoding && t.TaskKind != "" && t.TaskKind != store.TaskKindAuto {
		next = store.StatusRunning
		t.SubStage = "running"
	} else {
		t.SubStage = "building"
	}
	if err := o.store.Transition(t, next, "Human requested changes: "+truncate(note, 160)); err != nil {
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
		t.SubStage = "planning"
	} else if t.TaskKind != store.TaskKindCoding && t.TaskKind != "" && t.TaskKind != store.TaskKindAuto {
		next = store.StatusRunning
		if children, _ := o.store.ListChildTasks(t.ID); len(children) > 0 {
			t.SubStage = "waiting_children"
			for _, c := range children {
				if c.Status == store.StatusBlocked {
					_, _ = o.RetryTask(c.ID)
				}
			}
		} else {
			t.SubStage = "running"
		}
	} else {
		t.SubStage = "building"
	}
	if err := o.store.Transition(t, next, "Manual retry triggered"); err != nil {
		return nil, err
	}
	o.Wake()
	return t, nil
}

// AbortTask cancels a task, kills any active worker, and removes its own worktree (never removing a shared parent worktree for a child).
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
	if t.WorktreePath != "" && t.ParentID == "" {
		_ = worktree.Remove(t.RepoPath, t.WorktreePath)
		t.WorktreePath = ""
	}
	if t.ParentID == "" {
		children, _ := o.store.ListChildTasks(t.ID)
		for _, c := range children {
			if !store.IsTerminalDone(c.Status) && c.Status != store.StatusCancelled {
				_, _ = o.AbortTask(c.ID)
			}
		}
	}
	t.SubStage = "cancelled"
	if err := o.store.Transition(t, store.StatusCancelled, "Task aborted"); err != nil {
		return nil, err
	}
	return t, nil
}

// DeleteTask removes a finished (DONE, MERGED, or CANCELLED) task card, cleaning up child subtasks, evidence dirs, and parent worktrees.
func (o *Orchestrator) DeleteTask(taskID string) error {
	o.mu.Lock()
	_, active := o.active[taskID]
	o.mu.Unlock()
	if active {
		return fmt.Errorf("cannot remove task %s while a worker is actively running", taskID)
	}

	t, err := o.store.GetTask(taskID)
	if err != nil {
		return err
	}
	if !store.IsTerminalDone(t.Status) && t.Status != store.StatusCancelled {
		return fmt.Errorf("cannot remove task %s in status %s (only DONE, MERGED, or CANCELLED tasks can be removed)", taskID, t.Status)
	}

	if t.ParentID == "" {
		children, _ := o.store.ListChildTasks(t.ID)
		for _, c := range children {
			o.mu.Lock()
			_, childActive := o.active[c.ID]
			o.mu.Unlock()
			if childActive {
				return fmt.Errorf("cannot remove task %s while subtask %s is actively running", taskID, c.ID)
			}
		}
		for _, c := range children {
			_ = os.RemoveAll(o.EvidenceDir(c.ID))
			_ = o.store.DeleteTask(c.ID)
		}
	}

	if t.WorktreePath != "" && t.ParentID == "" {
		_ = worktree.Remove(t.RepoPath, t.WorktreePath)
	}
	_ = os.RemoveAll(o.EvidenceDir(taskID))
	return o.store.DeleteTask(taskID)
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
