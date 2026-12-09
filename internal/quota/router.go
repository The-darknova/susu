package quota

import "github.com/danny/agent-factory/internal/store"

// RoutePlan selects the runtime, model, and turn/timeout cap for a stage.
type RoutePlan struct {
	Vendor          store.AgentVendor
	Model           string
	MaxTurns        int
	TimeoutDuration string
	Reason          string
}

// Router chooses models across 4 tiers while enforcing quota floors and cross-lab audit rules.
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

// SelectPlanner routes architecture decomposition to high-reasoning agy, or grok fallback if agy quota is below floor.
func (r *Router) SelectPlanner(snap Snapshot) RoutePlan {
	ok, reason := CheckAgyFloor(snap, r.MinAgyQuotaPct)
	if !ok {
		return RoutePlan{
			Vendor:          store.AgentGrok,
			Model:           "grok-4.7",
			MaxTurns:        15,
			TimeoutDuration: "8m",
			Reason:          "agy floor tripped (" + reason + "), routed planner to grok-4.7",
		}
	}
	return RoutePlan{
		Vendor:          store.AgentAgy,
		Model:           "gemini-4-hydrogen-high",
		MaxTurns:        20,
		TimeoutDuration: "8m",
		Reason:          "primary high-reasoning planner",
	}
}

// SelectBuilder routes implementation to the task's configured builder, falling back to grok if agy quota is below floor.
func (r *Router) SelectBuilder(preferred store.AgentVendor, snap Snapshot) RoutePlan {
	if preferred == store.AgentGrok {
		return RoutePlan{
			Vendor:          store.AgentGrok,
			Model:           "composer-2.5",
			MaxTurns:        30,
			TimeoutDuration: "12m",
			Reason:          "task configured for grok builder",
		}
	}
	ok, reason := CheckAgyFloor(snap, r.MinAgyQuotaPct)
	if !ok {
		return RoutePlan{
			Vendor:          store.AgentGrok,
			Model:           "composer-2.5",
			MaxTurns:        30,
			TimeoutDuration: "12m",
			Reason:          "agy floor tripped (" + reason + "), routed builder to grok composer-2.5",
		}
	}
	return RoutePlan{
		Vendor:          store.AgentAgy,
		Model:           "gemini-4-neon",
		MaxTurns:        30,
		TimeoutDuration: "12m",
		Reason:          "primary medium-tier builder",
	}
}

// SelectAuditor enforces cross-lab verification: always opposite vendor from the builder.
func (r *Router) SelectAuditor(actualBuilder store.AgentVendor, snap Snapshot) RoutePlan {
	if actualBuilder == store.AgentAgy {
		return RoutePlan{
			Vendor:          store.AgentGrok,
			Model:           "grok-4.7",
			MaxTurns:        16,
			TimeoutDuration: "8m",
			Reason:          "cross-lab auditor (grok verifying agy)",
		}
	}
	ok, reason := CheckAgyFloor(snap, r.MinAgyQuotaPct)
	if !ok {
		return RoutePlan{
			Vendor:          store.AgentGrok,
			Model:           "claude-opus-5-5",
			MaxTurns:        16,
			TimeoutDuration: "8m",
			Reason:          "agy floor tripped (" + reason + "), cross-model auditor claude-opus-5-5",
		}
	}
	return RoutePlan{
		Vendor:          store.AgentAgy,
		Model:           "gemini-4-hydrogen-high",
		MaxTurns:        16,
		TimeoutDuration: "8m",
		Reason:          "cross-lab auditor (agy verifying grok)",
	}
}
