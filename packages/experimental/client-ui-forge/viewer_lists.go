// Port of DSH packages/experimental/client-ui-forge/src/viewer-lists.ts: the
// review page's lists of the signed-in user's change requests and its
// navigation count.

package clientuiforge

import (
	"context"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// viewerFilters are the lists in the order the page shows them.
var viewerFilters = []forge.ForgeViewerFilter{forge.ViewerReviewRequested, forge.ViewerAuthored, forge.ViewerInvolved}

// hostFailures are the failures that the other lists of the host would meet in
// the same round.
var hostFailures = map[forge.FailureCode]bool{
	forge.FailureUnauthenticated: true, forge.FailureRateLimited: true, forge.FailureUnavailable: true,
}

// ViewerListSources is what the hub reads through the forge registry.
type ViewerListSources struct {
	// Sources is the viewer lists every registered provider offers.
	Sources func() []forge.ForgeViewerSource
	// List reads one list.
	List func(forgeName string, query forge.ForgeViewerQuery, signal context.Context) (forge.ForgeViewerList, *forge.ForgeFailure, error)
	// Count reads the size of every list on one host.
	Count func(forgeName, host string, signal context.Context) (map[forge.ForgeViewerFilter]int, *forge.ForgeFailure, error)
	// SignIn is the command that signs the provider's CLI in to a host.
	SignIn func(forgeName, host string, signal context.Context) (*string, error)
	// Report reports a read that rejected.
	Report func(error)
}

// ViewerListTiming is the cadence and size of the reads.
type ViewerListTiming struct {
	ListIntervalMs  float64
	CountIntervalMs float64
	MaxBackoffMs    float64
	PageSize        int
}

// ViewerScope is one repository on one host, or nil for every repository.
type ViewerScope = *ForgeReviewRepository

// frameReader is a stream's latest undelivered frame.
type frameReader[T any] struct {
	mu      sync.Mutex
	pending *T
	ended   bool
	wake    chan struct{}
}

func newFrameReader[T any]() *frameReader[T] {
	return &frameReader[T]{wake: make(chan struct{}, 1)}
}

func (r *frameReader[T]) push(frame T) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ended {
		return
	}
	r.pending = &frame
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *frameReader[T]) end() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ended {
		return
	}
	r.ended = true
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *frameReader[T]) take() (*T, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	frame := r.pending
	r.pending = nil
	return frame, r.ended
}

// poller runs one round, waits as long as the round asks, and repeats until
// stopped; a refresh ends the wait early.
type poller struct {
	round     func(signal context.Context, forced bool) (time.Duration, error)
	stopCause context.CancelCauseFunc
	signal    context.Context
	mu        sync.Mutex
	refreshed bool
	wake      chan struct{}
	done      chan struct{}
}

func newPoller(round func(context.Context, bool) (time.Duration, error)) *poller {
	signal, stop := context.WithCancelCause(context.Background())
	p := &poller{round: round, stopCause: stop, signal: signal, wake: make(chan struct{}, 1), done: make(chan struct{})}
	go p.loop()
	return p
}

func (p *poller) refresh() {
	p.mu.Lock()
	p.refreshed = true
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *poller) stop() {
	p.stopCause(errorsNew("viewer lists stopped"))
	select {
	case p.wake <- struct{}{}:
	default:
	}
	<-p.done
}

func (p *poller) skipsWait() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.signal.Err() != nil || p.refreshed
}

func (p *poller) loop() {
	defer close(p.done)
	for p.signal.Err() == nil {
		p.mu.Lock()
		forced := p.refreshed
		p.refreshed = false
		p.mu.Unlock()
		wait, err := p.round(p.signal, forced)
		if err != nil || p.skipsWait() {
			continue
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-p.wake:
			if !timer.Stop() {
				<-timer.C
			}
		case <-p.signal.Done():
			timer.Stop()
		}
	}
}

// hostSchedule says when each host of one poller is read next.
type hostSchedule struct {
	mu    sync.Mutex
	hosts map[string]struct {
		failures int
		dueAt    int64
	}
	delay func(failures int) float64
}

func newHostSchedule(delay func(int) float64) *hostSchedule {
	return &hostSchedule{hosts: map[string]struct {
		failures int
		dueAt    int64
	}{}, delay: delay}
}

func (s *hostSchedule) due(key string, now int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	host, ok := s.hosts[key]
	if !ok {
		return true
	}
	return host.dueAt <= now
}

func (s *hostSchedule) settle(key string, started int64, succeeded bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	failures := 0
	if !succeeded {
		failures = s.hosts[key].failures + 1
	}
	s.hosts[key] = struct {
		failures int
		dueAt    int64
	}{failures, started + int64(s.delay(failures))}
}

func (s *hostSchedule) wait(keys []string, now int64) time.Duration {
	if len(keys) == 0 {
		return time.Duration(s.delay(0)) * time.Millisecond
	}
	s.mu.Lock()
	first := int64(math.MaxInt64)
	for _, key := range keys {
		if host, ok := s.hosts[key]; ok && host.dueAt < first {
			first = host.dueAt
		} else if !ok {
			first = now
		}
	}
	s.mu.Unlock()
	if first < now {
		first = now
	}
	return time.Duration(first-now) * time.Millisecond
}

// viewerTarget is one host a scope reads, with the provider that lists on it.
type viewerTarget struct {
	source forge.ForgeViewerSource
	host   string
	key    string
}

// viewerScope is the readers of one repository scope.
type viewerScope struct {
	repository ViewerScope
	readers    map[*frameReader[ForgeReviewFrame]]bool
	hosts      map[string]ForgeReviewHost
	schedule   *hostSchedule
	reading    bool
	poller     *poller
	mu         sync.Mutex
}

func (s *viewerScope) targets(order []forge.ForgeViewerSource) []viewerTarget {
	only := ""
	if s.repository != nil {
		only = strings.ToLower(s.repository.Host)
	}
	targets := []viewerTarget{}
	for _, source := range order {
		for _, host := range source.Hosts {
			if only != "" && host != only {
				continue
			}
			targets = append(targets, viewerTarget{source: source, host: host, key: hostKey(source.Forge, host)})
		}
	}
	return targets
}

func (s *viewerScope) frame(order []forge.ForgeViewerSource) ForgeReviewFrame {
	s.mu.Lock()
	defer s.mu.Unlock()
	hosts := []ForgeReviewHost{}
	for _, target := range s.targets(order) {
		if host, ok := s.hosts[target.key]; ok {
			hosts = append(hosts, host)
		} else {
			hosts = append(hosts, emptyHost(target.source, target.host))
		}
	}
	return ForgeReviewFrame{Hosts: hosts, Reading: s.reading}
}

// ViewerLists streams the review page's lists and navigation count.
type ViewerLists struct {
	sources ViewerListSources
	timing  ViewerListTiming

	mu            sync.Mutex
	scopes        map[string]*viewerScope
	countReaders  map[*frameReader[ForgeReviewCountFrame]]bool
	counts        map[string]int
	countSchedule *hostSchedule
	countPoller   *poller
	disposed      bool
}

// NewViewerLists builds the hub.
func NewViewerLists(sources ViewerListSources, timing ViewerListTiming) *ViewerLists {
	lists := &ViewerLists{
		sources: sources, timing: timing, scopes: map[string]*viewerScope{},
		countReaders: map[*frameReader[ForgeReviewCountFrame]]bool{}, counts: map[string]int{},
	}
	lists.countSchedule = newHostSchedule(func(failures int) float64 { return lists.delay(timing.CountIntervalMs, failures) })
	return lists
}

func (v *ViewerLists) delay(interval float64, failures int) float64 {
	if failures == 0 {
		return interval
	}
	return math.Min(v.timing.MaxBackoffMs, interval*math.Pow(2, float64(failures)))
}

// Lists streams the lists of one repository scope.
func (v *ViewerLists) Lists(signal context.Context, scope ViewerScope, yield func(ForgeReviewFrame) error) error {
	if err := abortedSignal(signal); err != nil {
		return err
	}
	v.mu.Lock()
	if v.disposed {
		v.mu.Unlock()
		return nil
	}
	key := ""
	if scope != nil {
		key = strings.ToLower(scope.Host + "\n" + scope.Owner + "/" + scope.Name)
	}
	state := v.scopes[key]
	if state == nil {
		state = &viewerScope{repository: scope, readers: map[*frameReader[ForgeReviewFrame]]bool{}, hosts: map[string]ForgeReviewHost{}}
		state.schedule = newHostSchedule(func(failures int) float64 { return v.delay(v.timing.ListIntervalMs, failures) })
		created := state
		state.poller = newPoller(func(round context.Context, forced bool) (time.Duration, error) {
			return v.readScope(created, round, forced)
		})
		v.scopes[key] = state
	}
	reader := newFrameReader[ForgeReviewFrame]()
	state.mu.Lock()
	state.readers[reader] = true
	state.mu.Unlock()
	v.mu.Unlock()
	reader.push(state.frame(v.sources.Sources()))
	defer func() {
		state.mu.Lock()
		delete(state.readers, reader)
		empty := len(state.readers) == 0
		state.mu.Unlock()
		v.mu.Lock()
		current := v.scopes[key] == state
		if empty && current {
			delete(v.scopes, key)
		}
		v.mu.Unlock()
		if empty && current {
			state.poller.stop()
		}
	}()
	for {
		<-reader.wake
		frame, ended := reader.take()
		if frame != nil {
			if err := yield(*frame); err != nil {
				return err
			}
			continue
		}
		if ended {
			return nil
		}
		select {
		case <-signal.Done():
			return context.Cause(signal)
		default:
		}
	}
}

// Count streams the navigation count.
func (v *ViewerLists) Count(signal context.Context, yield func(ForgeReviewCountFrame) error) error {
	if err := abortedSignal(signal); err != nil {
		return err
	}
	v.mu.Lock()
	if v.disposed {
		v.mu.Unlock()
		return nil
	}
	reader := newFrameReader[ForgeReviewCountFrame]()
	v.countReaders[reader] = true
	reader.push(v.countFrame())
	if v.countPoller == nil {
		v.countPoller = newPoller(func(round context.Context, forced bool) (time.Duration, error) {
			return v.readCounts(round, forced)
		})
	}
	v.mu.Unlock()
	defer func() {
		reader.end()
		v.mu.Lock()
		delete(v.countReaders, reader)
		last := len(v.countReaders) == 0
		poller := v.countPoller
		if last {
			v.countPoller = nil
		}
		v.mu.Unlock()
		if last && poller != nil {
			poller.stop()
		}
	}()
	for {
		<-reader.wake
		frame, ended := reader.take()
		if frame != nil {
			if err := yield(*frame); err != nil {
				return err
			}
			continue
		}
		if ended {
			return nil
		}
		select {
		case <-signal.Done():
			return context.Cause(signal)
		default:
		}
	}
}

// Refresh reads every streamed list and the count again at once.
func (v *ViewerLists) Refresh() {
	v.mu.Lock()
	scopes := make([]*viewerScope, 0, len(v.scopes))
	for _, scope := range v.scopes {
		scopes = append(scopes, scope)
	}
	count := v.countPoller
	v.mu.Unlock()
	for _, scope := range scopes {
		scope.poller.refresh()
	}
	if count != nil {
		count.refresh()
	}
}

// SourcesChanged forgets hosts that no longer have a provider and reads the
// hosts that gained one.
func (v *ViewerLists) SourcesChanged() {
	current := map[string]bool{}
	for _, source := range v.sources.Sources() {
		for _, host := range source.Hosts {
			current[hostKey(source.Forge, host)] = true
		}
	}
	v.mu.Lock()
	for key := range v.counts {
		if !current[key] {
			delete(v.counts, key)
		}
	}
	scopes := make([]*viewerScope, 0, len(v.scopes))
	for _, scope := range v.scopes {
		scopes = append(scopes, scope)
	}
	v.mu.Unlock()
	for _, scope := range scopes {
		scope.mu.Lock()
		for key := range scope.hosts {
			if !current[key] {
				delete(scope.hosts, key)
			}
		}
		scope.mu.Unlock()
		v.publish(scope)
	}
	v.publishCount()
	v.Refresh()
}

// Dispose ends every stream and stops every read.
func (v *ViewerLists) Dispose() {
	v.mu.Lock()
	v.disposed = true
	pollers := []*poller{}
	for _, scope := range v.scopes {
		pollers = append(pollers, scope.poller)
	}
	if v.countPoller != nil {
		pollers = append(pollers, v.countPoller)
	}
	scopes := []*viewerScope{}
	for _, scope := range v.scopes {
		scopes = append(scopes, scope)
	}
	for reader := range v.countReaders {
		reader.end()
	}
	v.scopes = map[string]*viewerScope{}
	v.countPoller = nil
	v.mu.Unlock()
	for _, scope := range scopes {
		scope.mu.Lock()
		for reader := range scope.readers {
			reader.end()
		}
		scope.mu.Unlock()
	}
	for _, p := range pollers {
		p.stop()
	}
}

// readScope reads every list of the scope's due hosts once.
func (v *ViewerLists) readScope(scope *viewerScope, signal context.Context, forced bool) (time.Duration, error) {
	started := time.Now().UnixMilli()
	targets := scope.targets(v.sources.Sources())
	scope.mu.Lock()
	scope.reading = true
	scope.mu.Unlock()
	v.publish(scope)
	var wait sync.WaitGroup
	for _, target := range targets {
		if !forced && !scope.schedule.due(target.key, started) {
			continue
		}
		wait.Add(1)
		go func(target viewerTarget) {
			defer wait.Done()
			succeeded := true
			var hostFailure *forge.ForgeFailure
			for _, filter := range viewerFilters {
				if !target.source.Has(filter) {
					continue
				}
				limit := target.source.MaxItems
				if v.timing.PageSize < limit {
					limit = v.timing.PageSize
				}
				query := forge.ForgeViewerQuery{Host: target.host, Filter: filter, Limit: limit}
				if scope.repository != nil {
					query.Repository = &forge.RepositoryName{Owner: scope.repository.Owner, Name: scope.repository.Name}
				}
				var result forge.ForgeViewerList
				var failure *forge.ForgeFailure
				if hostFailure != nil {
					failure = hostFailure
				} else {
					var err error
					result, failure, err = v.sources.List(target.source.Forge, query, signal)
					if err != nil {
						if signal.Err() == nil {
							v.sources.Report(err)
						}
						failure = &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: messageOf(err)}
					}
				}
				if signal.Err() != nil {
					return
				}
				if failure != nil && hostFailures[failure.Code] {
					hostFailure = failure
				}
				if !v.settle(scope, target, filter, result, failure) {
					succeeded = false
				}
				if scope.repository == nil && failure == nil && filter == forge.ViewerReviewRequested {
					v.mu.Lock()
					v.counts[target.key] = result.Total
					v.mu.Unlock()
					v.publishCount()
				}
				v.publish(scope)
			}
			var signIn *string
			if hostFailure != nil && hostFailure.Code == forge.FailureUnauthenticated {
				signIn = v.signInOf(scope, target, signal)
			}
			if signal.Err() != nil {
				return
			}
			scope.mu.Lock()
			host, held := scope.hosts[target.key]
			if !held {
				host = emptyHost(target.source, target.host)
			}
			if !sameJSON(host.SignIn, signIn) {
				host.SignIn = signIn
				scope.hosts[target.key] = host
			}
			scope.mu.Unlock()
			v.publish(scope)
			scope.schedule.settle(target.key, started, succeeded)
		}(target)
	}
	wait.Wait()
	scope.mu.Lock()
	scope.reading = false
	scope.mu.Unlock()
	if signal.Err() == nil {
		v.publish(scope)
	}
	keys := make([]string, 0, len(targets))
	for _, target := range targets {
		keys = append(keys, target.key)
	}
	sort.Strings(keys)
	return scope.schedule.wait(keys, time.Now().UnixMilli()), nil
}

// signInOf is the sign-in command the scope already holds for the host, else
// the one its provider names now, else nil.
func (v *ViewerLists) signInOf(scope *viewerScope, target viewerTarget, signal context.Context) *string {
	scope.mu.Lock()
	known := scope.hosts[target.key].SignIn
	scope.mu.Unlock()
	if known != nil {
		return known
	}
	command, err := v.sources.SignIn(target.source.Forge, target.host, signal)
	if err != nil {
		if signal.Err() == nil {
			v.sources.Report(err)
		}
		return nil
	}
	return command
}

// readCounts reads the count of every due host once.
func (v *ViewerLists) readCounts(signal context.Context, forced bool) (time.Duration, error) {
	started := time.Now().UnixMilli()
	targets := []viewerTarget{}
	for _, source := range v.sources.Sources() {
		if !source.Has(forge.ViewerReviewRequested) {
			continue
		}
		for _, host := range source.Hosts {
			targets = append(targets, viewerTarget{source: source, host: host, key: hostKey(source.Forge, host)})
		}
	}
	var wait sync.WaitGroup
	for _, target := range targets {
		if !forced && !v.countSchedule.due(target.key, started) {
			continue
		}
		wait.Add(1)
		go func(target viewerTarget) {
			defer wait.Done()
			counts, failure, err := v.sources.Count(target.source.Forge, target.host, signal)
			if err != nil {
				if signal.Err() == nil {
					v.sources.Report(err)
				}
				failure = &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: messageOf(err)}
			}
			if signal.Err() != nil {
				return
			}
			if failure == nil {
				v.mu.Lock()
				v.counts[target.key] = counts[forge.ViewerReviewRequested]
				v.mu.Unlock()
				v.publishCount()
			}
			v.countSchedule.settle(target.key, started, failure == nil)
		}(target)
	}
	wait.Wait()
	keys := make([]string, 0, len(targets))
	for _, target := range targets {
		keys = append(keys, target.key)
	}
	sort.Strings(keys)
	return v.countSchedule.wait(keys, time.Now().UnixMilli()), nil
}

// settle records one list read; false when it failed.
func (v *ViewerLists) settle(
	scope *viewerScope, target viewerTarget, filter forge.ForgeViewerFilter, result forge.ForgeViewerList, failure *forge.ForgeFailure,
) bool {
	scope.mu.Lock()
	host, held := scope.hosts[target.key]
	if !held {
		host = emptyHost(target.source, target.host)
	}
	previous, ok := host.Lists[filter]
	if !ok {
		previous = emptyReviewList()
	}
	list := previous
	if failure != nil {
		list.Failure = failure
	} else {
		items := result.Items
		fetchedAt := time.Now().UnixMilli()
		list = ForgeReviewList{Items: &items, Total: result.Total, FetchedAt: &fetchedAt}
		viewer := result.Viewer
		host.Viewer = &viewer
	}
	if host.Lists == nil {
		host.Lists = map[forge.ForgeViewerFilter]ForgeReviewList{}
	}
	host.Lists[filter] = list
	scope.hosts[target.key] = host
	scope.mu.Unlock()
	return failure == nil
}

func (v *ViewerLists) publish(scope *viewerScope) {
	frame := scope.frame(v.sources.Sources())
	scope.mu.Lock()
	readers := make([]*frameReader[ForgeReviewFrame], 0, len(scope.readers))
	for reader := range scope.readers {
		readers = append(readers, reader)
	}
	scope.mu.Unlock()
	for _, reader := range readers {
		reader.push(frame)
	}
}

func (v *ViewerLists) publishCount() {
	frame := v.countFrame()
	v.mu.Lock()
	readers := make([]*frameReader[ForgeReviewCountFrame], 0, len(v.countReaders))
	for reader := range v.countReaders {
		readers = append(readers, reader)
	}
	v.mu.Unlock()
	for _, reader := range readers {
		reader.push(frame)
	}
}

func (v *ViewerLists) countFrame() ForgeReviewCountFrame {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.counts) == 0 {
		return ForgeReviewCountFrame{}
	}
	total := 0
	for _, count := range v.counts {
		total += count
	}
	return ForgeReviewCountFrame{ReviewRequested: &total}
}

func emptyReviewList() ForgeReviewList {
	total := 0
	_ = total
	return ForgeReviewList{}
}

// hostKey is the identity of one host of one provider.
func hostKey(forgeName, host string) string {
	return jsQuote(forgeName) + "," + jsQuote(host)
}

// emptyHost is a host with an empty entry for each list its provider offers.
func emptyHost(source forge.ForgeViewerSource, host string) ForgeReviewHost {
	lists := map[forge.ForgeViewerFilter]ForgeReviewList{}
	for _, filter := range viewerFilters {
		if source.Has(filter) {
			lists[filter] = emptyReviewList()
		}
	}
	return ForgeReviewHost{Forge: source.Forge, Host: host, Lists: lists}
}

// errorsNew builds a plain error.
func errorsNew(message string) error { return errorString(message) }
