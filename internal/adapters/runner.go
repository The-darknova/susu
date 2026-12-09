package adapters

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/danny/agent-factory/internal/store"
)

// Run executes either agy or grok headlessly with structured JSON schema output and NDJSON streaming.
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
		timeoutDur = "10m"
	}
	parsedDur, err := time.ParseDuration(timeoutDur)
	if err != nil {
		parsedDur = 10 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, parsedDur+30*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	switch req.Vendor {
	case store.AgentAgy:
		args := []string{
			"-p", req.Prompt,
			"--model", req.Model,
			"--output-format", "stream-json",
			"--print-timeout", timeoutDur,
			"--sandbox",
			"--dangerously-skip-permissions",
		}
		if schemaPath != "" {
			args = append(args, "--json-schema", schemaPath)
		}
		cmd = exec.CommandContext(runCtx, "agy", args...)
		cmd.Dir = req.WorkDir
	case store.AgentGrok:
		maxTurns := req.MaxTurns
		if maxTurns <= 0 {
			maxTurns = 20
		}
		args := []string{
			"-p", req.Prompt,
			"-m", req.Model,
			"--output-format", "stream-json",
			"--max-turns", fmt.Sprintf("%d", maxTurns),
			"--sandbox", "enabled",
			"--always-approve",
			"--cwd", req.WorkDir,
		}
		if req.SchemaJSON != "" {
			args = append(args, "--json-schema", req.SchemaJSON)
		}
		cmd = exec.CommandContext(runCtx, "grok", args...)
		cmd.Dir = req.WorkDir
	default:
		return nil, fmt.Errorf("unsupported vendor: %s", req.Vendor)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = cmd.Stdout

	logFile, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	defer logFile.Close()

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", req.Vendor, err)
	}

	var lines []string
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		_, _ = fmt.Fprintln(logFile, line)
		lines = append(lines, line)
		if req.OnLine != nil {
			req.OnLine(line)
		}
	}

	waitErr := cmd.Wait()
	elapsed := time.Since(start).Milliseconds()
	exitCode := 0
	if waitErr != nil {
		if ee, ok := waitErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = 1
		}
	}

	rawText := strings.Join(lines, "\n")
	extracted := ExtractResultJSON(lines)

	res := &RunResult{
		ExitCode:   exitCode,
		DurationMS: elapsed,
		RawLogPath: logPath,
		ResultJSON: extracted,
		RawText:    rawText,
	}
	if exitCode != 0 {
		return res, fmt.Errorf("%s exited with code %d (log: %s)", req.Vendor, exitCode, logPath)
	}
	if extracted == "" {
		return res, fmt.Errorf("%s returned no valid structured JSON payload (log: %s)", req.Vendor, logPath)
	}
	return res, nil
}

// ExtractResultJSON parses NDJSON stream-json events from agy or grok to find the final structured JSON output.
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

		// Pattern 1: {"structured_output": {...}} or {"result": {...}}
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

		// Pattern 3: assistant message content blocks or direct JSON payload matching our domain schemas.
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
