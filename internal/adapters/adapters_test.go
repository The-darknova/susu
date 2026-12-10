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
