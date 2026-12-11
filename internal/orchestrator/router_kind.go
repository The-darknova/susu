package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/danny/agent-factory/internal/adapters"
	"github.com/danny/agent-factory/internal/proof"
	"github.com/danny/agent-factory/internal/store"
	"github.com/danny/agent-factory/internal/worktree"
)

func (o *Orchestrator) reconcileParentGroup(ctx context.Context, parent *store.Task) {
	children, err := o.store.ListChildTasks(parent.ID)
	if err != nil || len(children) == 0 {
		return
	}

	var nonCancelled int
	var doneCount int
	for _, c := range children {
		if c.Status == store.StatusCancelled {
			continue
		}
		nonCancelled++
		if c.Status == store.StatusBlocked {
			o.blockTask(parent, "RUNNING", fmt.Sprintf("Subtask %s (%s) blocked: %s", c.ID, c.Title, truncate(c.LastError, 180)))
			return
		}
		if store.IsTerminalDone(c.Status) {
			doneCount++
		}
	}

	if nonCancelled == 0 {
		parent.SubStage = "cancelled"
		_ = o.store.Transition(parent, store.StatusCancelled, "All subtasks cancelled")
		return
	}
	if doneCount < nonCancelled {
		return
	}

	summaries := buildSubtaskEvidenceSummaries(children)
	combinedMarkdown := aggregateChildrenMarkdown(parent, children)
	parent.ResultMarkdown = combinedMarkdown
	parent.LastError = ""

	if parent.TaskKind == store.TaskKindCoding {
		if parent.WorktreePath != "" {
			if sha, shaErr := worktree.HeadSHA(parent.WorktreePath); shaErr == nil && sha != "" {
				parent.HeadSHA = sha
			}
		}
		parent.SubStage = "verifying"
		_ = o.store.UpdateTask(parent)
		_ = o.store.Transition(parent, store.StatusVerifying, fmt.Sprintf("All %d subtasks completed; running unified verification", nonCancelled))
		o.Wake()
		return
	}

	manifest := o.aggregateChildrenEvidence(parent, children, summaries, combinedMarkdown)
	evDir := o.EvidenceDir(parent.ID)
	if err := proof.WriteKindEvidence(evDir, &manifest); err != nil {
		o.blockTask(parent, "EVIDENCE", fmt.Sprintf("write grouped evidence: %v", err))
		return
	}

	if parent.NeedsAudit && len(manifest.ProposedActions) == 0 {
		parent.SubStage = "auditing"
		_ = o.store.UpdateTask(parent)
		_ = o.store.Transition(parent, store.StatusAuditing, fmt.Sprintf("All %d subtasks completed; starting group audit", nonCancelled))
		o.Wake()
		return
	}

	validated, err := proof.ValidateEvidenceByKind(ctx, string(parent.TaskKind), evDir, "", "")
	if err != nil {
		o.blockTask(parent, "EVIDENCE", err.Error())
		return
	}
	manifestJSON, _ := json.Marshal(validated)
	_ = o.store.SaveEvidence(store.EvidenceRecord{
		TaskID:       parent.ID,
		CommitSHA:    "",
		ManifestJSON: string(manifestJSON),
		Verified:     true,
	})

	if len(validated.ProposedActions) > 0 {
		parent.SubStage = "awaiting_approval"
	} else {
		parent.SubStage = "ready_for_review"
	}
	_ = o.store.UpdateTask(parent)
	if err := o.store.Transition(parent, store.StatusHumanGate, fmt.Sprintf("Grouped %d subtasks ready for Human Gate", nonCancelled)); err == nil {
		notifyDesktop("Agent Factory: Ready for Review", fmt.Sprintf("%s (%s) completed all subtasks.", parent.Title, parent.ID))
	}
}

func buildSubtaskEvidenceSummaries(children []*store.Task) []proof.SubtaskEvidenceSummary {
	out := make([]proof.SubtaskEvidenceSummary, 0, len(children))
	for _, c := range children {
		out = append(out, proof.SubtaskEvidenceSummary{
			TaskID:         c.ID,
			Title:          c.Title,
			Status:         string(c.Status),
			Summary:        truncate(c.ResultMarkdown, 240),
			ResultMarkdown: c.ResultMarkdown,
		})
	}
	return out
}

func aggregateChildrenMarkdown(parent *store.Task, children []*store.Task) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## %s\n\nGrouped summary across %d subtask(s):\n", parent.Title, len(children))
	for _, c := range children {
		fmt.Fprintf(&b, "\n### %s (`%s` - %s)\n", c.Title, c.ID, c.Status)
		if strings.TrimSpace(c.ResultMarkdown) != "" {
			b.WriteString(strings.TrimSpace(c.ResultMarkdown))
			b.WriteString("\n")
		} else {
			b.WriteString("_No markdown output recorded._\n")
		}
	}
	return strings.TrimSpace(b.String())
}

func (o *Orchestrator) aggregateChildrenEvidence(parent *store.Task, children []*store.Task, summaries []proof.SubtaskEvidenceSummary, combinedMarkdown string) proof.EvidenceManifest {
	manifest := proof.EvidenceManifest{
		TaskID:           parent.ID,
		TaskKind:         string(parent.TaskKind),
		Summary:          fmt.Sprintf("Completed %d grouped subtask(s) for %s", len(children), parent.Title),
		ResultMarkdown:   combinedMarkdown,
		SubtaskSummaries: summaries,
		ArtifactHashes:   make(map[string]string),
	}
	seenSource := make(map[string]bool)
	for _, c := range children {
		if c.Status == store.StatusCancelled {
			continue
		}
		ev, err := o.store.GetEvidence(c.ID)
		if err != nil || strings.TrimSpace(ev.ManifestJSON) == "" {
			continue
		}
		var cm proof.EvidenceManifest
		if json.Unmarshal([]byte(ev.ManifestJSON), &cm) != nil {
			continue
		}
		for _, src := range cm.Sources {
			if !seenSource[src] {
				seenSource[src] = true
				manifest.Sources = append(manifest.Sources, src)
			}
		}
		for k, v := range cm.ArtifactHashes {
			manifest.ArtifactHashes[k] = v
		}
		manifest.CommandsRun = append(manifest.CommandsRun, cm.CommandsRun...)
		manifest.ProposedActions = append(manifest.ProposedActions, cm.ProposedActions...)
		manifest.ChecklistResults = append(manifest.ChecklistResults, cm.ChecklistResults...)
	}
	if len(manifest.ArtifactHashes) == 0 {
		manifest.ArtifactHashes = nil
	}
	return manifest
}

func (o *Orchestrator) runGenericRunner(ctx context.Context, t *store.Task) {
	if t.Status == store.StatusReady {
		t.SubStage = "running"
		if err := o.store.Transition(t, store.StatusRunning, "Starting runner execution"); err != nil {
			return
		}
	}

	snap := o.poller.Snapshot(ctx)
	_, stagesCfg := o.EffectiveConfig(t.RepoPath)
	plan := o.router.SelectForStage("building", stagesCfg, snap, "", t.BuilderAgent)
	t.BuilderAgent = plan.Vendor
	t.AuditorAgent = store.OppositeAgent(plan.Vendor)
	t.SubStage = "running"
	_ = o.store.UpdateTask(t)

	var spec adapters.TaskSpec
	_ = json.Unmarshal([]byte(t.SpecJSON), &spec)

	workDir := o.taskWorkDir(t)
	evDir := o.EvidenceDir(t.ID)
	_ = os.MkdirAll(evDir, 0o755)

	prompt := buildGenericRunnerPrompt(t, &spec, workDir, evDir)
	res, usedPlan, err := o.invokeAgentWithFallback(ctx, t, "building", "RUNNING", stagesCfg, plan, workDir, prompt, adapters.RunnerReportSchema)
	if usedPlan.Vendor != "" && usedPlan.Vendor != t.BuilderAgent {
		t.BuilderAgent = usedPlan.Vendor
		t.AuditorAgent = store.OppositeAgent(usedPlan.Vendor)
		_ = o.store.UpdateTask(t)
	}
	if err != nil {
		o.handleFailureLoop(t, "RUNNING", err.Error())
		return
	}

	var report adapters.RunnerReport
	if err := json.Unmarshal([]byte(res.ResultJSON), &report); err != nil {
		o.handleFailureLoop(t, "RUNNING", fmt.Sprintf("invalid RunnerReport JSON: %v", err))
		return
	}

	resultMD := strings.TrimSpace(report.ResultMarkdown)
	if resultMD == "" {
		resultMD = strings.TrimSpace(report.Summary)
	}

	artifactHashes, err := collectArtifactHashes(workDir, evDir, report.Artifacts)
	if err != nil {
		o.handleFailureLoop(t, "RUNNING", fmt.Sprintf("artifact hash check failed: %v", err))
		return
	}

	cmdOutcomes := make([]proof.CommandOutcome, 0, len(report.CommandsRun))
	for _, c := range report.CommandsRun {
		cmdOutcomes = append(cmdOutcomes, proof.CommandOutcome{
			Command:    c.Command,
			ExitCode:   c.ExitCode,
			OutputTail: c.OutputExcerpt,
		})
	}
	proposed := make([]proof.ProposedActionEvidence, 0, len(report.ProposedActions))
	for i, pa := range report.ProposedActions {
		id := strings.TrimSpace(pa.ID)
		if id == "" {
			id = fmt.Sprintf("action-%d", i+1)
		}
		proposed = append(proposed, proof.ProposedActionEvidence{
			ID:        id,
			Command:   pa.Command,
			Rationale: pa.Rationale,
			Risk:      pa.Risk,
			Rollback:  pa.Rollback,
			Status:    "pending",
		})
	}

	manifest := proof.EvidenceManifest{
		TaskID:          t.ID,
		TaskKind:        string(t.TaskKind),
		Summary:         strings.TrimSpace(report.Summary),
		ResultMarkdown:  resultMD,
		Sources:         report.Sources,
		ArtifactHashes:  artifactHashes,
		CommandsRun:     cmdOutcomes,
		ProposedActions: proposed,
		TerminalOutputs: cmdOutcomes,
	}
	if err := proof.WriteKindEvidence(evDir, &manifest); err != nil {
		o.blockTask(t, "RUNNING", fmt.Sprintf("write evidence failed: %v", err))
		return
	}

	t.ResultMarkdown = resultMD
	t.HumanNote = ""
	t.LastError = ""
	_, _ = o.store.AddTaskMessage(store.TaskMessage{
		TaskID:     t.ID,
		Role:       "runner",
		ActionType: "result",
		Content:    resultMD,
	})

	if len(proposed) > 0 {
		validated, err := proof.ValidateEvidenceByKind(ctx, string(t.TaskKind), evDir, "", "")
		if err != nil {
			o.handleFailureLoop(t, "RUNNING", err.Error())
			return
		}
		manifestJSON, _ := json.Marshal(validated)
		_ = o.store.SaveEvidence(store.EvidenceRecord{
			TaskID:       t.ID,
			CommitSHA:    "",
			ManifestJSON: string(manifestJSON),
			Verified:     true,
		})
		if t.ParentID != "" {
			t.SubStage = "pending_approval"
			_ = o.store.UpdateTask(t)
			_ = o.store.Transition(t, store.StatusDone, fmt.Sprintf("Subtask proposed %d gated action(s) for parent review", len(proposed)))
			return
		}
		t.SubStage = "awaiting_approval"
		_ = o.store.UpdateTask(t)
		if err := o.store.Transition(t, store.StatusHumanGate, fmt.Sprintf("Diagnosis ready with %d gated action(s) awaiting human approval", len(proposed))); err == nil {
			notifyDesktop("Agent Factory: Action Approval Needed", fmt.Sprintf("%s (%s) proposed privileged/destructive action(s).", t.Title, t.ID))
		}
		return
	}

	if t.NeedsAudit {
		t.SubStage = "auditing"
		_ = o.store.UpdateTask(t)
		_ = o.store.Transition(t, store.StatusAuditing, "Runner finished; starting verification audit")
		return
	}

	validated, err := proof.ValidateEvidenceByKind(ctx, string(t.TaskKind), evDir, "", "")
	if err != nil {
		o.handleFailureLoop(t, "RUNNING", err.Error())
		return
	}
	manifestJSON, _ := json.Marshal(validated)
	_ = o.store.SaveEvidence(store.EvidenceRecord{
		TaskID:       t.ID,
		CommitSHA:    "",
		ManifestJSON: string(manifestJSON),
		Verified:     true,
	})

	if t.ParentID != "" {
		t.SubStage = "completed_subtask"
		_ = o.store.UpdateTask(t)
		_ = o.store.Transition(t, store.StatusDone, "Subtask runner completed")
		return
	}

	t.SubStage = "ready_for_review"
	_ = o.store.UpdateTask(t)
	if err := o.store.Transition(t, store.StatusHumanGate, "Result ready for Human Gate"); err == nil {
		notifyDesktop("Agent Factory: Ready for Review", fmt.Sprintf("%s (%s) is ready for review.", t.Title, t.ID))
	}
}

func buildGenericRunnerPrompt(t *store.Task, spec *adapters.TaskSpec, workDir, evDir string) string {
	var kindGuidance string
	switch t.TaskKind {
	case store.TaskKindQuick:
		kindGuidance = `TASK KIND: quick (direct lookup / concise answer).
Provide a crisp, accurate, helpful answer in result_markdown (include any sources in sources[]). Do not modify repository files unless asked.`
	case store.TaskKindResearch:
		kindGuidance = `TASK KIND: research (investigation / comparison / synthesis).
Produce a well-structured markdown report in result_markdown with concrete findings, trade-offs, and citations in sources[].`
	case store.TaskKindDocs:
		kindGuidance = fmt.Sprintf(`TASK KIND: docs (writing / technical documentation).
Write the requested documentation cleanly (into %s or %s if creating standalone files), list any written file paths in artifacts[], and include the full rendered text or concise summary in result_markdown.`, workDir, evDir)
	case store.TaskKindSystemOps:
		kindGuidance = `TASK KIND: system_ops (system troubleshooting & configuration).
SAFETY BOUNDARY (STRICT):
1. TIER 1 (AUTO-RUN ALLOWED): Read-only diagnostics (journalctl, systemctl status, ss, df, ps, docker ps/logs, ip addr) and safe non-destructive user-space fixes. Record executed commands in commands_run[].
2. TIER 2 (GATED - DO NOT EXECUTE DIRECTLY): NEVER run sudo, pkexec, commands modifying /etc, /usr, /boot, or destructive deletions/restarts of critical system services. Instead, put those commands in proposed_actions[] with exact command, rationale, risk ("privileged" or "destructive"), and rollback instructions so the Human Gate can approve them.`
	default:
		kindGuidance = `Execute the Planner instructions and return a structured RunnerReport.`
	}

	var feedbackBlock string
	if strings.TrimSpace(t.HumanNote) != "" {
		feedbackBlock += "\nHUMAN REVIEWER FEEDBACK (HIGHEST PRIORITY):\n" + t.HumanNote + "\n"
	}
	if strings.TrimSpace(t.LastError) != "" {
		feedbackBlock += "\nPREVIOUS AUDIT / RUNNER ISSUES TO RESOLVE:\n" + t.LastError + "\n"
	}

	guidelines := "(none)"
	if len(spec.Guidelines) > 0 {
		guidelines = "- " + strings.Join(spec.Guidelines, "\n- ")
	}
	checklist := "(none)"
	if len(spec.Checklist) > 0 {
		checklist = "- " + strings.Join(spec.Checklist, "\n- ")
	}

	return fmt.Sprintf(`%s

WORKING DIRECTORY: %s
EVIDENCE DIRECTORY: %s
TASK TITLE: %s
USER GOAL:
%s

PLANNER SUMMARY:
%s

PLANNER GUIDELINES:
%s

VERIFICATION CHECKLIST:
%s
%s
Return STRICT JSON matching the RunnerReport schema.`,
		kindGuidance, workDir, evDir, t.Title, t.Goal, spec.Summary, guidelines, checklist, feedbackBlock)
}

func collectArtifactHashes(workDir, evDir string, artifacts []string) (map[string]string, error) {
	if len(artifacts) == 0 {
		return nil, nil
	}
	hashes := make(map[string]string, len(artifacts))
	for _, raw := range artifacts {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if strings.Contains(trimmed, "..") {
			return nil, fmt.Errorf("disallowed relative traversal in artifact path %q", trimmed)
		}
		var candidate string
		if filepath.IsAbs(trimmed) {
			candidate = filepath.Clean(trimmed)
		} else {
			wdCand := filepath.Join(workDir, trimmed)
			evCand := filepath.Join(evDir, trimmed)
			if _, err := os.Stat(wdCand); err == nil {
				candidate = wdCand
			} else {
				candidate = evCand
			}
		}
		sum, err := proof.FileSHA256(candidate)
		if err != nil {
			return nil, fmt.Errorf("hash artifact %q: %w", trimmed, err)
		}
		hashes[candidate] = sum
	}
	if len(hashes) == 0 {
		return nil, nil
	}
	return hashes, nil
}

func (o *Orchestrator) runGenericAudit(ctx context.Context, t *store.Task) {
	evDir := o.EvidenceDir(t.ID)
	rawManifest, err := os.ReadFile(filepath.Join(evDir, "evidence.json"))
	if err != nil {
		o.handleFailureLoop(t, "AUDITING", fmt.Sprintf("missing evidence.json for audit: %v", err))
		return
	}
	var manifest proof.EvidenceManifest
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		o.handleFailureLoop(t, "AUDITING", fmt.Sprintf("invalid evidence.json: %v", err))
		return
	}

	var spec adapters.TaskSpec
	_ = json.Unmarshal([]byte(t.SpecJSON), &spec)

	snap := o.poller.Snapshot(ctx)
	_, stagesCfg := o.EffectiveConfig(t.RepoPath)
	plan := o.router.SelectForStage("static_audit", stagesCfg, snap, t.BuilderAgent, "")
	workDir := o.taskWorkDir(t)

	checklistText := "(none specified)"
	if len(spec.Checklist) > 0 {
		checklistText = "- " + strings.Join(spec.Checklist, "\n- ")
	}
	guidelinesText := "(none specified)"
	if len(spec.Guidelines) > 0 {
		guidelinesText = "- " + strings.Join(spec.Guidelines, "\n- ")
	}

	prompt := fmt.Sprintf(`You are the Cross-Lab Verification Auditor (%s reviewing %s output) for a %s task.
Verify whether the Runner output satisfies the user goal, Planner guidelines, and verification checklist.

TASK TITLE: %s
USER GOAL:
%s

PLANNER GUIDELINES:
%s

VERIFICATION CHECKLIST:
%s

RUNNER EVIDENCE MANIFEST (JSON):
%s

Return STRICT JSON matching the AuditVerdict schema:
- verdict: "APPROVED" only if all checklist items and acceptance criteria are genuinely met; "REVISE" with concrete fix_hint items if incomplete, inaccurate, or failing; "ESCALATE" if impossible/blocked.
- summary: crisp audit verdict summary suitable for the Human Gate.`,
		plan.Vendor, t.BuilderAgent, t.TaskKind, t.Title, t.Goal, guidelinesText, checklistText, truncate(string(rawManifest), 24000))

	res, _, err := o.invokeAgentWithFallback(ctx, t, "static_audit", "AUDITING", stagesCfg, plan, workDir, prompt, adapters.AuditVerdictSchema)
	if err != nil {
		o.handleFailureLoop(t, "AUDITING", err.Error())
		return
	}

	var verdict adapters.AuditVerdict
	if err := json.Unmarshal([]byte(res.ResultJSON), &verdict); err != nil {
		o.handleFailureLoop(t, "AUDITING", fmt.Sprintf("invalid AuditVerdict JSON: %v", err))
		return
	}

	_, _ = o.store.AddTaskMessage(store.TaskMessage{
		TaskID:     t.ID,
		Role:       "auditor",
		ActionType: "audit",
		Content:    fmt.Sprintf("Verdict: **%s** (confidence %.2f)\n\n%s", verdict.Verdict, verdict.Confidence, verdict.Summary),
	})

	if verdict.Verdict != "APPROVED" {
		b, _ := json.MarshalIndent(verdict, "", "  ")
		if verdict.Verdict == "ESCALATE" {
			o.blockTask(t, "AUDITING", string(b))
			return
		}
		o.handleFailureLoop(t, "AUDITING", string(b))
		return
	}

	if strings.TrimSpace(verdict.Summary) != "" {
		manifest.Summary = strings.TrimSpace(verdict.Summary)
	}
	if len(spec.Checklist) > 0 {
		items := make([]proof.ChecklistItem, 0, len(spec.Checklist))
		for _, item := range spec.Checklist {
			items = append(items, proof.ChecklistItem{
				Item:   item,
				Passed: true,
				Notes:  verdict.Summary,
			})
		}
		manifest.ChecklistResults = items
	}
	if err := proof.WriteKindEvidence(evDir, &manifest); err != nil {
		o.handleFailureLoop(t, "AUDITING", fmt.Sprintf("update audited evidence failed: %v", err))
		return
	}

	validated, err := proof.ValidateEvidenceByKind(ctx, string(t.TaskKind), evDir, "", "")
	if err != nil {
		o.handleFailureLoop(t, "AUDITING", "Post-audit evidence check failed: "+err.Error())
		return
	}
	manifestJSON, _ := json.Marshal(validated)
	_ = o.store.SaveEvidence(store.EvidenceRecord{
		TaskID:       t.ID,
		CommitSHA:    "",
		ManifestJSON: string(manifestJSON),
		Verified:     true,
	})

	t.LastError = ""
	if t.ParentID != "" {
		t.SubStage = "completed_subtask"
		_ = o.store.UpdateTask(t)
		_ = o.store.Transition(t, store.StatusDone, "Subtask passed verification audit")
		return
	}

	t.SubStage = "ready_for_review"
	_ = o.store.UpdateTask(t)
	if err := o.store.Transition(t, store.StatusHumanGate, "Audit approved; ready for Human Gate"); err == nil {
		notifyDesktop("Agent Factory: Ready for Review", fmt.Sprintf("%s (%s) passed audit.", t.Title, t.ID))
	}
}
