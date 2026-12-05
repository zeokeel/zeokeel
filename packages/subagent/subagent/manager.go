// Port of DSH packages/subagent/subagent/src/manager.ts.
//
// Owns subagent startup, message admission, cold resume, and execution
// lifetimes. One child lock orders input acceptance and closure; one activation
// map owns capacity, runtime ownership, and resource release across all
// providers.

package subagent

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

// childDeliveryOptions are the inputs shared by model steering and human
// prompt delivery.
type childDeliveryOptions struct {
	delivery Delivery
	source   llm.MessageSource
	signal   context.Context
	// authorize rechecks the original model caller at final inbox admission.
	authorize func() error
	// onAccepted records successful inbox admission before another
	// asynchronous operation can intervene.
	onAccepted func()
}

// subagentHost are the package-private hooks supplied by the owning service.
type subagentHost struct {
	// identityOf reads the current descriptor identity through the
	// service-owned projection.
	identityOf func(sess *session.Session) *IdentityProjection
	// catalogOf reads a live Session's direct-child catalog through the
	// service-owned projection.
	catalogOf func(sess *session.Session) []CatalogEntry
	// emitLifecycle publishes lifecycle events through the owning service's
	// scoped dispatcher.
	emitLifecycle lifecycleEmitter
}

// materializeBase are the inputs shared by fresh and resumed activation
// materialization.
type materializeBase struct {
	provider  string
	root      agent.Agent
	ancestors []session.SessionID
	// path is the slash-separated names from the root (nil = some link is
	// unnamed).
	path     *string
	signal   context.Context
	delivery string
}

// localCreate are the creation inputs of a local residency; nil for a cold
// resume.
type localCreate struct {
	parent              agent.Agent
	cwd                 string
	seed                []session.SessionEvent
	meta                agent.CreateAgentMeta
	inheritedEventCount session.SessionLogOffset
	delegatedPolicies   DelegatedPolicyOverrides
	descriptor          DescriptorData
	initialModel        agent.ModelSelection
}

// materializeInputs are the creation inputs for a local residency or one
// external backend execution.
type materializeInputs struct {
	materializeBase
	kind string
	// local fields.
	childID      session.SessionID
	create       *localCreate
	agentOptions agent.AgentOptions
	composition  ChildComposition
	outputSchema *tools.ObjectJsonSchema
	maintenance  bool
	// external field.
	start func(signal context.Context) (*Run, error)
}

// materialization is one admitted materialization and the exact live ancestry
// observed at its synchronous admission point.
type materialization struct {
	root       agent.Agent
	settled    chan struct{}
	controller *abortController
}

// --- manager -------------------------------------------------------------

// Manager owns subagent requests and the resources of every live activation.
type Manager struct {
	ctx          cordis.Context
	host         subagentHost
	maxActive    func() int
	ownerCtx     cordis.Context
	ownerScope   *cordis.Fiber
	resident     map[session.SessionID]*activation
	residentMu   *keyedLock
	rootPools    map[session.SessionID]*poolEntry
	rootsMu      *keyedLock
	materialized map[*materialization]struct{}
	matMu        *keyedLock
	locks        *ChildLock
	closingRoots map[session.SessionID]agent.Agent
	closingMu    *keyedLock
	names        SiblingNameReservations
	draining     bool
	drainMu      *keyedLock
}

// poolEntry keeps one root's pool next to the exact agent that owns it (DSH
// `WeakMap<Agent, ActivationPool>`; Go has no weak references, so an
// `agent/disposed` listener drops the entry).
type poolEntry struct {
	agent agent.Agent
	pool  *ActivationPool
}

// NewManager builds one manager inside the service's Agent-injected context.
func NewManager(ctx cordis.Context, host subagentHost, maxActiveSubagents func() int) (*Manager, error) {
	m := &Manager{
		ctx: ctx, host: host, maxActive: maxActiveSubagents,
		resident:     map[session.SessionID]*activation{},
		residentMu:   newKeyedLock(),
		rootPools:    map[session.SessionID]*poolEntry{},
		rootsMu:      newKeyedLock(),
		materialized: map[*materialization]struct{}{},
		matMu:        newKeyedLock(),
		locks:        &ChildLock{},
		closingRoots: map[session.SessionID]agent.Agent{},
		closingMu:    newKeyedLock(),
		drainMu:      newKeyedLock(),
	}
	// Drain managed instances before Cordis releases their owning scope.
	scope, err := ctx.Plugin(&activationOwnerPlugin{}, nil)
	if err != nil {
		return nil, err
	}
	m.ownerScope = scope
	ownerCtx, ok := scope.Context()
	if !ok {
		return nil, fmt.Errorf("subagent manager: the activation owner scope has no context")
	}
	m.ownerCtx = ownerCtx
	// This scope outlives every activation, including one whose child was
	// disposed by another owner. Global, because a child may run under a scope
	// this manager is not in.
	if _, err := m.ownerCtx.OnWithOptions(session.EventSessionEvent, cordis.EventOptions{Global: true}, func(args []cordis.Value) cordis.EventResult {
		owner, event, ok := sessionEventArgs(args)
		if !ok || owner == nil {
			return cordis.Continue()
		}
		m.residentMu.lock()
		current := m.resident[owner.ID()]
		m.residentMu.unlock()
		if current != nil && current.kind == RegistrationLocal && current.agentOf().Session() == owner {
			foldLocalResult(current, event)
		}
		return cordis.Continue()
	}); err != nil {
		return nil, err
	}
	agents, _ := cordis.Get(ctx, agent.Key)
	if err := installSubagentArchiveAdmission(ctx, agents, func(candidate agent.Agent) ([]session.SessionID, bool) {
		m.residentMu.lock()
		current := m.resident[candidate.ID()]
		m.residentMu.unlock()
		if current == nil || current.agentOf() != candidate {
			return nil, false
		}
		return current.ancestors, true
	}, host.identityOf); err != nil {
		return nil, err
	}
	if _, err := agent.OnDisposed(ctx, func(payload agent.DisposedPayload) error {
		m.closingMu.lock()
		delete(m.closingRoots, payload.Agent.ID())
		m.closingMu.unlock()
		m.residentMu.lock()
		current := m.resident[payload.Agent.ID()]
		m.residentMu.unlock()
		if current != nil && current.kind == RegistrationLocal && current.agentOf() == payload.Agent {
			go func() {
				if err := m.close(current, func() error { return m.finishDisposal(current, false) }); err != nil {
					m.reportTeardownFailure(current, err)
				}
			}()
		}
		// A disposed root's capacity pool is no longer reachable.
		m.rootsMu.lock()
		if entry, ok := m.rootPools[payload.Agent.ID()]; ok && entry.agent == payload.Agent {
			delete(m.rootPools, payload.Agent.ID())
		}
		m.rootsMu.unlock()
		return nil
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.EffectLabeled("subagents.manager()", func() cordis.Effect {
		return cordis.Effect{func() {
			_ = m.Drain()
			_ = scope.Dispose()
		}}
	}); err != nil {
		return nil, err
	}
	return m, nil
}

// activationOwnerPlugin is the empty plugin that creates the manager's
// structural owner scope (DSH `ctx.plugin(function activationOwner(){})`).
type activationOwnerPlugin struct{}

// Name implements cordis.Plugin.
func (*activationOwnerPlugin) Name() string { return "subagent-activation-owner" }

// Activate implements cordis.Plugin.
func (*activationOwnerPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

// residentOf reads one resident activation.
func (m *Manager) residentOf(id session.SessionID) *activation {
	m.residentMu.lock()
	defer m.residentMu.unlock()
	return m.resident[id]
}

// setResident installs one activation.
func (m *Manager) setResident(id session.SessionID, value *activation) {
	m.residentMu.lock()
	defer m.residentMu.unlock()
	m.resident[id] = value
}

// deleteResident removes one activation.
func (m *Manager) deleteResident(id session.SessionID) {
	m.residentMu.lock()
	defer m.residentMu.unlock()
	delete(m.resident, id)
}

// residents snapshots the resident activations.
func (m *Manager) residents() []*activation {
	m.residentMu.lock()
	defer m.residentMu.unlock()
	out := make([]*activation, 0, len(m.resident))
	for _, value := range m.resident {
		out = append(out, value)
	}
	return out
}

// agentsOf reads the live agent registry.
func (m *Manager) agentsOf() *agent.AgentRegistry {
	registry, _ := cordis.Get(m.ctx, agent.Key)
	return registry
}

// liveAgent resolves one exact live agent.
func (m *Manager) liveAgent(id session.SessionID) (agent.Agent, bool) {
	registry := m.agentsOf()
	if registry == nil {
		return nil, false
	}
	return registry.Get(id)
}

// Interrupt interrupts one live continuable child's current turn under the
// supplied authority.
func (m *Manager) Interrupt(targetSessionID session.SessionID, authority InterruptAuthority) error {
	if authority.Kind == AuthorityAncestor {
		caller := authority.Agent
		if live, ok := m.liveAgent(caller.ID()); !ok || live != caller {
			return NewSubagentError(
				"interrupting \""+string(targetSessionID)+"\" requires the exact live ancestor agent", CodeUnauthorized, nil)
		}
		if caller.ID() == targetSessionID {
			return NewSubagentError("agent \""+string(caller.ID())+"\" cannot interrupt itself", CodeUnauthorized, nil)
		}
	}
	current := m.residentOf(targetSessionID)
	if current == nil {
		return nil
	}
	if authority.Kind == AuthorityAncestor {
		root, err := m.rootOf(authority.Agent)
		if err != nil {
			return err
		}
		descendant := false
		for _, ancestor := range current.ancestors {
			if ancestor == authority.Agent.ID() {
				descendant = true
				break
			}
		}
		if root != current.root || !descendant {
			return NewSubagentError(
				"subagent \""+string(targetSessionID)+"\" is not a live descendant of agent \""+string(authority.Agent.ID())+"\"",
				CodeUnauthorized, nil)
		}
	}
	// Disposal already stopped the target with a whole-activation teardown; a
	// second cancel would be a redundant signal on a closing handle.
	if current.closingHandle() != nil {
		return nil
	}
	kind := "parent"
	if authority.Kind == AuthorityUser {
		kind = "user"
	}
	if current.kind == RegistrationLocal {
		_ = current.agentOf().Cancel(session.AgentCancelCause{Kind: kind}, &agent.CancelOptions{KeepInbox: true})
		return nil
	}
	current.controller.Abort(kind)
	// The settlement observer reports teardown failures.
	go func() { _ = m.dispose(current) }()
	return nil
}

// Drain closes admission, awaits every already-admitted materialization
// through publication or rollback, then disposes every agent in the subagent
// tree.
func (m *Manager) Drain() error {
	return m.beginDrain()()
}

// beginDrain closes global admission and aborts the in-flight materializations
// synchronously, returning the completion step. DSH's `drain()` sets
// `draining` before its first await, so a lifecycle listener observes the
// closed admission as soon as it calls drain; Go splits the two so a caller
// can keep that synchronous half exactly.
func (m *Manager) beginDrain() func() error {
	m.drainMu.lock()
	m.draining = true
	m.drainMu.unlock()
	m.matMu.lock()
	pendings := make([]*materialization, 0, len(m.materialized))
	for item := range m.materialized {
		pendings = append(pendings, item)
	}
	m.matMu.unlock()
	for _, pending := range pendings {
		pending.controller.Abort("manager")
	}
	return func() error {
		for _, pending := range pendings {
			<-pending.settled
		}
		return m.disposeRoots(m.residents(), "activation(s)")
	}
}

// WaitForTreeWork joins progressing subagent tree work for its root, leaving
// idle parked inboxes resident.
func (m *Manager) WaitForTreeWork(root agent.Agent) (bool, error) {
	if own, err := m.rootOf(root); err != nil || own != root {
		return false, nil
	}
	observed := false
	for {
		m.matMu.lock()
		pending := []*materialization{}
		for item := range m.materialized {
			if item.root == root {
				pending = append(pending, item)
			}
		}
		m.matMu.unlock()
		children := []*activation{}
		for _, item := range m.residents() {
			if item.root == root {
				children = append(children, item)
			}
		}
		for _, item := range children {
			if item.kind == RegistrationLocal {
				if item.agentOf().Status() != agent.StatusIdle {
					observed = true
				}
				_ = item.agentOf().WhenIdle(context.Background())
			}
		}
		var waits []chan struct{}
		for _, item := range pending {
			waits = append(waits, item.settled)
		}
		for _, item := range children {
			if item.kind == RegistrationExternal || item.closingHandle() != nil {
				waits = append(waits, settlementChan(item.result))
				continue
			}
			if item.agentOf().Status() != agent.StatusIdle {
				waits = append(waits, idleChan(context.Background(), item.agentOf()))
				continue
			}
			inbox := item.agentOf().Inbox()
			if item.failurePosition() == nil && (len(inbox.NextTurn()) > 0 || len(inbox.NextStep()) > 0) {
				continue
			}
			waits = append(waits, firstChan(settlementChan(item.result), item.pokeChan()))
		}
		if len(waits) > 0 {
			observed = true
			for _, wait := range waits {
				<-wait
			}
			continue
		}
		// A descendant can be published while whenIdle follows another child.
		m.matMu.lock()
		changed := false
		for item := range m.materialized {
			if item.root == root && !containsMaterialization(pending, item) {
				changed = true
				break
			}
		}
		m.matMu.unlock()
		if !changed {
			now := m.residents()
			for _, item := range now {
				if item.root == root && !containsActivation(children, item) {
					changed = true
					break
				}
			}
		}
		if changed {
			continue
		}
		return observed, nil
	}
}

// DrainDescendants stops every member of the selected subagent trees.
func (m *Manager) DrainDescendants(parents []agent.Agent) error {
	roots := map[session.SessionID]agent.Agent{}
	for _, root := range parents {
		if live, ok := m.liveAgent(root.ID()); !ok || live != root {
			continue
		}
		if own, err := m.rootOf(root); err != nil || own != root {
			continue
		}
		roots[root.ID()] = root
	}
	m.closingMu.lock()
	for _, root := range roots {
		m.closingRoots[root.ID()] = root
	}
	m.closingMu.unlock()
	m.matMu.lock()
	pending := []*materialization{}
	for item := range m.materialized {
		if _, ok := roots[item.root.ID()]; ok && item.root == roots[item.root.ID()] {
			pending = append(pending, item)
		}
	}
	m.matMu.unlock()
	for _, item := range pending {
		item.controller.Abort("manager")
	}
	targets := []*activation{}
	for _, item := range m.residents() {
		if root, ok := roots[item.root.ID()]; ok && item.root == root {
			targets = append(targets, item)
		}
	}
	disposal := make(chan error, 1)
	go func() { disposal <- m.disposeRoots(targets, "scoped activation(s)") }()
	disposeErr := <-disposal
	for _, item := range pending {
		<-item.settled
	}
	return disposeErr
}

// StartLocal starts one continuable background child and resolves at initial
// inbox acceptance.
func (m *Manager) StartLocal(
	spec ActivationSpec,
	prepare func(request ContinuableCreateRequest) (ContinuableCreateSpec, error),
) (*Activation, error) {
	parent := spec.Parent
	if err := m.assertAdmitting(parent); err != nil {
		return nil, err
	}
	ancestry, err := m.ancestryForChild(parent)
	if err != nil {
		return nil, err
	}
	reservation, err := m.reserveName(parent, spec.Name)
	if err != nil {
		return nil, err
	}
	defer reservation.Release()
	path := JoinAgentPath(m.pathOf(parent, ancestry.root), reservation.Name)
	return m.startLocalNamed(spec, prepare, ancestry, reservation, path)
}

// startLocalNamed creates one local child under a name reserved before any
// await.
func (m *Manager) startLocalNamed(
	spec ActivationSpec,
	prepare func(request ContinuableCreateRequest) (ContinuableCreateSpec, error),
	ancestry ancestryOf,
	reservation SiblingNameReservation,
	path *string,
) (*Activation, error) {
	parent := spec.Parent
	return trackStartup(m, ancestry.root, spec.Signal, func(signal context.Context) (*Activation, error) {
		var persistence sessionpersistence.SessionPersistence
		var hasPersistence bool
		if spec.Delivery == DeliveryCaller {
			persistence, hasPersistence = m.persistence()
		} else {
			var err error
			persistence, err = m.requirePersistence()
			if err != nil {
				return nil, err
			}
			hasPersistence = true
		}
		childID := spec.ChildID
		if childID == "" {
			childID = session.SessionID(crypto.RandomUUID())
		}
		if err := m.assertChildIDAvailable(childID); err != nil {
			return nil, err
		}
		childDepth, err := ResolveChildDepth(parent, spec.MaxDepth)
		if err != nil {
			return nil, err
		}
		agentOptions := ResolveChildAgentOptions(parent, spec.AgentOptions, childDepth)
		initialModel, err := requireInitialModel(&agentOptions)
		if err != nil {
			return nil, err
		}
		descriptor := SnapshotSubagentDescriptor(ContinuableDescriptorInput{
			Mode: DescriptorContinuable, Provider: spec.Provider, Label: spec.Label,
		})
		// Capture before the first await: a later parent switch belongs to the
		// parent's future, not to this child.
		delegatedPolicies := CaptureDelegatedPolicyOverrides(parent)
		if spec.AgentOptions != nil && (spec.AgentOptions.Provider != "" || spec.AgentOptions.Model != "" || spec.AgentOptions.ReasoningEffort != "") {
			if err := m.validateModelSelection(parent.Ctx(), initialModel, signal); err != nil {
				return nil, err
			}
		}
		cwd, err := m.resolveDirectory(spec.Cwd, parent, signal)
		if err != nil {
			return nil, err
		}
		prepared, err := prepare(ContinuableCreateRequest{SessionID: childID, Cwd: cwd, Parent: parent, Signal: signal})
		if err != nil {
			return nil, err
		}
		if err := aborted(signal); err != nil {
			return nil, err
		}
		if err := m.assertAdmitting(parent); err != nil {
			return nil, err
		}
		inheritedEventCount := session.SessionLogOffset(len(prepared.Seed))
		var established *activation
		accepted, err := m.locks.Run(childID, func() (any, error) {
			if err := aborted(signal); err != nil {
				return nil, err
			}
			if err := m.assertAdmitting(parent); err != nil {
				return nil, err
			}
			if err := m.assertChildIDAvailable(childID); err != nil {
				return nil, err
			}
			if spec.ChildID != "" && hasPersistence && persistence != nil {
				persisted, err := persistence.Stat(signal, childID)
				if err != nil {
					return nil, err
				}
				if err := aborted(signal); err != nil {
					return nil, err
				}
				if err := m.assertAdmitting(parent); err != nil {
					return nil, err
				}
				if err := m.assertChildIDAvailable(childID); err != nil {
					return nil, err
				}
				if persisted != nil {
					return nil, NewSubagentError("subagent \""+string(childID)+"\" already exists", CodeDuplicateChild, nil)
				}
			}
			created := &localCreate{
				parent:              parent,
				cwd:                 cwd,
				seed:                prepared.Seed,
				meta:                ChildSessionMeta(parent, childDepth, prepared.Seed != nil, spec.AgentPreset),
				inheritedEventCount: inheritedEventCount,
				delegatedPolicies:   delegatedPolicies,
				descriptor:          descriptor,
				initialModel:        initialModel,
			}
			current, err := m.materialize(materializeInputs{
				materializeBase: materializeBase{
					provider: spec.Provider, root: ancestry.root, ancestors: ancestry.ancestors,
					path: path, signal: signal, delivery: spec.Delivery,
				},
				kind: RegistrationLocal, childID: childID, create: created,
				agentOptions: agentOptions,
				composition:  ChildComposition{AgentPreset: spec.AgentPreset},
				outputSchema: spec.OutputSchema,
			})
			if err != nil {
				return nil, err
			}
			established = current
			child := current.agentOf()
			childHeader := child.Session().Header()
			task := CreateAgentMessage(parent, AgentAddress(m.pathOf(parent, ancestry.root), string(parent.ID())), spec.Prompt)
			content := textBlocksOfWithSource(task)
			if spec.Delivery != DeliveryCaller {
				var blocks []llm.ContentBlock
				blocks = append(blocks, task.Content...)
				content = textBlocksOfWithSource(llm.Message{Content: WithResultDeliveryGuidance(blocks)})
			}
			messageID, err := m.submitMaterialized(current, content, childDeliveryOptions{
				delivery: DeliveryQueue, source: task.Source, signal: signal,
				authorize: func() error { return m.assertAdmitting(parent) },
			}, ancestry.root, func() error {
				if err := m.assertAdmitting(parent); err != nil {
					return err
				}
				return EstablishCatalogChild(parent.Session(), childHeader, descriptor, reservation.Name)
			})
			if err != nil {
				return nil, err
			}
			return messageID, nil
		})
		if err != nil {
			return nil, err
		}
		receipt := m.receipt(established)
		switch value := accepted.(type) {
		case llm.MessageID:
			receipt.MessageID = value
		case string:
			receipt.MessageID = llm.MessageID(value)
		}
		return receipt, nil
	})
}

// StartExternal starts an external backend under activation ownership.
func (m *Manager) StartExternal(
	spec ActivationSpec,
	start func(request ResolvedStartRequest) (*Run, error),
) (*Activation, error) {
	parent := spec.Parent
	if err := m.assertAdmitting(parent); err != nil {
		return nil, err
	}
	ancestry, err := m.ancestryForChild(parent)
	if err != nil {
		return nil, err
	}
	if spec.Delivery == DeliveryCaller && spec.Name != "" {
		return nil, NewSubagentError(
			"agent names require a cataloged child; caller-delivered external runs are not cataloged",
			CodeUnsupportedCapability, nil)
	}
	// Only parent-delivered external runs enter the catalog, so only they hold
	// a name.
	var reservation *SiblingNameReservation
	if spec.Delivery == DeliveryParent {
		reserved, err := m.reserveName(parent, spec.Name)
		if err != nil {
			return nil, err
		}
		reservation = &reserved
		defer reserved.Release()
	}
	var name string
	if reservation != nil {
		name = reservation.Name
	}
	// Only a cataloged (parent-delivered) run holds a name and a path; a
	// caller-delivered external run is unnamed, so its path is absent and no
	// catalog fact is written for it.
	var path *string
	if reservation != nil {
		path = JoinAgentPath(m.pathOf(parent, ancestry.root), name)
	}
	return m.startExternalNamed(spec, start, ancestry, path)
}

// startExternalNamed starts one external execution, cataloging
// parent-delivered runs under their reserved name.
func (m *Manager) startExternalNamed(
	spec ActivationSpec,
	start func(request ResolvedStartRequest) (*Run, error),
	ancestry ancestryOf,
	path *string,
) (*Activation, error) {
	parent := spec.Parent
	return trackStartup(m, ancestry.root, spec.Signal, func(signal context.Context) (*Activation, error) {
		var current *activation
		cwd, err := m.resolveDirectory(spec.Cwd, parent, signal)
		if err != nil {
			return nil, err
		}
		request := ResolvedStartRequest{
			StartRequest: StartRequest{
				Cwd: spec.Cwd, AgentPreset: spec.AgentPreset, Label: spec.Label, Prompt: spec.Prompt,
				Parent: parent, Signal: signal, AgentOptions: spec.AgentOptions,
				OutputSchema: spec.OutputSchema, MaxDepth: spec.MaxDepth,
			},
			Cwd: cwd,
		}
		current, err = m.materialize(materializeInputs{
			materializeBase: materializeBase{
				provider: spec.Provider, root: ancestry.root, ancestors: ancestry.ancestors,
				path: path, signal: signal, delivery: spec.Delivery,
			},
			kind: RegistrationExternal,
			start: func(inner context.Context) (*Run, error) {
				request.Signal = inner
				return start(request)
			},
		})
		if err != nil {
			return nil, err
		}
		if err := m.assertAdmitting(parent); err != nil {
			m.rollbackOrWarn(current)
			return nil, err
		}
		if err := aborted(signal); err != nil {
			m.rollbackOrWarn(current)
			return nil, err
		}
		if path != nil {
			if err := EstablishExternalCatalogChild(parent.Session(), current.childID, spec.Label, *path, time.Now().UnixMilli()); err != nil {
				m.rollbackOrWarn(current)
				return nil, err
			}
		}
		m.accept(current)
		return m.receipt(current), nil
	})
}

// rollbackOrWarn disposes an activation whose admission failed.
func (m *Manager) rollbackOrWarn(current *activation) {
	if err := m.dispose(current); err != nil {
		m.ctx.Logger().Warn("subagent \""+string(current.childID)+"\" admission rollback failed: "+failureMessage(err), nil)
	}
}

// resolveDirectory captures the explicit or inherited directory while the
// parent still owns startup.
func (m *Manager) resolveDirectory(cwd string, parent agent.Agent, signal context.Context) (string, error) {
	if cwd != "" && filepath.IsAbs(cwd) {
		return cwd, nil
	}
	service, ok := cordis.Get(m.ctx, workingdirectory.Key)
	if !ok || service == nil {
		return "", NewSubagentError("local subagents require the working-directory service", CodeWorkingDirectoryUnavailable, nil)
	}
	base, err := service.Ensure(signal, parent)
	if err != nil {
		return "", err
	}
	relative := cwd
	if relative == "" {
		relative = "."
	}
	if err := aborted(signal); err != nil {
		return "", err
	}
	if filepath.IsAbs(relative) {
		return filepath.Clean(relative), nil
	}
	return filepath.Join(base, relative), nil
}

// ancestryOf is one child's creation ancestry.
type ancestryOf struct {
	root      agent.Agent
	ancestors []session.SessionID
}

// RootOf resolves the live subagent tree root from runtime ownership,
// independent of creator residency.
func (m *Manager) RootOf(caller agent.Agent) (agent.Agent, error) {
	if live, ok := m.liveAgent(caller.ID()); !ok || live != caller {
		return nil, NewSubagentError("subagent tree access requires the exact live caller", CodeUnauthorized, nil)
	}
	header := caller.Session().Header()
	var identity *IdentityProjection
	if m.host.identityOf != nil {
		identity = m.host.identityOf(caller.Session())
	}
	delegated := header.Origin == session.OriginSubagent || (identity != nil && caller.Session().IsOwnSeq(identity.Seq))
	current := m.residentOf(caller.ID())
	if current != nil && current.agentOf() == caller {
		if live, ok := m.liveAgent(current.root.ID()); ok && live == current.root {
			return current.root, nil
		}
	}
	if delegated || current != nil {
		return nil, NewSubagentError("agent has no active runtime owner", CodeUnauthorized, nil)
	}
	return caller, nil
}

// rootOf is the error-free RootOf used inside the manager's own paths.
func (m *Manager) rootOf(caller agent.Agent) (agent.Agent, error) { return m.RootOf(caller) }

// ancestryForChild captures creation ancestry separately from the root that
// owns the new instance.
func (m *Manager) ancestryForChild(creator agent.Agent) (ancestryOf, error) {
	root, err := m.rootOf(creator)
	if err != nil {
		return ancestryOf{}, err
	}
	ancestors := []session.SessionID{}
	if current := m.residentOf(creator.ID()); current != nil {
		ancestors = append(ancestors, current.ancestors...)
	}
	ancestors = append(ancestors, creator.ID())
	return ancestryOf{root: root, ancestors: ancestors}, nil
}

// reserveName claims a sibling name against the creator's committed catalog
// and in-flight siblings.
func (m *Manager) reserveName(parent agent.Agent, requested string) (SiblingNameReservation, error) {
	var catalog []CatalogEntry
	if m.host.catalogOf != nil {
		catalog = m.host.catalogOf(parent.Session())
	}
	return m.names.Reserve(parent, CatalogNames(catalog), requested)
}

// pathOf is the path of an exact live tree member: `""` for the root, nil for
// unnamed history.
func (m *Manager) pathOf(member, root agent.Agent) *string {
	if member == root {
		empty := ""
		return &empty
	}
	if current := m.residentOf(member.ID()); current != nil {
		return current.path
	}
	return nil
}

// NamesOf reports the model-facing names of a live member and its direct
// creator.
func (m *Manager) NamesOf(a agent.Agent) (MemberNames, error) {
	root, err := m.rootOf(a)
	if err != nil {
		return MemberNames{}, err
	}
	if root == a {
		return MemberNames{Self: ROOT_AGENT_NAME}, nil
	}
	// rootOf returns another root only for the caller's own resident
	// activation.
	current := m.residentOf(a.ID())
	if current == nil || len(current.ancestors) == 0 {
		return MemberNames{}, NewSubagentError("agent has no active runtime owner", CodeUnauthorized, nil)
	}
	parentID := current.ancestors[len(current.ancestors)-1]
	var parentPath *string
	if current.path == nil {
		if parentID == root.ID() {
			empty := ""
			parentPath = &empty
		} else if parent := m.residentOf(parentID); parent != nil {
			parentPath = parent.path
		}
	} else {
		previous := ParentAgentPath(*current.path)
		parentPath = &previous
	}
	return MemberNames{
		Self:   AgentAddress(current.path, string(a.ID())),
		Parent: AgentAddress(parentPath, string(parentID)),
	}, nil
}

// SendMessage delivers to another agent in the subagent tree, restoring only
// the target when absent.
func (m *Manager) SendMessage(
	sender agent.Agent,
	targetID session.SessionID,
	content []llm.ContentBlock,
	options SendMessageOptions,
) (llm.MessageID, error) {
	if err := aborted(options.Signal); err != nil {
		return "", err
	}
	root, err := m.rootOf(sender)
	if err != nil {
		return "", err
	}
	if sender.ID() == targetID {
		return "", NewSubagentError("send_message requires another agent in the subagent tree", CodeUnauthorized, nil)
	}
	if err := m.assertAdmitting(sender); err != nil {
		return "", err
	}
	message := CreateAgentMessage(sender, AgentAddress(m.pathOf(sender, root), string(sender.ID())), content)
	current := m.residentOf(sender.ID())
	return m.deliverToMember(root, targetID, message.Content, childDeliveryOptions{
		signal: options.Signal, delivery: DeliverySteer, source: message.Source,
		authorize: func() error { return m.assertAdmitting(sender) },
		onAccepted: func() {
			if current != nil && current.kind == RegistrationLocal && len(current.ancestors) > 0 &&
				current.ancestors[len(current.ancestors)-1] == targetID {
				current.setOmitClosingText(true)
			}
		},
	})
}

// creationAncestry is the verified live ancestry of one observed child.
type creationAncestry struct {
	root      agent.Agent
	ancestors []session.SessionID
	path      *string
}

// resolveCreationAncestry resolves the live owner through verified creation
// edges without activating ancestors.
func (m *Manager) resolveCreationAncestry(
	source *sessionquery.SessionObservation,
	signal context.Context,
	root agent.Agent,
) (creationAncestry, error) {
	ancestors := []session.SessionID{}
	names := []string{}
	seen := map[session.SessionID]struct{}{source.Header.ID: {}}
	header := source.Header
	inheritedEventCount := source.InheritedEventCount
	projections := source.Projections
	pathFromRoot := func() *string {
		var path *string
		empty := ""
		path = &empty
		for _, name := range names {
			path = JoinAgentPath(path, name)
		}
		return path
	}
	for {
		if err := aborted(signal); err != nil {
			return creationAncestry{}, err
		}
		parentID := header.ParentSession
		var identity *IdentityProjection
		if projections != nil {
			if value, ok := projections.Values[IdentityProjectionKey]; ok {
				identity, _ = value.(*IdentityProjection)
				if identity == nil {
					if concrete, ok := value.(IdentityProjection); ok {
						identity = &concrete
					}
				}
			}
		}
		if parentID == "" || identity == nil || session.SessionLogOffset(identity.Seq) < inheritedEventCount {
			break
		}
		if _, cycle := seen[parentID]; cycle {
			return creationAncestry{}, NewSubagentError("cyclic subagent creation ancestry", CodeUnauthorized, nil)
		}
		seen[parentID] = struct{}{}
		parent, err := m.observeContinuation(parentID, signal)
		if err != nil {
			return creationAncestry{}, err
		}
		entry, found, err := m.catalogEntryOf(parent, header.ID)
		parent.Dispose()
		if err != nil {
			return creationAncestry{}, err
		}
		if !found {
			return creationAncestry{}, NewSubagentError("subagent is absent from its creator catalog", CodeUnauthorized, nil)
		}
		ancestors = append([]session.SessionID{parentID}, ancestors...)
		names = append([]string{entry.Name}, names...)
		if root != nil && parentID == root.ID() {
			return creationAncestry{root: root, ancestors: ancestors, path: pathFromRoot()}, nil
		}
		header = parent.Header
		projections = parent.Projections
		inheritedEventCount = parent.InheritedEventCount
	}
	if root == nil && len(ancestors) > 0 && header.Origin != session.OriginSubagent {
		owner, ok := m.liveAgent(header.ID)
		if !ok || owner == nil {
			return creationAncestry{}, NewSubagentError("subagent tree root is not live", CodeContinuationUnavailable, nil)
		}
		if own, err := m.rootOf(owner); err != nil || own != owner {
			return creationAncestry{}, NewSubagentError("subagent tree root is not live", CodeContinuationUnavailable, nil)
		}
		return creationAncestry{root: owner, ancestors: ancestors, path: pathFromRoot()}, nil
	}
	return creationAncestry{}, NewSubagentError(
		"agent \""+string(source.Header.ID)+"\" is not a member of this subagent tree", CodeUnauthorized, nil)
}

// catalogEntryOf reads one parent's catalog row for a child.
func (m *Manager) catalogEntryOf(parent *sessionquery.SessionObservation, childID session.SessionID) (CatalogEntry, bool, error) {
	if parent.Projections == nil {
		return CatalogEntry{}, false, NewSubagentError(
			"listing subagents requires the registered subagentCatalog projection",
			CodeControlProjectionsUnavailable, nil)
	}
	entries, err := catalogEntriesOf(parent)
	if err != nil {
		return CatalogEntry{}, false, err
	}
	for _, entry := range entries {
		if entry.ID == childID {
			return entry, true, nil
		}
	}
	return CatalogEntry{}, false, nil
}

// DeliverPrompt delivers one host-authored prompt through the target's live
// subagent tree root.
func (m *Manager) DeliverPrompt(
	childID session.SessionID,
	content []llm.ContentBlock,
	options childDeliveryOptions,
) (llm.MessageID, error) {
	if err := aborted(options.signal); err != nil {
		return "", err
	}
	var root agent.Agent
	if current := m.residentOf(childID); current != nil {
		root = current.root
	}
	if root == nil {
		source, err := m.observeContinuation(childID, options.signal)
		if err != nil {
			return "", err
		}
		ancestry, err := m.resolveCreationAncestry(source, options.signal, nil)
		source.Dispose()
		if err != nil {
			return "", err
		}
		root = ancestry.root
	}
	return m.deliverToMember(root, childID, content, options)
}

// SelectModel records a child's next selection without running it or changing
// user defaults.
func (m *Manager) SelectModel(
	childID session.SessionID,
	selection agent.ModelSelection,
	authority InterruptAuthority,
	signal context.Context,
) (agent.ModelSelection, error) {
	if err := aborted(signal); err != nil {
		return agent.ModelSelection{}, err
	}
	selected := selection
	var root agent.Agent
	var ancestors []session.SessionID
	if current := m.residentOf(childID); current != nil {
		root = current.root
		ancestors = current.ancestors
	} else {
		source, err := m.observeContinuation(childID, signal)
		if err != nil {
			return agent.ModelSelection{}, err
		}
		ancestry, err := m.resolveCreationAncestry(source, signal, nil)
		source.Dispose()
		if err != nil {
			return agent.ModelSelection{}, err
		}
		root = ancestry.root
		ancestors = ancestry.ancestors
	}
	if err := m.authorizeSelection(childID, root, ancestors, authority); err != nil {
		return agent.ModelSelection{}, err
	}
	return trackStartup(m, root, signal, func(signal context.Context) (agent.ModelSelection, error) {
		for {
			result, err := m.locks.Run(childID, func() (any, error) {
				if err := aborted(signal); err != nil {
					return nil, err
				}
				if err := m.authorizeSelection(childID, root, ancestors, authority); err != nil {
					return nil, err
				}
				current := m.residentOf(childID)
				if current == nil {
					if err := m.validateModelSelection(m.ctx, selected, signal); err != nil {
						return nil, err
					}
					restored, err := m.restoreTarget(root, childID, signal, &selected)
					if err != nil {
						return nil, err
					}
					if err := m.selectWhileMaintained(restored, selected, root, authority); err != nil {
						return nil, err
					}
					return selected, nil
				}
				if current.root != root {
					return nil, NewSubagentError("target belongs to another subagent tree", CodeUnauthorized, nil)
				}
				if _, err := requireLocalActivation(current); err != nil {
					return nil, err
				}
				if err := m.validateModelSelection(m.ctx, selected, signal); err != nil {
					return nil, err
				}
				if err := aborted(signal); err != nil {
					return nil, err
				}
				if err := m.authorizeSelection(childID, root, current.ancestors, authority); err != nil {
					return nil, err
				}
				if current.closingHandle() != nil {
					return current.closingHandle(), nil
				}
				if err := m.recordSelection(current.agentOf(), selected); err != nil {
					return nil, err
				}
				return selected, nil
			})
			if err != nil {
				return agent.ModelSelection{}, err
			}
			switch value := result.(type) {
			case agent.ModelSelection:
				return value, nil
			case *closeHandle:
				_ = value.wait()
			}
		}
	})
}

// authorizeSelection rechecks exact caller identities after asynchronous
// validation and storage work.
func (m *Manager) authorizeSelection(
	childID session.SessionID,
	root agent.Agent,
	ancestors []session.SessionID,
	authority InterruptAuthority,
) error {
	if err := m.assertAdmitting(root); err != nil {
		return err
	}
	if authority.Kind == AuthorityUser {
		return nil
	}
	caller := authority.Agent
	descendant := false
	for _, ancestor := range ancestors {
		if ancestor == caller.ID() {
			descendant = true
			break
		}
	}
	if caller.ID() == childID || !descendant {
		return NewSubagentError("subagent \""+string(childID)+"\" is not a descendant of the selecting agent", CodeUnauthorized, nil)
	}
	if own, err := m.rootOf(caller); err != nil || own != root {
		return NewSubagentError("subagent \""+string(childID)+"\" is not a descendant of the selecting agent", CodeUnauthorized, nil)
	}
	return m.assertAdmitting(caller)
}

// validateModelSelection validates a choice without persisting
// adapter-defaulted controls; LLM failures keep their class and code.
func (m *Manager) validateModelSelection(ctx cordis.Context, selection agent.ModelSelection, signal context.Context) error {
	runtime, ok := cordis.Get(ctx, llm.Key)
	if !ok || runtime == nil {
		return NewSubagentError("cannot validate the selected subagent model because the LLM service is unavailable", CodeModelUnavailable, nil)
	}
	_, err := runtime.ResolveCallConfig(signal, llm.LlmCallConfig{
		Provider:        selection.Provider,
		Model:           selection.Model,
		LlmCallControls: llm.LlmCallControls{ReasoningEffort: selection.ReasoningEffort},
	})
	if err != nil {
		if abortErr := aborted(signal); abortErr != nil {
			return abortErr
		}
		return err
	}
	return nil
}

// selectWhileMaintained records a choice through a maintenance restoration and
// begins its release from the idle phase it owns.
func (m *Manager) selectWhileMaintained(
	current *activation,
	selection agent.ModelSelection,
	root agent.Agent,
	authority InterruptAuthority,
) error {
	var closed *closeHandle
	closeOnce := func() *closeHandle {
		if closed == nil {
			closed = newCloseHandle()
			go func() { closed.settle(m.close(current, func() error { return m.finishDisposal(current, false) })) }()
		}
		return closed
	}
	defer func() {
		if err := closeOnce().wait(); err != nil {
			// The selection outcome is already settled; release failure is
			// reported separately.
			m.reportTeardownFailure(current, err)
		}
	}()
	child := current.agentOf()
	// DSH separates the two failure kinds: `agent.runMaintenance` rejects only
	// when another activity already owns the idle phase (input arrived while
	// the child was restored), while a failure inside the task propagates
	// through the awaited maintenance promise and keeps its own class. The Go
	// call returns one error for both, so the task records whether it ran.
	claimed := false
	_, err := child.RunMaintenance(func(context.Context) (any, error) {
		claimed = true
		// Begin release while this task owns the idle phase; the outer defer
		// observes its outcome.
		defer func() { _ = closeOnce() }()
		if err := m.authorizeSelection(current.childID, root, current.ancestors, authority); err != nil {
			return nil, err
		}
		return nil, m.recordSelection(child, selection)
	})
	if err != nil {
		if !claimed {
			// Restoration ends its own maintenance first, so a wake requested
			// during `agent/created` starts a turn.
			return NewSubagentError(
				"subagent \""+string(current.childID)+"\" received input while restored for model selection; continue it before changing its model",
				CodeContinuationUnavailable, err)
		}
		return err
	}
	return nil
}

// recordSelection appends a choice through the child's live Session and
// confirms it in the durable log.
func (m *Manager) recordSelection(target agent.Agent, selection agent.ModelSelection) error {
	persistence, err := m.requirePersistence()
	if err != nil {
		return err
	}
	sess := target.Session()
	before := sess.Seq()
	if err := target.Model().Select(selection); err != nil {
		return m.selectionPersistenceFailure(target.ID(), err)
	}
	// DSH is single-threaded, so the choice it appends is always the next
	// event; the Go loop can commit its own events from another goroutine in
	// between, so the recorded position is resolved by identity. A repeated
	// choice appends nothing and keeps DSH's `seq - 1` receipt position.
	appended := false
	recordedSeq := before
	for _, event := range sess.SnapshotEvents(before, sess.Seq()) {
		if event.Type != agent.EventModelSelection || !selectionEquals(event.Data, selection) {
			continue
		}
		appended = true
		recordedSeq = session.SessionLogOffset(event.Seq)
	}
	if !appended {
		recordedSeq = session.SessionLogOffset(sess.Seq()) - 1
	}
	sessions, ok := cordis.Get(m.ctx, session.Key)
	if !ok || sessions == nil {
		return m.selectionPersistenceFailure(target.ID(), fmt.Errorf("no Session durability listener participated"))
	}
	flushed, err := sessions.Flush(context.Background(), sess)
	if err != nil || !flushed {
		if err == nil {
			err = fmt.Errorf("no Session durability listener participated")
		}
		return m.selectionPersistenceFailure(target.ID(), err)
	}
	handle, err := persistence.Open(context.Background(), target.ID(), sessionpersistence.AccessRead)
	if err != nil {
		return m.selectionPersistenceFailure(target.ID(), err)
	}
	defer handle.Close()
	read, err := handle.Read(context.Background(), int(recordedSeq), 1)
	if err != nil {
		return m.selectionPersistenceFailure(target.ID(), err)
	}
	if !reflect.DeepEqual(handle.Header(), sess.Header()) {
		return m.selectionPersistenceFailure(target.ID(), fmt.Errorf("the recorded selection is not present in the durable child log"))
	}
	if len(read.Events) == 0 || read.Events[0].Seq != session.SessionSeq(recordedSeq) {
		return m.selectionPersistenceFailure(target.ID(), fmt.Errorf("the recorded selection is not present in the durable child log"))
	}
	if appended {
		event := read.Events[0]
		if event.Type != agent.EventModelSelection {
			return m.selectionPersistenceFailure(target.ID(), fmt.Errorf("the recorded selection is not present in the durable child log"))
		}
		if !selectionEquals(event.Data, selection) {
			return m.selectionPersistenceFailure(target.ID(), fmt.Errorf("the recorded selection is not present in the durable child log"))
		}
	}
	return nil
}

// selectionEquals compares one logged `model/selection` payload with a
// selection.
func selectionEquals(data any, selection agent.ModelSelection) bool {
	encoded, err := json.Marshal(data)
	if err != nil {
		return false
	}
	var decoded agent.ModelSelection
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		return false
	}
	return decoded.Provider == selection.Provider && decoded.Model == selection.Model &&
		decoded.ReasoningEffort == selection.ReasoningEffort
}

// selectionPersistenceFailure preserves an uncertain durable outcome instead
// of reporting that no change occurred.
func (m *Manager) selectionPersistenceFailure(childID session.SessionID, err error) error {
	return NewSubagentError(
		"model selection for subagent \""+string(childID)+"\" may have changed, but persistence could not be confirmed; reload its state before retrying",
		CodePersistenceUnconfirmed, err)
}

// deliver admits local input synchronously before any teardown can begin.
func (m *Manager) deliver(current *activation, message llm.Message, delivery Delivery) error {
	if current.closingHandle() != nil || current.maintenance {
		return NewSubagentError("subagent activation is being disposed; the message was not accepted", CodeActivationClosing, nil)
	}
	local, err := requireLocalActivation(current)
	if err != nil {
		return err
	}
	if local.structured != nil && !local.structured.AcceptsInput() {
		return NewSubagentError("subagent is submitting or has submitted its structured result; the message was not accepted", CodeInputClosed, nil)
	}
	if delivery == DeliverySteer {
		return local.agentOf().Steer(message)
	}
	return local.agentOf().Followup(message)
}

// assertChildIDAvailable rejects one child identity already owned by a live
// Agent or Session.
func (m *Manager) assertChildIDAvailable(childID session.SessionID) error {
	if m.residentOf(childID) != nil {
		return NewSubagentError("subagent \""+string(childID)+"\" already exists", CodeDuplicateChild, nil)
	}
	if live, ok := m.liveAgent(childID); ok && live != nil {
		return NewSubagentError("subagent \""+string(childID)+"\" already exists", CodeDuplicateChild, nil)
	}
	if sessions, ok := cordis.Get(m.ctx, session.Key); ok && sessions != nil {
		if _, live := sessions.Get(childID); live {
			return NewSubagentError("subagent \""+string(childID)+"\" already exists", CodeDuplicateChild, nil)
		}
	}
	return nil
}

// sendWaking applies activation admission to a resident parent before
// delivering input.
func (m *Manager) sendWaking(parent agent.Agent, message llm.Message, delivery Delivery) error {
	current := m.residentOf(parent.ID())
	if current != nil && current.agentOf() == parent {
		defer func() { m.wake(current) }()
		return m.deliver(current, message, delivery)
	}
	if delivery == DeliverySteer {
		return parent.Steer(message)
	}
	return parent.Followup(message)
}

// assertAdmitting rejects new work from closing members or subagent trees.
//
// A caller that is no longer the exact live Agent fails this check the way DSH
// does: `closingTeardownFor` resolves the caller's tree root through
// `RootOf`, which requires the live identity, and that failure propagates as
// UNAUTHORIZED instead of being read as "not closing" (a start listener may
// replace the parent before publication).
func (m *Manager) assertAdmitting(a agent.Agent) error {
	closing, isManager, closingRoot, err := m.closingTeardownFor(a)
	if err != nil {
		return err
	}
	if !closing {
		if current := m.residentOf(a.ID()); current != nil && current.closingHandle() != nil {
			return NewSubagentError("subagent \""+string(a.ID())+"\" is closing", CodeActivationClosing, nil)
		}
		return nil
	}
	if isManager {
		return NewSubagentError("subagents are draining; the operation was not admitted", CodeDraining, nil)
	}
	return NewSubagentError(
		"subagent tree \""+string(closingRoot.ID())+"\" is draining; the operation was not admitted", CodeDraining, nil)
}

// closingTeardownFor returns the subagent tree teardown that closed admission
// for this exact Agent. A caller that is not its exact live Agent is reported
// as an error: the tree root cannot be resolved for it, exactly as DSH's
// `rootOf` throws inside its own `closingTeardownFor`.
func (m *Manager) closingTeardownFor(a agent.Agent) (bool, bool, agent.Agent, error) {
	m.drainMu.lock()
	draining := m.draining
	m.drainMu.unlock()
	if draining {
		return true, true, nil, nil
	}
	root, err := m.rootOf(a)
	if err != nil {
		return false, false, nil, err
	}
	m.closingMu.lock()
	closing, ok := m.closingRoots[root.ID()]
	m.closingMu.unlock()
	if ok && closing == root {
		return true, false, root, nil
	}
	return false, false, nil, nil
}

// CapacityOf observes the shared capacity of a live tree member.
func (m *Manager) CapacityOf(caller agent.Agent) (Capacity, error) {
	root, err := m.rootOf(caller)
	if err != nil {
		return Capacity{}, err
	}
	m.rootsMu.lock()
	running := 0
	if entry, ok := m.rootPools[root.ID()]; ok && entry.agent == root {
		running = entry.pool.Size()
	}
	m.rootsMu.unlock()
	return Capacity{Running: running, Limit: m.maxActive()}, nil
}

// rootPool shares one capacity pool across every instance in a subagent tree.
func (m *Manager) rootPool(parent agent.Agent) *ActivationPool {
	m.rootsMu.lock()
	defer m.rootsMu.unlock()
	if entry, ok := m.rootPools[parent.ID()]; ok && entry.agent == parent {
		return entry.pool
	}
	pool := NewActivationPool()
	m.rootPools[parent.ID()] = &poolEntry{agent: parent, pool: pool}
	return pool
}

// materialize creates or resumes one child Agent and publishes its activation.
func (m *Manager) materialize(inputs materializeInputs) (*activation, error) {
	if err := m.assertAdmitting(inputs.root); err != nil {
		return nil, err
	}
	if err := aborted(inputs.signal); err != nil {
		return nil, err
	}
	// Maintenance runs no work, so it does not compete for execution capacity.
	releaseSlot := func() {}
	if inputs.kind == RegistrationLocal && inputs.maintenance {
		releaseSlot = func() {}
	} else {
		pool := m.rootPool(inputs.root)
		release, err := pool.Reserve(m.maxActive())
		if err != nil {
			return nil, err
		}
		releaseSlot = release
	}
	current, err := m.materializeTracked(inputs, releaseSlot)
	if err != nil {
		releaseSlot()
		return nil, err
	}
	return current, nil
}

// trackStartup keeps subagent tree shutdown and host waits joined to
// preparation, publication, and rollback.
func trackStartup[T any](m *Manager, root agent.Agent, signal context.Context, start func(context.Context) (T, error)) (T, error) {
	var zero T
	if err := m.assertAdmitting(root); err != nil {
		return zero, err
	}
	if err := aborted(signal); err != nil {
		return zero, err
	}
	combined, cancel := context.WithCancelCause(signal)
	if signal == nil {
		combined, cancel = context.WithCancelCause(context.Background())
	}
	controller := &abortController{ctx: combined, cancel: cancel}
	item := &materialization{root: root, settled: make(chan struct{}), controller: controller}
	m.matMu.lock()
	m.materialized[item] = struct{}{}
	m.matMu.unlock()
	// The tracking cleanup must run even when the operation panics, so a
	// failed startup cannot leave Drain waiting on an unsettled materialization.
	defer func() {
		m.matMu.lock()
		delete(m.materialized, item)
		m.matMu.unlock()
		close(item.settled)
		cancel(nil)
	}()
	value, err := start(combined)
	if err != nil {
		if NewSubagentErrorCodeIs(err, CodeCancelled) {
			if admitErr := m.assertAdmitting(root); admitErr != nil {
				err = admitErr
			}
		}
	}
	return value, err
}

// NewSubagentErrorCodeIs reports whether err carries the given subagent code.
func NewSubagentErrorCodeIs(err error, code string) bool {
	typed, ok := SubagentErrorOf(err)
	return ok && typed.Code == code
}

// dispose stops and releases one activation through its memoized close
// transaction.
func (m *Manager) dispose(current *activation) error {
	return m.close(current, func() error { return m.finishDisposal(current, true) })
}

// close closes admission synchronously and shares one release, including
// startup rollback.
func (m *Manager) close(current *activation, release func() error) error {
	handle := newCloseHandle()
	if !current.beginClose(handle) {
		return current.closingHandle().wait()
	}
	go handle.settle(release())
	return handle.wait()
}

// disposeRoots disposes independent roots and reports every branch failure
// after all settle.
func (m *Manager) disposeRoots(roots []*activation, failureSubject string) error {
	var failures []error
	for _, current := range roots {
		if err := m.dispose(current); err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) == 0 {
		return nil
	}
	message := fmt.Sprintf("subagent teardown failed for %d %s: ", len(failures), failureSubject)
	for i, failure := range failures {
		if i > 0 {
			message += "; "
		}
		message += failureMessage(failure)
	}
	return NewSubagentError(message, CodeActivationTeardownFailed, nil)
}

// failureMessage renders only the safe outer message from execution or
// teardown failures.
func failureMessage(err error) string {
	if err == nil {
		return "unknown teardown failure"
	}
	return err.Error()
}

// materializeTracked performs one tracked materialization through publication
// or rollback.
func (m *Manager) materializeTracked(inputs materializeInputs, releaseSlot func()) (*activation, error) {
	if err := aborted(inputs.signal); err != nil {
		return nil, err
	}
	var local *activation
	var resourceKind string
	var run *Run
	var controller *abortController
	var handle *agent.AgentHandle
	var structured *structuredAttachment
	output := &AssistantOutputFold{}
	if inputs.kind == RegistrationExternal {
		// DSH's external resource owns a controller detached from the caller
		// signal and keeps a startup-only listener (`cancelStartup`, removed in
		// the finally block): a caller that stops waiting cancels only startup,
		// never accepted work.
		controller = newAbortController(context.Background())
		stopStartup := func() bool { return false }
		if inputs.signal != nil {
			stopStartup = context.AfterFunc(inputs.signal, func() {
				controller.AbortWith(context.Cause(inputs.signal))
			})
		}
		started, err := inputs.start(controller.Signal())
		stopStartup()
		if inputs.signal != nil && inputs.signal.Err() != nil {
			// The abort may have raced the removal: keep the startup decision
			// authoritative (only the first cause wins).
			controller.AbortWith(context.Cause(inputs.signal))
		}
		if err != nil {
			return nil, err
		}
		run = started
		resourceKind = RegistrationExternal
		if err := m.assertChildIDAvailable(run.ID); err != nil {
			_ = run.Dispose()
			return nil, err
		}
	} else {
		create := inputs.create
		setup := func(childCtx cordis.Context, child agent.Agent) (agent.AgentSetupCommit, error) {
			// Only fresh creation appends the descriptor and delegated policy
			// after the inherited marker; a cold resume replays those
			// persisted events.
			if inputs.composition.AgentPreset != "" {
				if err := ApplyChildComposition(childCtx, create.parentOrNil(), inputs.composition); err != nil {
					return nil, err
				}
			}
			if create != nil {
				if inputs.composition.AgentPreset != "" {
					if _, err := child.Session().Append(agentpresetregistry.SelectedEventType, map[string]any{
						"agentPreset": inputs.composition.AgentPreset,
					}, nil); err != nil {
						return nil, err
					}
				}
				if _, err := child.Session().Append(EventDescriptor, create.descriptor, nil); err != nil {
					return nil, err
				}
				if err := child.Model().Select(create.initialModel); err != nil {
					return nil, err
				}
				if err := AppendDelegatedPolicyOverrides(child.Session(), create.delegatedPolicies); err != nil {
					return nil, err
				}
				directory, ok := cordis.Get(childCtx, workingdirectory.Key)
				if !ok || directory == nil {
					return nil, NewSubagentError("local subagents require the working-directory service", CodeWorkingDirectoryUnavailable, nil)
				}
				if _, err := directory.Set(inputs.signal, child, create.cwd); err != nil {
					return nil, err
				}
			}
			if inputs.composition.AgentPreset == "" {
				if err := ApplyChildComposition(childCtx, create.parentOrNil(), inputs.composition); err != nil {
					return nil, err
				}
			}
			if inputs.outputSchema != nil {
				toolsService, ok := cordis.Get(childCtx, tools.Key)
				if !ok || toolsService == nil {
					return nil, NewSubagentError("structured subagents require the tools service", CodeWorkingDirectoryUnavailable, nil)
				}
				prompt, ok := cordis.Get(childCtx, systemprompt.Key)
				if !ok || prompt == nil {
					return nil, NewSubagentError("structured subagents require the system-prompt service", CodeWorkingDirectoryUnavailable, nil)
				}
				attached, err := attachStructuredRuntime(childCtx, toolsService, prompt, inputs.outputSchema, func() bool {
					inbox := child.Inbox()
					return len(inbox.NextStep()) == 0 && len(inbox.NextTurn()) == 0
				})
				if err != nil {
					return nil, err
				}
				structured = attached
			}
			return nil, nil
		}
		registry := m.agentsOf()
		if registry == nil {
			return nil, NewSubagentError("continuable subagents require the agents service", CodeContinuationUnavailable, nil)
		}
		var created *agent.AgentHandle
		var err error
		if create == nil {
			created, err = registry.Resume(m.ownerCtx, agent.ResumeAgentOptions{
				ResumeSessionID: inputs.childID,
				AgentOptions:    &inputs.agentOptions,
				Signal:          inputs.signal,
				Setup:           setup,
			})
		} else {
			options := agent.CreateAgentOptions{
				SessionID:           inputs.childID,
				Meta:                &create.meta,
				InheritedEventCount: &create.inheritedEventCount,
				AgentOptions:        &inputs.agentOptions,
				Signal:              inputs.signal,
				Setup:               setup,
			}
			if create.seed != nil {
				options.Seed = create.seed
				options.ParentSource = &agent.ParentSource{SessionID: create.parent.ID(), EndSeq: session.SessionLogOffset(len(create.seed))}
			}
			created, err = registry.Create(m.ownerCtx, options)
		}
		if err != nil {
			return nil, err
		}
		handle = created
		resourceKind = RegistrationLocal
	}
	childID := inputs.childID
	if resourceKind == RegistrationExternal {
		childID = run.ID
	} else {
		childID = handle.Agent.ID()
	}
	current := &activation{
		releaseSlot: releaseSlot,
		childID:     childID,
		runID:       RunID(crypto.RandomUUID()),
		provider:    inputs.provider,
		kind:        resourceKind,
		root:        inputs.root,
		ancestors:   inputs.ancestors,
		path:        inputs.path,
		delivery:    inputs.delivery,
		result:      NewResultFuture(),
		maintenance: inputs.kind == RegistrationLocal && inputs.maintenance,
		handle:      handle,
		output:      output,
		structured:  structured,
		run:         run,
		controller:  controller,
	}
	if current.delivery == "" {
		current.delivery = DeliveryParent
	}
	current.poke = make(chan struct{})
	_ = local
	m.setResident(childID, current)
	if err := m.assertAdmitting(inputs.root); err != nil {
		_ = m.rollbackUnpublished(current, err)
		return nil, err
	}
	if err := aborted(inputs.signal); err != nil {
		_ = m.rollbackUnpublished(current, err)
		return nil, err
	}
	wakeSettlement := func() { m.wake(current) }
	if current.kind == RegistrationLocal {
		child := current.agentOf()
		observeLocalFailure(current, wakeSettlement)
		if _, err := agent.OnInboxInserted(child.Ctx(), func(agent.InboxInsertedPayload) error {
			wakeSettlement()
			return nil
		}); err != nil {
			_ = m.rollbackUnpublished(current, err)
			return nil, err
		}
		if _, err := agent.OnInboxClaimed(child.Ctx(), func(agent.InboxClaimedPayload) error {
			// Claimed input means the closing text may report work the child's
			// last message to its parent did not.
			current.setOmitClosingText(false)
			wakeSettlement()
			return nil
		}); err != nil {
			_ = m.rollbackUnpublished(current, err)
			return nil, err
		}
		if _, err := agent.OnInboxDiscarded(child.Ctx(), func(agent.InboxDiscardedPayload) error {
			wakeSettlement()
			return nil
		}); err != nil {
			_ = m.rollbackUnpublished(current, err)
			return nil, err
		}
		// A tool call logged after the message also voids it; logged calls
		// cannot be skipped by tool policy.
		if _, err := child.Ctx().On(session.EventSessionEvent, func(args []cordis.Value) cordis.EventResult {
			_, event, ok := sessionEventArgs(args)
			if ok && event.Type == session.EventToolCall {
				current.setOmitClosingText(false)
			}
			return cordis.Continue()
		}); err != nil {
			_ = m.rollbackUnpublished(current, err)
			return nil, err
		}
	}
	// Listeners may read the resident Agent or drain it immediately. Publish
	// after residency and inbox listeners, as the last rollback-protected step.
	if !current.maintenance {
		m.host.emitLifecycle(EventStart, m.runInfo(current), inputs.root)
	}
	return current, nil
}

// parentOrNil reads the creating parent (nil during target-only restoration).
func (c *localCreate) parentOrNil() agent.Agent {
	if c == nil {
		return nil
	}
	return c.parent
}

// runInfo is the identity shared by one residency epoch's start/end pair,
// including cold resumes.
func (m *Manager) runInfo(current *activation) RunInfo {
	var parentSessionID session.SessionID
	if len(current.ancestors) > 0 {
		parentSessionID = current.ancestors[len(current.ancestors)-1]
	}
	return RunInfo{
		RunID: current.runID, Provider: current.provider, ParentSessionID: parentSessionID,
		ID: current.childID, Local: current.kind == RegistrationLocal,
	}
}

// accept records acceptance and begins settlement observation before returning
// the receipt.
func (m *Manager) accept(current *activation) {
	current.markAccepted()
	if current.kind == RegistrationLocal {
		go m.watchLocalSettlement(current)
		return
	}
	// Settlement observation must not block the receipt: DSH attaches a
	// `then` to the run result and returns immediately, so a slow external
	// backend still lets its caller proceed with the activation.
	finish := func() error { return m.close(current, func() error { return m.finishDisposal(current, false) }) }
	go func() {
		_, _ = current.run.Result.Wait(context.Background())
		if err := finish(); err != nil {
			m.reportTeardownFailure(current, err)
		}
	}()
}

// rollbackUnpublished releases an activation whose start edge was not
// published.
func (m *Manager) rollbackUnpublished(current *activation, cause error) error {
	return m.close(current, func() error {
		if current.kind == RegistrationLocal {
			if current.handle != nil {
				_ = current.handle.Dispose()
			}
		} else if current.run != nil {
			_ = current.run.Dispose()
		}
		m.deleteResident(current.childID)
		current.releaseSlot()
		current.result.Reject(cause)
		return nil
	})
}

// wake lets a settlement watcher re-check residency after relevant state
// changes.
func (m *Manager) wake(current *activation) {
	if current.kind == RegistrationExternal {
		return
	}
	current.rotatePoke()
}

// watchLocalSettlement follows one activation to natural settlement.
func (m *Manager) watchLocalSettlement(current *activation) {
	for {
		observation := current.pokeChan()
		_ = current.agentOf().WhenIdle(context.Background())
		if current.closingHandle() != nil {
			return
		}
		readiness, err := m.locks.Run(current.childID, func() (any, error) {
			return m.settlementState(current, observation), nil
		})
		if err != nil {
			return
		}
		state := readiness.(string)
		if state == "closed" {
			return
		}
		if state == "retry" {
			continue
		}
		if state == "wait" {
			<-observation
			continue
		}
		finalSeq := current.agentOf().Session().Seq()
		m.flushFinalState(current)
		attempt, err := m.locks.Run(current.childID, func() (any, error) {
			if m.settlementState(current, observation) != "ready" {
				return m.settlementState(current, observation), nil
			}
			if current.agentOf().Session().Seq() != finalSeq {
				return "retry", nil
			}
			handle := newCloseHandle()
			_, maintenanceErr := current.agentOf().RunMaintenance(func(context.Context) (any, error) {
				// The close must start inside the maintenance window but its
				// blocking release has to run on its own goroutine: evaluating
				// it here would wait for teardown while still owning the idle
				// phase.
				go func() { handle.settle(m.close(current, func() error { return m.finishDisposal(current, false) })) }()
				return nil, nil
			})
			if maintenanceErr != nil {
				// Another activity already owns the Agent's idle phase.
				return "retry", nil
			}
			return handle, nil
		})
		if err != nil {
			return
		}
		if state, ok := attempt.(string); ok {
			if state == "closed" {
				return
			}
			continue
		}
		if handle, ok := attempt.(*closeHandle); ok {
			if err := handle.wait(); err != nil {
				m.reportTeardownFailure(current, err)
			}
		}
		return
	}
}

// settlementState checks pending input before closing admission.
func (m *Manager) settlementState(current *activation, observation chan struct{}) string {
	if current.closingHandle() != nil {
		return "closed"
	}
	if current.pokeChan() != observation {
		return "retry"
	}
	inbox := current.agentOf().Inbox()
	if current.failurePosition() == nil && (len(inbox.NextTurn()) > 0 || len(inbox.NextStep()) > 0) {
		return "wait"
	}
	return "ready"
}

// reportTeardownFailure reports disposal failure once after the natural
// settlement observer finishes.
func (m *Manager) reportTeardownFailure(current *activation, err error) {
	m.ctx.Logger().Warn("subagent \""+string(current.childID)+"\" activation teardown failed: "+failureMessage(err), nil)
}

// finishDisposal stops and releases one instance without affecting its
// creation descendants.
func (m *Manager) finishDisposal(current *activation, stop bool) error {
	m.wake(current)
	childID := current.childID
	var failures []*SubagentError
	result := Result{StopReason: StopError}
	var resultFailure error
	var hasResultFailure bool
	var externalDisposal chan error
	child := current.agentOf()
	detail := func(err error) string {
		if child == nil {
			return failureMessage(err)
		}
		return llm.ErrorChain(err)
	}
	if current.kind == RegistrationExternal {
		if stop {
			current.controller.Abort("parent")
			// Some backends settle their result only when disposal begins.
			externalDisposal = make(chan error, 1)
			go func() { externalDisposal <- current.run.Dispose() }()
		}
		value, err := current.run.Result.Wait(context.Background())
		if err != nil {
			hasResultFailure, resultFailure = true, err
			failures = append(failures, NewSubagentError(
				"subagent \""+string(childID)+"\" activation teardown failed: "+detail(err),
				CodeActivationTeardownFailed, err))
		} else {
			result = value
		}
	} else {
		if stop {
			_ = current.agentOf().Cancel(session.AgentCancelCause{Kind: "parent"}, nil)
			_ = current.agentOf().WhenIdle(context.Background())
			m.flushFinalState(current)
		}
		value, err := captureLocalResult(current)
		if err != nil {
			hasResultFailure, resultFailure = true, err
			failures = append(failures, NewSubagentError(
				"subagent \""+string(childID)+"\" activation teardown failed: "+detail(err),
				CodeActivationTeardownFailed, err))
		} else {
			result = value
		}
	}
	if current.kind == RegistrationLocal {
		if current.handle != nil {
			if err := current.handle.Dispose(); err != nil {
				failures = append(failures, NewSubagentError(
					"subagent \""+string(childID)+"\" activation handle disposal failed: "+detail(err),
					CodeActivationTeardownFailed, err))
			}
		}
	} else {
		if externalDisposal != nil {
			if err := <-externalDisposal; err != nil {
				failures = append(failures, NewSubagentError(
					"subagent \""+string(childID)+"\" activation handle disposal failed: "+detail(err),
					CodeActivationTeardownFailed, err))
			}
		} else if err := current.run.Dispose(); err != nil {
			failures = append(failures, NewSubagentError(
				"subagent \""+string(childID)+"\" activation handle disposal failed: "+detail(err),
				CodeActivationTeardownFailed, err))
		}
	}
	var failure *SubagentError
	switch {
	case len(failures) == 1:
		failure = failures[0]
	case len(failures) > 1:
		message := "subagent \"" + string(childID) + "\" activation teardown failed at " + itoa(len(failures)) + " boundaries: "
		for i, item := range failures {
			if i > 0 {
				message += "; "
			}
			message += detail(item)
		}
		failure = NewSubagentError(message, CodeActivationTeardownFailed, nil)
	}
	if failure != nil && result.StopReason == StopCompleted && child != nil {
		inbox := child.Inbox()
		if len(inbox.NextStep()) > 0 || len(inbox.NextTurn()) > 0 {
			result.StopReason = StopError
		}
	}
	m.deleteResident(childID)
	current.releaseSlot()
	terminal := result
	if failure != nil {
		terminal = Result{StopReason: StopError}
	}
	m.notifySettlement(current, result)
	// The sole end publication follows resource release and parent
	// notification, before result delivery.
	if !current.maintenance {
		info := RunEndInfo{RunInfo: m.runInfo(current), StopReason: terminal.StopReason}
		if len(terminal.Output) > 0 {
			info.LastAssistantMessage = terminal.Output
		}
		m.host.emitLifecycle(EventEnd, info, current.root)
	}
	if !hasResultFailure {
		current.result.Resolve(result)
	} else {
		current.result.Reject(resultFailure)
	}
	if failure != nil {
		return failure
	}
	return nil
}

// notifySettlement delivers the captured execution result to the durable
// direct parent after cleanup.
func (m *Manager) notifySettlement(current *activation, terminal Result) {
	if !current.isAccepted() || current.delivery == DeliveryCaller {
		return
	}
	if len(current.ancestors) == 0 {
		return
	}
	parentID := current.ancestors[len(current.ancestors)-1]
	parent, ok := m.liveAgent(parentID)
	if !ok || parent == nil {
		return
	}
	if parent.Ctx().Fiber().State() != cordis.Active {
		return
	}
	if root, err := m.rootOf(parent); err != nil || root != current.root {
		return
	}
	message := CreateSettlementMessage(
		current.childID, AgentAddress(current.path, string(current.childID)), terminal,
		current.kind == RegistrationLocal, current.kind == RegistrationLocal && current.omitsClosingText(),
	)
	// DSH wraps this whole path in try/catch and reports a failed root lookup
	// as a warning, so an unauthorized notice is dropped, not fatal.
	closing, _, _, err := m.closingTeardownFor(parent)
	if err != nil {
		m.ctx.Logger().Warn(
			"subagent \""+string(current.childID)+"\" settlement notice was not delivered to its parent: "+
				llm.ErrorChain(err), nil)
		return
	}
	if closing {
		_ = parent.Inject(message)
		return
	}
	delivery := DeliveryQueue
	if parent.Status() != agent.StatusIdle {
		delivery = DeliverySteer
	}
	if err := m.sendWaking(parent, message, delivery); err != nil {
		m.ctx.Logger().Warn(
			"subagent \""+string(current.childID)+"\" settlement notice was not delivered to its parent: "+llm.ErrorChain(err), nil)
	}
}

// flushFinalState requests a best-effort final session flush before closing
// natural-settlement admission.
func (m *Manager) flushFinalState(current *activation) {
	sessions, ok := cordis.Get(m.ctx, session.Key)
	if !ok || sessions == nil {
		return
	}
	if _, err := sessions.Flush(context.Background(), current.agentOf().Session()); err != nil {
		m.ctx.Logger().Warn(
			"subagent \""+string(current.childID)+"\" best-effort final session flush failed; "+
				"the persisted state may be unavailable or stale on resume: "+llm.ErrorChain(err), nil)
	}
}

// receipt returns capabilities bound to an exact activation instead of a
// future same-id instance.
func (m *Manager) receipt(current *activation) *Activation {
	return &Activation{
		ChildID: current.childID,
		Name:    AgentAddress(current.path, string(current.childID)),
		Result:  current.result,
		Dispose: func() error { return m.dispose(current) },
	}
}

// deliverToMember serializes target restoration and inbox admission; closure
// is awaited outside the lock.
func (m *Manager) deliverToMember(
	root agent.Agent,
	childID session.SessionID,
	content []llm.ContentBlock,
	options childDeliveryOptions,
) (llm.MessageID, error) {
	for {
		if err := m.assertAdmitting(root); err != nil {
			return "", err
		}
		if err := aborted(options.signal); err != nil {
			return "", err
		}
		result, err := m.locks.Run(childID, func() (any, error) {
			if childID == root.ID() {
				if llm.ContentHasImage(content) {
					if err := m.assertImageCapable(root, options.signal); err != nil {
						return nil, err
					}
				}
				if err := aborted(options.signal); err != nil {
					return nil, err
				}
				if options.authorize != nil {
					if err := options.authorize(); err != nil {
						return nil, err
					}
				}
				if err := m.assertAdmitting(root); err != nil {
					return nil, err
				}
				message := llm.CreateUserMessage(content, options.source)
				if err := m.sendWaking(root, message, options.delivery); err != nil {
					return nil, err
				}
				if options.onAccepted != nil {
					options.onAccepted()
				}
				return message.ID, nil
			}
			current := m.residentOf(childID)
			if current == nil {
				restored, err := m.restoreTarget(root, childID, options.signal, nil)
				if err != nil {
					return nil, err
				}
				return m.submitMaterialized(restored, content, options, root, nil)
			}
			if current.root != root {
				return nil, NewSubagentError("target belongs to another subagent tree", CodeUnauthorized, nil)
			}
			if _, err := requireLocalActivation(current); err != nil {
				return nil, err
			}
			if current.closingHandle() == nil && llm.ContentHasImage(content) {
				if err := m.assertImageCapable(current.agentOf(), options.signal); err != nil {
					return nil, err
				}
			}
			if current.closingHandle() != nil {
				return current.closingHandle(), nil
			}
			return m.submitAdmitted(current, content, options, root)
		})
		if err != nil {
			return "", err
		}
		switch value := result.(type) {
		case llm.MessageID:
			return value, nil
		case *closeHandle:
			_ = value.wait()
		}
	}
}

// observeContinuation reads continuation history, preserving cancellation and
// reporting unavailable storage.
func (m *Manager) observeContinuation(childID session.SessionID, signal context.Context) (*sessionquery.SessionObservation, error) {
	engine, err := m.requireSessionQuery()
	if err != nil {
		return nil, err
	}
	observation, err := engine.ObserveSession(childID, sessionquery.SessionObservationOptions{Signal: signal})
	if err != nil {
		if abortErr := aborted(signal); abortErr != nil {
			return nil, abortErr
		}
		return nil, NewSubagentError("subagent \""+string(childID)+"\" is unavailable", CodeNotResumable, err)
	}
	return observation, nil
}

// restoreTarget reconstructs only the target under its subagent tree root.
func (m *Manager) restoreTarget(
	root agent.Agent,
	childID session.SessionID,
	signal context.Context,
	maintenanceSelection *agent.ModelSelection,
) (*activation, error) {
	return trackStartup(m, root, signal, func(signal context.Context) (*activation, error) {
		source, err := m.observeContinuation(childID, signal)
		if err != nil {
			return nil, err
		}
		defer source.Dispose()
		if err := m.assertAdmitting(root); err != nil {
			return nil, err
		}
		ownEvents := eventsFrom(source.Events(), source.InheritedEventCount)
		descriptor, foldErr := FoldSubagentDescriptor(ownEvents)
		if foldErr != nil {
			return nil, NewSubagentError(
				"subagent \""+string(childID)+"\" has a corrupt continuation descriptor and cannot be resumed; choose a different target",
				CodeNotResumable, foldErr)
		}
		if descriptor == nil || descriptor.Mode != DescriptorContinuable {
			return nil, NewSubagentError(
				"subagent \""+string(childID)+"\" has no supported continuation state and cannot be resumed; choose a different target",
				CodeNotResumable, nil)
		}
		ancestry, err := m.resolveCreationAncestry(source, signal, root)
		if err != nil {
			return nil, err
		}
		// Releasing a maintenance restoration cancels queued input, so leave
		// pending input to an execution.
		if maintenanceSelection != nil && source.Projections != nil {
			if pending, ok := source.Projections.Values[agent.InboxProjectionKey]; ok {
				if state, ok := inboxSizes(pending); ok && state > 0 {
					return nil, NewSubagentError(
						"subagent \""+string(childID)+"\" has pending input; continue it before changing its model",
						CodeContinuationUnavailable, nil)
				}
			}
		}
		var recorded *agent.ModelSelection
		if source.Projections != nil {
			if value, ok := source.Projections.Values[agent.ModelSelectionProjectionKey]; ok {
				switch projection := value.(type) {
				case *agent.ModelSelectionProjection:
					if projection != nil {
						recorded = projection.Next
					}
				case agent.ModelSelectionProjection:
					recorded = projection.Next
				}
			}
		}
		agentOptions, err := restorationOptions(*descriptor, recorded, maintenanceSelection)
		if err != nil {
			return nil, err
		}
		var projectedPreset *string
		if source.Projections != nil {
			if value, ok := source.Projections.Values[agentpresetregistry.ProjectionKey]; ok {
				switch preset := value.(type) {
				case string:
					if preset != "" {
						projectedPreset = &preset
					}
				case *string:
					projectedPreset = preset
				}
			}
		}
		hasPresetEvent := false
		for _, event := range source.Events() {
			if event.Type == agentpresetregistry.SelectedEventType {
				hasPresetEvent = true
				break
			}
		}
		if projectedPreset == nil && hasPresetEvent {
			return nil, NewSubagentError("subagent \""+string(childID)+"\" has no agent preset projection for restoration", CodeNotResumable, nil)
		}
		agentPreset := source.Header.AgentPreset
		if projectedPreset != nil {
			agentPreset = *projectedPreset
		}
		current, err := m.materialize(materializeInputs{
			materializeBase: materializeBase{
				provider: descriptor.Provider, root: root, ancestors: ancestry.ancestors,
				path: ancestry.path, signal: signal,
			},
			kind:         RegistrationLocal,
			childID:      childID,
			agentOptions: *agentOptions,
			composition: ChildComposition{
				AgentPreset: agentPreset,
				Persona:     descriptor.Persona,
				ToolFilter:  descriptor.ToolFilter,
			},
			maintenance: maintenanceSelection != nil,
		})
		if err != nil {
			if abortErr := aborted(signal); abortErr != nil {
				return nil, abortErr
			}
			if typed, ok := SubagentErrorOf(err); ok {
				return nil, typed
			}
			return nil, NewSubagentError("subagent \""+string(childID)+"\" is unavailable", CodeNotResumable, err)
		}
		return current, nil
	})
}

// submitMaterialized admits a materialized child, commits its creation fact,
// and releases it on failure.
func (m *Manager) submitMaterialized(
	current *activation,
	content []llm.ContentBlock,
	options childDeliveryOptions,
	parent agent.Agent,
	commit func() error,
) (llm.MessageID, error) {
	if llm.ContentHasImage(content) {
		if err := m.assertImageCapable(current.agentOf(), options.signal); err != nil {
			_ = m.disposeQuietly(current)
			return "", err
		}
		if current.closingHandle() != nil {
			_ = m.disposeQuietly(current)
			return "", NewSubagentError("subagent \""+string(current.childID)+"\" is closing", CodeActivationClosing, nil)
		}
	}
	messageID, err := m.submitAdmitted(current, content, options, parent)
	if err != nil {
		_ = m.disposeQuietly(current)
		return "", err
	}
	if commit != nil {
		if err := commit(); err != nil {
			_ = m.disposeQuietly(current)
			return "", err
		}
	}
	m.accept(current)
	return messageID, nil
}

// disposeQuietly disposes an activation, logging a secondary failure.
func (m *Manager) disposeQuietly(current *activation) error {
	err := m.dispose(current)
	if err != nil {
		m.ctx.Logger().Warn("subagent continuation: disposal after admission or catalog append failure also failed: "+err.Error(), nil)
	}
	return err
}

// submitAdmitted builds and submits one message across the final synchronous
// admission cutoff.
func (m *Manager) submitAdmitted(
	current *activation,
	content []llm.ContentBlock,
	options childDeliveryOptions,
	parent agent.Agent,
) (llm.MessageID, error) {
	message := llm.CreateUserMessage(content, options.source)
	if err := aborted(options.signal); err != nil {
		return "", err
	}
	if options.authorize != nil {
		if err := options.authorize(); err != nil {
			return "", err
		}
	}
	if err := m.assertAdmitting(parent); err != nil {
		return "", err
	}
	defer func() { m.wake(current) }()
	if err := m.deliver(current, message, options.delivery); err != nil {
		return "", err
	}
	if options.onAccepted != nil {
		options.onAccepted()
	}
	return message.ID, nil
}

// assertImageCapable refuses image content for the selection held through
// inbox admission.
func (m *Manager) assertImageCapable(a agent.Agent, signal context.Context) error {
	selection := a.Model().Current()
	if selection == nil {
		return nil
	}
	runtime, ok := cordis.Get(m.ctx, llm.Key)
	if !ok || runtime == nil {
		return nil
	}
	info, err := runtime.ResolveModelInfo(signal, selection.Provider, selection.Model)
	if err != nil {
		return err
	}
	if info.InputModalities != nil && !hasModality(info.InputModalities, "image") {
		return NewSubagentError("Model \""+selection.Model+"\" does not support image input.", CodeModelDoesNotSupportImages, nil)
	}
	return nil
}

// hasModality reports whether the modality list advertises one modality.
func hasModality(modalities []llm.ModelModality, want llm.ModelModality) bool {
	for _, modality := range modalities {
		if modality == want {
			return true
		}
	}
	return false
}

// persistence reads the optional Session persistence backend.
func (m *Manager) persistence() (sessionpersistence.SessionPersistence, bool) {
	value, ok := cordis.Get(m.ctx, sessionpersistence.Key)
	if !ok || value == nil {
		return nil, false
	}
	return value, true
}

// requirePersistence resolves the persistence service continuable children
// require, or fails loud.
func (m *Manager) requirePersistence() (sessionpersistence.SessionPersistence, error) {
	value, ok := m.persistence()
	if !ok {
		return nil, NewSubagentError(
			"continuable subagents require session persistence (load a dsh-session-persistence backend)",
			CodePersistenceUnavailable, nil)
	}
	return value, nil
}

// requireSessionQuery resolves the Session query service used for cold child
// observations.
func (m *Manager) requireSessionQuery() (*sessionquery.SessionQueryEngine, error) {
	value, ok := cordis.Get(m.ctx, sessionquery.Key)
	if !ok || value == nil {
		return nil, NewSubagentError(
			"continuable subagents require session query (load @deepseek-ai/dsh-session-query)",
			CodeContinuationUnavailable, nil)
	}
	return value, nil
}

// inboxSizes reads the pending message count from an `inbox` projection value.
func inboxSizes(value any) (int, bool) {
	switch state := value.(type) {
	case *agent.InboxState:
		if state == nil {
			return 0, true
		}
		return len(state.NextTurn) + len(state.NextStep), true
	case agent.InboxState:
		return len(state.NextTurn) + len(state.NextStep), true
	}
	return 0, false
}

// eventsFrom drops the inherited prefix from one event list.
func eventsFrom(events []session.SessionEvent, inherited session.SessionLogOffset) []session.SessionEvent {
	if int(inherited) >= len(events) {
		return nil
	}
	return events[inherited:]
}

// textBlocksOfWithSource keeps the message's content (the fold keeps every
// block) and its source.
func textBlocksOfWithSource(message llm.Message) []llm.ContentBlock {
	blocks := make([]llm.ContentBlock, len(message.Content))
	copy(blocks, message.Content)
	return blocks
}

// containsMaterialization reports whether the list contains the item.
func containsMaterialization(list []*materialization, item *materialization) bool {
	for _, candidate := range list {
		if candidate == item {
			return true
		}
	}
	return false
}

// containsActivation reports whether the list contains the item.
func containsActivation(list []*activation, item *activation) bool {
	for _, candidate := range list {
		if candidate == item {
			return true
		}
	}
	return false
}

// settlementChan waits for one result future to settle.
func settlementChan(future *ResultFuture) chan struct{} {
	out := make(chan struct{})
	go func() {
		_, _ = future.Wait(context.Background())
		close(out)
	}()
	return out
}

// idleChan waits for one agent to become idle.
func idleChan(c context.Context, a agent.Agent) chan struct{} {
	out := make(chan struct{})
	go func() {
		_ = a.WhenIdle(c)
		close(out)
	}()
	return out
}

// firstChan returns a channel closed when either input closes.
func firstChan(chans ...chan struct{}) chan struct{} {
	out := make(chan struct{})
	for _, ch := range chans {
		go func(ch chan struct{}) {
			<-ch
			select {
			case <-out:
			default:
				close(out)
			}
		}(ch)
	}
	return out
}
