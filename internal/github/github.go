package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/danny/agent-factory/internal/adapters"
	"github.com/danny/agent-factory/internal/proof"
	"github.com/danny/agent-factory/internal/store"
)

const (
	maxGistScreenshots    = 6
	maxGistFileBytes      = 5 * 1024 * 1024
	maxCommentChars       = 60000
	maxCommandTailChars   = 1500
	defaultAgentClaimNote = "Automated work has started in an isolated worktree."
)

// ExecFunc executes an external command (such as `gh` or `git`) in dir and returns combined output.
type ExecFunc func(ctx context.Context, dir, name string, args ...string) (string, error)

// Client wraps GitHub CLI (`gh`) and git commands for issue claiming, PR creation, and evidence comments.
type Client struct {
	exec ExecFunc
}

// New constructs a Client backed by real os/exec calls.
func New() *Client {
	return &Client{exec: defaultExec}
}

// NewWithExec constructs a Client with a custom command executor for testing.
func NewWithExec(fn ExecFunc) *Client {
	if fn == nil {
		return New()
	}
	return &Client{exec: fn}
}

func defaultExec(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if strings.TrimSpace(dir) != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w (%s)", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// IssueRef represents a parsed GitHub issue reference.
type IssueRef struct {
	Raw    string
	Number int
	Owner  string
	Repo   string
	URL    string
}

var (
	plainNumRE  = regexp.MustCompile(`^#?(\d+)$`)
	slugIssueRE = regexp.MustCompile(`^([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)#(\d+)$`)
	urlIssueRE  = regexp.MustCompile(`^https?://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/issues/(\d+)(?:[/?#].*)?$`)
	textURLRE     = regexp.MustCompile(`https?://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/issues/(\d+)`)
	textKeyListRE = regexp.MustCompile(`(?i)\b(?:fix(?:es|ed)?|close[sd]?|resolve[sd]?|issues?)\s+((?:(?:[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)?#\d+)(?:\s*(?:,|&|and)\s*(?:[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)?#\d+)*)`)
	textKeyItemRE = regexp.MustCompile(`(?:([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+))?#(\d+)`)
)

// ParseIssueRef parses "#42", "42", "owner/repo#42", or a GitHub issue URL.
func ParseIssueRef(raw string) (IssueRef, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return IssueRef{}, false
	}
	if m := urlIssueRE.FindStringSubmatch(trimmed); len(m) == 4 {
		num, err := strconv.Atoi(m[3])
		if err != nil || num <= 0 {
			return IssueRef{}, false
		}
		cleanURL := fmt.Sprintf("https://github.com/%s/%s/issues/%d", m[1], m[2], num)
		return IssueRef{
			Raw:    trimmed,
			Number: num,
			Owner:  m[1],
			Repo:   m[2],
			URL:    cleanURL,
		}, true
	}
	if m := slugIssueRE.FindStringSubmatch(trimmed); len(m) == 4 {
		num, err := strconv.Atoi(m[3])
		if err != nil || num <= 0 {
			return IssueRef{}, false
		}
		return IssueRef{
			Raw:    trimmed,
			Number: num,
			Owner:  m[1],
			Repo:   m[2],
		}, true
	}
	if m := plainNumRE.FindStringSubmatch(trimmed); len(m) == 2 {
		num, err := strconv.Atoi(m[1])
		if err != nil || num <= 0 {
			return IssueRef{}, false
		}
		return IssueRef{
			Raw:    trimmed,
			Number: num,
		}, true
	}
	return IssueRef{}, false
}

// Normalized returns the canonical storage string for this issue reference.
func (r IssueRef) Normalized() string {
	if r.URL != "" {
		return r.URL
	}
	if r.Owner != "" && r.Repo != "" {
		return fmt.Sprintf("%s/%s#%d", r.Owner, r.Repo, r.Number)
	}
	if r.Number > 0 {
		return fmt.Sprintf("#%d", r.Number)
	}
	return ""
}

// Display returns a compact human-readable issue label ("owner/repo#42" or "#42").
func (r IssueRef) Display() string {
	if r.Owner != "" && r.Repo != "" {
		return fmt.Sprintf("%s/%s#%d", r.Owner, r.Repo, r.Number)
	}
	if r.Number > 0 {
		return fmt.Sprintf("#%d", r.Number)
	}
	return ""
}

// RepoSlug returns "owner/repo" if both are known, or "".
func (r IssueRef) RepoSlug() string {
	if r.Owner != "" && r.Repo != "" {
		return r.Owner + "/" + r.Repo
	}
	return ""
}

// CLIArg returns the argument passed to `gh issue view/comment`.
func (r IssueRef) CLIArg() string {
	if r.URL != "" {
		return r.URL
	}
	return strconv.Itoa(r.Number)
}

// ExtractIssueRefFromText scans title and goal for the first explicit GitHub issue URL or keyword reference.
func ExtractIssueRefFromText(title, goal string) string {
	all := ExtractAllIssueRefsFromText(title, goal)
	if len(all) == 0 {
		return ""
	}
	return all[0]
}

// ExtractAllIssueRefsFromText scans title and goal for all unique GitHub issue URLs or keyword-prefixed issue references.
func ExtractAllIssueRefsFromText(title, goal string) []string {
	combined := strings.TrimSpace(title + "\n" + goal)
	if combined == "" {
		return nil
	}

	type foundRef struct {
		pos int
		ref IssueRef
	}
	var urlFound []foundRef
	richNums := make(map[int]bool)

	for _, idx := range textURLRE.FindAllStringSubmatchIndex(combined, -1) {
		rawURL := combined[idx[0]:idx[1]]
		if ref, ok := ParseIssueRef(rawURL); ok {
			urlFound = append(urlFound, foundRef{pos: idx[0], ref: ref})
			richNums[ref.Number] = true
		}
	}

	var keyFound []foundRef
	for _, listIdx := range textKeyListRE.FindAllStringSubmatchIndex(combined, -1) {
		listText := combined[listIdx[2]:listIdx[3]]
		for _, itemIdx := range textKeyItemRE.FindAllStringSubmatchIndex(listText, -1) {
			token := listText[itemIdx[0]:itemIdx[1]]
			if ref, ok := ParseIssueRef(token); ok {
				if ref.Owner != "" {
					richNums[ref.Number] = true
				}
				keyFound = append(keyFound, foundRef{pos: listIdx[2] + itemIdx[0], ref: ref})
			}
		}
	}

	combinedFound := make([]foundRef, 0, len(urlFound)+len(keyFound))
	combinedFound = append(combinedFound, urlFound...)
	for _, item := range keyFound {
		if item.ref.Owner == "" && richNums[item.ref.Number] {
			continue
		}
		combinedFound = append(combinedFound, item)
	}

	// Preserve appearance order with a simple insertion sort (tiny slice).
	for i := 1; i < len(combinedFound); i++ {
		for j := i; j > 0 && combinedFound[j].pos < combinedFound[j-1].pos; j-- {
			combinedFound[j], combinedFound[j-1] = combinedFound[j-1], combinedFound[j]
		}
	}

	seen := make(map[string]bool, len(combinedFound))
	out := make([]string, 0, len(combinedFound))
	for _, item := range combinedFound {
		norm := item.ref.Normalized()
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	return out
}

// IssueDetails contains metadata fetched from `gh issue view`.
type IssueDetails struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	URL    string `json:"url"`
}

// ViewIssue fetches issue metadata via `gh issue view`.
func (c *Client) ViewIssue(ctx context.Context, repoPath, issueRef string) (*IssueDetails, error) {
	ref, ok := ParseIssueRef(issueRef)
	if !ok {
		return nil, fmt.Errorf("invalid issue reference %q", issueRef)
	}
	args := []string{"issue", "view", ref.CLIArg()}
	if ref.URL == "" && ref.RepoSlug() != "" {
		args = append(args, "--repo", ref.RepoSlug())
	}
	args = append(args, "--json", "number,title,body,url")

	out, err := c.exec(ctx, repoPath, "gh", args...)
	if err != nil {
		return nil, err
	}
	var details IssueDetails
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &details); err != nil {
		return nil, fmt.Errorf("parse gh issue view JSON: %w", err)
	}
	return &details, nil
}

// CommentIssue posts a comment on a GitHub issue via `gh issue comment`.
func (c *Client) CommentIssue(ctx context.Context, repoPath, issueRef, body string) error {
	ref, ok := ParseIssueRef(issueRef)
	if !ok {
		return fmt.Errorf("invalid issue reference %q", issueRef)
	}
	args := []string{"issue", "comment", ref.CLIArg()}
	if ref.URL == "" && ref.RepoSlug() != "" {
		args = append(args, "--repo", ref.RepoSlug())
	}
	args = append(args, "--body", body)
	_, err := c.exec(ctx, repoPath, "gh", args...)
	return err
}

// CreatePR creates a GitHub pull request via `gh pr create` and returns its URL.
func (c *Client) CreatePR(ctx context.Context, repoPath, branchName, baseBranch, title, body string) (string, error) {
	args := []string{"pr", "create", "--head", branchName}
	if strings.TrimSpace(baseBranch) != "" {
		args = append(args, "--base", baseBranch)
	}
	args = append(args, "--title", title, "--body", body)

	out, err := c.exec(ctx, repoPath, "gh", args...)
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" {
			return line, nil
		}
	}
	return "", fmt.Errorf("gh pr create returned empty output")
}

// CommentPR posts a comment on an existing GitHub pull request via `gh pr comment`.
func (c *Client) CommentPR(ctx context.Context, repoPath, prURL, body string) error {
	if strings.TrimSpace(prURL) == "" {
		return fmt.Errorf("prURL is required")
	}
	_, err := c.exec(ctx, repoPath, "gh", "pr", "comment", prURL, "--body", body)
	return err
}

// UploadedImage records one screenshot uploaded to a secret Gist with its raw CDN URL.
type UploadedImage struct {
	Name   string
	Path   string
	SHA256 string
	Note   string
	RawURL string
}

// UploadScreenshotsToGist uploads verified screenshots into a secret Gist so PR comments can embed them inline.
func (c *Client) UploadScreenshotsToGist(ctx context.Context, taskID, evidenceDir string, screenshots []proof.ScreenshotEntry) (string, []UploadedImage, error) {
	type candidate struct {
		entry proof.ScreenshotEntry
		src   string
		name  string
	}
	var valid []candidate
	usedNames := make(map[string]int)
	for _, sc := range screenshots {
		if len(valid) >= maxGistScreenshots {
			break
		}
		if strings.Contains(sc.Path, "..") {
			continue
		}
		abs := filepath.Join(evidenceDir, sc.Path)
		info, err := os.Stat(abs)
		if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxGistFileBytes {
			continue
		}
		ext := strings.ToLower(filepath.Ext(abs))
		switch ext {
		case ".png", ".jpg", ".jpeg", ".webp":
		default:
			continue
		}
		base := filepath.Base(abs)
		if count, exists := usedNames[base]; exists {
			usedNames[base] = count + 1
			stem := strings.TrimSuffix(base, ext)
			base = fmt.Sprintf("%s-%d%s", stem, count+1, ext)
		} else {
			usedNames[base] = 1
		}
		valid = append(valid, candidate{entry: sc, src: abs, name: base})
	}
	if len(valid) == 0 {
		return "", nil, nil
	}

	initDir, err := os.MkdirTemp("", "af-gist-init-*")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(initDir)

	readmePath := filepath.Join(initDir, "README.md")
	readmeBody := fmt.Sprintf("# Agent Factory Evidence (%s)\n\nVerification screenshots captured by `agent-factory`.\n", taskID)
	if err := os.WriteFile(readmePath, []byte(readmeBody), 0o644); err != nil {
		return "", nil, err
	}

	out, err := c.exec(ctx, initDir, "gh", "gist", "create", "--desc", fmt.Sprintf("agent-factory evidence %s", taskID), readmePath)
	if err != nil {
		return "", nil, err
	}
	gistURL := lastNonEmptyLine(out)
	if gistURL == "" {
		return "", nil, fmt.Errorf("gh gist create returned empty URL")
	}

	cloneParent, err := os.MkdirTemp("", "af-gist-clone-*")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(cloneParent)

	cloneDir := filepath.Join(cloneParent, "repo")
	if _, err := c.exec(ctx, cloneParent, "git", "clone", gistURL, cloneDir); err != nil {
		return "", nil, err
	}

	for _, item := range valid {
		if err := copyFile(item.src, filepath.Join(cloneDir, item.name)); err != nil {
			return "", nil, err
		}
	}

	if _, err := c.exec(ctx, cloneDir, "git", "add", "-A"); err != nil {
		return "", nil, err
	}
	commitMsg := fmt.Sprintf("Add verification screenshots for %s", taskID)
	if _, err := c.exec(ctx, cloneDir, "git", "commit", "-m", commitMsg); err != nil {
		return "", nil, err
	}
	if _, err := c.exec(ctx, cloneDir, "git", "push"); err != nil {
		return "", nil, err
	}
	shaOut, err := c.exec(ctx, cloneDir, "git", "rev-parse", "HEAD")
	if err != nil {
		return "", nil, err
	}
	commitSHA := strings.TrimSpace(shaOut)

	owner, gistID, err := parseGistURL(gistURL)
	if err != nil {
		return "", nil, err
	}
	if owner == "" {
		userOut, uErr := c.exec(ctx, cloneDir, "gh", "api", "user", "--jq", ".login")
		if uErr == nil {
			owner = strings.TrimSpace(userOut)
		}
	}
	if owner == "" || gistID == "" {
		return gistURL, nil, fmt.Errorf("could not resolve gist owner/id from %q", gistURL)
	}

	uploaded := make([]UploadedImage, 0, len(valid))
	for _, item := range valid {
		rawURL := fmt.Sprintf("https://gist.githubusercontent.com/%s/%s/raw/%s/%s",
			url.PathEscape(owner), url.PathEscape(gistID), url.PathEscape(commitSHA), url.PathEscape(item.name))
		uploaded = append(uploaded, UploadedImage{
			Name:   item.entry.Name,
			Path:   item.entry.Path,
			SHA256: item.entry.SHA256,
			Note:   item.entry.Note,
			RawURL: rawURL,
		})
	}
	return gistURL, uploaded, nil
}

func parseGistURL(rawURL string) (owner, gistID string, err error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", "", err
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch len(parts) {
	case 1:
		if parts[0] == "" {
			return "", "", fmt.Errorf("invalid gist URL %q", rawURL)
		}
		return "", parts[0], nil
	case 2:
		return parts[0], parts[1], nil
	default:
		if len(parts) > 2 {
			return parts[len(parts)-2], parts[len(parts)-1], nil
		}
		return "", "", fmt.Errorf("invalid gist URL %q", rawURL)
	}
}

func lastNonEmptyLine(raw string) string {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" {
			return line
		}
	}
	return ""
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// ClaimCommentInput describes the metadata included in an initial issue-claiming comment.
type ClaimCommentInput struct {
	TaskID       string
	Title        string
	BuilderAgent string
	AuditorAgent string
	ProjectType  string
}

// FormatIssueClaimComment builds a clean structured comment posted before planning/claiming work.
func FormatIssueClaimComment(in ClaimCommentInput) string {
	projectType := strings.TrimSpace(in.ProjectType)
	if projectType == "" {
		projectType = "auto"
	}
	pipeline := fmt.Sprintf("`%s` -> `%s`", strings.TrimSpace(in.BuilderAgent), strings.TrimSpace(in.AuditorAgent))
	if strings.TrimSpace(in.BuilderAgent) == "" || strings.TrimSpace(in.AuditorAgent) == "" {
		pipeline = "autonomous cross-lab pipeline"
	}

	var b strings.Builder
	b.WriteString("### Agent Factory: Claiming Issue\n\n")
	b.WriteString(defaultAgentClaimNote + "\n\n")
	b.WriteString("| Field | Value |\n")
	b.WriteString("| :--- | :--- |\n")
	fmt.Fprintf(&b, "| Task ID | `%s` |\n", in.TaskID)
	if strings.TrimSpace(in.Title) != "" {
		fmt.Fprintf(&b, "| Task Title | %s |\n", sanitizeTableCell(in.Title))
	}
	fmt.Fprintf(&b, "| Stage | `PLANNING` |\n")
	fmt.Fprintf(&b, "| Pipeline | %s |\n", pipeline)
	fmt.Fprintf(&b, "| Project Type | `%s` |\n\n", projectType)
	b.WriteString("**Planned Workflow:**\n")
	b.WriteString("- [ ] Plan architecture contract and owned files\n")
	b.WriteString("- [ ] Implement changes in isolated Git worktree\n")
	b.WriteString("- [ ] Run deterministic build/lint/test checks and cross-lab audit\n")
	b.WriteString("- [ ] Capture live runtime proof and open PR with verification evidence\n")
	return b.String()
}

// DecomposedSubtaskSummary identifies one child card created during epic decomposition.
type DecomposedSubtaskSummary struct {
	TaskID string
	Title  string
}

// DecomposedCommentInput describes the decomposition update posted on a linked issue.
type DecomposedCommentInput struct {
	ParentTaskID string
	Summary      string
	Subtasks     []DecomposedSubtaskSummary
}

// FormatIssueDecomposedComment formats the epic decomposition status update for a linked issue.
func FormatIssueDecomposedComment(in DecomposedCommentInput) string {
	var b strings.Builder
	b.WriteString("### Agent Factory: Task Plan Decomposed\n\n")
	fmt.Fprintf(&b, "Parent task `%s` was split into %d ordered subtasks that will produce focused PRs:\n\n",
		in.ParentTaskID, len(in.Subtasks))
	if s := strings.TrimSpace(in.Summary); s != "" {
		fmt.Fprintf(&b, "> %s\n\n", strings.ReplaceAll(s, "\n", "\n> "))
	}
	for i, st := range in.Subtasks {
		fmt.Fprintf(&b, "%d. `%s` - %s\n", i+1, st.TaskID, st.Title)
	}
	return b.String()
}

// PRBodyInput supplies all structured artifacts needed to format a clean GitHub PR description.
type PRBodyInput struct {
	Task        *store.Task
	Spec        *adapters.TaskSpec
	BuildReport *adapters.BuildReport
	StaticAudit *adapters.AuditVerdict
	Manifest    *proof.EvidenceManifest
	CloseIssue  *bool
}

// FormatPRBody produces a well-structured Pull Request description from task and verification state.
func FormatPRBody(in PRBodyInput) string {
	t := in.Task
	var b strings.Builder

	summary := ""
	if in.BuildReport != nil && strings.TrimSpace(in.BuildReport.Summary) != "" {
		summary = strings.TrimSpace(in.BuildReport.Summary)
	} else if in.Spec != nil && strings.TrimSpace(in.Spec.Summary) != "" {
		summary = strings.TrimSpace(in.Spec.Summary)
	} else if in.Manifest != nil && strings.TrimSpace(in.Manifest.Summary) != "" {
		summary = strings.TrimSpace(in.Manifest.Summary)
	}
	if summary == "" && t != nil {
		summary = strings.TrimSpace(t.Title)
	}

	b.WriteString("## Summary\n\n")
	b.WriteString(summary + "\n\n")

	if t != nil && strings.TrimSpace(t.IssueRef) != "" {
		if ref, ok := ParseIssueRef(t.IssueRef); ok {
			shouldClose := strings.TrimSpace(t.ParentID) == ""
			if in.CloseIssue != nil {
				shouldClose = *in.CloseIssue
			}
			keyword := "Refs"
			if shouldClose {
				keyword = "Closes"
			}
			b.WriteString("## Linked Issue\n\n")
			fmt.Fprintf(&b, "%s %s\n\n", keyword, ref.Display())
		}
	}

	if t != nil && strings.TrimSpace(t.Goal) != "" {
		b.WriteString("## Goal\n\n")
		b.WriteString(strings.TrimSpace(t.Goal) + "\n\n")
	}

	if in.Spec != nil && len(in.Spec.AcceptanceCriteria) > 0 {
		b.WriteString("## Acceptance Criteria\n\n")
		for _, ac := range in.Spec.AcceptanceCriteria {
			ac = strings.TrimSpace(ac)
			if ac != "" {
				fmt.Fprintf(&b, "- [x] %s\n", ac)
			}
		}
		b.WriteString("\n")
	}

	if in.BuildReport != nil && (len(in.BuildReport.ChangedFiles) > 0 || strings.TrimSpace(in.BuildReport.Notes) != "") {
		b.WriteString("## Changes\n\n")
		for _, f := range in.BuildReport.ChangedFiles {
			f = strings.TrimSpace(f)
			if f != "" {
				fmt.Fprintf(&b, "- `%s`\n", f)
			}
		}
		if notes := strings.TrimSpace(in.BuildReport.Notes); notes != "" {
			if len(in.BuildReport.ChangedFiles) > 0 {
				b.WriteString("\n")
			}
			b.WriteString("**Implementation Notes:** " + notes + "\n")
		}
		b.WriteString("\n")
	}

	b.WriteString("## Verification & Audit\n\n")
	b.WriteString("| Check | Status / Value |\n")
	b.WriteString("| :--- | :--- |\n")
	if t != nil {
		fmt.Fprintf(&b, "| Task ID | `%s` |\n", t.ID)
		if t.HeadSHA != "" {
			fmt.Fprintf(&b, "| Verified Commit | `%s` |\n", t.HeadSHA)
		}
		fmt.Fprintf(&b, "| Cross-Lab Pipeline | `%s` -> `%s` |\n", t.BuilderAgent, t.AuditorAgent)
	}
	if in.StaticAudit != nil && in.StaticAudit.Verdict != "" {
		fmt.Fprintf(&b, "| Static Audit | `%s` (confidence %.2f) |\n", in.StaticAudit.Verdict, in.StaticAudit.Confidence)
	}
	if in.Manifest != nil {
		fmt.Fprintf(&b, "| Live Proof | `APPROVED` (console errors: %d, network 5xx: %d) |\n",
			in.Manifest.ConsoleErrorsCount, in.Manifest.NetworkErrorsCount)
		if in.Manifest.Video != nil && in.Manifest.Video.DurationSec > 0 {
			fmt.Fprintf(&b, "| Walkthrough Video | %.2fs (`%s`) |\n", in.Manifest.Video.DurationSec, in.Manifest.Video.Path)
		}
	}
	b.WriteString("\nFull verification outputs, stage telemetry, and visual evidence are attached in the Evidence Report comment below.\n")

	return strings.TrimSpace(b.String()) + "\n"
}

// EvidenceCommentInput supplies verification details and optional uploaded screenshots for the PR comment.
type EvidenceCommentInput struct {
	Task                *store.Task
	StaticAudit         *adapters.AuditVerdict
	Manifest            *proof.EvidenceManifest
	Runs                []store.TaskRun
	GistURL             string
	UploadedScreenshots []UploadedImage
}

// FormatPREvidenceComment formats a structured PR comment containing audit summaries, visual proof,
// deterministic command outputs, and pipeline telemetry.
func FormatPREvidenceComment(in EvidenceCommentInput) string {
	var b strings.Builder
	b.WriteString("## Agent Factory: Verification & Evidence Report\n\n")

	if in.Task != nil {
		fmt.Fprintf(&b, "- **Task:** `%s`", in.Task.ID)
		if in.Manifest != nil && in.Manifest.CommitSHA != "" {
			fmt.Fprintf(&b, " | **Commit:** `%s`", shortSHA(in.Manifest.CommitSHA))
		} else if in.Task.HeadSHA != "" {
			fmt.Fprintf(&b, " | **Commit:** `%s`", shortSHA(in.Task.HeadSHA))
		}
		fmt.Fprintf(&b, " | **Pipeline:** `%s` -> `%s`\n\n", in.Task.BuilderAgent, in.Task.AuditorAgent)
	}

	b.WriteString("### Audit Summary\n\n")
	if in.Manifest != nil && strings.TrimSpace(in.Manifest.Summary) != "" {
		b.WriteString("- **Live Proof:** " + strings.TrimSpace(in.Manifest.Summary) + "\n")
	} else {
		b.WriteString("- **Live Proof:** Passed fail-closed evidence verification.\n")
	}
	if in.StaticAudit != nil && strings.TrimSpace(in.StaticAudit.Summary) != "" {
		fmt.Fprintf(&b, "- **Static Audit (`%s`):** %s\n", in.StaticAudit.Verdict, strings.TrimSpace(in.StaticAudit.Summary))
	}
	b.WriteString("\n")

	if len(in.UploadedScreenshots) > 0 {
		b.WriteString("### Visual Evidence\n\n")
		if strings.TrimSpace(in.GistURL) != "" {
			fmt.Fprintf(&b, "Uploaded to secret evidence gist: %s\n\n", in.GistURL)
		}
		for _, img := range in.UploadedScreenshots {
			label := strings.TrimSpace(img.Name)
			if label == "" {
				label = img.Path
			}
			if note := strings.TrimSpace(img.Note); note != "" {
				fmt.Fprintf(&b, "**%s** - %s\n\n", label, note)
			} else {
				fmt.Fprintf(&b, "**%s**\n\n", label)
			}
			fmt.Fprintf(&b, "![%s](%s)\n\n", label, img.RawURL)
		}
	}

	if in.Manifest != nil && (len(in.Manifest.Screenshots) > 0 || in.Manifest.Video != nil) {
		b.WriteString("### Evidence Manifest\n\n")
		b.WriteString("| Type | Artifact | Details | SHA-256 |\n")
		b.WriteString("| :--- | :--- | :--- | :--- |\n")
		for _, sc := range in.Manifest.Screenshots {
			note := strings.TrimSpace(sc.Note)
			if note == "" {
				note = sc.Name
			}
			fmt.Fprintf(&b, "| Screenshot | `%s` | %s | `%s` |\n",
				sc.Path, sanitizeTableCell(note), shortSHA(sc.SHA256))
		}
		if in.Manifest.Video != nil && in.Manifest.Video.Path != "" {
			fmt.Fprintf(&b, "| Video | `%s` | %.2fs walkthrough | `%s` |\n",
				in.Manifest.Video.Path, in.Manifest.Video.DurationSec, shortSHA(in.Manifest.Video.SHA256))
		}
		b.WriteString("\n")
	}

	if in.Manifest != nil && len(in.Manifest.Checks) > 0 {
		b.WriteString("### Runtime Checks\n\n")
		for _, chk := range in.Manifest.Checks {
			chk = strings.TrimSpace(chk)
			if chk != "" {
				fmt.Fprintf(&b, "- [x] %s\n", chk)
			}
		}
		fmt.Fprintf(&b, "\n- Console errors: `%d` | Network 5xx errors: `%d`\n\n",
			in.Manifest.ConsoleErrorsCount, in.Manifest.NetworkErrorsCount)
	}

	if in.Manifest != nil && (strings.TrimSpace(in.Manifest.VerifySummary) != "" || len(in.Manifest.TerminalOutputs) > 0) {
		b.WriteString("### Deterministic Verification\n\n")
		if s := strings.TrimSpace(in.Manifest.VerifySummary); s != "" {
			b.WriteString(s + "\n\n")
		}
		if len(in.Manifest.TerminalOutputs) > 0 {
			fmt.Fprintf(&b, "<details>\n<summary>Verify Commands (%d)</summary>\n\n", len(in.Manifest.TerminalOutputs))
			for _, out := range in.Manifest.TerminalOutputs {
				fmt.Fprintf(&b, "**`%s`** (exit `%d`, %dms)\n", out.Command, out.ExitCode, out.DurationMS)
				tail := strings.TrimSpace(out.OutputTail)
				if tail != "" {
					if len(tail) > maxCommandTailChars {
						tail = "...[truncated]\n" + tail[len(tail)-maxCommandTailChars:]
					}
					b.WriteString("```text\n" + tail + "\n```\n\n")
				} else {
					b.WriteString("\n")
				}
			}
			b.WriteString("</details>\n\n")
		}
	}

	if len(in.Runs) > 0 {
		b.WriteString("### Pipeline Telemetry\n\n")
		fmt.Fprintf(&b, "<details>\n<summary>Stage Runs (%d)</summary>\n\n", len(in.Runs))
		b.WriteString("| Stage | Agent | Model | Exit | Duration | Tokens |\n")
		b.WriteString("| :--- | :--- | :--- | :--- | :--- | :--- |\n")
		for i := len(in.Runs) - 1; i >= 0; i-- {
			r := in.Runs[i]
			tokens := "-"
			if r.TotalTokens > 0 {
				tokens = strconv.FormatInt(r.TotalTokens, 10)
			}
			fmt.Fprintf(&b, "| `%s` | `%s` | `%s` | %d | %dms | %s |\n",
				r.Stage, r.Agent, sanitizeTableCell(r.Model), r.ExitCode, r.DurationMS, tokens)
		}
		b.WriteString("\n</details>\n")
	}

	result := strings.TrimSpace(b.String()) + "\n"
	if len(result) > maxCommentChars {
		notice := "\n\n...[truncated to fit GitHub comment size limit]\n"
		result = result[:maxCommentChars-len(notice)] + notice
	}
	return result
}

// IssuePRCommentInput supplies the completion update posted back to a linked GitHub issue.
type IssuePRCommentInput struct {
	TaskID   string
	PRURL    string
	HeadSHA  string
	Summary  string
	Manifest *proof.EvidenceManifest
}

// FormatIssuePRReadyComment formats the completion comment posted on the linked GitHub issue when a PR opens.
func FormatIssuePRReadyComment(in IssuePRCommentInput) string {
	var b strings.Builder
	b.WriteString("### Agent Factory: Pull Request Ready\n\n")
	fmt.Fprintf(&b, "A pull request has been opened and verified for task `%s`:\n\n", in.TaskID)
	fmt.Fprintf(&b, "- **Pull Request:** %s\n", in.PRURL)
	if strings.TrimSpace(in.HeadSHA) != "" {
		fmt.Fprintf(&b, "- **Verified Commit:** `%s`\n", in.HeadSHA)
	}
	if in.Manifest != nil {
		videoInfo := "none"
		if in.Manifest.Video != nil && in.Manifest.Video.DurationSec > 0 {
			videoInfo = fmt.Sprintf("%.2fs", in.Manifest.Video.DurationSec)
		}
		fmt.Fprintf(&b, "- **Checks:** %d passed | **Console/5xx errors:** %d/%d | **Screenshots:** %d | **Video:** %s\n",
			len(in.Manifest.Checks), in.Manifest.ConsoleErrorsCount, in.Manifest.NetworkErrorsCount, len(in.Manifest.Screenshots), videoInfo)
	}
	if s := strings.TrimSpace(in.Summary); s != "" {
		fmt.Fprintf(&b, "\n**Summary:** %s\n", s)
	}
	return b.String()
}

func sanitizeTableCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.TrimSpace(s)
}

func shortSHA(sha string) string {
	sha = strings.TrimSpace(sha)
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
