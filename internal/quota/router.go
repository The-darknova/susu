package quota

import (
	"fmt"
	"strings"

	"github.com/danny/agent-factory/internal/store"
)

// RoutePlan selects the runtime, model, and turn/timeout cap for a stage.
type RoutePlan struct {
	Vendor              store.AgentVendor
	Model               string
	MaxTurns            int
	TimeoutDuration     string
	IdleTimeoutDuration string
	Reason              string
	UsedFallback        bool
}

// Router chooses models across stages while enforcing YAML rules, quota floors, and cross-lab audit separation.
type Router struct {
	MinAgyQuotaPct int
}

// NewRouter constructs a Router with default 20% quota floor.
func NewRouter(minPct int) *Router {
	if minPct <= 0 {
		minPct = 20
	}
	return &Router{MinAgyQuotaPct: minPct}
}

// SelectForStage resolves the runtime and model for stage ("planning"|"building"|"static_audit"|"live_proof").
func (r *Router) SelectForStage(stage string, cfg StagesConfig, snap Snapshot, actualBuilder, preferredBuilder store.AgentVendor) RoutePlan {
	key := strings.ToLower(strings.TrimSpace(stage))
	rule, ok := cfg.Stages[key]
	if !ok {
		rule = DefaultStagesConfig().Stages[key]
	}

	minPct := cfg.Quota.MinAgyPct
	if minPct <= 0 {
		minPct = r.MinAgyQuotaPct
	}

	target := rule.Primary
	usedFallback := false
	reason := fmt.Sprintf("configured %s primary (%s/%s)", key, target.Vendor, target.Model)

	// Honor explicit builder preference when the user picks a configured vendor (e.g., --builder claude|pi|omp|grok).
	if key == "building" && preferredBuilder != "" && preferredBuilder != target.Vendor {
		if rule.Fallback.Vendor == preferredBuilder {
			target = rule.Fallback
			usedFallback = true
			reason = fmt.Sprintf("task configured for %s builder", preferredBuilder)
		} else if vs, ok := cfg.Vendors[string(preferredBuilder)]; ok && vs.Bin != "" {
			model := vs.DefaultModel
			if model == "" {
				model = "default"
			}
			target = StageTarget{
				Vendor:      preferredBuilder,
				Model:       model,
				MaxTurns:    rule.Primary.MaxTurns,
				Timeout:     rule.Primary.Timeout,
				IdleTimeout: rule.Primary.IdleTimeout,
			}
			reason = fmt.Sprintf("task configured for %s/%s builder", preferredBuilder, model)
		}
	}

	// Enforce cross-lab verification: auditor cannot share the same vendor as actualBuilder.
	if rule.EnforceCrossLab && actualBuilder != "" && target.Vendor == actualBuilder {
		if rule.Fallback.Vendor != "" && rule.Fallback.Vendor != actualBuilder {
			target = rule.Fallback
			usedFallback = true
			reason = fmt.Sprintf("cross-lab auditor (%s verifying %s)", target.Vendor, actualBuilder)
		} else if rule.CrossLabFallback.Vendor != "" {
			target = rule.CrossLabFallback
			usedFallback = true
			reason = fmt.Sprintf("cross-model auditor (%s verifying %s)", target.Vendor, actualBuilder)
		}
	}

	// Apply quota floor check whenever the chosen vendor is agy.
	if target.Vendor == store.AgentAgy {
		if okQuota, floorReason := CheckAgyFloor(snap, minPct); !okQuota {
			if rule.EnforceCrossLab && actualBuilder == store.AgentGrok && rule.CrossLabFallback.Vendor != "" {
				target = rule.CrossLabFallback
				usedFallback = true
				reason = fmt.Sprintf("agy floor tripped (%s), cross-model fallback %s/%s", floorReason, target.Vendor, target.Model)
			} else if rule.Fallback.Vendor != "" && rule.Fallback.Vendor != store.AgentAgy {
				target = rule.Fallback
				usedFallback = true
				reason = fmt.Sprintf("agy floor tripped (%s), routed to %s/%s", floorReason, target.Vendor, target.Model)
			}
		}
	}

	return planFromTarget(target, reason, usedFallback)
}

// FallbackForStage returns an alternative target when the primary target fails at runtime.
func (r *Router) FallbackForStage(stage string, cfg StagesConfig, failed RoutePlan) (RoutePlan, bool) {
	key := strings.ToLower(strings.TrimSpace(stage))
	rule, ok := cfg.Stages[key]
	if !ok {
		return RoutePlan{}, false
	}

	candidates := []StageTarget{rule.Fallback, rule.CrossLabFallback}
	for _, cand := range candidates {
		if cand.Vendor == "" || cand.Model == "" {
			continue
		}
		if cand.Vendor == failed.Vendor && cand.Model == failed.Model {
			continue
		}
		return planFromTarget(cand, fmt.Sprintf("runtime fallback after %s/%s failure", failed.Vendor, failed.Model), true), true
	}
	return RoutePlan{}, false
}

func planFromTarget(t StageTarget, reason string, usedFallback bool) RoutePlan {
	maxTurns := t.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 20
	}
	timeout := t.Timeout
	if timeout == "" {
		timeout = "90m"
	}
	idle := t.IdleTimeout
	if idle == "" {
		idle = "8m"
	}
	return RoutePlan{
		Vendor:              t.Vendor,
		Model:               t.Model,
		MaxTurns:            maxTurns,
		TimeoutDuration:     timeout,
		IdleTimeoutDuration: idle,
		Reason:              reason,
		UsedFallback:        usedFallback,
	}
}

// SelectPlanner routes architecture decomposition using default config.
func (r *Router) SelectPlanner(snap Snapshot) RoutePlan {
	cfg := DefaultStagesConfig()
	cfg.Quota.MinAgyPct = r.MinAgyQuotaPct
	return r.SelectForStage("planning", cfg, snap, "", "")
}

// SelectBuilder routes implementation using default config.
func (r *Router) SelectBuilder(preferred store.AgentVendor, snap Snapshot) RoutePlan {
	cfg := DefaultStagesConfig()
	cfg.Quota.MinAgyPct = r.MinAgyQuotaPct
	return r.SelectForStage("building", cfg, snap, "", preferred)
}

// SelectAuditor enforces cross-lab verification using default config.
func (r *Router) SelectAuditor(actualBuilder store.AgentVendor, snap Snapshot) RoutePlan {
	cfg := DefaultStagesConfig()
	cfg.Quota.MinAgyPct = r.MinAgyQuotaPct
	return r.SelectForStage("static_audit", cfg, snap, actualBuilder, "")
}
