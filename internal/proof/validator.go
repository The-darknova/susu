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
