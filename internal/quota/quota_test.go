package quota

import (
	"os"
	"path/filepath"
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
	if plan.Vendor != store.AgentGrok || !plan.UsedFallback {
		t.Fatalf("expected fallback to grok when agy below floor, got %+v", plan)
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

func TestEnsureDefaultConfigAndRepoOverride(t *testing.T) {
	tmp := t.TempDir()
	globalCfg := filepath.Join(tmp, "stages.yaml")
	if err := EnsureDefaultConfig(globalCfg); err != nil {
		t.Fatalf("ensure default config: %v", err)
	}
	if _, err := os.Stat(globalCfg); err != nil {
		t.Fatalf("expected global config to exist: %v", err)
	}

	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(repoDir, ".factory"), 0o755); err != nil {
		t.Fatal(err)
	}
	overrideYAML := `
quota:
  min_agy_pct: 35
stages:
  building:
    primary:
      vendor: grok
      model: grok-4.7
      max_turns: 40
`
	if err := os.WriteFile(filepath.Join(repoDir, ".factory", "stages.yaml"), []byte(overrideYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	eff, err := LoadEffectiveConfig(globalCfg, repoDir)
	if err != nil {
		t.Fatalf("load effective config: %v", err)
	}
	if eff.Quota.MinAgyPct != 35 {
		t.Fatalf("expected min_agy_pct=35 from override, got %d", eff.Quota.MinAgyPct)
	}
	if eff.Stages["building"].Primary.Vendor != store.AgentGrok || eff.Stages["building"].Primary.Model != "grok-4.7" {
		t.Fatalf("expected repo override for building primary, got %+v", eff.Stages["building"].Primary)
	}
	if eff.Stages["planning"].Primary.Vendor != store.AgentAgy {
		t.Fatalf("expected planning stage to preserve global default, got %+v", eff.Stages["planning"].Primary)
	}

	// Custom vendor override test
	customRepo := filepath.Join(tmp, "custom-repo")
	if err := os.MkdirAll(filepath.Join(customRepo, ".factory"), 0o755); err != nil {
		t.Fatal(err)
	}
	customYAML := `
vendors:
  myagent:
    bin: my-cli
    args: ["-p", "{PROMPT}", "--model", "{MODEL}"]
    schema_mode: prompt
stages:
  building:
    primary:
      vendor: myagent
      model: v2
`
	if err := os.WriteFile(filepath.Join(customRepo, ".factory", "stages.yaml"), []byte(customYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	customEff, err := LoadEffectiveConfig(globalCfg, customRepo)
	if err != nil {
		t.Fatal(err)
	}
	if customEff.Vendors["myagent"].Bin != "my-cli" || customEff.Vendors["pi"].Bin != "pi" {
		t.Fatalf("expected custom vendor + default presets, got %+v", customEff.Vendors)
	}

	r := NewRouter(20)
	primary := r.SelectForStage("planning", eff, Snapshot{GeminiFiveHour: 90, GeminiWeekly: 90}, "", "")
	if primary.Vendor != store.AgentAgy || primary.UsedFallback {
		t.Fatalf("expected agy primary for planning, got %+v", primary)
	}
	fb, ok := r.FallbackForStage("planning", eff, primary)
	if !ok || fb.Vendor != store.AgentGrok || fb.Model != "grok-4.7" {
		t.Fatalf("expected grok-4.7 runtime fallback, got %+v (ok=%v)", fb, ok)
	}
}

func TestSaveAndOverrideStageInstructions(t *testing.T) {
	tmp := t.TempDir()
	globalCfg := filepath.Join(tmp, "stages.yaml")

	if err := SaveStageInstructions(globalCfg, "building", "Custom builder rule: always run bun test."); err != nil {
		t.Fatalf("save custom instructions: %v", err)
	}
	eff, err := LoadEffectiveConfig(globalCfg, "")
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	got := EffectiveStageInstructions(eff, "building")
	if got != "Custom builder rule: always run bun test." {
		t.Fatalf("unexpected custom instructions: %q", got)
	}
	if def := EffectiveStageInstructions(eff, "planning"); def != DefaultStageInstructions("planning") {
		t.Fatalf("expected default planning instructions, got %q", def)
	}

	// Resetting to empty restores default
	if err := SaveStageInstructions(globalCfg, "building", ""); err != nil {
		t.Fatalf("reset instructions: %v", err)
	}
	eff2, err := LoadEffectiveConfig(globalCfg, "")
	if err != nil {
		t.Fatal(err)
	}
	if eff2.Stages["building"].Instructions != "" {
		t.Fatalf("expected cleared override, got %q", eff2.Stages["building"].Instructions)
	}
	if EffectiveStageInstructions(eff2, "building") != DefaultStageInstructions("building") {
		t.Fatalf("expected default instructions after reset")
	}
}

func TestGitHubPolicyDefaultsAndOverride(t *testing.T) {
	var zero GitHubPolicy
	if !zero.ShouldCommentOnIssueClaim() || !zero.ShouldCommentOnIssuePR() || !zero.ShouldPostPREvidenceComment() || !zero.ShouldUploadEvidenceGist() {
		t.Fatalf("expected zero GitHubPolicy helpers to default to true")
	}

	tmp := t.TempDir()
	globalCfg := filepath.Join(tmp, "stages.yaml")
	if err := EnsureDefaultConfig(globalCfg); err != nil {
		t.Fatal(err)
	}

	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(repoDir, ".factory"), 0o755); err != nil {
		t.Fatal(err)
	}
	overrideYAML := `
github:
  comment_on_issue_claim: false
  upload_evidence_gist: false
`
	if err := os.WriteFile(filepath.Join(repoDir, ".factory", "stages.yaml"), []byte(overrideYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	eff, err := LoadEffectiveConfig(globalCfg, repoDir)
	if err != nil {
		t.Fatal(err)
	}
	if eff.GitHub.ShouldCommentOnIssueClaim() {
		t.Fatalf("expected comment_on_issue_claim=false from repo override")
	}
	if eff.GitHub.ShouldUploadEvidenceGist() {
		t.Fatalf("expected upload_evidence_gist=false from repo override")
	}
	if !eff.GitHub.ShouldCommentOnIssuePR() || !eff.GitHub.ShouldPostPREvidenceComment() {
		t.Fatalf("expected unset github policy fields to remain true")
	}
}
