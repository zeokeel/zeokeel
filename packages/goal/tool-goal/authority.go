// Port of DSH packages/goal/tool-goal/src/authority.ts.
//
// Execution-time authority checks for the model-facing goal tools.

package toolgoal

import (
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/goal/goal"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// GoalToolExecution is the calling agent plus the immutable event cut and
// open-turn start seq used for authority checks.
type GoalToolExecution struct {
	Agent            coreagent.Agent
	Events           []session.SessionEvent
	OpenTurnStartSeq session.SessionSeq
}

// Authority kinds.
const (
	AuthorityDirectHuman = "direct-human"
	AuthorityGoalRound   = "goal-round"
)

// GoalToolAuthority is the hard authority granted to one state-changing
// call; Goal is set for a goal-round grant.
type GoalToolAuthority struct {
	Kind string
	Goal *goal.GoalView
}

// reject is one structured tool-policy failure.
func reject(message string, code ...string) error {
	c := "GOAL_TOOL_AUTHORITY_REQUIRED"
	if len(code) > 0 {
		c = code[0]
	}
	return dsherror.New(message, c, nil)
}

// openTurnEvents resolves the immutable event cut and open-turn boundary.
func openTurnEvents(agents *coreagent.AgentRegistry, agent coreagent.Agent) ([]session.SessionEvent, session.SessionSeq, error) {
	events := agent.Session().SnapshotEvents(0, -1)
	boundary := agents.TurnBoundaryOf(agent.Session())
	if boundary == nil || boundary.OpenTurnStartSeq == nil {
		return nil, 0, reject("goal tools require an open model turn", "GOAL_TOOL_DRIVER_REQUIRED")
	}
	return events, *boundary.OpenTurnStartSeq, nil
}

// goalToolExecution resolves and authenticates the calling agent and its
// driver boundary.
func goalToolExecution(agents *coreagent.AgentRegistry, exec *tools.ToolExecution) (*GoalToolExecution, error) {
	agent := exec.Agent
	if agent == nil {
		return nil, reject("goal tools require a calling agent", "GOAL_TOOL_AGENT_REQUIRED")
	}
	live, _ := agents.Get(agent.ID())
	initiator, err := agents.CurrentInitiator(exec.Signal)
	if err != nil || live != agent || agent.Status() != coreagent.StatusRunning || initiator != agent {
		return nil, reject("goal tools require the exact live calling agent inside its active driver", "GOAL_TOOL_DRIVER_REQUIRED")
	}
	events, start, err := openTurnEvents(agents, agent)
	if err != nil {
		return nil, err
	}
	return &GoalToolExecution{Agent: agent, Events: events, OpenTurnStartSeq: start}, nil
}

// someOpenTurnEvent reports whether the captured open turn contains an event
// accepted by predicate.
func someOpenTurnEvent(execution *GoalToolExecution, predicate func(source *sf.Object) bool) bool {
	for _, event := range execution.Events {
		if event.Seq <= execution.OpenTurnStartSeq || event.Type != session.EventUserMessage {
			continue
		}
		message, ok := sf.AsObject(event.Data)
		if !ok {
			continue
		}
		source, ok := sf.AsObject(message.At("source"))
		if ok && predicate(source) {
			return true
		}
	}
	return false
}

func sourceKind(source *sf.Object) string {
	kind, _ := sf.AsString(source.At("kind"))
	return kind
}

// hasDirectHumanInput reports host-attested human input in the current
// root-agent turn. An omitted `followup()` / `steer()` source resolves to
// `user`, so non-human producers must supply their own source.
func hasDirectHumanInput(agents *coreagent.AgentRegistry, execution *GoalToolExecution) bool {
	live, _ := agents.Get(execution.Agent.ID())
	if live != execution.Agent || execution.Agent.Session().Header().Origin == session.OriginSubagent {
		return false
	}
	return someOpenTurnEvent(execution, func(source *sf.Object) bool { return sourceKind(source) == "user" })
}

// isMatchingGoalRound reports whether this turn is the current goal's exact
// admitted round.
func isMatchingGoalRound(execution *GoalToolExecution, current *goal.GoalView) bool {
	return someOpenTurnEvent(execution, func(source *sf.Object) bool {
		if sourceKind(source) != goal.SourceKind {
			return false
		}
		id, _ := sf.AsString(source.At("goalId"))
		revision, revisionOK := sf.AsNumber(source.At("revision"))
		round, roundOK := sf.AsNumber(source.At("round"))
		return id == current.ID && revisionOK && revision == float64(current.Revision) &&
			roundOK && round == float64(current.RoundsStarted)
	})
}

// requireDirectHuman requires authority originating in a human message
// accepted by a runtime root.
func requireDirectHuman(agents *coreagent.AgentRegistry, execution *GoalToolExecution) error {
	if hasDirectHumanInput(agents, execution) {
		return nil
	}
	return reject("this goal operation requires a direct human turn on a top-level agent")
}

// completionAuthority resolves completion authority from either direct human
// input or the exact goal round.
func completionAuthority(agents *coreagent.AgentRegistry, goals *goal.GoalService, execution *GoalToolExecution) (GoalToolAuthority, error) {
	if hasDirectHumanInput(agents, execution) {
		return GoalToolAuthority{Kind: AuthorityDirectHuman}, nil
	}
	current, err := goals.Get(execution.Agent)
	if err != nil {
		return GoalToolAuthority{}, err
	}
	if current != nil && isMatchingGoalRound(execution, current) {
		return GoalToolAuthority{Kind: AuthorityGoalRound, Goal: current}, nil
	}
	return GoalToolAuthority{}, reject("complete and blocked require a direct human turn or the current goal round")
}
