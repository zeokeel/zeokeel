// Port of DSH packages/core/session/src/index.ts.
//
// Event-sourced session service: append-only session log, in-memory store,
// and the derived LLM message history. Persistence is a plugin concern
// (subscribe to `session/event`, drain on `session/flush`).

package session

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// AdoptSessionEvent validates an exclusively owned event (event-local surface
// metadata, request-header fields, message invariants; history relations are
// not checked) and returns it. Go has no deep freeze: the caller transfers a
// value that no producer mutates afterwards.
func AdoptSessionEvent(event SessionEvent) (SessionEvent, error) {
	subject := fmt.Sprintf("session event at seq %d", event.Seq)
	if !isPlainJSON(event.Data, 0) {
		data, ok := ToJSONValue(event.Data)
		if !ok {
			return SessionEvent{}, fmt.Errorf("%s carries non-JSON-serializable data", subject)
		}
		event.Data = data
	}
	if err := ValidateSessionEventData(event.Type, event.Data, subject); err != nil {
		return SessionEvent{}, err
	}
	if _, err := ValidateSurfaceMetadata(event); err != nil {
		return SessionEvent{}, err
	}
	if err := AssertMessageEventShape(event.Type, event.Data, subject); err != nil {
		return SessionEvent{}, err
	}
	return event, nil
}

// SnapshotSessionEvent detaches one event (deep copy) and validates it like
// AdoptSessionEvent.
func SnapshotSessionEvent(event SessionEvent) (SessionEvent, error) {
	data, ok := ToJSONValue(event.Data)
	if !ok {
		return SessionEvent{}, fmt.Errorf("session event at seq %d carries non-JSON-serializable data", event.Seq)
	}
	event.Data = data
	event.SourceEventSeqs = cloneSeqs(event.SourceEventSeqs)
	if event.SurfaceOp != nil {
		op := *event.SurfaceOp
		event.SurfaceOp = &op
	}
	if event.raw != nil {
		raw, ok := sf.CloneJSON(event.raw)
		if !ok {
			return SessionEvent{}, fmt.Errorf("session event at seq %d carries non-JSON-serializable data", event.Seq)
		}
		event.raw = raw.(*sf.Object)
		event.Data = event.raw.At("data")
	}
	return AdoptSessionEvent(event)
}

// pluginRecordType is the grammar of a PluginRecordType.
var pluginRecordType = regexp.MustCompile(`^plugin:[a-z0-9][a-z0-9._-]*(?:/[a-z0-9][a-z0-9._-]*)*$`)

// IsPluginRecordType reports whether one event type name follows the plugin
// record grammar.
func IsPluginRecordType(eventType string) bool { return pluginRecordType.MatchString(eventType) }

// AppendPluginRecord appends one experimental plugin record: an event marked
// ignorable whose type is outside the released event vocabulary. A reader
// that does not recognize the type retains and skips the record, which never
// enters the model-visible surface. Only experimental packages may call it
// (DSH's verify-plugin-record-callers gate). data is snapshotted before it
// enters the log.
func AppendPluginRecord(session *Session, recordType PluginRecordType, data any) (SessionSeq, error) {
	return session.appendRecord(recordType, data)
}

// PluginRecordOf reads one committed event as a plugin record; ok is false
// when the event is not an ignorable event whose type follows the plugin
// record grammar.
func PluginRecordOf(event SessionEvent) (PluginRecord, bool) {
	if !event.Ignorable || !IsPluginRecordType(event.Type) {
		return PluginRecord{}, false
	}
	return PluginRecord{Type: event.Type, Seq: event.Seq, Time: event.Time, Data: event.Data}, true
}

type appendSnapshot struct {
	eventType string
	data      sf.Value
	surface   *SurfaceIntent
}

// snapshotAppend copies live append inputs before sequence assignment.
func snapshotAppend(input SessionEventInput, subject string) (appendSnapshot, error) {
	data, ok := ToJSONValue(input.Data)
	if !ok {
		return appendSnapshot{}, fmt.Errorf("%s carries non-JSON-serializable data", subject)
	}
	snapshot := appendSnapshot{eventType: input.Type, data: data}
	if input.Surface != nil {
		surface := SurfaceIntent{SurfaceOp: input.Surface.SurfaceOp, SourceEventSeqs: cloneSeqs(input.Surface.SourceEventSeqs)}
		snapshot.surface = &surface
	}
	return snapshot, nil
}

// nowMillis is Date.now(); tests may replace it.
var nowMillis = func() int64 { return time.Now().UnixMilli() }

// createAppendEvent constructs and validates one live event from detached inputs.
func createAppendEvent(snapshot appendSnapshot, seq SessionSeq) (SessionEvent, error) {
	event := SessionEvent{Type: snapshot.eventType, Seq: seq, Time: nowMillis(), Data: snapshot.data}
	if snapshot.surface != nil {
		op := snapshot.surface.SurfaceOp
		event.SurfaceOp = &op
		event.SourceEventSeqs = snapshot.surface.SourceEventSeqs
	}
	if err := ValidateSessionEventData(event.Type, event.Data, fmt.Sprintf(`session event "%s" at seq %d`, event.Type, seq)); err != nil {
		return SessionEvent{}, err
	}
	return event, nil
}

type announcementState int

const (
	announcePending announcementState = iota
	announceDispatching
	announceComplete
	announceFailed
)

// sessionEntry is all mutable lifecycle state for one exact store entry,
// guarded by the owning store's mutex.
type sessionEntry struct {
	id              SessionID
	session         *Session
	carrier         any
	store           *SessionStore
	announcement    announcementState
	appending       bool
	detachRequested bool
}

// Session is an event-sourced session: an append-only log of SessionEvents.
//
// Create live instances via SessionStore.Create and detached instances via
// NewSession. A Session is safe for concurrent use: appends are serialized,
// and observers are notified synchronously on the appending goroutine; an
// observer that appends to the same Session is refused like DSH's reentrant
// append.
type Session struct {
	// stateMu guards the log and every derived cache.
	stateMu sync.Mutex
	log     []SessionEvent
	surface *SurfaceManager

	// appendMu serializes appends including their publication; appendOwner is
	// the goroutine holding it (reentrancy detection).
	appendMu    sync.Mutex
	appendOwner atomic.Uint64

	batchPublication atomic.Pointer[SessionEvent]

	// storeOwned is set once a store prepares or enters the Session; entry is
	// its live attachment (nil while unentered). Guarded by store mutexes.
	storeOwned atomic.Bool
	entry      atomic.Pointer[sessionEntry]

	header              SessionHeader
	inheritedEventCount SessionLogOffset
	firstLiveSeq        SessionLogOffset
	firstLifecycleSeq   SessionLogOffset

	eventsSnapshot []SessionEvent

	headerFold    *EpochHeader
	headerFoldSeq int

	contextFold    *RequestContext
	contextFoldSeq int

	toolHistory    *ToolHistoryProjection
	toolHistorySeq int

	derived           []llm.Message
	derivedNodes      int
	derivedGeneration int

	// vetoMu guards vetoes: the pre-commit validations DSH expresses as
	// throwing `internal/dispatch` listeners on `session/event` (see
	// append_veto.go).
	vetoMu sync.Mutex
	vetoes []*appendVetoEntry
}

// NewSession creates a detached Session by validating and snapshotting
// borrowed seed events and storage metadata (DSH Session.create). A nil seed
// means no seed; header nil synthesizes a minimal header; inheritedEventCount
// nil means omitted.
func NewSession(id SessionID, seed []SessionEvent, header *SessionHeader, inheritedEventCount *SessionLogOffset, projections []*SessionMessageProjection) (*Session, error) {
	return newSession(id, seed, header, SeedSnapshot, inheritedEventCount, staticProjections(projections))
}

// RestoreSession restores a detached Session by adopting an independently
// owned seed (DSH Session.fromRestore). Event envelopes, sequence continuity,
// surface transitions and header fields are validated without copying.
func RestoreSession(id SessionID, seed []SessionEvent, header SessionHeader, inheritedEventCount SessionLogOffset, eventState SessionSeedEventState, projections []*SessionMessageProjection) (*Session, error) {
	if seed == nil {
		seed = []SessionEvent{}
	}
	return newSession(id, seed, &header, SessionSeedMode(eventState), &inheritedEventCount, staticProjections(projections))
}

func newSession(id SessionID, seed []SessionEvent, header *SessionHeader, mode SessionSeedMode, inherited *SessionLogOffset, projections func() []*SessionMessageProjection) (*Session, error) {
	s := &Session{toolHistory: NewToolHistoryProjection()}
	log := []SessionEvent{}
	surface := NewSurfaceManager(func() []SessionEvent { return log }, 0, projections)
	checkedHeader, count, err := checkSessionLog(id, header, seed, inherited, mode, &log, surface)
	if err != nil {
		return nil, err
	}
	// Adopt the validated fold: the construction surface already processed the seed.
	s.log = log
	surface.log = func() []SessionEvent { return s.log }
	s.surface = surface
	s.firstLiveSeq = SessionLogOffset(len(s.log))
	s.header = checkedHeader
	s.inheritedEventCount = count
	s.firstLifecycleSeq = s.firstLiveSeq
	if mode == SeedSnapshot && s.header.IsSeeded {
		s.firstLifecycleSeq = count
	}
	if seed != nil && mode == SeedSnapshot && NeedsInheritedSeedMarker(s.header, s.log, count) {
		if _, err := s.Append(EventEndSeed, EndSeedData{Inherited: true}, nil); err != nil {
			return nil, err
		}
	} else if seed != nil && !(mode == SeedSnapshot && s.header.IsSeeded) && (len(s.log) == 0 || s.log[len(s.log)-1].Type != EventEndSeed) {
		if _, err := s.Append(EventEndSeed, sf.NewObject(), nil); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Header returns the detached creation metadata (format version, cwd,
// lineage, whether fork history exists).
func (s *Session) Header() SessionHeader { return s.header }

// ID returns the session identity.
func (s *Session) ID() SessionID { return s.header.ID }

// InheritedEventCount is the number of leading events inherited from this
// Session's fork parent.
func (s *Session) InheritedEventCount() SessionLogOffset { return s.inheritedEventCount }

// FirstLiveSeq is the constructor seed length (0 without one), before any
// marker appended during construction. Not persisted.
func (s *Session) FirstLiveSeq() SessionLogOffset { return s.firstLiveSeq }

// FirstLifecycleSeq is the first event produced for this object lifecycle.
// Not persisted.
func (s *Session) FirstLifecycleSeq() SessionLogOffset { return s.firstLifecycleSeq }

// Surface returns the ordered surface over this session's event log.
func (s *Session) Surface() SessionSurface { return lockedSurface{s} }

type lockedSurface struct{ s *Session }

func (l lockedSurface) Nodes() []SessionSeq {
	l.s.stateMu.Lock()
	defer l.s.stateMu.Unlock()
	return l.s.surface.Nodes()
}

func (l lockedSurface) SystemNodes() []SystemSurfaceNode {
	l.s.stateMu.Lock()
	defer l.s.stateMu.Unlock()
	return l.s.surface.SystemNodes()
}

func (l lockedSurface) ReplaceGeneration() int {
	l.s.stateMu.Lock()
	defer l.s.stateMu.Unlock()
	return l.s.surface.ReplaceGeneration()
}

func (l lockedSurface) ContentGeneration() int {
	l.s.stateMu.Lock()
	defer l.s.stateMu.Unlock()
	return l.s.surface.ContentGeneration()
}

// EventAt returns the event stored at one exact sequence number.
//
// Deprecated: DSH prohibits new synchronous event reads (existing logic may
// remain unmigrated).
func (s *Session) EventAt(seq SessionSeq) (SessionEvent, bool) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if seq < 0 || int(seq) >= len(s.log) {
		return SessionEvent{}, false
	}
	return s.log[seq], true
}

// SnapshotEvents materializes a stable snapshot of the half-open event range
// [from, to). to < 0 means the current end. Callers must not mutate it.
//
// Deprecated: DSH prohibits new synchronous event reads.
func (s *Session) SnapshotEvents(from, to SessionLogOffset) []SessionEvent {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.snapshotEventsLocked(from, to)
}

func (s *Session) snapshotEventsLocked(from, to SessionLogOffset) []SessionEvent {
	if to < 0 {
		to = SessionLogOffset(len(s.log))
	}
	if from == 0 && int(to) == len(s.log) {
		if s.eventsSnapshot == nil {
			s.eventsSnapshot = s.log[:len(s.log):len(s.log)]
		}
		return s.eventsSnapshot
	}
	from = max(0, min(from, SessionLogOffset(len(s.log))))
	to = max(from, min(to, SessionLogOffset(len(s.log))))
	return slices.Clone(s.log[from:to])
}

// Events returns the complete current log (a stable snapshot).
//
// Deprecated: DSH prohibits new synchronous event reads.
func (s *Session) Events() []SessionEvent { return s.SnapshotEvents(0, -1) }

// OwnEvents returns this Session's events after its fork-inherited prefix.
//
// Deprecated: DSH prohibits new synchronous event reads.
func (s *Session) OwnEvents() []SessionEvent {
	return s.SnapshotEvents(s.inheritedEventCount, -1)
}

// IsOwnSeq reports whether one existing event position is outside the
// fork-inherited prefix.
func (s *Session) IsOwnSeq(seq SessionSeq) bool {
	return SessionLogOffset(seq) >= s.inheritedEventCount && SessionLogOffset(seq) < s.Seq()
}

// Seq is the next event's sequence number — always the log length.
func (s *Session) Seq() SessionLogOffset {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return SessionLogOffset(len(s.log))
}

// CurrentBatchPublication is the current event while synchronously notifying
// a batch's observers.
func (s *Session) CurrentBatchPublication() (SessionEvent, bool) {
	if event := s.batchPublication.Load(); event != nil {
		return *event, true
	}
	return SessionEvent{}, false
}

var errReentrantAppend = errors.New("session append cannot reenter while another append is being published")

// lockAppend serializes appends; an append from the goroutine already
// appending (an observer) is refused.
func (s *Session) lockAppend() error {
	id := goroutineID()
	if s.appendOwner.Load() == id {
		return errReentrantAppend
	}
	s.appendMu.Lock()
	s.appendOwner.Store(id)
	return nil
}

func (s *Session) unlockAppend() {
	s.appendOwner.Store(0)
	s.appendMu.Unlock()
}

// publicationEntry requires announced membership for store-owned Sessions.
func (s *Session) publicationEntry() (*sessionEntry, error) {
	entry := s.entry.Load()
	if entry == nil {
		if s.storeOwned.Load() {
			return nil, fmt.Errorf(`session "%s" cannot append outside a SessionStore`, s.ID())
		}
		return nil, nil
	}
	entry.store.mu.Lock()
	defer entry.store.mu.Unlock()
	if s.entry.Load() != entry {
		return nil, fmt.Errorf(`session "%s" cannot append outside a SessionStore`, s.ID())
	}
	if entry.announcement != announceComplete {
		return nil, fmt.Errorf(`session "%s" cannot append before session/created completes`, s.ID())
	}
	if entry.appending {
		return nil, errReentrantAppend
	}
	return entry, nil
}

// Append appends one typed event to the log and synchronously notifies
// `session/event` observers. surface is required for surface event types and
// must be nil for log-only types. data must be losslessly JSON-serializable
// (a sf value or any Go value encoding/json marshals); the returned event
// carries the snapshot that entered the log. Once the event enters the log
// the append is committed: observer failures are contained.
func (s *Session) Append(eventType string, data any, surface *SurfaceIntent) (SessionEvent, error) {
	if err := s.lockAppend(); err != nil {
		return SessionEvent{}, err
	}
	defer s.unlockAppend()
	if _, err := s.publicationEntry(); err != nil {
		return SessionEvent{}, err
	}
	snapshot, err := snapshotAppend(SessionEventInput{Type: eventType, Data: data, Surface: surface}, fmt.Sprintf(`session event "%s"`, eventType))
	if err != nil {
		return SessionEvent{}, err
	}
	entry, err := s.publicationEntry()
	if err != nil {
		return SessionEvent{}, err
	}
	s.stateMu.Lock()
	event, err := createAppendEvent(snapshot, SessionSeq(len(s.log)))
	s.stateMu.Unlock()
	if err != nil {
		return SessionEvent{}, err
	}
	if err := s.commit(event, entry); err != nil {
		return SessionEvent{}, err
	}
	return event, nil
}

// AppendBatch appends consecutive events together after validating every
// candidate. Observers read the complete committed log and final surface. An
// empty batch records nothing.
func (s *Session) AppendBatch(inputs []SessionEventInput) ([]SessionEvent, error) {
	if err := s.lockAppend(); err != nil {
		return nil, err
	}
	defer s.unlockAppend()
	if _, err := s.publicationEntry(); err != nil {
		return nil, err
	}
	if len(inputs) == 0 {
		return []SessionEvent{}, nil
	}
	snapshots := make([]appendSnapshot, len(inputs))
	for index, input := range inputs {
		if input.Type == "" {
			return nil, fmt.Errorf("session batch has an empty member at index %d", index)
		}
		snapshot, err := snapshotAppend(input, fmt.Sprintf(`session batch member %d ("%s")`, index, input.Type))
		if err != nil {
			return nil, err
		}
		snapshots[index] = snapshot
	}
	entry, err := s.publicationEntry()
	if err != nil {
		return nil, err
	}
	s.stateMu.Lock()
	start := len(s.log)
	events := make([]SessionEvent, len(snapshots))
	for index, snapshot := range snapshots {
		event, err := createAppendEvent(snapshot, SessionSeq(start+index))
		if err != nil {
			s.stateMu.Unlock()
			return nil, err
		}
		events[index] = event
	}
	accept, err := s.surface.PrepareBatch(events)
	if err != nil {
		s.stateMu.Unlock()
		return nil, err
	}
	s.stateMu.Unlock()
	// Pre-commit vetoes see every candidate before any of them is committed;
	// a refusal leaves the log and the prepared fold untouched.
	for _, event := range events {
		if err := s.runAppendVetoes(event); err != nil {
			s.stateMu.Lock()
			s.surface.ResetPending()
			s.stateMu.Unlock()
			return nil, err
		}
	}
	s.stateMu.Lock()
	s.log = append(s.log, events...)
	s.eventsSnapshot = nil
	accept()
	s.stateMu.Unlock()
	s.publish(entry, events)
	return events, nil
}

// appendRecord commits one plugin record (AppendPluginRecord).
func (s *Session) appendRecord(recordType PluginRecordType, data any) (SessionSeq, error) {
	if err := s.lockAppend(); err != nil {
		return 0, err
	}
	defer s.unlockAppend()
	if _, err := s.publicationEntry(); err != nil {
		return 0, err
	}
	snapshot, ok := ToJSONValue(data)
	if !ok {
		return 0, fmt.Errorf(`plugin record "%s" carries non-JSON-serializable data`, recordType)
	}
	entry, err := s.publicationEntry()
	if err != nil {
		return 0, err
	}
	if !IsPluginRecordType(recordType) {
		return 0, fmt.Errorf(`plugin record type "%s" must be "plugin:" followed by lowercase slash-separated segments`, recordType)
	}
	s.stateMu.Lock()
	event := SessionEvent{Type: recordType, Seq: SessionSeq(len(s.log)), Time: nowMillis(), Data: snapshot, Ignorable: true}
	s.stateMu.Unlock()
	if err := s.commit(event, entry); err != nil {
		return 0, err
	}
	return event.Seq, nil
}

// commit accepts one candidate at the next sequence number, enters it into
// the log, and notifies observers with per-listener containment.
func (s *Session) commit(event SessionEvent, entry *sessionEntry) error {
	s.stateMu.Lock()
	if err := s.surface.ValidateNext(event); err != nil {
		s.stateMu.Unlock()
		return err
	}
	s.stateMu.Unlock()
	// Pre-commit veto (DSH internal/dispatch validation): a refusal leaves the
	// log and the pending surface plan untouched, so the next append revalidates.
	if err := s.runAppendVetoes(event); err != nil {
		s.stateMu.Lock()
		s.surface.ResetPending()
		s.stateMu.Unlock()
		return err
	}
	s.stateMu.Lock()
	s.log = append(s.log, event)
	s.eventsSnapshot = nil
	s.stateMu.Unlock()
	s.publish(entry, []SessionEvent{event})
	return nil
}

// publish notifies `session/event` observers for committed events.
func (s *Session) publish(entry *sessionEntry, events []SessionEvent) {
	if entry == nil {
		return
	}
	store := entry.store
	store.mu.Lock()
	entry.appending = true
	store.mu.Unlock()
	defer func() {
		s.batchPublication.Store(nil)
		store.mu.Lock()
		entry.appending = false
		detach := entry.detachRequested && entry.announcement != announceDispatching
		store.mu.Unlock()
		if detach {
			store.detachEntered(entry)
		}
	}()
	batch := len(events) > 1
	for i := range events {
		if batch {
			s.batchPublication.Store(&events[i])
		}
		store.emitEvent(entry, s, events[i])
	}
}

// RequestHeader returns the EpochHeader in force after the log's last header
// event, or nil before the first `request/header` snapshot. Each header event
// is folded once.
func (s *Session) RequestHeader() *EpochHeader {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.headerFoldSeq < len(s.log) {
		s.headerFold = FoldRequestHeader(s.log[s.headerFoldSeq:], s.headerFold)
		s.headerFoldSeq = len(s.log)
	}
	if s.headerFold == nil {
		return nil
	}
	header := *s.headerFold
	return &header
}

// RequestContext returns the latest resolved route metadata, or nil before
// the first `request/context` event.
func (s *Session) RequestContext() *RequestContext {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.contextFoldSeq < len(s.log) {
		for _, event := range s.log[s.contextFoldSeq:] {
			if event.Type != EventRequestContext {
				continue
			}
			if data, err := DecodeData[RequestContext](event); err == nil {
				s.contextFold = &data
			}
		}
		s.contextFoldSeq = len(s.log)
	}
	if s.contextFold == nil {
		return nil
	}
	out := *s.contextFold
	return &out
}

// ToolHistory folds unseen committed events into capability-independent tool
// history and returns a snapshot for LLM request projection.
func (s *Session) ToolHistory() (llm.ToolHistory, error) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	for _, event := range s.log[s.toolHistorySeq:] {
		if err := s.toolHistory.Apply(event); err != nil {
			return llm.ToolHistory{}, err
		}
		s.toolHistorySeq++
	}
	return s.toolHistory.Snapshot(), nil
}

// DeriveMessages derives the LLM message history by walking the ordered
// surface, with logged message projections applied. Pure tail growth costs
// O(new nodes); a replacement or message projection rebuilds. The returned
// slice is fresh; its messages are shared and must not be mutated.
func (s *Session) DeriveMessages() ([]llm.Message, error) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if err := s.surface.catchUp(); err != nil {
		return nil, err
	}
	nodes := s.surface.state.nodes
	generation := s.surface.state.contentGeneration
	if generation != s.derivedGeneration {
		s.derived = nil
		s.derivedNodes = 0
		s.derivedGeneration = generation
	}
	for _, seq := range nodes[s.derivedNodes:] {
		if message := DeriveEventMessage(s.log[seq], s.surface.state.projectedMessages); message != nil {
			s.derived = append(s.derived, *message)
		}
	}
	s.derivedNodes = len(nodes)
	return slices.Clone(s.derived), nil
}

// DeriveEventMessage projects one event with all committed message
// projections applied; nil when the event produces none.
func (s *Session) DeriveEventMessage(event SessionEvent) (*llm.Message, error) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.surface.DeriveEventMessage(event)
}

// SessionForkSource is a fork source: a live *Session or its SessionID.
type SessionForkSource = any

// SessionStore is the in-memory session store (`ctx.sessions`). Persistence
// is intentionally not implemented here: the agent lifecycle attaches a
// session-log writer to each published session.
type SessionStore struct {
	ctx cordis.Context

	mu      sync.Mutex
	entries map[SessionID]*sessionEntry
	order   []*sessionEntry
	counter int

	projMu      sync.Mutex
	projections []*SessionMessageProjection
}

// NewSessionStore creates the store service bound to ctx (the dispatch
// context of its lifecycle events).
func NewSessionStore(ctx cordis.Context) *SessionStore {
	return &SessionStore{ctx: ctx, entries: map[SessionID]*sessionEntry{}}
}

// MessageProjections returns the registered definitions for detached replay
// (a snapshot).
func (s *SessionStore) MessageProjections() []*SessionMessageProjection {
	s.projMu.Lock()
	defer s.projMu.Unlock()
	return slices.Clone(s.projections)
}

// RegisterMessageProjection registers one event interpreter for live
// creation, restore, and fork, owned by ctx's fiber. Disposing the
// contribution makes sessions that used it refuse further derivation.
func (s *SessionStore) RegisterMessageProjection(ctx cordis.Context, projection *SessionMessageProjection) (*cordis.Disposer, error) {
	s.projMu.Lock()
	for _, item := range s.projections {
		if item.Type == projection.Type {
			s.projMu.Unlock()
			return nil, fmt.Errorf(`session message projection "%s" is already registered`, projection.Type)
		}
	}
	s.projMu.Unlock()
	return ctx.EffectLabeled("sessions.registerMessageProjection()", func() cordis.Effect {
		s.projMu.Lock()
		s.projections = append(s.projections, projection)
		s.projMu.Unlock()
		return cordis.Effect{func() {
			s.projMu.Lock()
			defer s.projMu.Unlock()
			if index := slices.Index(s.projections, projection); index >= 0 {
				s.projections = slices.Delete(s.projections, index, index+1)
			}
		}}
	})
}

func (s *SessionStore) liveProjections() []*SessionMessageProjection {
	s.projMu.Lock()
	defer s.projMu.Unlock()
	return slices.Clone(s.projections)
}

// Create creates a session owned by ctx's fiber: disposing that fiber stops
// event notification and removes the session from the store. id "" lets the
// store mint `session-<n>`. A `session/created` listener error vetoes
// creation and rolls back with a paired disposal.
func (s *SessionStore) Create(ctx cordis.Context, id SessionID, options *CreateSessionOptions) (*Session, error) {
	session, err := s.Prepare(id, options)
	if err != nil {
		return nil, err
	}
	var announceErr error
	disposer, err := ctx.EffectLabeled("sessions.create()", func() cordis.Effect {
		detach, err := s.Enter(session)
		if err != nil {
			announceErr = err
			return nil
		}
		if err := s.Announce(session); err != nil {
			announceErr = err
			detach()
			return nil
		}
		return cordis.Effect{detach}
	})
	if err != nil {
		return nil, err
	}
	if announceErr != nil {
		disposer.Dispose()
		return nil, announceErr
	}
	return session, nil
}

// Prepare builds a store-owned session WITHOUT entering it into the store.
// Pairs with Enter + Announce so a caller owning one composite effect tears
// the session down in order with its own work.
func (s *SessionStore) Prepare(id SessionID, options *CreateSessionOptions) (*Session, error) {
	sessionID, err := s.reserveID(id)
	if err != nil {
		return nil, err
	}
	var seed []SessionEvent
	var inherited *SessionLogOffset
	var meta *SessionHeaderMeta
	if options != nil {
		seed, inherited, meta = options.Seed, options.InheritedEventCount, options.Meta
	}
	header := BuildSessionHeader(sessionID, meta)
	session, err := newSession(sessionID, seed, &header, SeedSnapshot, inherited, s.liveProjections)
	if err != nil {
		return nil, err
	}
	session.storeOwned.Store(true)
	return session, nil
}

// PrepareRestored builds a store-owned session from adoptable storage values
// (DSH prepare with `eventState`): every seed event is independently owned
// or shared read-only, and RestoreSession validates without copying.
func (s *SessionStore) PrepareRestored(id SessionID, options RestoredSessionOptions) (*Session, error) {
	sessionID, err := s.reserveID(id)
	if err != nil {
		return nil, err
	}
	seed := options.Seed
	if seed == nil {
		seed = []SessionEvent{}
	}
	count := options.InheritedEventCount
	meta := options.Meta
	session, err := newSession(sessionID, seed, &meta, SessionSeedMode(options.EventState), &count, s.liveProjections)
	if err != nil {
		return nil, err
	}
	session.storeOwned.Store(true)
	return session, nil
}

func (s *SessionStore) reserveID(id SessionID) (SessionID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sessionID := id
	if id == "" {
		for {
			s.counter++
			sessionID = SessionID(fmt.Sprintf("session-%d", s.counter))
			if _, taken := s.entries[sessionID]; !taken {
				break
			}
		}
	}
	if _, taken := s.entries[sessionID]; taken {
		return "", fmt.Errorf(`session "%s" already exists`, sessionID)
	}
	return sessionID, nil
}

// Enter enters a session into the store: installs the publication hooks and
// adds it to the store. Writes remain disabled until Announce completes. It
// returns the single-shot detach disposer (hooks + store removal); called
// during a synchronous creation or append publication, removal waits until
// that dispatch unwinds. It does not emit `session/created`.
func (s *SessionStore) Enter(session *Session) (func(), error) {
	return s.enter(session, scope.ScopeOf(s.ctx))
}

// EnterFrom is Enter through a caller context (DSH `ctx.sessions.enter` on a
// traced store): the session's scope carrier routes by the caller's scope,
// so listeners tagged with that scope receive its events (the agent loop
// enters an Agent's Session through the Agent's scoped context).
func (s *SessionStore) EnterFrom(ctx cordis.Context, session *Session) (func(), error) {
	return s.enter(session, scope.ScopeOf(ctx))
}

func (s *SessionStore) enter(session *Session, key scope.ScopeKey) (func(), error) {
	id := session.ID()
	s.mu.Lock()
	if _, taken := s.entries[id]; taken {
		s.mu.Unlock()
		return nil, fmt.Errorf(`session "%s" already exists`, id)
	}
	if session.entry.Load() != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf(`session "%s" is already attached to a store`, id)
	}
	entry := &sessionEntry{id: id, session: session, carrier: scope.ScopeTarget(session, key), store: s}
	s.entries[id] = entry
	s.order = append(s.order, entry)
	session.storeOwned.Store(true)
	session.entry.Store(entry)
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			if entry.announcement == announceDispatching || entry.appending {
				entry.detachRequested = true
				s.mu.Unlock()
				return
			}
			s.mu.Unlock()
			s.detachEntered(entry)
		})
	}, nil
}

// detachEntered removes one exact entered session and emits its paired
// disposal when announced.
func (s *SessionStore) detachEntered(entry *sessionEntry) {
	s.mu.Lock()
	entry.detachRequested = false
	if s.entries[entry.id] != entry {
		s.mu.Unlock()
		return
	}
	delete(s.entries, entry.id)
	if index := slices.Index(s.order, entry); index >= 0 {
		s.order = slices.Delete(s.order, index, index+1)
	}
	entry.session.entry.Store(nil)
	announced := entry.announcement != announcePending
	s.mu.Unlock()
	if announced {
		s.emitDisposed(entry)
	}
}

// Announce emits `session/created` exactly once for an entered session. The
// Session remains read-only throughout dispatch; successful completion
// enables appends. A listener error vetoes publication (the caller's detach
// then emits the paired disposal); a failed announcement cannot be retried.
func (s *SessionStore) Announce(session *Session) error {
	entry, err := s.liveEntryFor(session)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if entry.announcement != announcePending {
		s.mu.Unlock()
		return fmt.Errorf(`session "%s" was already announced`, entry.id)
	}
	entry.announcement = announceDispatching
	s.mu.Unlock()
	value, vetoed := s.ctx.Bail(EventSessionCreated, entry.carrier, session)
	s.mu.Lock()
	var veto error
	if vetoed {
		entry.announcement = announceFailed
		veto, _ = value.(error)
		if veto == nil {
			veto = fmt.Errorf("session/created listener vetoed: %v", value)
		}
	} else {
		entry.announcement = announceComplete
	}
	detach := entry.detachRequested
	s.mu.Unlock()
	if detach {
		s.detachEntered(entry)
	}
	return veto
}

func (s *SessionStore) emitEvent(entry *sessionEntry, session *Session, event SessionEvent) {
	s.ctx.Emit(EventSessionEvent, entry.carrier, session, event)
}

func (s *SessionStore) emitDisposed(entry *sessionEntry) {
	defer func() {
		if r := recover(); r != nil {
			s.ctx.Logger().Warn(fmt.Sprintf(`session "%s": session/disposed dispatch threw: %v`, entry.id, r), nil)
		}
	}()
	s.ctx.Emit(EventSessionDisposed, entry.carrier, entry.session)
}

// Flush dispatches the awaited `session/flush` durability checkpoint for
// session: every participating listener runs in parallel and the caller
// waits for all of them. It reports whether at least one listener
// participated, and returns the first registered listener failure after
// every listener settles. THE flush entry point (callers must not dispatch
// a raw `session/flush`).
func (s *SessionStore) Flush(c context.Context, session *Session) (bool, error) {
	entry, err := s.liveEntryFor(session)
	if err != nil {
		return false, err
	}
	call := &FlushCall{}
	s.ctx.Emit(EventSessionFlush, entry.carrier, session, call)
	return call.run(c)
}

func (s *SessionStore) liveEntryFor(session *Session) (*sessionEntry, error) {
	entry := session.entry.Load()
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry == nil || s.entries[entry.id] != entry {
		return nil, fmt.Errorf(`session "%s" is not live in this store`, session.ID())
	}
	return entry, nil
}

// Get looks up a live session.
func (s *SessionStore) Get(id SessionID) (*Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[id]
	if !ok {
		return nil, false
	}
	return entry.session, true
}

// List returns all live sessions, in creation order (a fresh slice).
func (s *SessionStore) List() []*Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Session, len(s.order))
	for i, entry := range s.order {
		out[i] = entry.session
	}
	return out
}

// Fork creates an independent live session (owned by ctx's fiber) from an
// exact prefix of a live source. boundary is an inclusive source event seq;
// nil means the source's current last event. An open tail receives synthetic
// tool results and step/turn closers with the forked cause. childID ""
// delegates to the store's id policy.
func (s *SessionStore) Fork(ctx cordis.Context, source SessionForkSource, boundary *SessionSeq, childID SessionID) (*Session, error) {
	if childID != "" {
		if _, ok := s.Get(childID); ok {
			return nil, &SessionForkError{Message: fmt.Sprintf(`session "%s" already exists`, childID), Code: ForkSessionAlreadyExists}
		}
	}
	live, err := s.resolveForkSource(source)
	if err != nil {
		return nil, err
	}
	events := live.SnapshotEvents(0, -1)
	resolved, ok, err := forkBoundary(live.ID(), events, boundary)
	if err != nil {
		return nil, err
	}
	seed := []SessionEvent{}
	count := SessionLogOffset(0)
	if ok {
		seed = BuildForkSeed(events, resolved)
		count = SessionLogOffset(resolved + 1)
	}
	return s.Create(ctx, childID, &CreateSessionOptions{
		Seed:                seed,
		InheritedEventCount: &count,
		Meta:                &SessionHeaderMeta{Cwd: live.Header().Cwd, IsSeeded: true},
	})
}

func forkBoundary(id SessionID, events []SessionEvent, requested *SessionSeq) (SessionSeq, bool, error) {
	var boundary SessionSeq
	if requested != nil {
		boundary = *requested
	} else {
		if len(events) == 0 {
			return 0, false, nil
		}
		boundary = events[len(events)-1].Seq
	}
	if boundary < 0 || boundary > MaxSafeInteger {
		return 0, false, &SessionForkError{Message: fmt.Sprintf(`fork boundary for session "%s" must be a non-negative safe integer, got %d`, id, boundary), Code: ForkInvalidBoundary}
	}
	if int(boundary) >= len(events) {
		last := "none"
		if len(events) > 0 {
			last = fmt.Sprint(events[len(events)-1].Seq)
		}
		return 0, false, &SessionForkError{Message: fmt.Sprintf(`fork boundary %d does not exist in session "%s" (last seq: %s)`, boundary, id, last), Code: ForkInvalidBoundary}
	}
	if events[boundary].Seq != boundary {
		return 0, false, &SessionForkError{Message: fmt.Sprintf(`fork boundary %d does not match a contiguous event seq in session "%s"`, boundary, id), Code: ForkInvalidBoundary}
	}
	return boundary, true, nil
}

func (s *SessionStore) resolveForkSource(source SessionForkSource) (*Session, error) {
	switch src := source.(type) {
	case SessionID:
		session, ok := s.Get(src)
		if !ok {
			return nil, &SessionForkError{Message: fmt.Sprintf(`session "%s" not found`, src), Code: ForkSessionNotFound}
		}
		return session, nil
	case string:
		return s.resolveForkSource(SessionID(src))
	case *Session:
		live, ok := s.Get(src.ID())
		if !ok {
			return nil, &SessionForkError{Message: fmt.Sprintf(`session "%s" not found`, src.ID()), Code: ForkSessionNotFound}
		}
		if live != src {
			return nil, &SessionForkError{Message: fmt.Sprintf(`session "%s" is not the live store instance`, src.ID()), Code: ForkSessionNotLive}
		}
		return src, nil
	}
	return nil, &SessionForkError{Message: fmt.Sprintf("fork source %v is neither a session nor a session id", source), Code: ForkSessionNotFound}
}
