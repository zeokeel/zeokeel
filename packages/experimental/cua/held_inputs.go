// Port of DSH packages/experimental/cua/src/held-inputs.ts.
//
// Native-owned held input, program-end reminders, and failure/cancellation
// cleanup.

package cua

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

var (
	heldTarget = []any{"appHandle", zStr(), "mode", zEnum("application", "window", "system")}
	heldInputs = zArray(zDiscriminatedUnion("kind",
		zObject(concat(heldTarget, "kind", zLit("key"), "key", zStr(), "windowId", zOptional(zStr()))...),
		zObject(concat(heldTarget, "kind", zLit("mouse"), "button", zEnum("left", "right", "middle"), "windowId", zStr())...),
	))
)

// heldInput is one parsed held input.
type heldInput = *jsonObject

func parseHeldInputs(raw json.RawMessage) ([]heldInput, error) {
	parsed, err := zParseJSON(heldInputs, raw)
	if err != nil {
		return nil, err
	}
	out := []heldInput{}
	for _, item := range parsed.([]any) {
		out = append(out, item.(*jsonObject))
	}
	return out, nil
}

func renderInputs(inputs []heldInput, held bool) string {
	field := func(input heldInput, key string) any { v, _ := input.Get(key); return v }
	lines := []string{"<system-reminder>"}
	if held {
		lines = append(lines, "CUA inputs are still held:")
	} else {
		lines = append(lines, "CUA inputs were released during cleanup:")
	}
	for _, input := range inputs {
		if field(input, "kind") == "key" {
			row := "- Key " + stringifyJS(field(input, "key")) + ", appHandle " + stringifyJS(field(input, "appHandle"))
			if window, ok := input.Get("windowId"); ok {
				row += ", windowId " + stringifyJS(window)
			}
			lines = append(lines, row+" ("+field(input, "mode").(string)+" input).")
		} else {
			lines = append(lines, "- Mouse "+field(input, "button").(string)+", appHandle "+stringifyJS(field(input, "appHandle"))+
				", windowId "+stringifyJS(field(input, "windowId"))+" ("+field(input, "mode").(string)+" input).")
		}
	}
	if held {
		lines = append(lines, "They remain pressed across programs and turns. To release them, call sendKeyEvent or toggleMouse on the same target with direction 'up' and the same input options as the down.")
	} else {
		lines = append(lines, "These inputs are no longer held.")
	}
	lines = append(lines, "</system-reminder>")
	return strings.Join(lines, "\n")
}

type closeResult struct {
	done   chan struct{}
	inputs []heldInput
	err    error
}

// inputOwner is one Agent's ownership and cancellation shared by its held
// inputs.
type inputOwner struct {
	controller controller
	failed     func(error)
	released   func([]heldInput)

	mu                     sync.Mutex
	client                 *NativeClient
	removeCleanup          func()
	notifySessionOnRelease bool
	closing                *closeResult
}

func (o *inputOwner) isClosing() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.closing != nil
}

func (o *inputOwner) track(client *NativeClient, inTurn bool) error {
	if err := throwIfAborted(o.controller.ctx); err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.notifySessionOnRelease = o.notifySessionOnRelease || inTurn
	if o.client != nil {
		return nil
	}
	remove, err := client.RegisterCleanup(func(canRequest bool) error {
		_, err := o.close(canRequest)
		return err
	})
	if err != nil {
		return err
	}
	o.removeCleanup = remove
	o.client = client
	return nil
}

func (o *inputOwner) reminder(inTurn bool) (string, error) {
	o.mu.Lock()
	client := o.client
	closing := o.closing != nil
	o.mu.Unlock()
	if closing || client == nil {
		return "", nil
	}
	raw, err := client.Request(o.controller.ctx, "getHeldInputs", map[string]any{}, "")
	if err != nil {
		return "", err
	}
	inputs, err := parseHeldInputs(raw)
	if err != nil {
		return "", err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(inputs) == 0 {
		if o.removeCleanup != nil {
			o.removeCleanup()
		}
		o.removeCleanup = nil
		o.client = nil
		return "", nil
	}
	o.notifySessionOnRelease = o.notifySessionOnRelease || inTurn
	return renderInputs(inputs, true), nil
}

// close releases held input with an independent bounded native request;
// every caller joins the same outcome.
func (o *inputOwner) close(canRequest bool) ([]heldInput, error) {
	o.controller.abort(nil)
	o.mu.Lock()
	if o.closing == nil {
		o.closing = &closeResult{done: make(chan struct{})}
		result := o.closing
		go o.runClose(result, canRequest)
	}
	result := o.closing
	o.mu.Unlock()
	<-result.done
	return result.inputs, result.err
}

func (o *inputOwner) runClose(result *closeResult, canRequest bool) {
	defer close(result.done)
	o.mu.Lock()
	client := o.client
	notify := o.notifySessionOnRelease
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		if o.removeCleanup != nil {
			o.removeCleanup()
		}
		o.removeCleanup = nil
		o.mu.Unlock()
	}()
	if client == nil {
		result.inputs = []heldInput{}
		return
	}
	fail := func(err error) {
		result.err = err
		o.failed(err)
	}
	if !canRequest {
		fail(NewNativeError("INPUT_CLEANUP_UNCONFIRMED", "Native connection closed before held-input cleanup was confirmed. Inspect the desktop manually before starting a new task", nil))
		return
	}
	raw, err := client.RequestCleanup("releaseHeldInputs", map[string]any{})
	if err != nil {
		fail(err)
		return
	}
	released, err := parseHeldInputs(raw)
	if err != nil {
		fail(err)
		return
	}
	if notify {
		o.released(released)
	}
	result.inputs = released
}

// settled waits for cleanup; close reports any failure.
func (o *inputOwner) settled() {
	o.mu.Lock()
	closing := o.closing
	o.mu.Unlock()
	if closing != nil {
		<-closing.done
	}
}

type turnSignal struct {
	signal context.Context
	stop   func() bool
}

// CuaHeldInputs is one provider's held input owners; the helper remains the
// authority for which inputs are pressed.
type CuaHeldInputs struct {
	ctx cordis.Context

	mu            sync.Mutex
	owners        map[agent.Agent]*inputOwner
	programOwners map[*tools.ToolExecution]*inputOwner
	failures      map[agent.Agent]error
	turnSignals   map[agent.Agent]turnSignal
}

// NewCuaHeldInputs builds the owner table for the provider scope ctx.
func NewCuaHeldInputs(ctx cordis.Context) *CuaHeldInputs {
	return &CuaHeldInputs{ctx: ctx, owners: map[agent.Agent]*inputOwner{}, programOwners: map[*tools.ToolExecution]*inputOwner{},
		failures: map[agent.Agent]error{}, turnSignals: map[agent.Agent]turnSignal{}}
}

func (h *CuaHeldInputs) lastTurn(a agent.Agent) int {
	registry, ok := cordis.Get(h.ctx, agent.Key)
	if !ok || registry == nil {
		return 0
	}
	if boundary := registry.TurnBoundaryOf(a.Session()); boundary != nil {
		return boundary.LastTurn
	}
	return 0
}

func (h *CuaHeldInputs) inTurn(a agent.Agent) bool {
	registry, ok := cordis.Get(h.ctx, agent.Key)
	if !ok || registry == nil {
		return false
	}
	boundary := registry.TurnBoundaryOf(a.Session())
	return boundary != nil && boundary.OpenTurnStartSeq != nil
}

// ready waits for cleanup and obtains an owner for a new operation.
func (h *CuaHeldInputs) ready(a agent.Agent) (*inputOwner, error) {
	h.mu.Lock()
	previous := h.owners[a]
	h.mu.Unlock()
	if previous != nil && previous.isClosing() {
		previous.settled()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if failure, failed := h.failures[a]; failed {
		return nil, NewNativeError("INPUT_CLEANUP_UNCONFIRMED",
			"CUA cleanup was not confirmed. All CUA operations are disabled for this task; inspect the desktop manually before starting a new task", failure)
	}
	if current := h.owners[a]; current != nil && !current.isClosing() {
		return current, nil
	}
	owner := &inputOwner{controller: newController()}
	owner.failed = func(err error) {
		h.mu.Lock()
		h.failures[a] = err
		h.mu.Unlock()
		h.ctx.Logger().Error("CUA cleanup was not confirmed; all CUA operations are disabled for task "+string(a.ID())+": "+errorString(err), nil)
		agent.EmitAgentEvent(h.ctx, a, agent.EventError, agent.ErrorPayload{Agent: a, Turn: h.lastTurn(a), Step: 0, Error: err})
	}
	owner.released = func(inputs []heldInput) {
		err := func() error {
			inbox := a.Inbox()
			for _, message := range append(append([]llm.Message{}, inbox.NextStep()...), inbox.NextTurn()...) {
				if message.Source.Kind == "cua-held-inputs" {
					if _, err := inbox.Remove(message.ID); err != nil {
						return err
					}
				}
			}
			if len(inputs) == 0 {
				return nil
			}
			return a.Inject(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(renderInputs(inputs, false))},
				noticeSource("cua-inputs-released", "CUA inputs released")))
		}()
		if err != nil {
			h.ctx.Logger().Error("CUA inputs were released but their notice could not be recorded for task "+string(a.ID())+": "+errorString(err), nil)
			agent.EmitAgentEvent(h.ctx, a, agent.EventError, agent.ErrorPayload{Agent: a, Turn: h.lastTurn(a), Step: 0,
				Error: NewNativeError("INPUT_NOTICE_FAILED", "CUA inputs were released, but their notice could not be recorded", err)})
		}
	}
	h.owners[a] = owner
	return owner, nil
}

// Release stops owned dispatch and releases held input; it returns after
// native acknowledgement, or an error if cleanup is unconfirmed.
func (h *CuaHeldInputs) Release(a agent.Agent) error {
	h.mu.Lock()
	owner := h.owners[a]
	h.mu.Unlock()
	if owner == nil {
		return nil
	}
	_, err := owner.close(true)
	return err
}

func (h *CuaHeldInputs) owner(a agent.Agent) *inputOwner {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.owners[a]
}

func (h *CuaHeldInputs) stop(owner *inputOwner) {
	if owner == nil {
		return
	}
	// close records and reports the failure; waiters join the same outcome.
	go func() { _, _ = owner.close(true) }()
}

func isProgramTool(name string) bool { return name == tools.RunCodeName || name == "cua_run_code" }

// install observes program outcomes and cancellation while retaining native
// cleanup dependencies; the returned cleanup removes every listener.
func (h *CuaHeldInputs) install() (func(), error) {
	ctx := h.ctx
	var disposers []*cordis.Disposer
	cleanup := func() {
		for i := len(disposers) - 1; i >= 0; i-- {
			disposers[i].Dispose()
		}
		h.mu.Lock()
		for a, value := range h.turnSignals {
			value.stop()
			delete(h.turnSignals, a)
		}
		h.mu.Unlock()
	}
	add := func(d *cordis.Disposer, err error) error {
		if err != nil {
			return err
		}
		disposers = append(disposers, d)
		return nil
	}
	if err := add(tools.OnExecute(ctx, h.onExecute)); err != nil {
		cleanup()
		return nil, err
	}
	if err := add(tools.OnResult(ctx, func(exec *tools.ToolExecution, result tools.ToolExecutionResult) error {
		h.mu.Lock()
		owner := h.programOwners[exec]
		delete(h.programOwners, exec)
		h.mu.Unlock()
		if result.IsError {
			h.stop(owner)
		}
		return nil
	})); err != nil {
		cleanup()
		return nil, err
	}
	if err := add(agent.OnPreStep(ctx, func(c context.Context, payload agent.PreStepPayload, next func() (agent.PreStepDecision, error)) (agent.PreStepDecision, error) {
		a := payload.Agent
		h.mu.Lock()
		previous, ok := h.turnSignals[a]
		if !ok || previous.signal != c {
			if ok {
				previous.stop()
			}
			stop := context.AfterFunc(c, func() { h.stop(h.owner(a)) })
			h.turnSignals[a] = turnSignal{signal: c, stop: stop}
		}
		h.mu.Unlock()
		return next()
	})); err != nil {
		cleanup()
		return nil, err
	}
	// DSH registers this listener with `prepend: true`; Go emit-mode agent
	// listeners run in registration order, and removal is idempotent.
	if err := add(agent.OnInboxInserted(ctx, func(payload agent.InboxInsertedPayload) error {
		if payload.Message.Source.Kind == "cua-held-inputs" {
			if owner := h.owner(payload.Agent); owner != nil && owner.isClosing() {
				_, err := payload.Agent.Inbox().Remove(payload.Message.ID)
				return err
			}
		}
		return nil
	})); err != nil {
		cleanup()
		return nil, err
	}
	if err := add(session.OnEvent(ctx, func(s *session.Session, event session.SessionEvent) {
		if event.Type != session.EventTurnEnd {
			return
		}
		registry, ok := cordis.Get(ctx, agent.Key)
		if !ok || registry == nil {
			return
		}
		a, ok := registry.Get(s.ID())
		if !ok || a.Session() != s {
			return
		}
		h.mu.Lock()
		if value, ok := h.turnSignals[a]; ok {
			value.stop()
			delete(h.turnSignals, a)
		}
		h.mu.Unlock()
		data, err := session.DecodeData[session.TurnEndData](event)
		if err == nil && (data.Reason.Kind == "aborted" || data.Reason.Kind == "error") {
			h.stop(h.owner(a))
		}
	})); err != nil {
		cleanup()
		return nil, err
	}
	return cleanup, nil
}

func (h *CuaHeldInputs) onExecute(_ context.Context, execution *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
	if execution.Agent == nil || !isProgramTool(execution.Name) {
		return next()
	}
	a := execution.Agent
	signal := execution.Signal
	if signal == nil {
		signal = context.Background()
	}
	stopAbort := context.AfterFunc(signal, func() { h.stop(h.owner(a)) })
	defer func() {
		stopAbort()
		if owner := h.owner(a); owner != nil {
			owner.settled()
		}
	}()
	releaseAfter := func(message string) error {
		stopAbort()
		if err := h.Release(a); err != nil {
			return NewNativeError("INPUT_CLEANUP_UNCONFIRMED", message+". Held-input cleanup failed: "+errorString(err), err)
		}
		return nil
	}
	result, err := next()
	if err != nil {
		if cleanupErr := releaseAfter("Program failed: " + errorString(err)); cleanupErr != nil {
			return result, cleanupErr
		}
		return result, err
	}
	if result.IsError || signal.Err() != nil {
		message := "Program cancelled"
		if result.IsError && result.Error != nil {
			message = result.Error.Message
		}
		if cleanupErr := releaseAfter(message); cleanupErr != nil {
			return result, cleanupErr
		}
		return result, nil
	}
	owner := h.owner(a)
	text := ""
	if execution.Parent == nil {
		if owner != nil {
			text, err = owner.reminder(h.inTurn(a))
			if err != nil {
				message := "Held-input query failed: " + errorString(err)
				if signal.Err() != nil {
					message = "Program cancelled"
				}
				if cleanupErr := releaseAfter(message); cleanupErr != nil {
					return result, cleanupErr
				}
				return result, err
			}
		}
		if signal.Err() != nil {
			if cleanupErr := releaseAfter("Program cancelled"); cleanupErr != nil {
				return result, cleanupErr
			}
			return result, nil
		}
	}
	if owner != nil {
		h.mu.Lock()
		h.programOwners[execution] = owner
		h.mu.Unlock()
	}
	if text != "" && (owner == nil || !owner.isClosing()) {
		result.AdditionalContexts = append(append([]llm.Message{}, result.AdditionalContexts...),
			llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, noticeSource("cua-held-inputs", "CUA inputs remain held")))
	}
	return result, nil
}
