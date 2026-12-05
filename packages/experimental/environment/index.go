// Port of DSH packages/experimental/environment/src/index.ts.
//
// Execution environment service: runs tool-owned functions inside a long-lived
// daemon on another machine. A tool body splits into daemon-side I/O (the
// remote function), host-side state changes (handlers the function reaches
// through `env.origin`, or ordinary code after a call returns) and
// model-facing formatting (the tool's `output.render`). Transport providers
// register named environments; each run of a definition names the handle it
// runs in.
//
// Go mapping (PARITY.md): `AbortSignal` is `context.Context`, the definition
// `fn.toString()` is Function.Source (the daemon resolves the Go
// implementation of that source in process), and the zod result schema is a Go
// validator.

package environment

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.environments`).
const ServiceName = "environments"

// Key resolves `ctx.environments`.
var Key = cordis.NewServiceKey[*Registry](ServiceName)

// EventChange fires once per registration and once per effective
// unregistration, after List and Get reflect the change; a removed
// registration's connection is already detached and closing. Listener failures
// are logged and do not undo the change (DSH `environments/change`).
const EventChange = "environments/change"

// maxTimerDelayMs is Node's largest timer delay; DSH's zod schema caps every
// configured duration at 2_147_483_647.
const maxTimerDelayMs = 2_147_483_647

// Config are the connection and execution bounds shared by registered
// environments.
type Config struct {
	// MaxFrameBytes is the largest frame in either direction; a larger message
	// travels as several frames. At least 1024 and at most MaxMessageBytes.
	MaxFrameBytes int `json:"maxFrameBytes"`
	// MaxMessageBytes is the largest encoded message in either direction: a
	// run's source, arguments and method names, its result, or one origin call
	// or result. It also bounds `exec` output. At least 1024.
	MaxMessageBytes int `json:"maxMessageBytes"`
	// MaxPending is the largest number of outstanding runs, and of outstanding
	// host calls from the daemon.
	MaxPending int `json:"maxPending"`
	// CancelGraceMs is the time the daemon has to answer a cancelled run before
	// the connection closes. The daemon terminates the worker of a run that has
	// not stopped within half of it.
	CancelGraceMs int `json:"cancelGraceMs"`
	// KillGraceMs is the time between SIGTERM and SIGKILL for the process
	// groups of a run's remaining `exec` calls.
	KillGraceMs int `json:"killGraceMs"`
	// ConnectTimeoutMs is the time to open a channel and complete the
	// handshake, excluding time a person spends confirming trust.
	ConnectTimeoutMs int `json:"connectTimeoutMs"`
}

// ConfigSchema is the Loader schema of this plugin, identical to DSH's.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxFrameBytes", schemastery.Natural().Min(MinLimitBytes).Default(1024*1024)),
	schemastery.Field("maxMessageBytes", schemastery.Natural().Min(MinLimitBytes).Default(64*1024*1024)),
	schemastery.Field("maxPending", schemastery.Natural().Min(1).Default(64)),
	schemastery.Field("cancelGraceMs", schemastery.Natural().Min(1).Default(10_000)),
	schemastery.Field("killGraceMs", schemastery.Natural().Min(1).Default(2000)),
	schemastery.Field("connectTimeoutMs", schemastery.Natural().Min(1).Default(30_000)),
).WithRefine(func(value any) error {
	fields, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	frame, frameOK := fields["maxFrameBytes"].(float64)
	message, messageOK := fields["maxMessageBytes"].(float64)
	if frameOK && messageOK && frame > message {
		return errors.New("maxFrameBytes must not exceed maxMessageBytes")
	}
	return nil
})

// validateConfig re-checks the resolved config as DSH's zod schema does.
func validateConfig(config Config) error {
	positive := func(name string, value int) error {
		if value < 1 {
			return fmt.Errorf("%s: Too small: expected number to be >0", name)
		}
		if value > maxTimerDelayMs {
			return fmt.Errorf("%s: Too big: expected number to be <=%d", name, maxTimerDelayMs)
		}
		return nil
	}
	for _, field := range []struct {
		name  string
		value int
	}{
		{"maxFrameBytes", config.MaxFrameBytes}, {"maxMessageBytes", config.MaxMessageBytes},
		{"maxPending", config.MaxPending}, {"cancelGraceMs", config.CancelGraceMs},
		{"killGraceMs", config.KillGraceMs}, {"connectTimeoutMs", config.ConnectTimeoutMs},
	} {
		if err := positive(field.name, field.value); err != nil {
			return err
		}
	}
	if config.MaxFrameBytes < MinLimitBytes {
		return fmt.Errorf("maxFrameBytes: Too small: expected number to be >=%d", MinLimitBytes)
	}
	if config.MaxMessageBytes < MinLimitBytes {
		return fmt.Errorf("maxMessageBytes: Too small: expected number to be >=%d", MinLimitBytes)
	}
	if config.MaxFrameBytes > config.MaxMessageBytes {
		return errors.New("maxFrameBytes must not exceed maxMessageBytes")
	}
	return nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-environment`; DSH's default export
// is the EnvironmentRegistry service class.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "EnvironmentRegistry" }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate validates the config and provides `ctx.environments`.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	registry, err := NewRegistry(ctx, config)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, registry)
	return err
}

// Function is the daemon-side code of one definition (DSH
// `EnvironmentFunction`). Only its Source travels the wire; the daemon runs the
// Go implementation registered under that source.
type Function interface {
	// Source is the definition's source text: its identity on the wire.
	Source() string
	// Run runs one call with args and the daemon environment.
	Run(args Value, env *RunContext) (Value, error)
}

// RunContext is the daemon environment a run's function sees (DSH
// `EnvironmentContext`).
type RunContext struct {
	// Cwd is the daemon process working directory.
	Cwd string
	// Platform is the daemon machine's platform.
	Platform string
	// Signal aborts when the host cancels the run or the connection closes.
	Signal context.Context
	// Limits are the connection's bounds.
	Limits Limits
	// Exec runs one program on the daemon machine without a shell.
	Exec func(argv []string, options *ExecOptions) (ExecResult, error)
	// Origin holds the definition's host handlers, by name.
	Origin map[string]func(params Value) (Value, error)
}

// DefineOptions select the result validation and the host handlers of one
// definition (DSH `EnvironmentDefineOptions`).
type DefineOptions struct {
	// Result validates the remote function's result; nil accepts any value.
	Result func(Value) (Value, error)
	// Handlers are the host-side handlers the remote function reaches through
	// `env.origin`, by name; the map's keys are the origin method names.
	Handlers map[string]HostHandler
}

// CallOptions are the options of one run (DSH `EnvironmentRunner` options).
type CallOptions struct {
	// Confirm asks a person to agree to a trust decision the transport needs,
	// such as an unknown SSH host key, while the run waits for the connection.
	// nil means such decisions fail with instructions.
	Confirm func(question Confirmation) (bool, error)
}

// Runner runs one definition at most once per call.
type Runner struct {
	registry   *Registry
	definition *definition
}

// definition is what every call of one definition sends and validates.
type definition struct {
	RunDefinition
	hash     string
	result   func(Value) (Value, error)
	handlers map[string]HostHandler
	methods  []string
}

// connection is one open daemon connection.
type connection struct {
	peer    *RpcPeer
	channel *Channel
	// definitions are the hashes of the definitions the daemon holds.
	definitions map[string]struct{}
	// refusal is the handshake failure with which this service closed the
	// connection, if any.
	refusal error
}

// waiter is one run waiting for a connection to open.
type waiter struct {
	confirm func(Confirmation) (bool, error)
	signal  context.Context
}

// entry is an environment's connection, open or opening, with its waiters.
type entry struct {
	ready    chan struct{}
	conn     *connection
	err      error
	cancel   context.CancelCauseFunc
	waiters  map[*waiter]struct{}
	settled  bool
	release  func()
	openOnce sync.Once
}

// registration is one provider contribution.
type registration struct {
	Info
	transport Transport
}

// activeRun is one run the host is serving `call` requests for.
type activeRun struct {
	peer     *RpcPeer
	handlers map[string]HostHandler
	methods  []string
	signal   context.Context
}

// Registry is the owner of environment registrations and of one daemon
// connection per environment (DSH `EnvironmentRegistry`).
type Registry struct {
	ctx    cordis.Context
	config Config
	// Limits are the bounds of every connection, for sizing arguments, results
	// and origin values; functions read them as `env.limits`.
	Limits Limits

	mu            sync.Mutex
	registrations map[Handle]*registration
	connections   map[Handle]*entry
	channels      map[*Channel]struct{}
	runs          map[uint64]*activeRun
	nextRun       uint64
	disposal      *EnvironmentError

	lifetime       context.Context
	cancelLifetime context.CancelCauseFunc
}

// NewRegistry builds the service (DSH `new EnvironmentRegistry(ctx, config)`).
func NewRegistry(ctx cordis.Context, config Config) (*Registry, error) {
	if err := validateConfig(config); err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancelCause(context.Background())
	registry := &Registry{
		ctx:            ctx,
		config:         config,
		Limits:         Limits{MaxMessageBytes: config.MaxMessageBytes},
		registrations:  map[Handle]*registration{},
		connections:    map[Handle]*entry{},
		channels:       map[*Channel]struct{}{},
		runs:           map[uint64]*activeRun{},
		nextRun:        1,
		lifetime:       lifetime,
		cancelLifetime: cancel,
	}
	// DSH: `ctx.effect(() => () => this.dispose(), 'environment.connections')`.
	if _, err := ctx.EffectLabeled("environment.connections", func() cordis.Effect {
		return cordis.Effect{func() { _ = registry.Dispose() }}
	}); err != nil {
		return nil, err
	}
	return registry, nil
}

// Handle admits a provider identifier without interpreting its format.
func (r *Registry) Handle(value string) (Handle, error) { return NewHandle(value) }

// Register contributes an environment and its connection capability and emits
// `environments/change` once registered. The returned disposer removes this
// registration, closes its connection and emits the event; later calls do
// nothing.
func (r *Registry) Register(info Info, transport Transport) (dispose func(), err error) {
	if _, err := NewHandle(string(info.Handle)); err != nil {
		return nil, err
	}
	r.mu.Lock()
	if _, exists := r.registrations[info.Handle]; exists {
		r.mu.Unlock()
		return nil, fmt.Errorf("Environment %q is already registered", info.Handle)
	}
	registered := &registration{Info: info, transport: transport}
	r.registrations[info.Handle] = registered
	r.mu.Unlock()
	r.changed()
	var once sync.Once
	return func() {
		once.Do(func() { r.unregister(info.Handle, registered) })
	}, nil
}

func (r *Registry) unregister(handle Handle, registered *registration) {
	r.mu.Lock()
	if r.registrations[handle] != registered {
		r.mu.Unlock()
		return
	}
	delete(r.registrations, handle)
	entry := r.connections[handle]
	if entry != nil {
		delete(r.connections, handle)
	}
	r.mu.Unlock()
	if entry != nil {
		reason := fmt.Errorf("Environment %q was unregistered", handle)
		entry.cancel(reason)
		go func() {
			<-entry.ready
			if entry.conn != nil {
				entry.conn.peer.Close(reason)
			}
		}()
	}
	r.changed()
}

// changed notifies `environments/change` listeners after a committed change; a
// failing listener is logged and skipped.
func (r *Registry) changed() {
	defer func() {
		if recovered := recover(); recovered != nil {
			r.listenerFailed(fmt.Errorf("%v", recovered))
		}
	}()
	r.ctx.Emit(EventChange)
}

func (r *Registry) listenerFailed(err error) {
	defer func() { _ = recover() }()
	r.ctx.Logger().Warn(fmt.Sprintf("An environments/change listener failed: %v", err), nil)
}

// List snapshots the public metadata of current provider contributions.
func (r *Registry) List() []Info {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Info, 0, len(r.registrations))
	for _, registered := range r.registrations {
		out = append(out, registered.Info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Handle < out[j].Handle })
	return out
}

// Get reads the current registration's public metadata; it fails when the
// environment is unavailable.
func (r *Registry) Get(handle Handle) (Info, error) {
	registered, err := r.registration(handle)
	if err != nil {
		return Info{}, err
	}
	return registered.Info, nil
}

func (r *Registry) registration(handle Handle) (*registration, error) {
	r.mu.Lock()
	registered := r.registrations[handle]
	names := make([]string, 0, len(r.registrations))
	for name := range r.registrations {
		names = append(names, string(name))
	}
	r.mu.Unlock()
	if registered != nil {
		return registered, nil
	}
	sort.Strings(names)
	listing := "none"
	if len(names) > 0 {
		listing = joinComma(names)
	}
	return nil, unreachableError(fmt.Errorf("Environment %q is not registered; registered: %s", handle, listing))
}

func joinComma(values []string) string {
	out := ""
	for index, value := range values {
		if index > 0 {
			out += ", "
		}
		out += value
	}
	return out
}

// Define defines fn for execution processes; each run names its environment.
// Only its source text and the names of its origin handlers are sent, so the
// daemon must hold the Go implementation of that source (see Function).
// Arguments, results and origin values are copied by the clone; values it
// cannot copy fail their run. The keys of options.Handlers, read here once, are
// the `env.origin` methods. Defining neither contacts an environment nor
// requires a registration.
func (r *Registry) Define(fn Function, options DefineOptions) *Runner {
	source := fn.Source()
	handlers := options.Handlers
	if handlers == nil {
		handlers = map[string]HostHandler{}
	}
	methods := make([]string, 0, len(handlers))
	for name := range handlers {
		methods = append(methods, name)
	}
	sort.Strings(methods)
	registerFunction(source, fn)
	return &Runner{
		registry: r,
		definition: &definition{
			RunDefinition: RunDefinition{Source: source, Methods: methods},
			hash:          DefinitionHash(RunDefinition{Source: source, Methods: methods}),
			result:        options.Result,
			handlers:      handlers,
			methods:       methods,
		},
	}
}

// Call runs the definition once in the environment named by handle.
func (runner *Runner) Call(ctx context.Context, handle Handle, args Value, options CallOptions) (Value, error) {
	return runner.registry.call(runner.definition, handle, args, options, ctx)
}

func (r *Registry) call(def *definition, handle Handle, args Value, options CallOptions, signal context.Context) (Value, error) {
	if err := context.Cause(signal); err != nil {
		return nil, err
	}
	r.mu.Lock()
	disposal := r.disposal
	r.mu.Unlock()
	if disposal != nil {
		return nil, disposal
	}
	registered, err := r.registration(handle)
	if err != nil {
		return nil, err
	}
	// One reconnect covers a connection that closed before this run was sent,
	// such as a daemon that just went idle.
	for attempt := 0; ; attempt++ {
		r.mu.Lock()
		current := r.registrations[handle]
		r.mu.Unlock()
		if current != registered {
			return nil, unreachableError(fmt.Errorf("Environment %q was unregistered", handle))
		}
		conn, retryErr := r.connected(handle, options, signal, attempt == 0)
		if retryErr != nil {
			return nil, retryErr
		}
		if conn == nil {
			continue
		}
		value, sendErr := r.send(conn, def, args, options, signal)
		if sendErr != nil {
			var lost *connectionLostError
			if attempt == 0 && errors.As(sendErr, &lost) {
				continue
			}
			if errors.As(sendErr, &lost) {
				return nil, unreachableError(sendErr)
			}
			return nil, sendErr
		}
		return value, nil
	}
}

// connected waits for an open, authenticated connection. A nil connection with
// a nil error means the connection closed before use and one retry remains.
func (r *Registry) connected(handle Handle, options CallOptions, signal context.Context, retry bool) (*connection, error) {
	current := &waiter{confirm: options.Confirm, signal: signal}
	entry := r.connect(handle, current)
	defer r.leave(entry, current)
	select {
	case <-entry.ready:
	case <-signal.Done():
		cause := context.Cause(signal)
		if cause == nil {
			cause = context.Canceled
		}
		var lost *connectionLostError
		if retry && errors.As(cause, &lost) {
			return nil, nil
		}
		return nil, cause
	}
	if entry.err != nil {
		var lost *connectionLostError
		if retry && errors.As(entry.err, &lost) {
			return nil, nil
		}
		if context.Cause(signal) != nil {
			return nil, context.Cause(signal)
		}
		var harness *dsherror.HarnessError
		if errors.As(entry.err, &harness) {
			return nil, entry.err
		}
		return nil, unreachableError(entry.err)
	}
	return entry.conn, nil
}

// send transmits one run over an open connection.
func (r *Registry) send(conn *connection, def *definition, args Value, options CallOptions, signal context.Context) (Value, error) {
	r.mu.Lock()
	run := r.nextRun
	r.nextRun++
	finished, cancelFinished := context.WithCancelCause(context.Background())
	runSignal, cancelRun := mergedContext(signal, finished)
	r.runs[run] = &activeRun{peer: conn.peer, handlers: def.handlers, methods: def.methods, signal: runSignal}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.runs, run)
		r.mu.Unlock()
		cancelFinished(errors.New("Execution environment run finished"))
		cancelRun()
	}()

	params := NewObject("run", float64(run), "hash", def.hash)
	if _, known := conn.definitions[def.hash]; !known {
		methods := make([]Value, len(def.Methods))
		for index, method := range def.Methods {
			methods[index] = method
		}
		params.Set("definition", NewObject("source", def.Source, "methods", methods))
	}
	params.Set("args", args)
	value, err := conn.peer.Request(signal, "run", params)
	if err != nil {
		var notSent *RpcNotSentError
		if errors.As(err, &notSent) {
			return nil, &connectionLostError{message: notSent.Error(), cause: notSent}
		}
		if context.Cause(signal) != nil {
			return nil, context.Cause(signal)
		}
		r.mu.Lock()
		disposal := r.disposal
		r.mu.Unlock()
		if disposal != nil && errors.Is(err, disposal) {
			return nil, err
		}
		var remote *RemoteRequestError
		if errors.As(err, &remote) {
			conn.definitions[def.hash] = struct{}{}
			failure := remote.Failure
			return nil, NewEnvironmentError(failure.Message, CodeRunFailed, err).withRemote(failure)
		}
		if !conn.peer.Failed() {
			return nil, NewEnvironmentError(err.Error(), CodeRequestRefused, err)
		}
		reason, endErr := withEnd(conn.channel, err, signal)
		if endErr != nil {
			return nil, endErr
		}
		return nil, NewEnvironmentError(reason.Error(), CodeOutcomeUnknown, err)
	}
	conn.definitions[def.hash] = struct{}{}
	if def.result != nil {
		validated, validateErr := def.result(value)
		if validateErr != nil {
			return nil, NewEnvironmentError("Execution environment result failed validation: "+validateErr.Error(), CodeInvalidResult, validateErr)
		}
		return validated, nil
	}
	return value, nil
}

// connect returns the environment's entry, creating and starting the open when
// there is none.
func (r *Registry) connect(handle Handle, pending *waiter) *entry {
	r.mu.Lock()
	if existing := r.connections[handle]; existing != nil {
		existing.waiters[pending] = struct{}{}
		r.mu.Unlock()
		return existing
	}
	ctx, cancel := context.WithCancelCause(r.lifetime)
	entry := &entry{
		ready:   make(chan struct{}),
		cancel:  cancel,
		waiters: map[*waiter]struct{}{pending: {}},
	}
	entry.release = func() {
		r.mu.Lock()
		if r.connections[handle] == entry {
			delete(r.connections, handle)
		}
		r.mu.Unlock()
	}
	r.connections[handle] = entry
	r.mu.Unlock()
	go func() {
		conn, err := r.open(handle, ctx, entry)
		entry.conn, entry.err = conn, err
		r.mu.Lock()
		entry.settled = true
		r.mu.Unlock()
		close(entry.ready)
		if conn != nil {
			go func() {
				<-conn.peer.Closed()
				entry.release()
			}()
		} else {
			entry.release()
		}
	}()
	return entry
}

// leave removes a run that stopped waiting; an open nobody waits for any more
// is aborted.
func (r *Registry) leave(entry *entry, pending *waiter) {
	r.mu.Lock()
	delete(entry.waiters, pending)
	abandoned := len(entry.waiters) == 0 && !entry.settled
	r.mu.Unlock()
	if !abandoned {
		return
	}
	entry.release()
	entry.cancel(errors.New("Every run waiting for the execution environment connection was cancelled"))
}

// open opens and authenticates one channel.
func (r *Registry) open(handle Handle, signal context.Context, entry *entry) (*connection, error) {
	registered, err := r.registration(handle)
	if err != nil {
		return nil, err
	}
	config := r.config
	// The deadline pauses while a person is asked to confirm trust.
	deadline := newDeadline(config.ConnectTimeoutMs, func() error {
		return fmt.Errorf("Environment %q did not connect within %d ms", handle, config.ConnectTimeoutMs)
	})
	defer deadline.Clear()
	aborted, cancelAborted := context.WithCancelCause(signal)
	defer cancelAborted(nil)
	stopDeadline := context.AfterFunc(deadline.Context(), func() { cancelAborted(context.Cause(deadline.Context())) })
	defer stopDeadline()

	confirm := func(question Confirmation) (bool, error) {
		r.mu.Lock()
		var asked func(Confirmation) (bool, error)
		for candidate := range entry.waiters {
			if candidate.confirm != nil && context.Cause(candidate.signal) == nil {
				asked = candidate.confirm
				break
			}
		}
		r.mu.Unlock()
		if asked == nil {
			return false, nil
		}
		deadline.Pause()
		defer deadline.Resume()
		return asked(question)
	}

	opened := make(chan struct{})
	var (
		channel *Channel
		openErr error
	)
	go func() {
		channel, openErr = registered.transport.Open(OpenContext{
			Signal: aborted, KillGraceMs: config.KillGraceMs, Confirm: confirm,
		})
		close(opened)
	}()
	select {
	case <-opened:
	case <-aborted.Done():
		// A transport that finishes opening after the abort still hands over a
		// channel, which is closed here.
		go func() {
			<-opened
			if channel != nil && channel.Close != nil {
				channel.Close()
			}
		}()
		cause := context.Cause(aborted)
		if cause == nil {
			cause = context.Canceled
		}
		return nil, cause
	}
	if openErr != nil {
		return nil, openErr
	}
	r.mu.Lock()
	r.channels[channel] = struct{}{}
	r.mu.Unlock()
	go func() {
		_ = channel.Ended(context.Background())
		r.mu.Lock()
		delete(r.channels, channel)
		r.mu.Unlock()
	}()

	limits := RpcLimits{
		MaxFrameBytes: config.MaxFrameBytes, MaxMessageBytes: config.MaxMessageBytes,
		MaxPending: config.MaxPending, CancelGraceMs: config.CancelGraceMs,
	}
	var peer *RpcPeer
	serve := func(ctx context.Context, method string, params Value) (Value, error) {
		return r.serve(peer, ctx, method, params)
	}
	peer = NewRpcPeer(channel.Input, channel.Output, limits, serve)
	// An end itself outranks the peer's own disconnect reason: it names the
	// transport failure.
	go func() {
		select {
		case <-peer.Closed():
			if channel.Close != nil {
				channel.Close()
			}
		case <-deadline.Context().Done():
		}
	}()
	go func() {
		if endErr := channel.Ended(context.Background()); endErr != nil {
			peer.Close(endErr)
		}
	}()

	connection := &connection{peer: peer, channel: channel, definitions: map[string]struct{}{}}
	authParams := NewObject(
		"protocol", float64(ProtocolVersion),
		"mechanisms", []Value{"transport"},
		"limits", NewObject(
			"maxFrameBytes", float64(config.MaxFrameBytes),
			"maxMessageBytes", float64(config.MaxMessageBytes),
			"maxPending", float64(config.MaxPending),
			"cancelGraceMs", float64(config.CancelGraceMs),
			"killGraceMs", float64(config.KillGraceMs),
		),
	)
	response, authErr := peer.Request(aborted, "auth", authParams)
	if authErr != nil {
		if peer.Failed() {
			// The channel ended during the handshake; this is retryable because
			// nothing was sent.
			reason, endErr := withEnd(channel, authErr, aborted)
			if endErr != nil {
				return nil, &connectionLostError{message: authErr.Error(), cause: authErr}
			}
			return nil, &connectionLostError{message: reason.Error(), cause: authErr}
		}
		connection.refusal = authErr
		peer.Close(authErr)
		return nil, authErr
	}
	if err := validateAuthResponse(response); err != nil {
		connection.refusal = err
		peer.Close(err)
		return nil, err
	}
	return connection, nil
}

// validateAuthResponse checks the handshake answer (`{ mechanism: 'transport' }`).
func validateAuthResponse(value Value) error {
	object, ok := AsObject(value)
	if !ok || object.Len() != 1 {
		return errors.New("Execution environment daemon sent an invalid auth response")
	}
	mechanism, ok := object.Get("mechanism")
	if !ok {
		return errors.New("Execution environment daemon sent an invalid auth response")
	}
	if text, ok := mechanism.(string); !ok || text != "transport" {
		return errors.New("Execution environment daemon sent an invalid auth mechanism")
	}
	return nil
}

// serve handles one host method the daemon calls.
func (r *Registry) serve(peer *RpcPeer, ctx context.Context, method string, params Value) (Value, error) {
	if method != "call" {
		return nil, fmt.Errorf("Unknown execution environment host method: %s", method)
	}
	object, ok := AsObject(params)
	if !ok {
		return nil, errors.New("Execution environment daemon sent an invalid call")
	}
	runNumber, ok := asPositiveInteger(object.At("run"))
	if !ok {
		return nil, errors.New("Execution environment daemon sent an invalid call")
	}
	name, ok := object.At("method").(string)
	if !ok {
		return nil, errors.New("Execution environment daemon sent an invalid call")
	}
	r.mu.Lock()
	run := r.runs[runNumber]
	r.mu.Unlock()
	if run == nil || run.peer != peer {
		return nil, errors.New("Execution environment run is no longer active")
	}
	var handler HostHandler
	for _, candidate := range run.methods {
		if candidate == name {
			handler = run.handlers[name]
			break
		}
	}
	if handler == nil {
		return nil, fmt.Errorf("Unknown host handler: %s", name)
	}
	combined, cancel := mergedContext(ctx, run.signal)
	defer cancel()
	// Handler parameter types are erased on the wire; handlers validate
	// untrusted daemon input.
	return handler(combined, object.At("params"))
}

// Dispose closes every connection and channel and rejects later runs.
func (r *Registry) Dispose() error {
	disposal := NewEnvironmentError("Execution environment is disposed", CodeDisposed, nil)
	r.mu.Lock()
	if r.disposal != nil {
		r.mu.Unlock()
		return nil
	}
	r.disposal = disposal
	entries := make([]*entry, 0, len(r.connections))
	for _, current := range r.connections {
		entries = append(entries, current)
	}
	r.connections = map[Handle]*entry{}
	r.mu.Unlock()
	r.cancelLifetime(disposal)
	for _, current := range entries {
		current.cancel(disposal)
	}
	for _, current := range entries {
		<-current.ready
		if current.conn != nil {
			current.conn.peer.Close(disposal)
		}
	}
	r.mu.Lock()
	channels := make([]*Channel, 0, len(r.channels))
	for channel := range r.channels {
		channels = append(channels, channel)
	}
	r.mu.Unlock()
	for _, channel := range channels {
		if channel.Close != nil {
			channel.Close()
		}
	}
	for _, channel := range channels {
		_ = channel.Ended(context.Background())
	}
	return nil
}

// Disposed reports whether the service was disposed.
func (r *Registry) Disposed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.disposal != nil
}

// connectionLostError reports that the channel ended before a run was sent; a
// retry may reconnect.
type connectionLostError struct {
	message string
	cause   error
}

func (e *connectionLostError) Error() string { return e.message }
func (e *connectionLostError) Unwrap() error { return e.cause }

// unreachableError wraps a failure as ENVIRONMENT_UNREACHABLE.
func unreachableError(err error) *EnvironmentError {
	return NewEnvironmentError(err.Error(), CodeUnreachable, err)
}

// withEnd adds the channel's end reason to a connection failure, once.
func withEnd(channel *Channel, err error, signal context.Context) (error, error) {
	reason := err
	ended := channel.Ended(signal)
	if ended != nil && ended.Error() != reason.Error() {
		return errors.New(reason.Error() + "; " + ended.Error()), nil
	}
	return errors.New(reason.Error()), nil
}

// mergedContext returns a context that is done when either parent is done,
// with the first parent's cause.
func mergedContext(first, second context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(first)
	stop := context.AfterFunc(second, func() { cancel(context.Cause(second)) })
	return ctx, func() {
		stop()
		cancel(nil)
	}
}

// asPositiveInteger reads a positive integer number.
func asPositiveInteger(value Value) (uint64, bool) {
	number, ok := value.(float64)
	if !ok || number < 1 || number != float64(uint64(number)) {
		return 0, false
	}
	return uint64(number), true
}

// deadline is a pausable timer that aborts its context when the remaining time
// runs out (DSH `class Deadline`).
type deadline struct {
	mu        sync.Mutex
	remaining time.Duration
	closed    bool
	startedAt time.Time
	timer     *time.Timer
	ctx       context.Context
	cancel    context.CancelCauseFunc
	reason    func() error
}

func newDeadline(ms int, reason func() error) *deadline {
	ctx, cancel := context.WithCancelCause(context.Background())
	out := &deadline{
		remaining: time.Duration(ms) * time.Millisecond,
		ctx:       ctx,
		cancel:    cancel,
		reason:    reason,
	}
	out.resumeLocked()
	return out
}

// Context is the aborting context.
func (d *deadline) Context() context.Context { return d.ctx }

// Pause stops counting, as while a person decides.
func (d *deadline) Pause() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.timer != nil {
		d.timer.Stop()
	}
	d.remaining -= time.Since(d.startedAt)
}

// Resume continues counting the remaining time.
func (d *deadline) Resume() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.resumeLocked()
}

func (d *deadline) resumeLocked() {
	if d.closed {
		return
	}
	d.startedAt = time.Now()
	remaining := d.remaining
	if remaining < 0 {
		remaining = 0
	}
	d.timer = time.AfterFunc(remaining, func() { d.cancel(d.reason()) })
}

// Clear stops the deadline for good.
func (d *deadline) Clear() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	if d.timer != nil {
		d.timer.Stop()
	}
}

// FormatConfig renders one resolved config as DSH's settings form shows it.
func FormatConfig(config Config) map[string]string {
	return map[string]string{
		"maxFrameBytes":    strconv.Itoa(config.MaxFrameBytes),
		"maxMessageBytes":  strconv.Itoa(config.MaxMessageBytes),
		"maxPending":       strconv.Itoa(config.MaxPending),
		"cancelGraceMs":    strconv.Itoa(config.CancelGraceMs),
		"killGraceMs":      strconv.Itoa(config.KillGraceMs),
		"connectTimeoutMs": strconv.Itoa(config.ConnectTimeoutMs),
	}
}
