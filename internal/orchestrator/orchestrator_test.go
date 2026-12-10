package orchestrator

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/danny/agent-factory/internal/store"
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
