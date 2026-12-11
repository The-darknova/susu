package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/danny/agent-factory/internal/adapters"
	"github.com/danny/agent-factory/internal/proof"
	"github.com/danny/agent-factory/internal/store"
	"github.com/danny/agent-factory/internal/worktree"
)

// InstructResult summarizes the outcome of a Human Gate instruction handled by the Planner.
type InstructResult struct {
	Task       *store.Task                 `json:"task"`
	Directive  adapters.HumanGateDirective `json:"directive"`
	Messages   []store.TaskMessage         `json:"messages"`
	ActionLogs []string                    `json:"action_logs,omitempty"`
}

// ValidateTask marks a HUMAN_GATE task cleanly DONE without forcing a GitHub PR,
// releasing any parent-owned worktree directory while preserving git branches.
func (o *Orchestrator) ValidateTask(taskID string) (*store.Task, error) {
	t, err := o.store.GetTask(taskID)
	if err != nil {
		return nil, err
	}
	if t.Status != store.StatusHumanGate {
		return nil, fmt.Errorf("task %s is in %s, expected HUMAN_GATE", taskID, t.Status)
	}
	if t.WorktreePath != "" && t.ParentID == "" {
		_ = worktree.Remove(t.RepoPath, t.WorktreePath)
		t.WorktreePath = ""
	}
	t.SubStage = "validated"
	_, _ = o.store.AddTaskMessage(store.TaskMessage{
		TaskID:     t.ID,
		Role:       "human",
		ActionType: "validate",
		Content:    "Validated and marked task Done.",
	})
	if err := o.store.Transition(t, store.StatusDone, "Validated at Human Gate"); err != nil {
		return nil, err
	}
	return t, nil
}

// InstructTask forwards a free-text Human Gate instruction to the Planner with full conversation
// thread and grouped subtask context, then executes deterministic actions or loops back to execution.
func (o *Orchestrator) InstructTask(ctx context.Context, taskID, instruction string) (*InstructResult, error) {
	trimmed := strings.TrimSpace(instruction)
	if trimmed == "" {
		return nil, fmt.Errorf("instruction cannot be empty")
	}

	t, err := o.store.GetTask(taskID)
	if err != nil {
		return nil, err
	}
	if t.Status != store.StatusHumanGate && t.Status != store.StatusBlocked {
		return nil, fmt.Errorf("task %s is in %s; instructions are accepted at HUMAN_GATE or BLOCKED", taskID, t.Status)
	}

	if _, err := o.store.AddTaskMessage(store.TaskMessage{
		TaskID:     t.ID,
		Role:       "human",
		ActionType: "instruct",
		Content:    trimmed,
	}); err != nil {
		return nil, err
	}

	children, _ := o.store.ListChildTasks(t.ID)
	messages, _ := o.store.ListTaskMessages(t.ID)
	ev, _ := o.store.GetEvidence(t.ID)

	snap := o.poller.Snapshot(ctx)
	_, stagesCfg := o.EffectiveConfig(t.RepoPath)
	plan := o.router.SelectForStage("planning", stagesCfg, snap, "", "")
	workDir := o.taskWorkDir(t)

	prompt := buildHumanGateInstructPrompt(t, children, messages, ev, trimmed)
	res, _, err := o.invokeAgentWithFallback(ctx, t, "planning", "PLANNING", stagesCfg, plan, workDir, prompt, adapters.HumanGateDirectiveSchema)
	if err != nil {
		return nil, fmt.Errorf("planner instruction failed: %w", err)
	}

	var directive adapters.HumanGateDirective
	if err := json.Unmarshal([]byte(res.ResultJSON), &directive); err != nil {
		return nil, fmt.Errorf("invalid HumanGateDirective JSON: %w", err)
	}

	replyText := strings.TrimSpace(directive.ReplyMarkdown)
	if replyText == "" {
		replyText = fmt.Sprintf("Processed instruction (%s).", directive.Mode)
	}
	_, _ = o.store.AddTaskMessage(store.TaskMessage{
		TaskID:     t.ID,
		Role:       "planner",
		ActionType: directive.Mode,
		Content:    replyText,
	})

	var actionLogs []string
	switch directive.Mode {
	case "direct_reply":
		// Keep current status and thread reply only.
	case "execute_action":
		logs, actErr := o.executeHumanGateActions(ctx, t, directive.Actions)
		actionLogs = append(actionLogs, logs...)
		if actErr != nil {
			_, _ = o.store.AddTaskMessage(store.TaskMessage{
				TaskID:     t.ID,
				Role:       "system",
				ActionType: "error",
				Content:    actErr.Error(),
			})
			return nil, actErr
		}
	case "replan_loop":
		logs, replanErr := o.applyReplanDirective(ctx, t, children, &directive, trimmed)
		actionLogs = append(actionLogs, logs...)
		if replanErr != nil {
			return nil, replanErr
		}
	default:
		return nil, fmt.Errorf("unsupported directive mode %q", directive.Mode)
	}

	updatedTask, _ := o.store.GetTask(t.ID)
	updatedMsgs, _ := o.store.ListTaskMessages(t.ID)
	return &InstructResult{
		Task:       updatedTask,
		Directive:  directive,
		Messages:   updatedMsgs,
		ActionLogs: actionLogs,
	}, nil
}

func buildHumanGateInstructPrompt(t *store.Task, children []*store.Task, messages []store.TaskMessage, ev *store.EvidenceRecord, instruction string) string {
	var childBlock strings.Builder
	if len(children) > 0 {
		childBlock.WriteString("\nGROUPED SUBTASKS UNDER THIS PARENT:\n")
		for _, c := range children {
			fmt.Fprintf(&childBlock, "- id=%s | status=%s | title=%s | depends_on=%s\n  result=%s\n",
				c.ID, c.Status, c.Title, c.DependsOnJSON, truncate(c.ResultMarkdown, 400))
		}
	}

	var evBlock string
	if ev != nil && strings.TrimSpace(ev.ManifestJSON) != "" {
		evBlock = "\nEVIDENCE MANIFEST (JSON):\n" + truncate(ev.ManifestJSON, 12000) + "\n"
	}

	var threadBlock strings.Builder
	if len(messages) > 0 {
		threadBlock.WriteString("\nCONVERSATION HISTORY:\n")
		start := 0
		if len(messages) > 20 {
			start = len(messages) - 20
		}
		for _, m := range messages[start:] {
			fmt.Fprintf(&threadBlock, "[%s/%s] %s\n", m.Role, m.ActionType, truncate(m.Content, 800))
		}
	}

	return fmt.Sprintf(`You are the Planner managing the interactive Human Gate for task %s.
Interpret the human's latest instruction in full context and decide whether to:
1. "direct_reply": answer a question or clarify without changing code or moving the card.
2. "execute_action": perform concrete finalizer actions requested by the human:
   - "create_pr": push branch and open GitHub PR (coding tasks with worktree)
   - "push_branch": push branch without opening PR
   - "merge_local": merge the task branch locally into base branch
   - "export_file": write result_markdown to target file path
   - "run_approved_cmd": run an explicitly human-approved system_ops command (include exact command in action.command)
   - "mark_done": mark the task DONE
3. "replan_loop": send work back to Runners with updated instructions/guidelines.
   - If this task has GROUPED SUBTASKS, set subtask_plan[] using exact task_id values with action "keep", "redo", "revalidate", "cancel", or "add" (title + goal + depends_on) so no dependent subtask is left stale or orphaned!

TASK SUMMARY:
- id: %s
- title: %s
- task_kind: %s
- status: %s
- repo_path: %s
- branch_name: %s
- pr_url: %s
- goal: %s

SPEC CONTRACT:
%s
%s%s%s
LATEST HUMAN INSTRUCTION:
%s

Return STRICT JSON matching the HumanGateDirective schema.`,
		t.ID, t.ID, t.Title, t.TaskKind, t.Status, t.RepoPath, t.BranchName, t.PRURL, t.Goal,
		truncate(t.SpecJSON, 4000), childBlock.String(), evBlock, threadBlock.String(), instruction)
}

func (o *Orchestrator) executeHumanGateActions(ctx context.Context, t *store.Task, actions []adapters.FinalizerAction) ([]string, error) {
	var logs []string
	for _, act := range actions {
		switch act.Type {
		case "create_pr":
			updated, err := o.ApproveTask(ctx, t.ID)
			if err != nil {
				return logs, err
			}
			*t = *updated
			msg := "Created PR: " + updated.PRURL
			logs = append(logs, msg)
			_, _ = o.store.AddTaskMessage(store.TaskMessage{TaskID: t.ID, Role: "system", ActionType: "execute_action", Content: msg})
		case "push_branch":
			if t.WorktreePath == "" || t.BranchName == "" {
				return logs, fmt.Errorf("task %s has no worktree/branch to push", t.ID)
			}
			if err := worktree.Push(t.WorktreePath, t.BranchName); err != nil {
				return logs, err
			}
			msg := "Pushed branch " + t.BranchName
			logs = append(logs, msg)
			_, _ = o.store.AddTaskMessage(store.TaskMessage{TaskID: t.ID, Role: "system", ActionType: "execute_action", Content: msg})
		case "merge_local":
			if t.RepoPath == "" || t.BranchName == "" {
				return logs, fmt.Errorf("task %s has no repo/branch for local merge", t.ID)
			}
			if err := worktree.MergeLocal(t.RepoPath, t.BranchName, t.BaseBranch); err != nil {
				return logs, err
			}
			if t.WorktreePath != "" {
				_ = worktree.Remove(t.RepoPath, t.WorktreePath)
				t.WorktreePath = ""
				_ = o.store.UpdateTask(t)
			}
			msg := fmt.Sprintf("Merged %s locally into %s", t.BranchName, t.BaseBranch)
			logs = append(logs, msg)
			_, _ = o.store.AddTaskMessage(store.TaskMessage{TaskID: t.ID, Role: "system", ActionType: "execute_action", Content: msg})
		case "export_file":
			target, err := resolveSafeExportPath(t, act.Target)
			if err != nil {
				return logs, err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return logs, err
			}
			content := t.ResultMarkdown
			if strings.TrimSpace(content) == "" {
				content = act.Notes
			}
			if err := os.WriteFile(target, []byte(content+"\n"), 0o644); err != nil {
				return logs, err
			}
			msg := "Exported result markdown to " + target
			logs = append(logs, msg)
			_, _ = o.store.AddTaskMessage(store.TaskMessage{TaskID: t.ID, Role: "system", ActionType: "execute_action", Content: msg})
		case "run_approved_cmd":
			cmdStr := strings.TrimSpace(act.Command)
			if cmdStr == "" {
				return logs, fmt.Errorf("run_approved_cmd action requires non-empty command")
			}
			out, exitCode, runErr := o.runApprovedSystemCommand(ctx, t, cmdStr)
			msg := fmt.Sprintf("Executed approved command `%s` (exit=%d):\n%s", cmdStr, exitCode, truncate(out, 1200))
			logs = append(logs, msg)
			_, _ = o.store.AddTaskMessage(store.TaskMessage{TaskID: t.ID, Role: "system", ActionType: "execute_action", Content: msg})
			if runErr != nil {
				return logs, runErr
			}
		case "mark_done":
			if store.IsTerminalDone(t.Status) {
				continue
			}
			updated, err := o.ValidateTask(t.ID)
			if err != nil {
				return logs, err
			}
			*t = *updated
			logs = append(logs, "Marked task DONE")
		default:
			return logs, fmt.Errorf("unknown finalizer action type %q", act.Type)
		}
	}
	return logs, nil
}

func resolveSafeExportPath(t *store.Task, target string) (string, error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return filepath.Join(t.RepoPath, "result.md"), nil
	}
	if strings.Contains(trimmed, "..") {
		return "", fmt.Errorf("disallowed relative path traversal in export target %q", target)
	}
	var abs string
	if filepath.IsAbs(trimmed) {
		abs = filepath.Clean(trimmed)
	} else if t.RepoPath != "" {
		abs = filepath.Join(t.RepoPath, trimmed)
	} else {
		home, _ := os.UserHomeDir()
		abs = filepath.Join(home, trimmed)
	}
	home, _ := os.UserHomeDir()
	allowedRepo := t.RepoPath != "" && strings.HasPrefix(abs, filepath.Clean(t.RepoPath))
	allowedHome := home != "" && strings.HasPrefix(abs, filepath.Clean(home))
	allowedTmp := strings.HasPrefix(abs, filepath.Clean(os.TempDir()))
	if !allowedRepo && !allowedHome && !allowedTmp {
		return "", fmt.Errorf("export target %q must be inside repo, home, or temp directory", abs)
	}
	return abs, nil
}

func (o *Orchestrator) runApprovedSystemCommand(ctx context.Context, t *store.Task, rawCmd string) (string, int, error) {
	evDir := o.EvidenceDir(t.ID)
	evPath := filepath.Join(evDir, "evidence.json")
	var manifest proof.EvidenceManifest
	if raw, err := os.ReadFile(evPath); err == nil {
		_ = json.Unmarshal(raw, &manifest)
	}

	needsElevation := false
	cleaned := strings.TrimSpace(rawCmd)
	if strings.HasPrefix(cleaned, "sudo ") {
		cleaned = strings.TrimSpace(strings.TrimPrefix(cleaned, "sudo "))
		needsElevation = true
	} else if strings.HasPrefix(cleaned, "pkexec ") {
		cleaned = strings.TrimSpace(strings.TrimPrefix(cleaned, "pkexec "))
		needsElevation = true
	}
	for i := range manifest.ProposedActions {
		if strings.TrimSpace(manifest.ProposedActions[i].Command) == strings.TrimSpace(rawCmd) && manifest.ProposedActions[i].Risk == "privileged" {
			needsElevation = true
		}
	}

	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var cmd *exec.Cmd
	if needsElevation {
		// Global rule: always use pkexec (never sudo) for privileged executions.
		cmd = exec.CommandContext(cctx, "pkexec", "bash", "-lc", cleaned)
	} else {
		cmd = exec.CommandContext(cctx, "bash", "-lc", cleaned)
	}
	cmd.Dir = o.taskWorkDir(t)

	start := time.Now()
	outBytes, err := cmd.CombinedOutput()
	outStr := strings.TrimSpace(string(outBytes))
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}

	outcome := proof.CommandOutcome{
		Command:    rawCmd,
		ExitCode:   exitCode,
		DurationMS: time.Since(start).Milliseconds(),
		OutputTail: truncate(outStr, 1000),
	}
	manifest.TaskID = t.ID
	if manifest.TaskKind == "" {
		manifest.TaskKind = string(t.TaskKind)
	}
	manifest.CommandsRun = append(manifest.CommandsRun, outcome)
	for i := range manifest.ProposedActions {
		if strings.TrimSpace(manifest.ProposedActions[i].Command) == strings.TrimSpace(rawCmd) {
			if err == nil {
				manifest.ProposedActions[i].Status = "executed"
			} else {
				manifest.ProposedActions[i].Status = "failed"
			}
		}
	}
	if writeErr := proof.WriteKindEvidence(evDir, &manifest); writeErr == nil {
		b, _ := json.Marshal(manifest)
		_ = o.store.SaveEvidence(store.EvidenceRecord{
			TaskID:       t.ID,
			CommitSHA:    t.HeadSHA,
			ManifestJSON: string(b),
			Verified:     err == nil,
		})
	}
	if err != nil {
		return outStr, exitCode, fmt.Errorf("approved command exited %d: %s", exitCode, truncate(outStr, 400))
	}
	return outStr, exitCode, nil
}

func (o *Orchestrator) applyReplanDirective(ctx context.Context, t *store.Task, children []*store.Task, directive *adapters.HumanGateDirective, instruction string) ([]string, error) {
	var logs []string
	var spec adapters.TaskSpec
	_ = json.Unmarshal([]byte(t.SpecJSON), &spec)
	if len(directive.UpdatedGuidelines) > 0 {
		spec.Guidelines = directive.UpdatedGuidelines
	}
	if len(directive.UpdatedChecklist) > 0 {
		spec.Checklist = directive.UpdatedChecklist
	}
	if b, err := json.Marshal(spec); err == nil {
		t.SpecJSON = string(b)
	}

	if len(children) > 0 && len(directive.SubtaskPlan) > 0 {
		byID := make(map[string]*store.Task, len(children))
		actionsByID := make(map[string]string, len(children))
		reasonsByID := make(map[string]string, len(children))
		for _, c := range children {
			byID[c.ID] = c
			actionsByID[c.ID] = "keep"
		}
		for _, disp := range directive.SubtaskPlan {
			if disp.Action == "add" {
				added, err := o.spawnAddedSubtask(t, &spec, disp, len(children))
				if err != nil {
					return logs, err
				}
				logs = append(logs, fmt.Sprintf("Added subtask %s (%s)", added.ID, added.Title))
				continue
			}
			cid := strings.TrimSpace(disp.TaskID)
			if cid == "" || byID[cid] == nil {
				continue
			}
			actionsByID[cid] = disp.Action
			reasonsByID[cid] = disp.Reason
		}

		// Automatically cascade "revalidate" to downstream children depending on any "redo" or "revalidate" child.
		changed := true
		for changed {
			changed = false
			for _, c := range children {
				if actionsByID[c.ID] != "keep" {
					continue
				}
				for _, depID := range parseStringSlice(c.DependsOnJSON) {
					if actionsByID[depID] == "redo" || actionsByID[depID] == "revalidate" {
						actionsByID[c.ID] = "revalidate"
						if reasonsByID[c.ID] == "" {
							reasonsByID[c.ID] = fmt.Sprintf("Upstream subtask %s was updated", depID)
						}
						changed = true
						break
					}
				}
			}
		}

		for _, c := range children {
			act := actionsByID[c.ID]
			switch act {
			case "keep":
				continue
			case "cancel":
				if c.Status != store.StatusCancelled {
					c.SubStage = "cancelled"
					_ = o.store.UpdateTask(c)
					if c.Status == store.StatusDone || c.Status == store.StatusMerged {
						c.Status = store.StatusCancelled
						_ = o.store.UpdateTask(c)
						_ = o.store.AppendEvent(c.ID, "info", string(store.StatusCancelled), "Cancelled via parent replan", "{}")
					} else {
						_ = o.store.Transition(c, store.StatusCancelled, "Cancelled via parent replan")
					}
				}
				logs = append(logs, fmt.Sprintf("Cancelled subtask %s", c.ID))
			case "redo", "revalidate":
				c.FixLoops = 0
				c.LastFailureHash = ""
				c.LastError = ""
				note := instruction
				if r := strings.TrimSpace(reasonsByID[c.ID]); r != "" {
					note = r + "\n\nHuman instruction: " + instruction
				}
				c.HumanNote = note
				if c.TaskKind == store.TaskKindCoding {
					c.Status = store.StatusReady
					c.SubStage = "queued"
				} else {
					c.Status = store.StatusRunning
					c.SubStage = "running"
				}
				_ = o.store.UpdateTask(c)
				_ = o.store.AppendEvent(c.ID, "info", string(c.Status), fmt.Sprintf("Scheduled %s via Human Gate replan", act), "{}")
				logs = append(logs, fmt.Sprintf("Scheduled %s on subtask %s", act, c.ID))
			}
		}

		t.FixLoops = 0
		t.LastFailureHash = ""
		t.HumanNote = instruction
		t.SubStage = "waiting_children"
		if err := o.store.Transition(t, store.StatusRunning, "Re-running updated subtasks"); err != nil {
			return logs, err
		}
		o.Wake()
		return logs, nil
	}

	// Single-card loop back to execution.
	t.FixLoops = 0
	t.LastFailureHash = ""
	t.LastError = ""
	t.HumanNote = instruction
	next := store.StatusBuilding
	if t.TaskKind != store.TaskKindCoding && t.TaskKind != "" && t.TaskKind != store.TaskKindAuto {
		next = store.StatusRunning
		t.SubStage = "running"
	} else {
		t.SubStage = "building"
	}
	if err := o.store.Transition(t, next, "Replan loop triggered from Human Gate"); err != nil {
		return logs, err
	}
	logs = append(logs, fmt.Sprintf("Moved task %s back to %s", t.ID, next))
	o.Wake()
	return logs, nil
}

func (o *Orchestrator) spawnAddedSubtask(parent *store.Task, parentSpec *adapters.TaskSpec, disp adapters.SubtaskDisposition, existingCount int) (*store.Task, error) {
	title := strings.TrimSpace(disp.Title)
	if title == "" {
		title = "Follow-up step"
	}
	goal := strings.TrimSpace(disp.Goal)
	if goal == "" {
		goal = strings.TrimSpace(disp.Reason)
	}
	if goal == "" {
		goal = title
	}
	childAudit := parent.NeedsAudit
	if parent.TaskKind == store.TaskKindCoding {
		childAudit = true
	}
	subStage := "running"
	if parent.TaskKind == store.TaskKindCoding {
		subStage = "queued"
	}
	child, err := o.store.CreateTask(store.CreateTaskInput{
		Title:          fmt.Sprintf("[%d] %s", existingCount+1, title),
		Goal:           goal,
		RepoPath:       parent.RepoPath,
		TaskKind:       parent.TaskKind,
		ProjectType:    parent.ProjectType,
		NeedsAudit:     &childAudit,
		SubStage:       subStage,
		Priority:       50,
		BuilderAgent:   parent.BuilderAgent,
		MaxFixLoops:    parent.MaxFixLoops,
		DependsOn:      disp.DependsOn,
		ParentID:       parent.ID,
		TimeoutProfile: parent.TimeoutProfile,
	})
	if err != nil {
		return nil, err
	}
	childSpec := *parentSpec
	childSpec.Subtasks = nil
	childSpec.Summary = title + ": " + goal
	b, _ := json.Marshal(childSpec)
	child.SpecJSON = string(b)
	_ = o.store.UpdateTask(child)
	_ = o.store.Transition(child, store.StatusPlanning, "Seeded from Human Gate replan")
	if parent.TaskKind == store.TaskKindCoding {
		_ = o.store.Transition(child, store.StatusReady, "Ready for execution")
	} else {
		_ = o.store.Transition(child, store.StatusRunning, "Ready for runner execution")
	}
	return child, nil
}
