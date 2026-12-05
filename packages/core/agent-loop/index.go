// Port of DSH packages/core/agent-loop/src/index.ts.
//
// Concrete agent-loop plugin: creates scoped ReactLoopAgents, publishes them
// through the agent/session registries, and owns their ordered teardown.

package agentloop

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ServiceName is the DSH service name (`ctx.agentLoop`).
const ServiceName = "agentLoop"

// Key is the `agentLoop` service key.
var Key = cordis.NewServiceKey[*AgentLoop](ServiceName)

// EventConfigStartFailed (emit) is DSH `agent-loop/config-start-failed`: a
// declarative agent entry failed before it could publish a live agent.
// Consumers that buffer work for the configured identity use this transient
// signal to reject that work instead of waiting forever. Normal factory
// teardown suppresses failures from the cancelled startup attempt. Args:
// [ConfigStartFailedPayload].
const EventConfigStartFailed = "agent-loop/config-start-failed"

// ConfigStartFailedPayload is the `agent-loop/config-start-failed` payload.
type ConfigStartFailedPayload struct {
	// SessionID is the exact shared agent/session identity that failed startup.
	SessionID session.SessionID
	// Error is the persistence, setup, or publication failure.
	Error error
}

// LauncherAgentIdentity is one launcher-selected session identity for a
// configured agent. Resume distinguishes rehydrating existing persisted
// history from creating the session fresh under that exact id, which the two
// config keys express as `resumeSessionId` and `sessionId`.
type LauncherAgentIdentity struct {
	// ID is the exact session id to create fresh or resume.
	ID session.SessionID
	// Resume resumes existing persisted history instead of creating the
	// session fresh.
	Resume bool
}

// ConfiguredAgentIdentities are launcher-selected identities keyed by the
// configured agent's `id`.
type ConfiguredAgentIdentities map[string]LauncherAgentIdentity

// ConfiguredAgentIdentitiesKey is the context key a launcher sets before any
// Loader entry mounts (DSH CONFIGURED_AGENT_IDENTITIES_KEY,
// `ctx.provide('configuredAgentIdentities', identities)`) to fix configured
// agents' session identities without a config key, so an overlay
// repointing the row's model route cannot drop them.
var ConfiguredAgentIdentitiesKey = cordis.NewServiceKey[ConfiguredAgentIdentities]("configuredAgentIdentities")

// ConfiguredAgent is one agent created or resumed at plugin startup; a
// resumed agent records its configured route as the Session's model
// selection.
type ConfiguredAgent struct {
	// ID is the stable config label used in logs and as the fresh combined-id
	// prefix.
	ID string `json:"id"`
	// SessionID is an optional stable identity; remounts resume its
	// materialized history, while first use creates it fresh.
	SessionID       session.SessionID     `json:"sessionId,omitempty"`
	Provider        string                `json:"provider,omitempty"`
	Model           string                `json:"model,omitempty"`
	ReasoningEffort llm.ReasoningEffortID `json:"reasoningEffort,omitempty"`
	MaxTokens       *int                  `json:"maxTokens,omitempty"`
	// Cwd is the optional workspace for a fresh session.
	Cwd string `json:"cwd,omitempty"`
	// ResumeSessionID is a persisted session to resume instead of creating a
	// fresh session.
	ResumeSessionID session.SessionID `json:"resumeSessionId,omitempty"`
}

func (c ConfiguredAgent) options() *agent.AgentOptions {
	options := &agent.AgentOptions{Provider: c.Provider, Model: c.Model, ReasoningEffort: c.ReasoningEffort}
	if c.MaxTokens != nil {
		maxTokens := *c.MaxTokens
		options.MaxTokens = &maxTokens
	}
	return options
}

// Config is the agent-loop plugin configuration.
type Config struct {
	// MaxParallelToolCalls is the maximum of parallel-safe calls in flight per
	// agent step (volatile). 1 is serial; omission defaults to
	// DefaultMaxParallelToolCalls.
	MaxParallelToolCalls *cosmokit.Volatile `json:"maxParallelToolCalls"`
	// Agents are created or resumed at plugin startup.
	Agents []ConfiguredAgent `json:"agents"`
}

// ConfigSchema is the DSH `AgentLoop.Config` runtime schema for declarative
// agents.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxParallelToolCalls", schemastery.Number().Step(1).Min(1).Default(float64(DefaultMaxParallelToolCalls)).Volatile()),
	schemastery.Field("agents", schemastery.Array(schemastery.Object(
		schemastery.Field("id", schemastery.String().Required()),
		schemastery.Field("sessionId", schemastery.String().Min(1)),
		schemastery.Field("provider", schemastery.String()),
		schemastery.Field("model", schemastery.String()),
		schemastery.Field("reasoningEffort", schemastery.String().Min(1)),
		schemastery.Field("maxTokens", schemastery.Number().Step(1).Min(1).Max(maxSafeInteger)),
		schemastery.Field("cwd", schemastery.String()),
		schemastery.Field("resumeSessionId", schemastery.String()),
	)).Default([]any{})),
)

const maxSafeInteger = 1<<53 - 1

// applyLauncherIdentities applies launcher-owned identities over the
// configured agents, replacing both identity keys for every entry the
// launcher named so a config-supplied identity can never survive alongside a
// launcher-supplied one.
func applyLauncherIdentities(agents []ConfiguredAgent, identities ConfiguredAgentIdentities) []ConfiguredAgent {
	if identities == nil {
		return agents
	}
	out := make([]ConfiguredAgent, len(agents))
	for i, entry := range agents {
		identity, ok := identities[entry.ID]
		if ok {
			entry.SessionID, entry.ResumeSessionID = "", ""
			if identity.Resume {
				entry.ResumeSessionID = identity.ID
			} else {
				entry.SessionID = identity.ID
			}
		}
		out[i] = entry
	}
	return out
}

// validateConfiguredAgents rejects self-contained identity conflicts before
// any configured agent starts.
func validateConfiguredAgents(agents []ConfiguredAgent) error {
	exact := map[session.SessionID]string{}
	for _, entry := range agents {
		hasResumeID := entry.ResumeSessionID != ""
		if entry.SessionID != "" && hasResumeID {
			return fmt.Errorf(`agent "%s": sessionId and resumeSessionId are mutually exclusive`, entry.ID)
		}
		identity := entry.SessionID
		if hasResumeID {
			identity = entry.ResumeSessionID
		}
		if identity == "" {
			continue
		}
		if first, ok := exact[identity]; ok {
			return fmt.Errorf(`agents "%s" and "%s" use duplicate exact session identity "%s"`, first, entry.ID, identity)
		}
		exact[identity] = entry.ID
	}
	return nil
}

// assertAgentOptions rejects an output-token cap that cannot be represented
// exactly on the request wire.
func assertAgentOptions(options *agent.AgentOptions) error {
	if options != nil && options.MaxTokens != nil && (*options.MaxTokens <= 0 || *options.MaxTokens > maxSafeInteger) {
		return errors.New("agent maxTokens must be a positive safe integer")
	}
	return nil
}

// collectFailures returns one collected failure as itself, or several as one
// AggregateError.
func collectFailures(failures []error, message string) error {
	switch len(failures) {
	case 0:
		return nil
	case 1:
		return failures[0]
	}
	return &AggregateError{Message: message, Errors: failures}
}

// disposalQuiescenceTimeout bounds the wait for a cancelled driver to finish so
// a teardown invoked from that same driver cannot deadlock. A disposed-cancel
// aborts the model stream and every tool signal, so an honest shutdown settles
// well inside this; expiry is reported, not swallowed.
var disposalQuiescenceTimeout = 2 * time.Minute

// isInactive reports whether fiber is on its way down.
func isInactive(fiber *cordis.Fiber) bool {
	if fiber == nil {
		return true
	}
	switch fiber.State() {
	case cordis.Unloading, cordis.Disposed, cordis.Failed:
		return true
	}
	return false
}

// factoryOwnership is factory-level ownership: live agent teardowns plus
// config startup work.
type factoryOwnership struct {
	fiber    *cordis.Fiber
	signal   context.Context
	teardown context.CancelCauseFunc

	mu        sync.Mutex
	accepting bool
	live      map[*func() error]struct{}
	// startup counts joined startup work under mu, so a join that races
	// teardown either lands before the idle wait or is refused: a plain
	// WaitGroup would race Add against Wait and let a create in flight be
	// released underneath.
	startup int
	settled *sync.Cond
}

func newFactoryOwnership(fiber *cordis.Fiber) *factoryOwnership {
	signal, cancel := context.WithCancelCause(context.Background())
	o := &factoryOwnership{fiber: fiber, signal: signal, teardown: cancel, accepting: true, live: map[*func() error]struct{}{}}
	o.settled = sync.NewCond(&o.mu)
	return o
}

func (o *factoryOwnership) isActive() bool {
	o.mu.Lock()
	accepting := o.accepting
	o.mu.Unlock()
	return accepting && !isInactive(o.fiber)
}

// track tracks one live agent's shared teardown until it has run.
func (o *factoryOwnership) track(dispose func() error) func() {
	key := &dispose
	o.mu.Lock()
	o.live[key] = struct{}{}
	o.mu.Unlock()
	return func() {
		o.mu.Lock()
		delete(o.live, key)
		o.mu.Unlock()
	}
}

// trackStartup joins config startup work and public create/resume
// continuations; factory dispose awaits their settlement. false means teardown
// already began and the work must not start.
func (o *factoryOwnership) trackStartup() (func(), bool) {
	o.mu.Lock()
	if !o.accepting {
		o.mu.Unlock()
		return nil, false
	}
	o.startup++
	o.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			o.mu.Lock()
			o.startup--
			if o.startup == 0 {
				o.settled.Broadcast()
			}
			o.mu.Unlock()
		})
	}, true
}

// waitStartup blocks until no joined startup work remains.
func (o *factoryOwnership) waitStartup() {
	o.mu.Lock()
	for o.startup > 0 {
		o.settled.Wait()
	}
	o.mu.Unlock()
}

func (o *factoryOwnership) dispose() error {
	o.mu.Lock()
	o.accepting = false
	live := make([]func() error, 0, len(o.live))
	for dispose := range o.live {
		live = append(live, *dispose)
	}
	o.mu.Unlock()
	o.teardown(errors.New("agent loop is not active"))
	var wg sync.WaitGroup
	failures := make([]error, len(live))
	for i, dispose := range live {
		wg.Add(1)
		go func() {
			defer wg.Done()
			failures[i] = dispose()
		}()
	}
	wg.Wait()
	o.waitStartup()
	var collected []error
	for _, err := range failures {
		if err != nil {
			collected = append(collected, err)
		}
	}
	return collectFailures(collected, "agent loop disposal failed")
}

// abortError is the error a creation aborted through signal reports.
func abortError(signal context.Context, id session.SessionID) error {
	if cause := context.Cause(signal); cause != nil {
		return cause
	}
	return fmt.Errorf(`agent "%s" creation aborted`, id)
}

// raceAbort awaits operation, or fails with the signal's reason as soon as
// it aborts; a value that arrives after cancellation is handed to
// releaseAbandoned (may be nil).
func raceAbort[T any](signal context.Context, id session.SessionID, operation func() (T, error), releaseAbandoned func(T)) (T, error) {
	var zero T
	if signal.Err() != nil {
		return zero, abortError(signal, id)
	}
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		defer func() {
			if p := recover(); p != nil {
				r.err = fmt.Errorf("%v", p)
			}
			done <- r
		}()
		r.value, r.err = operation()
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-signal.Done():
		if releaseAbandoned != nil {
			go func() {
				if r := <-done; r.err == nil {
					releaseAbandoned(r.value)
				}
			}()
		}
		return zero, abortError(signal, id)
	}
}

// storedSession is one session's owned write handle plus the count of events
// already stored through it.
type storedSession struct {
	handle      sessionpersistence.SessionHandle
	storedCount int
}

// initializationOptions are the acquired Session resources and composition
// inputs for one Agent initialization.
type initializationOptions struct {
	session      *session.Session
	agentOptions *agent.AgentOptions
	source       agent.SessionStartSource
	stored       *storedSession
	setup        agent.AgentSetup
	signal       context.Context
}

// AgentLoop is the concrete agent factory and driver service (`agentLoop`).
type AgentLoop struct {
	ctx cordis.Context
	// Config is the validated configuration owned by the agent-loop service.
	Config    Config
	ownership *factoryOwnership
	services  loopServices

	modelProjection *sessionprojection.ProjectionHandle[*agent.ModelSelectionProjectionState]
	inboxProjection *sessionprojection.ProjectionHandle[*InboxProjectionState]
}

var _ agent.AgentFactory = (*AgentLoop)(nil)

// Plugin is the Loader row `@deepseek-ai/dsh-agent-loop`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string {
	return []string{agent.ServiceName, session.ServiceName, llm.ServiceName, tools.ServiceName, systemprompt.ServiceName, sessionprojection.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate constructs the service (validating the configured agents),
// registers its projections, sets the registry factory and prompt
// variables, provides `agentLoop`, and starts the configured agents.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	// DSH resolves the plugin config against ConfigSchema before Activate; Go
	// decodes the struct directly, so the volatile numeric field is validated
	// here (1 is serial; 0 or a fractional step is rejected at load).
	if raw, ok := sf.Members(value); ok {
		// Explicit identity keys must be non-empty (DSH's Config schema Min(1));
		// Decode alone would treat "" as absent.
		if entries, ok := raw["agents"].([]any); ok {
			for _, entry := range entries {
				fields, ok := entry.(map[string]any)
				if !ok {
					continue
				}
				for _, key := range []string{"sessionId", "resumeSessionId"} {
					value, present := fields[key]
					if !present {
						continue
					}
					text, isString := value.(string)
					if !isString || text == "" {
						return fmt.Errorf("%s: expected string length >= 1", key)
					}
				}
			}
		}
		if field, present := raw["maxParallelToolCalls"]; present {
			candidate := field
			if volatile, ok := field.(*cosmokit.Volatile); ok && volatile != nil {
				candidate = volatile.Get()
			}
			number, isNumber := cosmokit.ToNumber(candidate)
			if !isNumber || number < 1 || number != math.Trunc(number) {
				return fmt.Errorf("maxParallelToolCalls must be a positive integer, got %v", candidate)
			}
		}
	}
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	identities, _ := cordis.Get(ctx, ConfiguredAgentIdentitiesKey)
	config.Agents = applyLauncherIdentities(config.Agents, identities)
	if err := validateConfiguredAgents(config.Agents); err != nil {
		return err
	}
	l := &AgentLoop{ctx: ctx, Config: config, ownership: newFactoryOwnership(ctx.Fiber())}
	var err error
	if l.services.agents, err = cordis.Require(ctx, agent.Key); err != nil {
		return err
	}
	if l.services.sessions, err = cordis.Require(ctx, session.Key); err != nil {
		return err
	}
	if l.services.llm, err = cordis.Require(ctx, llm.Key); err != nil {
		return err
	}
	if l.services.tools, err = cordis.Require(ctx, tools.Key); err != nil {
		return err
	}
	if l.services.prompt, err = cordis.Require(ctx, systemprompt.Key); err != nil {
		return err
	}
	l.services.maxParallelToolCalls = l.maxParallelToolCalls
	// Agent projections remain readable until teardown finishes.
	ownership := l.ownership
	if _, err := ctx.EffectAsyncLabeled("agentLoop.transactions()", func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(context.Context) error { return ownership.dispose() }}
	}); err != nil {
		return err
	}
	if l.modelProjection, err = sessionprojection.Register(ctx, agent.ModelSelectionProjectionDefinition()); err != nil {
		return err
	}
	if l.inboxProjection, err = sessionprojection.Register(ctx, InboxProjectionDefinition()); err != nil {
		return err
	}
	// ownFiberID identifies this loop's fiber inside the root-wide status bus.
	ownFiberID := ctx.FiberID()
	stopFactory, err := l.services.agents.SetFactory(ctx, l)
	if err != nil {
		return err
	}
	// DSH releases the factory slot as teardown starts, so an overlapping
	// AgentLoop remount installs its own factory and waits for this loop's
	// draining identities instead of failing with "an agent factory is already
	// registered". The kernel drains a fiber's dependents (live agents) before
	// its own effects, so the `agents.setFactory()` effect alone would release
	// the slot only after the drain; the status hook releases it at the state
	// change that begins teardown.
	if _, err := ctx.OnInternalStatus(func(fiber *cordis.Fiber, old cordis.FiberState) {
		if fiber.ID() == ownFiberID && old == cordis.Active {
			stopFactory()
		}
	}); err != nil {
		stopFactory()
		return err
	}
	if err := l.registerPromptVariables(); err != nil {
		return err
	}
	service, err := ctx.Provide(Key, l)
	if err != nil {
		return err
	}
	// The service slot is released with the factory at the start of teardown
	// for the same reason: an overlapping reload publishes its own `agentLoop`
	// while this one drains (DSH replaces the service object on reload).
	if _, err := ctx.OnInternalStatus(func(fiber *cordis.Fiber, old cordis.FiberState) {
		if fiber.ID() == ownFiberID && old == cordis.Active {
			service.Dispose()
		}
	}); err != nil {
		service.Dispose()
		return err
	}
	return l.startConfigured()
}

// registerPromptVariables registers the `provider`/`model` system-prompt
// variables. A global registration is owned by the registering fiber, so an
// overlapping reload finds both names still owned by the draining loop; the
// new loop then takes each one over at the next prompt change, which is when
// the old fiber's effects are gone (DSH's per-fiber shadowing has the same
// net effect: the newest loop answers the variable).
func (l *AgentLoop) registerPromptVariables() error {
	providers := []struct {
		name     string
		provider systemprompt.VariableProvider
	}{
		{"provider", func(actx *systemprompt.AssembleContext) (string, bool) {
			return routeVariable(actx, func(s agent.ModelSelection) string { return s.Provider }, func(o *agent.AgentOptions) string { return o.Provider })
		}},
		{"model", func(actx *systemprompt.AssembleContext) (string, bool) {
			return routeVariable(actx, func(s agent.ModelSelection) string { return s.Model }, func(o *agent.AgentOptions) string { return o.Model })
		}},
	}
	for _, entry := range providers {
		if _, err := l.services.prompt.Variable(l.ctx, entry.name, entry.provider); err != nil {
			if !strings.Contains(err.Error(), "already registered") {
				return err
			}
			l.takeOverPromptVariable(entry.name, entry.provider)
		}
	}
	return nil
}

// takeOverPromptVariable retries one global variable registration until the
// draining owner releases the name (its fiber's effect is disposed as the
// teardown completes). Registering from the prompt-change listener would
// re-enter the layer notification that fired it, so the retry runs on its own
// goroutine and stops with this loop.
func (l *AgentLoop) takeOverPromptVariable(name string, provider systemprompt.VariableProvider) {
	go func() {
		ticker := time.NewTicker(2 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-l.ownership.signal.Done():
				return
			case <-ticker.C:
				if _, err := l.services.prompt.Variable(l.ctx, name, provider); err == nil {
					return
				}
			}
		}
	}()
}

// routeVariable resolves `provider`/`model`: the step selection, else the
// agent's options.
func routeVariable(actx *systemprompt.AssembleContext, fromSelection func(agent.ModelSelection) string, fromOptions func(*agent.AgentOptions) string) (string, bool) {
	if selection, ok := agent.AssemblyModelSelection(actx); ok {
		return fromSelection(selection), true
	}
	if a, ok := agent.AssemblyAgent(actx); ok {
		if value := fromOptions(a.Options()); value != "" {
			return value, true
		}
	}
	return "", false
}

func (l *AgentLoop) maxParallelToolCalls() int {
	if l.Config.MaxParallelToolCalls != nil {
		if value, ok := l.Config.MaxParallelToolCalls.Get().(float64); ok && value >= 1 {
			return int(value)
		}
	}
	return DefaultMaxParallelToolCalls
}

func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// persistence reads the optional `sessionPersistence` service.
func (l *AgentLoop) persistence() (sessionpersistence.SessionPersistence, bool) {
	persistence, ok := cordis.Get(l.ctx, sessionpersistence.Key)
	return persistence, ok && persistence != nil
}

// startConfigured starts the configured agents as tracked startup work.
func (l *AgentLoop) startConfigured() error {
	for _, entry := range l.Config.Agents {
		options := entry.options()
		var meta *session.SessionHeaderMeta
		if entry.Cwd != "" {
			meta = &session.SessionHeaderMeta{Cwd: entry.Cwd}
		}
		if entry.ResumeSessionID == "" {
			configuredID := entry.SessionID
			if configuredID == "" {
				configuredID = session.SessionID(entry.ID + "-session-" + randomUUID())
			}
			persistence, hasPersistence := l.persistence()
			done, ok := l.ownership.trackStartup()
			if !ok {
				return errors.New("agent loop is not active")
			}
			go func() {
				defer done()
				// DSH init's create continues after activation settles.
				if err := l.awaitActivation(); err != nil {
					return
				}
				var err error
				if entry.SessionID == "" || !hasPersistence {
					_, err = l.Create(configuredID, options, meta)
				} else {
					err = l.restoreOrCreateConfigured(persistence, configuredID, options, meta)
				}
				if err != nil {
					l.reportConfiguredStartupFailure(entry.ID, "restore", configuredID, err)
				}
			}()
			continue
		}
		resumeID := entry.ResumeSessionID
		if _, err := l.ctx.Inject([]string{sessionpersistence.ServiceName}, func(child cordis.Context) error {
			persistence, ok := cordis.Get(child, sessionpersistence.Key)
			if !ok {
				return nil
			}
			done, ok := l.ownership.trackStartup()
			if !ok {
				return errors.New("agent loop is not active")
			}
			go func() {
				defer done()
				if err := l.awaitActivation(); err != nil {
					return
				}
				_, err := l.resumeWith(l.ctx, persistence, agent.ResumeAgentOptions{
					ResumeSessionID: resumeID, AgentOptions: options,
					Setup: func(_ cordis.Context, a agent.Agent) (agent.AgentSetupCommit, error) {
						return nil, l.applyConfiguredRoute(a, options)
					},
				})
				if err != nil {
					l.reportConfiguredStartupFailure(entry.ID, "resume", resumeID, err)
				}
			}()
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// awaitActivation waits until the loop fiber's activation settles (DSH:
// configured startup continues after `Service.init` returns).
func (l *AgentLoop) awaitActivation() error {
	if fiber := l.ctx.Fiber(); fiber != nil {
		return fiber.AwaitSettledContext(l.ownership.signal)
	}
	return nil
}

// applyConfiguredRoute records a configured route as the Session's model
// selection, keeping a recorded effort for the same route.
func (l *AgentLoop) applyConfiguredRoute(a agent.Agent, options *agent.AgentOptions) error {
	if options.Provider == "" || options.Model == "" {
		return nil
	}
	previous := a.Model().Current()
	selection := agent.ModelSelection{Provider: options.Provider, Model: options.Model, ReasoningEffort: options.ReasoningEffort}
	if selection.ReasoningEffort == "" && previous != nil && previous.Provider == selection.Provider &&
		previous.Model == selection.Model && previous.ReasoningEffort != "" {
		selection.ReasoningEffort = previous.ReasoningEffort
	}
	return a.Model().Select(selection)
}

// reportConfiguredStartupFailure reports a contained declarative-start
// failure to identity-bound consumers.
func (l *AgentLoop) reportConfiguredStartupFailure(configID, action string, sessionID session.SessionID, err error) {
	if !l.ownership.isActive() {
		return
	}
	l.ctx.Logger().Warn(fmt.Sprintf(`agent "%s": config-driven %s of "%s" failed: %s`, configID, action, sessionID, llm.ErrorChain(err)), nil)
	func() {
		defer func() {
			if r := recover(); r != nil {
				l.ctx.Logger().Warn(fmt.Sprintf(`agent "%s": config-start-failed listener threw: %v`, configID, r), nil)
			}
		}()
		l.ctx.Emit(EventConfigStartFailed, ConfigStartFailedPayload{SessionID: sessionID, Error: err})
	}()
}

// restoreOrCreateConfigured restores a materialized exact config identity on
// remount, or creates it on first use.
func (l *AgentLoop) restoreOrCreateConfigured(persistence sessionpersistence.SessionPersistence, id session.SessionID, options *agent.AgentOptions, meta *session.SessionHeaderMeta) error {
	l.waitForDrainingConfiguredIdentity(id)
	if !l.ownership.isActive() {
		return nil
	}
	_, err := l.resumeWith(l.ctx, persistence, agent.ResumeAgentOptions{
		ResumeSessionID: id, AgentOptions: options,
		Setup: func(_ cordis.Context, a agent.Agent) (agent.AgentSetupCommit, error) {
			return nil, l.applyConfiguredRoute(a, options)
		},
	})
	if err == nil {
		return nil
	}
	if !l.ownership.isActive() {
		return nil
	}
	// Only a genuinely absent stored session falls back to first creation;
	// corruption, ownership conflicts, and backend failures stay loud.
	var notFound *sessionpersistence.SessionPersistenceNotFoundError
	if !errors.As(err, &notFound) {
		return err
	}
	_, err = l.Create(id, options, meta)
	return err
}

// waitForDrainingConfiguredIdentity waits for a draining same-id lifecycle
// to finish registry teardown.
func (l *AgentLoop) waitForDrainingConfiguredIdentity(id session.SessionID) {
	occupied := func() bool {
		_, agentLive := l.services.agents.Get(id)
		_, sessionLive := l.services.sessions.Get(id)
		return agentLive || sessionLive
	}
	// Only an id still occupying a registry needs waiting for; a live healthy
	// occupant is a collision the create/resume below will surface itself.
	if !occupied() {
		return
	}
	released := make(chan struct{})
	var once sync.Once
	check := func() {
		if !occupied() {
			once.Do(func() { close(released) })
		}
	}
	agentListener, _ := agent.OnDisposed(l.ctx, func(agent.DisposedPayload) error { check(); return nil })
	sessionListener, _ := session.OnDisposed(l.ctx, func(*session.Session) { check() })
	defer func() {
		if agentListener != nil {
			agentListener.Dispose()
		}
		if sessionListener != nil {
			sessionListener.Dispose()
		}
	}()
	check()
	select {
	case <-released:
	case <-l.ownership.signal.Done():
	}
}

// initializeAgent owns initialization and teardown from an acquired Session
// to a published Agent. It registers factory teardown and caller
// cancellation before constructing the scope. Failed initialization drains
// cleanup while retaining stored events and inbox input.
func (l *AgentLoop) initializeAgent(owner cordis.Context, options initializationOptions) (*agent.AgentHandle, error) {
	s := options.session
	id := s.ID()
	stored := options.stored
	callerSignal := options.signal

	// The caller's signal governs creation. Owner disposal and factory
	// shutdown can end the Agent's lifetime both during and after creation.
	lifetime, abort := context.WithCancelCause(context.Background())
	stopCaller := func() bool { return false }
	if callerSignal != nil {
		stopCaller = context.AfterFunc(callerSignal, func() { abort(abortError(callerSignal, id)) })
	}
	stopFactory := context.AfterFunc(l.ownership.signal, func() { abort(context.Cause(l.ownership.signal)) })

	var (
		mu            sync.Mutex
		machine       *ReactLoopAgent
		detachSession func()
		detachAgent   func()
		publication   chan struct{}
		ready         bool
		untrack       func()
		unfollowOwner *cordis.AsyncDisposer
		unfollowScope *cordis.AsyncDisposer
		teardownOnce  sync.Once
		teardownErr   error
	)
	// Reverse teardown, memoized so every racing owner awaits one quiescence:
	// stop the machine, unwind the scope, drain and close the session's write
	// path, leave the registries, release bookkeeping.
	teardown := func() error {
		teardownOnce.Do(func() {
			if l.ownership.isActive() {
				abort(fmt.Errorf(`agent "%s" lifecycle disposed`, id))
			} else {
				abort(errors.New("agent loop is not active"))
			}
			stopCaller()
			stopFactory()
			// Teardown failures are collected, never swallowed: registry, scope,
			// and ownership cleanup always run to quiescence.
			var failures []error
			mu.Lock()
			pending, created, isReady := publication, machine, ready
			mu.Unlock()
			// Creation listeners retain the session and scope through their awaits.
			// Both teardown waits are bounded for the same reason as the
			// quiescence wait below: a Go teardown can run on the goroutine it
			// would be waiting for.
			if pending != nil {
				published := make(chan struct{})
				go func() {
					<-pending
					close(published)
				}()
				select {
				case <-published:
				case <-time.After(disposalQuiescenceTimeout):
					failures = append(failures, fmt.Errorf(`agent "%s" disposal did not observe its creation settle`, id))
				}
			}
			if created != nil {
				// Disposal IS a disposed-cause cancel followed by quiescence.
				if err := created.Cancel(session.AgentCancelCause{Kind: "disposed"}, &agent.CancelOptions{KeepInbox: !isReady}); err != nil {
					failures = append(failures, err)
				}
				// A failed queue write must not release resources underneath work.
				// DSH awaits quiescence from an async job, so its driver always
				// gets to finish; a Go teardown can run ON the driver goroutine
				// (a listener disposing its own agent), where an unbounded wait
				// would deadlock. The wait is therefore bounded, and a wait that
				// expires is a collected teardown failure, never a silent release.
				wait, cancelWait := context.WithTimeout(context.Background(), disposalQuiescenceTimeout)
				waitErr := created.WhenIdle(wait)
				cancelWait()
				if waitErr != nil {
					failures = append(failures, fmt.Errorf(`agent "%s" disposal did not reach quiescence: %w`, id, waitErr))
				}
				if err := created.scope.Dispose(); err != nil {
					failures = append(failures, err)
				}
			}
			// Close drains events already routed into the handle.
			if stored != nil {
				if err := stored.handle.Close(); err != nil {
					failures = append(failures, err)
				}
			}
			mu.Lock()
			agentDetach, sessionDetach := detachAgent, detachSession
			mu.Unlock()
			if agentDetach != nil {
				agentDetach()
			}
			if sessionDetach != nil {
				sessionDetach()
			}
			untrack()
			teardownErr = collectFailures(failures, fmt.Sprintf(`agent "%s" disposal failed`, id))
		})
		return teardownErr
	}
	dispose := func() error {
		err := teardown()
		mu.Lock()
		ownerDisposer, scopeDisposer := unfollowOwner, unfollowScope
		mu.Unlock()
		if ownerDisposer != nil {
			_ = ownerDisposer.DisposeAsync(context.Background())
		}
		if scopeDisposer != nil {
			_ = scopeDisposer.DisposeAsync(context.Background())
		}
		return err
	}
	untrack = l.ownership.track(dispose)

	fail := func(err error) (*agent.AgentHandle, error) {
		untrack()
		stopCaller()
		stopFactory()
		abort(err)
		if machine != nil {
			_ = machine.scope.Dispose()
		}
		if stored != nil {
			// Initialization failure remains primary when releasing the handle fails.
			_ = stored.handle.Close()
		}
		return nil, err
	}
	if err := assertAgentOptions(options.agentOptions); err != nil {
		return fail(err)
	}
	if fiber := owner.Fiber(); fiber != nil {
		if err := fiber.AssertActive(); err != nil {
			return fail(err)
		}
	}
	if !l.ownership.isActive() {
		return fail(errors.New("agent loop is not active"))
	}
	if callerSignal != nil && callerSignal.Err() != nil {
		return fail(abortError(callerSignal, id))
	}
	lastTurn := l.services.agents.TurnBoundaryOf(s).LastTurn
	created, err := newReactLoopAgent(l.services, l.ctx, id, options.agentOptions, s, LoopProjections{
		ModelSelection: l.modelProjection.ReaderFor(s),
		Inbox:          l.inboxProjection.ReaderFor(s),
	}, lastTurn, lifetime)
	if err != nil {
		return fail(err)
	}
	mu.Lock()
	machine = created
	mu.Unlock()
	ownerDisposer, err := owner.EffectAsyncLabeled(fmt.Sprintf("agentLoop.lifecycle(%s)", id), func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(context.Context) error {
			abort(fmt.Errorf(`agent "%s" setup aborted: owner disposed during setup`, id))
			err := teardown()
			mu.Lock()
			scopeDisposer := unfollowScope
			mu.Unlock()
			if scopeDisposer != nil {
				_ = scopeDisposer.DisposeAsync(context.Background())
			}
			return err
		}}
	})
	if err != nil {
		return fail(err)
	}
	mu.Lock()
	unfollowOwner = ownerDisposer
	mu.Unlock()
	// Adopt the scope on the loop fiber so it cannot unload before teardown.
	if !isInactive(l.ctx.Fiber()) {
		scopeDisposer, err := l.ctx.EffectAsyncLabeled(fmt.Sprintf("agentLoop.scope(%s)", id), func() cordis.AsyncEffect {
			return cordis.AsyncEffect{func(context.Context) error { return teardown() }}
		})
		if err == nil {
			mu.Lock()
			unfollowScope = scopeDisposer
			mu.Unlock()
		}
	}

	assertLive := func() error {
		if lifetime.Err() != nil {
			return context.Cause(lifetime)
		}
		return nil
	}
	fails := func(err error) (*agent.AgentHandle, error) {
		// Initialization failure remains primary after cleanup reaches quiescence.
		_ = dispose()
		return nil, err
	}
	if err := assertLive(); err != nil {
		return fails(err)
	}
	handle := &agent.AgentHandle{Agent: created, Dispose: dispose}
	_, err = created.RunMaintenance(func(context.Context) (any, error) {
		pending := make(chan struct{})
		mu.Lock()
		publication = pending
		mu.Unlock()
		defer func() {
			mu.Lock()
			publication = nil
			mu.Unlock()
			close(pending)
		}()
		err := func() error {
			if err := assertLive(); err != nil {
				return err
			}
			if err := l.appendUnstoredSuffix(stored, s); err != nil {
				return err
			}
			if err := assertLive(); err != nil {
				return err
			}
			detach, err := l.services.sessions.EnterFrom(created.ctx, s)
			if err != nil {
				return err
			}
			mu.Lock()
			detachSession = detach
			mu.Unlock()
			if err := l.services.sessions.Announce(s); err != nil {
				return err
			}
			if err := assertLive(); err != nil {
				return err
			}
			// Writes are open after announce; a fresh Session holds no
			// interrupted claim.
			if err := created.inbox.RestoreInterrupted(); err != nil {
				return err
			}
			if err := assertLive(); err != nil {
				return err
			}
			commit, err := raceAbort(lifetime, id, func() (agent.AgentSetupCommit, error) {
				if options.setup == nil {
					return nil, nil
				}
				return options.setup(created.ctx, created)
			}, nil)
			if err != nil {
				return err
			}
			if err := assertLive(); err != nil {
				return err
			}
			if commit != nil {
				if err := commit.Commit(); err != nil {
					return err
				}
			}
			if err := assertLive(); err != nil {
				return err
			}
			// The mounted backend routes announced live events into the active
			// write handle by session id; the loop only owns the handle itself.
			detachEntry, err := l.services.agents.Enter(created)
			if err != nil {
				return err
			}
			mu.Lock()
			detachAgent = detachEntry
			mu.Unlock()
			if err := l.services.agents.Announce(lifetime, created, options.source); err != nil {
				return err
			}
			if err := assertLive(); err != nil {
				return err
			}
			mu.Lock()
			ready = true
			mu.Unlock()
			stopCaller()
			return nil
		}()
		if err != nil {
			// Failed initialization must not release queued input into a new turn.
			_ = created.Cancel(session.AgentCancelCause{Kind: "disposed"}, &agent.CancelOptions{KeepInbox: true})
		}
		return nil, err
	})
	if err != nil {
		return fails(err)
	}
	return handle, nil
}

// Create creates an agent and session under one caller-supplied identity,
// owned by the loop service. When a persistence backend is mounted, the
// session's durable identity and any seed are stored before publication.
func (l *AgentLoop) Create(id session.SessionID, options *agent.AgentOptions, meta *session.SessionHeaderMeta) (agent.Agent, error) {
	s, err := l.services.sessions.Prepare(id, &session.CreateSessionOptions{Meta: meta})
	if err != nil {
		return nil, err
	}
	stored, err := l.createStoredSession(s, nil, nil)
	if err != nil {
		return nil, err
	}
	if options == nil {
		options = &agent.AgentOptions{}
	}
	handle, err := l.initializeAgent(l.ctx, initializationOptions{session: s, stored: stored, agentOptions: options, source: agent.SourceStartup})
	if err != nil {
		return nil, err
	}
	return handle.Agent, nil
}

// createStoredSession takes a fresh session's write ownership when
// persistence is mounted. The constructor seed is stored before Session
// store entry. It returns nil without a backend.
func (l *AgentLoop) createStoredSession(s *session.Session, signal context.Context, parentSource *agent.ParentSource) (*storedSession, error) {
	persistence, ok := l.persistence()
	if !ok {
		return nil, nil
	}
	if signal == nil {
		signal = context.Background()
	}
	inherited := s.InheritedEventCount()
	createOptions := &sessionpersistence.SessionPersistenceCreateOptions{InheritedEventCount: &inherited}
	storedCount := 0
	if parentSource != nil {
		events := s.SnapshotEvents(0, -1)
		createOptions.ParentSource = &sessionpersistence.ParentSource{SessionID: parentSource.SessionID, EndSeq: parentSource.EndSeq, Events: events}
		storedCount = len(events)
	}
	handle, err := persistence.Create(signal, s.Header(), createOptions)
	if err != nil {
		return nil, err
	}
	return &storedSession{handle: handle, storedCount: storedCount}, nil
}

// appendUnstoredSuffix durably stores the session events appended since the
// last stored cursor.
func (l *AgentLoop) appendUnstoredSuffix(stored *storedSession, s *session.Session) error {
	if stored == nil {
		return nil
	}
	suffix := s.SnapshotEvents(session.SessionLogOffset(stored.storedCount), -1)
	if len(suffix) > 0 {
		if err := stored.handle.Append(context.Background(), suffix); err != nil {
			return err
		}
	}
	stored.storedCount += len(suffix)
	return nil
}

func createSessionMeta(meta *agent.CreateAgentMeta) *session.SessionHeaderMeta {
	if meta == nil {
		return nil
	}
	return &session.SessionHeaderMeta{
		Cwd: meta.Cwd, ParentSession: meta.ParentSession, IsSeeded: meta.IsSeeded, Origin: meta.Origin,
		DelegationDepth: meta.DelegationDepth, AgentPreset: meta.AgentPreset,
	}
}

// CreateAgent implements agent.AgentFactory: create an owned agent on a
// caller-supplied session id.
func (l *AgentLoop) CreateAgent(owner cordis.Context, options agent.CreateAgentOptions) (*agent.AgentHandle, error) {
	done, ok := l.ownership.trackStartup()
	if !ok {
		return nil, errors.New("agent loop is not active")
	}
	defer done()
	s, err := l.services.sessions.Prepare(options.SessionID, &session.CreateSessionOptions{
		Seed: options.Seed, Meta: createSessionMeta(options.Meta), InheritedEventCount: options.InheritedEventCount,
	})
	if err != nil {
		return nil, err
	}
	var stored *storedSession
	if options.Signal == nil {
		stored, err = l.createStoredSession(s, nil, options.ParentSource)
	} else {
		// raceAbort closes a handle that finishes creating after cancellation.
		stored, err = raceAbort(options.Signal, options.SessionID, func() (*storedSession, error) {
			return l.createStoredSession(s, options.Signal, options.ParentSource)
		}, func(abandoned *storedSession) {
			if abandoned != nil {
				_ = abandoned.handle.Close()
			}
		})
	}
	if err != nil {
		return nil, err
	}
	agentOptions := options.AgentOptions
	if agentOptions == nil {
		agentOptions = &agent.AgentOptions{}
	}
	return l.initializeAgent(owner, initializationOptions{
		session: s, stored: stored, agentOptions: agentOptions, setup: options.Setup, signal: options.Signal, source: agent.SourceStartup,
	})
}

// Resume implements agent.AgentFactory: resume an owned agent from the
// configured persistence service.
func (l *AgentLoop) Resume(owner cordis.Context, options agent.ResumeAgentOptions) (*agent.AgentHandle, error) {
	persistence, ok := l.persistence()
	if !ok {
		return nil, errors.New("cannot resume: session persistence is not configured (load a dsh-session-persistence backend)")
	}
	return l.resumeWith(owner, persistence, options)
}

// resumeWith resumes through an explicit persistence handle (also used by
// the deferred config path).
func (l *AgentLoop) resumeWith(owner cordis.Context, persistence sessionpersistence.SessionPersistence, options agent.ResumeAgentOptions) (*agent.AgentHandle, error) {
	done, ok := l.ownership.trackStartup()
	if !ok {
		return nil, errors.New("agent loop is not active")
	}
	defer done()
	id := options.ResumeSessionID
	// The open and read may outlive their owner: race them against caller
	// cancellation, owner-fiber unload, and factory teardown so a
	// never-settling backend cannot pin the identity.
	fused, cancelFused := context.WithCancelCause(context.Background())
	defer cancelFused(nil)
	stops := []func() bool{context.AfterFunc(l.ownership.signal, func() { cancelFused(context.Cause(l.ownership.signal)) })}
	if options.Signal != nil {
		signal := options.Signal
		stops = append(stops, context.AfterFunc(signal, func() { cancelFused(abortError(signal, id)) }))
	}
	defer func() {
		for _, stop := range stops {
			stop()
		}
	}()
	ownerFollow, err := owner.EffectLabeled(fmt.Sprintf("agentLoop.resume-load(%s)", id), func() cordis.Effect {
		return cordis.Effect{func() { cancelFused(fmt.Errorf(`agent "%s" setup aborted: owner disposed during setup`, id)) }}
	})
	if err != nil {
		return nil, err
	}
	var handle sessionpersistence.SessionHandle
	release := func() {
		if handle != nil {
			_ = handle.Close()
		}
	}
	s, stored, err := func() (*session.Session, *storedSession, error) {
		defer ownerFollow.Dispose()
		// Taking write ownership FIRST excludes a concurrent resume of the
		// same id (in this process, a live agent's handle holds the claim).
		opened, err := raceAbort(fused, id, func() (sessionpersistence.SessionHandle, error) {
			return persistence.Open(fused, id, sessionpersistence.AccessWrite)
		}, func(abandoned sessionpersistence.SessionHandle) { _ = abandoned.Close() })
		if err != nil {
			return nil, nil, err
		}
		handle = opened
		// Semantic crash repair is the agent layer's job: an interrupted final
		// turn receives synthetic closers appended through the same handle.
		coldRead, err := handle.Read(fused, 0, sessionpersistence.ReadAll)
		if err != nil {
			return nil, nil, err
		}
		if fused.Err() != nil {
			return nil, nil, context.Cause(fused)
		}
		persisted := coldRead.Events
		closers := session.InterruptedTurnClosers(persisted)
		if len(closers) > 0 {
			if err := handle.Append(fused, closers); err != nil {
				return nil, nil, err
			}
		}
		seed := append(append([]session.SessionEvent{}, persisted...), closers...)
		s, err := l.services.sessions.PrepareRestored(id, session.RestoredSessionOptions{
			Seed: seed, Meta: handle.Header(), InheritedEventCount: handle.InheritedEventCount(), EventState: coldRead.EventState,
		})
		if err != nil {
			return nil, nil, err
		}
		stored := &storedSession{handle: handle, storedCount: len(persisted) + len(closers)}
		if err := l.appendUnstoredSuffix(stored, s); err != nil {
			return nil, nil, err
		}
		return s, stored, nil
	}()
	if err != nil {
		release()
		return nil, err
	}
	if fiber := owner.Fiber(); fiber != nil {
		if err := fiber.AssertActive(); err != nil {
			release()
			return nil, err
		}
	}
	if !l.ownership.isActive() {
		release()
		return nil, errors.New("agent loop is not active")
	}
	// initializeAgent owns the write handle through rollback and teardown.
	agentOptions := options.AgentOptions
	if agentOptions == nil {
		agentOptions = &agent.AgentOptions{}
	}
	return l.initializeAgent(owner, initializationOptions{
		session: s, stored: stored, agentOptions: agentOptions, setup: options.Setup, signal: options.Signal, source: agent.SourceResume,
	})
}
