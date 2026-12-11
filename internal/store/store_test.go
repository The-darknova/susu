package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestStoreLifecycleAndTransitions(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	defer s.Close()

	task, err := s.CreateTask(CreateTaskInput{
		Title:        "Add dark mode",
		Goal:         "Implement dark mode toggle",
		RepoPath:     "/tmp/demo",
		ProjectType:  ProjectWeb,
		Priority:     4,
		BuilderAgent: AgentAgy,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if task.Status != StatusIntake {
		t.Fatalf("expected INTAKE, got %s", task.Status)
	}
	if task.AuditorAgent != AgentGrok {
		t.Fatalf("expected opposite auditor grok, got %s", task.AuditorAgent)
	}

	if err := s.Transition(task, StatusHumanGate, "skip ahead"); err == nil {
		t.Fatalf("expected invalid transition INTAKE -> HUMAN_GATE to fail")
	}

	if err := s.Transition(task, StatusPlanning, "start planning"); err != nil {
		t.Fatalf("transition to planning: %v", err)
	}
	if err := s.Transition(task, StatusReady, "planned"); err != nil {
		t.Fatalf("transition to ready: %v", err)
	}

	got, err := s.GetTask(task.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if got.Status != StatusReady {
		t.Fatalf("expected READY, got %s", got.Status)
	}

	if err := s.SetPaused(true); err != nil {
		t.Fatalf("set paused: %v", err)
	}
	paused, err := s.IsPaused()
	if err != nil || !paused {
		t.Fatalf("expected paused=true, got %v (err=%v)", paused, err)
	}
}

func TestDependenciesMetGating(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	parent, err := s.CreateTask(CreateTaskInput{Title: "Parent", Goal: "Base task", RepoPath: "/tmp/demo"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := s.CreateTask(CreateTaskInput{
		Title:     "Child",
		Goal:      "Depends on parent",
		RepoPath:  "/tmp/demo",
		DependsOn: []string{parent.ID},
	})
	if err != nil {
		t.Fatal(err)
	}

	ok, waiting := s.AreDependenciesMet(child)
	if ok || waiting != parent.ID {
		t.Fatalf("expected child to wait for %s, got ok=%v waiting=%s", parent.ID, ok, waiting)
	}

	parent.Status = StatusMerged
	if err := s.UpdateTask(parent); err != nil {
		t.Fatal(err)
	}
	ok, _ = s.AreDependenciesMet(child)
	if !ok {
		t.Fatalf("expected dependencies met once parent is MERGED")
	}
}

func TestRecordAndListRunsWithTokens(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	task, err := s.CreateTask(CreateTaskInput{Title: "Tokens", Goal: "Track tokens", RepoPath: "/tmp/demo"})
	if err != nil {
		t.Fatal(err)
	}
	err = s.RecordRun(TaskRun{
		TaskID:          task.ID,
		Stage:           "BUILDING",
		Agent:           "agy",
		Model:           "gemini-4-neon-medium",
		ExitCode:        0,
		DurationMS:      12500,
		InputTokens:     42000,
		OutputTokens:    3500,
		CacheReadTokens: 180000,
		TotalTokens:     45500,
		Summary:         "built ok",
	})
	if err != nil {
		t.Fatalf("record run: %v", err)
	}

	runs, err := s.ListRuns(task.ID)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("expected 1 run, got %d", len(runs))
	}
	r := runs[0]
	if r.InputTokens != 42000 || r.OutputTokens != 3500 || r.CacheReadTokens != 180000 || r.TotalTokens != 45500 {
		t.Fatalf("unexpected token counts: %+v", r)
	}
}

func TestIssueFieldsRoundTripAndMigration(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	legacyDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacyDB.Exec(`
		CREATE TABLE tasks (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			goal TEXT NOT NULL,
			repo_path TEXT NOT NULL,
			project_type TEXT NOT NULL DEFAULT 'auto',
			status TEXT NOT NULL DEFAULT 'INTAKE',
			priority INTEGER NOT NULL DEFAULT 3,
			branch_name TEXT NOT NULL DEFAULT '',
			worktree_path TEXT NOT NULL DEFAULT '',
			base_branch TEXT NOT NULL DEFAULT '',
			head_sha TEXT NOT NULL DEFAULT '',
			builder_agent TEXT NOT NULL DEFAULT 'agy',
			auditor_agent TEXT NOT NULL DEFAULT 'grok',
			spec_json TEXT NOT NULL DEFAULT '{}',
			owned_files_json TEXT NOT NULL DEFAULT '[]',
			fix_loops INTEGER NOT NULL DEFAULT 0,
			max_fix_loops INTEGER NOT NULL DEFAULT 2,
			last_failure_hash TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			pr_url TEXT NOT NULL DEFAULT '',
			human_note TEXT NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		);
	`)
	if err != nil {
		t.Fatal(err)
	}
	_ = legacyDB.Close()

	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open migrated store: %v", err)
	}
	defer s.Close()

	task, err := s.CreateTask(CreateTaskInput{
		Title:        "Issue linked",
		Goal:         "Fix bug",
		RepoPath:     "/tmp/demo",
		IssueRef:     "#42",
		IssueClaimed: false,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if task.IssueRef != "#42" || task.IssueClaimed {
		t.Fatalf("unexpected initial issue fields: %+v", task)
	}

	task.IssueClaimed = true
	if err := s.UpdateTask(task); err != nil {
		t.Fatalf("update task: %v", err)
	}
	got, err := s.GetTask(task.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if got.IssueRef != "#42" || !got.IssueClaimed {
		t.Fatalf("expected persisted issue fields, got ref=%q claimed=%v", got.IssueRef, got.IssueClaimed)
	}
}

func TestDeleteTask(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	task, err := s.CreateTask(CreateTaskInput{Title: "Removable", Goal: "Done task", RepoPath: "/tmp/demo"})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.RecordRun(TaskRun{TaskID: task.ID, Stage: "BUILDING", Agent: "agy", Model: "m", ExitCode: 0, DurationMS: 10})
	_ = s.SaveEvidence(EvidenceRecord{TaskID: task.ID, CommitSHA: "abc", ManifestJSON: "{}", Verified: true})

	if err := s.DeleteTask(task.ID); err != nil {
		t.Fatalf("DeleteTask error: %v", err)
	}
	if _, err := s.GetTask(task.ID); err == nil {
		t.Fatalf("expected GetTask after DeleteTask to fail")
	}
	if err := s.DeleteTask(task.ID); err == nil {
		t.Fatalf("expected second DeleteTask to fail with not found")
	}
}

func TestUniversalTaskKindsMessagesAndMigration(t *testing.T) {
	// Simulate an existing v1 SQLite database before task_kind/sub_stage/needs_audit/result_markdown/task_messages existed.
	dbPath := filepath.Join(t.TempDir(), "v1.db")
	legacyDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacyDB.Exec(`
		CREATE TABLE tasks (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			goal TEXT NOT NULL,
			repo_path TEXT NOT NULL,
			project_type TEXT NOT NULL DEFAULT 'auto',
			status TEXT NOT NULL DEFAULT 'INTAKE',
			priority INTEGER NOT NULL DEFAULT 3,
			branch_name TEXT NOT NULL DEFAULT '',
			worktree_path TEXT NOT NULL DEFAULT '',
			base_branch TEXT NOT NULL DEFAULT '',
			head_sha TEXT NOT NULL DEFAULT '',
			builder_agent TEXT NOT NULL DEFAULT 'agy',
			auditor_agent TEXT NOT NULL DEFAULT 'grok',
			spec_json TEXT NOT NULL DEFAULT '{}',
			owned_files_json TEXT NOT NULL DEFAULT '[]',
			depends_on_json TEXT NOT NULL DEFAULT '[]',
			parent_id TEXT NOT NULL DEFAULT '',
			timeout_profile TEXT NOT NULL DEFAULT 'standard',
			fix_loops INTEGER NOT NULL DEFAULT 0,
			max_fix_loops INTEGER NOT NULL DEFAULT 2,
			last_failure_hash TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			pr_url TEXT NOT NULL DEFAULT '',
			human_note TEXT NOT NULL DEFAULT '',
			issue_ref TEXT NOT NULL DEFAULT '',
			issue_claimed INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		);
		INSERT INTO tasks (id, title, goal, repo_path, status, created_at, updated_at)
		VALUES ('t-old1', 'Old coding task', 'Fix bug', '/tmp/legacy-repo', 'HUMAN_GATE', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP);
	`)
	if err != nil {
		t.Fatal(err)
	}
	_ = legacyDB.Close()

	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open migrated v1 db: %v", err)
	}
	defer s.Close()

	migrated, err := s.GetTask("t-old1")
	if err != nil {
		t.Fatalf("get migrated task: %v", err)
	}
	if migrated.TaskKind != TaskKindCoding {
		t.Fatalf("expected legacy repo task to backfill task_kind=coding, got %s", migrated.TaskKind)
	}

	// Create a repo-less quick task
	quick, err := s.CreateTask(CreateTaskInput{
		Goal:     "What is the weather in Paris?",
		TaskKind: TaskKindQuick,
	})
	if err != nil {
		t.Fatalf("create repo-less quick task: %v", err)
	}
	if quick.RepoPath != "" || quick.TaskKind != TaskKindQuick || quick.NeedsAudit {
		t.Fatalf("unexpected quick task defaults: %+v", quick)
	}

	// Parent + child query and DONE dependency satisfaction
	parent, err := s.CreateTask(CreateTaskInput{Title: "Parent", Goal: "Group"})
	if err != nil {
		t.Fatal(err)
	}
	child1, err := s.CreateTask(CreateTaskInput{Title: "Child 1", Goal: "First", ParentID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	child2, err := s.CreateTask(CreateTaskInput{Title: "Child 2", Goal: "Second", ParentID: parent.ID, DependsOn: []string{child1.ID}})
	if err != nil {
		t.Fatal(err)
	}

	children, err := s.ListChildTasks(parent.ID)
	if err != nil || len(children) != 2 {
		t.Fatalf("expected 2 children, got %d (err=%v)", len(children), err)
	}
	topLevel, err := s.ListTopLevelTasks()
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range topLevel {
		if tl.ParentID != "" {
			t.Fatalf("ListTopLevelTasks returned child %s", tl.ID)
		}
	}

	if ok, wait := s.AreDependenciesMet(child2); ok || wait != child1.ID {
		t.Fatalf("expected child2 waiting on child1, got ok=%v wait=%q", ok, wait)
	}
	child1.Status = StatusDone
	if err := s.UpdateTask(child1); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.AreDependenciesMet(child2); !ok {
		t.Fatalf("expected DONE dependency to satisfy child2")
	}

	// Task messages round-trip
	if _, err := s.AddTaskMessage(TaskMessage{TaskID: parent.ID, Role: "human", ActionType: "instruct", Content: "Looks good, wrap up"}); err != nil {
		t.Fatalf("add human message: %v", err)
	}
	if _, err := s.AddTaskMessage(TaskMessage{TaskID: parent.ID, Role: "planner", ActionType: "reply", Content: "Done!"}); err != nil {
		t.Fatalf("add planner message: %v", err)
	}
	msgs, err := s.ListTaskMessages(parent.ID)
	if err != nil || len(msgs) != 2 || msgs[0].Role != "human" || msgs[1].Role != "planner" {
		t.Fatalf("unexpected task messages: %+v (err=%v)", msgs, err)
	}
}
