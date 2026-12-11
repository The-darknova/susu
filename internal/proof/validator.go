package proof

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ValidateEvidence performs fail-closed verification of the EvidenceManifest on disk.
// It rejects stale commits, tampered/missing media files, zero-duration videos, or browser console errors.
func ValidateEvidence(ctx context.Context, evidenceDir, expectedHeadSHA, projectType string) (*EvidenceManifest, error) {
	manifestPath := filepath.Join(evidenceDir, "evidence.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("missing evidence manifest: %w", err)
	}

	var m EvidenceManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("corrupt evidence manifest: %w", err)
	}

	if strings.TrimSpace(expectedHeadSHA) == "" || m.CommitSHA != expectedHeadSHA {
		return nil, fmt.Errorf("stale evidence: manifest commit_sha=%q does not match HEAD=%q", m.CommitSHA, expectedHeadSHA)
	}

	// Verify every declared screenshot exists and matches its SHA-256 digest.
	for _, sc := range m.Screenshots {
		if strings.Contains(sc.Path, "..") {
			return nil, fmt.Errorf("invalid screenshot path: %s", sc.Path)
		}
		abs := filepath.Join(evidenceDir, sc.Path)
		actual, err := FileSHA256(abs)
		if err != nil {
			return nil, fmt.Errorf("missing screenshot %s: %w", sc.Path, err)
		}
		if sc.SHA256 == "" || actual != sc.SHA256 {
			return nil, fmt.Errorf("screenshot %s sha256 mismatch", sc.Path)
		}
	}

	if m.Video != nil && m.Video.Path != "" {
		if strings.Contains(m.Video.Path, "..") {
			return nil, fmt.Errorf("invalid video path: %s", m.Video.Path)
		}
		vidAbs := filepath.Join(evidenceDir, m.Video.Path)
		actual, err := FileSHA256(vidAbs)
		if err != nil {
			return nil, fmt.Errorf("missing video %s: %w", m.Video.Path, err)
		}
		if m.Video.SHA256 == "" || actual != m.Video.SHA256 {
			return nil, fmt.Errorf("video %s sha256 mismatch", m.Video.Path)
		}
		dur, err := ProbeVideoDuration(ctx, vidAbs)
		if err != nil {
			return nil, fmt.Errorf("ffprobe failed on %s: %w", m.Video.Path, err)
		}
		if dur <= 0 {
			return nil, fmt.Errorf("video %s has non-positive duration %.2fs", m.Video.Path, dur)
		}
		m.Video.DurationSec = dur
	}

	// Strict web requirements: at least 1 screenshot, a verified video, and 0 console/5xx errors.
	if projectType == "web" {
		if len(m.Screenshots) == 0 {
			return nil, errors.New("web project requires at least 1 screenshot in evidence")
		}
		if m.Video == nil || m.Video.Path == "" {
			return nil, errors.New("web project requires a recorded walkthrough video")
		}
		if m.ConsoleErrorsCount > 0 {
			return nil, fmt.Errorf("web evidence recorded %d browser console error(s)", m.ConsoleErrorsCount)
		}
		if m.NetworkErrorsCount > 0 {
			return nil, fmt.Errorf("web evidence recorded %d HTTP 5xx network error(s)", m.NetworkErrorsCount)
		}
	}

	return &m, nil
}

// WriteKindEvidence atomically writes a polymorphic EvidenceManifest to evidence.json.
func WriteKindEvidence(evidenceDir string, manifest *EvidenceManifest) error {
	if manifest == nil {
		return errors.New("manifest is nil")
	}
	if err := os.MkdirAll(evidenceDir, 0o755); err != nil {
		return fmt.Errorf("mkdir evidence dir: %w", err)
	}
	if manifest.CapturedAt.IsZero() {
		manifest.CapturedAt = time.Now().UTC()
	}
	b, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(evidenceDir, "evidence.json"), b, 0o644)
}

// ValidateEvidenceByKind runs fail-closed validation tailored to each TaskKind.
// For coding (or empty kind), it delegates directly to ValidateEvidence.
func ValidateEvidenceByKind(ctx context.Context, kind, evidenceDir, expectedHeadSHA, projectType string) (*EvidenceManifest, error) {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" || k == "coding" {
		return ValidateEvidence(ctx, evidenceDir, expectedHeadSHA, projectType)
	}

	manifestPath := filepath.Join(evidenceDir, "evidence.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("missing evidence manifest: %w", err)
	}
	var m EvidenceManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("corrupt evidence manifest: %w", err)
	}

	if err := verifyArtifactHashes(evidenceDir, m.ArtifactHashes); err != nil {
		return nil, err
	}

	switch k {
	case "quick":
		if strings.TrimSpace(m.ResultMarkdown) == "" && strings.TrimSpace(m.Summary) == "" {
			return nil, errors.New("quick task evidence requires non-empty result_markdown or summary")
		}
	case "research":
		if strings.TrimSpace(m.ResultMarkdown) == "" {
			return nil, errors.New("research task evidence requires non-empty result_markdown")
		}
	case "docs":
		if strings.TrimSpace(m.ResultMarkdown) == "" && len(m.ArtifactHashes) == 0 {
			return nil, errors.New("docs task evidence requires result_markdown or verified artifact_hashes")
		}
	case "system_ops":
		if strings.TrimSpace(m.ResultMarkdown) == "" {
			return nil, errors.New("system_ops task evidence requires non-empty diagnosis/resolution result_markdown")
		}
		if len(m.CommandsRun) == 0 && len(m.ProposedActions) == 0 {
			return nil, errors.New("system_ops task evidence requires commands_run or proposed_actions")
		}
		if len(m.ProposedActions) == 0 {
			for _, out := range m.TerminalOutputs {
				if out.ExitCode != 0 {
					return nil, fmt.Errorf("system_ops verification command %q exited with code %d", out.Command, out.ExitCode)
				}
			}
		}
	default:
		return nil, fmt.Errorf("unknown task_kind %q for evidence validation", kind)
	}

	return &m, nil
}

func verifyArtifactHashes(evidenceDir string, hashes map[string]string) error {
	for rawPath, expected := range hashes {
		if strings.Contains(rawPath, "..") {
			return fmt.Errorf("invalid artifact path: %s", rawPath)
		}
		if strings.TrimSpace(expected) == "" {
			return fmt.Errorf("artifact %s missing sha256 digest", rawPath)
		}
		target := rawPath
		if !filepath.IsAbs(target) {
			target = filepath.Join(evidenceDir, rawPath)
		}
		actual, err := FileSHA256(target)
		if err != nil {
			return fmt.Errorf("missing artifact %s: %w", rawPath, err)
		}
		if actual != expected {
			return fmt.Errorf("artifact %s sha256 mismatch", rawPath)
		}
	}
	return nil
}

// FileSHA256 returns the hex SHA-256 checksum of a file.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// IngestStagedEvidence copies allowed media and log files written by a sandboxed LIVE_PROOF
// auditor in stagingDir into evidenceDir before RegisterAdditionalEvidence and ValidateEvidence run.
func IngestStagedEvidence(stagingDir, evidenceDir string) error {
	if strings.TrimSpace(stagingDir) == "" {
		return nil
	}
	entries, err := os.ReadDir(stagingDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(evidenceDir, 0o755); err != nil {
		return err
	}

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, ".") || name == "evidence.json" || strings.Contains(name, "/") || strings.Contains(name, "..") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		switch ext {
		case ".png", ".jpg", ".jpeg", ".webp", ".mp4", ".webm", ".txt", ".log":
		default:
			continue
		}

		srcPath := filepath.Join(stagingDir, name)
		dstPath := filepath.Join(evidenceDir, name)
		if err := copyFileRegular(srcPath, dstPath); err != nil {
			return err
		}
	}
	return nil
}

func copyFileRegular(srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	return dst.Close()
}

// UpdateEvidenceNarrative attaches a natural language summary and deterministic terminal test outputs
// to evidence.json and writes terminal_outputs.txt in evidenceDir.
func UpdateEvidenceNarrative(evidenceDir, summary, verifySummary string, outcomes []CommandOutcome) error {
	manifestPath := filepath.Join(evidenceDir, "evidence.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	var m EvidenceManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}

	if trimmed := strings.TrimSpace(summary); trimmed != "" {
		m.Summary = trimmed
	}
	if verifySummary != "" || len(outcomes) > 0 {
		m.VerifySummary = verifySummary
		m.TerminalOutputs = outcomes
		if err := writeTerminalOutputsFile(evidenceDir, verifySummary, outcomes); err != nil {
			return err
		}
	}

	updated, err := json.MarshalIndent(&m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(manifestPath, updated, 0o644)
}

// RegisterAdditionalEvidence scans evidenceDir for any feature-proof screenshots
// (*.png, *.jpg, *.jpeg, *.webp) or feature-walkthrough.(mp4|webm) saved during LIVE_PROOF
// and registers their SHA-256 digests into evidence.json so ValidateEvidence accepts them.
func RegisterAdditionalEvidence(ctx context.Context, evidenceDir string) error {
	manifestPath := filepath.Join(evidenceDir, "evidence.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	var m EvidenceManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}

	known := make(map[string]bool, len(m.Screenshots))
	for _, sc := range m.Screenshots {
		known[sc.Path] = true
	}

	entries, err := os.ReadDir(evidenceDir)
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	changed := false
	for _, name := range names {
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".png" && ext != ".jpg" && ext != ".jpeg" && ext != ".webp" {
			continue
		}
		if known[name] {
			continue
		}
		sum, err := FileSHA256(filepath.Join(evidenceDir, name))
		if err != nil {
			continue
		}
		base := strings.TrimSuffix(name, filepath.Ext(name))
		note := "Feature proof: " + strings.NewReplacer("-", " ", "_", " ").Replace(base)
		m.Screenshots = append(m.Screenshots, ScreenshotEntry{
			Name:   base,
			Path:   name,
			SHA256: sum,
			Note:   note,
		})
		known[name] = true
		changed = true
	}

	featureMP4 := filepath.Join(evidenceDir, "feature-walkthrough.mp4")
	featureWebm := filepath.Join(evidenceDir, "feature-walkthrough.webm")
	if _, err := os.Stat(featureMP4); os.IsNotExist(err) {
		if _, wErr := os.Stat(featureWebm); wErr == nil {
			_ = transcodeWebmToMP4(ctx, featureWebm, featureMP4)
		}
	}
	if _, err := os.Stat(featureMP4); err == nil {
		if sum, err := FileSHA256(featureMP4); err == nil {
			if dur, dErr := ProbeVideoDuration(ctx, featureMP4); dErr == nil && dur > 0 {
				m.Video = &VideoEntry{
					Path:        "feature-walkthrough.mp4",
					SHA256:      sum,
					DurationSec: dur,
				}
				changed = true
			}
		}
	}

	if !changed {
		return nil
	}
	updated, err := json.MarshalIndent(&m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(manifestPath, updated, 0o644)
}

// ProbeVideoDuration checks a video's duration in seconds using ffprobe.
func ProbeVideoDuration(ctx context.Context, path string) (float64, error) {
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, "ffprobe",
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		path,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	val, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		return 0, fmt.Errorf("parse ffprobe duration %q: %w", strings.TrimSpace(string(out)), err)
	}
	return val, nil
}
