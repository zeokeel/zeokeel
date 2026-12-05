// Port of DSH packages/api/remote-access/src/index.ts.
//
// Host method-level access control. The Gateway asks Decide before it
// dispatches a non-owner call or forwards an event to a non-owner Peer; list
// methods filter items through Allows; every Peer reads its own access
// snapshot, first from the index and then from Follow. Business packages
// register one policy per non-owner principal kind.

package remoteaccess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

// ServiceName is the Cordis service key (`ctx.remoteAccess`), also the
// Remote namespace. It is gateway.RemoteAccessServiceName.
const ServiceName = gateway.RemoteAccessServiceName

// Key resolves the access service; the Gateway resolves the same entry
// through gateway.RemoteAccessKey.
var Key = cordis.NewServiceKey[*RemoteAccessService](ServiceName)

// followAction is the snapshot endpoint every Peer may read for itself.
const followAction = "remoteAccess/follow"

var (
	allow        = RemoteAccessDecision{Kind: "allow"}
	noAllow      = RemoteAccessDecision{Kind: "deny", Reason: "no-allow"}
	policyFailed = RemoteAccessDecision{Kind: "deny", Reason: "policy-failed"}
	ownerFrame   = OwnerBaseline{Type: "baseline", Owner: true}
)

type policyEntry struct {
	kind   string
	policy RemoteAccessPolicy
}

type evaluationKind int

const (
	evalAllow evaluationKind = iota
	evalRefuse
	evalFailed
)

type evaluation struct {
	kind    evaluationKind
	refusal *RemoteAccessDecision
}

// accessFollower is one open non-owner snapshot generation; changes coalesce
// until its reader wakes.
type accessFollower struct {
	principal Principal
	wake      chan struct{}
}

func (f *accessFollower) touch() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// changed waits until the generation is stale (true) or cancelled (false).
func (f *accessFollower) changed(signal context.Context) bool {
	select {
	case <-f.wake:
		return signal.Err() == nil
	case <-signal.Done():
		return false
	}
}

// Plugin mounts the access service and its `remoteAccess/follow` method.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return "api-remote-access" }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	service, err := New(ctx)
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, service); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, methods...)
	return err
}

// RemoteAccessService is the registry of access policies, the Gateway's
// access decisions, list filtering, and the per-Peer access snapshot.
type RemoteAccessService struct {
	ctx cordis.Context

	mu        sync.Mutex
	policies  map[string]*policyEntry
	reported  map[*policyEntry]bool
	followers map[*accessFollower]bool

	lifetime context.Context
	cancel   context.CancelFunc
}

var _ gateway.RemoteAccess = (*RemoteAccessService)(nil)

// remoteAccessRowOrder places the page baseline row last in the index
// injection table (DSH row order; see webserver.IndexInjection.Order).
const remoteAccessRowOrder = 1

// New builds the service owned by ctx: its snapshot generations end when ctx
// unloads, and every index the webServer renders carries the page Peer's
// baseline under RemoteAccessSnapshotKey.
func New(ctx cordis.Context) (*RemoteAccessService, error) {
	lifetime, cancel := context.WithCancel(context.Background())
	s := &RemoteAccessService{
		ctx: ctx, policies: map[string]*policyEntry{}, reported: map[*policyEntry]bool{},
		followers: map[*accessFollower]bool{}, lifetime: lifetime, cancel: cancel,
	}
	if _, err := ctx.EffectLabeled("remoteAccess: snapshot generations", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(cancel)}
	}); err != nil {
		cancel()
		return nil, err
	}
	if _, err := ctx.Inject([]string{webserver.ServiceName}, func(webCtx cordis.Context) error {
		_, err := webserver.OnIndexInject(webCtx, func(table *webserver.IndexInjectionTable, peer webserver.PeerScope) {
			principal := protocol.OwnerPrincipal()
			if peer != nil {
				principal = peer.Principal()
			}
			// The page's baseline lands after every other injected row: that is
			// where DSH's row falls (its listener runs after the client module
			// registry's boot rows, whose last row is `__DSH_BOOT__`), while this
			// port's row activates earlier (D26 entry order). See
			// webserver.IndexInjection.Order.
			table.Push(webserver.OrderedGlobalRow(RemoteAccessSnapshotKey, s.SnapshotFor(principal), remoteAccessRowOrder))
		})
		return err
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// RegisterPolicy registers the policy of one non-owner principal kind in
// owner's fiber; open snapshots are recomputed on registration and removal.
func (s *RemoteAccessService) RegisterPolicy(owner cordis.Context, kind string, policy RemoteAccessPolicy) (func(), error) {
	s.mu.Lock()
	_, exists := s.policies[kind]
	s.mu.Unlock()
	if exists {
		return nil, fmt.Errorf("remote access: principal kind %s already has a policy", jsonQuote(kind))
	}
	entry := &policyEntry{kind: kind, policy: policy}
	disposer, err := owner.EffectLabeled(fmt.Sprintf("remoteAccess.registerPolicy(%s)", jsonQuote(kind)), func() cordis.Effect {
		s.mu.Lock()
		s.policies[kind] = entry
		s.mu.Unlock()
		s.Invalidate(nil)
		return cordis.Effect{cordis.CleanupOf(func() {
			s.mu.Lock()
			if s.policies[kind] == entry {
				delete(s.policies, kind)
			}
			s.mu.Unlock()
			s.Invalidate(nil)
		})}
	})
	if err != nil {
		return nil, err
	}
	return func() { disposer.Dispose() }, nil
}

// Invalidate reports that the bindings or condition answers for principal
// (nil: every principal) may have changed; open snapshots re-push, and the
// next failure of each policy is logged again.
func (s *RemoteAccessService) Invalidate(principal *Principal) {
	s.mu.Lock()
	s.reported = map[*policyEntry]bool{}
	var touched []*accessFollower
	for follower := range s.followers {
		if principal == nil || follower.principal == *principal {
			touched = append(touched, follower)
		}
	}
	s.mu.Unlock()
	for _, follower := range touched {
		follower.touch()
	}
}

func (s *RemoteAccessService) policy(kind string) *policyEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.policies[kind]
}

// Decide is Gateway-only: decide one request whose resources the Gateway
// resolved. The owner is allowed, and so is `remoteAccess/follow`.
func (s *RemoteAccessService) Decide(request RemoteAccessRequest) RemoteAccessDecision {
	if request.Principal.Kind == protocol.PrincipalOwner || request.Action == followAction {
		return allow
	}
	entry := s.policy(request.Principal.Kind)
	if entry == nil {
		return noAllow
	}
	bindings, ok := s.bindingsOf(entry, request.Principal, request.Action)
	if !ok {
		return policyFailed
	}
	for _, resource := range request.Resources {
		result := s.evaluate(entry, bindings, request.Action, resource, request.Args)
		switch result.kind {
		case evalAllow:
			continue
		case evalFailed:
			return policyFailed
		default:
			if result.refusal != nil {
				return *result.refusal
			}
			return s.explain(entry, request)
		}
	}
	return allow
}

// Allows filters items inside a Remote method: true for the owner and
// outside a Remote call (nil invocation); otherwise whether the invocation's
// endpoint action is allowed on resource without call arguments.
func (s *RemoteAccessService) Allows(invocation *gateway.Invocation, resource RemoteAccessResource) bool {
	principal := protocol.PrincipalOf(invocation)
	if invocation == nil || principal == nil {
		return true
	}
	action := invocation.Request.Namespace + "/" + invocation.Request.Method
	entry := s.policy(principal.Kind)
	if entry == nil {
		return false
	}
	bindings, ok := s.bindingsOf(entry, *principal, action)
	return ok && s.evaluate(entry, bindings, action, resource, nil).kind == evalAllow
}

// SnapshotFor is the baseline a page opens with before its snapshot stream
// connects: the owner baseline for the owner, otherwise the current grants.
func (s *RemoteAccessService) SnapshotFor(principal Principal) RemoteAccessFrame {
	if principal.Kind == protocol.PrincipalOwner {
		return ownerFrame
	}
	return Baseline{Type: "baseline", Owner: false, Grants: s.grantsFor(principal)}
}

// Follow streams the calling Peer's access snapshot (`remoteAccess/follow`):
// one baseline, then `upsert`/`remove` frames after each change. The owner
// receives only `{ owner: true }`. The generation ends when the call is
// cancelled or this service unloads.
func (s *RemoteAccessService) Follow(invocation *gateway.Invocation, yield func(RemoteAccessFrame) error) error {
	signal := context.Background()
	if invocation != nil && invocation.Signal != nil {
		signal = invocation.Signal
	}
	if err := context.Cause(signal); err != nil {
		return err
	}
	generation, stop := context.WithCancel(signal)
	defer stop()
	go func() {
		select {
		case <-s.lifetime.Done():
			stop()
		case <-generation.Done():
		}
	}()
	principal := protocol.PrincipalOf(invocation)
	if principal == nil {
		if err := yield(s.SnapshotFor(protocol.OwnerPrincipal())); err != nil {
			return err
		}
		<-generation.Done()
		return nil
	}
	follower := &accessFollower{principal: *principal, wake: make(chan struct{}, 1)}
	s.mu.Lock()
	s.followers[follower] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.followers, follower)
		s.mu.Unlock()
	}()
	sent := s.grantsFor(*principal)
	if err := yield(Baseline{Type: "baseline", Owner: false, Grants: sent}); err != nil {
		return err
	}
	for follower.changed(generation) {
		next := s.grantsFor(*principal)
		previous := sent
		sent = next
		for _, grant := range next {
			before := findGrant(previous, grant.Resource)
			if before == nil || !sameActions(before.Actions, grant.Actions) {
				if err := yield(Upsert{Type: "upsert", Grant: grant}); err != nil {
					return err
				}
			}
		}
		for _, grant := range previous {
			if findGrant(next, grant.Resource) == nil {
				if err := yield(Remove{Type: "remove", Resource: grant.Resource}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// bindingsOf is one Bindings() call; false after a logged failure.
func (s *RemoteAccessService) bindingsOf(entry *policyEntry, principal Principal, purpose string) (bindings []RemoteAccessBinding, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			s.report(entry, "list bindings for "+purpose, panicError(r))
			bindings, ok = nil, false
		}
	}()
	bindings, err := entry.policy.Bindings(principal)
	if err != nil {
		// A policy failure is contained to this question, so one faulty
		// rule cannot break a shared event stream.
		s.report(entry, "list bindings for "+purpose, err)
		return nil, false
	}
	return bindings, true
}

// evaluate finds a binding on resource whose role lists action and whose
// condition, if any, allows.
func (s *RemoteAccessService) evaluate(entry *policyEntry, bindings []RemoteAccessBinding, action string, resource RemoteAccessResource, args map[string]any) evaluation {
	var refusal *RemoteAccessDecision
	for _, binding := range bindings {
		if binding.Resource != resource || binding.Role == nil || !contains(binding.Role.Actions, action) {
			continue
		}
		if binding.Condition == nil {
			return evaluation{kind: evalAllow}
		}
		decision, err := callCondition(binding.Condition, ConditionRequest{Action: action, Resource: resource, Args: args})
		if err != nil {
			s.report(entry, "evaluate a condition for "+action, err)
			return evaluation{kind: evalFailed}
		}
		if decision.Kind == "allow" {
			return evaluation{kind: evalAllow}
		}
		if refusal == nil {
			d := decision
			refusal = &d
		}
	}
	return evaluation{kind: evalRefuse, refusal: refusal}
}

func callCondition(condition RemoteAccessCondition, request ConditionRequest) (decision RemoteAccessDecision, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = panicError(r)
		}
	}()
	return condition(request)
}

// explain is the refusal reason Explain names, else `no-allow`;
// `policy-failed` when it fails.
func (s *RemoteAccessService) explain(entry *policyEntry, request RemoteAccessRequest) (decision RemoteAccessDecision) {
	explainer, ok := entry.policy.(RemoteAccessExplainer)
	if !ok {
		return noAllow
	}
	defer func() {
		if r := recover(); r != nil {
			s.report(entry, "explain a refusal of "+request.Action, panicError(r))
			decision = policyFailed
		}
	}()
	reason, err := explainer.Explain(request)
	if err != nil {
		s.report(entry, "explain a refusal of "+request.Action, err)
		return policyFailed
	}
	if reason == "" {
		return noAllow
	}
	return RemoteAccessDecision{Kind: "deny", Reason: reason}
}

// grantsFor is one grant per bound resource, in first-binding order: the
// endpoint actions Decide would allow there without call arguments. Event
// actions stay out of the snapshot.
func (s *RemoteAccessService) grantsFor(principal Principal) []RemoteAccessGrant {
	grants := []RemoteAccessGrant{}
	entry := s.policy(principal.Kind)
	if entry == nil {
		return grants
	}
	bindings, ok := s.bindingsOf(entry, principal, "a snapshot")
	if !ok {
		return grants
	}
	var seen []RemoteAccessResource
	for _, binding := range bindings {
		resource := binding.Resource
		if containsResource(seen, resource) {
			continue
		}
		seen = append(seen, resource)
		var candidates []string
		for _, other := range bindings {
			if other.Resource != resource || other.Role == nil {
				continue
			}
			for _, action := range other.Role.Actions {
				if !strings.HasPrefix(action, "event:") && !contains(candidates, action) {
					candidates = append(candidates, action)
				}
			}
		}
		actions := []string{}
		for _, action := range candidates {
			if s.evaluate(entry, bindings, action, resource, nil).kind == evalAllow {
				actions = append(actions, action)
			}
		}
		sort.Strings(actions)
		if len(actions) > 0 {
			grants = append(grants, RemoteAccessGrant{Resource: resource, Actions: actions})
		}
	}
	return grants
}

// report logs a policy failure once per policy until the next Invalidate.
func (s *RemoteAccessService) report(entry *policyEntry, action string, err error) {
	s.mu.Lock()
	if s.reported[entry] {
		s.mu.Unlock()
		return
	}
	s.reported[entry] = true
	s.mu.Unlock()
	logger := s.ctx.Logger()
	logger.Warn(fmt.Sprintf("remote access: the %s policy failed to %s; its further failures are not logged until access state changes", jsonQuote(entry.kind), action), nil)
	logger.Warn(err.Error(), nil)
}

func findGrant(grants []RemoteAccessGrant, resource RemoteAccessResource) *RemoteAccessGrant {
	for i := range grants {
		if grants[i].Resource == resource {
			return &grants[i]
		}
	}
	return nil
}

func sameActions(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func containsResource(list []RemoteAccessResource, value RemoteAccessResource) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func panicError(r any) error {
	if err, ok := r.(error); ok {
		return err
	}
	return errors.New(fmt.Sprint(r))
}

func jsonQuote(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

// remoteAccessOf resolves the service owning one invocation of this
// package. The Gateway already refused the call when the service is absent.
func remoteAccessOf(inv *gateway.Invocation) *RemoteAccessService {
	return gateway.MustReceiver[*RemoteAccessService](inv)
}

// service is the option every method here carries: the Cordis key checked
// (and resolved) at call time.
var service = gateway.WithService(ServiceName)

// Methods is this package's static Remote surface, declared at package
// load (see packages/api/gateway/static.go).
var methods = []gateway.Method{
	gateway.Stream(ServiceName, "follow", func(inv *gateway.Invocation, _ struct{}, yield func(RemoteAccessFrame) error) error {
		return remoteAccessOf(inv).Follow(inv, yield)
	}, gateway.WithService(ServiceName), gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, methods...) }
