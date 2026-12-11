package github

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/The-darknova/susu/internal/adapters"
	"github.com/The-darknova/susu/internal/proof"
	"github.com/The-darknova/susu/internal/store"
)

func TestParseIssueRef(t *testing.T) {
	cases := []struct {
		in      string
		wantOK  bool
		norm    string
		display string
		cliArg  string
		slug    string
	}{
		{"42", true, "#42", "#42", "42", ""},
		{"#42", true, "#42", "#42", "42", ""},
		{"The-darknova/susu#17", true, "The-darknova/susu#17", "The-darknova/susu#17", "17", "The-darknova/susu"},
		{"https://github.com/The-darknova/susu/issues/99", true, "https://github.com/The-darknova/susu/issues/99", "The-darknova/susu#99", "https://github.com/The-darknova/susu/issues/99", "The-darknova/susu"},
		{"https://github.com/The-darknova/susu/issues/99/?foo=1#issuecomment-2", true, "https://github.com/The-darknova/susu/issues/99", "The-darknova/susu#99", "https://github.com/The-darknova/susu/issues/99", "The-darknova/susu"},
		{"", false, "", "", "", ""},
		{"#0", false, "", "", "", ""},
		{"not-an-issue", false, "", "", "", ""},
	}
	for _, tc := range cases {
		ref, ok := ParseIssueRef(tc.in)
		if ok != tc.wantOK {
			t.Fatalf("ParseIssueRef(%q) ok=%v, want %v", tc.in, ok, tc.wantOK)
		}
		if !ok {
			continue
		}
		if ref.Normalized() != tc.norm {
			t.Fatalf("ParseIssueRef(%q) Normalized=%q, want %q", tc.in, ref.Normalized(), tc.norm)
		}
		if ref.Display() != tc.display {
			t.Fatalf("ParseIssueRef(%q) Display=%q, want %q", tc.in, ref.Display(), tc.display)
		}
		if ref.CLIArg() != tc.cliArg {
			t.Fatalf("ParseIssueRef(%q) CLIArg=%q, want %q", tc.in, ref.CLIArg(), tc.cliArg)
		}
		if ref.RepoSlug() != tc.slug {
			t.Fatalf("ParseIssueRef(%q) RepoSlug=%q, want %q", tc.in, ref.RepoSlug(), tc.slug)
		}
	}
}

func TestExtractIssueRefFromText(t *testing.T) {
	if got := ExtractIssueRefFromText("Implement feature", "See https://github.com/acme/widget/issues/123 for details"); got != "https://github.com/acme/widget/issues/123" {
		t.Fatalf("got %q, want URL", got)
	}
	if got := ExtractIssueRefFromText("Fixes #42", "Add dark mode"); got != "#42" {
		t.Fatalf("got %q, want #42", got)
	}
	if got := ExtractIssueRefFromText("Task", "Closes acme/widget#7 when merged"); got != "acme/widget#7" {
		t.Fatalf("got %q, want acme/widget#7", got)
	}
	if got := ExtractIssueRefFromText("#1 Heading", "No issue keyword here"); got != "" {
		t.Fatalf("expected empty extraction for plain markdown heading, got %q", got)
	}

	multiURLs := ExtractAllIssueRefsFromText(
		"Thedarknova: issues #1, #2",
		"Claim the following issues and fix them:\n- https://github.com/The-darknova/thedarknova/issues/1\n- https://github.com/The-darknova/thedarknova/issues/2",
	)
	if len(multiURLs) != 2 ||
		multiURLs[0] != "https://github.com/The-darknova/thedarknova/issues/1" ||
		multiURLs[1] != "https://github.com/The-darknova/thedarknova/issues/2" {
		t.Fatalf("unexpected multiURLs: %+v", multiURLs)
	}

	multiNums := ExtractAllIssueRefsFromText("Fixes #3 and #4", "Also closes acme/widget#7, acme/widget#8 and #3")
	if len(multiNums) != 4 || multiNums[0] != "#3" || multiNums[1] != "#4" || multiNums[2] != "acme/widget#7" || multiNums[3] != "acme/widget#8" {
		t.Fatalf("unexpected multiNums: %+v", multiNums)
	}
}

func TestFormatters(t *testing.T) {
	claim := FormatIssueClaimComment(ClaimCommentInput{
		TaskID:       "t-1234",
		Title:        "Add dark mode",
		BuilderAgent: "agy",
		AuditorAgent: "grok",
		ProjectType:  "web",
	})
	if !strings.Contains(claim, "Claiming Issue") || !strings.Contains(claim, "`t-1234`") || !strings.Contains(claim, "`agy` -> `grok`") {
		t.Fatalf("unexpected claim comment:\n%s", claim)
	}

	decomp := FormatIssueDecomposedComment(DecomposedCommentInput{
		ParentTaskID: "t-parent",
		Summary:      "Split into API and UI tasks",
		Subtasks: []DecomposedSubtaskSummary{
			{TaskID: "t-1", Title: "API endpoint"},
			{TaskID: "t-2", Title: "Frontend panel"},
		},
	})
	if !strings.Contains(decomp, "t-parent") || !strings.Contains(decomp, "1. `t-1` - API endpoint") {
		t.Fatalf("unexpected decomposed comment:\n%s", decomp)
	}

	task := &store.Task{
		ID:           "t-1234",
		Title:        "Add dark mode",
		Goal:         "Implement persistent dark mode toggle",
		HeadSHA:      "abcdef1234567890",
		BuilderAgent: store.AgentAgy,
		AuditorAgent: store.AgentGrok,
		IssueRef:     "#42",
	}
	prBody := FormatPRBody(PRBodyInput{
		Task: task,
		Spec: &adapters.TaskSpec{
			Summary:            "Added dark mode toggle and persisted preference.",
			AcceptanceCriteria: []string{"Toggle persists across reload"},
		},
		BuildReport: &adapters.BuildReport{
			Summary:      "Implemented theme toggle in header",
			ChangedFiles: []string{"web/src/App.tsx"},
			Notes:        "Uses localStorage key theme",
		},
		StaticAudit: &adapters.AuditVerdict{Verdict: "APPROVED", Confidence: 0.95},
		Manifest: &proof.EvidenceManifest{
			ConsoleErrorsCount: 0,
			NetworkErrorsCount: 0,
			Video:              &proof.VideoEntry{Path: "walkthrough.mp4", DurationSec: 4.5},
		},
	})
	if !strings.Contains(prBody, "Closes #42") || !strings.Contains(prBody, "- [x] Toggle persists across reload") || !strings.Contains(prBody, "`web/src/App.tsx`") {
		t.Fatalf("unexpected PR body:\n%s", prBody)
	}

	task.ParentID = "t-epic"
	subtaskPRBody := FormatPRBody(PRBodyInput{Task: task})
	if !strings.Contains(subtaskPRBody, "Refs #42") || strings.Contains(subtaskPRBody, "Closes #42") {
		t.Fatalf("subtask PR should use Refs #42, got:\n%s", subtaskPRBody)
	}
	closeTrue := true
	subtaskOwnIssuePRBody := FormatPRBody(PRBodyInput{Task: task, CloseIssue: &closeTrue})
	if !strings.Contains(subtaskOwnIssuePRBody, "Closes #42") || strings.Contains(subtaskOwnIssuePRBody, "Refs #42") {
		t.Fatalf("subtask PR with CloseIssue=true should use Closes #42, got:\n%s", subtaskOwnIssuePRBody)
	}

	evComment := FormatPREvidenceComment(EvidenceCommentInput{
		Task:        task,
		StaticAudit: &adapters.AuditVerdict{Verdict: "APPROVED", Summary: "Clean diff"},
		Manifest: &proof.EvidenceManifest{
			CommitSHA:          "abcdef1234567890",
			Summary:            "Verified dark mode toggle in Chromium.",
			VerifySummary:      "All 2 verify command(s) passed",
			Checks:             []string{"toggle switches theme", "persists after reload"},
			ConsoleErrorsCount: 0,
			NetworkErrorsCount: 0,
			Screenshots: []proof.ScreenshotEntry{
				{Name: "Desktop", Path: "01-desktop.png", SHA256: "1111222233334444", Note: "Dark mode active"},
			},
			Video: &proof.VideoEntry{Path: "walkthrough.mp4", SHA256: "9999888877776666", DurationSec: 3.2},
			TerminalOutputs: []proof.CommandOutcome{
				{Command: "go test ./...", ExitCode: 0, DurationMS: 1200, OutputTail: "ok all packages"},
			},
		},
		Runs: []store.TaskRun{
			{Stage: "BUILDING", Agent: "agy", Model: "gemini-4-neon", ExitCode: 0, DurationMS: 5000, TotalTokens: 1500},
		},
		GistURL: "https://gist.github.com/The-darknova/abc",
		UploadedScreenshots: []UploadedImage{
			{Name: "Desktop", Path: "01-desktop.png", Note: "Dark mode active", RawURL: "https://gist.githubusercontent.com/The-darknova/abc/raw/sha/01-desktop.png"},
		},
	})
	if !strings.Contains(evComment, "![Desktop](https://gist.githubusercontent.com/The-darknova/abc/raw/sha/01-desktop.png)") ||
		!strings.Contains(evComment, "<summary>Verify Commands (1)</summary>") ||
		!strings.Contains(evComment, "<summary>Stage Runs (1)</summary>") {
		t.Fatalf("unexpected evidence comment:\n%s", evComment)
	}

	hugeTail := strings.Repeat("a", 70000)
	truncated := FormatPREvidenceComment(EvidenceCommentInput{
		Task: task,
		Manifest: &proof.EvidenceManifest{
			Summary: hugeTail,
		},
	})
	if len(truncated) > maxCommentChars {
		t.Fatalf("expected comment <= %d chars, got %d", maxCommentChars, len(truncated))
	}

	issueReady := FormatIssuePRReadyComment(IssuePRCommentInput{
		TaskID:  "t-1234",
		PRURL:   "https://github.com/The-darknova/susu/pull/10",
		HeadSHA: "abcdef12",
		Summary: "All checks green",
		Manifest: &proof.EvidenceManifest{
			Checks:      []string{"check1"},
			Screenshots: []proof.ScreenshotEntry{{Path: "01.png"}},
		},
	})
	if !strings.Contains(issueReady, "Pull Request Ready") || !strings.Contains(issueReady, "https://github.com/The-darknova/susu/pull/10") {
		t.Fatalf("unexpected issue ready comment:\n%s", issueReady)
	}
}

func TestClientCommands(t *testing.T) {
	type call struct {
		dir  string
		name string
		args []string
	}
	var calls []call
	c := NewWithExec(func(ctx context.Context, dir, name string, args ...string) (string, error) {
		calls = append(calls, call{dir: dir, name: name, args: args})
		if name == "gh" && len(args) >= 2 && args[0] == "issue" && args[1] == "view" {
			return `{"number":42,"title":"Fix bug","body":"Details","url":"https://github.com/acme/repo/issues/42"}`, nil
		}
		if name == "gh" && len(args) >= 2 && args[0] == "pr" && args[1] == "create" {
			return "Creating pull request...\nhttps://github.com/acme/repo/pull/9\n", nil
		}
		return "ok", nil
	})

	ctx := context.Background()
	details, err := c.ViewIssue(ctx, "/tmp/repo", "acme/repo#42")
	if err != nil {
		t.Fatalf("ViewIssue error: %v", err)
	}
	if details.Number != 42 || details.URL != "https://github.com/acme/repo/issues/42" {
		t.Fatalf("unexpected details: %+v", details)
	}

	if err := c.CommentIssue(ctx, "/tmp/repo", "#42", "hello"); err != nil {
		t.Fatalf("CommentIssue error: %v", err)
	}

	prURL, err := c.CreatePR(ctx, "/tmp/wt", "factory/t-1", "main", "Title", "Body")
	if err != nil {
		t.Fatalf("CreatePR error: %v", err)
	}
	if prURL != "https://github.com/acme/repo/pull/9" {
		t.Fatalf("unexpected prURL: %q", prURL)
	}

	if err := c.CommentPR(ctx, "/tmp/repo", prURL, "evidence"); err != nil {
		t.Fatalf("CommentPR error: %v", err)
	}

	if len(calls) != 4 {
		t.Fatalf("expected 4 calls, got %d", len(calls))
	}
	if calls[0].args[0] != "issue" || calls[0].args[1] != "view" || calls[0].args[3] != "--repo" || calls[0].args[4] != "acme/repo" {
		t.Fatalf("unexpected ViewIssue args: %v", calls[0].args)
	}
	if calls[1].args[0] != "issue" || calls[1].args[1] != "comment" || calls[1].args[2] != "42" {
		t.Fatalf("unexpected CommentIssue args: %v", calls[1].args)
	}
	if calls[2].args[0] != "pr" || calls[2].args[1] != "create" {
		t.Fatalf("unexpected CreatePR args: %v", calls[2].args)
	}
	if calls[3].args[0] != "pr" || calls[3].args[1] != "comment" || calls[3].args[2] != prURL {
		t.Fatalf("unexpected CommentPR args: %v", calls[3].args)
	}
}

func TestUploadScreenshotsToGist(t *testing.T) {
	evDir := t.TempDir()
	imgPath := filepath.Join(evDir, "01-desktop.png")
	if err := os.WriteFile(imgPath, []byte("fake-png-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	c := NewWithExec(func(ctx context.Context, dir, name string, args ...string) (string, error) {
		if name == "gh" && len(args) >= 2 && args[0] == "gist" && args[1] == "create" {
			return "https://gist.github.com/The-darknova/gist123\n", nil
		}
		if name == "git" && len(args) >= 1 && args[0] == "clone" {
			cloneDir := args[2]
			return "", os.MkdirAll(cloneDir, 0o755)
		}
		if name == "git" && len(args) >= 1 && args[0] == "rev-parse" {
			return "deadbeef123456\n", nil
		}
		return "", nil
	})

	gistURL, imgs, err := c.UploadScreenshotsToGist(context.Background(), "t-1", evDir, []proof.ScreenshotEntry{
		{Name: "Desktop", Path: "01-desktop.png", SHA256: "abc", Note: "Home"},
	})
	if err != nil {
		t.Fatalf("UploadScreenshotsToGist error: %v", err)
	}
	if gistURL != "https://gist.github.com/The-darknova/gist123" {
		t.Fatalf("unexpected gistURL: %q", gistURL)
	}
	if len(imgs) != 1 || imgs[0].RawURL != fmt.Sprintf("https://gist.githubusercontent.com/The-darknova/gist123/raw/deadbeef123456/01-desktop.png") {
		t.Fatalf("unexpected uploaded images: %+v", imgs)
	}
}
