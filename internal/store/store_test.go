package store

import (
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
