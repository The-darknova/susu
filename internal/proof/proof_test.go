package proof

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func createTestMedia(t *testing.T, dir string) (pngSHA, mp4SHA string) {
	t.Helper()
	pngPath := filepath.Join(dir, "desktop.png")
	mp4Path := filepath.Join(dir, "walkthrough.mp4")

	// Generate a 1-second synthetic video and single PNG frame using ffmpeg.
	c1 := exec.Command("ffmpeg", "-y", "-f", "lavfi", "-i", "color=c=blue:s=320x240:d=1", "-frames:v", "1", pngPath)
	if out, err := c1.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg png: %v (%s)", err, string(out))
	}
	c2 := exec.Command("ffmpeg", "-y", "-f", "lavfi", "-i", "color=c=blue:s=320x240:d=1", "-c:v", "libx264", "-pix_fmt", "yuv420p", mp4Path)
	if out, err := c2.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg mp4: %v (%s)", err, string(out))
	}

	var err error
	pngSHA, err = FileSHA256(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	mp4SHA, err = FileSHA256(mp4Path)
	if err != nil {
		t.Fatal(err)
	}
	return pngSHA, mp4SHA
}

func TestValidateEvidenceFailClosed(t *testing.T) {
	dir := t.TempDir()
	pngSHA, mp4SHA := createTestMedia(t, dir)

	manifest := EvidenceManifest{
		TaskID:      "t-1",
		CommitSHA:   "deadbeef1234",
		ProjectType: "web",
		TargetURL:   "http://127.0.0.1:4400",
		CapturedAt:  time.Now().UTC(),
		Screenshots: []ScreenshotEntry{
			{Name: "desktop", Path: "desktop.png", SHA256: pngSHA, Note: "Desktop view"},
		},
		Video: &VideoEntry{
			Path:   "walkthrough.mp4",
			SHA256: mp4SHA,
		},
		ConsoleErrorsCount: 0,
		NetworkErrorsCount: 0,
	}

	writeManifest := func(m EvidenceManifest) {
		b, _ := json.MarshalIndent(m, "", "  ")
		if err := os.WriteFile(filepath.Join(dir, "evidence.json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Positive case
	writeManifest(manifest)
	got, err := ValidateEvidence(context.Background(), dir, "deadbeef1234", "web")
	if err != nil {
		t.Fatalf("expected valid evidence to pass, got: %v", err)
	}
	if got.Video.DurationSec <= 0 {
		t.Fatalf("expected positive video duration, got %f", got.Video.DurationSec)
	}

	// Negative 1: Stale commit SHA
	if _, err := ValidateEvidence(context.Background(), dir, "different_sha", "web"); err == nil {
		t.Fatalf("expected stale commit_sha to fail")
	}

	// Negative 2: Console errors present
	badConsole := manifest
	badConsole.ConsoleErrorsCount = 2
	writeManifest(badConsole)
	if _, err := ValidateEvidence(context.Background(), dir, "deadbeef1234", "web"); err == nil {
		t.Fatalf("expected console errors to fail validation")
	}

	// Negative 3: Missing video for web project
	noVideo := manifest
	noVideo.Video = nil
	writeManifest(noVideo)
	if _, err := ValidateEvidence(context.Background(), dir, "deadbeef1234", "web"); err == nil {
		t.Fatalf("expected missing video to fail for web project")
	}
}

func TestRunCLIProofWithPlaywrightTranscript(t *testing.T) {
	runner := filepath.Join("..", "..", "runners", "playwright-proof.ts")
	if _, err := os.Stat(runner); err != nil {
		t.Skip("playwright runner not found relative to package")
	}
	evDir := t.TempDir()
	manifest, err := RunLiveProof(context.Background(), LiveProofOptions{
		TaskID:             "t-cli-proof",
		ProjectType:        "cli",
		CommitSHA:          "cafebabe1234",
		RunnerScriptPath:   runner,
		EvidenceDir:        evDir,
		AcceptanceCriteria: []string{"CLI exits 0 and prints OK"},
		VerifySummary:      "All 1 verify command(s) passed",
		VerifyOutcomes: []CommandOutcome{
			{Command: "echo OK", ExitCode: 0, DurationMS: 12, OutputTail: "OK"},
		},
	})
	if err != nil {
		t.Fatalf("RunLiveProof cli failed: %v", err)
	}
	if len(manifest.Screenshots) == 0 || manifest.Video == nil || manifest.Video.DurationSec <= 0 {
		t.Fatalf("expected screenshot + positive duration mp4 video for CLI proof, got %+v", manifest)
	}
	if _, err := ValidateEvidence(context.Background(), evDir, "cafebabe1234", "cli"); err != nil {
		t.Fatalf("ValidateEvidence cli failed: %v", err)
	}
}

func TestRegisterAdditionalEvidence(t *testing.T) {
	dir := t.TempDir()
	pngSHA, mp4SHA := createTestMedia(t, dir)

	manifest := EvidenceManifest{
		TaskID:      "t-extra",
		CommitSHA:   "deadbeef1234",
		ProjectType: "web",
		TargetURL:   "http://127.0.0.1:4400",
		CapturedAt:  time.Now().UTC(),
		Screenshots: []ScreenshotEntry{
			{Name: "desktop", Path: "desktop.png", SHA256: pngSHA, Note: "Desktop view"},
		},
		Video: &VideoEntry{
			Path:   "walkthrough.mp4",
			SHA256: mp4SHA,
		},
	}
	b, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "evidence.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate the LIVE_PROOF agent saving an extra feature-proof screenshot.
	extraPNG := filepath.Join(dir, "03-white-theme.png")
	c := exec.Command("ffmpeg", "-y", "-f", "lavfi", "-i", "color=c=white:s=320x240:d=1", "-frames:v", "1", extraPNG)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg extra png: %v (%s)", err, string(out))
	}

	if err := RegisterAdditionalEvidence(context.Background(), dir); err != nil {
		t.Fatalf("RegisterAdditionalEvidence: %v", err)
	}
	got, err := ValidateEvidence(context.Background(), dir, "deadbeef1234", "web")
	if err != nil {
		t.Fatalf("ValidateEvidence after register failed: %v", err)
	}
	if len(got.Screenshots) != 2 || got.Screenshots[1].Path != "03-white-theme.png" {
		t.Fatalf("expected 03-white-theme.png registered, got %+v", got.Screenshots)
	}
}

func TestIngestStagedEvidenceAndNarrative(t *testing.T) {
	evDir := t.TempDir()
	stagingDir := t.TempDir()
	pngSHA, mp4SHA := createTestMedia(t, evDir)

	manifest := EvidenceManifest{
		TaskID:      "t-staged",
		CommitSHA:   "deadbeef1234",
		ProjectType: "web",
		TargetURL:   "http://127.0.0.1:4400",
		CapturedAt:  time.Now().UTC(),
		Screenshots: []ScreenshotEntry{
			{Name: "desktop", Path: "desktop.png", SHA256: pngSHA, Note: "Desktop view"},
		},
		Video: &VideoEntry{
			Path:   "walkthrough.mp4",
			SHA256: mp4SHA,
		},
	}
	b, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(evDir, "evidence.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate sandboxed auditor writing feature-proof screenshot, log, and disallowed files into stagingDir.
	stagedPNG := filepath.Join(stagingDir, "03-feature-proof.png")
	c := exec.Command("ffmpeg", "-y", "-f", "lavfi", "-i", "color=c=green:s=320x240:d=1", "-frames:v", "1", stagedPNG)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg staged png: %v (%s)", err, string(out))
	}
	if err := os.WriteFile(filepath.Join(stagingDir, "audit-notes.txt"), []byte("curl -I OK"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Dotfiles and evidence.json in staging must be ignored.
	if err := os.WriteFile(filepath.Join(stagingDir, ".hidden.png"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagingDir, "evidence.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := IngestStagedEvidence(stagingDir, evDir); err != nil {
		t.Fatalf("IngestStagedEvidence: %v", err)
	}
	if _, err := os.Stat(filepath.Join(evDir, ".hidden.png")); !os.IsNotExist(err) {
		t.Fatalf("expected dotfile in staging to be ignored")
	}
	if _, err := os.Stat(filepath.Join(evDir, "audit-notes.txt")); err != nil {
		t.Fatalf("expected audit-notes.txt copied to evidenceDir: %v", err)
	}

	if err := RegisterAdditionalEvidence(context.Background(), evDir); err != nil {
		t.Fatalf("RegisterAdditionalEvidence: %v", err)
	}

	outcomes := []CommandOutcome{
		{Command: "npm test", ExitCode: 0, DurationMS: 420, OutputTail: "12 tests passed"},
	}
	if err := UpdateEvidenceNarrative(evDir, "Verified header fix end-to-end with 200 OK responses.", "All 1 verify command(s) passed", outcomes); err != nil {
		t.Fatalf("UpdateEvidenceNarrative: %v", err)
	}
	if _, err := os.Stat(filepath.Join(evDir, "terminal_outputs.txt")); err != nil {
		t.Fatalf("expected terminal_outputs.txt created: %v", err)
	}

	got, err := ValidateEvidence(context.Background(), evDir, "deadbeef1234", "web")
	if err != nil {
		t.Fatalf("ValidateEvidence failed: %v", err)
	}
	if got.Summary != "Verified header fix end-to-end with 200 OK responses." {
		t.Fatalf("unexpected Summary: %q", got.Summary)
	}
	if got.VerifySummary != "All 1 verify command(s) passed" {
		t.Fatalf("unexpected VerifySummary: %q", got.VerifySummary)
	}
	if len(got.TerminalOutputs) != 1 || got.TerminalOutputs[0].OutputTail != "12 tests passed" {
		t.Fatalf("unexpected TerminalOutputs: %+v", got.TerminalOutputs)
	}
	if len(got.Screenshots) != 2 || got.Screenshots[1].Path != "03-feature-proof.png" {
		t.Fatalf("expected 03-feature-proof.png registered, got %+v", got.Screenshots)
	}
}

func TestValidateEvidenceByKind(t *testing.T) {
	ctx := context.Background()

	// quick: passes with result_markdown, fails when empty
	quickDir := t.TempDir()
	if err := WriteKindEvidence(quickDir, &EvidenceManifest{
		TaskID:         "t-q",
		TaskKind:       "quick",
		ResultMarkdown: "Paris is 14C and sunny.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateEvidenceByKind(ctx, "quick", quickDir, "", ""); err != nil {
		t.Fatalf("expected quick evidence to pass: %v", err)
	}
	_ = WriteKindEvidence(quickDir, &EvidenceManifest{TaskID: "t-q", TaskKind: "quick"})
	if _, err := ValidateEvidenceByKind(ctx, "quick", quickDir, "", ""); err == nil {
		t.Fatalf("expected empty quick evidence to fail")
	}

	// research: requires result_markdown
	resDir := t.TempDir()
	_ = WriteKindEvidence(resDir, &EvidenceManifest{
		TaskID:         "t-r",
		TaskKind:       "research",
		ResultMarkdown: "## Comparison\n...",
		Sources:        []string{"https://example.com"},
	})
	if _, err := ValidateEvidenceByKind(ctx, "research", resDir, "", ""); err != nil {
		t.Fatalf("expected research evidence to pass: %v", err)
	}

	// docs: verifies artifact_hashes fail-closed
	docsDir := t.TempDir()
	docFile := filepath.Join(docsDir, "guide.md")
	if err := os.WriteFile(docFile, []byte("# Guide\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum, err := FileSHA256(docFile)
	if err != nil {
		t.Fatal(err)
	}
	_ = WriteKindEvidence(docsDir, &EvidenceManifest{
		TaskID:         "t-d",
		TaskKind:       "docs",
		ResultMarkdown: "Wrote guide.md",
		ArtifactHashes: map[string]string{"guide.md": sum},
	})
	if _, err := ValidateEvidenceByKind(ctx, "docs", docsDir, "", ""); err != nil {
		t.Fatalf("expected docs evidence to pass: %v", err)
	}
	_ = os.WriteFile(docFile, []byte("# Tampered\n"), 0o644)
	if _, err := ValidateEvidenceByKind(ctx, "docs", docsDir, "", ""); err == nil {
		t.Fatalf("expected tampered docs artifact sha256 mismatch to fail")
	}

	// system_ops: requires commands_run or proposed_actions
	sysDir := t.TempDir()
	_ = WriteKindEvidence(sysDir, &EvidenceManifest{
		TaskID:         "t-s",
		TaskKind:       "system_ops",
		ResultMarkdown: "Docker socket permission issue diagnosed.",
	})
	if _, err := ValidateEvidenceByKind(ctx, "system_ops", sysDir, "", ""); err == nil {
		t.Fatalf("expected system_ops without commands_run or proposed_actions to fail")
	}
	_ = WriteKindEvidence(sysDir, &EvidenceManifest{
		TaskID:         "t-s",
		TaskKind:       "system_ops",
		ResultMarkdown: "Docker socket permission issue diagnosed.",
		ProposedActions: []ProposedActionEvidence{
			{ID: "act-1", Command: "systemctl restart docker", Rationale: "Restart daemon", Risk: "privileged", Status: "pending"},
		},
	})
	if _, err := ValidateEvidenceByKind(ctx, "system_ops", sysDir, "", ""); err != nil {
		t.Fatalf("expected system_ops with proposed_actions to pass: %v", err)
	}
}
