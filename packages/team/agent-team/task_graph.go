// Port of DSH packages/team/agent-team/src/task-graph.ts.
//
// Complete dependency validation for current Team task snapshots.

package agentteam

import "fmt"

// TeamTaskGraphViolation is a task dependency relation rejected by the shared
// graph validator.
type TeamTaskGraphViolation = string

// Graph violations.
const (
	GraphMissing   TeamTaskGraphViolation = "missing"
	GraphDuplicate TeamTaskGraphViolation = "duplicate"
	GraphCycle     TeamTaskGraphViolation = "cycle"
)

// TeamTaskGraphError is the package-private task dependency failure retained
// for command error mapping.
type TeamTaskGraphError struct {
	Message   string
	Violation TeamTaskGraphViolation
}

// Error implements error.
func (e *TeamTaskGraphError) Error() string { return e.Message }

// AssertTaskGraphCandidate validates the complete active task graph after
// replacing one candidate snapshot.
func AssertTaskGraphCandidate(current []TeamTaskSnapshot, candidate TeamTaskSnapshot) error {
	tasks := make(map[TeamTaskID]TeamTaskSnapshot, len(current)+1)
	order := make([]TeamTaskID, 0, len(current)+1)
	for _, task := range current {
		if _, ok := tasks[task.ID]; !ok {
			order = append(order, task.ID)
		}
		tasks[task.ID] = task
	}
	if _, ok := tasks[candidate.ID]; !ok {
		order = append(order, candidate.ID)
	}
	tasks[candidate.ID] = candidate

	for _, id := range order {
		task := tasks[id]
		if task.Status == TaskDeleted {
			continue
		}
		seen := map[TeamTaskID]bool{}
		for _, blockerID := range task.BlockedBy {
			if blockerID == task.ID {
				return &TeamTaskGraphError{
					Message:   fmt.Sprintf(`team task "%s" cannot block itself`, task.ID),
					Violation: GraphCycle,
				}
			}
			if seen[blockerID] {
				return &TeamTaskGraphError{
					Message:   fmt.Sprintf(`team task "%s" repeats blocker "%s"`, task.ID, blockerID),
					Violation: GraphDuplicate,
				}
			}
			blocker, ok := tasks[blockerID]
			if !ok || blocker.Status == TaskDeleted {
				return &TeamTaskGraphError{
					Message:   fmt.Sprintf(`blocker task "%s" for "%s" is missing or deleted`, blockerID, task.ID),
					Violation: GraphMissing,
				}
			}
			seen[blockerID] = true
		}
	}

	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	marks := map[TeamTaskID]int{}
	var visit func(id TeamTaskID) error
	visit = func(id TeamTaskID) error {
		if marks[id] == visiting {
			return &TeamTaskGraphError{
				Message:   fmt.Sprintf(`task dependency cycle includes "%s"`, id),
				Violation: GraphCycle,
			}
		}
		if marks[id] == visited {
			return nil
		}
		task, ok := tasks[id]
		if !ok || task.Status == TaskDeleted {
			return nil
		}
		marks[id] = visiting
		for _, blockerID := range task.BlockedBy {
			if err := visit(blockerID); err != nil {
				return err
			}
		}
		marks[id] = visited
		return nil
	}
	for _, id := range order {
		if err := visit(id); err != nil {
			return err
		}
	}
	return nil
}
