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

// StageRule defines primary, fallback, and cross-lab fallback routing for one stage.
type StageRule struct {
	EnforceCrossLab  bool        `yaml:"enforce_cross_lab,omitempty" json:"enforce_cross_lab"`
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
			SchemaFlag:   "--json-schema",
			SchemaMode:   "inline",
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
		Vendors: DefaultVendors(),
		Stages: map[string]StageRule{
			"planning": {
				Primary:  StageTarget{Vendor: store.AgentAgy, Model: "gemini-4-hydrogen-high", MaxTurns: 20, Timeout: "20m", IdleTimeout: "3m"},
				Fallback: StageTarget{Vendor: store.AgentGrok, Model: "grok-4.7", MaxTurns: 15, Timeout: "20m", IdleTimeout: "3m"},
			},
			"building": {
				Primary:  StageTarget{Vendor: store.AgentAgy, Model: "gemini-4-neon", MaxTurns: 30, Timeout: "35m", IdleTimeout: "4m"},
				Fallback: StageTarget{Vendor: store.AgentGrok, Model: "composer-2.5", MaxTurns: 30, Timeout: "35m", IdleTimeout: "4m"},
			},
			"static_audit": {
				EnforceCrossLab:  true,
				Primary:          StageTarget{Vendor: store.AgentGrok, Model: "grok-4.7", MaxTurns: 16, Timeout: "15m", IdleTimeout: "3m"},
				Fallback:         StageTarget{Vendor: store.AgentAgy, Model: "gemini-4-hydrogen-high", MaxTurns: 16, Timeout: "15m", IdleTimeout: "3m"},
				CrossLabFallback: StageTarget{Vendor: store.AgentGrok, Model: "claude-opus-5-5", MaxTurns: 16, Timeout: "15m", IdleTimeout: "3m"},
			},
			"live_proof": {
				EnforceCrossLab:  true,
				Primary:          StageTarget{Vendor: store.AgentGrok, Model: "grok-4.7", MaxTurns: 16, Timeout: "15m", IdleTimeout: "3m"},
				Fallback:         StageTarget{Vendor: store.AgentAgy, Model: "gemini-4-hydrogen-high", MaxTurns: 16, Timeout: "15m", IdleTimeout: "3m"},
				CrossLabFallback: StageTarget{Vendor: store.AgentGrok, Model: "claude-opus-5-5", MaxTurns: 16, Timeout: "15m", IdleTimeout: "3m"},
			},
		},
	}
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
	if dst.Stages == nil {
		dst.Stages = make(map[string]StageRule)
	}
	for k, rule := range over.Stages {
		existing := dst.Stages[k]
		if rule.EnforceCrossLab {
			existing.EnforceCrossLab = true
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
