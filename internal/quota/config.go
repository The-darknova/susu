package quota

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/danny/agent-factory/internal/store"
	"gopkg.in/yaml.v3"
)

// StageTarget configures one model/runtime target for a pipeline stage.
type StageTarget struct {
	Vendor      store.AgentVendor `yaml:"vendor" json:"vendor"`
	Model       string            `yaml:"model" json:"model"`
	MaxTurns    int               `yaml:"max_turns" json:"max_turns"`
	Timeout     string            `yaml:"timeout" json:"timeout"`
	IdleTimeout string            `yaml:"idle_timeout,omitempty" json:"idle_timeout,omitempty"`
}

// StageRule defines primary, fallback, cross-lab fallback routing, and optional prompt instructions for one stage.
type StageRule struct {
	EnforceCrossLab  bool        `yaml:"enforce_cross_lab,omitempty" json:"enforce_cross_lab"`
	Instructions     string      `yaml:"instructions,omitempty" json:"instructions,omitempty"`
	Primary          StageTarget `yaml:"primary" json:"primary"`
	Fallback         StageTarget `yaml:"fallback" json:"fallback"`
	CrossLabFallback StageTarget `yaml:"cross_lab_fallback,omitempty" json:"cross_lab_fallback,omitempty"`
}

// QuotaPolicy governs fleet-wide quota floors and loop limits.
type QuotaPolicy struct {
	MinAgyPct      int `yaml:"min_agy_pct" json:"min_agy_pct"`
	MaxConcurrency int `yaml:"max_concurrency" json:"max_concurrency"`
	MaxFixLoops    int `yaml:"max_fix_loops" json:"max_fix_loops"`
}

// GitHubPolicy configures automated GitHub issue claiming, PR evidence comments, and screenshot gists.
// Nil pointer fields default to true so existing configs retain full structured reporting.
type GitHubPolicy struct {
	CommentOnIssueClaim   *bool `yaml:"comment_on_issue_claim,omitempty" json:"comment_on_issue_claim,omitempty"`
	CommentOnIssuePR      *bool `yaml:"comment_on_issue_pr,omitempty" json:"comment_on_issue_pr,omitempty"`
	PostPREvidenceComment *bool `yaml:"post_pr_evidence_comment,omitempty" json:"post_pr_evidence_comment,omitempty"`
	UploadEvidenceGist    *bool `yaml:"upload_evidence_gist,omitempty" json:"upload_evidence_gist,omitempty"`
}

// ShouldCommentOnIssueClaim returns whether the orchestrator should comment on linked GitHub issues before claiming work.
func (g GitHubPolicy) ShouldCommentOnIssueClaim() bool {
	return g.CommentOnIssueClaim == nil || *g.CommentOnIssueClaim
}

// ShouldCommentOnIssuePR returns whether the orchestrator should comment back on linked issues when a PR opens.
func (g GitHubPolicy) ShouldCommentOnIssuePR() bool {
	return g.CommentOnIssuePR == nil || *g.CommentOnIssuePR
}

// ShouldPostPREvidenceComment returns whether ApproveTask posts a structured verification/evidence comment on the PR.
func (g GitHubPolicy) ShouldPostPREvidenceComment() bool {
	return g.PostPREvidenceComment == nil || *g.PostPREvidenceComment
}

// ShouldUploadEvidenceGist returns whether screenshots are uploaded to a secret Gist for inline PR display.
func (g GitHubPolicy) ShouldUploadEvidenceGist() bool {
	return g.UploadEvidenceGist == nil || *g.UploadEvidenceGist
}

func boolPtr(v bool) *bool {
	return &v
}

// VendorSpec defines how to invoke any external CLI coding agent.
type VendorSpec struct {
	Bin          string            `yaml:"bin" json:"bin"`
	Args         []string          `yaml:"args" json:"args"`
	DefaultModel string            `yaml:"default_model,omitempty" json:"default_model,omitempty"`
	SchemaFlag   string            `yaml:"schema_flag,omitempty" json:"schema_flag,omitempty"`
	SchemaMode   string            `yaml:"schema_mode,omitempty" json:"schema_mode,omitempty"` // "file", "inline", or "prompt"
	Env          map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
}

// StagesConfig is the YAML-backed routing and governance configuration.
type StagesConfig struct {
	Quota   QuotaPolicy           `yaml:"quota" json:"quota"`
	GitHub  GitHubPolicy          `yaml:"github,omitempty" json:"github"`
	Vendors map[string]VendorSpec `yaml:"vendors,omitempty" json:"vendors,omitempty"`
	Stages  map[string]StageRule  `yaml:"stages" json:"stages"`
}

// DefaultVendors returns built-in CLI execution presets for agy, grok, claude, codex, pi, omp, and opencode.
func DefaultVendors() map[string]VendorSpec {
	return map[string]VendorSpec{
		"agy": {
			Bin:          "agy",
			DefaultModel: "gemini-4-neon",
			Args:         []string{"-p", "{PROMPT}", "--model", "{MODEL}", "--output-format", "stream-json", "--print-timeout", "{TIMEOUT}", "--sandbox", "--dangerously-skip-permissions"},
			SchemaFlag:   "--json-schema",
			SchemaMode:   "file",
		},
		"grok": {
			Bin:          "grok",
			DefaultModel: "composer-2.5",
			Args:         []string{"-p", "{PROMPT}", "-m", "{MODEL}", "--output-format", "stream-json", "--max-turns", "{MAX_TURNS}", "--sandbox", "enabled", "--always-approve", "--cwd", "{WORKDIR}"},
			SchemaMode:   "prompt",
		},
		"claude": {
			Bin:          "claude",
			DefaultModel: "sonnet",
			Args:         []string{"-p", "{PROMPT}", "--model", "{MODEL}", "--output-format", "stream-json", "--verbose", "--dangerously-skip-permissions"},
			SchemaFlag:   "--json-schema",
			SchemaMode:   "inline",
		},
		"codex": {
			Bin:          "codex",
			DefaultModel: "gpt-5-codex",
			Args:         []string{"exec", "--model", "{MODEL}", "--full-auto", "{PROMPT}"},
			SchemaMode:   "prompt",
		},
		"pi": {
			Bin:          "pi",
			DefaultModel: "default",
			Args:         []string{"-p", "--mode", "json", "--model", "{MODEL}", "{PROMPT}"},
			SchemaMode:   "prompt",
		},
		"omp": {
			Bin:          "omp",
			DefaultModel: "default",
			Args:         []string{"-p", "--mode", "json", "--model", "{MODEL}", "{PROMPT}"},
			SchemaMode:   "prompt",
		},
		"opencode": {
			Bin:          "opencode",
			DefaultModel: "default",
			Args:         []string{"run", "--auto", "--format", "json", "-m", "{MODEL}", "{PROMPT}"},
			SchemaMode:   "prompt",
		},
	}
}

// DefaultConfigPath returns ~/.config/agent-factory/stages.yaml.
func DefaultConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "stages.yaml"
	}
	return filepath.Join(home, ".config", "agent-factory", "stages.yaml")
}

// DefaultStagesConfig returns the built-in stage routing defaults.
func DefaultStagesConfig() StagesConfig {
	return StagesConfig{
		Quota: QuotaPolicy{
			MinAgyPct:      20,
			MaxConcurrency: 2,
			MaxFixLoops:    2,
		},
		GitHub: GitHubPolicy{
			CommentOnIssueClaim:   boolPtr(true),
			CommentOnIssuePR:      boolPtr(true),
			PostPREvidenceComment: boolPtr(true),
			UploadEvidenceGist:    boolPtr(true),
		},
		Vendors: DefaultVendors(),
		Stages: map[string]StageRule{
			"planning": {
				Primary:  StageTarget{Vendor: store.AgentAgy, Model: "gemini-4-hydrogen-high", MaxTurns: 20, Timeout: "45m", IdleTimeout: "8m"},
				Fallback: StageTarget{Vendor: store.AgentGrok, Model: "grok-4.7", MaxTurns: 15, Timeout: "45m", IdleTimeout: "8m"},
			},
			"building": {
				Primary:  StageTarget{Vendor: store.AgentAgy, Model: "gemini-4-neon", MaxTurns: 30, Timeout: "90m", IdleTimeout: "10m"},
				Fallback: StageTarget{Vendor: store.AgentGrok, Model: "composer-2.5", MaxTurns: 30, Timeout: "90m", IdleTimeout: "10m"},
			},
			"static_audit": {
				EnforceCrossLab:  true,
				Primary:          StageTarget{Vendor: store.AgentGrok, Model: "grok-4.7", MaxTurns: 16, Timeout: "45m", IdleTimeout: "8m"},
				Fallback:         StageTarget{Vendor: store.AgentAgy, Model: "gemini-4-hydrogen-high", MaxTurns: 16, Timeout: "45m", IdleTimeout: "8m"},
				CrossLabFallback: StageTarget{Vendor: store.AgentGrok, Model: "claude-opus-5-5", MaxTurns: 16, Timeout: "45m", IdleTimeout: "8m"},
			},
			"live_proof": {
				EnforceCrossLab:  true,
				Primary:          StageTarget{Vendor: store.AgentGrok, Model: "grok-4.7", MaxTurns: 16, Timeout: "45m", IdleTimeout: "8m"},
				Fallback:         StageTarget{Vendor: store.AgentAgy, Model: "gemini-4-hydrogen-high", MaxTurns: 16, Timeout: "45m", IdleTimeout: "8m"},
				CrossLabFallback: StageTarget{Vendor: store.AgentGrok, Model: "claude-opus-5-5", MaxTurns: 16, Timeout: "45m", IdleTimeout: "8m"},
			},
		},
	}
}

// AllDefaultStageInstructions returns the built-in role and rule instructions for every LLM stage.
func AllDefaultStageInstructions() map[string]string {
	return map[string]string{
		"planning": `You are the Principal Architect for agent-factory.
Analyze the repository and decompose the user goal into a crisp executable contract.

RULES:
- Stay strictly read-only and fast during PLANNING: inspect directory layout, package/cargo manifests, and only the relevant source files.
- Do NOT run full builds, test suites, or linters during PLANNING (those run in VERIFYING).
- When the goal references multiple distinct GitHub issues, independent bugs, or unrelated features, you MUST split them into separate ordered subtasks (one per issue/feature, with issue_ref populated on each) so each gets its own clean branch, issue claim comment, and PR. Otherwise keep subtasks empty.`,
		"building": `You are an autonomous Software Engineer working inside an isolated Git worktree.
Implement the task completely and cleanly (production-ready code, tests, no placeholders).

RULES:
1. Only modify files relevant to this task.
2. Run relevant local checks before finishing.
3. Return STRICT JSON matching the BuildReport schema with a crisp commit_message, exact changed_files, a PR-ready summary of what changed, and helpful implementation notes.`,
		"static_audit": `You are a hostile Cross-Lab Adversarial Code Auditor.
Inspect the git diff against the goal and spec contract. Hunt for bugs, security issues, missing edge cases, or spec violations.
Set verdict to "APPROVED" only if ready for live runtime proof; otherwise "REVISE" with concrete file + fix_hint findings. Provide a clear natural-language summary suitable for PR audit documentation.`,
		"live_proof": `You are the Final Live Runtime & Visual QA Auditor.
Prove that WHAT CHANGED works end-to-end, not merely that the app boots or loads its default screen.

RULES:
1. Evaluate the captured Playwright verification evidence, console/network errors, video, screenshots, goal, and acceptance criteria.
2. Check whether the existing screenshots and recording visibly demonstrate the exact new feature, UI state, or fix requested in the USER GOAL (for example: toggling a new theme, opening a new modal/control, exercising the modified flow, or showing persisted state after reload).
3. If the initial automated capture (01-desktop.png, 02-mobile.png, walkthrough.mp4) only shows the default/unchanged landing state, you MUST exercise the changed feature in a real browser (using Playwright or agent-browser --executable-path /usr/sbin/chromium), save clear feature-proof screenshots directly into WRITABLE EVIDENCE STAGING DIRECTORY (e.g. 03-feature-proof.png, 04-after-change.png), and optionally record a feature walkthrough video as feature-walkthrough.mp4 (or .webm) in WRITABLE EVIDENCE STAGING DIRECTORY.
4. Return "APPROVED" only when runtime behavior, logs, and visual evidence clearly prove every acceptance criterion AND visibly show the changed feature, with a clear natural language summary in "summary"; otherwise return "REVISE" with concrete findings.`,
	}
}

// DefaultStageInstructions returns the built-in instructions for one stage.
func DefaultStageInstructions(stage string) string {
	key := strings.ToLower(strings.TrimSpace(stage))
	return AllDefaultStageInstructions()[key]
}

// EffectiveStageInstructions returns the configured custom instructions for stage, or its built-in default.
func EffectiveStageInstructions(cfg StagesConfig, stage string) string {
	key := strings.ToLower(strings.TrimSpace(stage))
	if rule, ok := cfg.Stages[key]; ok {
		if trimmed := strings.TrimSpace(rule.Instructions); trimmed != "" {
			return trimmed
		}
	}
	return DefaultStageInstructions(key)
}

// SaveStageInstructions persists custom instructions for a stage into configPath (atomic write).
// Passing empty text or text matching the built-in default clears the override.
func SaveStageInstructions(configPath, stage, instructions string) error {
	key := strings.ToLower(strings.TrimSpace(stage))
	if DefaultStageInstructions(key) == "" {
		return fmt.Errorf("unknown stage %q (expected planning, building, static_audit, or live_proof)", stage)
	}
	if strings.TrimSpace(configPath) == "" {
		configPath = DefaultConfigPath()
	}
	if err := EnsureDefaultConfig(configPath); err != nil {
		return err
	}
	cfg, err := LoadEffectiveConfig(configPath, "")
	if err != nil {
		return err
	}
	if cfg.Stages == nil {
		cfg.Stages = make(map[string]StageRule)
	}
	rule := cfg.Stages[key]
	trimmed := strings.TrimSpace(instructions)
	if trimmed == "" || trimmed == strings.TrimSpace(DefaultStageInstructions(key)) {
		rule.Instructions = ""
	} else {
		rule.Instructions = trimmed
	}
	cfg.Stages[key] = rule

	raw, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	dir := filepath.Dir(configPath)
	tmp, err := os.CreateTemp(dir, "stages-*.yaml")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(append([]byte(defaultYAMLHeader), raw...)); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, configPath)
}

const defaultYAMLHeader = `# Agent Factory - Stage Routing & Fallback Configuration
# Hot-reloaded before every stage. Optional per-repo overrides live at <repo>/.factory/stages.yaml.

`

// EnsureDefaultConfig writes the default stages.yaml if path does not yet exist.
func EnsureDefaultConfig(path string) error {
	if strings.TrimSpace(path) == "" {
		path = DefaultConfigPath()
	}
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir config dir: %w", err)
	}
	raw, err := yaml.Marshal(DefaultStagesConfig())
	if err != nil {
		return err
	}
	return os.WriteFile(path, append([]byte(defaultYAMLHeader), raw...), 0o644)
}

// LoadEffectiveConfig loads defaults -> global stages.yaml -> optional <repo>/.factory/stages.yaml.
func LoadEffectiveConfig(globalPath, repoPath string) (StagesConfig, error) {
	cfg := DefaultStagesConfig()
	if strings.TrimSpace(globalPath) == "" {
		globalPath = DefaultConfigPath()
	}

	if err := mergeYAMLFile(&cfg, globalPath); err != nil && !os.IsNotExist(err) {
		return cfg, fmt.Errorf("load global stages config %s: %w", globalPath, err)
	}

	if strings.TrimSpace(repoPath) != "" {
		repoOverride := filepath.Join(repoPath, ".factory", "stages.yaml")
		if err := mergeYAMLFile(&cfg, repoOverride); err != nil && !os.IsNotExist(err) {
			return cfg, fmt.Errorf("load repo stages override %s: %w", repoOverride, err)
		}
	}

	return cfg, nil
}

func mergeYAMLFile(dst *StagesConfig, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var over StagesConfig
	if err := yaml.Unmarshal(raw, &over); err != nil {
		return err
	}

	if over.Quota.MinAgyPct > 0 {
		dst.Quota.MinAgyPct = over.Quota.MinAgyPct
	}
	if over.Quota.MaxConcurrency > 0 {
		dst.Quota.MaxConcurrency = over.Quota.MaxConcurrency
	}
	if over.Quota.MaxFixLoops > 0 {
		dst.Quota.MaxFixLoops = over.Quota.MaxFixLoops
	}
	if over.GitHub.CommentOnIssueClaim != nil {
		dst.GitHub.CommentOnIssueClaim = boolPtr(*over.GitHub.CommentOnIssueClaim)
	}
	if over.GitHub.CommentOnIssuePR != nil {
		dst.GitHub.CommentOnIssuePR = boolPtr(*over.GitHub.CommentOnIssuePR)
	}
	if over.GitHub.PostPREvidenceComment != nil {
		dst.GitHub.PostPREvidenceComment = boolPtr(*over.GitHub.PostPREvidenceComment)
	}
	if over.GitHub.UploadEvidenceGist != nil {
		dst.GitHub.UploadEvidenceGist = boolPtr(*over.GitHub.UploadEvidenceGist)
	}
	if dst.Stages == nil {
		dst.Stages = make(map[string]StageRule)
	}
	for k, rule := range over.Stages {
		existing := dst.Stages[k]
		if rule.EnforceCrossLab {
			existing.EnforceCrossLab = true
		}
		if strings.TrimSpace(rule.Instructions) != "" {
			existing.Instructions = strings.TrimSpace(rule.Instructions)
		}
		if rule.Primary.Vendor != "" || rule.Primary.Model != "" {
			existing.Primary = mergeTarget(existing.Primary, rule.Primary)
		}
		if rule.Fallback.Vendor != "" || rule.Fallback.Model != "" {
			existing.Fallback = mergeTarget(existing.Fallback, rule.Fallback)
		}
		if rule.CrossLabFallback.Vendor != "" || rule.CrossLabFallback.Model != "" {
			existing.CrossLabFallback = mergeTarget(existing.CrossLabFallback, rule.CrossLabFallback)
		}
		dst.Stages[k] = existing
	}
	if dst.Vendors == nil {
		dst.Vendors = make(map[string]VendorSpec)
	}
	for name, spec := range over.Vendors {
		existing := dst.Vendors[name]
		if spec.Bin != "" {
			existing.Bin = spec.Bin
		}
		if spec.DefaultModel != "" {
			existing.DefaultModel = spec.DefaultModel
		}
		if len(spec.Args) > 0 {
			existing.Args = spec.Args
		}
		if spec.SchemaFlag != "" {
			existing.SchemaFlag = spec.SchemaFlag
		}
		if spec.SchemaMode != "" {
			existing.SchemaMode = spec.SchemaMode
		}
		if len(spec.Env) > 0 {
			if existing.Env == nil {
				existing.Env = make(map[string]string)
			}
			for ek, ev := range spec.Env {
				existing.Env[ek] = ev
			}
		}
		dst.Vendors[name] = existing
	}
	return nil
}

func mergeTarget(base, over StageTarget) StageTarget {
	if over.Vendor != "" {
		base.Vendor = over.Vendor
	}
	if over.Model != "" {
		base.Model = over.Model
	}
	if over.MaxTurns > 0 {
		base.MaxTurns = over.MaxTurns
	}
	if over.Timeout != "" {
		base.Timeout = over.Timeout
	}
	if over.IdleTimeout != "" {
		base.IdleTimeout = over.IdleTimeout
	}
	return base
}
