// Port of DSH packages/todo/tool-todo/src/reminder.ts: advisory reminders for
// unfinished session todo lists that remain unchanged across model steps.
// Activated by the plugin when `config.reminder.enabled` is true.

package tooltodo

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// TodoWriteToolName is the model-facing name of the Todo replacement tool.
const TodoWriteToolName = "todo_write"

// DefaultReminderIntervalSteps is the default number of completed assistant
// messages required between Todo writes or reminders.
const DefaultReminderIntervalSteps = 64

// DefaultMaxReminderChars is the default maximum character length (UTF-16
// code units) of one complete model-visible reminder.
const DefaultMaxReminderChars = 16 * 1024

// ReminderSourceName is the `todo-reminder` message source kind.
const ReminderSourceName = "todo-reminder"

// ReminderProjectionKey is the host-only `todoReminder` projection key.
const ReminderProjectionKey = "todoReminder"

const reminderGuidance = "An open task list has remained unchanged while the work continued. Reconcile it with actual " +
	"progress before proceeding when the list is still useful. Invoke `" +
	TodoWriteToolName +
	"` with `todos` set " +
	"to the entire replacement array: move finished work to `completed` as soon as it finishes, " +
	"mark work currently underway `in_progress`, and leave later work `pending`. Rebuild the array " +
	"when its items no longer match the task. If tracking adds no value, clear the recorded list " +
	"with `todos: []`. Keep this maintenance note out of the response to the user."

var reminderPrefix = strings.Join([]string{
	"<system-reminder>",
	reminderGuidance,
	"",
	"Current todo list:",
}, "\n")

const reminderSuffix = "</system-reminder>"

const truncationNotice = "[todo items outside this excerpt omitted; rebuild or clear the list instead of guessing their contents]"

// MinReminderChars is the minimum character cap required to retain the
// fixed guidance and truncation marker.
var MinReminderChars = jsLength(strings.Join([]string{reminderPrefix, truncationNotice, reminderSuffix}, "\n"))

// jsLength is a JavaScript string's `length` (UTF-16 code units).
func jsLength(s string) int { return sessionformat.UTF16Length(s) }

// ResolvedReminderConfig is the resolved reminder configuration consumed
// when reminders are enabled.
type ResolvedReminderConfig struct {
	IntervalSteps    int
	MaxReminderChars int
}

// ReminderState is the `todoReminder` projection state.
type ReminderState struct {
	// UnfinishedTodos is the latest written list while it has unfinished
	// work; nil (null) otherwise.
	UnfinishedTodos []TodoItem `json:"unfinishedTodos"`
	// AssistantMessagesSinceAnchor counts completed model steps since the
	// last write or reminder.
	AssistantMessagesSinceAnchor int `json:"assistantMessagesSinceAnchor"`
}

func decodeReminderState(raw json.RawMessage) (*ReminderState, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for _, key := range []string{"unfinishedTodos", "assistantMessagesSinceAnchor"} {
		if _, ok := fields[key]; !ok {
			return nil, errors.New("todoReminder state: missing " + key)
		}
	}
	var state ReminderState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, err
	}
	if string(fields["unfinishedTodos"]) != "null" {
		if state.UnfinishedTodos == nil {
			state.UnfinishedTodos = []TodoItem{}
		}
		if err := validateTodos(state.UnfinishedTodos); err != nil {
			return nil, err
		}
	}
	return &state, nil
}

// validateTodos is the zod `todoItemSchema` array check.
func validateTodos(todos []TodoItem) error {
	for _, todo := range todos {
		switch todo.Status {
		case StatusPending, StatusInProgress, StatusCompleted:
		default:
			return errors.New("todo item has invalid status " + strconv.Quote(string(todo.Status)))
		}
	}
	return nil
}

// reminderProjection is the `todoReminder` unit.
func reminderProjection() sessionprojection.ProjectionDefinition[*ReminderState] {
	return sessionprojection.ProjectionDefinition[*ReminderState]{
		Key:          ReminderProjectionKey,
		StateVersion: 1,
		StateSchema:  decodeReminderState,
		Init: func(session.SessionHeader, session.SessionLogOffset) *ReminderState {
			return &ReminderState{}
		},
		Apply: applyReminder,
	}
}

func applyReminder(state *ReminderState, event session.SessionEvent) *ReminderState {
	switch event.Type {
	case EventTodoWrite:
		data, err := session.DecodeData[TodoWriteData](event)
		if err != nil {
			return state
		}
		var unfinished []TodoItem
		if slices.ContainsFunc(data.Todos, func(todo TodoItem) bool { return todo.Status != StatusCompleted }) {
			unfinished = data.Todos
		}
		return &ReminderState{UnfinishedTodos: unfinished}
	case session.EventUserMessage:
		message, err := session.DecodeData[llm.Message](event)
		if err != nil || message.Source.Kind != ReminderSourceName {
			return state
		}
		if state.AssistantMessagesSinceAnchor == 0 {
			return state
		}
		next := *state
		next.AssistantMessagesSinceAnchor = 0
		return &next
	case session.EventAssistantMessage:
		if state.UnfinishedTodos == nil {
			return state
		}
		next := *state
		next.AssistantMessagesSinceAnchor++
		return &next
	}
	return state
}

// renderReminder renders the reminder within maxChars UTF-16 code units,
// centering a bounded excerpt on the completed-to-unfinished transition.
func renderReminder(todos []TodoItem, maxChars int) string {
	lines := make([]string, len(todos))
	for index, todo := range todos {
		lines[index] = strconv.Itoa(index+1) + ". [" + string(todo.Status) + "] " + sessionformat.Stringify(todo.Content)
	}
	complete := strings.Join(slices.Concat([]string{reminderPrefix}, lines, []string{reminderSuffix}), "\n")
	if jsLength(complete) <= maxChars {
		return complete
	}

	firstUnfinished := slices.IndexFunc(todos, func(todo TodoItem) bool { return todo.Status != StatusCompleted })
	before := slices.Clone(lines[:firstUnfinished])
	anchor, after := lines[firstUnfinished], lines[firstUnfinished+1:]
	var kept []string
	chars := MinReminderChars
	take := func(line string, prepend bool) bool {
		lineChars := 1 + jsLength(line)
		if chars+lineChars > maxChars {
			return false
		}
		if prepend {
			kept = slices.Insert(kept, 0, line)
		} else {
			kept = append(kept, line)
		}
		chars += lineChars
		return true
	}
	if take(anchor, false) {
		if len(before) > 0 {
			adjacent := before[len(before)-1]
			if take(adjacent, true) {
				before = before[:len(before)-1]
			} else {
				before = before[:0]
			}
		}
		for _, line := range after {
			if !take(line, false) {
				break
			}
		}
		for index := len(before) - 1; index >= 0; index-- {
			if !take(before[index], true) {
				break
			}
		}
	}
	return strings.Join(slices.Concat([]string{reminderPrefix}, kept, []string{truncationNotice, reminderSuffix}), "\n")
}

// reminderMessage is the model-visible reminder snapshot.
func reminderMessage(text string) llm.Message {
	source := `{"kind":` + sessionformat.Stringify(ReminderSourceName) + `,"form":"snapshot","sections":[{"name":` +
		sessionformat.Stringify(ReminderSourceName) + `,"text":` + sessionformat.Stringify(text) + `}]}`
	return llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock(text)},
		llm.MessageSource{Kind: ReminderSourceName, Raw: json.RawMessage(source)},
	)
}

// installTodoReminder registers the host-only `todoReminder` projection unit
// and the outermost `agent/pre-step` reminder injection.
func installTodoReminder(ctx cordis.Context, registry *tools.ToolsService, config ResolvedReminderConfig) error {
	handle, err := sessionprojection.Register(ctx, reminderProjection())
	if err != nil {
		return err
	}
	// The outermost listener appends this snapshot after downstream pre-step context.
	_, err = coreagent.OnPreStepPrepend(ctx, func(c context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		if fiber := ctx.Fiber(); fiber != nil {
			if err := fiber.AssertActive(); err != nil {
				return coreagent.PreStepDecision{}, err
			}
		}
		decision, err := next()
		if err != nil || decision.Kind == coreagent.DecisionReject || c.Err() != nil || payload.Agent == nil {
			return decision, err
		}
		if tool, err := registry.Get(TodoWriteToolName, payload.Agent); err != nil || tool == nil {
			return decision, nil
		}
		schedule := handle.StateOf(payload.Agent.Session())
		if schedule == nil || schedule.UnfinishedTodos == nil || schedule.AssistantMessagesSinceAnchor < config.IntervalSteps {
			return decision, nil
		}
		text := renderReminder(schedule.UnfinishedTodos, config.MaxReminderChars)
		decision.Messages = append(slices.Clone(decision.Messages), reminderMessage(text))
		return decision, nil
	})
	return err
}
