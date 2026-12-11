package orchestrator

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/danny/agent-factory/internal/adapters"
	"github.com/danny/agent-factory/internal/store"
)

func TestTopoSortSubtasks(t *testing.T) {
	// Diamond DAG declared out of order: step-3 depends on step-1 & step-2, step-2 depends on step-1.
	in := []adapters.PlannedSubtask{
		{Key: "step-3", Title: "Wire UI", Goal: "Connect UI", DependsOn: []string{"step-1", "step-2"}},
		{Key: "step-2", Title: "Add API", Goal: "Expose endpoint", DependsOn: []string{"step-1"}},
		{Key: "step-1", Title: "Add Schema", Goal: "Create DB table", DependsOn: []string{}},
	}
	got, err := TopoSortSubtasks(in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 3 || got[0].Key != "step-1" || got[1].Key != "step-2" || got[2].Key != "step-3" {
		t.Fatalf("unexpected topological order: %+v", got)
	}

	// Cycle rejection
	cycle := []adapters.PlannedSubtask{
		{Key: "a", Title: "A", Goal: "A", DependsOn: []string{"b"}},
		{Key: "b", Title: "B", Goal: "B", DependsOn: []string{"a"}},
	}
	if _, err := TopoSortSubtasks(cycle); err == nil {
		t.Fatalf("expected cycle error, got nil")
	}

	// Unknown dependency rejection
	unknown := []adapters.PlannedSubtask{
		{Key: "a", Title: "A", Goal: "A", DependsOn: []string{"missing"}},
		{Key: "b", Title: "B", Goal: "B", DependsOn: []string{}},
	}
	if _, err := TopoSortSubtasks(unknown); err == nil {
		t.Fatalf("expected unknown dependency error, got nil")
	}

	// > 6 cap rejection
	tooMany := make([]adapters.PlannedSubtask, 7)
	for i := range tooMany {
		tooMany[i] = adapters.PlannedSubtask{Key: string(rune('a' + i)), Title: "T", Goal: "G"}
	}
	if _, err := TopoSortSubtasks(tooMany); err == nil {
		t.Fatalf("expected >6 cap error, got nil")
	}
}

func TestSpawnDecomposedSubtasks(t *testing.T) {
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	tmp := t.TempDir()
	orch := New(s, Config{
		ConfigPath:    tmp + "/stages.yaml",
		WorktreesRoot: tmp + "/wt",
		EvidenceRoot:  tmp + "/ev",
		LogsRoot:      tmp + "/logs",
	})

	parent, err := s.CreateTask(store.CreateTaskInput{
		Title:    "Big epic",
		Goal:     "Build backend + frontend",
		RepoPath: tmp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Transition(parent, store.StatusPlanning, "planning"); err != nil {
		t.Fatal(err)
	}

	spec := adapters.TaskSpec{
		Summary:     "Split into backend then frontend",
		ProjectType: "web",
		Subtasks: []adapters.PlannedSubtask{
			{Key: "ui", Title: "Frontend", Goal: "Render board", DependsOn: []string{"api"}},
			{Key: "api", Title: "Backend", Goal: "Add API route", DependsOn: []string{}},
		},
	}
	if ok := orch.spawnDecomposedSubtasks(context.Background(), parent, &spec); !ok {
		t.Fatalf("expected spawnDecomposedSubtasks to succeed")
	}

	reloadedParent, err := s.GetTask(parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedParent.Status != store.StatusRunning || reloadedParent.SubStage != "waiting_children" {
		t.Fatalf("expected parent to be RUNNING (waiting_children), got %s (%s)", reloadedParent.Status, reloadedParent.SubStage)
	}

	var savedSpec adapters.TaskSpec
	if err := json.Unmarshal([]byte(reloadedParent.SpecJSON), &savedSpec); err != nil {
		t.Fatal(err)
	}
	if len(savedSpec.Subtasks) != 2 || savedSpec.Subtasks[0].Key != "api" || savedSpec.Subtasks[1].Key != "ui" {
		t.Fatalf("unexpected saved subtasks: %+v", savedSpec.Subtasks)
	}

	apiTask, err := s.GetTask(savedSpec.Subtasks[0].TaskID)
	if err != nil {
		t.Fatal(err)
	}
	uiTask, err := s.GetTask(savedSpec.Subtasks[1].TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if apiTask.ParentID != parent.ID || uiTask.ParentID != parent.ID {
		t.Fatalf("expected parent_id %s on children, got api=%q ui=%q", parent.ID, apiTask.ParentID, uiTask.ParentID)
	}
	if apiTask.Priority <= uiTask.Priority {
		t.Fatalf("expected upstream task priority > downstream (%d vs %d)", apiTask.Priority, uiTask.Priority)
	}
	if ok, _ := s.AreDependenciesMet(apiTask); !ok {
		t.Fatalf("expected apiTask dependencies to be met")
	}
	if ok, waitID := s.AreDependenciesMet(uiTask); ok || waitID != apiTask.ID {
		t.Fatalf("expected uiTask to wait on %s, got ok=%v waitID=%q", apiTask.ID, ok, waitID)
	}
}

func TestSpawnDecomposedSubtasksMultiIssue(t *testing.T) {
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	tmp := t.TempDir()
	orch := New(s, Config{
		ConfigPath:    tmp + "/stages.yaml",
		WorktreesRoot: tmp + "/wt",
		EvidenceRoot:  tmp + "/ev",
		LogsRoot:      tmp + "/logs",
	})

	parent, err := s.CreateTask(store.CreateTaskInput{
		Title:    "Fix issues #1 and #2",
		Goal:     "Claim and fix https://github.com/acme/demo/issues/1 and https://github.com/acme/demo/issues/2",
		RepoPath: tmp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Transition(parent, store.StatusPlanning, "planning"); err != nil {
		t.Fatal(err)
	}

	spec := adapters.TaskSpec{
		Summary:     "Split multi-issue request into one PR per issue",
		ProjectType: "web",
		Subtasks: []adapters.PlannedSubtask{
			{
				Key:       "issue-1",
				Title:     "Fix timeline parity",
				Goal:      "Fix https://github.com/acme/demo/issues/1",
				DependsOn: []string{},
				IssueRef:  "https://github.com/acme/demo/issues/1",
			},
			{
				Key:       "issue-2",
				Title:     "Fix terminal expand button",
				Goal:      "Fix https://github.com/acme/demo/issues/2",
				DependsOn: []string{},
				IssueRef:  "https://github.com/acme/demo/issues/2",
			},
		},
	}

	if ok := orch.spawnDecomposedSubtasks(context.Background(), parent, &spec); !ok {
		t.Fatalf("expected spawnDecomposedSubtasks to succeed")
	}

	c1, err := s.GetTask(spec.Subtasks[0].TaskID)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := s.GetTask(spec.Subtasks[1].TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if c1.IssueRef != "https://github.com/acme/demo/issues/1" || c1.IssueClaimed {
		t.Fatalf("expected child 1 to own issue #1 unclaimed, got ref=%q claimed=%v", c1.IssueRef, c1.IssueClaimed)
	}
	if c2.IssueRef != "https://github.com/acme/demo/issues/2" || c2.IssueClaimed {
		t.Fatalf("expected child 2 to own issue #2 unclaimed, got ref=%q claimed=%v", c2.IssueRef, c2.IssueClaimed)
	}
}

func TestReconcileParentGroupNonCodingAndCascadeRedo(t *testing.T) {
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	tmp := t.TempDir()
	orch := New(s, Config{
		ConfigPath:    tmp + "/stages.yaml",
		WorktreesRoot: tmp + "/wt",
		EvidenceRoot:  tmp + "/ev",
		LogsRoot:      tmp + "/logs",
	})

	parent, err := s.CreateTask(store.CreateTaskInput{
		Title:    "Research & summarize stack",
		Goal:     "Compare Go vs Rust for CLI tools",
		TaskKind: store.TaskKindResearch,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Transition(parent, store.StatusPlanning, "planning")
	noAudit := false
	spec := adapters.TaskSpec{
		Summary:    "Two-step research",
		TaskKind:   "research",
		NeedsAudit: false,
		Subtasks: []adapters.PlannedSubtask{
			{Key: "s1", Title: "Gather metrics", Goal: "Benchmark startup", DependsOn: []string{}, NeedsAudit: &noAudit},
			{Key: "s2", Title: "Write matrix", Goal: "Summarize trade-offs", DependsOn: []string{"s1"}, NeedsAudit: &noAudit},
		},
	}
	parent.NeedsAudit = false
	_ = s.UpdateTask(parent)
	if !orch.spawnDecomposedSubtasks(context.Background(), parent, &spec) {
		t.Fatalf("expected spawnDecomposedSubtasks to succeed")
	}

	children, err := s.ListChildTasks(parent.ID)
	if err != nil || len(children) != 2 {
		t.Fatalf("expected 2 children, got %d (%v)", len(children), err)
	}
	c1, c2 := children[0], children[1]
	c1.ResultMarkdown = "Go starts in 2ms."
	c1.Status = store.StatusDone
	_ = s.UpdateTask(c1)

	// Not all children done yet -> parent stays RUNNING
	orch.reconcileParentGroup(context.Background(), parent)
	pCheck, _ := s.GetTask(parent.ID)
	if pCheck.Status != store.StatusRunning {
		t.Fatalf("expected parent to remain RUNNING while c2 incomplete, got %s", pCheck.Status)
	}

	c2.ResultMarkdown = "Go wins on binary simplicity."
	c2.Status = store.StatusDone
	_ = s.UpdateTask(c2)

	// Both done -> parent aggregates into HUMAN_GATE
	orch.reconcileParentGroup(context.Background(), parent)
	pGate, _ := s.GetTask(parent.ID)
	if pGate.Status != store.StatusHumanGate {
		t.Fatalf("expected parent in HUMAN_GATE after all children done, got %s (err=%s)", pGate.Status, pGate.LastError)
	}
	if pGate.ResultMarkdown == "" {
		t.Fatalf("expected aggregated ResultMarkdown on parent")
	}

	// Simulate replan directive targeting c1 only -> c2 must automatically cascade to revalidate
	directive := adapters.HumanGateDirective{
		Mode:          "replan_loop",
		ReplyMarkdown: "Redoing step 1 and revalidating dependent step 2.",
		SubtaskPlan: []adapters.SubtaskDisposition{
			{TaskID: c1.ID, Action: "redo", Reason: "Include memory footprint numbers"},
		},
	}
	logs, err := orch.applyReplanDirective(context.Background(), pGate, children, &directive, "Include memory numbers")
	if err != nil || len(logs) < 2 {
		t.Fatalf("applyReplanDirective failed: logs=%v err=%v", logs, err)
	}

	c1After, _ := s.GetTask(c1.ID)
	c2After, _ := s.GetTask(c2.ID)
	pAfter, _ := s.GetTask(parent.ID)
	if c1After.Status != store.StatusRunning || c2After.Status != store.StatusRunning {
		t.Fatalf("expected both c1 and dependent c2 back in RUNNING, got c1=%s c2=%s", c1After.Status, c2After.Status)
	}
	if pAfter.Status != store.StatusRunning || pAfter.SubStage != "waiting_children" {
		t.Fatalf("expected parent back in RUNNING waiting_children, got %s (%s)", pAfter.Status, pAfter.SubStage)
	}
}
