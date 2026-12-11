package orchestrator

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/danny/agent-factory/internal/adapters"
	ghclient "github.com/danny/agent-factory/internal/github"
	"github.com/danny/agent-factory/internal/proof"
	"github.com/danny/agent-factory/internal/store"
	"github.com/danny/agent-factory/internal/worktree"
)

func TestRejectRetryAbort(t *testing.T) {
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	_ = os.MkdirAll(repo, 0o755)
	_ = exec.Command("git", "-C", repo, "init", "-b", "main").Run()

	orch := New(s, Config{
		ConfigPath:    filepath.Join(tmp, "stages.yaml"),
		WorktreesRoot: filepath.Join(tmp, "wt"),
		EvidenceRoot:  filepath.Join(tmp, "ev"),
		LogsRoot:      filepath.Join(tmp, "logs"),
	})

	task, err := s.CreateTask(store.CreateTaskInput{
		Title:    "Test card",
		Goal:     "Verify transitions",
		RepoPath: repo,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := s.Transition(task, store.StatusPlanning, "plan"); err != nil {
		t.Fatal(err)
	}
	if err := s.Transition(task, store.StatusBlocked, "blocked"); err != nil {
		t.Fatal(err)
	}

	retried, err := orch.RetryTask(task.ID)
	if err != nil || retried.Status != store.StatusPlanning {
		t.Fatalf("expected PLANNING on retry with empty spec, got %v (err=%v)", retried, err)
	}

	if _, err := orch.ApproveTask(context.Background(), task.ID); err == nil {
		t.Fatalf("expected ApproveTask to reject non-HUMAN_GATE task")
	}

	aborted, err := orch.AbortTask(task.ID)
	if err != nil || aborted.Status != store.StatusCancelled {
		t.Fatalf("expected CANCELLED on abort, got %v (err=%v)", aborted, err)
	}
}

func TestReconcileOnStartResetsMissingWorktree(t *testing.T) {
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	tmp := t.TempDir()
	orch := New(s, Config{
		ConfigPath:    filepath.Join(tmp, "stages.yaml"),
		WorktreesRoot: filepath.Join(tmp, "wt"),
		EvidenceRoot:  filepath.Join(tmp, "ev"),
		LogsRoot:      filepath.Join(tmp, "logs"),
	})

	task, err := s.CreateTask(store.CreateTaskInput{Title: "Crash recovery", Goal: "Test", RepoPath: tmp})
	if err != nil {
		t.Fatal(err)
	}
	task.Status = store.StatusBuilding
	task.WorktreePath = filepath.Join(tmp, "deleted-worktree")
	if err := s.UpdateTask(task); err != nil {
		t.Fatal(err)
	}

	orch.ReconcileOnStart()
	got, err := s.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.StatusReady || got.WorktreePath != "" {
		t.Fatalf("expected READY with cleared WorktreePath after missing worktree reconciliation, got status=%s wt=%q", got.Status, got.WorktreePath)
	}
}

func TestApplyTimeoutProfile(t *testing.T) {
	to, idle := applyTimeoutProfile("standard", "45m", "8m")
	if to != "45m" || idle != "8m" {
		t.Fatalf("unexpected standard profile: %s / %s", to, idle)
	}
	to, idle = applyTimeoutProfile("extended", "45m", "8m")
	if to != "1h30m0s" || idle != "16m0s" {
		t.Fatalf("unexpected extended profile: %s / %s", to, idle)
	}
	to, idle = applyTimeoutProfile("unlimited", "45m", "8m")
	if to != "none" || idle != "none" {
		t.Fatalf("unexpected unlimited profile: %s / %s", to, idle)
	}
}

func TestClaimLinkedIssueIdempotent(t *testing.T) {
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	tmp := t.TempDir()
	var commentCount int
	var lastIssueArg, lastBody string
	mockGH := ghclient.NewWithExec(func(ctx context.Context, dir, name string, args ...string) (string, error) {
		if name == "gh" && len(args) >= 3 && args[0] == "issue" && args[1] == "comment" {
			commentCount++
			lastIssueArg = args[2]
			lastBody = args[len(args)-1]
		}
		return "ok", nil
	})

	orch := New(s, Config{
		ConfigPath:    filepath.Join(tmp, "stages.yaml"),
		WorktreesRoot: filepath.Join(tmp, "wt"),
		EvidenceRoot:  filepath.Join(tmp, "ev"),
		LogsRoot:      filepath.Join(tmp, "logs"),
		GitHubClient:  mockGH,
	})

	task, err := s.CreateTask(store.CreateTaskInput{
		Title:    "Fix login bug",
		Goal:     "Resolve #42",
		RepoPath: tmp,
		IssueRef: "#42",
	})
	if err != nil {
		t.Fatal(err)
	}

	orch.claimLinkedIssue(context.Background(), task)
	if !task.IssueClaimed || commentCount != 1 {
		t.Fatalf("expected issue claimed once, got claimed=%v count=%d", task.IssueClaimed, commentCount)
	}
	if lastIssueArg != "42" || !strings.Contains(lastBody, "Claiming Issue") {
		t.Fatalf("unexpected claim call: arg=%q body=%q", lastIssueArg, lastBody)
	}

	// Second call must be a no-op.
	orch.claimLinkedIssue(context.Background(), task)
	if commentCount != 1 {
		t.Fatalf("expected idempotent claim, got count=%d", commentCount)
	}
}

func TestApproveTaskStructuredPRAndComments(t *testing.T) {
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	tmp := t.TempDir()
	bareRepo := filepath.Join(tmp, "origin.git")
	if out, err := exec.Command("git", "init", "--bare", "-b", "main", bareRepo).CombinedOutput(); err != nil {
		t.Fatalf("init bare repo: %v (%s)", err, string(out))
	}
	repo := filepath.Join(tmp, "repo")
	if out, err := exec.Command("git", "clone", bareRepo, repo).CombinedOutput(); err != nil {
		t.Fatalf("clone bare repo: %v (%s)", err, string(out))
	}
	runGitCmd(t, repo, "config", "user.email", "test@example.com")
	runGitCmd(t, repo, "config", "user.name", "Test User")
	runGitCmd(t, repo, "checkout", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo, "add", "-A")
	runGitCmd(t, repo, "commit", "-m", "init")
	runGitCmd(t, repo, "push", "-u", "origin", "main")

	var prCreateBody, prCommentBody, issueCommentBody string
	mockGH := ghclient.NewWithExec(func(ctx context.Context, dir, name string, args ...string) (string, error) {
		if name == "gh" && len(args) >= 2 {
			switch args[0] + " " + args[1] {
			case "pr create":
				for i := 0; i < len(args)-1; i++ {
					if args[i] == "--body" {
						prCreateBody = args[i+1]
					}
				}
				return "https://github.com/acme/demo/pull/15\n", nil
			case "pr comment":
				for i := 0; i < len(args)-1; i++ {
					if args[i] == "--body" {
						prCommentBody = args[i+1]
					}
				}
				return "ok", nil
			case "issue comment":
				for i := 0; i < len(args)-1; i++ {
					if args[i] == "--body" {
						issueCommentBody = args[i+1]
					}
				}
				return "ok", nil
			}
		}
		return "", nil
	})

	orch := New(s, Config{
		ConfigPath:    filepath.Join(tmp, "stages.yaml"),
		WorktreesRoot: filepath.Join(tmp, "wt"),
		EvidenceRoot:  filepath.Join(tmp, "ev"),
		LogsRoot:      filepath.Join(tmp, "logs"),
		GitHubClient:  mockGH,
	})

	// Disable gist upload in test config so mock doesn't need git clone of gist.
	cfgYAML := "github:\n  upload_evidence_gist: false\n"
	if err := os.WriteFile(filepath.Join(tmp, "stages.yaml"), []byte(cfgYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	task, err := s.CreateTask(store.CreateTaskInput{
		Title:    "Add dark mode",
		Goal:     "Implement persistent dark mode",
		RepoPath: repo,
		IssueRef: "#42",
	})
	if err != nil {
		t.Fatal(err)
	}

	branch, wtPath, base, err := worktree.Create(repo, filepath.Join(tmp, "wt"), task.ID, task.Title)
	if err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, wtPath, "config", "user.email", "test@example.com")
	runGitCmd(t, wtPath, "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(wtPath, "theme.txt"), []byte("dark\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	headSHA, _, err := worktree.CommitAll(wtPath, "feat: add dark mode")
	if err != nil {
		t.Fatal(err)
	}

	specBytes, _ := json.Marshal(adapters.TaskSpec{
		Summary:            "Add dark mode toggle",
		AcceptanceCriteria: []string{"Toggle switches theme cleanly"},
	})
	task.BranchName = branch
	task.WorktreePath = wtPath
	task.BaseBranch = base
	task.HeadSHA = headSHA
	task.SpecJSON = string(specBytes)
	task.Status = store.StatusHumanGate
	if err := s.UpdateTask(task); err != nil {
		t.Fatal(err)
	}

	evDir := orch.EvidenceDir(task.ID)
	_ = saveCachedBuildReport(evDir, headSHA, adapters.BuildReport{
		CommitMessage: "feat: add dark mode",
		ChangedFiles:  []string{"theme.txt"},
		Summary:       "Added theme.txt dark mode configuration.",
	})
	_ = saveCachedStaticAudit(evDir, headSHA, adapters.AuditVerdict{
		Verdict:    "APPROVED",
		Summary:    "No issues found.",
		Confidence: 0.98,
	})

	manifest := proof.EvidenceManifest{
		TaskID:      task.ID,
		CommitSHA:   headSHA,
		ProjectType: "cli",
		Checks:      []string{"go test ./..."},
		Summary:     "Verified theme.txt presence.",
		VerifySummary: "All 1 verify command(s) passed",
		TerminalOutputs: []proof.CommandOutcome{
			{Command: "go test ./...", ExitCode: 0, DurationMS: 120, OutputTail: "PASS"},
		},
	}
	manifestBytes, _ := json.Marshal(manifest)
	if err := s.SaveEvidence(store.EvidenceRecord{
		TaskID:       task.ID,
		CommitSHA:    headSHA,
		ManifestJSON: string(manifestBytes),
		Verified:     true,
	}); err != nil {
		t.Fatal(err)
	}

	merged, err := orch.ApproveTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("ApproveTask failed: %v", err)
	}
	if merged.Status != store.StatusMerged || merged.PRURL != "https://github.com/acme/demo/pull/15" {
		t.Fatalf("unexpected merged task: %+v", merged)
	}
	if !strings.Contains(prCreateBody, "Closes #42") || !strings.Contains(prCreateBody, "Added theme.txt dark mode configuration.") || !strings.Contains(prCreateBody, "- [x] Toggle switches theme cleanly") {
		t.Fatalf("unexpected PR body:\n%s", prCreateBody)
	}
	if !strings.Contains(prCommentBody, "Verification & Evidence Report") || !strings.Contains(prCommentBody, "Verified theme.txt presence.") {
		t.Fatalf("unexpected PR evidence comment:\n%s", prCommentBody)
	}
	if !strings.Contains(issueCommentBody, "Pull Request Ready") || !strings.Contains(issueCommentBody, "https://github.com/acme/demo/pull/15") {
		t.Fatalf("unexpected issue completion comment:\n%s", issueCommentBody)
	}
}

func runGitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
	}
}

func TestDeleteFinishedTaskOnly(t *testing.T) {
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	tmp := t.TempDir()
	orch := New(s, Config{
		ConfigPath:    filepath.Join(tmp, "stages.yaml"),
		WorktreesRoot: filepath.Join(tmp, "wt"),
		EvidenceRoot:  filepath.Join(tmp, "ev"),
		LogsRoot:      filepath.Join(tmp, "logs"),
	})

	activeTask, err := s.CreateTask(store.CreateTaskInput{Title: "Active", Goal: "Not done", RepoPath: tmp})
	if err != nil {
		t.Fatal(err)
	}
	if err := orch.DeleteTask(activeTask.ID); err == nil {
		t.Fatalf("expected DeleteTask to reject non-finished INTAKE task")
	}

	mergedTask, err := s.CreateTask(store.CreateTaskInput{Title: "Done", Goal: "Merged", RepoPath: tmp})
	if err != nil {
		t.Fatal(err)
	}
	mergedTask.Status = store.StatusMerged
	if err := s.UpdateTask(mergedTask); err != nil {
		t.Fatal(err)
	}
	evDir := orch.EvidenceDir(mergedTask.ID)
	if err := os.MkdirAll(evDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evDir, "evidence.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := orch.DeleteTask(mergedTask.ID); err != nil {
		t.Fatalf("expected DeleteTask to succeed on MERGED task: %v", err)
	}
	if _, err := os.Stat(evDir); !os.IsNotExist(err) {
		t.Fatalf("expected evidence dir %s to be removed", evDir)
	}
	if _, err := s.GetTask(mergedTask.ID); err == nil {
		t.Fatalf("expected deleted task to be absent from store")
	}

	cancelledTask, err := s.CreateTask(store.CreateTaskInput{Title: "Aborted", Goal: "Cancelled", RepoPath: tmp})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := orch.AbortTask(cancelledTask.ID); err != nil {
		t.Fatal(err)
	}
	if err := orch.DeleteTask(cancelledTask.ID); err != nil {
		t.Fatalf("expected DeleteTask to succeed on CANCELLED task: %v", err)
	}
}

func TestUniversalQuickSystemOpsAndSharedWorktree(t *testing.T) {
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	tmp := t.TempDir()
	// Deterministic local bash responder for planning/running/instruct tests.
	scriptPath := filepath.Join(tmp, "mock-agent.sh")
	script := `#!/usr/bin/env bash
set -euo pipefail
PROMPT="${2:-}"
if echo "$PROMPT" | grep -q "HumanGateDirective"; then
  echo '{"mode":"execute_action","reply_markdown":"Running your approved check now.","actions":[{"type":"run_approved_cmd","command":"echo approved-ok"}]}'
elif echo "$PROMPT" | grep -q "RunnerReport"; then
  if echo "$PROMPT" | grep -q "system_ops"; then
    echo '{"summary":"Found issue","result_markdown":"Service check diagnosed.","commands_run":[{"command":"uname -s","exit_code":0,"output_excerpt":"Linux"}],"proposed_actions":[{"id":"act-1","command":"echo restart-service","rationale":"Needs confirmation","risk":"destructive","rollback":"echo undo"}]}'
  else
    echo '{"summary":"Weather in Paris","result_markdown":"Paris: 15C, mostly sunny.","sources":["local-weather"]}'
  fi
else
  echo '{"summary":"Quick weather lookup","task_kind":"quick","needs_audit":false,"repo_path":"","guidelines":["Be concise"],"checklist":[],"project_type":"","acceptance_criteria":["Returns weather"],"owned_files":[],"verify_commands":[],"dev_command":"","dev_ready_url":"","e2e_instructions":""}'
fi
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	cfgYAML := `vendors:
  agy:
    bin: ` + scriptPath + `
    default_model: mock-model
    schema_mode: prompt
    args: ["-p", "{PROMPT}"]
  grok:
    bin: ` + scriptPath + `
    default_model: mock-model
    schema_mode: prompt
    args: ["-p", "{PROMPT}"]
stages:
  planning:
    primary: { vendor: agy, model: mock-model, max_turns: 4, timeout: 10s, idle_timeout: 5s }
    fallback: { vendor: grok, model: mock-model, max_turns: 4, timeout: 10s, idle_timeout: 5s }
  building:
    primary: { vendor: agy, model: mock-model, max_turns: 4, timeout: 10s, idle_timeout: 5s }
    fallback: { vendor: grok, model: mock-model, max_turns: 4, timeout: 10s, idle_timeout: 5s }
`
	cfgPath := filepath.Join(tmp, "stages.yaml")
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	orch := New(s, Config{
		ConfigPath:    cfgPath,
		WorktreesRoot: filepath.Join(tmp, "wt"),
		EvidenceRoot:  filepath.Join(tmp, "ev"),
		LogsRoot:      filepath.Join(tmp, "logs"),
	})

	// 1. Quick repo-less task: INTAKE -> PLANNING -> RUNNING -> HUMAN_GATE (skips audit) -> DONE via ValidateTask
	quickTask, err := s.CreateTask(store.CreateTaskInput{Goal: "What is the weather in Paris?"})
	if err != nil {
		t.Fatal(err)
	}
	orch.advanceTask(context.Background(), quickTask) // INTAKE -> PLANNING
	qt, _ := s.GetTask(quickTask.ID)
	if qt.TaskKind != store.TaskKindQuick || qt.NeedsAudit || qt.Status != store.StatusRunning {
		t.Fatalf("expected quick/no-audit/RUNNING after planning, got kind=%s audit=%v status=%s err=%s", qt.TaskKind, qt.NeedsAudit, qt.Status, qt.LastError)
	}
	orch.advanceTask(context.Background(), qt) // RUNNING -> HUMAN_GATE
	qt, _ = s.GetTask(quickTask.ID)
	if qt.Status != store.StatusHumanGate || !strings.Contains(qt.ResultMarkdown, "15C") {
		t.Fatalf("expected HUMAN_GATE with weather result, got status=%s result=%q err=%s", qt.Status, qt.ResultMarkdown, qt.LastError)
	}
	doneTask, err := orch.ValidateTask(qt.ID)
	if err != nil || doneTask.Status != store.StatusDone {
		t.Fatalf("expected ValidateTask -> DONE, got %+v err=%v", doneTask, err)
	}

	// 2. system_ops task with gated proposed_actions -> InstructTask executes approved command
	sysTask, err := s.CreateTask(store.CreateTaskInput{
		Goal:     "Troubleshoot docker service",
		TaskKind: store.TaskKindSystemOps,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Transition(sysTask, store.StatusPlanning, "plan")
	_ = s.Transition(sysTask, store.StatusRunning, "run")
	orch.advanceTask(context.Background(), sysTask)
	st, _ := s.GetTask(sysTask.ID)
	if st.Status != store.StatusHumanGate || st.SubStage != "awaiting_approval" {
		t.Fatalf("expected system_ops awaiting_approval at HUMAN_GATE, got %s (%s) err=%s", st.Status, st.SubStage, st.LastError)
	}
	res, err := orch.InstructTask(context.Background(), st.ID, "Please run the approved command")
	if err != nil {
		t.Fatalf("InstructTask failed: %v", err)
	}
	if len(res.ActionLogs) == 0 || !strings.Contains(res.ActionLogs[0], "approved-ok") {
		t.Fatalf("expected approved-ok command log, got %+v", res.ActionLogs)
	}
	if len(res.Messages) < 3 {
		t.Fatalf("expected threaded conversation messages recorded, got %d", len(res.Messages))
	}

	// 3. Option A shared parent worktree safety: aborting child must NOT remove parent's worktree
	repo := filepath.Join(tmp, "repo")
	_ = os.MkdirAll(repo, 0o755)
	runGitCmd(t, repo, "init", "-b", "main")
	runGitCmd(t, repo, "config", "user.email", "test@example.com")
	runGitCmd(t, repo, "config", "user.name", "Test User")
	_ = os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a\n"), 0o644)
	runGitCmd(t, repo, "add", "-A")
	runGitCmd(t, repo, "commit", "-m", "init")

	parentCode, _ := s.CreateTask(store.CreateTaskInput{Title: "Parent code", Goal: "Code", RepoPath: repo, TaskKind: store.TaskKindCoding})
	childCode, _ := s.CreateTask(store.CreateTaskInput{Title: "Child code", Goal: "Step 1", RepoPath: repo, TaskKind: store.TaskKindCoding, ParentID: parentCode.ID})
	if err := orch.ensureWorktree(childCode); err != nil {
		t.Fatalf("ensureWorktree on child failed: %v", err)
	}
	reloadedParent, _ := s.GetTask(parentCode.ID)
	if reloadedParent.WorktreePath == "" || childCode.WorktreePath != reloadedParent.WorktreePath {
		t.Fatalf("expected child to share parent worktree, got child=%q parent=%q", childCode.WorktreePath, reloadedParent.WorktreePath)
	}
	if _, err := orch.AbortTask(childCode.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(reloadedParent.WorktreePath); err != nil {
		t.Fatalf("expected parent worktree to remain intact after child abort: %v", err)
	}
}
