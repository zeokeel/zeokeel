// Port of DSH packages/goal/tool-goal/src/index.ts.
//
// Model-facing `get_goal`, `create_goal`, and `update_goal` tools over the
// persisted same-session goal domain.

package toolgoal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/goal/goal"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the DSH plugin `name` export.
const Name = "tool-goal"

// SourceKind is the `tool-goal` message source kind of the wrap-up context.
const SourceKind = "tool-goal"

// Config is the model policy and hard lower bounds for goal-state updates.
type Config struct {
	// BlockedAfterConsecutiveRounds is the minimum admitted goal rounds
	// before the model may self-report `blocked` (nil = 3).
	BlockedAfterConsecutiveRounds *float64 `json:"blockedAfterConsecutiveRounds"`
}

// ConfigSchema is the DSH `Config` schema.
var ConfigSchema = z.Object(
	z.Field("blockedAfterConsecutiveRounds", z.Number().Step(1).Min(1).Default(3)),
)

// Update actions.
var updateActions = []any{"edit", "pause", "resume", "complete", "blocked"}

const createDescription = "Create a persisted goal that keeps this session working across automatic continuation rounds. " +
	`Use it when the direct human request is a long-running objective, even if the user did not say "goal"; ` +
	"not for single-turn work."

const getDescription = "Read the current session goal, including the id and revision that update_goal requires."

const retirement = "The goal-management tools are no longer available. Their guidance no longer applies."

// blockedReasonValue is the compact blocked reason.
type blockedReasonValue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// goalBody is the compact goal object of a goal-tool result.
type goalBody struct {
	ID            string              `json:"id"`
	Revision      int64               `json:"revision"`
	Objective     string              `json:"objective"`
	Phase         string              `json:"phase"`
	RoundsStarted int64               `json:"roundsStarted"`
	MaxGoalRounds int64               `json:"maxGoalRounds"`
	BlockedReason *blockedReasonValue `json:"blockedReason,omitempty"`
}

// GoalToolValue is the canonical goal-tool output: `{goal: null}` or the
// compact goal plus its activation.
type GoalToolValue struct {
	Goal       *goalBody `json:"goal"`
	Activation string    `json:"activation,omitempty"`
}

var goalValueSchema = tools.ValueSchemaSpec{OneOf: []tools.ValueSchemaSpec{
	{
		Type: "object", AdditionalProperties: tools.Bool(false),
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("goal", tools.ValueSchemaSpec{Type: "null", Required: true}),
		},
	},
	{
		Type: "object", AdditionalProperties: tools.Bool(false),
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("goal", tools.ValueSchemaSpec{
				Type: "object", AdditionalProperties: tools.Bool(false), Required: true,
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true}),
					tools.Prop("revision", tools.ValueSchemaSpec{Type: "integer", Required: true}),
					tools.Prop("objective", tools.ValueSchemaSpec{Type: "string", Required: true}),
					tools.Prop("phase", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: []any{"active", "paused", "blocked", "complete"}}),
					tools.Prop("roundsStarted", tools.ValueSchemaSpec{Type: "integer", Required: true}),
					tools.Prop("maxGoalRounds", tools.ValueSchemaSpec{Type: "integer", Required: true}),
					tools.Prop("blockedReason", tools.ValueSchemaSpec{
						Type: "object", AdditionalProperties: tools.Bool(false),
						Properties: tools.ParameterSchemaSpec{
							tools.Prop("code", tools.ValueSchemaSpec{Type: "string", Required: true}),
							tools.Prop("message", tools.ValueSchemaSpec{Type: "string", Required: true}),
						},
					}),
				},
			}),
			tools.Prop("activation", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: []any{"armed", "disarmed"}}),
		},
	},
}}

// guidance renders policy guidance with its deployment-selected blocked threshold.
func guidance(blockedAfter int64) string {
	return "create_goal may infer goal intent from a direct human request in any language. " +
		"After session resume or fork, an active goal is disarmed: when " +
		"a human asks to continue or resume in any wording or language, use update_goal action " +
		"resume to rearm it. Mark complete only when the objective is actually achieved. Mark " +
		fmt.Sprintf("blocked only after the same blocking condition persists for at least %d ", blockedAfter) +
		"consecutive goal rounds, and report that concrete condition in blocked_reason; difficulty, uncertainty, " +
		"or useful remaining work is not blocked."
}

const maxSafeInteger = 1<<53 - 1

func isSafeInteger(value float64) bool {
	return value == math.Trunc(value) && math.Abs(value) <= maxSafeInteger
}

// resolveConfig validates config even when Apply is called directly.
func resolveConfig(config Config) (int64, error) {
	blockedAfter := 3.0
	if config.BlockedAfterConsecutiveRounds != nil {
		blockedAfter = *config.BlockedAfterConsecutiveRounds
	}
	if !isSafeInteger(blockedAfter) || blockedAfter < 1 {
		return 0, fmt.Errorf("blockedAfterConsecutiveRounds must be a positive safe integer")
	}
	return int64(blockedAfter), nil
}

// hasText reports meaningful optional text rather than a strict-schema empty filler.
func hasText(value *string) bool { return value != nil && *value != "" }

// hasRoundCap reports a meaningful optional round cap rather than a zero filler.
func hasRoundCap(value *float64) bool { return value != nil && *value != 0 }

// roundCap passes a model round cap to the goal service: a value that is
// not a safe integer becomes 0, which the service rejects with the same
// GOAL_INVALID_MAX_ROUNDS failure it gives any invalid cap.
func roundCap(value float64) *int64 {
	var rounds int64
	if isSafeInteger(value) {
		rounds = int64(value)
	}
	return &rounds
}

// goalRef builds the exact compare-and-set ref from model arguments.
func goalRef(goalID string, revision float64) (goal.GoalRef, error) {
	if goalID == "" || goalID != jsTrim(goalID) || !isSafeInteger(revision) || revision < 1 {
		return goal.GoalRef{}, dsherror.New("goal_id must be non-empty and revision must be a positive safe integer", "GOAL_TOOL_INVALID_UPDATE", nil)
	}
	return goal.GoalRef{ID: goal.GoalID(goalID), Revision: int64(revision)}, nil
}

// goalValue is the stable compact model result; activation is an
// observation, not replay state.
func goalValue(view *goal.GoalView) GoalToolValue {
	if view == nil {
		return GoalToolValue{}
	}
	body := &goalBody{
		ID: string(view.ID), Revision: view.Revision, Objective: view.Objective, Phase: view.Phase,
		RoundsStarted: view.RoundsStarted, MaxGoalRounds: view.MaxGoalRounds,
	}
	if view.BlockedReason != nil {
		body.BlockedReason = &blockedReasonValue{Code: view.BlockedReason.Code, Message: view.BlockedReason.Message}
	}
	return GoalToolValue{Goal: body, Activation: view.Activation}
}

func viewOf(view goal.GoalView, err error) (GoalToolValue, error) {
	if err != nil {
		return GoalToolValue{}, err
	}
	return goalValue(&view), nil
}

// stringify is JavaScript JSON.stringify for these plain values.
func stringify(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	text := strings.TrimSuffix(buffer.String(), "\n")
	return strings.NewReplacer(` `, " ", ` `, " ").Replace(text)
}

func output[A any]() tools.DefineToolOutput[A, GoalToolValue] {
	return tools.DefineToolOutput[A, GoalToolValue]{
		Schema: goalValueSchema,
		Render: func(_ A, value GoalToolValue) []llm.ContentBlock {
			return []llm.ContentBlock{llm.TextBlock(stringify(value))}
		},
	}
}

// present is the generic, args-only pending presentation shared by the goal tools.
func present(title string, kind tools.ToolCallKind, rawInput any) tools.ToolCallView {
	return tools.GenericCallView{Title: title, Kind: kind, RawInput: rawInput}
}

type createArgs struct {
	Objective     string   `json:"objective"`
	MaxGoalRounds *float64 `json:"max_goal_rounds,omitempty"`
}

type updateArgs struct {
	GoalID        string   `json:"goal_id"`
	Revision      float64  `json:"revision"`
	Action        string   `json:"action"`
	Objective     *string  `json:"objective,omitempty"`
	MaxGoalRounds *float64 `json:"max_goal_rounds,omitempty"`
	BlockedReason *string  `json:"blocked_reason,omitempty"`
}

// toolSourceRaw is the `tool-goal` message source in DSH field order.
func toolSourceRaw(summary string) json.RawMessage {
	return json.RawMessage(`{"kind":"tool-goal","form":"notice","summary":` + stringify(llm.BoundContextSummary(summary)) + `}`)
}

// Plugin is the `@deepseek-ai/dsh-tool-goal` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `inject = ['agents', 'goals', 'tools', 'systemPrompt']`.
func (*Plugin) Inject() []string {
	return []string{coreagent.ServiceName, goal.ServiceName, tools.ServiceName, systemprompt.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin (DSH `apply`).
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := z.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	return Apply(ctx, config)
}

// Apply registers the three goal tools and their shared policy section
// (DSH `apply`). Invalid config fails before anything registers.
func Apply(ctx cordis.Context, config Config) error {
	blockedAfter, err := resolveConfig(config)
	if err != nil {
		return err
	}
	agents, _ := cordis.Get(ctx, coreagent.Key)
	goals, _ := cordis.Get(ctx, goal.Key)
	registry, _ := cordis.Get(ctx, tools.Key)
	prompt, _ := cordis.Get(ctx, systemprompt.Key)

	getGoal, err := tools.DefineTool(tools.DefineToolOptions[struct{}, GoalToolValue]{
		Name:        "get_goal",
		Description: getDescription,
		Parameters:  tools.ParameterSchemaSpec{},
		Output:      output[struct{}](),
		Execute: func(_ struct{}, exec *tools.ToolExecution) (GoalToolValue, error) {
			execution, err := goalToolExecution(agents, exec)
			if err != nil {
				return GoalToolValue{}, err
			}
			current, err := goals.Get(execution.Agent)
			if err != nil {
				return GoalToolValue{}, err
			}
			return goalValue(current), nil
		},
		PresentCall: func(struct{}) tools.ToolCallView { return present("Read current goal", tools.KindRead, nil) },
	})
	if err != nil {
		return err
	}

	createGoal, err := tools.DefineTool(tools.DefineToolOptions[createArgs, GoalToolValue]{
		Name:        "create_goal",
		Description: createDescription,
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("objective", tools.ValueSchemaSpec{
				Type: "string", Required: true,
				Description: "The concrete completion objective inferred from the direct human request.",
			}),
			tools.Prop("max_goal_rounds", tools.ValueSchemaSpec{
				Type:        "number",
				Description: "Optional positive safe-integer limit on automatic continuation rounds.",
			}),
		},
		Output: output[createArgs](),
		Execute: func(args createArgs, exec *tools.ToolExecution) (GoalToolValue, error) {
			execution, err := goalToolExecution(agents, exec)
			if err != nil {
				return GoalToolValue{}, err
			}
			if err := requireDirectHuman(agents, execution); err != nil {
				return GoalToolValue{}, err
			}
			request := goal.CreateGoalRequest{Objective: args.Objective}
			if args.MaxGoalRounds != nil {
				request.MaxGoalRounds = roundCap(*args.MaxGoalRounds)
			}
			return viewOf(goals.Create(execution.Agent, request))
		},
		PresentCall: func(args createArgs) tools.ToolCallView {
			return present("Create goal", tools.KindOther, args.Objective)
		},
	})
	if err != nil {
		return err
	}

	updateGoal, err := tools.DefineTool(tools.DefineToolOptions[updateArgs, GoalToolValue]{
		Name:        "update_goal",
		Description: "Update the current goal.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("goal_id", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Exact id returned by get_goal."}),
			tools.Prop("revision", tools.ValueSchemaSpec{Type: "number", Required: true, Description: "Exact positive revision returned by get_goal."}),
			tools.Prop("action", tools.ValueSchemaSpec{
				Type: "string", Required: true, Enum: updateActions,
				Description: "edit, pause, and resume require a direct top-level human request. complete and blocked are also allowed " +
					"during an automatic continuation of this goal; blocked is rejected before the configured minimum round count.",
			}),
			tools.Prop("objective", tools.ValueSchemaSpec{Type: "string", Description: "Replacement objective; valid only with action edit."}),
			tools.Prop("max_goal_rounds", tools.ValueSchemaSpec{Type: "number", Description: "Replacement cap; valid only with action edit."}),
			tools.Prop("blocked_reason", tools.ValueSchemaSpec{
				Type:        "string",
				Description: "Required only with action blocked: the concrete condition that persisted across rounds and blocks progress.",
			}),
		},
		Output: output[updateArgs](),
		Execute: func(args updateArgs, exec *tools.ToolExecution) (GoalToolValue, error) {
			execution, err := goalToolExecution(agents, exec)
			if err != nil {
				return GoalToolValue{}, err
			}
			ref, err := goalRef(args.GoalID, args.Revision)
			if err != nil {
				return GoalToolValue{}, err
			}
			switch args.Action {
			case "edit":
				if err := requireDirectHuman(agents, execution); err != nil {
					return GoalToolValue{}, err
				}
				var request goal.EditGoalRequest
				if hasText(args.Objective) {
					request.Objective = args.Objective
				}
				if hasRoundCap(args.MaxGoalRounds) {
					request.MaxGoalRounds = roundCap(*args.MaxGoalRounds)
				}
				return viewOf(goals.Edit(execution.Agent, ref, request))
			case "pause", "resume":
				if err := requireDirectHuman(agents, execution); err != nil {
					return GoalToolValue{}, err
				}
				current, err := goals.Get(execution.Agent)
				if err != nil {
					return GoalToolValue{}, err
				}
				if args.Action == "resume" && current != nil && current.ID == ref.ID && current.Revision == ref.Revision &&
					current.Phase == goal.PhasePaused {
					return GoalToolValue{}, dsherror.New("the model cannot resume a paused goal; the user must resume it", "GOAL_TOOL_RESUME_PAUSED", nil)
				}
				if args.Action == "pause" {
					return viewOf(goals.Pause(execution.Agent, ref))
				}
				return viewOf(goals.Resume(execution.Agent, ref))
			}
			authority, err := completionAuthority(agents, goals, execution)
			if err != nil {
				return GoalToolValue{}, err
			}
			if args.Action == "blocked" && (args.BlockedReason == nil || jsTrim(*args.BlockedReason) == "") {
				return GoalToolValue{}, dsherror.New("blocked_reason is required with action blocked", "GOAL_TOOL_INVALID_UPDATE", nil)
			}
			if args.Action == "blocked" && authority.Kind == AuthorityGoalRound && authority.Goal.RoundsStarted < blockedAfter {
				return GoalToolValue{}, dsherror.New(
					fmt.Sprintf("blocked requires at least %d consecutive goal rounds; current round is %d", blockedAfter, authority.Goal.RoundsStarted),
					"GOAL_TOOL_BLOCK_THRESHOLD", nil)
			}
			var view goal.GoalView
			if args.Action == "complete" {
				view, err = goals.Complete(execution.Agent, ref)
			} else {
				view, err = goals.Block(execution.Agent, ref, goal.GoalBlockReason{Code: "model-reported", Message: *args.BlockedReason})
			}
			if err != nil {
				return GoalToolValue{}, err
			}
			if authority.Kind == AuthorityGoalRound {
				var reason *string
				if args.Action != "complete" {
					reason = args.BlockedReason
				}
				exec.DeferContext(llm.CreateUserMessage(RenderWrapupContext(view.Objective, reason),
					llm.MessageSource{Kind: SourceKind, Raw: toolSourceRaw(args.Action + ": " + view.Objective)}))
			}
			return goalValue(&view), nil
		},
		PresentCall: func(args updateArgs) tools.ToolCallView {
			title := "Mark goal"
			if args.Action != "blocked" && args.Action != "" {
				title = strings.ToUpper(args.Action[:1]) + args.Action[1:] + " goal"
			}
			var rawInput any = args.GoalID
			switch {
			case args.Action == "blocked" && hasText(args.BlockedReason):
				rawInput = *args.BlockedReason
			case args.Action == "edit" && hasText(args.Objective):
				rawInput = *args.Objective
			case args.Action == "edit" && hasRoundCap(args.MaxGoalRounds):
				rawInput = *args.MaxGoalRounds
			}
			return present(title, tools.KindOther, rawInput)
		},
	})
	if err != nil {
		return err
	}

	retired := retirement
	if _, err := prompt.Section(ctx, systemprompt.PromptSection{
		Name:       "tool:goal",
		Order:      prompt.GetSectionOrder("TOOL_GOAL"),
		Text:       guidance(blockedAfter),
		Retirement: &retired,
	}); err != nil {
		return err
	}
	for _, definition := range []*tools.ToolDefinition{getGoal, createGoal, updateGoal} {
		if _, err := registry.Register(ctx, definition); err != nil {
			return err
		}
	}
	return nil
}

// jsTrim is JavaScript String.prototype.trim (Unicode White_Space plus line
// terminators and BOM).
func jsTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
			return true
		}
		return r >= 0x2000 && r <= 0x200a
	})
}
