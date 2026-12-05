// Port of DSH packages/client/ui-trajectory/src/index.ts.
//
// Trajectory Host inspector retaining tool values only for live Session
// instances.

package uitrajectory

import (
	"container/list"
	"context"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service key (`ctx.sessionToolResults`).
const ServiceName = "sessionToolResults"

// Namespace is the Remote namespace.
const Namespace = "toolResults"

// Key resolves the service.
var Key = cordis.NewServiceKey[*SessionToolResults](ServiceName)

// Event and service names read by the inspector.
const (
	SessionsServiceName  = "sessions"
	EventToolsResult     = "tools/result"
	EventSessionEvent    = "session/event"
	EventSessionDisposed = "session/disposed"
)

// Config is the count limit for each live Session's transient tool results.
var Config = schemastery.Object(
	schemastery.Field("maxResultsPerSession", schemastery.Natural().Min(1).Default(1000)),
)

// Options is the decoded Config.
type Options struct {
	// MaxResultsPerSession is the maximum retained results per Session,
	// including values awaiting a result event.
	MaxResultsPerSession int `json:"maxResultsPerSession"`
}

// Plugin is the Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return "SessionToolResults" }

// Inject is DSH `static inject = ['sessions', 'typert']`.
func (Plugin) Inject() []string { return []string{SessionsServiceName, registry.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, config cordis.Value) error {
	var options Options
	if err := schemastery.Decode(config, &options); err != nil {
		return err
	}
	service, err := New(ctx, options)
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, service); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, sessionToolResultsMethods...)
	return err
}

type watchArgs struct {
	Request SessionToolResultRequest `remote:"request"`
}

// liveResults are one Session's retained values, oldest first, keyed by
// ToolCallId (string) until their result event commits, then by seq
// (float64).
type liveResults struct {
	order     *list.List
	index     map[any]*list.Element
	listeners map[*chan struct{}]*float64
}

type resultEntry struct {
	key   any
	value any
}

func emptyResults() *liveResults {
	return &liveResults{order: list.New(), index: map[any]*list.Element{}, listeners: map[*chan struct{}]*float64{}}
}

func (r *liveResults) set(key, value any) {
	if element, ok := r.index[key]; ok {
		element.Value.(*resultEntry).value = value
		return
	}
	r.index[key] = r.order.PushBack(&resultEntry{key: key, value: value})
}

func (r *liveResults) get(key any) (any, bool) {
	element, ok := r.index[key]
	if !ok {
		return nil, false
	}
	return element.Value.(*resultEntry).value, true
}

func (r *liveResults) remove(key any) {
	if element, ok := r.index[key]; ok {
		r.order.Remove(element)
		delete(r.index, key)
	}
}

func (r *liveResults) clear() {
	r.order.Init()
	r.index = map[any]*list.Element{}
}

// notify wakes the listeners following seq (nil wakes every listener).
func (r *liveResults) notify(seq *float64) {
	for wake, followed := range r.listeners {
		if seq == nil || followed == nil || *followed == *seq {
			select {
			case *wake <- struct{}{}:
			default:
			}
		}
	}
}

// SessionToolResults is the read-only Remote inspection of tool values
// produced in this Session lifetime.
type SessionToolResults struct {
	ctx    cordis.Context
	config Options

	mu      sync.Mutex
	results map[*session.Session]*liveResults

	lifetime context.Context
	cancel   context.CancelFunc
}

// New creates the inspector owned by ctx.
func New(ctx cordis.Context, config Options) (*SessionToolResults, error) {
	lifetime, cancel := context.WithCancel(context.Background())
	s := &SessionToolResults{ctx: ctx, config: config, results: map[*session.Session]*liveResults{}, lifetime: lifetime, cancel: cancel}
	// DSH registers every listener with `{ global: true }`: the inspector
	// observes results of every Agent. `tools.OnResultWithOptions` unwraps the
	// pipeline's scope carrier, so the inspector sees real `tools/result`
	// dispatches, not only hand-emitted ones.
	global := cordis.EventOptions{Global: true}
	if _, err := tools.OnResultWithOptions(ctx, global, func(exec *tools.ToolExecution, result tools.ToolExecutionResult) error {
		if exec != nil {
			s.onToolResult(exec, &result)
		}
		return nil
	}); err != nil {
		cancel()
		return nil, err
	}
	if _, err := session.OnEvent(ctx, func(current *session.Session, event session.SessionEvent) {
		s.onSessionEvent(current, event)
	}); err != nil {
		cancel()
		return nil, err
	}
	if _, err := session.OnDisposed(ctx, func(current *session.Session) {
		s.onSessionDisposed(current)
	}); err != nil {
		cancel()
		return nil, err
	}
	if _, err := ctx.EffectLabeled("tool-results: live values and followers", func() cordis.Effect {
		return cordis.Effect{func() {
			cancel()
			s.mu.Lock()
			for _, state := range s.results {
				state.clear()
			}
			s.results = map[*session.Session]*liveResults{}
			s.mu.Unlock()
		}}
	}); err != nil {
		cancel()
		return nil, err
	}
	return s, nil
}

func (s *SessionToolResults) onToolResult(exec *tools.ToolExecution, result *tools.ToolExecutionResult) {
	if result.IsError || exec.Agent == nil {
		return
	}
	current := exec.Agent.Session()
	if !s.isLive(current) {
		return
	}
	key := string(exec.CallID)
	value, _ := resultValue(result)
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.forSessionLocked(current)
	state.set(key, value)
	if len(state.index) <= s.config.MaxResultsPerSession {
		return
	}
	oldest := state.order.Front().Value.(*resultEntry)
	state.remove(oldest.key)
	if seq, ok := oldest.key.(float64); ok {
		state.notify(&seq)
	}
}

func (s *SessionToolResults) onSessionEvent(current *session.Session, event session.SessionEvent) {
	callID, ok := eventCallID(event)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.results[current]
	if !ok {
		return
	}
	value, ok := state.get(callID)
	if !ok {
		return
	}
	state.remove(callID)
	seq := float64(event.Seq)
	state.set(seq, value)
	state.notify(&seq)
}

func (s *SessionToolResults) onSessionDisposed(current *session.Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.results[current]
	if !ok {
		return
	}
	delete(s.results, current)
	state.clear()
	state.notify(nil)
}

func (s *SessionToolResults) forSessionLocked(current *session.Session) *liveResults {
	state, ok := s.results[current]
	if !ok {
		state = emptyResults()
		s.results[current] = state
	}
	return state
}

// Watch observes one committed result without loading a Session or reading
// its history. Values disappear on count eviction or when the exact Session
// instance leaves the registry. A cold read stays unavailable. It yields the
// current availability and changes until cancellation or service disposal.
func (s *SessionToolResults) Watch(request SessionToolResultRequest, signal context.Context, yield func(SessionToolResultValue) error) error {
	if signal == nil {
		signal = context.Background()
	}
	if signal.Err() != nil || s.lifetime.Err() != nil {
		return nil
	}
	current, _ := s.liveSession(request.SessionID)
	wake := make(chan struct{}, 1)
	seq := request.Seq
	s.mu.Lock()
	state := emptyResults()
	if current != nil {
		state = s.forSessionLocked(current)
	}
	state.listeners[&wake] = &seq
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(state.listeners, &wake)
		s.mu.Unlock()
	}()
	for {
		s.mu.Lock()
		value, ok := state.get(seq)
		s.mu.Unlock()
		if err := yield(SessionToolResultValue{Available: ok, Value: value}); err != nil {
			return err
		}
		select {
		case <-wake:
		case <-signal.Done():
			return nil
		case <-s.lifetime.Done():
			return nil
		}
		if signal.Err() != nil || s.lifetime.Err() != nil {
			return nil
		}
	}
}

// sessionToolResultsOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func sessionToolResultsOf(inv *gateway.Invocation) *SessionToolResults {
	return gateway.MustReceiver[*SessionToolResults](inv)
}

// sessionToolResultsMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var sessionToolResultsMethods = []gateway.Method{
	gateway.Stream(Namespace, "watch", func(inv *gateway.Invocation, args watchArgs, yield func(SessionToolResultValue) error) error {
		return sessionToolResultsOf(inv).Watch(args.Request, inv.Signal, yield)
	}, gateway.WithService(ServiceName), gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, sessionToolResultsMethods...) }
