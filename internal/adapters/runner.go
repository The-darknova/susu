package adapters

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/danny/agent-factory/internal/store"
)

// Run executes any configured CLI coding agent headlessly with structured JSON schema output,
// NDJSON/plain streaming, and an activity-based idle watchdog.
func Run(ctx context.Context, req RunRequest) (*RunResult, error) {
	if req.LogDir == "" {
		home, _ := os.UserHomeDir()
		req.LogDir = filepath.Join(home, ".local", "share", "agent-factory", "logs")
	}
	if err := os.MkdirAll(req.LogDir, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir log dir: %w", err)
	}

	stamp := time.Now().UTC().Format("20060102-150405")
	logPath := filepath.Join(req.LogDir, fmt.Sprintf("%s-%s-%s.jsonl", req.TaskID, strings.ToLower(req.Stage), stamp))

	var schemaPath string
	if strings.TrimSpace(req.SchemaJSON) != "" {
		sf, err := os.CreateTemp("", "factory-schema-*.json")
		if err != nil {
			return nil, fmt.Errorf("create schema temp file: %w", err)
		}
		schemaPath = sf.Name()
		_, _ = sf.WriteString(req.SchemaJSON)
		_ = sf.Close()
		defer os.Remove(schemaPath)
	}

	timeoutDur := req.TimeoutDuration
	if timeoutDur == "" {
		timeoutDur = "20m"
	}
	parsedHard, err := time.ParseDuration(timeoutDur)
	if err != nil {
		parsedHard = 20 * time.Minute
	}

	idleDurStr := req.IdleTimeoutDuration
	if idleDurStr == "" {
		idleDurStr = "4m"
	}
	parsedIdle, err := time.ParseDuration(idleDurStr)
	if err != nil {
		parsedIdle = 4 * time.Minute
	}

	cmd, err := BuildVendorCommand(req, schemaPath)
	if err != nil {
		return nil, err
	}

	logFile, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	defer logFile.Close()

	lines, exitCode, elapsed, idleTripped, waitErr := execWithWatchdog(ctx, cmd, parsedHard+30*time.Second, parsedIdle, logFile, req.OnLine)
	rawText := strings.Join(lines, "\n")
	extracted := ExtractResultJSON(lines)

	res := &RunResult{
		ExitCode:   exitCode,
		DurationMS: elapsed,
		RawLogPath: logPath,
		ResultJSON: extracted,
		RawText:    rawText,
	}
	if idleTripped {
		return res, fmt.Errorf("%s killed by idle watchdog after %s of inactivity (log: %s)", req.Vendor, idleDurStr, logPath)
	}
	if waitErr != nil || exitCode != 0 {
		return res, fmt.Errorf("%s exited with code %d (log: %s)", req.Vendor, exitCode, logPath)
	}
	if extracted == "" {
		return res, fmt.Errorf("%s returned no valid structured JSON payload (log: %s)", req.Vendor, logPath)
	}
	return res, nil
}

// BuildVendorCommand constructs an exec.Cmd from either a configured VendorBin/VendorArgs template
// or built-in defaults for agy/grok.
func BuildVendorCommand(req RunRequest, schemaPath string) (*exec.Cmd, error) {
	timeoutDur := req.TimeoutDuration
	if timeoutDur == "" {
		timeoutDur = "20m"
	}
	maxTurns := req.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 20
	}

	bin := strings.TrimSpace(req.VendorBin)
	argTemplates := req.VendorArgs
	schemaFlag := strings.TrimSpace(req.SchemaFlag)
	schemaMode := strings.ToLower(strings.TrimSpace(req.SchemaMode))

	if bin == "" {
		switch req.Vendor {
		case store.AgentAgy:
			bin = "agy"
			argTemplates = []string{"-p", "{PROMPT}", "--model", "{MODEL}", "--output-format", "stream-json", "--print-timeout", "{TIMEOUT}", "--sandbox", "--dangerously-skip-permissions"}
			schemaFlag = "--json-schema"
			schemaMode = "file"
		case store.AgentGrok:
			bin = "grok"
			argTemplates = []string{"-p", "{PROMPT}", "-m", "{MODEL}", "--output-format", "stream-json", "--max-turns", "{MAX_TURNS}", "--sandbox", "enabled", "--always-approve", "--cwd", "{WORKDIR}"}
			schemaFlag = ""
			schemaMode = "prompt"
		default:
			return nil, fmt.Errorf("vendor %q has no bin template configured in stages.yaml", req.Vendor)
		}
	}
	if schemaMode == "" {
		if schemaFlag != "" {
			schemaMode = "inline"
		} else {
			schemaMode = "prompt"
		}
	}

	prompt := req.Prompt
	if strings.TrimSpace(req.SchemaJSON) != "" && (schemaMode == "prompt" || schemaFlag == "") {
		prompt = prompt + "\n\nCRITICAL OUTPUT FORMAT:\nReturn ONLY a single valid JSON object (wrapped in ```json ... ``` or raw JSON) strictly conforming to this JSON Schema:\n" + req.SchemaJSON
	}

	replacer := strings.NewReplacer(
		"{PROMPT}", prompt,
		"{MODEL}", req.Model,
		"{WORKDIR}", req.WorkDir,
		"{MAX_TURNS}", fmt.Sprintf("%d", maxTurns),
		"{TIMEOUT}", timeoutDur,
		"{SCHEMA_FILE}", schemaPath,
		"{SCHEMA_JSON}", req.SchemaJSON,
	)

	args := make([]string, 0, len(argTemplates)+2)
	for _, tmpl := range argTemplates {
		args = append(args, replacer.Replace(tmpl))
	}

	if strings.TrimSpace(req.SchemaJSON) != "" && schemaFlag != "" {
		switch schemaMode {
		case "file":
			if schemaPath != "" {
				args = append(args, schemaFlag, schemaPath)
			}
		case "inline":
			args = append(args, schemaFlag, req.SchemaJSON)
		}
	}

	cmd := exec.Command(bin, args...)
	cmd.Dir = req.WorkDir
	if len(req.VendorEnv) > 0 {
		env := os.Environ()
		for k, v := range req.VendorEnv {
			env = append(env, k+"="+v)
		}
		cmd.Env = env
	}
	return cmd, nil
}

// execWithWatchdog runs cmd in its own process group, killing the group on hard timeout,
// context cancellation, or when no stdout/stderr line arrives for idleTimeout.
func execWithWatchdog(ctx context.Context, cmd *exec.Cmd, hardTimeout, idleTimeout time.Duration, logWriter io.Writer, onLine func(string)) (lines []string, exitCode int, elapsedMS int64, idleTripped bool, err error) {
	if hardTimeout <= 0 {
		hardTimeout = 20 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, hardTimeout)
	defer cancel()

	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, 1, 0, false, err
	}
	cmd.Stderr = cmd.Stdout

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, 1, 0, false, err
	}

	var lastActivity atomic.Int64
	lastActivity.Store(time.Now().UnixNano())

	var idleFlag atomic.Bool
	done := make(chan struct{})
	var wg sync.WaitGroup

	// Process-group killer on context cancel (hard timeout, idle trip, or parent cancel).
	wg.Add(1)
	go func() {
		defer wg.Done()
		select {
		case <-runCtx.Done():
			if cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		case <-done:
		}
	}()

	// Activity watchdog: only fires if process goes completely silent for idleTimeout.
	if idleTimeout > 0 {
		tickInterval := idleTimeout / 4
		if tickInterval < 20*time.Millisecond {
			tickInterval = 20 * time.Millisecond
		}
		if tickInterval > time.Second {
			tickInterval = time.Second
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			ticker := time.NewTicker(tickInterval)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-runCtx.Done():
					return
				case <-ticker.C:
					last := time.Unix(0, lastActivity.Load())
					if time.Since(last) > idleTimeout {
						idleFlag.Store(true)
						cancel()
						return
					}
				}
			}
		}()
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		lastActivity.Store(time.Now().UnixNano())
		line := scanner.Text()
		if logWriter != nil {
			_, _ = fmt.Fprintln(logWriter, line)
		}
		lines = append(lines, line)
		if onLine != nil {
			onLine(line)
		}
	}

	waitErr := cmd.Wait()
	close(done)
	wg.Wait()

	elapsedMS = time.Since(start).Milliseconds()
	if waitErr != nil {
		if ee, ok := waitErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = 1
		}
	}
	return lines, exitCode, elapsedMS, idleFlag.Load(), waitErr
}

// ExtractResultJSON parses NDJSON stream-json events or plain/fenced JSON from any CLI agent.
func ExtractResultJSON(lines []string) string {
	// Walk backwards so the final result message wins.
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}

		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			continue
		}

		// Pattern 0: agy stream-json {"event":"result","result":{"status":"SUCCESS","response":"<json>"}}
		if ev, _ := obj["event"].(string); ev == "result" {
			if resMap, ok := obj["result"].(map[string]any); ok {
				for _, key := range []string{"structured_output", "response", "output"} {
					if val, exists := resMap[key]; exists && val != nil {
						if raw, ok := marshalIfValidObject(val); ok {
							return raw
						}
					}
				}
			}
		}
		if ev, _ := obj["event"].(string); ev == "step_update" {
			if su, ok := obj["step_update"].(map[string]any); ok {
				if st, _ := su["step_type"].(string); st == "agent_response" {
					if td, _ := su["text_delta"].(string); td != "" {
						if candidate := extractEmbeddedJSON(td); candidate != "" {
							return candidate
						}
					}
				}
			}
		}

		// Pattern 1: {"structured_output": {...}} or {"output": {...}} or {"data": {...}}
		for _, key := range []string{"structured_output", "output", "data"} {
			if val, ok := obj[key]; ok && val != nil {
				if raw, ok := marshalIfValidObject(val); ok {
					return raw
				}
			}
		}

		// Pattern 2: {"type": "result", "result": "<json string or object>"}
		if t, _ := obj["type"].(string); t == "result" {
			if resVal, ok := obj["result"]; ok {
				if raw, ok := marshalIfValidObject(resVal); ok {
					return raw
				}
			}
		}

		// Pattern 3: direct JSON payload matching our domain schemas.
		if _, hasVerdict := obj["verdict"]; hasVerdict {
			return line
		}
		if _, hasCriteria := obj["acceptance_criteria"]; hasCriteria {
			return line
		}
		if _, hasCommit := obj["commit_message"]; hasCommit {
			return line
		}

		// Pattern 4: text field containing embedded JSON or fenced ```json block.
		for _, key := range []string{"result", "text", "content", "message"} {
			if s, ok := obj[key].(string); ok {
				if candidate := extractEmbeddedJSON(s); candidate != "" {
					return candidate
				}
			}
		}
	}

	// Final fallback: scan concatenated text for a fenced or top-level JSON object.
	return extractEmbeddedJSON(strings.Join(lines, "\n"))
}

func marshalIfValidObject(val any) (string, bool) {
	switch v := val.(type) {
	case map[string]any:
		b, err := json.Marshal(v)
		if err == nil {
			return string(b), true
		}
	case string:
		if candidate := extractEmbeddedJSON(v); candidate != "" {
			return candidate, true
		}
	}
	return "", false
}

func extractEmbeddedJSON(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
		return trimmed
	}
	// Check fenced ```json blocks.
	if idx := strings.LastIndex(trimmed, "```json"); idx >= 0 {
		rest := trimmed[idx+len("```json"):]
		if end := strings.Index(rest, "```"); end >= 0 {
			cand := strings.TrimSpace(rest[:end])
			if json.Valid([]byte(cand)) {
				return cand
			}
		}
	}
	// Check last balanced JSON object in text.
	start := strings.Index(trimmed, "{")
	end := strings.LastIndex(trimmed, "}")
	if start >= 0 && end > start {
		cand := trimmed[start : end+1]
		if json.Valid([]byte(cand)) {
			return cand
		}
	}
	return ""
}
