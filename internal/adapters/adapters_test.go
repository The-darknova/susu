package adapters

import (
	"context"
	"encoding/json"
	"os/exec"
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
	_, _, _, idleTripped, _ := execWithWatchdog(context.Background(), cmd, 5*time.Second, 150*time.Millisecond, nil, nil)
	elapsed := time.Since(start)
	if !idleTripped {
		t.Fatalf("expected idle watchdog to trip on hung sleep process")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected watchdog to kill hung process quickly, took %s", elapsed)
	}
}

func TestWatchdogAllowsActiveProcess(t *testing.T) {
	cmd := exec.Command("bash", "-c", "for i in 1 2 3 4; do echo tick; sleep 0.08; done")
	lines, exitCode, _, idleTripped, err := execWithWatchdog(context.Background(), cmd, 5*time.Second, 200*time.Millisecond, nil, nil)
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
}
