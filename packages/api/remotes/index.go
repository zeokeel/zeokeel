// Port of DSH packages/api/remotes/src/index.ts (Host entry).
//
// Registers this application's selected Cordis event source with the
// Gateway.

package remotes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
)

// Name is the stable Cordis plugin name.
const Name = "api-remotes"

// Inject is the required Host service: the Gateway owns the physical Remote
// stream mux.
var Inject = []string{gateway.ServiceName}

// Agent is the scoped Agent a forwarded waterfall request carries directly
// as `request["agent"]` (DSH Agent: `id` and `ctx`).
type Agent interface {
	ID() string
	Ctx() cordis.Context
}

// RemoteEventRegistrar is the slice of `typertGateway` this plugin uses.
type RemoteEventRegistrar interface {
	RegisterRemoteEvents(source gateway.TypertRemoteEventSource, host gateway.RemoteEventHostInfo) (func(), error)
}

// GatewayKey resolves the Gateway through the slice this plugin uses.
var GatewayKey = cordis.NewServiceKey[RemoteEventRegistrar](gateway.ServiceName)

// Plugin registers the forwarded Cordis event source.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return Inject }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error { return Apply(ctx) }

// userHomeDir is os.homedir(); a test seam.
var userHomeDir = os.UserHomeDir

// Apply registers this application's selected Cordis event source.
func Apply(ctx cordis.Context) error {
	service, err := ctx.Require(GatewayKey)
	if err != nil {
		return err
	}
	home, _ := userHomeDir()
	var bodyErr error
	_, err = ctx.EffectLabeled("api-remotes: forwarded Cordis event source", func() cordis.Effect {
		remove, err := service.RegisterRemoteEvents(remoteEventSource(ctx), gateway.RemoteEventHostInfo{Home: home})
		if err != nil {
			bodyErr = err
			return nil
		}
		return cordis.Effect{cordis.CleanupOf(remove)}
	})
	if err == nil {
		err = bodyErr
	}
	return err
}

// remoteEventSource creates the sole queue and listener set consumed by the
// registered Gateway.
func remoteEventSource(ctx cordis.Context) gateway.TypertRemoteEventSource {
	return func(signal context.Context) <-chan gateway.TypertRemoteEventDispatch {
		queue := newRemoteEventQueue()
		var disposers []*cordis.Disposer
		for _, entry := range APIRemoteForwardedEvents {
			event, resources := entry.Event, entry.Resources
			var disposer *cordis.Disposer
			var err error
			if entry.Mode == ModeEmit {
				disposer, err = ctx.On(event, func(args []cordis.Value) cordis.EventResult {
					values, err := assertJSONArgs(event, args)
					if err != nil {
						// DSH throws to the emitter; a Go emit cannot fail, so
						// the notification is dropped with a warning.
						ctx.Logger().Warn(err.Error(), nil)
						return cordis.Continue()
					}
					queue.push(&gateway.TypertRemoteEventFrame{Event: event, Args: values, Resources: resources})
					return cordis.Continue()
				})
			} else {
				disposer, err = ctx.OnWaterfallAsync(event, func(waterfallCtx context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
					return forwardScoped(queue, event, args, next)
				})
			}
			if err == nil {
				disposers = append(disposers, disposer)
			}
		}
		return queue.iterate(signal, func() {
			for _, disposer := range disposers {
				disposer.Dispose()
			}
		})
	}
}

// forwardScoped is one scoped waterfall listener: requests without a
// carrier Agent delegate to the Host chain.
//
// The dispatch carries its scope carrier as the first argument (Go has no
// dispatch receiver), so the carrier is unwrapped here; the request's Agent
// must be exactly that carrier's subject, as DSH checks `request.agent ===
// carrierKeyOf(this)`.
func forwardScoped(queue *remoteEventQueue, event string, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
	var carrier any
	if len(args) > 0 {
		if scoped, ok := args[0].(*scope.Scoped); ok {
			carrier = scope.CarrierKeyOf(scoped)
			args = args[1:]
		}
	}
	if carrier == nil || len(args) == 0 {
		return next.Next()
	}
	request, subject, ok := scopedRequest(args[0])
	if !ok || subject == nil || subject != carrier {
		return &gateway.TypeError{Message: fmt.Sprintf("forwarded scoped event %s must carry its Agent directly", quote(event))}
	}
	agent, ok := asRemoteAgent(subject)
	if !ok {
		return &gateway.TypeError{Message: fmt.Sprintf("forwarded scoped event %s carries an Agent the Gateway cannot address", quote(event))}
	}
	return forwardWaterfall(queue, event, request, gateway.TypertRemoteEventContext{Value: agent.Ctx(), Subject: subject, AgentID: agent.ID()}, next)
}

// asRemoteAgent addresses one request subject as a scoped Agent.
func asRemoteAgent(value any) (Agent, bool) {
	if agent, ok := value.(Agent); ok && agent != nil {
		return agent, true
	}
	if agent, ok := value.(coreagent.Agent); ok && agent != nil {
		return forwardedAgent{agent: agent}, true
	}
	return nil, false
}

// forwardedAgent is the Gateway's address for one core Agent subject.
type forwardedAgent struct{ agent coreagent.Agent }

// ID is the Session-backed identity as a string.
func (a forwardedAgent) ID() string { return string(a.agent.ID()) }

// Ctx is the agent-scoped context.
func (a forwardedAgent) Ctx() cordis.Context { return a.agent.Ctx() }

// scopedRequest projects one forwarded waterfall payload into the DSH request
// object plus its subject. DSH forwards the live request object; Go payloads
// are structs, so the allowlisted events are projected explicitly onto the
// client-visible field names.
func scopedRequest(payload any) (map[string]any, any, bool) {
	switch request := payload.(type) {
	case map[string]any:
		// A hand-built request already carries its Agent.
		subject, present := request["agent"]
		if !present || subject == nil {
			return nil, nil, false
		}
		return request, subject, true
	case userapproval.ApprovalRequestEvent:
		return approvalRequest(request)
	case *userapproval.ApprovalRequestEvent:
		if request == nil {
			return nil, nil, false
		}
		return approvalRequest(*request)
	case userquestions.AskUserQuestionRequestEvent:
		return questionRequest(request)
	case *userquestions.AskUserQuestionRequestEvent:
		if request == nil {
			return nil, nil, false
		}
		return questionRequest(*request)
	}
	return nil, nil, false
}

// approvalRequest projects an `approval/request` payload (`ApprovalRequestEvent`).
func approvalRequest(request userapproval.ApprovalRequestEvent) (map[string]any, any, bool) {
	if request.Agent == nil {
		return nil, nil, false
	}
	fields := map[string]any{"agent": request.Agent, "toolName": request.ToolName}
	if request.CallID != "" {
		fields["callId"] = string(request.CallID)
	}
	if request.Reason != nil {
		fields["reason"] = *request.Reason
	}
	if request.DisplayReason != nil {
		fields["displayReason"] = request.DisplayReason
	}
	if request.Signal != nil {
		fields["signal"] = request.Signal
	}
	return fields, request.Agent, true
}

// questionRequest projects a `user-questions/request` payload.
func questionRequest(request userquestions.AskUserQuestionRequestEvent) (map[string]any, any, bool) {
	if request.Agent == nil {
		return nil, nil, false
	}
	fields := map[string]any{"agent": request.Agent, "questions": request.Questions}
	if request.Wait != nil {
		fields["wait"] = request.Wait
	}
	if request.Signal != nil {
		fields["signal"] = request.Signal
	}
	return fields, request.Agent, true
}

// forwardWaterfall bridges one Cordis waterfall listener through the
// Gateway-owned pending event. A Client result is the waterfall value (a
// json.RawMessage); a rejection is returned as the error value.
func forwardWaterfall(queue *remoteEventQueue, event string, request map[string]any, scoped gateway.TypertRemoteEventContext, next *cordis.AsyncWaterfallNext) cordis.Value {
	settled := make(chan cordis.Value, 1)
	var once sync.Once
	settle := func(value cordis.Value) { once.Do(func() { settled <- value }) }
	dispatch := &gateway.TypertRemoteEventInvocation{
		Event: event, Request: request, Context: scoped,
		Resolve: func(outcome gateway.TypertRemoteEventOutcome) {
			if outcome.Kind == "result" {
				if outcome.Value == nil {
					settle(nil)
				} else {
					settle(json.RawMessage(outcome.Value))
				}
				return
			}
			go func() { settle(next.Next()) }()
		},
		Reject: func(reason error) { settle(reason) },
	}
	if !queue.push(dispatch) {
		return next.Next()
	}
	return <-settled
}

// assertJSONArgs rejects an allowlisted event whose runtime arguments are not
// lossless JSON data.
func assertJSONArgs(event string, args []cordis.Value) ([]any, error) {
	values := make([]any, len(args))
	for index, arg := range args {
		if !gateway.IsRemoteJSONGoValue(arg) {
			return nil, fmt.Errorf("forwarded host event %s argument %d is not lossless JSON data", quote(event), index)
		}
		values[index] = arg
	}
	return values, nil
}

func quote(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

// remoteEventQueue bridges synchronous Cordis listeners to the Gateway's
// pull-driven source channel.
type remoteEventQueue struct {
	mu     sync.Mutex
	buffer []gateway.TypertRemoteEventDispatch
	done   bool
	wake   chan struct{}
}

func newRemoteEventQueue() *remoteEventQueue {
	return &remoteEventQueue{wake: make(chan struct{}, 1)}
}

func (q *remoteEventQueue) push(dispatch gateway.TypertRemoteEventDispatch) bool {
	q.mu.Lock()
	if q.done {
		q.mu.Unlock()
		return false
	}
	q.buffer = append(q.buffer, dispatch)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return true
}

func (q *remoteEventQueue) end(reason error) {
	q.mu.Lock()
	if q.done {
		q.mu.Unlock()
		return
	}
	q.done = true
	buffered := q.buffer
	q.buffer = nil
	q.mu.Unlock()
	for _, dispatch := range buffered {
		if invocation, ok := dispatch.(*gateway.TypertRemoteEventInvocation); ok {
			invocation.Reject(reason)
		}
	}
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// iterate delivers buffered and later dispatches on the returned channel
// until signal aborts; the channel then closes, queued waterfalls are
// rejected and cleanup runs.
func (q *remoteEventQueue) iterate(signal context.Context, cleanup func()) <-chan gateway.TypertRemoteEventDispatch {
	out := make(chan gateway.TypertRemoteEventDispatch)
	go func() {
		defer func() {
			q.end(remoteEventSourceEndReason(signal))
			cleanup()
			close(out)
		}()
		for {
			if signal.Err() != nil {
				return
			}
			q.mu.Lock()
			if q.done {
				q.mu.Unlock()
				return
			}
			if len(q.buffer) == 0 {
				q.mu.Unlock()
				select {
				case <-q.wake:
				case <-signal.Done():
				}
				continue
			}
			dispatch := q.buffer[0]
			q.buffer = q.buffer[1:]
			q.mu.Unlock()
			select {
			case out <- dispatch:
			case <-signal.Done():
				if invocation, ok := dispatch.(*gateway.TypertRemoteEventInvocation); ok {
					invocation.Reject(remoteEventSourceEndReason(signal))
				}
				return
			}
		}
	}()
	return out
}

// remoteEventSourceEndReason normalizes an event-source shutdown for pending
// Host waterfalls.
func remoteEventSourceEndReason(signal context.Context) error {
	if signal.Err() != nil {
		if cause := context.Cause(signal); cause != nil {
			return cause
		}
	}
	return errors.New("api-remotes: forwarded Remote event source ended")
}
