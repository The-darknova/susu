package adapters

import (
	"encoding/json"
	"testing"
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
