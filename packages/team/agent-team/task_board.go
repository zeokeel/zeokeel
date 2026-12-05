// Port of DSH packages/team/agent-team/src/task-board.ts.
//
// Shared Team task DAG commands and runtime-enriched views.

package agentteam

import (
	"context"
	"strconv"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// taskGraphErrorCodes maps shared task-graph validation onto stable command
// error codes.
var taskGraphErrorCodes = map[TeamTaskGraphViolation]string{
	GraphMissing:   CodeTaskNotFound,
	GraphDuplicate: CodeInvalidArgument,
	GraphCycle:     CodeTaskDependencyCycle,
}

// TeamTaskBoard owns Team task limits, authorization, transitions, and
// derived views.
type TeamTaskBoard struct {
	ctx      cordis.Context
	journal  *TeamJournal
	maxTasks int64
}

// NewTeamTaskBoard creates the task board for one Team service.
func NewTeamTaskBoard(ctx cordis.Context, journal *TeamJournal, maxTasks int64) *TeamTaskBoard {
	return &TeamTaskBoard{ctx: ctx, journal: journal, maxTasks: maxTasks}
}

// state reads the board's authoritative state and requires Team mode.
func (b *TeamTaskBoard) state(root agent.Agent) (*TeamProjectionState, error) {
	state, err := b.journal.state(root)
	if err != nil {
		return nil, err
	}
	if !state.EnabledSet || !state.Enabled {
		return nil, NewTeamError("enable Agent Teams for this Session before using the task board", CodeDisabled)
	}
	return state, nil
}

// Create creates one unowned pending task in the Team Lead log.
func (b *TeamTaskBoard) Create(caller, root agent.Agent, request CreateTeamTaskRequest, signal context.Context) (TeamTaskView, error) {
	return transact(b.journal, root.ID(), func() (TeamTaskView, error) {
		if aborted(signal) {
			return TeamTaskView{}, context.Canceled
		}
		state, err := b.state(root)
		if err != nil {
			return TeamTaskView{}, err
		}
		active := 0
		for _, task := range state.Tasks {
			if task.Status != TaskDeleted {
				active++
			}
		}
		if int64(active) >= b.maxTasks {
			return TeamTaskView{}, NewTeamError("Team task limit "+strconv.FormatInt(b.maxTasks, 10)+" reached", CodeTaskLimit)
		}
		id := NewTeamTaskID("task-" + strconv.FormatInt(state.NextTaskNumber, 10))
		for _, task := range state.Tasks {
			if task.ID == id {
				return TeamTaskView{}, NewTeamError("Team task id space exhausted", CodeTaskLimit)
			}
		}
		subject, err := requiredText(request.Subject, "subject", 200)
		if err != nil {
			return TeamTaskView{}, err
		}
		description, err := requiredText(request.Description, "description", 16384)
		if err != nil {
			return TeamTaskView{}, err
		}
		blockedBy, err := b.dependencies(request.BlockedBy, state, "")
		if err != nil {
			return TeamTaskView{}, err
		}
		writeScopes, err := b.writeScopes(request.WriteScopes)
		if err != nil {
			return TeamTaskView{}, err
		}
		task := TeamTaskSnapshot{
			ID: id, Revision: 1, Subject: subject, Description: description,
			Status: TaskPending, BlockedBy: blockedBy, WriteScopes: writeScopes,
		}
		if err := b.assertTaskGraph(state, task); err != nil {
			return TeamTaskView{}, err
		}
		// The transaction queue may outlive its caller.
		if err := b.assertCallerRooted(caller); err != nil {
			return TeamTaskView{}, err
		}
		if err := b.journal.appendAndFlush(root, task); err != nil {
			return TeamTaskView{}, err
		}
		return ProjectTaskView(&state.TeamState, task), nil
	})
}

// Get returns one task, including a deleted tombstone.
func (b *TeamTaskBoard) Get(root agent.Agent, id TeamTaskID) (TeamTaskView, error) {
	state, err := b.state(root)
	if err != nil {
		return TeamTaskView{}, err
	}
	for _, task := range state.Tasks {
		if task.ID == id {
			return ProjectTaskView(&state.TeamState, task), nil
		}
	}
	return TeamTaskView{}, NewTeamError(`team task "`+id+`" not found`, CodeTaskNotFound)
}

// List lists current non-deleted tasks in numeric creation order.
func (b *TeamTaskBoard) List(root agent.Agent) ([]TeamTaskView, error) {
	state, err := b.state(root)
	if err != nil {
		return nil, err
	}
	views := []TeamTaskView{}
	for _, task := range state.Tasks {
		if task.Status == TaskDeleted {
			continue
		}
		views = append(views, ProjectTaskView(&state.TeamState, task))
	}
	return views, nil
}

// Update applies one authorized compare-and-set task transition.
func (b *TeamTaskBoard) Update(caller, root agent.Agent, request UpdateTeamTaskRequest, signal context.Context) (TeamTaskView, error) {
	return transact(b.journal, root.ID(), func() (TeamTaskView, error) {
		if aborted(signal) {
			return TeamTaskView{}, context.Canceled
		}
		state, err := b.state(root)
		if err != nil {
			return TeamTaskView{}, err
		}
		var current *TeamTaskSnapshot
		for i := range state.Tasks {
			if state.Tasks[i].ID == request.TaskID {
				current = &state.Tasks[i]
				break
			}
		}
		if current == nil {
			return TeamTaskView{}, NewTeamError(`team task "`+request.TaskID+`" not found`, CodeTaskNotFound)
		}
		if current.Revision != request.ExpectedRevision {
			return TeamTaskView{}, NewTeamError(
				`stale team task "`+current.ID+`" revision `+strconv.FormatInt(request.ExpectedRevision, 10)+
					"; current revision is "+strconv.FormatInt(current.Revision, 10),
				CodeTaskStaleRevision)
		}
		if current.Status == TaskDeleted {
			return TeamTaskView{}, NewTeamError(`team task "`+current.ID+`" is deleted`, CodeTaskDeleted)
		}
		lead := caller.ID() == root.ID()
		owner := current.OwnerID != "" && current.OwnerID == string(caller.ID())
		authorizeOwner := func() error {
			if !lead && !owner {
				return NewTeamError("task mutation requires its owner or Team Lead", CodeTaskUnauthorized)
			}
			return nil
		}
		var next TeamTaskSnapshot
		switch request.Action {
		case ActionClaim:
			if current.OwnerID != "" && current.OwnerID != string(caller.ID()) {
				return TeamTaskView{}, NewTeamError(`team task "`+current.ID+`" is owned by another member`, CodeTaskAlreadyClaimed)
			}
			if current.Status != TaskPending {
				return TeamTaskView{}, NewTeamError(`team task "`+current.ID+`" is `+current.Status+"; claim requires pending", CodeTaskBlocked)
			}
			if !TaskReady(&state.TeamState, *current) {
				return TeamTaskView{}, NewTeamError(`team task "`+current.ID+`" has unfinished dependencies; complete them before claiming`, CodeTaskBlocked)
			}
			names, err := b.namesOf(caller)
			if err != nil {
				return TeamTaskView{}, err
			}
			next = withoutOwner(*current)
			next.Status = TaskInProgress
			next.OwnerID = string(caller.ID())
			if names.Self != string(caller.ID()) {
				next.OwnerName = names.Self
			}
		case ActionRelease:
			if err := authorizeOwner(); err != nil {
				return TeamTaskView{}, err
			}
			if current.Status != TaskInProgress {
				return TeamTaskView{}, NewTeamError("only an in-progress task can be released", CodeTaskInvalidTransition)
			}
			next = withoutOwner(*current)
			next.Status = TaskPending
		case ActionEdit:
			if err := authorizeOwner(); err != nil {
				return TeamTaskView{}, err
			}
			if request.Subject == nil && request.Description == nil && request.WriteScopes == nil {
				return TeamTaskView{}, NewTeamError("task edit requires subject, description, or write_scopes", CodeInvalidArgument)
			}
			next = *current
			if request.Subject != nil {
				subject, err := requiredText(*request.Subject, "subject", 200)
				if err != nil {
					return TeamTaskView{}, err
				}
				next.Subject = subject
			}
			if request.Description != nil {
				description, err := requiredText(*request.Description, "description", 16384)
				if err != nil {
					return TeamTaskView{}, err
				}
				next.Description = description
			}
			if request.WriteScopes != nil {
				scopes, err := b.writeScopes(request.WriteScopes)
				if err != nil {
					return TeamTaskView{}, err
				}
				next.WriteScopes = scopes
			}
		case ActionSetDependencies:
			if err := authorizeOwner(); err != nil {
				return TeamTaskView{}, err
			}
			if request.BlockedBy == nil {
				return TeamTaskView{}, NewTeamError("set_dependencies requires blocked_by", CodeInvalidArgument)
			}
			blockedBy, err := b.dependencies(request.BlockedBy, state, current.ID)
			if err != nil {
				return TeamTaskView{}, err
			}
			next = *current
			next.BlockedBy = blockedBy
		case ActionComplete:
			if err := authorizeOwner(); err != nil {
				return TeamTaskView{}, err
			}
			if current.Status != TaskInProgress {
				return TeamTaskView{}, NewTeamError("only an in-progress task can complete", CodeTaskInvalidTransition)
			}
			next = *current
			next.Status = TaskCompleted
		case ActionReopen:
			if err := authorizeOwner(); err != nil {
				return TeamTaskView{}, err
			}
			if current.Status != TaskCompleted {
				return TeamTaskView{}, NewTeamError("only a completed task can reopen", CodeTaskInvalidTransition)
			}
			next = withoutOwner(*current)
			next.Status = TaskPending
		case ActionReassign:
			if !lead {
				return TeamTaskView{}, NewTeamError("only the Team Lead can reassign tasks", CodeLeadRequired)
			}
			if current.Status != TaskPending && current.Status != TaskInProgress {
				return TeamTaskView{}, NewTeamError("only a pending or in-progress task can be reassigned", CodeTaskInvalidTransition)
			}
			if request.Owner == nil {
				next = withoutOwner(*current)
				next.Status = TaskPending
				break
			}
			if !TaskReady(&state.TeamState, *current) {
				return TeamTaskView{}, NewTeamError(`team task "`+current.ID+`" is blocked`, CodeTaskBlocked)
			}
			assignee, err := b.resolveAssignee(root, *request.Owner, signal)
			if err != nil {
				return TeamTaskView{}, err
			}
			next = withoutOwner(*current)
			next.Status = TaskInProgress
			next.OwnerID = string(assignee.OwnerID)
			next.OwnerName = assignee.OwnerName
		case ActionDelete:
			if err := authorizeOwner(); err != nil {
				return TeamTaskView{}, err
			}
			for _, dependent := range state.Tasks {
				if dependent.Status != TaskDeleted && dependent.ID != current.ID && containsTaskID(dependent.BlockedBy, current.ID) {
					return TeamTaskView{}, NewTeamError(`team task "`+current.ID+`" still blocks "`+dependent.ID+`"`, CodeTaskHasDependents)
				}
			}
			next = *current
			next.Status = TaskDeleted
		default:
			return TeamTaskView{}, NewTeamError("unsupported task action "+request.Action, CodeInvalidArgument)
		}
		task := next
		task.Revision = current.Revision + 1
		if err := b.assertTaskGraph(state, task); err != nil {
			return TeamTaskView{}, err
		}
		if aborted(signal) {
			return TeamTaskView{}, context.Canceled
		}
		// Queueing and assignee discovery may outlive the caller.
		if err := b.assertCallerRooted(caller); err != nil {
			return TeamTaskView{}, err
		}
		if err := b.journal.appendAndFlush(root, task); err != nil {
			return TeamTaskView{}, err
		}
		return ProjectTaskView(&state.TeamState, task), nil
	})
}

// assignee is one resolved task owner.
type assignee struct {
	OwnerID   session.SessionID
	OwnerName string
}

// resolveAssignee resolves a task owner through the same durable tree used by
// Agent discovery.
func (b *TeamTaskBoard) resolveAssignee(root agent.Agent, target session.SessionID, signal context.Context) (assignee, error) {
	if target == root.ID() {
		names, err := b.namesOf(root)
		if err != nil {
			return assignee{}, err
		}
		return assignee{OwnerID: target, OwnerName: names.Self}, nil
	}
	descendants, err := b.listDescendants(root.ID(), signal)
	if err != nil {
		return assignee{}, err
	}
	for _, entry := range descendants {
		if entry.Kind != "diagnostic" && entry.Mode == "continuable" && entry.ID == target {
			ownerName := ""
			if entry.Path != nil {
				ownerName = *entry.Path
			}
			return assignee{OwnerID: target, OwnerName: ownerName}, nil
		}
	}
	return assignee{}, NewTeamError(`agent "`+string(target)+`" is not a continuable descendant of this task board's root`, CodeMemberNotFound)
}

// dependencies validates and de-duplicates dependency ids against the current
// task graph.
func (b *TeamTaskBoard) dependencies(values []TeamTaskID, state *TeamProjectionState, self TeamTaskID) ([]TeamTaskID, error) {
	seen := map[TeamTaskID]bool{}
	result := make([]TeamTaskID, 0, len(values))
	for _, id := range values {
		if self != "" && id == self {
			return nil, NewTeamError("a team task cannot block itself", CodeTaskDependencyCycle)
		}
		if seen[id] {
			return nil, NewTeamError(`duplicate blocker "`+id+`"`, CodeInvalidArgument)
		}
		found := false
		for _, candidate := range state.Tasks {
			if candidate.ID == id {
				if candidate.Status == TaskDeleted {
					break
				}
				found = true
				break
			}
		}
		if !found {
			return nil, NewTeamError(`blocker task "`+id+`" not found`, CodeTaskNotFound)
		}
		seen[id] = true
		result = append(result, id)
	}
	return result, nil
}

// writeScopes normalizes and de-duplicates task write scopes.
func (b *TeamTaskBoard) writeScopes(values []string) ([]string, error) {
	result := []string{}
	seen := map[string]bool{}
	for _, value := range values {
		normalized, err := writeScope(value)
		if err != nil {
			return nil, err
		}
		if seen[normalized] {
			continue
		}
		seen[normalized] = true
		result = append(result, normalized)
	}
	return result, nil
}

// assertTaskGraph maps shared task-graph validation onto stable command error
// codes.
func (b *TeamTaskBoard) assertTaskGraph(state *TeamProjectionState, candidate TeamTaskSnapshot) error {
	err := AssertTaskGraphCandidate(state.Tasks, candidate)
	if err == nil {
		return nil
	}
	graphError, ok := err.(*TeamTaskGraphError)
	if !ok {
		return err
	}
	return NewTeamErrorCause(graphError.Message, taskGraphErrorCodes[graphError.Violation], graphError)
}

// assertCallerRooted fails when the caller has lost its live subagent root.
func (b *TeamTaskBoard) assertCallerRooted(caller agent.Agent) error {
	runtime, ok := cordis.Get(b.ctx, subagent.Key)
	if !ok || runtime == nil {
		return NewTeamError("the subagent service is unavailable", CodeStateCorrupt)
	}
	_, err := runtime.RootOf(caller)
	return err
}

// namesOf reads the caller's model-facing names.
func (b *TeamTaskBoard) namesOf(a agent.Agent) (subagent.MemberNames, error) {
	runtime, ok := cordis.Get(b.ctx, subagent.Key)
	if !ok || runtime == nil {
		return subagent.MemberNames{}, NewTeamError("the subagent service is unavailable", CodeStateCorrupt)
	}
	return runtime.NamesOf(a)
}

// listDescendants lists the root's reachable descendants.
func (b *TeamTaskBoard) listDescendants(rootID session.SessionID, signal context.Context) ([]subagent.ListEntry, error) {
	runtime, ok := cordis.Get(b.ctx, subagent.Key)
	if !ok || runtime == nil {
		return nil, NewTeamError("the subagent service is unavailable", CodeStateCorrupt)
	}
	return runtime.ListDescendants(rootID, signal)
}

// withoutOwner removes both optional owner fields.
func withoutOwner(task TeamTaskSnapshot) TeamTaskSnapshot {
	task.OwnerID = ""
	task.OwnerName = ""
	return task
}

// containsTaskID reports whether ids contains id.
func containsTaskID(ids []TeamTaskID, id TeamTaskID) bool {
	for _, candidate := range ids {
		if candidate == id {
			return true
		}
	}
	return false
}

// aborted reports whether the signal is already cancelled.
func aborted(signal context.Context) bool {
	return signal != nil && signal.Err() != nil
}
