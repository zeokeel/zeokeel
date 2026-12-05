// Port of DSH packages/schedule/tool-schedule/src/index.ts.
//
// Model-facing `schedule_create`, `schedule_list`, `schedule_view`, and
// `schedule_edit` tools over the Host `ctx.schedule` service. Mounting the
// plugin registers them in the mounting scope, so a preset decides which
// agents receive them. Tasks belong to the Host, not to a Session: the tools
// read and change any task by id, and only the delivery target names a
// Session.

package toolschedule

import (
	"encoding/json"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	"github.com/zeokeel/zeokeel/packages/schedule/schedule"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// Name is the DSH plugin `name` export (the Loader row name).
const Name = "tool-schedule"

// sessionCreateSchema is the `create` object of a target.
func sessionCreateSchema() tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{
		Type: "object", AdditionalProperties: tools.Bool(false),
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("cwd", tools.ValueSchemaSpec{Type: "string"}),
			tools.Prop("agentPreset", tools.ValueSchemaSpec{Type: "string"}),
		},
	}
}

// targetSchema is the stored destination shape.
func targetSchema() tools.ValueSchemaSpec {
	createOnce := sessionCreateSchema()
	createOnce.Required = true
	createFresh := sessionCreateSchema()
	createFresh.Required = true
	return tools.ValueSchemaSpec{OneOf: []tools.ValueSchemaSpec{
		{
			Type: "object", AdditionalProperties: tools.Bool(false),
			Properties: tools.ParameterSchemaSpec{
				tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true, Const: schedule.TargetSession, HasConst: true}),
				tools.Prop("sessionId", tools.ValueSchemaSpec{Type: "string", Required: true}),
			},
		},
		{
			Type: "object", AdditionalProperties: tools.Bool(false),
			Properties: tools.ParameterSchemaSpec{
				tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true, Const: schedule.TargetNewOnce, HasConst: true}),
				tools.Prop("sessionId", tools.ValueSchemaSpec{Type: "string", Required: true}),
				tools.Prop("create", createOnce),
			},
		},
		{
			Type: "object", AdditionalProperties: tools.Bool(false),
			Properties: tools.ParameterSchemaSpec{
				tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true, Const: schedule.TargetNew, HasConst: true}),
				tools.Prop("create", createFresh),
			},
		},
	}}
}

// deliverySchema is the reported receipt shape (the Host bookkeeping fields the
// tools expose).
func deliverySchema() tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{
		Type: "object", AdditionalProperties: tools.Bool(false),
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("scheduledAt", tools.ValueSchemaSpec{Type: "string", Required: true}),
			tools.Prop("deliveredAt", tools.ValueSchemaSpec{Type: "string", Required: true}),
			tools.Prop("targetSessionId", tools.ValueSchemaSpec{Type: "string", Required: true}),
		},
	}
}

// taskProperties are the members every reported task carries.
func taskProperties() tools.ParameterSchemaSpec {
	target := targetSchema()
	target.Required = true
	return tools.ParameterSchemaSpec{
		tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("title", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("prompt", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("scheduledAt", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("scheduledAtLocal", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("target", target),
		tools.Prop("status", tools.ValueSchemaSpec{
			Type: "string", Required: true, Enum: []any{schedule.StatusActive, schedule.StatusPaused, schedule.StatusEnded},
		}),
		tools.Prop("updatedAt", tools.ValueSchemaSpec{Type: "string"}),
		tools.Prop("lastDelivery", deliverySchema()),
	}
}

// withMember copies the task properties and adds one timing member.
func withMember(name string, schema tools.ValueSchemaSpec) tools.ParameterSchemaSpec {
	properties := taskProperties()
	return append(properties, tools.Prop(name, schema))
}

func withKind(properties tools.ParameterSchemaSpec, kind string) tools.ParameterSchemaSpec {
	return append(properties, tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true, Const: kind, HasConst: true}))
}

// taskSchema is the lossless reported-task union, one branch per timing kind.
func taskSchema() tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{OneOf: []tools.ValueSchemaSpec{
		{Type: "object", AdditionalProperties: tools.Bool(false), Properties: withKind(withMember("rrule",
			tools.ValueSchemaSpec{Type: "string", Required: true}), schedule.KindRRule)},
		{Type: "object", AdditionalProperties: tools.Bool(false), Properties: withKind(append(withMember("expression",
			tools.ValueSchemaSpec{Type: "string", Required: true}), tools.Prop("timeZone",
			tools.ValueSchemaSpec{Type: "string", Required: true})), schedule.KindCron)},
		{Type: "object", AdditionalProperties: tools.Bool(false), Properties: withKind(withMember("everySeconds",
			tools.ValueSchemaSpec{Type: "integer", Required: true}), schedule.KindEvery)},
		{Type: "object", AdditionalProperties: tools.Bool(false), Properties: withKind(withMember("afterSeconds",
			tools.ValueSchemaSpec{Type: "integer", Required: true}), schedule.KindAfter)},
		{Type: "object", AdditionalProperties: tools.Bool(false), Properties: withKind(taskProperties(), schedule.KindAt)},
		{Type: "object", AdditionalProperties: tools.Bool(false), Properties: withKind(append(withMember("time",
			tools.ValueSchemaSpec{Type: "string", Required: true}), tools.Prop("timeZone",
			tools.ValueSchemaSpec{Type: "string", Required: true})), schedule.KindDaily)},
		{Type: "object", AdditionalProperties: tools.Bool(false), Properties: withKind(append(append(withMember("time",
			tools.ValueSchemaSpec{Type: "string", Required: true}), tools.Prop("timeZone",
			tools.ValueSchemaSpec{Type: "string", Required: true})), tools.Prop("weekdays",
			tools.ValueSchemaSpec{Type: "array", Required: true, Items: &tools.ValueSchemaSpec{Type: "integer"}})), schedule.KindWeekly)},
	}}
}

// listPageSchema is the reported page shape.
func listPageSchema() tools.ValueSchemaSpec {
	element := taskSchema()
	return tools.ValueSchemaSpec{
		Type: "object", AdditionalProperties: tools.Bool(false),
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("items", tools.ValueSchemaSpec{
				Type: "array", Required: true, Items: &element,
			}),
			tools.Prop("shown", tools.ValueSchemaSpec{Type: "integer", Required: true}),
			tools.Prop("total", tools.ValueSchemaSpec{Type: "integer", Required: true}),
			tools.Prop("limit", tools.ValueSchemaSpec{Type: "integer", Required: true}),
			tools.Prop("offset", tools.ValueSchemaSpec{Type: "integer", Required: true}),
		},
	}
}

// notFoundSchema is the non-mutating lookup miss.
func notFoundSchema() tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{
		Type: "object", AdditionalProperties: tools.Bool(false),
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true}),
			tools.Prop("code", tools.ValueSchemaSpec{Type: "string", Required: true, Const: schedule.CodeScheduleNotFound, HasConst: true}),
		},
	}
}

// deletedSchema is the completed deletion.
func deletedSchema() tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{
		Type: "object", AdditionalProperties: tools.Bool(false),
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true}),
			tools.Prop("deleted", tools.ValueSchemaSpec{Type: "boolean", Required: true, Const: true, HasConst: true}),
		},
	}
}

// conflictSchema is the optimistic-revision refusal.
func conflictSchema() tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{
		Type: "object", AdditionalProperties: tools.Bool(false),
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true}),
			tools.Prop("code", tools.ValueSchemaSpec{Type: "string", Required: true, Const: schedule.CodeScheduleConflict, HasConst: true}),
		},
	}
}

// errorSchema is the exact two-field error shape of one tool.
func errorSchema(codes []any) tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{
		Type: "object", AdditionalProperties: tools.Bool(false),
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("code", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: codes}),
			tools.Prop("message", tools.ValueSchemaSpec{Type: "string", Required: true}),
		},
	}
}

// CallerErrors are the errors every tool can return: a delegated caller and a
// withheld failure.
var CallerErrors = []any{schedule.CodeSubagentSession, schedule.CodeInternalSchedule}

// CreateErrors are the errors of a new title, prompt, or recurrence.
var CreateErrors = []any{
	schedule.CodeInvalidPrompt, schedule.CodeInvalidRule, schedule.CodeInvalidTimeZone,
	schedule.CodeNotFuture, schedule.CodeFrequencyTooHigh,
	schedule.CodeSubagentSession, schedule.CodeInternalSchedule,
}

// ListErrors are the errors of an invalid page request.
var ListErrors = []any{schedule.CodeInvalidRule, schedule.CodeSubagentSession, schedule.CodeInternalSchedule}

// EditErrors are the errors of a changed field or an invalid field combination.
var EditErrors = []any{
	schedule.CodeInvalidSelector,
	schedule.CodeInvalidPrompt, schedule.CodeInvalidRule, schedule.CodeInvalidTimeZone,
	schedule.CodeNotFuture, schedule.CodeFrequencyTooHigh,
	schedule.CodeSubagentSession, schedule.CodeInternalSchedule,
}

// Descriptions and guidance, verbatim from DSH.
const (
	// ManagementAuthorization is the shared section text.
	ManagementAuthorization = "Only create or modify scheduled tasks at the user's explicit request; " +
		"prior explicit user authorization for the running scheduled task remains valid."

	createDescription = "Create a scheduled task. At each occurrence of rrule, prompt is delivered to the target session " +
		"as a scheduled message from the user. The result includes the task id and the next occurrence as scheduledAt in UTC " +
		"and scheduledAtLocal in the zone of rrule. " +
		"After downtime, only the latest missed occurrence is delivered. Delivery can repeat after a crash."

	listDescription = "List scheduled tasks, including tasks created from other sessions. " +
		"Active tasks come first, ordered by scheduledAt."

	viewDescription = "View one scheduled task by id."

	editDescription = "Update, pause, resume, or delete one scheduled task by id. " +
		"Deleting does not retract queued messages."
)

// TitleHelp is the `title` parameter description.
var TitleHelp = fmt.Sprintf("Task name of at most %d characters in the user's language: action plus object. "+
	"Omit timing, status, ids, and bracketed suffixes.", schedule.MaxTitleLength)

// RRuleHelp is the `rrule` parameter description.
const RRuleHelp = "Supported RFC 5545 subset: one DTSTART line, a newline, and one RRULE line. " +
	"DTSTART ends in Z for UTC or carries TZID with an IANA time zone; " +
	"a fixed offset such as UTC+5 is Etc/GMT-5, with the sign reversed. " +
	"DTSTART must name an existing local time. A TZID rule keeps local clock time across daylight-saving changes; " +
	"generated nonexistent local times are skipped, and repeated ones occur once, at the earlier instant. " +
	"DTSTART may be in the past; delivery starts with the first occurrence after creation. " +
	"A one-time delivery is RRULE:FREQ=DAILY;COUNT=1. " +
	"No SECONDLY; BYSECOND takes one value. COUNT is at most 1000; use UNTIL for longer rules. " +
	"MINUTELY and HOURLY accept no BY parts, so select clock times with DAILY or WEEKLY plus BYHOUR and BYMINUTE. " +
	"BYMONTHDAY and ordinal BYDAY require MONTHLY or YEARLY; BYYEARDAY and BYWEEKNO require YEARLY. " +
	"Ordinal BYDAY cannot combine with BYWEEKNO. Each FREQ period allows at most 10080 candidates before BYSETPOS, " +
	"which accepts at most 31 values. " +
	"UNTIL is a UTC instant ending in Z. " +
	`Example: "DTSTART;TZID=Asia/Singapore:20260901T080000\nRRULE:FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1"`

// TargetChoices are the model-visible target selectors.
var TargetChoices = []any{"this_session", "new_once", "new"}

// PatchFields are the edit parameters that only an update accepts.
var PatchFields = []string{"title", "prompt", "rrule", "target", "active"}

// targetHelp describes the target choices, naming the configured spacing of
// `new` deliveries when it exceeds the one-minute spacing of every task.
func targetHelp(newSessionIntervalSeconds float64) string {
	spacing := ""
	if newSessionIntervalSeconds > schedule.MinEveryIntervalSeconds {
		if int64(newSessionIntervalSeconds)%60 == 0 {
			spacing = fmt.Sprintf(", at most once every %d minutes", int64(newSessionIntervalSeconds)/60)
		} else {
			spacing = fmt.Sprintf(", at most once every %s seconds", schedule.FormatCount(newSessionIntervalSeconds))
		}
	}
	return "this_session delivers to this session; " +
		"new_once delivers to the same new session every time, opened at the first delivery; new opens a different " +
		"new session for every delivery" + spacing + ". New sessions use this session's working directory and preset. " +
		"With this_session or new_once, a delivery waits until the previous one finishes, and only the latest occurrence " +
		"that passed meanwhile is delivered. " +
		"Use this_session for reminders and for follow-ups to this conversation; use new_once or new for independent work, " +
		"such as a recurring report, and whenever the user asks for a new conversation."
}

// modelTask is the authoritative timing and management view of one task,
// without Host delivery bookkeeping (DSH `ModelTask`).
type modelTask struct {
	ID               string                  `json:"id"`
	Kind             string                  `json:"kind"`
	Title            string                  `json:"title"`
	Prompt           string                  `json:"prompt"`
	AfterSeconds     *float64                `json:"afterSeconds,omitempty"`
	EverySeconds     *float64                `json:"everySeconds,omitempty"`
	Time             string                  `json:"time,omitempty"`
	TimeZone         string                  `json:"timeZone,omitempty"`
	Weekdays         []float64               `json:"weekdays,omitempty"`
	Expression       string                  `json:"expression,omitempty"`
	RRule            string                  `json:"rrule,omitempty"`
	ScheduledAt      string                  `json:"scheduledAt"`
	ScheduledAtLocal string                  `json:"scheduledAtLocal"`
	Target           schedule.ScheduleTarget `json:"target"`
	Status           string                  `json:"status"`
	UpdatedAt        string                  `json:"updatedAt,omitempty"`
	LastDelivery     *modelDeliveryReceipt   `json:"lastDelivery,omitempty"`
}

// modelDeliveryReceipt is the receipt fields the tools report.
type modelDeliveryReceipt struct {
	ScheduledAt     string `json:"scheduledAt"`
	DeliveredAt     string `json:"deliveredAt"`
	TargetSessionID string `json:"targetSessionId"`
}

// present renders one generic pending card.
func present(title string, kind tools.ToolCallKind, rawInput any) tools.ToolCallView {
	return tools.GenericCallView{Title: title, Kind: kind, RawInput: rawInput}
}

// internalError is the stable failure for errors that are not safe to expose.
func internalError() schedule.ErrorView {
	return schedule.ErrorView{Code: schedule.CodeInternalSchedule, Message: "The schedule operation failed."}
}

// declaredError is one tool failure with a code its output schema declares.
type declaredError = schedule.ErrorView

// toolValue is the canonical output: a reported task, a page, a deletion, a
// miss, a conflict, or a declared error. Validation is by schema; the Go type
// only carries the value.
type toolValue = any

// renderValue is the deterministic model content of every canonical value.
func renderValue(value any) []llm.ContentBlock {
	encoded, err := json.Marshal(value)
	if err != nil {
		encoded = []byte("null")
	}
	return []llm.ContentBlock{llm.TextBlock(string(encoded))}
}

// jsonShape turns a Go value into the plain JSON shape the tool output schema
// validates and the model reads.
func jsonShape(value any) any {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var shape any
	if err := json.Unmarshal(encoded, &shape); err != nil {
		return nil
	}
	return shape
}

// reportTask preserves timing, destination, and edit revision while
// withholding Host bookkeeping.
func reportTask(task schedule.ScheduleCatalogEntry) (any, error) {
	local, err := schedule.FormatScheduleLocalTime(task.ScheduleRecord, task.ScheduledAt)
	if err != nil {
		return nil, err
	}
	reported := modelTask{
		ID: task.ID, Kind: task.Kind, Title: task.Title, Prompt: task.Prompt,
		AfterSeconds: task.AfterSeconds, EverySeconds: task.EverySeconds,
		Time: task.Time, TimeZone: task.TimeZone, Weekdays: task.Weekdays,
		Expression: task.Expression, RRule: task.RRule,
		ScheduledAt: task.ScheduledAt, ScheduledAtLocal: local,
		Target: task.Target, Status: task.Status, UpdatedAt: task.UpdatedAt,
	}
	if task.LastDelivery != nil {
		reported.LastDelivery = &modelDeliveryReceipt{
			ScheduledAt:     task.LastDelivery.ScheduledAt,
			DeliveredAt:     task.LastDelivery.DeliveredAt,
			TargetSessionID: task.LastDelivery.TargetSessionID,
		}
	}
	return jsonShape(reported), nil
}

// Plugin is the `@deepseek-ai/dsh-tool-schedule` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `inject = ['tools', 'systemPrompt']`; the Schedule service is
// resolved per scope.
func (*Plugin) Inject() []string {
	return []string{tools.ServiceName, systemprompt.ServiceName}
}

// Activate implements cordis.Plugin (DSH `apply`).
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return Apply(ctx)
}

// Apply registers the four Schedule tools and shared guidance in the mounting
// scope (DSH `apply`). The Schedule service is resolved per scope, so a preset
// that declares this plugin stays inert while the shipped composition keeps
// that service off.
func Apply(ctx cordis.Context) error {
	_, err := ctx.Inject([]string{schedule.ServiceName}, RegisterScheduleTools)
	return err
}

// RegisterScheduleTools registers the tools and shared guidance in the scope
// that resolved Schedule.
func RegisterScheduleTools(ctx cordis.Context) error {
	registry, _ := cordis.Get(ctx, tools.Key)
	prompt, _ := cordis.Get(ctx, systemprompt.Key)
	service, _ := cordis.Get(ctx, schedule.Key)
	if registry == nil || prompt == nil || service == nil {
		return fmt.Errorf("tool-schedule: the tools, systemPrompt, and schedule services are required")
	}
	// The create and edit tools share one section that renders while either is
	// available.
	guidance := &tools.ToolGuidance{
		Section: "tool:schedule", Order: "TOOL_SCHEDULE", Text: ManagementAuthorization,
	}
	// Plugin configuration is fixed for the life of the Host service, so the
	// description is read once.
	targetDescription := targetHelp(service.DeliveryLimits().NewSessionIntervalSeconds)

	createTool, err := tools.DefineTool(tools.DefineToolOptions[createArgs, toolValue]{
		Name:        "schedule_create",
		Description: createDescription,
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("title", tools.ValueSchemaSpec{Type: "string", Required: true, Description: TitleHelp}),
			tools.Prop("prompt", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Instruction delivered at each occurrence."}),
			tools.Prop("rrule", tools.ValueSchemaSpec{Type: "string", Required: true, Description: RRuleHelp}),
			tools.Prop("target", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: TargetChoices, Description: targetDescription}),
		},
		Output: tools.DefineToolOutput[createArgs, toolValue]{
			Schema: tools.ValueSchemaSpec{OneOf: []tools.ValueSchemaSpec{taskSchema(), errorSchema(CreateErrors)}},
			Render: func(_ createArgs, value toolValue) []llm.ContentBlock { return renderValue(value) },
		},
		Execute: func(args createArgs, exec *tools.ToolExecution) (toolValue, error) {
			return runForCaller(exec, CreateErrors, func(agent coreagent.Agent) (toolValue, error) {
				target, err := targetFor(agent, args.Target)
				if err != nil {
					return nil, err
				}
				actor := string(agent.Session().Header().ID)
				entry, err := service.Create(schedule.ScheduleCreateRequest{
					Title: args.Title, Prompt: args.Prompt,
					Timing: createTiming(args.RRule), Target: &target,
				}, &actor)
				if err != nil {
					return nil, err
				}
				return reportTask(entry)
			})
		},
		PresentCall: func(args createArgs) tools.ToolCallView {
			return present("Create scheduled task", tools.KindOther, args.Title)
		},
	})
	if err != nil {
		return err
	}

	listTool, err := tools.DefineTool(tools.DefineToolOptions[listArgs, toolValue]{
		Name:        "schedule_list",
		Description: listDescription,
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("active", tools.ValueSchemaSpec{
				Type:        "boolean",
				Description: "true for active tasks only; false for paused and ended tasks only; omitted for all tasks.",
			}),
			tools.Prop("limit", tools.ValueSchemaSpec{
				Type:        "integer",
				Description: fmt.Sprintf("Page size from 1 to %d; defaults to %d.", schedule.MaxListLimit, schedule.DefaultListLimit),
			}),
			tools.Prop("offset", tools.ValueSchemaSpec{Type: "integer", Description: "Number of tasks to skip; defaults to 0."}),
		},
		Output: tools.DefineToolOutput[listArgs, toolValue]{
			Schema: tools.ValueSchemaSpec{OneOf: []tools.ValueSchemaSpec{listPageSchema(), errorSchema(ListErrors)}},
			Render: func(_ listArgs, value toolValue) []llm.ContentBlock { return renderValue(value) },
		},
		// Host task reads activate no target Session.
		IsConcurrencySafe: func(listArgs) bool { return true },
		Execute: func(args listArgs, exec *tools.ToolExecution) (toolValue, error) {
			return runForCaller(exec, ListErrors, func(coreagent.Agent) (toolValue, error) {
				page, err := service.List(schedule.ScheduleListRequest{
					Active: args.Active, Limit: args.Limit, Offset: args.Offset,
				})
				if err != nil {
					return nil, err
				}
				items := make([]any, 0, len(page.Items))
				for _, entry := range page.Items {
					reported, err := reportTask(entry)
					if err != nil {
						return nil, err
					}
					items = append(items, reported)
				}
				return schedule.ListPageView{
					Items: items, Shown: page.Shown, Total: page.Total, Limit: page.Limit, Offset: page.Offset,
				}, nil
			})
		},
		PresentCall: func(listArgs) tools.ToolCallView { return present("List scheduled tasks", tools.KindRead, nil) },
	})
	if err != nil {
		return err
	}

	viewTool, err := tools.DefineTool(tools.DefineToolOptions[viewArgs, toolValue]{
		Name:        "schedule_view",
		Description: viewDescription,
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Task id."}),
		},
		Output: tools.DefineToolOutput[viewArgs, toolValue]{
			Schema: tools.ValueSchemaSpec{OneOf: []tools.ValueSchemaSpec{taskSchema(), notFoundSchema(), errorSchema(CallerErrors)}},
			Render: func(_ viewArgs, value toolValue) []llm.ContentBlock { return renderValue(value) },
		},
		// Host task reads activate no target Session.
		IsConcurrencySafe: func(viewArgs) bool { return true },
		Execute: func(args viewArgs, exec *tools.ToolExecution) (toolValue, error) {
			return runForCaller(exec, CallerErrors, func(coreagent.Agent) (toolValue, error) {
				result, err := service.View(schedule.ScheduleViewRequest{ID: args.ID})
				if err != nil {
					return nil, err
				}
				if entry, ok := result.(schedule.ScheduleCatalogEntry); ok {
					return reportTask(entry)
				}
				return result, nil
			})
		},
		PresentCall: func(args viewArgs) tools.ToolCallView {
			return present("View scheduled task", tools.KindRead, args.ID)
		},
	})
	if err != nil {
		return err
	}

	editTool, err := tools.DefineTool(tools.DefineToolOptions[editArgs, toolValue]{
		Name:        "schedule_edit",
		Description: editDescription,
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Task id."}),
			tools.Prop("action", tools.ValueSchemaSpec{
				Type: "string", Required: true, Enum: []any{schedule.EditUpdate, schedule.EditDelete},
				Description: "update applies the provided fields, at least one; delete removes the task.",
			}),
			tools.Prop("title", tools.ValueSchemaSpec{Type: "string", Description: TitleHelp}),
			tools.Prop("prompt", tools.ValueSchemaSpec{Type: "string", Description: "New instruction delivered at each occurrence."}),
			tools.Prop("rrule", tools.ValueSchemaSpec{Type: "string", Description: "New recurrence in the schedule_create rrule format."}),
			tools.Prop("target", tools.ValueSchemaSpec{
				Type: "string", Enum: TargetChoices,
				Description: "Omit to retain the destination and its creation settings. " +
					"Providing target replaces them; new_once reserves a different Session. New targets capture this Session's " +
					"working directory and preset. Choices are the same as schedule_create.",
			}),
			tools.Prop("active", tools.ValueSchemaSpec{
				Type: "boolean",
				Description: "false pauses the task; true resumes only if its timing has a future occurrence. " +
					"Otherwise provide a new rrule.",
			}),
			tools.Prop("expectedUpdatedAt", tools.ValueSchemaSpec{
				Type: "string",
				Description: "updatedAt from the latest result that returned this task; " +
					"if the task changed after that result, the result is schedule_conflict and nothing changes.",
			}),
		},
		Output: tools.DefineToolOutput[editArgs, toolValue]{
			Schema: tools.ValueSchemaSpec{OneOf: []tools.ValueSchemaSpec{
				taskSchema(), deletedSchema(), notFoundSchema(), conflictSchema(), errorSchema(EditErrors),
			}},
			Render: func(_ editArgs, value toolValue) []llm.ContentBlock { return renderValue(value) },
		},
		Execute: func(args editArgs, exec *tools.ToolExecution) (toolValue, error) {
			return runForCaller(exec, EditErrors, func(agent coreagent.Agent) (toolValue, error) {
				request := schedule.ScheduleEditRequest{ID: args.ID, Action: args.Action}
				if args.ExpectedUpdatedAt != nil {
					request.ExpectedUpdatedAt = schedule.OptionalString{Present: true, Value: args.ExpectedUpdatedAt}
				}
				if args.Action == schedule.EditDelete {
					if args.namesPatchField() {
						return nil, &schedule.ScheduleInputError{
							Code:    schedule.CodeInvalidSelector,
							Message: "delete accepts only id, action, and expectedUpdatedAt.",
						}
					}
				} else {
					patch := schedule.SchedulePatch{Title: args.Title, Prompt: args.Prompt, Active: args.Active}
					if args.RRule != nil {
						timing := createTiming(*args.RRule)
						patch.Timing = &timing
					}
					if args.Target != nil {
						target, err := targetFor(agent, *args.Target)
						if err != nil {
							return nil, err
						}
						patch.Target = &target
					}
					if patch.IsEmpty() {
						return nil, &schedule.ScheduleInputError{
							Code:    schedule.CodeInvalidSelector,
							Message: "update requires at least one of title, prompt, rrule, target, or active.",
						}
					}
					request.Patch = &patch
				}
				actor := string(agent.Session().Header().ID)
				result, err := service.Edit(request, &actor)
				if err != nil {
					return nil, err
				}
				if entry, ok := result.(schedule.ScheduleCatalogEntry); ok {
					return reportTask(entry)
				}
				return result, nil
			})
		},
		PresentCall: func(args editArgs) tools.ToolCallView {
			title := "Edit scheduled task"
			if args.Action == schedule.EditDelete {
				title = "Delete scheduled task"
			}
			return present(title, tools.KindOther, args.ID)
		},
	})
	if err != nil {
		return err
	}

	// Guidance belongs to the create and edit tools only.
	createTool.Guidance = guidance
	editTool.Guidance = guidance
	for _, definition := range []*tools.ToolDefinition{createTool, listTool, viewTool, editTool} {
		if _, err := registry.Register(ctx, definition); err != nil {
			return err
		}
	}
	return nil
}

// createArgs is the `schedule_create` argument object.
type createArgs struct {
	Title  string `json:"title"`
	Prompt string `json:"prompt"`
	RRule  string `json:"rrule"`
	Target string `json:"target"`
}

// listArgs is the `schedule_list` argument object.
type listArgs struct {
	Active *bool    `json:"active,omitempty"`
	Limit  *float64 `json:"limit,omitempty"`
	Offset *float64 `json:"offset,omitempty"`
}

// viewArgs is the `schedule_view` argument object.
type viewArgs struct {
	ID string `json:"id"`
}

// editArgs is the `schedule_edit` argument object.
type editArgs struct {
	ID                string  `json:"id"`
	Action            string  `json:"action"`
	Title             *string `json:"title,omitempty"`
	Prompt            *string `json:"prompt,omitempty"`
	RRule             *string `json:"rrule,omitempty"`
	Target            *string `json:"target,omitempty"`
	Active            *bool   `json:"active,omitempty"`
	ExpectedUpdatedAt *string `json:"expectedUpdatedAt,omitempty"`
}

// namesPatchField reports whether the call supplied an update-only field.
func (a editArgs) namesPatchField() bool {
	return a.Title != nil || a.Prompt != nil || a.RRule != nil || a.Target != nil || a.Active != nil
}

// createTiming builds the rrule timing selector.
func createTiming(rrule string) schedule.ScheduleTiming {
	return schedule.ScheduleTiming{Kind: schedule.KindRRule, RRule: &rrule}
}

// targetFor resolves one model target choice to a delivery destination.
func targetFor(agent coreagent.Agent, target string) (schedule.ScheduleTargetRequest, error) {
	if target == "this_session" {
		return schedule.ScheduleTargetRequest{Kind: schedule.TargetSession, SessionID: string(agent.Session().Header().ID)}, nil
	}
	create := &schedule.ScheduleSessionCreateSpec{}
	if cwd := agent.Session().Header().Cwd; cwd != "" {
		value := cwd
		create.Cwd = &value
	}
	if presets, ok := cordis.Get(agent.Ctx(), agentpresetregistry.Key); ok && presets != nil {
		if preset, ok := presets.ComposedPreset(agent.Ctx()); ok {
			value := preset
			create.AgentPreset = &value
		}
	}
	kind := schedule.TargetNewOnce
	if target == "new" {
		kind = schedule.TargetNew
	}
	return schedule.ScheduleTargetRequest{Kind: kind, Create: create}, nil
}

// runForCaller runs one Schedule operation for the root Agent that dispatched
// the call.
//
// A delegated subagent cannot use scheduled tasks, so every tool refuses it
// here even when its preset exposes the tool. An input error keeps its code
// when the tool declares that code; every other operation failure becomes
// `internal_error`.
func runForCaller(
	exec *tools.ToolExecution, codes []any, operation func(agent coreagent.Agent) (toolValue, error),
) (toolValue, error) {
	agent := exec.Agent
	if agent == nil {
		return internalError(), nil
	}
	depth, err := subagent.DelegationDepthOf(agent)
	if err != nil {
		return nil, err
	}
	if depth > 0 {
		return declaredError{Code: schedule.CodeSubagentSession, Message: "A delegated subagent cannot use scheduled tasks."}, nil
	}
	value, err := operation(agent)
	if err != nil {
		if input, ok := err.(*schedule.ScheduleInputError); ok {
			for _, code := range codes {
				if text, isString := code.(string); isString && text == input.Code {
					return declaredError{Code: input.Code, Message: input.Message}, nil
				}
			}
		}
		return internalError(), nil
	}
	return value, nil
}
