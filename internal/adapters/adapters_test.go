package adapters

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestExtractResultJSON(t *testing.T) {
	lines := []string{
		`{"type":"assistant","text":"Working on it..."}`,
		`{"type":"result","structured_output":{"verdict":"APPROVED","summary":"Clean diff","findings":[],"visual_check_notes":"All views render cleanly","confidence":0.95}}`,
	}
	raw := ExtractResultJSON(lines)
	if raw == "" {
		t.Fatalf("expected extracted json, got empty")
	}
	var v AuditVerdict
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("unmarshal verdict: %v", err)
	}
	if v.Verdict != "APPROVED" || v.Confidence != 0.95 {
		t.Fatalf("unexpected verdict: %+v", v)
	}
}

func TestExtractEmbeddedFencedJSON(t *testing.T) {
	lines := []string{
		"{\"type\":\"result\",\"result\":\"Done.\\n```json\\n{\\\"commit_message\\\":\\\"feat: x\\\",\\\"changed_files\\\":[\\\"a.go\\\"],\\\"summary\\\":\\\"ok\\\",\\\"e2e_test_path\\\":\\\"\\\",\\\"notes\\\":\\\"\\\"}\\n```\"}",
	}
	raw := ExtractResultJSON(lines)
	var b BuildReport
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		t.Fatalf("unmarshal build report: %v (raw=%s)", err, raw)
	}
	if b.CommitMessage != "feat: x" {
		t.Fatalf("unexpected commit message: %s", b.CommitMessage)
	}
}

func TestWatchdogKillsHungProcess(t *testing.T) {
	cmd := exec.Command("bash", "-c", "sleep 5")
	start := time.Now()
	var mu sync.Mutex
	var warnings []string
	_, _, _, idleTripped, _ := execWithWatchdog(context.Background(), cmd, 5*time.Second, 250*time.Millisecond, "", nil, nil, func(msg string) {
		mu.Lock()
		warnings = append(warnings, msg)
		mu.Unlock()
	})
	elapsed := time.Since(start)
	if !idleTripped {
		t.Fatalf("expected idle watchdog to trip on hung sleep process")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected watchdog to kill hung process quickly, took %s", elapsed)
	}
	mu.Lock()
	warnCount := len(warnings)
	mu.Unlock()
	if warnCount == 0 {
		t.Fatalf("expected soft idle warning before watchdog kill")
	}
}

func TestWatchdogAllowsActiveProcess(t *testing.T) {
	cmd := exec.Command("bash", "-c", "for i in 1 2 3 4; do echo tick; sleep 0.08; done")
	lines, exitCode, _, idleTripped, err := execWithWatchdog(context.Background(), cmd, 5*time.Second, 200*time.Millisecond, "", nil, nil, nil)
	if idleTripped || exitCode != 0 || err != nil {
		t.Fatalf("expected active process to finish cleanly: idleTripped=%v exit=%d err=%v", idleTripped, exitCode, err)
	}
	if len(lines) != 4 {
		t.Fatalf("expected 4 tick lines, got %d", len(lines))
	}
}

func TestBuildVendorCommandModes(t *testing.T) {
	// File mode
	cmdFile, err := BuildVendorCommand(RunRequest{
		Vendor:     "agy",
		VendorBin:  "agy",
		VendorArgs: []string{"-p", "{PROMPT}", "--model", "{MODEL}"},
		SchemaFlag: "--json-schema",
		SchemaMode: "file",
		Model:      "gemini-4-neon",
		Prompt:     "hello",
		SchemaJSON: `{"type":"object"}`,
	}, "/tmp/s.json")
	if err != nil {
		t.Fatal(err)
	}
	if cmdFile.Args[len(cmdFile.Args)-2] != "--json-schema" || cmdFile.Args[len(cmdFile.Args)-1] != "/tmp/s.json" {
		t.Fatalf("expected file schema flag at end, got %v", cmdFile.Args)
	}

	// Prompt mode (e.g. pi / omp / codex)
	cmdPrompt, err := BuildVendorCommand(RunRequest{
		Vendor:     "pi",
		VendorBin:  "pi",
		VendorArgs: []string{"-p", "{PROMPT}", "--model", "{MODEL}"},
		SchemaMode: "prompt",
		Model:      "sonnet",
		Prompt:     "build feature",
		SchemaJSON: `{"type":"object"}`,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(cmdPrompt.Args) != 5 || cmdPrompt.Args[1] == "build feature" {
		t.Fatalf("expected prompt mode to append JSON schema instructions into prompt, got %v", cmdPrompt.Args)
	}
}

func TestRunCustomVendorEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	res, err := Run(context.Background(), RunRequest{
		TaskID:              "t-custom",
		Stage:               "BUILDING",
		Vendor:              "custom-cli",
		VendorBin:           "bash",
		VendorArgs:          []string{"-c", `printf 'ok\n{"commit_message":"feat: custom","changed_files":["a.go"],"summary":"done","e2e_test_path":"","notes":""}\n'`},
		SchemaMode:          "prompt",
		WorkDir:             tmp,
		Prompt:              "hi",
		SchemaJSON:          `{"type":"object"}`,
		LogDir:              tmp,
		TimeoutDuration:     "5s",
		IdleTimeoutDuration: "2s",
	})
	if err != nil {
		t.Fatalf("custom vendor Run failed: %v", err)
	}
	var b BuildReport
	if err := json.Unmarshal([]byte(res.ResultJSON), &b); err != nil {
		t.Fatalf("unmarshal custom vendor output: %v (raw=%s)", err, res.ResultJSON)
	}
	if b.CommitMessage != "feat: custom" {
		t.Fatalf("unexpected commit message: %s", b.CommitMessage)
	}
}

func TestFormatStreamLine(t *testing.T) {
	lvl, msg, keep := FormatStreamLine(`{"type":"tool_use","name":"run_command","input":{"CommandLine":"go test ./..."}}`)
	if !keep || lvl != "info" || msg != `[TOOL] run_command {"CommandLine":"go test ./..."}` {
		t.Fatalf("unexpected tool format: lvl=%s msg=%q keep=%v", lvl, msg, keep)
	}

	lvl, msg, keep = FormatStreamLine(`{"type":"assistant","message":{"content":[{"type":"text","text":"Fixing the bug now"}]}}`)
	if !keep || lvl != "info" || msg != "[OUT] Fixing the bug now" {
		t.Fatalf("unexpected assistant format: lvl=%s msg=%q keep=%v", lvl, msg, keep)
	}

	lvl, msg, keep = FormatStreamLine(`{"type":"error","error":"rate limit exceeded"}`)
	if !keep || lvl != "error" || msg != "[ERR] rate limit exceeded" {
		t.Fatalf("unexpected error format: lvl=%s msg=%q keep=%v", lvl, msg, keep)
	}

	_, _, keep = FormatStreamLine(`{"type":"ping"}`)
	if keep {
		t.Fatalf("expected ping frame to be dropped")
	}

	// Real agy stream-json envelopes
	lvl, msg, keep = FormatStreamLine(`{"event":"init","init":{"model":"gemini-4-neon-high","cwd":"/tmp/demo"}}`)
	if !keep || lvl != "info" || msg != "[INIT] gemini-4-neon-high in /tmp/demo" {
		t.Fatalf("unexpected agy init format: lvl=%s msg=%q keep=%v", lvl, msg, keep)
	}
	lvl, msg, keep = FormatStreamLine(`{"event":"step_update","step_update":{"step_index":3,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"parameters":{"Path":"/tmp/a.go"}}}}`)
	if !keep || lvl != "info" || msg != `[TOOL] read_file {"Path":"/tmp/a.go"}` {
		t.Fatalf("unexpected agy tool format: lvl=%s msg=%q keep=%v", lvl, msg, keep)
	}
	_, _, keep = FormatStreamLine(`{"event":"step_update","step_update":{"step_index":3,"state":"DONE","step_type":"tool","tool_name":"read_file"}}`)
	if keep {
		t.Fatalf("expected agy DONE duplicate tool frame to be skipped")
	}

	// Grok thinking deltas & nested tool_call frames
	_, _, keep = FormatStreamLine(`{"type":"thinking","subtype":"delta","text":" smart mode"}`)
	if keep {
		t.Fatalf("expected thinking delta to be dropped")
	}
	lvl, msg, keep = FormatStreamLine(`{"type":"tool_call","subtype":"started","tool_call":{"shellToolCall":{"args":{"command":"npm test"}}}}`)
	if !keep || lvl != "info" || msg != "[TOOL] shell npm test" {
		t.Fatalf("unexpected grok shell tool format: lvl=%s msg=%q keep=%v", lvl, msg, keep)
	}
	lvl, msg, keep = FormatStreamLine(`{"type":"tool_call","subtype":"started","tool_call":{"readToolCall":{"args":{"path":"/tmp/Dockerfile"}}}}`)
	if !keep || lvl != "info" || msg != "[TOOL] read /tmp/Dockerfile" {
		t.Fatalf("unexpected grok read tool format: lvl=%s msg=%q keep=%v", lvl, msg, keep)
	}
	_, _, keep = FormatStreamLine(`{"type":"tool_call","subtype":"completed","tool_call":{"shellToolCall":{"args":{"command":"npm test"},"result":{"success":{"exitCode":0}}}}}`)
	if keep {
		t.Fatalf("expected completed grok tool_call success to be skipped")
	}
}

func TestExtractAgyRealResultEvent(t *testing.T) {
	lines := []string{
		`{"event":"init","init":{"model":"gemini-4-neon-high"}}`,
		`{"event":"result","result":{"status":"SUCCESS","response":"{\"summary\":\"Add light theme\",\"project_type\":\"web\",\"acceptance_criteria\":[\"Works\"],\"owned_files\":[\"ui/src/App.tsx\"],\"verify_commands\":[\"pnpm build\"],\"dev_command\":\"pnpm dev --port {PORT}\",\"dev_ready_url\":\"http://127.0.0.1:{PORT}\",\"e2e_instructions\":\"Open page\"}"}}`,
	}
	raw := ExtractResultJSON(lines)
	var spec TaskSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatalf("unmarshal agy TaskSpec failed: %v (raw=%s)", err, raw)
	}
	if spec.Summary != "Add light theme" || spec.ProjectType != "web" {
		t.Fatalf("unexpected TaskSpec: %+v", spec)
	}
}

func TestExtractTokenUsage(t *testing.T) {
	// 1. agy final result.usage wins over step_update entries
	agyFinal := []string{
		`{"event":"step_update","step_update":{"state":"DONE","step_type":"agent_response","usage":{"input_tokens":100,"output_tokens":50,"cache_read_tokens":500,"total_tokens":150}}}`,
		`{"event":"result","result":{"status":"SUCCESS","usage":{"input_tokens":52563,"output_tokens":4995,"cache_read_tokens":341347,"total_tokens":57558}}}`,
	}
	u := ExtractTokenUsage(agyFinal)
	if u.InputTokens != 52563 || u.OutputTokens != 4995 || u.CacheReadTokens != 341347 || u.TotalTokens != 57558 {
		t.Fatalf("unexpected agy final usage: %+v", u)
	}

	// 2. agy partial/aborted run sums step_update entries
	agyPartial := []string{
		`{"event":"step_update","step_update":{"state":"DONE","step_type":"agent_response","usage":{"input_tokens":1000,"output_tokens":200,"cache_read_tokens":300,"total_tokens":1200}}}`,
		`{"event":"step_update","step_update":{"state":"DONE","step_type":"agent_response","usage":{"input_tokens":500,"output_tokens":100,"cache_read_tokens":400,"total_tokens":600}}}`,
	}
	u = ExtractTokenUsage(agyPartial)
	if u.InputTokens != 1500 || u.OutputTokens != 300 || u.CacheReadTokens != 700 || u.TotalTokens != 1800 {
		t.Fatalf("unexpected agy partial usage: %+v", u)
	}

	// 3. grok camelCase top-level usage without totalTokens
	grokLines := []string{
		`{"type":"assistant","text":"working"}`,
		`{"type":"result","usage":{"inputTokens":81587,"outputTokens":26381,"cacheReadTokens":467584,"cacheWriteTokens":0,"reasoningTokens":23998}}`,
	}
	u = ExtractTokenUsage(grokLines)
	if u.InputTokens != 81587 || u.OutputTokens != 26381 || u.CacheReadTokens != 467584 || u.TotalTokens != 107968 {
		t.Fatalf("unexpected grok usage: %+v", u)
	}
}

func TestParseOptionalDurationAndDisabledTimeoutFlag(t *testing.T) {
	if d, off := parseOptionalDuration("none", 10*time.Minute); !off || d != 0 {
		t.Fatalf("expected none to disable duration, got d=%v off=%v", d, off)
	}
	if d, off := parseOptionalDuration("unlimited", 10*time.Minute); !off || d != 0 {
		t.Fatalf("expected unlimited to disable duration, got d=%v off=%v", d, off)
	}
	if d, off := parseOptionalDuration("45m", 10*time.Minute); off || d != 45*time.Minute {
		t.Fatalf("expected 45m, got d=%v off=%v", d, off)
	}

	cmd, err := BuildVendorCommand(RunRequest{
		Vendor:          "agy",
		VendorBin:       "agy",
		VendorArgs:      []string{"-p", "{PROMPT}", "--model", "{MODEL}", "--print-timeout", "{TIMEOUT}", "--sandbox"},
		Model:           "gemini-4-neon",
		Prompt:          "hi",
		TimeoutDuration: "none",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmd.Args, " ")
	if strings.Contains(joined, "--print-timeout") {
		t.Fatalf("expected --print-timeout to be stripped when timeout is disabled, got %v", cmd.Args)
	}
}

func TestSchemasValidJSONAndContractsRoundTrip(t *testing.T) {
	for name, raw := range map[string]string{
		"TaskSpecSchema":           TaskSpecSchema,
		"BuildReportSchema":        BuildReportSchema,
		"AuditVerdictSchema":       AuditVerdictSchema,
		"RunnerReportSchema":       RunnerReportSchema,
		"HumanGateDirectiveSchema": HumanGateDirectiveSchema,
	} {
		var obj map[string]any
		if err := json.Unmarshal([]byte(raw), &obj); err != nil {
			t.Fatalf("%s is not valid JSON: %v", name, err)
		}
	}

	rawReport := `{"summary":"Checked weather","result_markdown":"Paris: 12C, clear","sources":["open-meteo"],"commands_run":[{"command":"curl -s ...","exit_code":0,"output_excerpt":"12C"}],"proposed_actions":[{"id":"act-1","command":"systemctl restart docker","rationale":"Reset stuck daemon","risk":"privileged","rollback":"systemctl stop docker"}]}`
	var rr RunnerReport
	if err := json.Unmarshal([]byte(rawReport), &rr); err != nil {
		t.Fatalf("unmarshal RunnerReport: %v", err)
	}
	if rr.Summary != "Checked weather" || len(rr.ProposedActions) != 1 || rr.ProposedActions[0].Risk != "privileged" {
		t.Fatalf("unexpected RunnerReport: %+v", rr)
	}

	rawDir := `{"mode":"replan_loop","reply_markdown":"Re-running step 2","subtask_plan":[{"task_id":"t-2","action":"redo","reason":"Use Redis"}]}`
	var dir HumanGateDirective
	if err := json.Unmarshal([]byte(rawDir), &dir); err != nil {
		t.Fatalf("unmarshal HumanGateDirective: %v", err)
	}
	if dir.Mode != "replan_loop" || len(dir.SubtaskPlan) != 1 || dir.SubtaskPlan[0].Action != "redo" {
		t.Fatalf("unexpected HumanGateDirective: %+v", dir)
	}
}
