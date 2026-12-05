// Port of DSH packages/experimental/client-ui-forge/src/states.ts: the last
// known state of every change request that a listed Session binds, for the
// Session list.

package clientuiforge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"sync"

	coresession "github.com/zeokeel/zeokeel/packages/core/session"
	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// StoredStates is the stored states the run reads and writes.
type StoredStates interface {
	// Get reads the state stored under a key.
	Get(key string) (ForgeChangeRequestListState, bool)
	// Entries lists every stored state.
	Entries() map[string]ForgeChangeRequestListState
	// Put stores a state durably.
	Put(key string, value ForgeChangeRequestListState) error
	// Delete removes a stored state durably.
	Delete(key string) (bool, error)
}

// OpenedStates is one run's storage handle.
type OpenedStates interface {
	Table() StoredStates
	// Close closes the domain after the run's accepted writes settle.
	Close() error
}

// ListedSession is one listed Session and the URLs of its visible bindings.
type ListedSession struct {
	ID sessionID
	// URLs is nil when the bindings are not known without loading the Session.
	URLs *[]string
}

// sessionID is a Session id.
type sessionID = coresession.SessionID

// ChangeRequestStateSources is what a run reads, follows, and polls.
type ChangeRequestStateSources interface {
	// Sessions lists every Session with its visible bindings.
	Sessions(signal context.Context) ([]ListedSession, error)
	// OnBindings follows the visible bindings of loaded Sessions.
	OnBindings(listener func(id sessionID, urls []string)) (func(), error)
	// RefOf is the change request a URL names, if a provider recognizes it.
	RefOf(url string) (forge.ChangeRequestRef, bool)
	// Watch polls the brief of a change request until the disposer runs.
	Watch(ref forge.ChangeRequestRef, listener forge.ChangeRequestBriefListener, known *forge.ChangeRequestKnownState) (func(), error)
	// Open opens the stored states.
	Open() (OpenedStates, error)
	// Report reports a failed durable write.
	Report(error)
}

// StoredKey is the storage key of a change request's state: a path-safe digest
// of its URL.
func StoredKey(url string) string {
	sum := sha256.Sum256([]byte(url))
	return hex.EncodeToString(sum[:])
}

func listStateOf(brief forge.ChangeRequestBrief, url string) ForgeChangeRequestListState {
	return ForgeChangeRequestListState{
		URL: url, Number: brief.Ref.Number, Title: brief.Title, State: brief.State, Draft: brief.Draft,
		ChecksRollup: brief.ChecksRollup, ReviewDecision: brief.ReviewDecision, Mergeability: brief.Mergeability,
	}
}

func sameListState(left *ForgeChangeRequestListState, right ForgeChangeRequestListState) bool {
	return left != nil && left.Title == right.Title && left.State == right.State && left.Draft == right.Draft &&
		left.ChecksRollup == right.ChecksRollup && left.ReviewDecision == right.ReviewDecision &&
		left.Mergeability == right.Mergeability && left.Number == right.Number
}

// statesReader is one stream's pending changes, coalesced by URL until the
// reader takes them.
type statesReader struct {
	allowed func(sessionID) bool
	mu      sync.Mutex
	pending map[string]ForgeChangeRequestListState
	order   []string
	wake    chan struct{}
	ended   bool
}

func newStatesReader(allowed func(sessionID) bool) *statesReader {
	return &statesReader{allowed: allowed, pending: map[string]ForgeChangeRequestListState{}, wake: make(chan struct{}, 1)}
}

func (r *statesReader) push(state ForgeChangeRequestListState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ended {
		return
	}
	if _, held := r.pending[state.URL]; !held {
		r.order = append(r.order, state.URL)
	}
	r.pending[state.URL] = state
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *statesReader) end() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ended {
		return
	}
	r.ended = true
	r.pending = map[string]ForgeChangeRequestListState{}
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *statesReader) take() []ForgeChangeRequestListState {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.order) == 0 {
		return nil
	}
	states := make([]ForgeChangeRequestListState, 0, len(r.order))
	for _, url := range r.order {
		states = append(states, r.pending[url])
	}
	r.order = []string{}
	r.pending = map[string]ForgeChangeRequestListState{}
	return states
}

// statesRun is the state of one run: stored and polled states, who binds what,
// and the polls.
type statesRun struct {
	mu         sync.Mutex
	states     map[string]ForgeChangeRequestListState
	sessionsOf map[string]map[sessionID]bool
	urlsOf     map[sessionID]map[string]bool
	polls      map[string]func()
	readers    map[*statesReader]bool
	sources    ChangeRequestStateSources
	storage    OpenedStates
	readAt     map[string]int64
	starting   bool
	stopped    bool
	writes     sync.WaitGroup
	stopBind   func()
}

func newStatesRun(sources ChangeRequestStateSources, readers map[*statesReader]bool, storage OpenedStates, readAt map[string]int64) *statesRun {
	run := &statesRun{
		states: map[string]ForgeChangeRequestListState{}, sessionsOf: map[string]map[sessionID]bool{},
		urlsOf: map[sessionID]map[string]bool{}, polls: map[string]func(){}, readers: readers,
		sources: sources, storage: storage, readAt: readAt, starting: true,
	}
	for _, state := range storage.Table().Entries() {
		run.states[state.URL] = state
	}
	return run
}

// start lists the Sessions, binds them, and drops states no Session binds.
func (r *statesRun) start(signal context.Context) error {
	startup := map[sessionID][]string{}
	stop, err := r.sources.OnBindings(func(id sessionID, urls []string) {
		r.mu.Lock()
		starting := r.starting
		r.mu.Unlock()
		if starting {
			r.mu.Lock()
			startup[id] = urls
			r.mu.Unlock()
			return
		}
		r.bind(id, urls)
	})
	if err != nil {
		return err
	}
	r.stopBind = stop
	listed, err := r.sources.Sessions(signal)
	if err != nil {
		return err
	}
	if err := abortedSignal(signal); err != nil {
		return err
	}
	for _, session := range listed {
		urls := session.URLs
		if update, ok := startup[session.ID]; ok {
			urls = &update
		}
		if urls != nil {
			r.bind(session.ID, *urls)
		}
	}
	r.mu.Lock()
	r.starting = false
	updates := startup
	r.mu.Unlock()
	for id, urls := range updates {
		r.bind(id, urls)
	}
	for _, session := range listed {
		if session.URLs == nil {
			// An uncached Session may still bind a stored request.
			return nil
		}
	}
	r.mu.Lock()
	unbound := []string{}
	for url := range r.states {
		if _, bound := r.sessionsOf[url]; !bound {
			unbound = append(unbound, url)
		}
	}
	for _, url := range unbound {
		delete(r.states, url)
		delete(r.readAt, url)
	}
	r.mu.Unlock()
	for _, url := range unbound {
		r.write(func() error {
			_, err := r.storage.Table().Delete(StoredKey(url))
			return err
		})
	}
	return nil
}

// visible is the known states of every change request the reader may read.
func (r *statesRun) visible(allowed func(sessionID) bool) []ForgeChangeRequestListState {
	r.mu.Lock()
	defer r.mu.Unlock()
	states := []ForgeChangeRequestListState{}
	urls := make([]string, 0, len(r.sessionsOf))
	for url := range r.sessionsOf {
		urls = append(urls, url)
	}
	sort.Strings(urls)
	for _, url := range urls {
		state, held := r.states[url]
		if !held {
			continue
		}
		for id := range r.sessionsOf[url] {
			if allowed(id) {
				states = append(states, state)
				break
			}
		}
	}
	return states
}

// stop ends the run.
func (r *statesRun) stop() {
	r.mu.Lock()
	r.stopped = true
	stopBind := r.stopBind
	polls := make([]func(), 0, len(r.polls))
	for _, stop := range r.polls {
		polls = append(polls, stop)
	}
	r.polls = map[string]func(){}
	r.mu.Unlock()
	if stopBind != nil {
		stopBind()
	}
	for _, stop := range polls {
		stop()
	}
	r.writes.Wait()
	_ = r.storage.Close()
}

func (r *statesRun) bind(id sessionID, urls []string) {
	next := map[string]bool{}
	for _, url := range urls {
		next[url] = true
	}
	r.mu.Lock()
	previous := r.urlsOf[id]
	if previous == nil {
		previous = map[string]bool{}
	}
	r.urlsOf[id] = next
	type pollStart struct {
		url string
	}
	starts := []string{}
	published := []ForgeChangeRequestListState{}
	for url := range previous {
		if next[url] {
			continue
		}
		ids := r.sessionsOf[url]
		delete(ids, id)
		if len(ids) == 0 {
			delete(r.sessionsOf, url)
			if stop, held := r.polls[url]; held {
				stop()
				delete(r.polls, url)
			}
		}
	}
	for url := range next {
		if previous[url] {
			continue
		}
		ids := r.sessionsOf[url]
		if ids == nil {
			ids = map[sessionID]bool{}
			r.sessionsOf[url] = ids
		}
		ids[id] = true
		if state, held := r.states[url]; held {
			published = append(published, state)
		}
		starts = append(starts, url)
	}
	r.mu.Unlock()
	for _, state := range published {
		r.pushTo(id, state)
	}
	for _, url := range starts {
		r.poll(url)
	}
}

func (r *statesRun) pushTo(id sessionID, state ForgeChangeRequestListState) {
	r.mu.Lock()
	readers := make([]*statesReader, 0, len(r.readers))
	for reader := range r.readers {
		readers = append(readers, reader)
	}
	r.mu.Unlock()
	for _, reader := range readers {
		if reader.allowed(id) {
			reader.push(state)
		}
	}
}

// poll polls a bound change request until the run stops.
func (r *statesRun) poll(url string) {
	r.mu.Lock()
	if _, held := r.polls[url]; held {
		r.mu.Unlock()
		return
	}
	state, hasState := r.states[url]
	readAt := r.readAt[url]
	ids := r.sessionsOf[url]
	r.mu.Unlock()
	ref, ok := r.sources.RefOf(url)
	if !ok {
		return
	}
	var known *forge.ChangeRequestKnownState
	if hasState {
		known = &forge.ChangeRequestKnownState{
			State: state.State, Mergeability: state.Mergeability, ChecksRollup: state.ChecksRollup, FetchedAt: readAt,
		}
	}
	stop, err := r.sources.Watch(ref, func(update forge.ChangeRequestBriefUpdate) {
		if update.Brief == nil {
			return
		}
		r.mu.Lock()
		r.readAt[url] = update.FetchedAt
		r.mu.Unlock()
		r.settle(url, ids, listStateOf(*update.Brief, url))
	}, known)
	if err != nil {
		return
	}
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		stop()
		return
	}
	r.polls[url] = stop
	r.mu.Unlock()
}

func (r *statesRun) settle(url string, ids map[sessionID]bool, state ForgeChangeRequestListState) {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return
	}
	current, held := r.states[url]
	if held && sameListState(&current, state) {
		r.mu.Unlock()
		return
	}
	r.states[url] = state
	r.mu.Unlock()
	r.write(func() error { return r.storage.Table().Put(StoredKey(url), state) })
	r.mu.Lock()
	readers := make([]*statesReader, 0, len(r.readers))
	for reader := range r.readers {
		readers = append(readers, reader)
	}
	binders := []sessionID{}
	for id := range ids {
		binders = append(binders, id)
	}
	r.mu.Unlock()
	for _, reader := range readers {
		for _, id := range binders {
			if reader.allowed(id) {
				reader.push(state)
				break
			}
		}
	}
}

func (r *statesRun) write(operation func() error) {
	r.writes.Add(1)
	go func() {
		defer r.writes.Done()
		if err := operation(); err != nil {
			r.sources.Report(err)
		}
	}()
}

// ChangeRequestStates streams the states the listed Sessions bind.
type ChangeRequestStates struct {
	mu       sync.Mutex
	readers  map[*statesReader]bool
	readAt   map[string]int64
	stopping chan struct{}
	disposed bool
	run      *statesRun
	runStop  context.CancelFunc
	sources  ChangeRequestStateSources
}

// NewChangeRequestStates builds the hub.
func NewChangeRequestStates(sources ChangeRequestStateSources) *ChangeRequestStates {
	return &ChangeRequestStates{readers: map[*statesReader]bool{}, readAt: map[string]int64{}, sources: sources}
}

// Stream streams the known states the reader may see first, then each state
// that changes or becomes visible to it.
func (h *ChangeRequestStates) Stream(
	signal context.Context, allowed func(sessionID) bool, yield func(ForgeChangeRequestStatesFrame) error,
) error {
	if err := abortedSignal(signal); err != nil {
		return err
	}
	reader := newStatesReader(allowed)
	h.mu.Lock()
	if h.disposed {
		h.mu.Unlock()
		return nil
	}
	h.readers[reader] = true
	h.mu.Unlock()
	defer func() {
		reader.end()
		h.mu.Lock()
		delete(h.readers, reader)
		last := len(h.readers) == 0
		h.mu.Unlock()
		if last {
			h.stopRun()
		}
	}()
	run, err := h.ensureRun(signal)
	if err != nil {
		return err
	}
	if run == nil {
		return nil
	}
	if err := yield(ForgeChangeRequestStatesFrame{Type: "baseline", States: run.visible(allowed)}); err != nil {
		return err
	}
	for {
		select {
		case <-signal.Done():
			return context.Cause(signal)
		case <-reader.wake:
			states := reader.take()
			if len(states) > 0 {
				if err := yield(ForgeChangeRequestStatesFrame{Type: "changed", States: states}); err != nil {
					return err
				}
				continue
			}
			reader.mu.Lock()
			ended := reader.ended
			reader.mu.Unlock()
			if ended {
				return nil
			}
		}
	}
}

// Dispose ends every stream and stops polling.
func (h *ChangeRequestStates) Dispose() {
	h.mu.Lock()
	h.disposed = true
	readers := make([]*statesReader, 0, len(h.readers))
	for reader := range h.readers {
		readers = append(readers, reader)
	}
	h.mu.Unlock()
	for _, reader := range readers {
		reader.end()
	}
	h.stopRun()
}

func (h *ChangeRequestStates) ensureRun(parent context.Context) (*statesRun, error) {
	h.mu.Lock()
	if h.run != nil {
		run := h.run
		h.mu.Unlock()
		return run, nil
	}
	storage, err := h.sources.Open()
	if err != nil {
		h.mu.Unlock()
		return nil, err
	}
	signal, stop := context.WithCancel(parent)
	readers := map[*statesReader]bool{}
	for reader := range h.readers {
		readers[reader] = true
	}
	run := newStatesRun(h.sources, readers, storage, h.readAt)
	h.run, h.runStop = run, stop
	h.mu.Unlock()
	if err := run.start(signal); err != nil {
		stop()
		h.mu.Lock()
		h.run, h.runStop = nil, nil
		h.mu.Unlock()
		_ = storage.Close()
		return nil, err
	}
	return run, nil
}

func (h *ChangeRequestStates) stopRun() {
	h.mu.Lock()
	run, stop := h.run, h.runStop
	h.run, h.runStop = nil, nil
	h.mu.Unlock()
	if run == nil {
		return
	}
	stop()
	run.stop()
}
