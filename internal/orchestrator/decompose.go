package orchestrator

import (
	"fmt"
	"strings"

	"github.com/danny/agent-factory/internal/adapters"
)

const maxPlannedSubtasks = 6

// TopoSortSubtasks validates a planner subtask DAG (2..6 unique keys, valid dependencies, no cycles)
// and returns the subtasks in deterministic topological execution order.
func TopoSortSubtasks(subtasks []adapters.PlannedSubtask) ([]adapters.PlannedSubtask, error) {
	if len(subtasks) < 2 {
		return nil, fmt.Errorf("need at least 2 subtasks to decompose, got %d", len(subtasks))
	}
	if len(subtasks) > maxPlannedSubtasks {
		return nil, fmt.Errorf("too many subtasks (%d > %d)", len(subtasks), maxPlannedSubtasks)
	}

	byKey := make(map[string]int, len(subtasks))
	cleaned := make([]adapters.PlannedSubtask, len(subtasks))
	for i, st := range subtasks {
		key := strings.TrimSpace(st.Key)
		title := strings.TrimSpace(st.Title)
		goal := strings.TrimSpace(st.Goal)
		if key == "" {
			return nil, fmt.Errorf("subtask %d has empty key", i)
		}
		if title == "" || goal == "" {
			return nil, fmt.Errorf("subtask %q requires non-empty title and goal", key)
		}
		if _, dup := byKey[key]; dup {
			return nil, fmt.Errorf("duplicate subtask key %q", key)
		}
		byKey[key] = i
		st.Key = key
		st.Title = title
		st.Goal = goal
		cleaned[i] = st
	}

	inDegree := make([]int, len(cleaned))
	dependents := make([][]int, len(cleaned))
	for i, st := range cleaned {
		seenDep := make(map[string]bool, len(st.DependsOn))
		var dedupDeps []string
		for _, rawDep := range st.DependsOn {
			depKey := strings.TrimSpace(rawDep)
			if depKey == "" {
				continue
			}
			if depKey == st.Key {
				return nil, fmt.Errorf("subtask %q cannot depend on itself", st.Key)
			}
			depIdx, ok := byKey[depKey]
			if !ok {
				return nil, fmt.Errorf("subtask %q references unknown dependency %q", st.Key, depKey)
			}
			if !seenDep[depKey] {
				seenDep[depKey] = true
				dedupDeps = append(dedupDeps, depKey)
				inDegree[i]++
				dependents[depIdx] = append(dependents[depIdx], i)
			}
		}
		cleaned[i].DependsOn = dedupDeps
	}

	// Kahn's algorithm preserving original declaration order when multiple nodes have in-degree 0.
	var queue []int
	for i, deg := range inDegree {
		if deg == 0 {
			queue = append(queue, i)
		}
	}

	ordered := make([]adapters.PlannedSubtask, 0, len(cleaned))
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		ordered = append(ordered, cleaned[cur])
		for _, next := range dependents[cur] {
			inDegree[next]--
			if inDegree[next] == 0 {
				queue = append(queue, next)
			}
		}
	}

	if len(ordered) != len(cleaned) {
		return nil, fmt.Errorf("subtask dependency graph contains a cycle")
	}
	return ordered, nil
}
