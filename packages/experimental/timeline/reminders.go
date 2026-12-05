// Port of DSH packages/experimental/timeline/src/reminders.ts.

package timeline

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// SourcePriority is the message source kind of a P0 change notice.
const SourcePriority = "timeline-priority"

// Coalesce quick P0 edits before admitting one notice to the next step.
const priorityDebounceMs = 750

const maintenanceReminder = "Task progress checkpoint: Save changes to the current goal’s tree, or start one if this multi-step goal has none. Use timeline_pull when choosing the next task."

type reminderActivity struct {
	turn  int
	step  int
	stale int
}

type urgentNotice struct {
	timer   Timer
	pending llm.MessageID
}

// prioritySource is `{ kind: 'timeline-priority', form: 'notice', summary }`.
func prioritySource(summary string) llm.MessageSource {
	raw, _ := json.Marshal(struct {
		Kind    string `json:"kind"`
		Form    string `json:"form"`
		Summary string `json:"summary"`
	}{SourcePriority, "notice", summary})
	return llm.MessageSource{Kind: SourcePriority, Raw: raw}
}

// installReminders counts main-agent iterations, not tool calls or
// independent reporting requests.
func installReminders(ctx cordis.Context, config *Config, storage *TimelineStorage, owns OwnsAgent) error {
	prompt, ok := cordis.Get(ctx, systemprompt.Key)
	if !ok || prompt == nil {
		return errors.New("timeline: the systemPrompt service is not available")
	}
	registry, _ := cordis.Get(ctx, coreagent.Key)
	var (
		mu       sync.Mutex
		activity = map[coreagent.Agent]*reminderActivity{}
		urgent   = map[coreagent.Agent]*urgentNotice{}
		disposed bool
	)
	if _, err := ctx.On(EventPriority, func(args []cordis.Value) cordis.EventResult {
		if len(args) == 0 || registry == nil {
			return cordis.Continue()
		}
		s, ok := args[0].(*session.Session)
		if !ok || s == nil {
			return cordis.Continue()
		}
		for _, agent := range registry.List() {
			if isWorker(agent) || agent.Session().ID() != s.ID() || agent.Status() != coreagent.StatusRunning || !owns(agent) {
				continue
			}
			mu.Lock()
			if disposed {
				mu.Unlock()
				return cordis.Continue()
			}
			current := urgent[agent]
			if current == nil {
				current = &urgentNotice{}
				urgent[agent] = current
			}
			if current.timer != nil {
				current.timer.Stop()
			}
			var timer Timer
			timer = afterFunc(priorityDebounceMs*time.Millisecond, func() {
				mu.Lock()
				if current.timer != timer || disposed {
					mu.Unlock()
					return
				}
				current.timer = nil
				pending := current.pending
				mu.Unlock()
				if agent.Status() != coreagent.StatusRunning {
					return
				}
				err := func() error {
					if pending != "" {
						if _, err := agent.Inbox().Remove(pending); err != nil {
							return err
						}
					}
					mu.Lock()
					current.pending = ""
					mu.Unlock()
					message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(
						"Timeline priority update: P0 changed. At the next safe checkpoint, prefer the highest-priority eligible work within the current goal.\nEligible prioritized tasks: " +
							stringify(prioritizedTasks(storage.StateOf(s).View.Trees, 0)),
					)}, prioritySource(fixedText(config.Language(), config.UILanguage()).Priority))
					if err := agent.Inject(message); err != nil {
						return err
					}
					mu.Lock()
					current.pending = message.ID
					mu.Unlock()
					return nil
				}()
				if err != nil {
					ctx.Logger().Warn("Timeline priority notice failed", map[string]any{"error": err.Error()})
				}
			})
			current.timer = timer
			mu.Unlock()
		}
		return cordis.Continue()
	}); err != nil {
		return err
	}
	// Refresh at request admission, without queuing input that could reopen a closing response.
	interpolate := false
	if _, err := prompt.Context(ctx, systemprompt.PromptContext{
		Name: "timeline:maintenance", Order: 121, Required: true, Interpolate: &interpolate,
		TextFunc: func(actx *systemprompt.AssembleContext) string {
			agent, _ := coreagent.AssemblyAgent(actx)
			if agent == nil || isWorker(agent) || !storage.Available(agent.Session()) {
				return ""
			}
			mu.Lock()
			state := activity[agent]
			stale := 0
			if state != nil {
				stale = state.stale
			}
			mu.Unlock()
			if state == nil || float64(stale) < config.ReminderIterations() {
				return ""
			}
			return maintenanceReminder
		},
	}); err != nil {
		return err
	}
	if _, err := coreagent.OnWaterfallWithOptions(ctx, coreagent.EventRequest, cordis.EventOptions{Global: true},
		func(c context.Context, payload coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
			callConfig, err := next()
			if err != nil {
				return callConfig, err
			}
			agent := payload.Agent
			mu.Lock()
			stop := disposed
			mu.Unlock()
			if c.Err() != nil || stop || isWorker(agent) || !owns(agent) {
				return callConfig, nil
			}
			mu.Lock()
			defer mu.Unlock()
			state := activity[agent]
			if state == nil || state.turn != payload.Turn {
				state = &reminderActivity{turn: payload.Turn, step: -1}
				activity[agent] = state
			}
			if state.step == payload.Step {
				return callConfig, nil
			}
			state.step = payload.Step
			state.stale++
			return callConfig, nil
		}); err != nil {
		return err
	}
	if _, err := tools.OnResultWithOptions(ctx, cordis.EventOptions{Global: true}, func(exec *tools.ToolExecution, result tools.ToolExecutionResult) error {
		if exec == nil || exec.Agent == nil || exec.Name != ToolTasks || result.IsError {
			return nil
		}
		mu.Lock()
		if state := activity[exec.Agent]; state != nil {
			state.stale = 0
		}
		mu.Unlock()
		return nil
	}); err != nil {
		return err
	}
	if _, err := coreagent.OnDisposed(ctx, func(payload coreagent.DisposedPayload) error {
		mu.Lock()
		defer mu.Unlock()
		delete(activity, payload.Agent)
		if current := urgent[payload.Agent]; current != nil && current.timer != nil {
			current.timer.Stop()
		}
		delete(urgent, payload.Agent)
		return nil
	}); err != nil {
		return err
	}
	_, err := ctx.EffectLabeled("timeline: task maintenance reminders", func() cordis.Effect {
		return cordis.Effect{func() {
			mu.Lock()
			disposed = true
			current := urgent
			urgent = map[coreagent.Agent]*urgentNotice{}
			activity = map[coreagent.Agent]*reminderActivity{}
			mu.Unlock()
			for agent, state := range current {
				if state.timer != nil {
					state.timer.Stop()
				}
				if state.pending != "" {
					_, _ = agent.Inbox().Remove(state.pending)
				}
			}
		}}
	})
	return err
}
