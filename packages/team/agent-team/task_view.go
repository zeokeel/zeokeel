// Port of DSH packages/team/agent-team/src/task-view.ts.
//
// Pure task-view derivation shared by the task board and the client
// projection.

package agentteam

import "strings"

// scopesOverlap reports whether two normalized file or directory prefixes
// overlap on path components.
func scopesOverlap(left, right string) bool {
	return left == right || strings.HasPrefix(left, right+"/") || strings.HasPrefix(right, left+"/")
}

// TaskReady reports whether every current blocker of one task completed.
func TaskReady(state *TeamState, task TeamTaskSnapshot) bool {
	for _, id := range task.BlockedBy {
		found := false
		for _, candidate := range state.Tasks {
			if candidate.ID == id {
				found = true
				if candidate.Status != TaskCompleted {
					return false
				}
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// ProjectTaskView derives one task view with saved owner identity, readiness,
// and advisory write overlaps. Only pending and in-progress tasks warn about
// other in-progress tasks.
func ProjectTaskView(state *TeamState, task TeamTaskSnapshot) TeamTaskView {
	warnings := []string{}
	if task.Status == TaskPending || task.Status == TaskInProgress {
		seen := map[string]bool{}
		for _, other := range state.Tasks {
			if other.ID == task.ID || other.Status != TaskInProgress {
				continue
			}
			overlaps := false
			for _, left := range task.WriteScopes {
				for _, right := range other.WriteScopes {
					if scopesOverlap(left, right) {
						overlaps = true
						break
					}
				}
				if overlaps {
					break
				}
			}
			if overlaps {
				warning := "write scopes overlap with " + other.ID
				if !seen[warning] {
					seen[warning] = true
					warnings = append(warnings, warning)
				}
			}
		}
	}
	view := TeamTaskView{
		ID:                 task.ID,
		Revision:           task.Revision,
		Subject:            task.Subject,
		Description:        task.Description,
		Status:             task.Status,
		BlockedBy:          append([]TeamTaskID{}, task.BlockedBy...),
		WriteScopes:        append([]string{}, task.WriteScopes...),
		OwnerID:            task.OwnerID,
		OwnerName:          task.OwnerName,
		Ready:              task.Status == TaskPending && TaskReady(state, task),
		WriteScopeWarnings: warnings,
	}
	return view
}
