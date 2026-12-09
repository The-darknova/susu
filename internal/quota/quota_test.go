package quota

import (
	"testing"

	"github.com/danny/agent-factory/internal/store"
)

func TestParseAgyUsageAndFloor(t *testing.T) {
	sample := "Gemini Models\tWeekly Limit Remaining\t89%\t2026-12-13T12:18:07Z\n" +
		"Gemini Models\tFive Hour Limit Remaining\t15%\t2026-12-10T04:36:23Z\n" +
		"Claude and GPT models\tWeekly Limit Remaining\t100%\t1970-01-01T00:00:00Z\n" +
		"Claude and GPT models\tFive Hour Limit Remaining\t100%\t1970-01-01T00:00:00Z\n"

	snap, err := ParseAgyUsageTSV(sample)
	if err != nil {
		t.Fatalf("parse tsv: %v", err)
	}
	if snap.GeminiWeekly != 89 || snap.GeminiFiveHour != 15 {
		t.Fatalf("unexpected gemini values: weekly=%d fiveHour=%d", snap.GeminiWeekly, snap.GeminiFiveHour)
	}
	ok, _ := CheckAgyFloor(snap, 20)
	if ok {
		t.Fatalf("expected floor check to fail at 15%% < 20%%")
	}

	r := NewRouter(20)
	plan := r.SelectBuilder(store.AgentAgy, snap)
	if plan.Vendor != store.AgentGrok {
		t.Fatalf("expected fallback to grok when agy below floor, got %s", plan.Vendor)
	}

	auditor := r.SelectAuditor(store.AgentAgy, snap)
	if auditor.Vendor != store.AgentGrok {
		t.Fatalf("expected cross-lab auditor grok for agy builder, got %s", auditor.Vendor)
	}
}

func TestCycleBreaker(t *testing.T) {
	s1 := FailureSignature("VERIFYING", "fail at foo.go:12 error X", "abc")
	s2 := FailureSignature("VERIFYING", "fail at foo.go:99   error X", "abc")
	if s1 != s2 {
		t.Fatalf("expected normalized line numbers to yield identical signature")
	}
	trip, _ := ShouldTripBreaker(0, 2, s1, s2)
	if !trip {
		t.Fatalf("expected identical signature to trip breaker")
	}
	tripCap, _ := ShouldTripBreaker(2, 2, "a", "b")
	if !tripCap {
		t.Fatalf("expected max fix loops cap to trip breaker")
	}
}
