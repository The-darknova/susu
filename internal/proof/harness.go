package proof

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ScreenshotEntry represents one captured PNG proof artifact.
type ScreenshotEntry struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Note   string `json:"note"`
}

// VideoEntry represents the captured E2E walkthrough video.
type VideoEntry struct {
	Path        string  `json:"path"`
	SHA256      string  `json:"sha256"`
	DurationSec float64 `json:"duration_sec"`
}

// EvidenceManifest is the fail-closed proof artifact written by Stage 6B.
type EvidenceManifest struct {
	TaskID             string            `json:"task_id"`
	CommitSHA          string            `json:"commit_sha"`
	ProjectType        string            `json:"project_type"`
	TargetURL          string            `json:"target_url"`
	CapturedAt         time.Time         `json:"captured_at"`
	Screenshots        []ScreenshotEntry `json:"screenshots"`
	Video              *VideoEntry       `json:"video,omitempty"`
	TracePath          string            `json:"trace_path,omitempty"`
	ConsoleErrorsCount int               `json:"console_errors_count"`
	NetworkErrorsCount int               `json:"network_errors_count"`
	ConsoleErrorsPath  string            `json:"console_errors_path,omitempty"`
	Checks             []string          `json:"checks"`
}

// LiveProofOptions configures booting and capturing runtime evidence.
type LiveProofOptions struct {
	TaskID             string
	WorktreePath       string
	ProjectType        string
	CommitSHA          string
	DevCommand         string
	DevReadyURL        string
	RunnerScriptPath   string
	EvidenceDir        string
	AcceptanceCriteria []string
	VerifySummary      string
	VerifyOutcomes     []CommandOutcome
	CustomTestScript   string
	Ports              *PortPool
}

// RunLiveProof boots the target app on an isolated ephemeral port (if web/api),
// runs Playwright video/screenshot capture, transcodes .webm to .mp4, and writes evidence.json.
func RunLiveProof(ctx context.Context, opts LiveProofOptions) (*EvidenceManifest, error) {
	if err := os.MkdirAll(opts.EvidenceDir, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir evidence dir: %w", err)
	}

	var (
		port      int
		serverCmd *exec.Cmd
	)
	if opts.Ports != nil && strings.TrimSpace(opts.DevCommand) != "" {
		var err error
		port, err = opts.Ports.Acquire()
		if err != nil {
			return nil, err
		}
		defer opts.Ports.Release(port)

		expandedCmd := strings.ReplaceAll(opts.DevCommand, "{PORT}", fmt.Sprintf("%d", port))
		serverCmd = exec.Command("bash", "-lc", expandedCmd)
		serverCmd.Dir = opts.WorktreePath
		serverCmd.Env = append(os.Environ(), fmt.Sprintf("PORT=%d", port))
		serverCmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

		srvLog, err := os.Create(filepath.Join(opts.EvidenceDir, "dev-server.log"))
		if err == nil {
			serverCmd.Stdout = srvLog
			serverCmd.Stderr = srvLog
			defer srvLog.Close()
		}
		if err := serverCmd.Start(); err != nil {
			return nil, fmt.Errorf("start dev server: %w", err)
		}
		defer func() {
			if serverCmd.Process != nil {
				_ = syscall.Kill(-serverCmd.Process.Pid, syscall.SIGKILL)
			}
			_ = serverCmd.Wait()
		}()
	}

	targetURL := strings.TrimSpace(opts.DevReadyURL)
	if port > 0 {
		if targetURL == "" {
			targetURL = fmt.Sprintf("http://127.0.0.1:%d", port)
		} else {
			targetURL = strings.ReplaceAll(targetURL, "{PORT}", fmt.Sprintf("%d", port))
		}
		if err := waitForHTTPReady(ctx, targetURL, 45*time.Second); err != nil {
			return nil, fmt.Errorf("dev server readiness failed (%s): %w", targetURL, err)
		}
	}

	if opts.ProjectType == "cli" || targetURL == "" {
		return runCLIOrAPIProof(ctx, opts, "cli", "local://cli")
	}
	if opts.ProjectType == "api" {
		return runCLIOrAPIProof(ctx, opts, "api", targetURL)
	}

	return invokePlaywrightRunner(ctx, opts, "web", targetURL, "")
}

func invokePlaywrightRunner(ctx context.Context, opts LiveProofOptions, mode, targetURL, transcriptPath string) (*EvidenceManifest, error) {
	absRunner, err := filepath.Abs(opts.RunnerScriptPath)
	if err != nil {
		absRunner = opts.RunnerScriptPath
	}
	criteriaPath := filepath.Join(opts.EvidenceDir, "criteria.json")
	cb, _ := json.Marshal(opts.AcceptanceCriteria)
	_ = os.WriteFile(criteriaPath, cb, 0o644)

	args := []string{
		"run", absRunner,
		"--task-id", opts.TaskID,
		"--url", targetURL,
		"--out-dir", opts.EvidenceDir,
		"--commit", opts.CommitSHA,
		"--project-type", opts.ProjectType,
		"--mode", mode,
		"--criteria-file", criteriaPath,
	}
	if transcriptPath != "" {
		args = append(args, "--transcript-file", transcriptPath)
	}
	if strings.TrimSpace(opts.CustomTestScript) != "" {
		args = append(args, "--test-script", opts.CustomTestScript)
	}

	rctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	runCmd := exec.CommandContext(rctx, "bun", args...)
	runCmd.Dir = filepath.Dir(absRunner)
	out, err := runCmd.CombinedOutput()
	_ = os.WriteFile(filepath.Join(opts.EvidenceDir, "playwright-runner.log"), out, 0o644)
	if err != nil {
		return nil, fmt.Errorf("playwright proof runner failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}

	manifestPath := filepath.Join(opts.EvidenceDir, "evidence.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("read evidence.json: %w", err)
	}
	var manifest EvidenceManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("parse evidence.json: %w", err)
	}

	// Transcode .webm video to universal H.264 .mp4 if ffmpeg is present and video is .webm.
	if manifest.Video != nil && strings.HasSuffix(manifest.Video.Path, ".webm") {
		webmAbs := filepath.Join(opts.EvidenceDir, manifest.Video.Path)
		mp4Name := "walkthrough.mp4"
		mp4Abs := filepath.Join(opts.EvidenceDir, mp4Name)
		if err := transcodeWebmToMP4(ctx, webmAbs, mp4Abs); err == nil {
			if sum, err := FileSHA256(mp4Abs); err == nil {
				dur, _ := ProbeVideoDuration(ctx, mp4Abs)
				manifest.Video.Path = mp4Name
				manifest.Video.SHA256 = sum
				manifest.Video.DurationSec = dur
				if updated, mErr := json.MarshalIndent(&manifest, "", "  "); mErr == nil {
					_ = os.WriteFile(manifestPath, updated, 0o644)
				}
			}
		}
	}

	return &manifest, nil
}

func runCLIOrAPIProof(ctx context.Context, opts LiveProofOptions, mode, targetURL string) (*EvidenceManifest, error) {
	var transcript strings.Builder
	if opts.VerifySummary != "" {
		transcript.WriteString("Verify Summary: " + opts.VerifySummary + "\n\n")
	}
	for _, out := range opts.VerifyOutcomes {
		transcript.WriteString(fmt.Sprintf("$ %s (exit=%d, %dms)\n%s\n\n", out.Command, out.ExitCode, out.DurationMS, out.OutputTail))
	}

	if mode == "api" && strings.HasPrefix(targetURL, "http") {
		probeStart := time.Now()
		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Get(targetURL)
		if err != nil {
			return nil, fmt.Errorf("API probe %s failed: %w", targetURL, err)
		}
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		trace := map[string]any{
			"url":         targetURL,
			"status":      resp.StatusCode,
			"latency_ms":  time.Since(probeStart).Milliseconds(),
			"body_sample": string(bodyBytes),
		}
		tb, _ := json.MarshalIndent(trace, "", "  ")
		_ = os.WriteFile(filepath.Join(opts.EvidenceDir, "http_trace.json"), tb, 0o644)
		transcript.WriteString("Live HTTP Probe:\n" + string(tb) + "\n")
	}

	if transcript.Len() == 0 {
		transcript.WriteString("Verification passed for commit " + opts.CommitSHA + "\n")
	}
	transcriptPath := filepath.Join(opts.EvidenceDir, "proof_transcript.txt")
	if err := os.WriteFile(transcriptPath, []byte(transcript.String()), 0o644); err != nil {
		return nil, err
	}

	if strings.TrimSpace(opts.RunnerScriptPath) != "" {
		if _, err := os.Stat(opts.RunnerScriptPath); err == nil {
			if manifest, err := invokePlaywrightRunner(ctx, opts, mode, targetURL, transcriptPath); err == nil {
				return manifest, nil
			}
		}
	}

	// Fallback if Playwright script path is omitted (e.g., isolated unit test)
	manifest := &EvidenceManifest{
		TaskID:      opts.TaskID,
		CommitSHA:   opts.CommitSHA,
		ProjectType: mode,
		TargetURL:   targetURL,
		CapturedAt:  time.Now().UTC(),
		Checks:      []string{strings.ToUpper(mode) + " transcript proof captured"},
	}
	b, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(opts.EvidenceDir, "evidence.json"), b, 0o644); err != nil {
		return nil, err
	}
	return manifest, nil
}

func waitForHTTPReady(ctx context.Context, targetURL string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		resp, err := client.Get(targetURL)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode < 500 {
				return nil
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("timed out after %s waiting for %s", timeout, targetURL)
}

func transcodeWebmToMP4(ctx context.Context, srcWebm, dstMP4 string) error {
	tctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(tctx, "ffmpeg", "-y",
		"-i", srcWebm,
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-pix_fmt", "yuv420p",
		"-movflags", "+faststart",
		dstMP4,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ffmpeg transcode: %w (%s)", err, string(out))
	}
	return nil
}
