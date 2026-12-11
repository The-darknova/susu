package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorktreeCreateCommitDiffRemove(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	wtRoot := filepath.Join(tmp, "worktrees")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}

	cmds := [][]string{
		{"git", "init", "-b", "main"},
		{"git", "config", "user.email", "test@example.com"},
		{"git", "config", "user.name", "Test User"},
	}
	for _, args := range cmds {
		c := exec.Command(args[0], args[1:]...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v failed: %v (%s)", args, err, string(out))
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"git", "add", "-A"}, {"git", "commit", "-m", "init"}} {
		c := exec.Command(args[0], args[1:]...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v failed: %v (%s)", args, err, string(out))
		}
	}

	branch, wtPath, base, err := Create(repo, wtRoot, "t-1234", "Add feature")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	if base != "main" || !strings.HasPrefix(branch, "factory/t-1234-") {
		t.Fatalf("unexpected branch=%s base=%s", branch, base)
	}

	if err := os.WriteFile(filepath.Join(wtPath, "hello.txt"), []byte("world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sha, committed, err := CommitAll(wtPath, "feat: add hello")
	if err != nil || !committed || len(sha) < 7 {
		t.Fatalf("commit failed: sha=%s committed=%v err=%v", sha, committed, err)
	}

	diff, err := Diff(wtPath, base)
	if err != nil || !strings.Contains(diff, "hello.txt") {
		t.Fatalf("expected diff to contain hello.txt, got: %s (err=%v)", diff, err)
	}

	if err := Remove(repo, wtPath); err != nil {
		t.Fatalf("remove worktree: %v", err)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree directory to be removed")
	}

	if err := MergeLocal(repo, branch, base); err != nil {
		t.Fatalf("MergeLocal failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "hello.txt")); err != nil {
		t.Fatalf("expected hello.txt on base branch after local merge: %v", err)
	}
}

func TestHasFileOverlap(t *testing.T) {
	overlap, file := HasFileOverlap([]string{"web/src/App.tsx", "internal/store/store.go"}, []string{"./web/src/App.tsx"})
	if !overlap || file != "web/src/App.tsx" {
		t.Fatalf("expected overlap on web/src/App.tsx, got %v %s", overlap, file)
	}
	overlap, _ = HasFileOverlap([]string{"a.go"}, []string{"b.go"})
	if overlap {
		t.Fatalf("expected no overlap")
	}
}
