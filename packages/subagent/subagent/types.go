// Port of DSH packages/subagent/subagent/src/types.ts.
//
// The seam's consumer-facing contracts: request, result, and capability types
// for SubagentProvider, plus the `subagent/start` and `subagent/end` payloads
// that plugins and hosts observe. Internal control interfaces, such as the
// manager host, belong with their implementation.

package subagent

import (
	"context"
	"sync"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// Capacity is the current concurrency capacity of one subagent tree;
// observing it reserves no slots.
type Capacity struct {
	// Running is the occupied slots, including starting, resident, and
	// stopping children; excludes the root.
	Running int `json:"running"`
	// Limit is the configured maximum; running may exceed it after the limit
	// is lowered.
	Limit int `json:"limit"`
}

// RunID identifies one subagent residency epoch across its lifecycle event
// pair (DSH branded `SubagentRunId`).
type RunID string

// NewRunID brands a raw string as a RunID (DSH `SubagentRunId(id)`).
func NewRunID(id string) RunID { return RunID(id) }

// StopReason is why a subagent run ended (DSH merge-extensible
// `SubagentStopReason`, whose known cases mirror the harness turn-end
// vocabulary).
type StopReason string

// Known stop reasons.
const (
	// StopCompleted: the child finished its turn normally.
	StopCompleted StopReason = "completed"
	// StopAborted: cancelled through the request signal or disposal.
	StopAborted StopReason = "aborted"
	// StopError: model or transport failure.
	StopError StopReason = "error"
	// StopMaxTokens: the child hit its token ceiling before finishing.
	StopMaxTokens StopReason = "max-tokens"
	// StopRefusal: the child declined the task.
	StopRefusal StopReason = "refusal"
)

// Result is the terminal outcome of a subagent run (DSH `SubagentResult`).
type Result struct {
	// Output is the child's final assistant output: the content of its last
	// non-empty assistant message, or its accumulated assistant text.
	Output []llm.ContentBlock
	// Structured is the validated structured result when a requested
	// outputSchema was satisfied (nil = absent).
	Structured    any
	HasStructured bool
	// Diagnostic is provider-authored detail for a non-`completed` result
	// ("" = absent).
	Diagnostic string
	// StopReason is why the run ended.
	StopReason StopReason
}

// ResultFuture is one shared settlement handle (DSH `result: Promise`).
// Waiting is repeatable; the value settles exactly once.
type ResultFuture struct {
	done  chan struct{}
	once  sync.Once
	mu    sync.Mutex
	value Result
	err   error
}

// NewResultFuture builds an unsettled future.
func NewResultFuture() *ResultFuture { return &ResultFuture{done: make(chan struct{})} }

// Resolve settles the future with a value.
func (f *ResultFuture) Resolve(value Result) {
	f.once.Do(func() {
		f.mu.Lock()
		f.value = value
		f.mu.Unlock()
		close(f.done)
	})
}

// Reject settles the future with an infrastructure failure.
func (f *ResultFuture) Reject(err error) {
	f.once.Do(func() {
		f.mu.Lock()
		f.err = err
		f.mu.Unlock()
		close(f.done)
	})
}

// Settled reports whether the future already settled.
func (f *ResultFuture) Settled() bool {
	select {
	case <-f.done:
		return true
	default:
		return false
	}
}

// Wait blocks for the settled outcome (or until c is done).
func (f *ResultFuture) Wait(c context.Context) (Result, error) {
	if c == nil {
		c = context.Background()
	}
	select {
	case <-f.done:
	case <-c.Done():
		return Result{}, c.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.value, f.err
}

// ActivationSpec is one managed child execution and its result delivery
// policy (DSH `SubagentActivationSpec`).
type ActivationSpec struct {
	// Provider is the registered backend to use.
	Provider string
	// Label is the short task label retained in cataloged child membership.
	Label string
	// Name is the requested name, unique among the parent's children
	// ("" selects the first free `agent-N`).
	Name string
	// ChildID is the optional reserved identity for a local child
	// ("" = allocate).
	ChildID session.SessionID
	// Cwd is the initial child directory ("" inherits the parent's).
	Cwd string
	// AgentPreset is the independent preset id ("" inherits the parent's
	// current generation).
	AgentPreset string
	// Prompt is the initial task.
	Prompt []llm.ContentBlock
	// Parent is the spawning agent.
	Parent coreagent.Agent
	// Signal is the caller cancellation (the tool's `exec.signal`).
	Signal context.Context
	// AgentOptions are the optional host overrides.
	AgentOptions *coreagent.AgentOptions
	// OutputSchema is the object-rooted JSON Schema for a structured result
	// (nil = none).
	OutputSchema *tools.ObjectJsonSchema
	// MaxDepth is the optional absolute delegation-depth cap (nil = none).
	MaxDepth *int
	// Delivery is `parent` (notify the model) or `caller` (result only);
	// local children always enter the parent catalog.
	Delivery string
}

// Delivery policies.
const (
	// DeliveryParent notifies the parent's model and catalogs the child.
	DeliveryParent = "parent"
	// DeliveryCaller only returns the result.
	DeliveryCaller = "caller"
)

// Activation is one managed execution; disposal addresses this exact
// activation, never a later resume (DSH `SubagentActivation`).
type Activation struct {
	// ChildID is the stable identity of the child.
	ChildID session.SessionID
	// Name is the model-facing name of the child.
	Name string
	// MessageID is the accepted inbox message ("" when the backend has no
	// local inbox).
	MessageID llm.MessageID
	// Result waits for the execution result after teardown settles and
	// notifications are sent; capture failures reject.
	Result *ResultFuture
	// Dispose stops and releases only this activation; it rejects on
	// teardown failure.
	Dispose func() error
}

// MemberNames are the model-facing names of one live tree member and its
// direct creator (DSH `SubagentMemberNames`).
type MemberNames struct {
	// Self is `lead` for the root, the slash-separated path for a named
	// descendant, otherwise the Session id.
	Self string
	// Parent is the direct creator's name by the same rule ("" for the root).
	Parent string
}

// InterruptAuthority is the authority under which a child control operation
// is admitted (DSH `SubagentInterruptAuthority`).
type InterruptAuthority struct {
	// Kind is `user` (a trusted host operation) or `ancestor` (an exact live
	// Agent in the target's creation ancestry).
	Kind string
	// Agent is the ancestor authority's exact live Agent (nil for `user`).
	Agent coreagent.Agent
}

// Interrupt authority kinds.
const (
	// AuthorityUser is a trusted host operation; Remote callers need
	// permission on the target Session before invoking it.
	AuthorityUser = "user"
	// AuthorityAncestor carries an exact live Agent in the target's creation
	// ancestry.
	AuthorityAncestor = "ancestor"
)

// UserInterruptAuthority is `{kind: 'user'}`.
func UserInterruptAuthority() InterruptAuthority {
	return InterruptAuthority{Kind: AuthorityUser}
}

// AncestorInterruptAuthority is `{kind: 'ancestor', agent}`.
func AncestorInterruptAuthority(agent coreagent.Agent) InterruptAuthority {
	return InterruptAuthority{Kind: AuthorityAncestor, Agent: agent}
}

// SendMessageOptions are the options for one model-authored message within a
// subagent tree.
type SendMessageOptions struct {
	// Signal is the caller cancellation, owning the operation only until
	// inbox acceptance.
	Signal context.Context
}

// RunInfo is the observe-only identifying detail for a published subagent
// run, carried by `subagent/start` and `subagent/end`.
type RunInfo struct {
	// RunID is the unique identity shared by one epoch's start/end pair.
	RunID RunID
	// Provider is the provider name recorded when the child was created.
	Provider string
	// ParentSessionID is the durable direct creator.
	ParentSessionID session.SessionID
	// ID is the child agent's id.
	ID session.SessionID
	// Local reports whether this activation owns a local Agent.
	Local bool
}

// RunEndInfo is the observe-only outcome detail for a settled subagent run,
// carried by `subagent/end`.
type RunEndInfo struct {
	RunInfo
	// StopReason is the terminal stop reason.
	StopReason StopReason
	// LastAssistantMessage is the child's final assistant output (nil =
	// absent).
	LastAssistantMessage []llm.ContentBlock
}

// Capabilities are the start-time options supported by a registered backend.
type Capabilities struct {
	// AgentOptions supports host provider/model/effort/output-token
	// overrides.
	AgentOptions bool
	// AgentPreset supports selecting a preset independently of the parent's
	// composition.
	AgentPreset bool
	// OutputSchema supports structured results.
	OutputSchema bool
	// DepthLimit controls maxDepth.
	DepthLimit bool
}

// StartRequest is the task and optional capabilities supplied to a backend
// (DSH `SubagentStartRequest`).
type StartRequest struct {
	// Cwd is the initial child directory; "" inherits the parent's current
	// directory at start.
	Cwd string
	// AgentPreset is the independent preset id ("" joins the parent's
	// generation).
	AgentPreset string
	// Label is the optional short display label persisted with a
	// session-backed child.
	Label string
	// Prompt is the initial task.
	Prompt []llm.ContentBlock
	// Parent is the spawning agent.
	Parent coreagent.Agent
	// Signal is the canonical cancellation channel.
	Signal context.Context
	// AgentOptions are the optional host overrides (nil = none).
	AgentOptions *coreagent.AgentOptions
	// OutputSchema is the object-rooted JSON Schema (nil = none).
	OutputSchema *tools.ObjectJsonSchema
	// MaxDepth is the optional absolute delegation-depth cap (nil = none).
	MaxDepth *int
}

// ResolvedStartRequest is the provider-facing request with an absolute
// directory selected before startup.
type ResolvedStartRequest struct {
	StartRequest
	// Cwd is the absolute child directory captured before startup.
	Cwd string
}

// ContinuableCreateRequest is what the continuation manager asks a provider
// for while materializing one continuable child's FIRST activation.
type ContinuableCreateRequest struct {
	// Cwd is the absolute initial directory captured before preparation.
	Cwd string
	// SessionID is the reserved durable child session id.
	SessionID session.SessionID
	// Parent is the delegating parent agent whose history a seeding provider
	// reads.
	Parent coreagent.Agent
	// Signal owns preparation only until the manager accepts the initial
	// prompt into the child's inbox.
	Signal context.Context
}

// ContinuableCreateSpec is a provider's detached contribution to one
// continuable child's creation. It carries no Agent, handle, prompt
// delivery, result, disposal, or resume operation.
type ContinuableCreateSpec struct {
	// Seed is the unmodified completed-turn prefix of the parent's log, or
	// nil for a fresh child.
	Seed []session.SessionEvent
}

// Run is the backend execution handle owned directly by the activation
// registry (DSH `SubagentRun`).
type Run struct {
	// ID is the provider-minted id, unique across parents and providers.
	ID session.SessionID
	// Result resolves with the child's terminal result; it does not reject
	// on a child-level failure (which resolves with StopError).
	Result *ResultFuture
	// Dispose cancels remaining work, reaches child quiescence, and releases
	// resources. It is idempotent.
	Dispose func() error
}

// Provider is one registered transport for running child agents.
type Provider interface {
	// Name is the unique registry name (e.g. `spawn`, `fork`).
	Name() string
	// Capabilities are the start-time features this provider supports.
	Capabilities() Capabilities
	// InheritsParentContext reports whether the child sees the parent's
	// completed-turn prefix.
	InheritsParentContext() bool
}

// ProviderStarter is a provider that establishes one external execution and
// returns its owned handle (`start`). The service has already validated that
// every requested start-time capability is supported.
type ProviderStarter interface {
	Start(request ResolvedStartRequest) (*Run, error)
}

// ProviderRouteDefaults is a provider's static provider/model route for child
// Agent options (`agentRouteDefaults`).
type ProviderRouteDefaults interface {
	AgentRouteDefaults() (provider, model string, ok bool)
}

// ProviderContinuable is a provider that contributes the detached creation
// inputs of its continuable children (`prepareContinuable`). Method presence
// selects local activation execution.
type ProviderContinuable interface {
	PrepareContinuable(request ContinuableCreateRequest) (ContinuableCreateSpec, error)
}

// hasStarter reports whether the provider implements `start`.
func hasStarter(provider Provider) (ProviderStarter, bool) {
	starter, ok := provider.(ProviderStarter)
	return starter, ok
}

// hasContinuable reports whether the provider implements
// `prepareContinuable`.
func hasContinuable(provider Provider) (ProviderContinuable, bool) {
	continuable, ok := provider.(ProviderContinuable)
	return continuable, ok
}

// routeDefaultsOf reads a provider's static route defaults.
func routeDefaultsOf(provider Provider) (string, string, bool) {
	if routes, ok := provider.(ProviderRouteDefaults); ok {
		return routes.AgentRouteDefaults()
	}
	return "", "", false
}
