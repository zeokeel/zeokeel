// Port of DSH packages/todo/tool-todo/src/index.ts: model-facing whole-list
// replacement. Each call appends a `todo/write` snapshot to the calling
// agent's session; replay is last-write-wins, and UIs render from session
// events. A non-agent caller has no owning list and is rejected.

package tooltodo

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the plugin name (DSH `export const name`).
const Name = "tool-todo"

// Inject is DSH `export const inject = ['tools', 'sessionProjections']`.
var Inject = []string{tools.ServiceName, sessionprojection.ServiceName}

// statuses are the valid TodoItem statuses, in enum order.
var statuses = []any{string(StatusPending), string(StatusInProgress), string(StatusCompleted)}

const maxSafeInteger = 1<<53 - 1

// ReminderConfig is the advisory stale-list reminder configuration.
type ReminderConfig struct {
	// Enabled injects stale-list update reminders on accepted steps.
	Enabled bool `json:"enabled"`
	// IntervalSteps is the number of completed model steps between reminders.
	IntervalSteps float64 `json:"intervalSteps"`
	// MaxReminderChars caps one complete model-visible reminder.
	MaxReminderChars float64 `json:"maxReminderChars"`
}

// Config is the model-facing todo tool configuration.
type Config struct {
	// AllowParallelInProgress is the required deployment choice for whether
	// several todos may be `in_progress` at once.
	AllowParallelInProgress bool `json:"allowParallelInProgress"`
	// Reminder is the optional stale-list update reminder policy.
	Reminder ReminderConfig `json:"reminder"`
}

// ConfigSchema is the Schemastery configuration (DSH `Config`).
var ConfigSchema = schemastery.Object(
	schemastery.Field("allowParallelInProgress", schemastery.Boolean().Required()),
	schemastery.Field("reminder", schemastery.Object(
		schemastery.Field("enabled", schemastery.Boolean().Default(false)),
		schemastery.Field("intervalSteps", schemastery.Number().Step(1).Min(1).Max(maxSafeInteger).Default(DefaultReminderIntervalSteps)),
		schemastery.Field("maxReminderChars", schemastery.Number().Step(1).Min(float64(MinReminderChars)).Max(maxSafeInteger).Default(DefaultMaxReminderChars)),
	).Default(map[string]any{})),
)

const (
	descriptionHead = "Record and update a task list to plan multi-step work and show progress; skip it for trivial " +
		"single-step tasks. Add one todo per concrete step before you start. "
	descriptionParallel = "While work remains, keep the todos being worked on `in_progress`, several only when work runs in parallel. "
	descriptionSingle   = "While work remains, keep exactly one todo `in_progress`. "
	descriptionTail     = "Mark each todo `completed` as soon as it is done."
)

// describe composes the model-facing description for one activation.
func describe(allowParallel bool) string {
	if allowParallel {
		return descriptionHead + descriptionParallel + descriptionTail
	}
	return descriptionHead + descriptionSingle + descriptionTail
}

// toTodoList validates the value constraints the parameter schema can't
// express and builds the canonical list: trimmed non-empty unique content,
// and at most one `in_progress` item unless parallel work is allowed.
func toTodoList(raw []TodoItem, allowParallel bool) ([]TodoItem, error) {
	todos := make([]TodoItem, 0, len(raw))
	seen := map[string]bool{}
	active := 0
	for index, item := range raw {
		content := trimJS(item.Content)
		if content == "" {
			return nil, tools.NewToolArgsError([]string{fmt.Sprintf("todos[%d].content must be a non-empty string", index)})
		}
		if seen[content] {
			return nil, tools.NewToolArgsError([]string{fmt.Sprintf("todos[%d].content duplicates %s", index, sessionformat.Stringify(content))})
		}
		seen[content] = true
		if item.Status == StatusInProgress {
			active++
		}
		todos = append(todos, TodoItem{Content: content, Status: item.Status})
	}
	if !allowParallel && active > 1 {
		return nil, tools.NewToolArgsError([]string{fmt.Sprintf("at most one task may be in_progress (got %d)", active)})
	}
	return todos, nil
}

// TodoCounts are the per-status counts of a written list.
type TodoCounts struct {
	Pending    int `json:"pending"`
	InProgress int `json:"inProgress"`
	Completed  int `json:"completed"`
}

// TodoWriteValue is the canonical `todo_write` result value.
type TodoWriteValue struct {
	Todos  []TodoItem `json:"todos"`
	Counts TodoCounts `json:"counts"`
}

type todoWriteArgs struct {
	Todos []TodoItem `json:"todos"`
}

// Projection is the `todos` unit: the latest whole `todo/write` list, cleared
// by the next `turn/start` (turn/end keeps the finished checklist visible);
// nil (null) before the first write or after a later turn begins. Every
// other event returns the same state pointer.
func Projection() sessionprojection.ProjectionDefinition[*[]TodoItem] {
	return sessionprojection.ProjectionDefinition[*[]TodoItem]{
		Key:          ProjectionKey,
		StateVersion: 2,
		StateSchema:  decodeTodosState,
		Init: func(session.SessionHeader, session.SessionLogOffset) *[]TodoItem {
			return nil
		},
		Apply: func(state *[]TodoItem, event session.SessionEvent) *[]TodoItem {
			switch event.Type {
			case EventTodoWrite:
				data, err := session.DecodeData[TodoWriteData](event)
				if err != nil {
					return state
				}
				todos := data.Todos
				if todos == nil {
					todos = []TodoItem{}
				}
				return &todos
			case session.EventTurnStart:
				return nil
			}
			return state
		},
		Wire: &sessionprojection.Wire[*[]TodoItem]{
			ViewSchema: validateTodosView,
			View:       func(state *[]TodoItem) any { return state },
			NoSummary:  true,
		},
	}
}

func decodeTodosState(raw json.RawMessage) (*[]TodoItem, error) {
	if string(raw) == "null" {
		return nil, nil
	}
	var todos []TodoItem
	if err := json.Unmarshal(raw, &todos); err != nil {
		return nil, err
	}
	if todos == nil {
		return nil, errors.New("todos state must be an array or null")
	}
	if err := validateTodos(todos); err != nil {
		return nil, err
	}
	return &todos, nil
}

func validateTodosView(view any) error {
	todos, ok := view.(*[]TodoItem)
	if !ok {
		return errors.New("todos view must be a todo list or null")
	}
	if todos == nil {
		return nil
	}
	return validateTodos(*todos)
}

func itemSpec(described bool) *tools.ValueSchemaSpec {
	content := tools.ValueSchemaSpec{Type: "string", Required: true}
	status := tools.ValueSchemaSpec{Type: "string", Required: true, Enum: statuses}
	if described {
		content.Description = "What the task is — a short imperative line."
		status.Description = "pending (not started) | in_progress (now) | completed (done)."
	}
	return &tools.ValueSchemaSpec{
		Type:                 "object",
		AdditionalProperties: tools.Bool(false),
		Properties:           tools.ParameterSchemaSpec{tools.Prop("content", content), tools.Prop("status", status)},
	}
}

// DefineTodoWrite builds the `todo_write` definition for one policy.
func DefineTodoWrite(allowParallel bool) (*tools.ToolDefinition, error) {
	return tools.DefineTool(tools.DefineToolOptions[todoWriteArgs, TodoWriteValue]{
		Name:        TodoWriteToolName,
		Description: describe(allowParallel),
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("todos", tools.ValueSchemaSpec{
				Type:        "array",
				Required:    true,
				Description: "The COMPLETE task list, replacing any previous list.",
				Items:       itemSpec(true),
			}),
		},
		Output: tools.DefineToolOutput[todoWriteArgs, TodoWriteValue]{
			Schema: tools.ValueSchemaSpec{
				Type:                 "object",
				AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("todos", tools.ValueSchemaSpec{Type: "array", Required: true, Items: itemSpec(false)}),
					tools.Prop("counts", tools.ValueSchemaSpec{
						Type:                 "object",
						AdditionalProperties: tools.Bool(false),
						Required:             true,
						Properties: tools.ParameterSchemaSpec{
							tools.Prop("pending", tools.ValueSchemaSpec{Type: "integer", Required: true}),
							tools.Prop("inProgress", tools.ValueSchemaSpec{Type: "integer", Required: true}),
							tools.Prop("completed", tools.ValueSchemaSpec{Type: "integer", Required: true}),
						},
					}),
				},
			},
			Render: func(_ todoWriteArgs, value TodoWriteValue) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(fmt.Sprintf("Updated todo list: %d pending, %d in progress, %d completed.",
					value.Counts.Pending, value.Counts.InProgress, value.Counts.Completed))}
			},
		},
		Execute: func(args todoWriteArgs, exec *tools.ToolExecution) (TodoWriteValue, error) {
			todos, err := toTodoList(args.Todos, allowParallel)
			if err != nil {
				return TodoWriteValue{}, err
			}
			if exec.Agent == nil {
				// The list is per-agent-session state; a non-agent caller
				// has nowhere to write it. Reject rather than silently no-op.
				return TodoWriteValue{}, tools.NewToolContextUnavailableError("todo_write requires an owning agent session", nil)
			}
			if _, err := exec.Agent.Session().Append(EventTodoWrite, TodoWriteData{Todos: todos}, nil); err != nil {
				return TodoWriteValue{}, err
			}
			value := TodoWriteValue{Todos: todos}
			for _, todo := range todos {
				switch todo.Status {
				case StatusPending:
					value.Counts.Pending++
				case StatusInProgress:
					value.Counts.InProgress++
				case StatusCompleted:
					value.Counts.Completed++
				}
			}
			return value, nil
		},
		PresentCall: func(args todoWriteArgs) tools.ToolCallView {
			return tools.GenericCallView{Title: "Update todo list", Kind: tools.KindOther, RawInput: args.Todos}
		},
	})
}

// Plugin is the `@deepseek-ai/dsh-tool-todo` Loader row (a namespace plugin
// in DSH: `name`, `inject`, `Config`, `apply`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInject.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers `todo_write` on `ctx.tools` and the `todos` unit on
// `ctx.sessionProjections` (DSH `apply`).
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	validated, err := ConfigSchema.Validate(value)
	if err != nil {
		return err
	}
	var config Config
	if err := schemastery.Decode(validated, &config); err != nil {
		return err
	}
	registry, ok := cordis.Get(ctx, tools.Key)
	if !ok || registry == nil {
		return errors.New("tool-todo: tools service is unavailable")
	}
	if _, err := sessionprojection.Register(ctx, Projection()); err != nil {
		return err
	}
	tool, err := DefineTodoWrite(config.AllowParallelInProgress)
	if err != nil {
		return err
	}
	if _, err := registry.Register(ctx, tool); err != nil {
		return err
	}
	if config.Reminder.Enabled {
		return installTodoReminder(ctx, registry, ResolvedReminderConfig{
			IntervalSteps:    int(math.Min(config.Reminder.IntervalSteps, maxSafeInteger)),
			MaxReminderChars: int(math.Min(config.Reminder.MaxReminderChars, maxSafeInteger)),
		})
	}
	return nil
}
