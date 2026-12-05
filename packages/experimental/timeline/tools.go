// Port of DSH packages/experimental/timeline/src/tools.ts: planning, reading,
// and annotation replies, kept separate from user-owned edits.

package timeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// Tool names.
const (
	ToolTree  = "timeline_tree"
	ToolTasks = "timeline_tasks"
	ToolPull  = "timeline_pull"
	ToolRead  = "timeline_read"
	ToolReply = "timeline_reply"
)

// TextValue is the `{content}` tool value.
type TextValue struct {
	Content string `json:"content"`
}

// TaskValue is the `timeline_tasks` tool value.
type TaskValue struct {
	Receipt *TaskReceipt `json:"receipt"`
	Content string       `json:"content"`
}

func contentSchema(extra ...tools.ParameterProperty) tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{
		Type: "object", AdditionalProperties: tools.Bool(false),
		Properties: append(tools.ParameterSchemaSpec{tools.Prop("content", tools.ValueSchemaSpec{Type: "string", Required: true})}, extra...),
	}
}

var textOutput = tools.DefineToolOutput[json.RawMessage, TextValue]{
	Schema: contentSchema(),
	Render: func(_ json.RawMessage, value TextValue) []llm.ContentBlock {
		return []llm.ContentBlock{llm.TextBlock(value.Content)}
	},
}

var taskOutput = tools.DefineToolOutput[json.RawMessage, TaskValue]{
	Schema: contentSchema(tools.Prop("receipt", tools.ValueSchemaSpec{Type: "json", Required: true})),
	Render: func(_ json.RawMessage, value TaskValue) []llm.ContentBlock {
		return []llm.ContentBlock{llm.TextBlock(value.Content)}
	},
	PresentationMeta: func(_ json.RawMessage, value TaskValue) any {
		return map[string]any{"timeline": value.Receipt}
	},
}

// toolArgs is the decoded argument object; missing members are zAbsent.
type toolArgs struct{ object *sf.Object }

func parseToolArgs(raw json.RawMessage) toolArgs {
	value, err := sf.ParseJSON(raw)
	object, _ := sf.AsObject(value)
	if err != nil || object == nil {
		object = sf.NewObject()
	}
	return toolArgs{object: object}
}

func (a toolArgs) get(key string) any {
	value, ok := a.object.Get(key)
	if !ok {
		return zAbsent
	}
	return value
}

func (a toolArgs) has(key string) bool {
	_, ok := a.object.Get(key)
	return ok
}

func (a toolArgs) str(key string) (string, bool) {
	value, ok := a.get(key).(string)
	return value, ok
}

func generic(title, kind string, raw any) tools.ToolCallView {
	view := tools.GenericCallView{Title: title, Kind: tools.ToolCallKind(kind)}
	if raw != nil && raw != zAbsent {
		view.RawInput = raw
	}
	return view
}

func (t *TimelineStorage) requireFlush(exec *tools.ToolExecution) error {
	ok, err := t.flush(exec.Agent.Session())
	if err != nil {
		return err
	}
	if !ok {
		return NewTimelineError("Timeline requires durable session persistence", CodePersistence, nil)
	}
	return nil
}

func findTree(trees []Tree, id string) *Tree {
	for index := range trees {
		if trees[index].ID == id {
			return &trees[index]
		}
	}
	return nil
}

type idTitle struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

func treeList(trees []Tree) []idTitle {
	out := []idTitle{}
	for _, tree := range trees {
		out = append(out, idTitle{tree.ID, tree.Title})
	}
	return out
}

// installTools registers the five planning tools.
func installTools(ctx cordis.Context, config *Config, storage *TimelineStorage) error {
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok || service == nil {
		return errors.New("timeline: the tools service is not available")
	}
	register := func(definition *tools.ToolDefinition, err error) error {
		if err != nil {
			return err
		}
		_, err = service.Register(ctx, definition)
		return err
	}
	if err := register(tools.DefineTool(tools.DefineToolOptions[json.RawMessage, TextValue]{
		Name:        ToolTree,
		Description: "Start and select a new task tree, or select an existing tree for the goal. Add or edit tasks with timeline_tasks.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("action", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: []any{"start", "select"}}),
			tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Description: "Existing tree ID. Required for select. The host assigns IDs on start."}),
			tools.Prop("title", tools.ValueSchemaSpec{Type: "string", Description: "For start only. Required short goal label, usually 2–5 words, at most 120 characters."}),
			tools.Prop("description", tools.ValueSchemaSpec{Type: "string", Description: "For start only. Optional purpose, at most 320 characters."}),
		},
		Output: textOutput,
		Execute: func(raw json.RawMessage, exec *tools.ToolExecution) (TextValue, error) {
			if exec.Agent == nil {
				return TextValue{}, NewTimelineError("timeline_tree requires an agent session", "", nil)
			}
			args := parseToolArgs(raw)
			s := exec.Agent.Session()
			if err := storage.requireFlush(exec); err != nil {
				return TextValue{}, err
			}
			callID := string(exec.CallID)
			if action, _ := args.str("action"); action == "start" {
				if id, _ := args.str("id"); trimJS(id) != "" {
					return TextValue{}, NewTimelineError("The host assigns new tree IDs", "", nil)
				}
				title, err := parseArgument(zStr().Trim().Min(1).Max(120), args.get("title"), "title")
				if err != nil {
					return TextValue{}, err
				}
				description := any("")
				if args.has("description") {
					description = args.get("description")
				}
				parsedDescription, err := parseArgument(zStr().Trim().Max(320), description, "description")
				if err != nil {
					return TextValue{}, err
				}
				id := newID("tree", digestHex(callID))
				err = storage.Append(s, RecordTree, func(state *TimelineState) (any, error) {
					for _, call := range state.Calls {
						if call.ID == callID {
							return nil, nil
						}
					}
					if findTree(state.View.Trees, id) != nil {
						return nil, nil
					}
					if len(state.View.Trees) >= config.MaxTrees() {
						return nil, NewTimelineError(fmt.Sprintf("At most %d task trees", config.MaxTrees()), "", nil)
					}
					return TreeRecord{
						Version: 1, SessionID: string(s.ID()), CallID: callID,
						Tree: Tree{ID: id, Title: title.(string), Description: parsedDescription.(string), Tasks: []Task{}, CreatedAt: now()},
					}, nil
				})
				if err != nil {
					return TextValue{}, err
				}
			} else {
				if args.has("title") || args.has("description") {
					return TextValue{}, NewTimelineError("Select accepts only an ID", "", nil)
				}
				parsed, err := parseArgument(treeIDSchema, args.get("id"), "id")
				if err != nil {
					return TextValue{}, err
				}
				id := parsed.(string)
				err = storage.Append(s, RecordSelect, func(state *TimelineState) (any, error) {
					for _, call := range state.Calls {
						if call.ID == callID {
							return nil, nil
						}
					}
					if findTree(state.View.Trees, id) == nil {
						return nil, NewTimelineError("Unknown task tree", "", nil)
					}
					return SelectionRecord{Version: 1, SessionID: string(s.ID()), CallID: callID, TreeID: id}, nil
				})
				if err != nil {
					return TextValue{}, err
				}
			}
			view := storage.StateOf(s).View
			return TextValue{Content: stringify(struct {
				ActiveTree Ref       `json:"activeTree"`
				Trees      []idTitle `json:"trees"`
			}{view.ActiveTreeID, treeList(storage.StateOf(s).View.Trees)})}, nil
		},
		PresentCall: func(raw json.RawMessage) tools.ToolCallView {
			args := parseToolArgs(raw)
			input := args.get("title")
			if input == zAbsent {
				input = args.get("id")
			}
			return generic("Timeline task tree", "other", input)
		},
	})); err != nil {
		return err
	}

	taskDescription := "Patch tasks in one tree. Send parents and children in the same batch when adding a branch. Groups derive status and progress from their leaves. The batch is atomic and omitted tasks and fields stay unchanged."
	taskTool, err := tools.DefineTool(tools.DefineToolOptions[json.RawMessage, TaskValue]{
		Name:        ToolTasks,
		Description: taskDescription,
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("tree", tools.ValueSchemaSpec{Type: "string", Description: "Existing tree ID. Defaults to the selected tree. The write selects this tree."}),
			tools.Prop("tasks", tools.ValueSchemaSpec{
				Type: "array", Required: true,
				Description: "Nonempty batch. New tasks need id and title; updates need id and changed fields.",
				Items: &tools.ValueSchemaSpec{
					Type: "object", AdditionalProperties: tools.Bool(false),
					Properties: tools.ParameterSchemaSpec{
						tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Stable task ID within this tree, 1–80 characters. Example: check-save. Reuse it for updates."}),
						tools.Prop("parent", tools.ValueSchemaSpec{
							OneOf:       []tools.ValueSchemaSpec{{Type: "string"}, {Type: "null"}},
							Description: "Parent task ID in this tree. Omit for a new root or to keep the parent on update. Use null to move to the root.",
						}),
						tools.Prop("title", tools.ValueSchemaSpec{Type: "string", Description: "Required for new tasks: 1–120 characters. Optional for updates."}),
						tools.Prop("description", tools.ValueSchemaSpec{Type: "string", Description: "Task scope, at most 320 characters."}),
						tools.Prop("status", tools.ValueSchemaSpec{
							Type: "string", Enum: anyStrings(Statuses),
							Description: "Leaf state. pending means not started, paused means deferred, blocked means waiting for a dependency, and retired means removed from the plan. For groups, omit status unless retiring with subtree: true.",
						}),
						tools.Prop("done", tools.ValueSchemaSpec{
							Type: "array", Items: &tools.ValueSchemaSpec{Type: "number"},
							Description: "Leaf only. [completed, total], with 0 ≤ completed ≤ total and total > 0. If status is omitted, this sets pending, active, or done. Status done completes all units.",
						}),
						tools.Prop("weight", tools.ValueSchemaSpec{
							Type:        "number",
							Description: "Relative effort among siblings, including top-level tasks. A group’s weight covers all its work. Children divide that share. A group with weight 3 beside a task with weight 1 keeps its 75% share when you split its existing work into children. Use positive numbers, including fractions. New tasks default to 1.",
						}),
						tools.Prop("note", tools.ValueSchemaSpec{
							Type:        "string",
							Description: "Brief result or reason, at most 400 characters. Name what changed. Required when updating status, done, parent, or weight on an existing task, or entering paused, blocked, or retired.",
						}),
						tools.Prop("details", tools.ValueSchemaSpec{
							Type:        "string",
							Description: "Explain the result, evidence, limits, and impact on the goal in 2–4 self-contained sentences, at most 4000 characters.",
						}),
						tools.Prop("subtree", tools.ValueSchemaSpec{Type: "boolean", Description: "With status retired, retire all descendants too. Omit for other updates."}),
					},
				},
			}),
		},
		Output: taskOutput,
		Execute: func(raw json.RawMessage, exec *tools.ToolExecution) (TaskValue, error) {
			if exec.Agent == nil {
				return TaskValue{}, NewTimelineError("timeline_tasks requires an agent session", "", nil)
			}
			args := parseToolArgs(raw)
			s := exec.Agent.Session()
			if err := storage.requireFlush(exec); err != nil {
				return TaskValue{}, err
			}
			items, _ := sf.AsArray(args.get("tasks"))
			renamed := make([]any, len(items))
			for index, item := range items {
				object, ok := sf.AsObject(item)
				if !ok {
					renamed[index] = item
					continue
				}
				patch := object.Without("weight")
				if weight, ok := object.Get("weight"); ok {
					patch.Set("timeShare", weight)
				}
				renamed[index] = patch
			}
			parsedPatches, err := parseArgument(zArray(patchSchema), renamed, "tasks")
			if err != nil {
				return TaskValue{}, err
			}
			patches, err := zDecode[[]TaskPatch](zArray(patchSchema), parsedPatches)
			if err != nil {
				return TaskValue{}, err
			}
			requested := ""
			if args.has("tree") {
				parsed, err := parseArgument(treeIDSchema, args.get("tree"), "tree")
				if err != nil {
					return TaskValue{}, err
				}
				requested = parsed.(string)
			}
			callID := string(exec.CallID)
			edited := ""
			var receipt *TaskReceipt
			err = storage.Append(s, RecordTree, func(state *TimelineState) (any, error) {
				for _, call := range state.Calls {
					if call.ID == callID {
						edited = call.Tree
						receipt = call.Receipt.V
						return nil, nil
					}
				}
				id := requested
				if id == "" {
					id = string(state.View.ActiveTreeID)
				}
				tree := findTree(state.View.Trees, id)
				if tree == nil {
					if requested == "" {
						return nil, NewTimelineError("Start a tree with timeline_tree first", "", nil)
					}
					return nil, NewTimelineError("Unknown task tree", "", nil)
				}
				edited = tree.ID
				at := now()
				tasks, err := patchTasksHook(tree.Tasks, patches, at, config.MaxTasks(), "")
				if err != nil {
					message := err.Error()
					if message == "" {
						message = "Invalid task update"
					}
					return nil, NewTimelineError(message, CodeInvalidArgument, err)
				}
				receipt = taskReceipt(*tree, tasks, patches, at)
				next := *tree
				next.Tasks = make([]Task, len(tasks))
				for index, task := range tasks {
					task.History = []TaskRevision{}
					next.Tasks[index] = task
				}
				if receipt != nil {
					next.LastTaskUpdate = ptr(at)
				}
				return TreeRecord{Version: 1, SessionID: string(s.ID()), CallID: callID, Tree: next, Receipt: Some(receipt)}, nil
			})
			if err != nil {
				return TaskValue{}, err
			}
			trees := storage.StateOf(s).View.Trees
			var progress *ProgressValue
			if current := findTree(trees, edited); current != nil {
				if measure := measureAll(current.Tasks, false)[""]; measure != nil {
					progress = &ProgressValue{Progress: measure.Progress, Status: measure.Status}
				}
			}
			return TaskValue{Receipt: receipt, Content: stringify(struct {
				Tree       string            `json:"tree"`
				Progress   *ProgressValue    `json:"progress"`
				Priorities []PrioritizedTask `json:"priorities"`
			}{edited, progress, prioritizedTasks(trees, 0)})}, nil
		},
		PresentCall: func(raw json.RawMessage) tools.ToolCallView {
			return generic("Update Timeline tasks", "other", parseToolArgs(raw).get("tasks"))
		},
	})
	if err != nil {
		return err
	}
	parameters := taskTool.Parameters
	// Harness reads live description accessors, including in its generated tool SDK.
	taskTool.SchemaProjection = func() (string, json.RawMessage, error) {
		prompt := trimJS(config.TaskPrompt())
		if prompt == "" {
			return taskDescription, parameters, nil
		}
		return taskDescription + "\n\nTask writing guidance:\n" + prompt, parameters, nil
	}
	if err := register(taskTool, nil); err != nil {
		return err
	}

	if err := register(tools.DefineTool(tools.DefineToolOptions[json.RawMessage, TextValue]{
		Name:        ToolPull,
		Description: "Check what remains before closing the current goal. Returns active or pending leaves in priority order, or blocked leaves if none are runnable. Paused leaves are counted but never suggested.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("tree", tools.ValueSchemaSpec{Type: "string", Description: "Existing tree for the current goal; defaults to the selected tree. Does not select it."}),
			tools.Prop("limit", tools.ValueSchemaSpec{Type: "integer", Description: fmt.Sprintf("Maximum suggestions, 1–%d. Default %d. hasMore indicates more candidates in the same category.", config.MaxTasks(), min(12, config.MaxTasks()))}),
		},
		Output: textOutput,
		Execute: func(raw json.RawMessage, exec *tools.ToolExecution) (TextValue, error) {
			if exec.Agent == nil {
				return TextValue{}, NewTimelineError("timeline_pull requires an agent session", "", nil)
			}
			args := parseToolArgs(raw)
			view := storage.StateOf(exec.Agent.Session()).View
			id := string(view.ActiveTreeID)
			if args.has("tree") {
				parsed, err := parseArgument(treeIDSchema, args.get("tree"), "tree")
				if err != nil {
					return TextValue{}, err
				}
				id = parsed.(string)
			}
			tree := findTree(view.Trees, id)
			if args.has("tree") && tree == nil {
				return TextValue{}, NewTimelineError("Unknown task tree", "", nil)
			}
			limitInput := any(float64(min(12, config.MaxTasks())))
			if args.has("limit") {
				limitInput = args.get("limit")
			}
			parsedLimit, err := parseArgument(zNum().Int().Min(1).Max(float64(config.MaxTasks())), limitInput, "limit")
			if err != nil {
				return TextValue{}, err
			}
			limit := int(parsedLimit.(float64))
			var readable *ReadableTree
			leaves := []ReadableTask{}
			if tree != nil {
				readable = readableTree(*tree)
				for _, task := range readable.Tasks {
					if task.Kind == "leaf" && task.Status != "retired" {
						leaves = append(leaves, task)
					}
				}
			}
			counts := struct {
				Active  int `json:"active"`
				Pending int `json:"pending"`
				Blocked int `json:"blocked"`
				Paused  int `json:"paused"`
				Done    int `json:"done"`
			}{}
			work, blocked := []ReadableTask{}, []ReadableTask{}
			for _, task := range leaves {
				switch task.Status {
				case "active":
					counts.Active++
				case "pending":
					counts.Pending++
				case "blocked":
					counts.Blocked++
				case "paused":
					counts.Paused++
				case "done":
					counts.Done++
				}
				if task.Status == "active" || task.Status == "pending" {
					work = append(work, task)
				} else if task.Status == "blocked" {
					blocked = append(blocked, task)
				}
			}
			candidates := work
			if len(work) == 0 {
				candidates = blocked
			}
			sort.SliceStable(candidates, func(a, b int) bool {
				pa, pb := priorityOr(candidates[a].EffectivePriority), priorityOr(candidates[b].EffectivePriority)
				if pa != pb {
					return strings.Compare(pa, pb) < 0
				}
				return candidates[a].Status == "active" && candidates[b].Status != "active"
			})
			next := "plan"
			switch {
			case len(work) > 0:
				next = "work"
			case len(blocked) > 0:
				next = "recheck-blocked"
			case counts.Paused > 0:
				next = "paused"
			case len(leaves) > 0:
				next = "done"
			}
			type pulled struct {
				ID       string      `json:"id"`
				Parent   Ref         `json:"parent"`
				Title    string      `json:"title"`
				Status   string      `json:"status"`
				Done     *[2]float64 `json:"done,omitempty"`
				Note     string      `json:"note"`
				Priority Ref         `json:"priority"`
			}
			shown := []pulled{}
			for index, task := range candidates {
				if index >= limit {
					break
				}
				shown = append(shown, pulled{task.ID, task.Parent, task.Title, task.Status, task.Done, task.Note, task.EffectivePriority})
			}
			type treeSummary struct {
				ID       string         `json:"id"`
				Title    string         `json:"title"`
				Progress *ProgressValue `json:"progress"`
			}
			var summary *treeSummary
			if readable != nil {
				summary = &treeSummary{readable.ID, readable.Title, readable.Progress}
			}
			return TextValue{Content: stringify(struct {
				Tree    *treeSummary `json:"tree"`
				Next    string       `json:"next"`
				Counts  any          `json:"counts"`
				Tasks   []pulled     `json:"tasks"`
				Total   int          `json:"total"`
				HasMore bool         `json:"hasMore"`
				Error   *string      `json:"error,omitempty"`
			}{summary, next, counts, shown, len(candidates), len(candidates) > limit, view.Error})}, nil
		},
		PresentCall: func(json.RawMessage) tools.ToolCallView { return generic("Check next work", "read", nil) },
	})); err != nil {
		return err
	}

	if err := register(tools.DefineTool(tools.DefineToolOptions[json.RawMessage, TextValue]{
		Name:        ToolRead,
		Description: "Read the selected plan, its discussions, and up to three recent reports. Filter by task for details or status for a short leaf list. Read a report or discussion by ID with report or annotation alone.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("tree", tools.ValueSchemaSpec{Type: "string", Description: "Optional existing tree ID to inspect without selecting it."}),
			tools.Prop("task", tools.ValueSchemaSpec{Type: "string", Description: "Task ID in that tree. Returns its details, metrics, and discussions alongside the plan and report overview."}),
			tools.Prop("report", tools.ValueSchemaSpec{Type: "string", Description: "Inspect one saved report and its discussion."}),
			tools.Prop("annotation", tools.ValueSchemaSpec{Type: "string", Description: "Saved discussion or pause/continue request ID; use alone."}),
			tools.Prop("status", tools.ValueSchemaSpec{
				Type: "string", Enum: anyStrings(append([]string{"unfinished"}, Statuses...)),
				Description: "Leaf filter; unfinished includes pending, active, paused and blocked. Cannot combine with task.",
			}),
			tools.Prop("limit", tools.ValueSchemaSpec{Type: "integer", Description: "Maximum leaves in a status query, 1–50. Default 12. Used alone, filters to unfinished leaves."}),
		},
		Output: textOutput,
		Execute: func(raw json.RawMessage, exec *tools.ToolExecution) (TextValue, error) {
			if exec.Agent == nil {
				return TextValue{}, NewTimelineError("timeline_read requires an agent session", "", nil)
			}
			return readTool(storage.StateOf(exec.Agent.Session()).View, parseToolArgs(raw))
		},
		PresentCall: func(json.RawMessage) tools.ToolCallView { return generic("Read Timeline", "read", nil) },
	})); err != nil {
		return err
	}

	return register(tools.DefineTool(tools.DefineToolOptions[json.RawMessage, TextValue]{
		Name:        ToolReply,
		Description: "Save one reply after addressing a discussion. For pause or continue, record the requested state on affected leaves before confirming it, or reply with the blocker. A reply alone leaves task state unchanged.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Discussion ID from the reply reference or timeline_read."}),
			tools.Prop("text", tools.ValueSchemaSpec{
				Type: "string", Required: true,
				Description: "Brief, self-contained result or blocker, usually 1–3 sentences, at most 4000 characters. Saved replies cannot be replaced.",
			}),
		},
		Output: textOutput,
		Execute: func(raw json.RawMessage, exec *tools.ToolExecution) (TextValue, error) {
			if exec.Agent == nil {
				return TextValue{}, NewTimelineError("timeline_reply requires an agent session", "", nil)
			}
			args := parseToolArgs(raw)
			s := exec.Agent.Session()
			if err := storage.requireFlush(exec); err != nil {
				return TextValue{}, err
			}
			parsedID, err := parseArgument(annotationIDSchema, args.get("id"), "id")
			if err != nil {
				return TextValue{}, err
			}
			parsedText, err := parseArgument(annotationTextSchema, args.get("text"), "text")
			if err != nil {
				return TextValue{}, err
			}
			id, text := parsedID.(string), parsedText.(string)
			err = storage.Append(s, RecordReply, func(state *TimelineState) (any, error) {
				for _, annotation := range state.View.Annotations {
					if annotation.ID != id {
						continue
					}
					if annotation.Reply != nil {
						if annotation.Reply.Text != text {
							return nil, NewTimelineError("A saved annotation reply cannot be replaced", "", nil)
						}
						return nil, nil
					}
					return ReplyRecord{Version: 1, SessionID: string(s.ID()), ID: id, Text: text, CreatedAt: now()}, nil
				}
				return nil, NewTimelineError("Unknown user annotation", "", nil)
			})
			if err != nil {
				return TextValue{}, err
			}
			var annotation *Annotation
			for _, item := range storage.StateOf(s).View.Annotations {
				if item.ID == id {
					copied := item
					annotation = &copied
				}
			}
			if annotation == nil || annotation.Control == nil {
				return TextValue{Content: stringify(struct {
					Annotation string `json:"annotation"`
					Resolved   bool   `json:"resolved"`
				}{id, true})}, nil
			}
			planState := "unconfirmed"
			if annotation.Control.Outcome != nil {
				planState = annotation.Control.Outcome.Status
			}
			return TextValue{Content: stringify(struct {
				Annotation string `json:"annotation"`
				Replied    bool   `json:"replied"`
				PlanState  string `json:"planState"`
			}{id, true, planState})}, nil
		},
		PresentCall: func(json.RawMessage) tools.ToolCallView {
			return generic("Reply to Timeline annotation", "other", nil)
		},
	}))
}

// patchTasksHook is patchTasks; tests replace it (DSH spies on the module export).
var patchTasksHook = patchTasks

func priorityOr(priority Ref) string {
	if priority == "" {
		return "P4"
	}
	return string(priority)
}

func readTool(view *TimelineView, args toolArgs) (TextValue, error) {
	if args.has("annotation") || args.has("report") {
		if args.has("tree") || args.has("task") || args.has("status") || args.has("limit") ||
			(args.has("annotation") && args.has("report")) {
			return TextValue{}, NewTimelineError("Read one report or annotation without other filters", "", nil)
		}
		if args.has("annotation") {
			id, _ := args.str("annotation")
			for _, annotation := range view.Annotations {
				if annotation.ID != id {
					continue
				}
				target := annotation.Target
				var context any
				if target.Kind == "report" {
					for _, report := range view.Reports {
						if report.ID == target.Report {
							context = report
						}
					}
				} else if tree := findTree(view.Trees, target.Tree); tree != nil {
					readable := readableTree(*tree)
					if target.Kind == "tree" {
						context = readable
					} else {
						for _, task := range readable.Tasks {
							if task.ID == target.Task {
								context = task
							}
						}
					}
				}
				return TextValue{Content: stringify(struct {
					Annotation Annotation `json:"annotation"`
					Context    any        `json:"context,omitempty"`
				}{annotation, context})}, nil
			}
			return TextValue{}, NewTimelineError("Unknown user annotation", "", nil)
		}
		id, _ := args.str("report")
		for _, report := range view.Reports {
			if report.ID != id {
				continue
			}
			annotations := []Annotation{}
			for _, annotation := range view.Annotations {
				if annotation.Target.Kind == "report" && annotation.Target.Report == report.ID {
					annotations = append(annotations, annotation)
				}
			}
			return TextValue{Content: stringify(struct {
				Report      IntervalReport `json:"report"`
				Annotations []Annotation   `json:"annotations"`
			}{report, annotations})}, nil
		}
		return TextValue{}, NewTimelineError("Unknown Timeline report", "", nil)
	}
	treeID := string(view.ActiveTreeID)
	if value, ok := args.str("tree"); ok || args.has("tree") {
		treeID = value
	}
	tree := findTree(view.Trees, treeID)
	if args.has("tree") && tree == nil {
		return TextValue{}, NewTimelineError("Unknown task tree", "", nil)
	}
	var readable *ReadableTree
	if tree != nil {
		readable = readableTree(*tree)
	}
	type treeSummary struct {
		ID       string         `json:"id"`
		Title    string         `json:"title"`
		Progress *ProgressValue `json:"progress"`
	}
	var summary *treeSummary
	if readable != nil {
		summary = &treeSummary{readable.ID, readable.Title, readable.Progress}
	}
	if args.has("status") || args.has("limit") {
		if args.has("task") {
			return TextValue{}, NewTimelineError("Use either task or a status query", "", nil)
		}
		status := "unfinished"
		if value, ok := args.str("status"); ok {
			status = value
		}
		limitInput := any(float64(12))
		if args.has("limit") {
			limitInput = args.get("limit")
		}
		parsedLimit, err := parseArgument(zNum().Int().Min(1).Max(50), limitInput, "limit")
		if err != nil {
			return TextValue{}, err
		}
		limit := int(parsedLimit.(float64))
		matched := []ReadableTask{}
		if readable != nil {
			for _, task := range readable.Tasks {
				if task.Kind != "leaf" {
					continue
				}
				if (status == "unfinished" && task.Status != "done" && task.Status != "retired") || task.Status == status {
					matched = append(matched, task)
				}
			}
			sort.SliceStable(matched, func(a, b int) bool {
				return strings.Compare(priorityOr(matched[a].EffectivePriority), priorityOr(matched[b].EffectivePriority)) < 0
			})
		}
		type listed struct {
			ID                string      `json:"id"`
			Parent            Ref         `json:"parent"`
			Title             string      `json:"title"`
			Status            string      `json:"status"`
			Done              *[2]float64 `json:"done,omitempty"`
			Note              string      `json:"note"`
			Priority          Ref         `json:"priority"`
			EffectivePriority Ref         `json:"effectivePriority"`
			OpenAnnotations   int         `json:"openAnnotations"`
		}
		shown := []listed{}
		for index, task := range matched {
			if index >= limit {
				break
			}
			open := 0
			for _, annotation := range view.Annotations {
				if annotation.Reply == nil && annotation.Target.Kind == "task" && tree != nil &&
					annotation.Target.Tree == tree.ID && annotation.Target.Task == task.ID {
					open++
				}
			}
			shown = append(shown, listed{task.ID, task.Parent, task.Title, task.Status, task.Done, task.Note, task.Priority, task.EffectivePriority, open})
		}
		return TextValue{Content: stringify(struct {
			Tree    *treeSummary `json:"tree"`
			Tasks   []listed     `json:"tasks"`
			Total   int          `json:"total"`
			HasMore bool         `json:"hasMore"`
		}{summary, shown, len(matched), len(matched) > limit})}, nil
	}
	taskID, hasTask := args.str("task")
	hasTask = hasTask || args.has("task")
	var task *ReadableTask
	if hasTask && readable != nil {
		for index := range readable.Tasks {
			if readable.Tasks[index].ID == taskID {
				task = &readable.Tasks[index]
			}
		}
	}
	if hasTask && task == nil {
		return TextValue{}, NewTimelineError("Unknown task", "", nil)
	}
	var treeValue any = readable
	if readable == nil {
		treeValue = nil
	}
	if task != nil {
		treeValue = summary
	}
	annotations := []Annotation{}
	for _, annotation := range view.Annotations {
		if annotation.Target.Kind != "report" && tree != nil && annotation.Target.Tree == tree.ID &&
			(!hasTask || (annotation.Target.Kind == "task" && annotation.Target.Task == taskID)) {
			annotations = append(annotations, annotation)
		}
	}
	recent := view.Reports
	if len(recent) > 3 {
		recent = recent[len(recent)-3:]
	}
	type reportsOverview struct {
		Total  int              `json:"total"`
		Recent []IntervalReport `json:"recent"`
	}
	return TextValue{Content: stringify(struct {
		Tree        any             `json:"tree"`
		Task        *ReadableTask   `json:"task,omitempty"`
		Trees       []idTitle       `json:"trees"`
		Reports     reportsOverview `json:"reports"`
		Annotations []Annotation    `json:"annotations"`
		Error       *string         `json:"error"`
	}{treeValue, task, treeList(view.Trees), reportsOverview{len(view.Reports), append([]IntervalReport{}, recent...)}, annotations, view.Error})}, nil
}

// ReadableTask is one task with derived group metrics in model-facing output.
type ReadableTask struct {
	ID                string      `json:"id"`
	Parent            Ref         `json:"parent"`
	Title             string      `json:"title"`
	Description       string      `json:"description"`
	Note              string      `json:"note"`
	Details           string      `json:"details"`
	Weight            float64     `json:"weight"`
	Priority          Ref         `json:"priority"`
	EffectivePriority Ref         `json:"effectivePriority"`
	Kind              string      `json:"kind"`
	Status            string      `json:"status"`
	Progress          float64     `json:"progress"`
	Done              *[2]float64 `json:"done,omitempty"`
}

// ReadableTree is a tree with derived metrics in model-facing output.
type ReadableTree struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Progress    *ProgressValue `json:"progress"`
	Tasks       []ReadableTask `json:"tasks"`
}

// readableTree: derived group metrics replace internal leaf placeholders in model-facing output.
func readableTree(tree Tree) *ReadableTree {
	measures := measureAll(tree.Tasks, false)
	priorities := prioritiesOf(tree.Tasks)
	out := &ReadableTree{ID: tree.ID, Title: tree.Title, Description: tree.Description, Tasks: []ReadableTask{}}
	if overall := measures[""]; overall != nil {
		out.Progress = &ProgressValue{Progress: overall.Progress, Status: overall.Status}
	}
	for _, task := range tree.Tasks {
		group := false
		for _, child := range tree.Tasks {
			group = group || (string(child.Parent) == task.ID && child.Status != "retired")
		}
		item := ReadableTask{
			ID: task.ID, Parent: task.Parent, Title: task.Title, Description: task.Description, Note: task.Note,
			Details: task.Details, Weight: task.TimeShare, Priority: task.Priority, EffectivePriority: priorities[task.ID],
			Kind: "leaf", Status: task.Status,
		}
		if group {
			item.Kind = "group"
		} else {
			item.Done = ptr(task.Done)
		}
		if measure := measures[task.ID]; measure != nil {
			item.Status, item.Progress = measure.Status, measure.Progress
		} else if task.Status == "done" {
			item.Progress = 1
		} else {
			item.Progress = task.Done[0] / task.Done[1]
		}
		out.Tasks = append(out.Tasks, item)
	}
	return out
}
