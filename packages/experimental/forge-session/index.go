// Port of DSH packages/experimental/forge-session/src/index.ts.
//
// Session-scoped change request bindings. The `forgeChangeRequests` projection
// derives them from the results of the creation and reference commands that
// forge providers register through `RegisterCommands`, from `git push` results,
// and from `plugin:forge-session/binding` records. After each push result, and
// when a caller reports the branch a Session works on, the service looks up open
// change requests whose head is that branch and records the unbound ones as
// discovered. Watching a Session polls its visible change requests through
// `ctx.forge`.

package forgesession

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.forgeSession`).
const ServiceName = "forgeSession"

// Key is the `forgeSession` service.
var Key = cordis.NewServiceKey[*ForgeSessionService](ServiceName)

// ConfigSchema is `ForgeSessionService.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("discoveryTimeoutMs", schemastery.Number().Default(float64(30_000))),
)

// Plugin is the `@deepseek-ai/dsh-experimental-forge-session` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject is DSH `static inject = ['forge', 'sessions', 'sessionProjections']`.
func (*Plugin) Inject() []string {
	return []string{forge.ServiceName, session.ServiceName, sp.ServiceName}
}

// ConfigSchema implements the configurable plugin protocol.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate loads the service.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	validated, err := ConfigSchema.Validate(value)
	if err != nil {
		return err
	}
	var config Config
	if err := schemastery.Decode(validated, &config); err != nil {
		return err
	}
	return ActivateWith(ctx, config)
}

// ActivateWith loads the service with an explicit configuration.
func ActivateWith(ctx cordis.Context, config Config) error {
	value := config.DiscoveryTimeoutMs
	if value != math.Trunc(value) || math.IsInf(value, 0) || math.IsNaN(value) || value <= 0 ||
		value > maxSafeInteger || value > timeout.MaxTimerDelayMs {
		return fmt.Errorf("forge-session: discoveryTimeoutMs must be a positive integer no greater than %d", timeout.MaxTimerDelayMs)
	}
	registry, err := ctx.Require(forge.Key)
	if err != nil {
		return err
	}
	sessions, err := ctx.Require(session.Key)
	if err != nil {
		return err
	}
	projections, err := ctx.Require(sp.Key)
	if err != nil {
		return err
	}
	lifetime, stop := context.WithCancelCause(context.Background())
	s := &ForgeSessionService{
		home:               ctx,
		forge:              registry,
		sessions:           sessions,
		projections:        projections,
		discoveryTimeoutMs: int64(value),
		lifetime:           lifetime,
		stop:               stop,
		discoveries:        &tasks{},
		rebuildTasks:       &tasks{},
		watches:            map[*session.Session]*sessionWatch{},
		sessionLifetimes:   map[*session.Session]*sessionLifetimeState{},
		toolResults:        map[*session.Session]int64{},
		compiled:           compileRules(nil),
		live:               compileRules(nil),
	}
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() {
			stop(errors.New("forge-session service disposed"))
			s.discoveries.closeAndWait()
			s.rebuildTasks.closeAndWait()
		}}
	}); err != nil {
		return err
	}
	s.projection, err = sp.Register(ctx, ForgeChangeRequestsProjection(s.compiled))
	if err != nil {
		return err
	}
	// Events react against the projection, so the listener starts once its
	// reader is ready.
	if _, err := session.OnEvent(ctx, func(target *session.Session, event session.SessionEvent) {
		s.react(target, event)
	}); err != nil {
		return err
	}
	observeReferences(ctx, s.discoveryTimeoutMs, func() CommandRules { return s.commandRules() }, func(target *session.Session, url string) {
		if !s.bound(target, url) {
			_, _ = session.AppendPluginRecord(target, BINDING_RECORD, BindingRecord{Action: ActionReference, URL: url})
		}
	})
	if _, err := session.OnDisposed(ctx, func(target *session.Session) {
		s.mu.Lock()
		entry, ok := s.sessionLifetimes[target]
		delete(s.sessionLifetimes, target)
		s.mu.Unlock()
		if ok {
			entry.cancel(errors.New("forge-session: Session was disposed"))
		}
	}); err != nil {
		return err
	}
	if _, err := ctx.On(forge.EventProvidersChanged, func([]cordis.Value) cordis.EventResult {
		s.refresh(func(*sessionWatch) bool { return true })
		return cordis.Continue()
	}); err != nil {
		return err
	}
	s.mu.Lock()
	s.initialized = true
	s.mu.Unlock()
	// Folds any rule registered while the projection registered.
	s.scheduleRebuild()
	_, err = ctx.Provide(Key, s)
	return err
}

const maxSafeInteger = 1<<53 - 1

// sessionWatch is the watchers of one Session and the change request watches
// they share.
type sessionWatch struct {
	session *session.Session
	// listeners receive the complete visible list.
	listeners []sessionListener
	// options is how fresh a status the Session's first watcher asked for.
	options forge.ChangeRequestWatchOptions
	// bindings and bindingsID identify the projection bindings this watch
	// reflects.
	bindings   []BindingState
	bindingsID uintptr
	bindingsN  int
	forgeStops map[forge.ChangeRequestKey]*cordis.Disposer
	order      []forge.ChangeRequestKey
}

type sessionListener struct {
	id uint64
	fn SessionChangeRequestsListener
}

// ForgeSessionService is `ctx.forgeSession`.
type ForgeSessionService struct {
	home               cordis.Context
	forge              *forge.ForgeService
	sessions           *session.SessionStore
	projections        *sp.SessionProjectionRegistry
	discoveryTimeoutMs int64
	lifetime           context.Context
	stop               context.CancelCauseFunc
	discoveries        *tasks
	rebuildTasks       *tasks

	mu               sync.Mutex
	watches          map[*session.Session]*sessionWatch
	sessionLifetimes map[*session.Session]*sessionLifetimeState
	toolResults      map[*session.Session]int64
	nextListener     uint64
	rules            []*ForgeCommandRule
	recognized       []*ForgeCommandRule
	compiled         CommandRules
	live             CommandRules
	projection       *sp.ProjectionHandle[*ForgeChangeRequestsState]
	initialized      bool
	stale            bool
	rebuilding       bool
}

// sessionLifetimeState is one Session's discovery cancellation.
type sessionLifetimeState struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
}

// commandRules reads the live rules (alone run reference lookups).
func (s *ForgeSessionService) commandRules() CommandRules {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.live
}

// bound reports whether a change request is already bound to a Session.
func (s *ForgeSessionService) bound(target *session.Session, url string) bool {
	for _, binding := range s.state(target).Bindings {
		if sameChangeRequestURL(binding.URL, url) {
			return true
		}
	}
	return false
}

// RegisterCommands registers the commands of one forge CLI as an effect on the
// calling fiber.
func (s *ForgeSessionService) RegisterCommands(ctx cordis.Context, rule *ForgeCommandRule) (*cordis.Disposer, error) {
	if err := validateRule(rule); err != nil {
		return nil, err
	}
	s.mu.Lock()
	for _, existing := range s.rules {
		if existing.ID == rule.ID || existing.Executable == rule.Executable {
			s.mu.Unlock()
			return nil, fmt.Errorf("forge-session: command rule %s conflicts with the registered rule %s",
				jsonString(rule.ID), jsonString(existing.ID))
		}
	}
	s.mu.Unlock()
	return ctx.Effect(func() cordis.Effect {
		s.mu.Lock()
		s.rules = append(s.rules, rule)
		s.live = compileRules(s.rules)
		// A disposed rule stays recognized until another rule replaces its id
		// or executable.
		kept := make([]*ForgeCommandRule, 0, len(s.recognized)+1)
		for _, existing := range s.recognized {
			if existing.ID == rule.ID || existing.Executable == rule.Executable {
				continue
			}
			kept = append(kept, existing)
		}
		s.recognized = append(kept, rule)
		s.mu.Unlock()
		s.scheduleRebuild()
		return cordis.Effect{func() {
			s.mu.Lock()
			remaining := make([]*ForgeCommandRule, 0, len(s.rules))
			for _, existing := range s.rules {
				if existing != rule {
					remaining = append(remaining, existing)
				}
			}
			s.rules = remaining
			s.live = compileRules(s.rules)
			s.mu.Unlock()
		}}
	})
}

// ChangeRequests lists the change requests bound to a Session and not
// dismissed.
func (s *ForgeSessionService) ChangeRequests(target *session.Session) []SessionChangeRequest {
	return s.entries(s.state(target).Bindings)
}

// Track binds a change request to a Session by URL, or restores a dismissed
// binding.
func (s *ForgeSessionService) Track(target *session.Session, url string) error {
	ref, ok := s.forge.ChangeRequestFromURL(url)
	if !ok {
		return fmt.Errorf("forge-session: no forge provider recognizes %s", jsonString(url))
	}
	canonical, err := s.forge.ChangeRequestURL(ref)
	if err != nil {
		return err
	}
	existing := -1
	for index, binding := range s.state(target).Bindings {
		if sameChangeRequestURL(binding.URL, canonical) {
			existing = index
			break
		}
	}
	if existing < 0 || s.state(target).Bindings[existing].Dismissed {
		_, err := session.AppendPluginRecord(target, BINDING_RECORD, BindingRecord{Action: ActionTrack, URL: canonical})
		return err
	}
	return nil
}

// Dismiss hides a visible binding.
func (s *ForgeSessionService) Dismiss(target *session.Session, url string) error {
	for _, binding := range s.state(target).Bindings {
		if !binding.Dismissed && sameChangeRequestURL(binding.URL, url) {
			_, err := session.AppendPluginRecord(target, BINDING_RECORD, BindingRecord{Action: ActionDismiss, URL: binding.URL})
			return err
		}
	}
	return nil
}

// DiscoverBranch looks up open change requests whose head is a branch the
// Session works on, recording the unbound ones as discovered.
func (s *ForgeSessionService) DiscoverBranch(target *session.Session, remote, branch string) error {
	return s.discover(target, remote, branch)
}

// Watch watches a Session's visible change requests as an effect on the calling
// fiber.
func (s *ForgeSessionService) Watch(ctx cordis.Context, target *session.Session,
	listener SessionChangeRequestsListener, options *forge.ChangeRequestWatchOptions) (*cordis.Disposer, error) {
	return ctx.Effect(func() cordis.Effect {
		bindings := s.state(target).Bindings
		s.mu.Lock()
		watch, exists := s.watches[target]
		if !exists {
			watch = &sessionWatch{
				session: target, bindings: bindings, bindingsID: slicePointer(bindings), bindingsN: len(bindings),
				forgeStops: map[forge.ChangeRequestKey]*cordis.Disposer{},
			}
			if options != nil {
				watch.options = *options
			}
			s.watches[target] = watch
		}
		s.nextListener++
		id := s.nextListener
		watch.listeners = append(watch.listeners, sessionListener{id: id, fn: listener})
		s.mu.Unlock()
		if !exists {
			s.sync(watch)
		}
		return cordis.Effect{func() {
			s.mu.Lock()
			for index, entry := range watch.listeners {
				if entry.id == id {
					watch.listeners = append(watch.listeners[:index:index], watch.listeners[index+1:]...)
					break
				}
			}
			empty := len(watch.listeners) == 0
			if empty && s.watches[target] == watch {
				delete(s.watches, target)
			}
			var stops []*cordis.Disposer
			if empty {
				for _, stop := range watch.forgeStops {
					stops = append(stops, stop)
				}
				watch.forgeStops = map[forge.ChangeRequestKey]*cordis.Disposer{}
				watch.order = nil
			}
			s.mu.Unlock()
			for _, stop := range stops {
				stop.Dispose()
			}
		}}
	})
}

// scheduleRebuild re-registers the projection after the rules registered so
// far. Only one rebuild runs at a time; a registration during a rebuild runs one
// more.
func (s *ForgeSessionService) scheduleRebuild() {
	s.mu.Lock()
	s.stale = true
	if !s.initialized || s.rebuilding || !s.rebuildTasks.add() {
		s.mu.Unlock()
		return
	}
	s.rebuilding = true
	s.mu.Unlock()
	go func() {
		defer s.rebuildTasks.done()
		s.rebuild()
		s.mu.Lock()
		s.rebuilding = false
		again := s.stale && s.initialized
		s.mu.Unlock()
		if again {
			s.scheduleRebuild()
		}
	}()
}

func (s *ForgeSessionService) rebuild() {
	for {
		s.mu.Lock()
		if !s.stale {
			s.mu.Unlock()
			return
		}
		s.stale = false
		compiled := compileRules(s.recognized)
		current := s.compiled
		s.mu.Unlock()
		if compiled.Version == current.Version {
			continue
		}
		// A key registers at one state version at a time; the released handle
		// stays readable until the swap.
		s.projection.Dispose()
		projection, err := sp.Register(s.home, ForgeChangeRequestsProjection(compiled))
		if err != nil {
			// A registration during service disposal fails because the fiber
			// is no longer active.
			if s.home.Fiber().State() == cordis.Active {
				s.restore(err)
			}
			return
		}
		s.mu.Lock()
		s.projection = projection
		s.compiled = compiled
		s.mu.Unlock()
		s.refresh(func(watch *sessionWatch) bool {
			bindings := s.state(watch.session).Bindings
			if slicePointer(bindings) == watch.bindingsID && len(bindings) == watch.bindingsN {
				return false
			}
			watch.bindings = bindings
			watch.bindingsID = slicePointer(bindings)
			watch.bindingsN = len(bindings)
			return true
		})
	}
}

// restore registers the projection again with the rules it had, after
// registering it with new ones failed.
func (s *ForgeSessionService) restore(failure error) {
	projection, err := sp.Register(s.home, ForgeChangeRequestsProjection(s.commandRulesCompiled()))
	if err != nil {
		s.home.Logger().Error(fmt.Sprintf("forge-session: the forgeChangeRequests projection is unregistered, so clients no longer see bindings: %v; restoring it failed: %v", failure, err), nil)
		return
	}
	s.mu.Lock()
	s.projection = projection
	s.mu.Unlock()
	s.home.Logger().Warn(fmt.Sprintf("forge-session: re-registering the forgeChangeRequests projection with new command rules failed, so it keeps the earlier rules: %v", failure), nil)
}

// commandRulesCompiled reads the compiled rule set.
func (s *ForgeSessionService) commandRulesCompiled() CommandRules {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.compiled
}

// refresh re-polls and notifies the watches that `changed` selects.
func (s *ForgeSessionService) refresh(changed func(*sessionWatch) bool) {
	s.mu.Lock()
	watches := make([]*sessionWatch, 0, len(s.watches))
	for _, watch := range s.watches {
		watches = append(watches, watch)
	}
	s.mu.Unlock()
	for _, watch := range watches {
		s.mu.Lock()
		current := s.watches[watch.session] == watch
		s.mu.Unlock()
		if !current || !changed(watch) {
			continue
		}
		s.sync(watch)
		s.notify(watch)
	}
}

// state reads one Session's projection state.
func (s *ForgeSessionService) state(target *session.Session) *ForgeChangeRequestsState {
	s.mu.Lock()
	projection := s.projection
	s.mu.Unlock()
	if projection == nil {
		return emptyState
	}
	return projection.StateOf(target)
}

// entries lists the visible bindings with their polling results.
func (s *ForgeSessionService) entries(bindings []BindingState) []SessionChangeRequest {
	entries := []SessionChangeRequest{}
	for _, binding := range bindings {
		if binding.Dismissed {
			continue
		}
		entry := SessionChangeRequest{URL: binding.URL, Origin: binding.Origin}
		if ref, ok := s.forge.ChangeRequestFromURL(binding.URL); ok {
			refCopy := ref
			entry.Ref = &refCopy
			if update := s.forge.Latest(ref); update != nil {
				entry.Update = update
			}
		}
		entries = append(entries, entry)
	}
	return entries
}

// react reacts to one committed Session event.
func (s *ForgeSessionService) react(target *session.Session, event session.SessionEvent) {
	if event.Type == session.EventTurnEnd {
		s.turnEnded(target)
		return
	}
	record, isRecord := session.PluginRecordOf(event)
	binding := isRecord && record.Type == BINDING_RECORD
	if event.Type != session.EventToolResult && event.Type != "tool/ptc-dispatch" && !binding {
		return
	}
	if event.Type == session.EventToolResult || event.Type == "tool/ptc-dispatch" {
		s.mu.Lock()
		s.toolResults[target] = s.now()
		s.mu.Unlock()
	}
	state := s.state(target)
	for _, push := range state.Pushes {
		if push.Seq != event.Seq {
			continue
		}
		s.expectChanges(state.Bindings, push.Remote)
		go func(remote, branch string) { _ = s.discover(target, remote, branch) }(push.Remote, push.Branch)
	}
	s.mu.Lock()
	watch := s.watches[target]
	changed := watch != nil && (slicePointer(state.Bindings) != watch.bindingsID || len(state.Bindings) != watch.bindingsN)
	if changed {
		watch.bindings = state.Bindings
		watch.bindingsID = slicePointer(state.Bindings)
		watch.bindingsN = len(state.Bindings)
	}
	s.mu.Unlock()
	if !changed {
		return
	}
	s.sync(watch)
	s.notify(watch)
}

// turnEnded polls the watched change requests once a turn that ran a tool ends.
func (s *ForgeSessionService) turnEnded(target *session.Session) {
	s.mu.Lock()
	since, ok := s.toolResults[target]
	if ok {
		delete(s.toolResults, target)
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	maxAge := s.now() - since
	for _, entry := range s.entries(s.state(target).Bindings) {
		if entry.Ref != nil {
			s.forge.Refresh(*entry.Ref, &forge.ChangeRequestWatchOptions{MaxAgeMs: &maxAge})
		}
	}
}

// expectChanges announces that the visible change requests in the repository of
// a pushed remote are about to change.
func (s *ForgeSessionService) expectChanges(bindings []BindingState, remote string) {
	repository, ok := s.forge.RepositoryFromRemote(remote)
	if !ok {
		return
	}
	for _, entry := range s.entries(bindings) {
		if entry.Ref == nil {
			continue
		}
		// Keys compare repositories without case.
		candidate := *entry.Ref
		candidate.Repository = repository
		if forge.ChangeRequestKeyOf(*entry.Ref) == forge.ChangeRequestKeyOf(candidate) {
			s.forge.ExpectChange(*entry.Ref)
		}
	}
}

// sync polls exactly the visible change requests that a provider recognizes.
func (s *ForgeSessionService) sync(watch *sessionWatch) {
	wanted := []struct {
		key forge.ChangeRequestKey
		ref forge.ChangeRequestRef
	}{}
	for _, entry := range s.entries(watch.bindings) {
		if entry.Ref == nil {
			continue
		}
		wanted = append(wanted, struct {
			key forge.ChangeRequestKey
			ref forge.ChangeRequestRef
		}{forge.ChangeRequestKeyOf(*entry.Ref), *entry.Ref})
	}
	s.mu.Lock()
	var stops []*cordis.Disposer
	keep := map[forge.ChangeRequestKey]bool{}
	for _, entry := range wanted {
		keep[entry.key] = true
	}
	for _, key := range watch.order {
		if keep[key] {
			continue
		}
		if stop, ok := watch.forgeStops[key]; ok {
			stops = append(stops, stop)
			delete(watch.forgeStops, key)
		}
	}
	remaining := watch.order[:0:0]
	for _, key := range watch.order {
		if keep[key] {
			remaining = append(remaining, key)
		}
	}
	watch.order = remaining
	s.mu.Unlock()
	for _, stop := range stops {
		stop.Dispose()
	}
	for _, entry := range wanted {
		// Check and record under one lock, so two concurrent syncs cannot both
		// start a watch of the same change request.
		s.mu.Lock()
		if _, watched := watch.forgeStops[entry.key]; watched {
			s.mu.Unlock()
			continue
		}
		options := watch.options
		stop, err := s.forge.Watch(s.home, entry.ref, func(forge.ChangeRequestUpdate) {
			s.notify(watch)
		}, &options)
		if err != nil {
			s.mu.Unlock()
			continue
		}
		watch.forgeStops[entry.key] = stop
		watch.order = append(watch.order, entry.key)
		s.mu.Unlock()
	}
}

// notify delivers the complete visible list to the Session's watchers.
func (s *ForgeSessionService) notify(watch *sessionWatch) {
	changeRequests := s.entries(watch.bindings)
	s.mu.Lock()
	listeners := append([]sessionListener{}, watch.listeners...)
	s.mu.Unlock()
	for _, entry := range listeners {
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					s.home.Logger().Warn(fmt.Sprintf("forge-session: change request listener failed: %v", recovered), nil)
				}
			}()
			entry.fn(changeRequests)
		}()
	}
}

// discover looks up the open change requests of one branch, logging failures.
func (s *ForgeSessionService) discover(target *session.Session, remote, branch string) error {
	repository, ok := s.forge.RepositoryFromRemote(remote)
	if !ok {
		return nil
	}
	entry := s.sessionLifetime(target)
	signal, stop := fuseContexts(s.lifetime, entry.ctx)
	defer stop(nil)
	if err := s.lookup(target, repository, branch, signal); err != nil {
		if context.Cause(signal) == nil {
			s.home.Logger().Warn(fmt.Sprintf("forge-session: change request lookup for %s failed: %v", branch, err), nil)
		}
	}
	return nil
}

// sessionLifetime reads or creates one Session's discovery lifetime.
func (s *ForgeSessionService) sessionLifetime(target *session.Session) *sessionLifetimeState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry, ok := s.sessionLifetimes[target]; ok {
		return entry
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	entry := &sessionLifetimeState{ctx: ctx, cancel: cancel}
	s.sessionLifetimes[target] = entry
	return entry
}

// lookup reads the open change requests whose head is `branch` and records the
// unbound ones as discovered.
func (s *ForgeSessionService) lookup(target *session.Session, repository forge.ForgeRepository, branch string, signal context.Context) error {
	deadline, cancel := deadlineSignal(signal, s.discoveryTimeoutMs)
	defer cancel()
	refs, err := s.forge.FindByHead(deadline, repository, branch)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if context.Cause(signal) != nil {
			return nil
		}
		if live, ok := s.sessions.Get(target.ID()); !ok || live != target {
			return nil
		}
		url, err := s.forge.ChangeRequestURL(ref)
		if err != nil {
			continue
		}
		if s.bound(target, url) {
			continue
		}
		if _, err := session.AppendPluginRecord(target, BINDING_RECORD, BindingRecord{Action: ActionDiscover, URL: url}); err != nil {
			return err
		}
	}
	return nil
}

// deadlineSignal wraps a signal with one discovery deadline.
func deadlineSignal(signal context.Context, timeoutMs int64) (context.Context, func()) {
	deadline, err := timeout.NewDeadline(signal, float64(timeoutMs), DiscoveryTimeoutCode)
	if err != nil {
		return signal, func() {}
	}
	return deadline.Signal, deadline.Dispose
}

// now is the service wall clock.
func (s *ForgeSessionService) now() int64 { return s.forge.Now() }

// slicePointer identifies a slice's backing array.
func slicePointer(bindings []BindingState) uintptr {
	if len(bindings) == 0 {
		return 0
	}
	return reflect.ValueOf(bindings).Pointer()
}
