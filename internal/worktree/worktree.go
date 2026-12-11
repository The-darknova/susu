package worktree

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var nonSlugRE = regexp.MustCompile(`[^a-z0-9-]+`)

// DefaultBaseRoot returns ~/.local/share/agent-factory/worktrees so target repos stay clean.
func DefaultBaseRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "agent-factory", "worktrees"), nil
}

// DetectDefaultBranch resolves the repo's main branch (origin/HEAD, main, master, or current HEAD branch).
func DetectDefaultBranch(repoPath string) (string, error) {
	if out, err := runGit(repoPath, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		b := strings.TrimPrefix(strings.TrimSpace(out), "origin/")
		if b != "" {
			return b, nil
		}
	}
	for _, candidate := range []string{"main", "master"} {
		if _, err := runGit(repoPath, "rev-parse", "--verify", candidate); err == nil {
			return candidate, nil
		}
	}
	out, err := runGit(repoPath, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", fmt.Errorf("detect default branch: %w", err)
	}
	return strings.TrimSpace(out), nil
}

// Create provisions an isolated git worktree and branch for a task.
func Create(repoPath, worktreesRoot, taskID, title string) (branchName, worktreePath, baseBranch string, err error) {
	if worktreesRoot == "" {
		worktreesRoot, err = DefaultBaseRoot()
		if err != nil {
			return "", "", "", err
		}
	}
	if err := os.MkdirAll(worktreesRoot, 0o755); err != nil {
		return "", "", "", err
	}

	baseBranch, err = DetectDefaultBranch(repoPath)
	if err != nil {
		return "", "", "", err
	}

	slug := Slugify(title)
	if len(slug) > 32 {
		slug = slug[:32]
	}
	branchName = fmt.Sprintf("factory/%s-%s", taskID, slug)
	repoBase := Slugify(filepath.Base(repoPath))
	worktreePath = filepath.Join(worktreesRoot, fmt.Sprintf("%s-%s", repoBase, taskID))

	// Clean any stale registration if retrying the same task ID.
	if _, statErr := os.Stat(worktreePath); statErr == nil {
		_, _ = runGit(repoPath, "worktree", "remove", "--force", worktreePath)
		_ = os.RemoveAll(worktreePath)
	}
	_, _ = runGit(repoPath, "branch", "-D", branchName)

	if _, err := runGit(repoPath, "worktree", "add", "-b", branchName, worktreePath, baseBranch); err != nil {
		return "", "", "", fmt.Errorf("git worktree add: %w", err)
	}
	return branchName, worktreePath, baseBranch, nil
}

// Remove deletes an isolated worktree directory and prunes git worktree metadata.
func Remove(repoPath, worktreePath string) error {
	if worktreePath == "" {
		return nil
	}
	if _, err := runGit(repoPath, "worktree", "remove", "--force", worktreePath); err != nil {
		_ = os.RemoveAll(worktreePath)
		_, _ = runGit(repoPath, "worktree", "prune")
		return err
	}
	_, _ = runGit(repoPath, "worktree", "prune")
	return nil
}

// HeadSHA returns the current HEAD commit hash of a repo or worktree.
func HeadSHA(dir string) (string, error) {
	out, err := runGit(dir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// CommitAll stages all changes in worktreePath and creates a commit if anything changed.
func CommitAll(worktreePath, message string) (string, bool, error) {
	status, err := runGit(worktreePath, "status", "--porcelain")
	if err != nil {
		return "", false, err
	}
	if strings.TrimSpace(status) == "" {
		sha, err := HeadSHA(worktreePath)
		return sha, false, err
	}
	if _, err := runGit(worktreePath, "add", "-A"); err != nil {
		return "", false, err
	}
	if strings.TrimSpace(message) == "" {
		message = "feat: implement task changes"
	}
	if _, err := runGit(worktreePath, "commit", "-m", message); err != nil {
		return "", false, err
	}
	sha, err := HeadSHA(worktreePath)
	return sha, true, err
}

// Diff returns the unified git diff between baseBranch and HEAD inside worktreePath.
func Diff(worktreePath, baseBranch string) (string, error) {
	if baseBranch == "" {
		baseBranch = "main"
	}
	out, err := runGit(worktreePath, "diff", baseBranch+"...HEAD")
	if err != nil {
		// Fallback to unstaged/staged diff against baseBranch directly.
		return runGit(worktreePath, "diff", baseBranch)
	}
	return out, nil
}

// DiffHash computes a SHA-256 hash of the current diff + working tree status.
func DiffHash(worktreePath, baseBranch string) string {
	d, _ := Diff(worktreePath, baseBranch)
	st, _ := runGit(worktreePath, "status", "--porcelain")
	h := sha256.Sum256([]byte(d + "\n" + st))
	return hex.EncodeToString(h[:])
}

// Push pushes branchName in worktreePath to origin and sets upstream tracking.
func Push(worktreePath, branchName string) error {
	if _, err := runGit(worktreePath, "push", "-u", "origin", branchName); err != nil {
		return fmt.Errorf("git push: %w", err)
	}
	return nil
}

// MergeLocal merges branchName into baseBranch inside repoPath without touching origin.
func MergeLocal(repoPath, branchName, baseBranch string) error {
	if strings.TrimSpace(repoPath) == "" || strings.TrimSpace(branchName) == "" {
		return fmt.Errorf("repoPath and branchName are required for local merge")
	}
	status, err := runGit(repoPath, "status", "--porcelain")
	if err != nil {
		return err
	}
	if strings.TrimSpace(status) != "" {
		return fmt.Errorf("repository %s has uncommitted local changes; clean it before local merge", repoPath)
	}
	if strings.TrimSpace(baseBranch) == "" {
		baseBranch, err = DetectDefaultBranch(repoPath)
		if err != nil {
			return err
		}
	}
	if _, err := runGit(repoPath, "checkout", baseBranch); err != nil {
		return err
	}
	if _, err := runGit(repoPath, "merge", "--no-ff", branchName, "-m", "Merge "+branchName); err != nil {
		return err
	}
	return nil
}

// PushAndCreatePR pushes branchName to origin and opens a GitHub PR via `gh pr create`.
func PushAndCreatePR(worktreePath, branchName, baseBranch, title, body string) (string, error) {
	if err := Push(worktreePath, branchName); err != nil {
		return "", err
	}
	args := []string{"pr", "create", "--head", branchName, "--title", title, "--body", body}
	if baseBranch != "" {
		args = append(args, "--base", baseBranch)
	}
	cmd := exec.Command("gh", args...)
	cmd.Dir = worktreePath
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("gh pr create: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(lines[len(lines)-1]), nil
}

// HasFileOverlap returns true if any normalized path appears in both slices.
func HasFileOverlap(activeFiles, candidateFiles []string) (bool, string) {
	if len(activeFiles) == 0 || len(candidateFiles) == 0 {
		return false, ""
	}
	set := make(map[string]struct{}, len(activeFiles))
	for _, f := range activeFiles {
		clean := filepath.Clean(strings.TrimSpace(f))
		if clean != "" && clean != "." {
			set[clean] = struct{}{}
		}
	}
	for _, f := range candidateFiles {
		clean := filepath.Clean(strings.TrimSpace(f))
		if _, ok := set[clean]; ok {
			return true, clean
		}
	}
	return false, ""
}

// Slugify turns arbitrary text into a lowercase URL/branch-safe slug.
func Slugify(s string) string {
	low := strings.ToLower(strings.TrimSpace(s))
	slug := nonSlugRE.ReplaceAllString(low, "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		return "task"
	}
	return slug
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
