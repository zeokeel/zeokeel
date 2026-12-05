// Port of DSH packages/experimental/timeline/src/guidance.ts.

package timeline

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// Keep the turn-start preview short; the model can query the full plan on demand.
const (
	contextItemLimit = 12
	contextNoteLimit = 160
)

const instructions = `## Task planning with Timeline

Before substantive multi-step work, reuse the goal's tree or start one with timeline_tree. Group work by deliverable and split large steps into checkable child tasks. Use timeline_tasks at meaningful checkpoints to update leaves and revise the tree as scope changes. Preserve completed work.

Before a final answer on planned work, save progress and call timeline_pull for that goal. Continue eligible work in scope and repeat the check. Recheck blocked dependencies once and record remaining blockers. Resume paused work only at the user's request.

Own the shared tree. Save tasks before delegating. Include "Timeline: tree=<id>; tasks=<ids>", scope, and completion criteria in assignments and reassignments. Relay relevant discussions and pause/continue requests. Save worker progress and blockers, verify results before marking tasks done, and save shared replies yourself. Save progress and yield when waiting for workers.

Interval reports run independently when enabled. Keep replies focused on the user's work.`

const workerInstructions = `## Shared task planning
The manager owns the shared Timeline tree. At milestones, blockers, and completion, report the assigned tree/task IDs, verified results, and remaining work to your parent through normal agent messages. Ask for missing IDs at the first checkpoint. Follow the latest assignment and pause/continue requests at safe checkpoints. Send discussion findings to your parent for a saved reply. Pass the same references if you delegate further.`

const storageUnavailableContext = "Timeline storage is unavailable. Continue ordinary work and report the error; preserve saved plans instead of creating replacements."

const openAnnotationsGuidance = "\nAddress open discussions at a safe checkpoint. Use timeline_read with annotation set to the ID if you need the full message or context. Save replies with timeline_reply. Apply pause or continue to the requested scope before confirming it."

type contextGroup struct {
	ID     string `json:"id"`
	Parent string `json:"parent,omitempty"`
	Title  string `json:"title"`
}

type contextTask struct {
	ID       string      `json:"id"`
	Parent   string      `json:"parent,omitempty"`
	Title    string      `json:"title"`
	Status   string      `json:"status"`
	Done     *[2]float64 `json:"done,omitempty"`
	Note     string      `json:"note,omitempty"`
	Priority string      `json:"priority,omitempty"`
}

type contextTree struct {
	ID         string         `json:"id"`
	Title      string         `json:"title"`
	Status     string         `json:"status"`
	Unfinished int            `json:"unfinished,omitempty"`
	Groups     []contextGroup `json:"groups,omitempty"`
	Tasks      *[]contextTask `json:"tasks,omitempty"`
}

type contextAnnotation struct {
	ID              string           `json:"id"`
	Target          AnnotationTarget `json:"target"`
	RequestedAction string           `json:"requestedAction,omitempty"`
}

type contextPlan struct {
	SelectedTree    Ref                 `json:"selectedTree"`
	Trees           []contextTree       `json:"trees"`
	Priorities      []PrioritizedTask   `json:"priorities,omitempty"`
	OpenAnnotations []contextAnnotation `json:"openAnnotations,omitempty"`
}

// planContext is the turn-start Timeline state text of a planning agent.
func planContext(view *TimelineView) string {
	trees := []contextTree{}
	for _, tree := range view.Trees {
		priorities := prioritiesOf(tree.Tasks)
		priorityOf := func(id string) string {
			if priority := priorities[id]; priority != "" {
				return string(priority)
			}
			return "P4"
		}
		parents := map[Ref]bool{}
		for _, task := range tree.Tasks {
			if task.Status != "retired" {
				parents[task.Parent] = true
			}
		}
		unfinished := []Task{}
		for _, task := range tree.Tasks {
			if !parents[Ref(task.ID)] && task.Status != "done" && task.Status != "retired" {
				unfinished = append(unfinished, task)
			}
		}
		slices.SortStableFunc(unfinished, func(a, b Task) int { return strings.Compare(priorityOf(a.ID), priorityOf(b.ID)) })
		tasks := unfinished[:min(len(unfinished), contextItemLimit)]
		byID := map[string]Task{}
		for _, task := range tree.Tasks {
			byID[task.ID] = task
		}
		groups := map[string]bool{}
		for _, task := range tasks {
			parent := task.Parent
			for parent != "" && !groups[string(parent)] && len(groups) < contextItemLimit {
				groups[string(parent)] = true
				parent = byID[string(parent)].Parent
			}
		}
		status := "pending"
		if root := measureAll(tree.Tasks, false)[""]; root != nil {
			status = root.Status
		}
		item := contextTree{ID: tree.ID, Title: tree.Title, Status: status, Unfinished: len(unfinished)}
		if Ref(tree.ID) == view.ActiveTreeID {
			for _, task := range tree.Tasks {
				if groups[task.ID] {
					item.Groups = append(item.Groups, contextGroup{ID: task.ID, Parent: string(task.Parent), Title: task.Title})
				}
			}
			list := []contextTask{}
			for _, task := range tasks {
				entry := contextTask{ID: task.ID, Parent: string(task.Parent), Title: task.Title, Status: task.Status, Note: jsSlice(task.Note, contextNoteLimit)}
				if task.Done != [2]float64{0, 1} {
					entry.Done = ptr(task.Done)
				}
				if priority := priorities[task.ID]; priority != "" {
					entry.Priority = string(priority)
				}
				list = append(list, entry)
			}
			item.Tasks = &list
		}
		trees = append(trees, item)
	}
	open := []Annotation{}
	for _, annotation := range view.Annotations {
		if annotation.Reply == nil && (annotation.Control == nil || annotation.Control.Outcome == nil) {
			open = append(open, annotation)
		}
	}
	if len(trees) == 0 && len(open) == 0 {
		return ""
	}
	plan := contextPlan{SelectedTree: view.ActiveTreeID, Trees: trees, Priorities: prioritizedTasks(view.Trees, 0)}
	for _, annotation := range open[:min(len(open), contextItemLimit)] {
		item := contextAnnotation{ID: annotation.ID, Target: annotation.Target}
		if annotation.Control != nil {
			item.RequestedAction = annotation.Control.Action
		}
		plan.OpenAnnotations = append(plan.OpenAnnotations, item)
	}
	text := "Current Timeline plan (turn-start state, not a new request): " + stringify(plan)
	if len(open) > 0 {
		text += openAnnotationsGuidance
	}
	return text
}

// installGuidance hides Todo through the public registry; both the agent and
// this plugin own each mask.
func installGuidance(ctx cordis.Context, config *Config, storage *TimelineStorage, owns OwnsAgent) error {
	prompt, ok := cordis.Get(ctx, systemprompt.Key)
	if !ok || prompt == nil {
		return errors.New("timeline: the systemPrompt service is not available")
	}
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok || service == nil {
		return errors.New("timeline: the tools service is not available")
	}
	// Harness re-evaluates context at each step. A turn keeps one snapshot; tool results supply later edits.
	// Go-only: entries leave the map when their turn signal ends (DSH WeakMap).
	var snapshots sync.Map
	remember := func(signal context.Context, text string) string {
		if signal != nil {
			if _, loaded := snapshots.LoadOrStore(signal, text); !loaded {
				context.AfterFunc(signal, func() { snapshots.Delete(signal) })
			}
		}
		return text
	}
	interpolate := false
	if _, err := prompt.Section(ctx, systemprompt.PromptSection{
		Name: "timeline:planning", Order: 120, Interpolate: &interpolate,
		TextFunc: func(actx *systemprompt.AssembleContext) string {
			if agent, _ := coreagent.AssemblyAgent(actx); isWorker(agent) {
				return workerInstructions
			}
			if language := outputLanguage(config.Language(), config.UILanguage()); language != "" {
				return instructions + "\n\n" + taskLanguageInstruction(language)
			}
			return instructions
		},
	}); err != nil {
		return err
	}
	if _, err := prompt.Context(ctx, systemprompt.PromptContext{
		Name: "timeline:state", Order: 120, Required: true, Interpolate: &interpolate,
		TextFunc: func(actx *systemprompt.AssembleContext) string {
			agent, _ := coreagent.AssemblyAgent(actx)
			if agent == nil {
				return ""
			}
			signal := actx.Signal
			if signal != nil {
				if saved, ok := snapshots.Load(signal); ok {
					return saved.(string)
				}
			}
			if isWorker(agent) {
				return remember(signal, delegationContext(ctx, agent, storage))
			}
			if !storage.Available(agent.Session()) {
				return remember(signal, storageUnavailableContext)
			}
			return remember(signal, planContext(storage.StateOf(agent.Session()).View))
		},
	}); err != nil {
		return err
	}

	var (
		mu         sync.Mutex
		masks      = map[coreagent.Agent]*cordis.Disposer{}
		refreshing bool
		dirty      bool
		disposed   bool
	)
	registry, _ := cordis.Get(ctx, coreagent.Key)
	var refreshOnce func()
	refreshOnce = func() {
		if config.AllowTodo() {
			mu.Lock()
			current := masks
			masks = map[coreagent.Agent]*cordis.Disposer{}
			mu.Unlock()
			for _, mask := range current {
				mask.Dispose()
			}
			return
		}
		mu.Lock()
		stale := []*cordis.Disposer{}
		for agent, mask := range masks {
			if owns(agent) && storage.Available(agent.Session()) {
				continue
			}
			stale = append(stale, mask)
			delete(masks, agent)
		}
		mu.Unlock()
		for _, mask := range stale {
			mask.Dispose()
		}
		if registry == nil {
			return
		}
		for _, agent := range registry.List() {
			mu.Lock()
			_, exists := masks[agent]
			mu.Unlock()
			if exists || !owns(agent) || !storage.Available(agent.Session()) {
				continue
			}
			// Deny the inherited tool whether or not anything offers it yet. An explicit agent-local
			// override is guarded below; the registry exempts a scope's own tools from its restrictions.
			mask, err := service.Restrict(agent.Ctx(), tools.ToolRestriction{Deny: []string{"todo_write"}})
			if err != nil {
				ctx.Logger().Warn("Timeline could not mask todo_write: "+err.Error(), nil)
				continue
			}
			mu.Lock()
			_, exists = masks[agent]
			if !exists && !disposed {
				masks[agent] = mask
			}
			mu.Unlock()
			if exists || disposed {
				mask.Dispose()
			}
		}
	}
	// Go-only: a refresh requested while one runs (re-entrantly or from another
	// goroutine) repeats the pass instead of being dropped.
	refresh := func() {
		mu.Lock()
		if disposed {
			mu.Unlock()
			return
		}
		if refreshing {
			dirty = true
			mu.Unlock()
			return
		}
		refreshing = true
		mu.Unlock()
		for {
			refreshOnce()
			mu.Lock()
			if !dirty || disposed {
				refreshing = false
				dirty = false
				mu.Unlock()
				return
			}
			dirty = false
			mu.Unlock()
		}
	}
	if _, err := ctx.EffectLabeled("timeline: Todo masks", func() cordis.Effect {
		return cordis.Effect{func() {
			mu.Lock()
			disposed = true
			current := masks
			masks = map[coreagent.Agent]*cordis.Disposer{}
			mu.Unlock()
			for _, mask := range current {
				mask.Dispose()
			}
		}}
	}); err != nil {
		return err
	}
	if _, err := coreagent.OnCreated(ctx, func(context.Context, coreagent.CreatedPayload) error {
		refresh()
		return nil
	}); err != nil {
		return err
	}
	if _, err := tools.OnChange(ctx, refresh); err != nil {
		return err
	}
	if _, err := ctx.On("loader/volatile-update", func([]cordis.Value) cordis.EventResult {
		refresh()
		return cordis.Continue()
	}); err != nil {
		return err
	}
	if _, err := coreagent.OnDisposed(ctx, func(payload coreagent.DisposedPayload) error {
		mu.Lock()
		mask := masks[payload.Agent]
		delete(masks, payload.Agent)
		mu.Unlock()
		if mask != nil {
			mask.Dispose()
		}
		return nil
	}); err != nil {
		return err
	}
	// A stale conversation may still request the old tool. Never execute a second task list.
	if _, err := service.Guard(ctx, func(exec *tools.ToolExecution) *tools.ToolGuardDenial {
		if exec.Name != "todo_write" || config.AllowTodo() || exec.Agent == nil || !owns(exec.Agent) || !storage.Available(exec.Agent.Session()) {
			return nil
		}
		reason := "Timeline replaces Todo. Use timeline_tree and timeline_tasks."
		if isWorker(exec.Agent) {
			reason = "The delegating agent owns the shared task tree. Report progress and blockers to your parent."
		}
		return &tools.ToolGuardDenial{Reason: reason, Info: &tools.ToolErrorInfo{Name: "TimelineError", Code: CodeToolUnavailable}}
	}); err != nil {
		return err
	}
	refresh()
	return nil
}
