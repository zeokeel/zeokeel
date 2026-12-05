// Port of DSH packages/subagent/tool-subagent-control/src/wait-agent.ts.
//
// Input waiting owned by the subagent control plugin.

package toolsubagentcontrol

import (
	"context"
	"fmt"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// AgentWaitError is a wait failure that retains a stable machine-readable
// reason through tool execution.
type AgentWaitError struct{ *dsherror.HarnessError }

// Wait failure codes.
const (
	// WaitInvalidTimeout: `timeout_ms` is outside the accepted range.
	WaitInvalidTimeout = "WAIT_INVALID_TIMEOUT"
	// WaitUnavailable: the calling agent is not live or the wait was cut short.
	WaitUnavailable = "WAIT_UNAVAILABLE"
)

// NewAgentWaitError builds the failure.
func NewAgentWaitError(message, code string) *AgentWaitError {
	return &AgentWaitError{dsherror.Named("AgentWaitError", message, code, nil)}
}

// reportedInput records the pending input ids that the latest successful wait
// of one model tool call reported.
type reportedInput struct {
	mu      sync.Mutex
	byAgent map[agent.Agent]reportedSet
}

// reportedSet is one agent's last reported pending input.
type reportedSet struct {
	rootCallID llm.ToolCallID
	ids        map[llm.MessageID]struct{}
}

// get reads one agent's reported set.
func (r *reportedInput) get(a agent.Agent) (reportedSet, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	value, ok := r.byAgent[a]
	return value, ok
}

// set records one agent's reported set.
func (r *reportedInput) set(a agent.Agent, value reportedSet) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byAgent[a] = value
}

// WaitResult is the `wait_agent` output.
type WaitResult struct {
	TimedOut bool `json:"timedOut"`
}

// waitForInput waits without consuming input; every settlement removes its live
// resources. Within one model tool call, pending input that an earlier wait
// already reported does not end this wait.
func waitForInput(
	ctx cordis.Context,
	a agent.Agent,
	timeoutMs int,
	signal context.Context,
	lifetime context.Context,
	reported *reportedInput,
	rootCallID llm.ToolCallID,
) (WaitResult, error) {
	if lifetime != nil && lifetime.Err() != nil {
		return WaitResult{}, lifetimeCause(lifetime)
	}
	agents, _ := cordis.Get(ctx, agent.Key)
	if agents == nil {
		return WaitResult{}, NewAgentWaitError("wait_agent requires the exact live calling agent", WaitUnavailable)
	}
	if live, ok := agents.Get(a.ID()); !ok || live != a {
		return WaitResult{}, NewAgentWaitError("wait_agent requires the exact live calling agent", WaitUnavailable)
	}
	previous, hasPrevious := reported.get(a)
	var seen map[llm.MessageID]struct{}
	if hasPrevious && previous.rootCallID == rootCallID {
		seen = previous.ids
	}
	type outcome struct {
		timedOut bool
		err      error
	}
	finished := make(chan outcome, 8)
	var once sync.Once
	finish := func(value outcome) {
		once.Do(func() {
			select {
			case finished <- value:
			default:
			}
		})
	}
	onInput := func() {
		pending := a.Inbox().NextStep()
		ids := make(map[llm.MessageID]struct{}, len(pending))
		fresh := false
		for _, message := range pending {
			ids[message.ID] = struct{}{}
			if _, known := seen[message.ID]; !known {
				fresh = true
			}
		}
		if !fresh {
			return
		}
		reported.set(a, reportedSet{rootCallID: rootCallID, ids: ids})
		finish(outcome{timedOut: false})
	}
	disposers := []*cordis.Disposer{}
	defer func() {
		for _, disposer := range disposers {
			disposer.Dispose()
		}
	}()
	inserted, err := agent.OnInboxInserted(ctx, func(payload agent.InboxInsertedPayload) error {
		if payload.Agent == a {
			onInput()
		}
		return nil
	})
	if err != nil {
		return WaitResult{}, err
	}
	disposers = append(disposers, inserted)
	disposed, err := agent.OnDisposed(ctx, func(payload agent.DisposedPayload) error {
		if payload.Agent == a {
			finish(outcome{err: NewAgentWaitError("wait_agent ended because the calling agent was disposed", WaitUnavailable)})
		}
		return nil
	})
	if err != nil {
		return WaitResult{}, err
	}
	disposers = append(disposers, disposed)
	if signal != nil {
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			select {
			case <-signal.Done():
				finish(outcome{err: cancellationError(signal)})
			case <-stop:
			}
		}()
	}
	if lifetime != nil {
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			select {
			case <-lifetime.Done():
				finish(outcome{err: lifetimeCause(lifetime)})
			case <-stop:
			}
		}()
	}
	timer := time.NewTimer(time.Duration(timeoutMs) * time.Millisecond)
	defer timer.Stop()
	// Subscribe before reading pending input so an arrival cannot fall between
	// them.
	if signal != nil && signal.Err() != nil {
		return WaitResult{}, cancellationError(signal)
	}
	onInput()
	select {
	case value := <-finished:
		if value.err != nil {
			return WaitResult{}, value.err
		}
		return WaitResult{TimedOut: value.timedOut}, nil
	case <-timer.C:
		return WaitResult{TimedOut: true}, nil
	}
}

// cancellationError maps one cancellation into the wait failure DSH preserves.
func cancellationError(signal context.Context) error {
	if cause := context.Cause(signal); cause != nil {
		return cause
	}
	return NewAgentWaitError("wait_agent was cancelled", WaitUnavailable)
}

// lifetimeCause reads the plugin lifetime's abort reason.
func lifetimeCause(lifetime context.Context) error {
	if cause := context.Cause(lifetime); cause != nil {
		return cause
	}
	return NewAgentWaitError("wait_agent ended because its plugin was unloaded", WaitUnavailable)
}

// registerWaitAgent registers the inbox wait tool and cancels its waits when
// the plugin unloads.
func registerWaitAgent(ctx cordis.Context) error {
	lifetime, cancel := context.WithCancelCause(context.Background())
	if _, err := ctx.EffectLabeled("subagent-control.waits()", func() cordis.Effect {
		return cordis.Effect{func() {
			cancel(NewAgentWaitError("wait_agent ended because its plugin was unloaded", WaitUnavailable))
		}}
	}); err != nil {
		return err
	}
	reported := &reportedInput{byAgent: map[agent.Agent]reportedSet{}}
	definition, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, WaitResult]{
		Name: "wait_agent",
		Description: "Wait for input at your next step, including agent messages, completion notifications, and user steering. " +
			"Returns immediately if new input is pending. `timedOut: false` means new input is pending. " +
			"Pending input is delivered to the model after code execution finishes.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("timeout_ms", tools.ValueSchemaSpec{
				Type:        tools.SchemaInteger,
				Description: "Wait duration in milliseconds, from 10000 through 3600000. Defaults to 30000.",
			}),
		},
		Output: tools.DefineToolOutput[map[string]any, WaitResult]{
			Schema: tools.ValueSchemaSpec{
				Type:                 tools.SchemaObject,
				AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("timedOut", tools.ValueSchemaSpec{Type: tools.SchemaBoolean, Required: true}),
				},
			},
			Render: func(_ map[string]any, value WaitResult) []llm.ContentBlock {
				if value.TimedOut {
					return []llm.ContentBlock{llm.TextBlock(`{"timedOut":true}`)}
				}
				return []llm.ContentBlock{llm.TextBlock(`{"timedOut":false}`)}
			},
		},
		Execute: func(args map[string]any, exec *tools.ToolExecution) (WaitResult, error) {
			timeoutMs := 30000
			if raw, ok := args["timeout_ms"]; ok && raw != nil {
				value, ok := numberArg(raw)
				if !ok || float64(int(value)) != value {
					return WaitResult{}, NewAgentWaitError(
						"timeout_ms must be an integer from 10000 through 3600000", WaitInvalidTimeout)
				}
				timeoutMs = int(value)
			}
			if timeoutMs < 10000 || timeoutMs > 3600000 {
				return WaitResult{}, NewAgentWaitError(
					"timeout_ms must be an integer from 10000 through 3600000", WaitInvalidTimeout)
			}
			if exec.Agent == nil {
				return WaitResult{}, NewAgentWaitError("wait_agent requires a calling agent", WaitUnavailable)
			}
			return waitForInput(ctx, exec.Agent, timeoutMs, exec.Signal, lifetime, reported, exec.RootCallID)
		},
	})
	if err != nil {
		return err
	}
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok || service == nil {
		return fmt.Errorf("tool-subagent-control: the tools service is unavailable")
	}
	_, err = service.Register(ctx, definition)
	return err
}

// numberArg reads one JSON number argument.
func numberArg(raw any) (float64, bool) {
	switch value := raw.(type) {
	case float64:
		return value, true
	case int:
		return float64(value), true
	case int64:
		return float64(value), true
	}
	return 0, false
}
