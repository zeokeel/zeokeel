// Port of DSH packages/plan/plan-mode/src/index.ts.
//
// Plan mode is logged per-agent collaboration state: while active, a
// deployment-owned guidance section is included in each model request, and
// `exit_plan_mode` presents the completed plan for user review, while the
// `/plan off` command lets a user leave directly. Sandbox mode and approval
// policy enforce restrictions independently and do not read or write plan
// state.
//
// The `plan` projection folds the session log, so resume and fork restore
// the state. User selections remain pending until the next accepted in-turn
// pre-step, which appends `plan/mode` only when the step is accepted.
//
// The exit tool is disclosed progressively: the service adds it for an Agent
// when that Agent's selected state first becomes active and keeps it for the
// rest of the Session.

package planmode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ServiceName is the `planMode` Context service name.
const ServiceName = "planMode"

// Key is the `ctx.planMode` service key.
var Key = cordis.NewServiceKey[*PlanModeController](ServiceName)

// ExitPlanMode is the model-facing exit tool's name, admitted once the
// Session enters plan mode.
const ExitPlanMode = "exit_plan_mode"

// SourcePlanMode is the `plan-mode` message source kind of a narration.
const SourcePlanMode = "plan-mode"

// EventAgentPresetSelected is the `agent-preset/selected` Session event
// (owned by dsh-agent-preset-registry; named here to avoid a dependency).
const EventAgentPresetSelected = "agent-preset/selected"

// PlanModeConfig is the deployment-owned plan guidance.
type PlanModeConfig struct {
	// Section is the guidance rendered as the `plan:policy` prompt section
	// while plan mode is active.
	Section string `json:"section"`
}

const (
	reviewID          = "plan-review"
	approveLabel      = "Approve"
	keepPlanningLabel = "Keep planning"
	exitDescription   = "Use only in plan mode. Present your plan for the user's review and, on approval, leave plan mode. " +
		"The user may approve (carry out the plan from your next step) or keep " +
		"planning — their feedback comes back in the tool result; revise and present again."
)

var headingLine = regexp.MustCompile(`^#{1,6}\s+(.+?)\s*$`)

// firstHeading is the plan's first markdown heading (any level).
func firstHeading(plan string) (string, bool) {
	for _, line := range strings.Split(plan, "\n") {
		if match := headingLine.FindStringSubmatch(line); match != nil {
			return match[1], true
		}
	}
	return "", false
}

var planHeading = regexp.MustCompile(`^#\s+\S`)

// ResolveConfig validates deployment-owned plan guidance. Missing, blank,
// non-string, or unknown fields fail at plugin load rather than being
// ignored. A nil config is DSH's constructor default `{ section: ” }`.
func ResolveConfig(config cordis.Value) (PlanModeConfig, error) {
	// A config object read from a YAML file is an ordered session-format
	// object (D12); the fields read the same either way.
	fields, ok := sf.Members(config)
	if config == nil {
		fields, ok = map[string]any{"section": ""}, true
	}
	if !ok {
		return PlanModeConfig{}, errors.New("PlanModeConfig needs a string `section`")
	}
	section, isString := fields["section"].(string)
	if !isString {
		return PlanModeConfig{}, errors.New("PlanModeConfig needs a string `section`")
	}
	if trimJS(section) == "" {
		return PlanModeConfig{}, errors.New("PlanModeConfig needs a non-empty `section`")
	}
	var unknown []string
	for key := range fields {
		if key != "section" {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return PlanModeConfig{}, fmt.Errorf("PlanModeConfig has unknown key(s) %s — config is { section }", strings.Join(unknown, ", "))
	}
	return PlanModeConfig{Section: section}, nil
}

func boolPointer(value bool) *bool { return &value }

// ApplyPlanEvent is the plan unit's pure fold.
func ApplyPlanEvent(state *PlanUnitState, event session.SessionEvent) *PlanUnitState {
	switch event.Type {
	case commands.EventCommandRun:
		data, err := session.DecodeData[commands.CommandRunData](event)
		if err != nil || data.Name != "plan" || data.Args == nil {
			return state
		}
		next := *state
		next.Running = &RunningPlanCommand{CommandID: data.CommandID, Wanted: trimJS(*data.Args) != "off"}
		return &next
	case commands.EventCommandDone:
		if state.Running == nil {
			return state
		}
		data, err := session.DecodeData[commands.CommandDoneData](event)
		if err != nil || data.CommandID != state.Running.CommandID {
			return state
		}
		next := *state
		next.Wanted = nil
		if data.Kind == commands.KindSuccess && state.Running.Wanted != state.Active {
			next.Wanted = boolPointer(state.Running.Wanted)
		}
		next.Running = nil
		return &next
	case EventPlanMode:
		data, err := session.DecodeData[PlanModeData](event)
		if err != nil {
			return state
		}
		return &PlanUnitState{Active: data.Active, Running: state.Running, Entered: state.Entered || data.Active}
	}
	return state
}

// PlanView maps unit state to its wire view.
func PlanView(state *PlanUnitState) PlanProjection {
	wanted := state.Wanted
	if state.Running != nil {
		wanted = &state.Running.Wanted
	}
	return PlanProjection{Active: state.Active, Pending: wanted != nil && *wanted != state.Active}
}

func decodePlanUnitState(raw json.RawMessage) (*PlanUnitState, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	allowed := map[string]bool{"active": true, "wanted": true, "running": true, "entered": true}
	for key := range fields {
		if !allowed[key] {
			return nil, fmt.Errorf("plan state: unrecognized key %q", key)
		}
	}
	for key := range allowed {
		if _, ok := fields[key]; !ok {
			return nil, fmt.Errorf("plan state: missing %s", key)
		}
	}
	if running := fields["running"]; string(running) != "null" {
		var inner map[string]json.RawMessage
		if err := json.Unmarshal(running, &inner); err != nil {
			return nil, err
		}
		if len(inner) != 2 || inner["commandId"] == nil || inner["wanted"] == nil {
			return nil, errors.New("plan state: running must be { commandId, wanted }")
		}
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	var state PlanUnitState
	if err := decoder.Decode(&state); err != nil {
		return nil, err
	}
	return &state, nil
}

// ProjectionDefinition is the projection of logged plan selections and
// committed mode.
func ProjectionDefinition() sessionprojection.ProjectionDefinition[*PlanUnitState] {
	return sessionprojection.ProjectionDefinition[*PlanUnitState]{
		Key:          ProjectionKey,
		StateVersion: 5,
		StateSchema:  decodePlanUnitState,
		Init: func(session.SessionHeader, session.SessionLogOffset) *PlanUnitState {
			return &PlanUnitState{}
		},
		Apply: ApplyPlanEvent,
		Wire: &sessionprojection.Wire[*PlanUnitState]{
			ViewSchema: func(view any) error {
				if _, ok := view.(PlanProjection); !ok {
					return errors.New("plan view must be { active, pending }")
				}
				return nil
			},
			View: func(state *PlanUnitState) any { return PlanView(state) },
		},
	}
}

// intent is a selection awaiting the next accepted in-turn pre-step.
// Narrate is true for user selections and false for the exit tool, whose
// result already narrates the transition.
type intent struct {
	active  bool
	narrate bool
}

// Outcome of PlanModeController.Set.
const (
	OutcomeCommitted = "committed"
	OutcomeQueued    = "queued"
	OutcomeCancelled = "cancelled"
	OutcomeNoop      = "noop"
)

// PlanModeController is `ctx.planMode`: owns logged plan state, applies and
// narrates selected state at step start, the `plan:policy` section, the
// `/plan` command, and the exit tool it adds per Agent.
type PlanModeController struct {
	ctx      cordis.Context
	section  string
	agents   *coreagent.AgentRegistry
	handle   *sessionprojection.ProjectionHandle[*PlanUnitState]
	exitTool *tools.AgentToolRegistry

	mu       sync.Mutex
	pending  map[*session.Session]intent
	disposed bool
}

// PlanState is the controller's read of one agent.
type PlanState struct {
	Active  bool  `json:"active"`
	Pending *bool `json:"pending,omitempty"`
}

func (c *PlanModeController) pendingOf(s *session.Session) (intent, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	value, ok := c.pending[s]
	return value, ok
}

func (c *PlanModeController) setPending(s *session.Session, value intent) {
	c.mu.Lock()
	c.pending[s] = value
	c.mu.Unlock()
}

func (c *PlanModeController) clearPending(s *session.Session) {
	c.mu.Lock()
	delete(c.pending, s)
	c.mu.Unlock()
}

func (c *PlanModeController) planState(s *session.Session) (*PlanUnitState, error) {
	if c.handle == nil {
		return nil, NewPlanModeError("plan mode is not ready; await plugin activation before running an agent", CodePlanStateUnavailable, nil)
	}
	return c.handle.StateOf(s), nil
}

func (c *PlanModeController) mustState(s *session.Session) *PlanUnitState {
	state, err := c.planState(s)
	if err != nil {
		panic(err)
	}
	return state
}

func (c *PlanModeController) loggedActive(s *session.Session) bool { return c.mustState(s).Active }

// selectedActive is the state a proposed step presents: a pending
// selection, else the logged state.
func (c *PlanModeController) selectedActive(s *session.Session) bool {
	if pending, ok := c.pendingOf(s); ok {
		return pending.active
	}
	return c.loggedActive(s)
}

func (c *PlanModeController) hasOpenTurn(s *session.Session) bool {
	return c.agents.TurnBoundaryOf(s).OpenTurnStartSeq != nil
}

// offerExit adds the exit tool for an Agent once its plan mode is selected
// or has been entered; it withdraws a cancelled first entry.
func (c *PlanModeController) offerExit(agent coreagent.Agent) {
	s := agent.Session()
	var names []string
	if c.selectedActive(s) || c.mustState(s).Entered {
		names = []string{ExitPlanMode}
	}
	if err := c.exitTool.Set(agent, names); err != nil {
		c.ctx.Logger().Warn("dsh-plan-mode: "+err.Error(), nil)
	}
}

// Get reads the logged plan state and any selected state awaiting the next
// accepted in-turn pre-step.
func (c *PlanModeController) Get(agent coreagent.Agent) PlanState {
	s := agent.Session()
	state := PlanState{Active: c.loggedActive(s)}
	if pending, ok := c.pendingOf(s); ok {
		state.Pending = boolPointer(pending.active)
	}
	return state
}

// Set selects whether plan mode should be active. Between turns it appends
// the change immediately; during an open turn the selection remains pending
// until the next accepted in-turn pre-step. Repeated selection of the
// current or already-pending state is a no-op. It returns OutcomeCommitted,
// OutcomeQueued, OutcomeCancelled or OutcomeNoop.
func (c *PlanModeController) Set(agent coreagent.Agent, active bool) (string, error) {
	s := agent.Session()
	target := c.loggedActive(s)
	if pending, ok := c.pendingOf(s); ok {
		target = pending.active
	}
	if active == target {
		return OutcomeNoop, nil
	}
	if c.hasOpenTurn(s) {
		c.setPending(s, intent{active: active, narrate: true})
		c.offerExit(agent)
		if c.loggedActive(s) == active {
			return OutcomeCancelled, nil
		}
		return OutcomeQueued, nil
	}
	// No open turn: commit now. Delete only after append succeeds so a
	// failed durable write leaves the selection retryable, not dropped.
	if active == c.loggedActive(s) {
		c.clearPending(s)
		c.offerExit(agent)
		return OutcomeCancelled, nil
	}
	if _, err := s.Append(EventPlanMode, PlanModeData{Active: active}, nil); err != nil {
		return "", err
	}
	c.clearPending(s)
	c.offerExit(agent)
	if err := agent.Inject(narration(active)); err != nil {
		return "", err
	}
	return OutcomeCommitted, nil
}

// onBoundary commits a pending transition and returns its notice for user
// selections.
func (c *PlanModeController) onBoundary(s *session.Session) (*llm.Message, error) {
	pending, ok := c.pendingOf(s)
	if !ok {
		return nil, nil
	}
	if pending.active == c.loggedActive(s) {
		c.clearPending(s)
		return nil, nil
	}
	if _, err := s.Append(EventPlanMode, PlanModeData{Active: pending.active}, nil); err != nil {
		return nil, err
	}
	c.clearPending(s)
	if !pending.narrate {
		return nil, nil
	}
	message := narration(pending.active)
	return &message, nil
}

// narration is the notice accompanying a committed user-selected transition.
func narration(target bool) llm.Message {
	text := "The user switched this session back to the default mode."
	if target {
		text = "The user switched this session to plan mode."
	}
	// The narration is already one sentence, so it is its own summary.
	source := `{"kind":` + sessionformat.Stringify(SourcePlanMode) + `,"form":"notice","summary":` + sessionformat.Stringify(text) + `}`
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: SourcePlanMode, Raw: json.RawMessage(source)})
}

func sectionAgent(actx *systemprompt.AssembleContext) (coreagent.Agent, bool) {
	return coreagent.AssemblyAgent(actx)
}

func (c *PlanModeController) registerSections(prompt *systemprompt.SystemPrompt) error {
	policyRetirement := "Plan mode is no longer available. Its instructions no longer apply."
	order := prompt.GetSectionOrder("PLAN_POLICY")
	if _, err := prompt.Section(c.ctx, systemprompt.PromptSection{
		Name:       "plan:policy",
		Retirement: &policyRetirement,
		Order:      order,
		TextFunc: func(actx *systemprompt.AssembleContext) string {
			agent, ok := sectionAgent(actx)
			if !ok {
				return ""
			}
			s := agent.Session()
			pending, hasPending := c.pendingOf(s)
			if c.mustState(s).Entered || hasPending && pending.active {
				return "The following instructions apply only while plan mode is active.\n\n" + c.section
			}
			return ""
		},
	}); err != nil {
		return err
	}
	statusRetirement := "Plan mode is inactive."
	empty := ""
	_, err := prompt.Section(c.ctx, systemprompt.PromptSection{
		Name:        "plan:status",
		Retirement:  &statusRetirement,
		Order:       order + 1,
		Replacement: &empty,
		TextFunc: func(actx *systemprompt.AssembleContext) string {
			agent, ok := sectionAgent(actx)
			if !ok {
				return ""
			}
			s := agent.Session()
			state := c.mustState(s)
			active := state.Active
			if pending, ok := c.pendingOf(s); ok {
				active = pending.active
			}
			if !state.Entered && !active {
				return ""
			}
			if active {
				return "Plan mode is active. Follow the plan-mode instructions."
			}
			return "Plan mode is inactive. The plan-mode instructions no longer apply."
		},
	})
	return err
}

func (c *PlanModeController) registerCommand() error {
	_, err := c.ctx.Inject([]string{commands.ServiceName}, func(commandCtx cordis.Context) error {
		registry, ok := cordis.Get(commandCtx, commands.Key)
		if !ok || registry == nil {
			return nil
		}
		_, err := registry.Register(commandCtx, commands.CommandDefinition{
			DefinitionID: commands.CommandDefinitionId(PackageName),
			Name:         "plan",
			Description:  "Enter or leave plan mode",
			Input:        &commands.CommandInputDescriptor{Hint: "[off|message]", Attachments: true},
			Handler:      c.handleCommand,
		})
		return err
	})
	return err
}

func (c *PlanModeController) handleCommand(invocation commands.CommandInvocation) (commands.CommandResult, error) {
	agent := invocation.Agent
	message := trimJS(invocation.RawInput)
	attachments := invocation.Attachments
	if message == "off" && len(attachments) > 0 {
		return commands.Failure("Attachments cannot accompany /plan off."), nil
	}
	if message == "off" {
		outcome, err := c.Set(agent, false)
		if err != nil {
			return commands.CommandResult{}, err
		}
		switch outcome {
		case OutcomeCommitted:
			return commands.Success("Plan mode off."), nil
		case OutcomeQueued:
			return commands.Success("Leaving plan mode (applies from the next step)."), nil
		case OutcomeCancelled:
			return commands.Success("Plan mode entry cancelled."), nil
		}
		// Repeat the queued wording while an exit still awaits the next
		// accepted pre-step; only a truly inactive session reads idempotent.
		if c.loggedActive(agent.Session()) {
			return commands.Success("Leaving plan mode (applies from the next step)."), nil
		}
		return commands.Success("Plan mode is already inactive."), nil
	}
	outcome, err := c.Set(agent, true)
	if err != nil {
		return commands.CommandResult{}, err
	}
	if message != "" || len(attachments) > 0 {
		content := slices.Clone(attachments)
		if message != "" {
			content = append(content, llm.TextBlock(message))
		}
		if err := agent.Steer(llm.CreateUserMessage(content, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
			return commands.CommandResult{}, err
		}
	}
	if outcome == OutcomeCommitted {
		return commands.Success("Plan mode on. Use /plan off to leave."), nil
	}
	return commands.Success("Entering plan mode (applies from the next step). Use /plan off to leave."), nil
}

type exitArgs struct {
	Plan string `json:"plan"`
}

// ExitValue is the `exit_plan_mode` canonical value.
type ExitValue struct {
	Approved bool `json:"approved"`
}

func (c *PlanModeController) isDisposed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.disposed
}

func (c *PlanModeController) executeExit(args exitArgs, exec *tools.ToolExecution) (ExitValue, error) {
	agent := exec.Agent
	// Admission outlives plan mode and follows the selected state, so check the committed state.
	if agent == nil {
		return ExitValue{}, tools.NewToolContextUnavailableError(ExitPlanMode+" requires a calling agent", nil)
	}
	if !c.loggedActive(agent.Session()) {
		return ExitValue{}, NewPlanModeError(ExitPlanMode+" is only available in plan mode", CodePlanNotActive, nil)
	}
	if !planHeading.MatchString(trimJS(args.Plan)) {
		return ExitValue{}, tools.NewToolArgsError([]string{ExitPlanMode + " requires a non-empty markdown plan starting with a # heading"})
	}
	interaction, ok := cordis.Get(c.ctx, userquestions.Key)
	if !ok || interaction == nil {
		return ExitValue{}, tools.NewToolContextUnavailableError(
			"no user-questions channel is available to review the plan; ask the user to switch the session mode instead", nil)
	}
	header := "Plan review"
	plan := args.Plan
	approveDescription := "Leave plan mode; the plan is carried out from the next step."
	keepDescription := "Stay in plan mode; feedback goes back to the model."
	answer, err := interaction.Ask(userquestions.AskUserQuestionRequest{
		Questions: []userquestions.AskUserQuestionItem{{
			ID:       reviewID,
			Header:   &header,
			Question: "Approve this plan and leave plan mode?",
			Detail:   &plan,
			Options: []userquestions.AskUserQuestionOption{
				{Label: approveLabel, Description: &approveDescription},
				{Label: keepPlanningLabel, Description: &keepDescription},
			},
			// Presentation only: a capable UI renders the plan as a review
			// decision, and answers with one of the labels above either way.
			Intent: &userquestions.AskUserQuestionIntent{Kind: userquestions.IntentPlanReview, Approve: approveLabel, CallID: exec.CallID},
		}},
		Agent:  agent,
		Signal: exec.Signal,
	})
	if err != nil {
		// A dismissed review is not a failed one: the user took the turn back
		// to say something the two options do not cover, so the turn ends here.
		if failure, ok := userquestions.AsUserQuestionError(err); ok && failure.Code == "ASK_CANCELLED" {
			exec.ConcludeTurn()
			return ExitValue{Approved: false}, nil
		}
		return ExitValue{}, err
	}
	// A review may outlive this plugin fiber. Without its pre-step listener,
	// an approved selection could never be appended, so fail and keep planning.
	if c.isDisposed() {
		return ExitValue{}, NewPlanModeError(
			"the plan-mode service was reloaded while the plan was under review; present the plan again",
			CodePlanReviewInterrupted, nil)
	}
	var items []userquestions.AskUserQuestionAnswerItem
	for _, entry := range answer.Answers {
		if entry.ID == reviewID {
			items = append(items, entry)
		}
	}
	var item *userquestions.AskUserQuestionAnswerItem
	if len(items) == 1 {
		item = &items[0]
	}
	if item == nil || len(item.Selected) != 1 || item.Selected[0] != approveLabel || item.Custom != nil {
		feedback := ""
		if item != nil && item.Custom != nil {
			feedback = *item.Custom
		}
		message := "The user chose to keep planning; revise the plan and present it again."
		if feedback != "" {
			message = "The user chose to keep planning; their feedback: " + feedback
		}
		return ExitValue{}, NewPlanModeError(message, CodePlanRevisionRequested, nil)
	}
	// Keep plan guidance for the rest of this assistant tool batch. The
	// silent selection is appended at the next accepted in-turn pre-step.
	c.setPending(agent.Session(), intent{active: false, narrate: false})
	c.offerExit(agent)
	return ExitValue{Approved: true}, nil
}

func (c *PlanModeController) defineExitTool() (*tools.ToolDefinition, error) {
	return tools.DefineTool(tools.DefineToolOptions[exitArgs, ExitValue]{
		Name:        ExitPlanMode,
		Description: exitDescription,
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("plan", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "The complete plan, as markdown, starting with a # heading that names it."}),
		},
		Output: tools.DefineToolOutput[exitArgs, ExitValue]{
			Schema: tools.ValueSchemaSpec{
				Type:                 "object",
				AdditionalProperties: tools.Bool(false),
				Properties:           tools.ParameterSchemaSpec{tools.Prop("approved", tools.ValueSchemaSpec{Type: "boolean", Required: true})},
			},
			Render: func(_ exitArgs, value ExitValue) []llm.ContentBlock {
				if value.Approved {
					return []llm.ContentBlock{llm.TextBlock("Plan approved — plan mode exited; carry out the plan starting with your next step.")}
				}
				return []llm.ContentBlock{llm.TextBlock("The user dismissed the plan review to reply in their own words; plan mode remains active.")}
			},
		},
		Execute: c.executeExit,
		PresentCall: func(args exitArgs) tools.ToolCallView {
			title, ok := firstHeading(args.Plan)
			if !ok {
				title = "Plan"
			}
			return tools.GenericCallView{Title: title, Kind: tools.KindOther, Content: []llm.ContentBlock{llm.TextBlock(args.Plan)}}
		},
		PresentResult: func(_ exitArgs, result tools.ToolResult) tools.ToolResultView {
			return tools.GenericResultView{Title: "Plan review", Content: result.Content}
		},
	})
}

func (c *PlanModeController) onPreStep(cc context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
	decision, err := next()
	if err != nil || decision.Kind == coreagent.DecisionReject || cc.Err() != nil || payload.Agent == nil {
		return decision, err
	}
	message, err := c.onBoundaryContained(payload.Agent.Session())
	if err != nil {
		c.ctx.Logger().Warn(fmt.Sprintf("dsh-plan-mode: failed to append selected plan mode at step start: %v", err), nil)
		return decision, nil
	}
	c.offerExit(payload.Agent)
	if message == nil {
		return decision, nil
	}
	decision.Messages = append(slices.Clone(decision.Messages), *message)
	return decision, nil
}

// onBoundaryContained runs onBoundary, converting a panic into an error so
// policy cannot block the step.
func (c *PlanModeController) onBoundaryContained(s *session.Session) (message *llm.Message, err error) {
	defer func() {
		if r := recover(); r != nil {
			if failure, ok := r.(error); ok {
				err = failure
			} else {
				err = fmt.Errorf("%v", r)
			}
		}
	}()
	return c.onBoundary(s)
}

// Plugin is the `@deepseek-ai/dsh-plan-mode` Loader row (DSH
// `PlanModeController`, a Service).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject is DSH `static inject = ['tools', 'systemPrompt',
// 'sessionProjections', 'agents']`.
func (*Plugin) Inject() []string {
	return []string{tools.ServiceName, systemprompt.ServiceName, sessionprojection.ServiceName, coreagent.ServiceName}
}

// Activate implements cordis.Plugin (constructor plus `[Service.init]`).
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ResolveConfig(value)
	if err != nil {
		return err
	}
	registry, _ := cordis.Get(ctx, tools.Key)
	prompt, _ := cordis.Get(ctx, systemprompt.Key)
	agents, _ := cordis.Get(ctx, coreagent.Key)
	if registry == nil || prompt == nil || agents == nil {
		return errors.New("dsh-plan-mode: required services are unavailable")
	}
	c := &PlanModeController{
		ctx:      ctx,
		section:  config.Section,
		agents:   agents,
		exitTool: tools.NewAgentToolRegistry(),
		pending:  map[*session.Session]intent{},
	}
	// Go-only order: the projection registers before the sections read it,
	// so PLAN_STATE_UNAVAILABLE cannot arise (DSH awaits it after them).
	handle, err := sessionprojection.Register(ctx, ProjectionDefinition())
	if err != nil {
		return err
	}
	c.handle = handle
	if err := c.registerSections(prompt); err != nil {
		return err
	}
	// Pre-step is outside Session.append publication, so it can append the
	// log-only mode event inside an open turn. A failed append remains
	// pending for a later accepted in-turn pre-step.
	if _, err := coreagent.OnPreStep(ctx, c.onPreStep); err != nil {
		return err
	}
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			c.mu.Lock()
			c.disposed = true
			c.mu.Unlock()
		})}
	}); err != nil {
		return err
	}
	if _, err := coreagent.OnCreated(ctx, func(_ context.Context, payload coreagent.CreatedPayload) error {
		if payload.Agent != nil {
			c.offerExit(payload.Agent)
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err := coreagent.OnDisposed(ctx, func(payload coreagent.DisposedPayload) error {
		if payload.Agent != nil {
			c.exitTool.Forget(payload.Agent)
			c.clearPending(payload.Agent.Session())
		}
		return nil
	}); err != nil {
		return err
	}
	// A blank Session's preset change moves its live Agent into this
	// service's scope without a creation event.
	if _, err := session.OnEvent(ctx, func(s *session.Session, event session.SessionEvent) {
		if event.Type != EventAgentPresetSelected {
			return
		}
		if agent, ok := agents.Get(s.ID()); ok && agent != nil {
			c.offerExit(agent)
		}
	}); err != nil {
		return err
	}
	if err := c.registerCommand(); err != nil {
		return err
	}
	tool, err := c.defineExitTool()
	if err != nil {
		return err
	}
	undo, err := c.exitTool.Register(tool)
	if err != nil {
		return err
	}
	if _, err := ctx.Effect(func() cordis.Effect { return cordis.Effect{cordis.CleanupOf(undo)} }); err != nil {
		undo()
		return err
	}
	// Including after registration lets a name conflict fail this service at load.
	if _, err := registry.Include(ctx, c.exitTool); err != nil {
		return err
	}
	// Agents created before this service loaded receive no creation event.
	for _, agent := range agents.List() {
		c.offerExit(agent)
	}
	_, err = ctx.Provide(Key, c)
	return err
}
