// Port of DSH packages/core/agent/src/index.ts.
//
// Agent service: live registry, factory delegation, and process-local
// initiator scope. Concrete creation and driving belong to the loop.

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// ServiceName is the DSH service name (`ctx.agents`).
const ServiceName = "agents"

// Key is the `agents` service key.
var Key = cordis.NewServiceKey[*AgentRegistry](ServiceName)

// AgentSetupCommit is the synchronous finalizer returned by unpublished Agent
// setup when its contributions need validation at the exact publication
// commit point.
type AgentSetupCommit interface {
	// Commit validates and commits the prepared setup immediately before
	// publication; an error rolls the unpublished Agent back.
	Commit() error
}

// AgentSetup composes an unpublished Agent scope and optionally returns its
// publication commit (nil for none). Setup composes, it never drives.
type AgentSetup func(agentCtx cordis.Context, agent Agent) (AgentSetupCommit, error)

// CreateAgentMeta is the session creation metadata of CreateAgentOptions
// (the `cwd`/`parentSession`/`isSeeded`/`origin`/`delegationDepth`/
// `agentPreset` fields of the dsh-session creation meta).
type CreateAgentMeta struct {
	Cwd             string
	ParentSession   session.SessionID
	IsSeeded        bool
	Origin          session.SessionOrigin
	DelegationDepth *int
	AgentPreset     string
}

// ParentSource is the parent a seeded fork shares its prefix with.
type ParentSource struct {
	// SessionID is the parent Session identity.
	SessionID session.SessionID
	// EndSeq is the exclusive parent prefix length within Seed.
	EndSeq session.SessionLogOffset
}

// CreateAgentOptions are the options for creating an agent through the
// registry factory (AgentRegistry.Create).
type CreateAgentOptions struct {
	// SessionID is the live agent/session identity.
	SessionID session.SessionID
	// Meta is the durable session creation metadata; nil = none.
	Meta *CreateAgentMeta
	// InheritedEventCount is the exact fork-inherited prefix length when Meta
	// sets IsSeeded; nil = absent.
	InheritedEventCount *session.SessionLogOffset
	// Seed is the initial replay or restored history, contiguous from seq 0.
	Seed []session.SessionEvent
	// ParentSource is the parent a seeded fork shares its prefix with.
	ParentSource *ParentSource
	// AgentOptions are the route fallback and output controls.
	AgentOptions *AgentOptions
	// Signal is the optional creation-only cancellation signal (nil = none).
	Signal context.Context
	// Setup is the creation-time composition of the agent's scoped world.
	Setup AgentSetup
}

// ResumeAgentOptions are the options for resuming an agent on a persisted
// session (AgentRegistry.Resume).
type ResumeAgentOptions struct {
	// ResumeSessionID is the persisted session id to load and use as the live
	// agent/session identity.
	ResumeSessionID session.SessionID
	AgentOptions    *AgentOptions
	Signal          context.Context
	Setup           AgentSetup
}

// AgentHandle is an owned agent plus its disposer. The disposer is a
// capability: among consumers only the holder can tear this agent down.
// Dispose stops the loop, awaits its exit, unregisters the agent, removes
// its session from the store, and finally unwinds its scoped world.
type AgentHandle struct {
	Agent   Agent
	Dispose func() error
}

// AgentFactory is the agent-creation factory the loop implementation
// provides to the registry via SetFactory. Owner is the caller-bound context
// that owns the transaction and the resulting lifecycle.
type AgentFactory interface {
	// CreateAgent creates a new agent on a caller-supplied session id and
	// returns the owned handle after setup and both creation announcements.
	CreateAgent(owner cordis.Context, options CreateAgentOptions) (*AgentHandle, error)
	// Resume resumes an agent on a persisted session.
	Resume(owner cordis.Context, options ResumeAgentOptions) (*AgentHandle, error)
}

// Error texts (verbatim DSH).
const (
	noFactoryMessage         = "no agent factory registered (load an agent-loop plugin)"
	noInitiatorMessage       = "no initiating agent is active"
	disposedInitiatorMessage = "agent initiator scope is disposed"
)

type initiatorState int

const (
	initiatorActive initiatorState = iota
	initiatorClosing
	initiatorDisposed
)

// agentEntry is all mutable lifecycle state for one exact registry entry.
type agentEntry struct {
	id              session.SessionID
	agent           Agent
	carrier         *scope.Scoped
	announced       bool
	announcing      bool
	detachRequested bool
}

// initiatorRun is one tracked boundary plus its inherited nesting chain.
type initiatorRun struct {
	active bool
	parent *initiatorRun
	// goid is the goroutine running the boundary's operation (Go-only: a
	// teardown started on that goroutine is excluded from its own drain).
	goid uint64
}

// initiatorKey keys one registry's initiator frame in a context.Context
// (DSH AsyncLocalStorage).
type initiatorKey struct{ registry *AgentRegistry }

type initiatorFrame struct {
	agent Agent
	run   *initiatorRun
}

// AgentRegistry is the agent service (`ctx.agents`): it tracks live agents
// and carries the initiating Agent through one process-local driver chain.
// Agent creation is provided by whichever plugin implements AgentFactory
// (`@deepseek-ai/dsh-agent-loop`), registered via SetFactory.
//
// Initiator methods provide same-process causal attribution only: ambient
// presence is neither liveness proof nor authorization. In Go the chain is a
// context.Context (DSH AsyncLocalStorage).
type AgentRegistry struct {
	ctx          cordis.Context
	turnBoundary *sessionprojection.ProjectionHandle[*TurnBoundaryProjection]

	mu      sync.Mutex
	store   map[session.SessionID]*agentEntry
	order   []*agentEntry
	factory AgentFactory

	initMu     sync.Mutex
	initCond   *sync.Cond
	initState  initiatorState
	activeRuns map[*initiatorRun]struct{}
}

func newAgentRegistry(ctx cordis.Context) *AgentRegistry {
	r := &AgentRegistry{ctx: ctx, store: map[session.SessionID]*agentEntry{}, activeRuns: map[*initiatorRun]struct{}{}}
	r.initCond = sync.NewCond(&r.initMu)
	return r
}

// Plugin is the Loader row `@deepseek-ai/dsh-agent` (DSH default export
// AgentRegistry, inject `sessionProjections`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string { return []string{sessionprojection.ServiceName} }

// Activate contributes the `agent` lookup and Context while typert is live,
// closes initiators when an owning fiber unloads, installs the `turn`
// archive admission, registers the turn-boundary projection, and provides
// `agents`.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	r := newAgentRegistry(ctx)
	if _, err := ctx.Inject([]string{"typert"}, func(typeCtx cordis.Context) error {
		if _, err := gateway.RegisterLookup(typeCtx, gateway.LookupProvider{
			Key:      AgentLookup.Key,
			Resource: "session",
			Resolve: func(_ context.Context, identity any) (any, error) {
				if agent := r.lookup(identity); agent != nil {
					return agent, nil
				}
				return nil, nil
			},
		}); err != nil {
			return err
		}
		_, err := gateway.RegisterContext(typeCtx, gateway.ContextProvider{
			Key:      AgentContext.Key,
			Resource: "session",
			Resolve: func(_ context.Context, identity any) (cordis.Context, bool, error) {
				if agent := r.lookup(identity); agent != nil {
					return agent.Ctx(), true, nil
				}
				return cordis.Context{}, false, nil
			},
		})
		return err
	}); err != nil {
		return err
	}
	if _, err := ctx.OnInternalStatus(func(fiber *cordis.Fiber, _ cordis.FiberState) {
		if fiber.State() == cordis.Unloading && r.hasLifecycleAncestor(fiber) {
			r.closeInitiators()
		}
	}); err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("agents.initiatorLifecycle()", func() cordis.Effect {
		return cordis.Effect{func() {
			r.closeInitiators()
			r.disposeInitiators()
		}}
	}); err != nil {
		return err
	}
	// Archive admission: the Workspace registry asks what still runs for a
	// Session before hiding it; a running turn answers here, for every Agent.
	if err := installTurnArchiveAdmission(ctx, func(id session.SessionID) Agent {
		agent, _ := r.Get(id)
		return agent
	}); err != nil {
		return err
	}
	handle, err := sessionprojection.Register(ctx, TurnBoundaryProjectionDefinition())
	if err != nil {
		return err
	}
	r.turnBoundary = handle
	_, err = ctx.Provide(Key, r)
	return err
}

// lookup resolves one wire identity (a string or its raw JSON form).
func (r *AgentRegistry) lookup(identity any) Agent {
	var id string
	switch v := identity.(type) {
	case string:
		id = v
	case session.SessionID:
		id = string(v)
	case json.RawMessage:
		if json.Unmarshal(v, &id) != nil {
			return nil
		}
	default:
		return nil
	}
	agent, _ := r.Get(session.SessionID(id))
	return agent
}

// TurnBoundaryOf reads the turn and step positions recorded in a Session; do
// not mutate the returned value.
func (r *AgentRegistry) TurnBoundaryOf(s *session.Session) *TurnBoundaryProjection {
	return r.turnBoundary.StateOf(s)
}

// --- initiator scope ---

// CurrentInitiator reads the Agent that initiated the inherited driver
// chain carried by c: nil outside an initiator boundary and inside an
// explicit clearing boundary. It fails when this service instance has been
// disposed.
func (r *AgentRegistry) CurrentInitiator(c context.Context) (Agent, error) {
	r.initMu.Lock()
	disposed := r.initState == initiatorDisposed
	r.initMu.Unlock()
	if disposed {
		return nil, errors.New(disposedInitiatorMessage)
	}
	if c == nil {
		return nil, nil
	}
	frame, _ := c.Value(initiatorKey{r}).(*initiatorFrame)
	if frame == nil {
		return nil, nil
	}
	return frame.agent, nil
}

// RequireInitiator reads the initiating Agent and fails when no initiator
// boundary is active.
func (r *AgentRegistry) RequireInitiator(c context.Context) (Agent, error) {
	agent, err := r.CurrentInitiator(c)
	if err != nil {
		return nil, err
	}
	if agent == nil {
		return nil, errors.New(noInitiatorMessage)
	}
	return agent, nil
}

// WithInitiator runs operation with agent as its process-local initiator;
// the operation's context carries the boundary. A queue or wire receiver
// may establish this boundary only after validating explicit identity and
// resolving the exact live Agent; this method does neither.
func (r *AgentRegistry) WithInitiator(c context.Context, agent Agent, operation func(c context.Context) error) error {
	_, err := RunWithInitiator(r, c, agent, func(c context.Context) (struct{}, error) { return struct{}{}, operation(c) })
	return err
}

// WithoutInitiator runs operation inside a boundary that hides any inherited
// initiating Agent (for lazy shared timers, queue pumps, watchers, …).
func (r *AgentRegistry) WithoutInitiator(c context.Context, operation func(c context.Context) error) error {
	return r.WithInitiator(c, nil, operation)
}

// RunWithInitiator is WithInitiator returning the operation's value (nil
// agent clears the initiator). It fails when the initiator scope is closing
// or disposed.
func RunWithInitiator[T any](r *AgentRegistry, c context.Context, agent Agent, operation func(c context.Context) (T, error)) (T, error) {
	if c == nil {
		c = context.Background()
	}
	var parent *initiatorRun
	if frame, _ := c.Value(initiatorKey{r}).(*initiatorFrame); frame != nil {
		parent = frame.run
	}
	run := &initiatorRun{active: true, parent: parent, goid: goroutineID()}
	r.initMu.Lock()
	if r.initState != initiatorActive {
		r.initMu.Unlock()
		var zero T
		return zero, errors.New(disposedInitiatorMessage)
	}
	r.activeRuns[run] = struct{}{}
	r.initMu.Unlock()
	defer r.releaseInitiatorRun(run)
	return operation(context.WithValue(c, initiatorKey{r}, &initiatorFrame{agent: agent, run: run}))
}

// closeInitiators rejects new initiator boundaries while inherited
// continuations drain.
func (r *AgentRegistry) closeInitiators() {
	r.initMu.Lock()
	if r.initState == initiatorActive {
		r.initState = initiatorClosing
	}
	r.initMu.Unlock()
}

// disposeInitiators waits for active boundaries, excluding the chain that
// runs this teardown, then invalidates retained references.
func (r *AgentRegistry) disposeInitiators() {
	r.initMu.Lock()
	defer r.initMu.Unlock()
	if r.initState == initiatorDisposed {
		return
	}
	self := goroutineID()
	for run := range r.activeRuns {
		if run.goid == self {
			r.releaseInitiatorRunLocked(run)
		}
	}
	for len(r.activeRuns) > 0 {
		r.initCond.Wait()
	}
	r.initState = initiatorDisposed
}

func (r *AgentRegistry) releaseInitiatorRun(run *initiatorRun) {
	r.initMu.Lock()
	defer r.initMu.Unlock()
	r.releaseInitiatorRunLocked(run)
}

func (r *AgentRegistry) releaseInitiatorRunLocked(run *initiatorRun) {
	if !run.active {
		return
	}
	run.active = false
	delete(r.activeRuns, run)
	if len(r.activeRuns) == 0 {
		r.initCond.Broadcast()
	}
}

// hasLifecycleAncestor reports whether one unloading fiber owns this
// service's lifecycle.
func (r *AgentRegistry) hasLifecycleAncestor(candidate *cordis.Fiber) bool {
	fiber := r.ctx.Fiber()
	for fiber != nil {
		if fiber.ID() == candidate.ID() {
			return true
		}
		parent, ok := fiber.Parent()
		if !ok {
			return false
		}
		next := parent.Fiber()
		if next == nil || next.ID() == fiber.ID() {
			return false
		}
		fiber = next
	}
	return false
}

// --- factory seam ---

// SetFactory registers the agent-creation factory, owned by owner's fiber
// (the loop calls this on activation). It fails if a factory is already
// registered; the returned disposer (and owner disposal) clears the slot.
func (r *AgentRegistry) SetFactory(owner cordis.Context, factory AgentFactory) (func(), error) {
	r.mu.Lock()
	if r.factory != nil {
		r.mu.Unlock()
		return nil, errors.New("an agent factory is already registered")
	}
	r.factory = factory
	r.mu.Unlock()
	disposer, err := owner.EffectLabeled("agents.setFactory()", func() cordis.Effect {
		return cordis.Effect{func() {
			r.mu.Lock()
			if r.factory == factory {
				r.factory = nil
			}
			r.mu.Unlock()
		}}
	})
	if err != nil {
		r.mu.Lock()
		r.factory = nil
		r.mu.Unlock()
		return nil, err
	}
	return disposer.Dispose, nil
}

func (r *AgentRegistry) requireFactory() (AgentFactory, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.factory == nil {
		return nil, errors.New(noFactoryMessage)
	}
	return r.factory, nil
}

// Create creates and publishes a new agent through the registered factory;
// owner is the caller context that owns the transaction and the handle.
func (r *AgentRegistry) Create(owner cordis.Context, options CreateAgentOptions) (*AgentHandle, error) {
	factory, err := r.requireFactory()
	if err != nil {
		return nil, err
	}
	return factory.CreateAgent(owner, options)
}

// Resume loads a persisted session and resumes an agent on it through the
// registered factory.
func (r *AgentRegistry) Resume(owner cordis.Context, options ResumeAgentOptions) (*AgentHandle, error) {
	factory, err := r.requireFactory()
	if err != nil {
		return nil, err
	}
	return factory.Resume(owner, options)
}

// --- registry ---

// Register registers a live agent with source `startup`, owned by owner's
// fiber: it enters the agent, awaits the serial `agent/created` listeners
// (a failure rolls the entry back and is returned), and returns the
// disposer that unregisters it and emits `agent/disposed`.
func (r *AgentRegistry) Register(owner cordis.Context, agent Agent) (func(), error) {
	detach, err := r.Enter(agent)
	if err != nil {
		return nil, err
	}
	disposer, err := owner.EffectLabeled("agents.register()", func() cordis.Effect { return cordis.Effect{detach} })
	if err != nil {
		detach()
		return nil, err
	}
	if err := r.Announce(context.Background(), agent, SourceStartup); err != nil {
		disposer.Dispose()
		return nil, err
	}
	return disposer.Dispose, nil
}

// Enter inserts an already-constructed agent without announcing it (the
// ordered-lifecycle primitive used by the agent factory). It returns an
// idempotent detach that removes this exact entry and emits `agent/disposed`
// with listener failures contained; called from an `agent/created`
// listener, removal waits until the creation dispatch settles.
func (r *AgentRegistry) Enter(agent Agent) (func(), error) {
	id := agent.ID()
	if sessionID := agent.Session().ID(); id != sessionID {
		return nil, fmt.Errorf(`agent id "%s" does not match session id "%s"`, id, sessionID)
	}
	entry := &agentEntry{id: id, agent: agent, carrier: AgentCarrier(agent)}
	r.mu.Lock()
	if _, exists := r.store[id]; exists {
		r.mu.Unlock()
		return nil, fmt.Errorf(`agent "%s" is already registered`, id)
	}
	r.store[id] = entry
	r.order = append(r.order, entry)
	r.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			if entry.announcing {
				entry.detachRequested = true
				r.mu.Unlock()
				return
			}
			r.mu.Unlock()
			r.detachEntered(entry)
		})
	}, nil
}

// detachEntered removes one exact entered agent and emits its paired
// disposal when announced.
func (r *AgentRegistry) detachEntered(entry *agentEntry) {
	r.mu.Lock()
	entry.detachRequested = false
	if r.store[entry.id] != entry {
		r.mu.Unlock()
		return
	}
	delete(r.store, entry.id)
	for i, candidate := range r.order {
		if candidate == entry {
			r.order = append(r.order[:i:i], r.order[i+1:]...)
			break
		}
	}
	announced := entry.announced
	r.mu.Unlock()
	if announced {
		r.emitDisposed(entry)
	}
}

// emitDisposed emits the paired disposal edge through the entry's stable
// carrier, containing every listener failure.
func (r *AgentRegistry) emitDisposed(entry *agentEntry) {
	report := &emitReport{warn: func(verb string, failure any) {
		r.ctx.Logger().Warn(fmt.Sprintf(`agent "%s": agent/disposed listener %s: %s`, entry.id, verb, failureText(failure)), nil)
	}}
	r.ctx.Emit(EventDisposed, entry.carrier, DisposedPayload{Agent: entry.agent}, report)
}

// Announce announces an agent previously inserted with Enter, awaiting the
// serial `agent/created` listeners; c is the factory initialization signal
// passed to listeners (nil = none). It fails if agent is not the exact live
// entry for its id or its creation announcement already began.
func (r *AgentRegistry) Announce(c context.Context, agent Agent, source SessionStartSource) error {
	r.mu.Lock()
	entry := r.store[agent.ID()]
	if entry == nil || entry.agent != agent {
		r.mu.Unlock()
		return fmt.Errorf(`agent "%s" is not live in this registry`, agent.ID())
	}
	if entry.announced || entry.announcing {
		r.mu.Unlock()
		return fmt.Errorf(`agent "%s" was already announced`, entry.id)
	}
	// Mark before dispatch so a listener cannot recursively create a second
	// lifecycle edge; detach still pairs a partially delivered first edge.
	entry.announcing = true
	entry.announced = true
	r.mu.Unlock()
	if c == nil {
		c = context.Background()
	}
	err := func() error {
		value, bailed := r.ctx.SerialAsyncContext(c, EventCreated, entry.carrier, CreatedPayload{Agent: entry.agent, Source: source})
		if !bailed {
			return nil
		}
		if err, ok := value.(error); ok {
			return err
		}
		return fmt.Errorf("agent/created listener bailed: %v", value)
	}()
	r.mu.Lock()
	entry.announcing = false
	detach := entry.detachRequested
	r.mu.Unlock()
	if detach {
		r.detachEntered(entry)
	}
	return err
}

// Get looks up a live agent by its shared agent/session id.
func (r *AgentRegistry) Get(id session.SessionID) (Agent, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.store[id]
	if entry == nil {
		return nil, false
	}
	return entry.agent, true
}

// List returns all live agents in registration order (a fresh slice).
func (r *AgentRegistry) List() []Agent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Agent, 0, len(r.order))
	for _, entry := range r.order {
		out = append(out, entry.agent)
	}
	return out
}

// goroutineID returns the calling goroutine's id (reentrancy detection only).
func goroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	fields := bytes.Fields(buf[:n])
	if len(fields) < 2 {
		return 0
	}
	id, err := strconv.ParseUint(string(fields[1]), 10, 64)
	if err != nil {
		return 0
	}
	return id
}
