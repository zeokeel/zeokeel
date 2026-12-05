// Port of DSH packages/goal/command-goal/src/index.ts.
//
// Human-facing `/goal` command over the persisted same-session goal domain.

package commandgoal

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/goal/goal"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// Name is DSH `export const name`.
const Name = "command-goal"

const usage = "Usage: /goal [<objective>|clear|edit <objective>|pause|resume]"

type commandKind int

const (
	kindShow commandKind = iota
	kindCreate
	kindEdit
	kindInvalidEdit
	kindPause
	kindResume
	kindClear
)

type goalCommand struct {
	kind      commandKind
	objective string
}

// editPrefix is DSH `/^edit(?=\s)/iu`.
var editPrefix = regexp.MustCompile(`(?i)^edit\s`)

// parseGoalCommand parses only the grammar owned by `/goal`; arbitrary other
// input is an objective.
func parseGoalCommand(rawInput string) goalCommand {
	input := strings.TrimSpace(rawInput)
	if input == "" {
		return goalCommand{kind: kindShow}
	}
	switch strings.ToLower(input) {
	case "clear":
		return goalCommand{kind: kindClear}
	case "pause":
		return goalCommand{kind: kindPause}
	case "resume":
		return goalCommand{kind: kindResume}
	case "edit":
		return goalCommand{kind: kindInvalidEdit}
	}
	if editPrefix.MatchString(input) {
		return goalCommand{kind: kindEdit, objective: strings.TrimSpace(input[4:])}
	}
	return goalCommand{kind: kindCreate, objective: input}
}

// phaseLabel is the human label for one durable goal phase.
func phaseLabel(phase goal.GoalPhase) string { return phase }

// commandHint lists the commands meaningful from one exact live state.
func commandHint(view goal.GoalView) string {
	switch view.Phase {
	case goal.PhaseActive:
		if view.Activation == goal.Armed {
			return "/goal edit <objective>, /goal pause, /goal clear"
		}
		return "/goal edit <objective>, /goal resume, /goal clear"
	case goal.PhaseComplete:
		return "/goal <objective>, /goal clear"
	default:
		return "/goal edit <objective>, /goal resume, /goal clear"
	}
}

// renderGoal renders direct UI output without exposing compare-and-set
// internals.
func renderGoal(title string, view goal.GoalView) (commands.CommandResult, error) {
	lines := []string{title, "Status: " + phaseLabel(view.Phase)}
	if view.Phase == goal.PhaseBlocked {
		if view.BlockedReason == nil {
			return commands.CommandResult{}, errors.New("blocked goal is missing its reason")
		}
		lines = append(lines, fmt.Sprintf("Blocker: %s: %s", view.BlockedReason.Code, view.BlockedReason.Message))
	}
	lines = append(lines,
		"Objective: "+view.Objective,
		fmt.Sprintf("Rounds: %d/%d", view.RoundsStarted, view.MaxGoalRounds),
		"Activation: "+view.Activation,
		"",
		"Commands: "+commandHint(view),
	)
	return commands.Success(strings.Join(lines, "\n")), nil
}

// missingGoal is the direct error for an operation that requires a goal.
func missingGoal(action string) commands.CommandResult {
	return commands.Failure(fmt.Sprintf("No goal is currently set; /goal %s requires one. %s", action, usage))
}

// submitObjectiveAttachments submits the invocation's admitted composer
// attachments as one model-visible user message ahead of the goal's next
// round.
func submitObjectiveAttachments(invocation commands.CommandInvocation) error {
	if len(invocation.Attachments) == 0 {
		return nil
	}
	content := append(append([]llm.ContentBlock{}, invocation.Attachments...), llm.TextBlock("Reference attachments for the goal objective."))
	return invocation.Agent.Followup(llm.CreateUserMessage(content, llm.MessageSource{Kind: "user"}))
}

func withAttachments(invocation commands.CommandInvocation, title string, view goal.GoalView, err error) (commands.CommandResult, error) {
	if err != nil {
		return commands.CommandResult{}, err
	}
	if err := submitObjectiveAttachments(invocation); err != nil {
		return commands.CommandResult{}, err
	}
	return renderGoal(title, view)
}

func rendered(title string, view goal.GoalView, err error) (commands.CommandResult, error) {
	if err != nil {
		return commands.CommandResult{}, err
	}
	return renderGoal(title, view)
}

// executeGoalCommand executes one parsed human command through the domain
// that owns persistence. A GoalError other than corrupt state becomes a
// direct command error.
func executeGoalCommand(goals goalDomain, invocation commands.CommandInvocation) (commands.CommandResult, error) {
	command := parseGoalCommand(invocation.RawInput)
	if len(invocation.Attachments) > 0 && command.kind != kindCreate && command.kind != kindEdit {
		return commands.Failure("Attachments only accompany a goal objective: /goal <objective> or /goal edit <objective>."), nil
	}
	result, err := runGoalCommand(goals, invocation, command)
	if err != nil {
		var goalError *goal.GoalError
		if errors.As(err, &goalError) && goalError.Code != goal.GOAL_STATE_CORRUPT {
			return commands.Failure("The goal command is not valid for the current state. Run /goal to view available commands."), nil
		}
		return commands.CommandResult{}, err
	}
	return result, nil
}

func runGoalCommand(goals goalDomain, invocation commands.CommandInvocation, command goalCommand) (commands.CommandResult, error) {
	agent := invocation.Agent
	current, err := goals.Get(agent)
	if err != nil {
		return commands.CommandResult{}, err
	}
	switch command.kind {
	case kindShow:
		if current == nil {
			return commands.Success("No goal is currently set.\n" + usage), nil
		}
		return renderGoal("Goal", *current)
	case kindInvalidEdit:
		return commands.Failure("Goal editing requires a replacement objective.\n" + usage), nil
	case kindCreate:
		if current != nil && current.Phase != goal.PhaseComplete {
			return commands.Failure(fmt.Sprintf("A goal is already %s. Use /goal edit <objective> to change it or /goal clear before replacing it.", phaseLabel(current.Phase))), nil
		}
		created, err := goals.Create(agent, goal.CreateGoalRequest{Objective: command.objective})
		return withAttachments(invocation, "Goal created", created, err)
	case kindEdit:
		if current == nil {
			return missingGoal("edit"), nil
		}
		if current.Phase == goal.PhaseComplete {
			replaced, err := goals.Create(agent, goal.CreateGoalRequest{Objective: command.objective})
			return withAttachments(invocation, "Goal created", replaced, err)
		}
		objective := command.objective
		edited, err := goals.Edit(agent, current.Ref(), goal.EditGoalRequest{Objective: &objective})
		return withAttachments(invocation, "Goal updated", edited, err)
	case kindPause:
		if current == nil {
			return missingGoal("pause"), nil
		}
		paused, err := goals.Pause(agent, current.Ref())
		return rendered("Goal paused", paused, err)
	case kindResume:
		if current == nil {
			return missingGoal("resume"), nil
		}
		resumed, err := goals.Resume(agent, current.Ref())
		return rendered("Goal resumed", resumed, err)
	case kindClear:
		if current == nil {
			return commands.Success("No goal to clear."), nil
		}
		if _, err := goals.Clear(agent, current.Ref()); err != nil {
			return commands.CommandResult{}, err
		}
		return commands.Success("Goal cleared."), nil
	default:
		return commands.CommandResult{}, fmt.Errorf("unknown goal command: %d", command.kind)
	}
}

// goalDomain is the part of `ctx.goals` the command drives.
type goalDomain interface {
	Get(agent coreagent.Agent) (*goal.GoalView, error)
	Create(agent coreagent.Agent, request goal.CreateGoalRequest) (goal.GoalView, error)
	Edit(agent coreagent.Agent, ref goal.GoalRef, request goal.EditGoalRequest) (goal.GoalView, error)
	Pause(agent coreagent.Agent, ref goal.GoalRef) (goal.GoalView, error)
	Resume(agent coreagent.Agent, ref goal.GoalRef) (goal.GoalView, error)
	Clear(agent coreagent.Agent, ref goal.GoalRef) (goal.GoalRef, error)
}

// Plugin is the `@deepseek-ai/dsh-command-goal` Loader row: it registers the
// Codex-shaped `/goal` command for every composed command adapter.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `export const inject = ['commands', 'goals']`.
func (*Plugin) Inject() []string { return []string{commands.ServiceName, goal.ServiceName} }

// Activate implements cordis.Plugin (DSH `apply`).
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	runtime, _ := ctx.Get(commands.Key)
	_, err := runtime.Register(ctx, commands.CommandDefinition{
		DefinitionID: commands.CommandDefinitionId(PackageName),
		Name:         "goal",
		Description:  "Set or view the goal for a long-running task",
		Input:        &commands.CommandInputDescriptor{Hint: "[<objective>|clear|edit <objective>|pause|resume]", Attachments: true},
		Handler: func(invocation commands.CommandInvocation) (commands.CommandResult, error) {
			// DSH reads `ctx.goals` per invocation.
			goals, ok := ctx.Get(goal.Key)
			if !ok || goals == nil {
				return commands.CommandResult{}, errors.New("command-goal: ctx.goals is unavailable")
			}
			return executeGoalCommand(goals, invocation)
		},
	})
	return err
}
