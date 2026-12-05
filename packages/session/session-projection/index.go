// Port of DSH packages/session/session-projection/src/index.ts.
//
// Service Definition and drive registry for the session-projection capability
// seam: the `ProjectionDefinition` state-driven computation unit contract and
// the `ctx.sessionProjections` registry that DRIVES every registered unit
// forward eagerly over committed session events. Domain host plugins
// contribute pure folds and optional client views; the framework owns the
// subscription, the per-session watermark cache, and change notification;
// carriers consume the snapshot read face and the change feed.
//
// Whole-value event rule (load-bearing): a state-carrying log event MUST
// carry the complete post-change state, never a bare delta.

package sessionprojection

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"weak"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// ServiceName is the Cordis service name of the registry
// (`ctx.sessionProjections`).
const ServiceName = "sessionProjections"

// Key is the `sessionProjections` service.
var Key = cordis.NewServiceKey[*SessionProjectionRegistry](ServiceName)

// ProjectionDefinition is one domain's state-driven computation unit: a pure
// synchronous fold plus declarations and an optional client view. The
// framework drives Apply on every committed session event; the domain holds
// no subscriptions and owns only the computation. Every function MUST be
// synchronous and the state MUST marshal to plain JSON (the persisted-cache
// precondition).
//
// Identity (DSH `Object.is`): an Apply uninterested in an event MUST return
// the same state value. States are compared by reference for pointers, maps,
// slices (data pointer and length), and by `==` for other comparable values;
// a non-comparable value compares unequal. Use pointer states (and never
// mutate a returned state) to get DSH's zero-work gates.
type ProjectionDefinition[S any] struct {
	// Key is the projection key this unit owns.
	Key ProjectionKey
	// StateSchema validates persisted state before it seeds a fold (zod
	// `stateSchema.parse`): it decodes one checkpoint row's `val`. Nil uses
	// DecodeJSONState[S](nil).
	StateSchema func(raw json.RawMessage) (S, error)
	// Init is the state for the empty log and its immutable Session metadata.
	Init func(header session.SessionHeader, inheritedEventCount session.SessionLogOffset) S
	// Apply is the pure transition: previous state + one committed event →
	// next state (the same value when the event is not the unit's).
	Apply func(state S, event session.SessionEvent) S
	// Wire is the client view; nil for host-only units.
	Wire *Wire[S]
	// StateVersion is the non-negative persisted-cache invalidation version.
	StateVersion int
}

// Wire is a unit's client view.
type Wire[S any] struct {
	// ViewSchema validates the wire payload before it leaves the host (zod
	// `viewSchema.parse`); nil accepts every value.
	ViewSchema func(view any) error
	// View maps state → wire payload. The live drive keeps the two latest raw
	// results and compares them by identity; an object-valued view must reuse
	// its reference to suppress publication across internal-only changes.
	View func(state S) any
	// NoSummary is DSH `summary: false`: a Session summary leaves this key out.
	NoSummary bool
}

// DecodeJSONState returns a StateSchema that decodes the row into S with
// encoding/json and then runs validate (nil accepts).
func DecodeJSONState[S any](validate func(S) error) func(json.RawMessage) (S, error) {
	return func(raw json.RawMessage) (S, error) {
		var state S
		if err := json.Unmarshal(raw, &state); err != nil {
			return state, err
		}
		if validate != nil {
			if err := validate(state); err != nil {
				return state, err
			}
		}
		return state, nil
	}
}

// ProjectionChange is one entry of an event-level change: a unit's key and
// its schema-validated view.
type ProjectionChange struct {
	Key ProjectionKey `json:"key"`
	Val any           `json:"val"`
}

// ProjectionChangeListener is called when one unit's raw view changed by
// identity for one session; seq is the causing event's seq.
type ProjectionChangeListener func(s *session.Session, key ProjectionKey, value any, seq session.SessionSeq)

// ProjectionEventChangeListener is called once per committed event that
// changed at least one client-visible unit's raw view.
type ProjectionEventChangeListener func(s *session.Session, changes []ProjectionChange, seq session.SessionSeq)

// ProjectionKeySelection is one read's client-visible key selection. Build
// one from a list with KeySelection; nil selects every key. SummaryKeys
// returns a stable selection.
type ProjectionKeySelection = map[ProjectionKey]struct{}

// KeySelection builds a selection from an explicit key list.
func KeySelection(keys ...ProjectionKey) ProjectionKeySelection {
	set := make(ProjectionKeySelection, len(keys))
	for _, key := range keys {
		set[key] = struct{}{}
	}
	return set
}

func selected(keys ProjectionKeySelection, key ProjectionKey) bool {
	if keys == nil {
		return true
	}
	_, ok := keys[key]
	return ok
}

// ProjectionSnapshot is one consistent read cut over registered
// client-visible units for one session. AsOfSeq is the seq of the last event
// every value reflects (-1 for an empty log).
type ProjectionSnapshot struct {
	AsOfSeq session.SessionSeqCursor `json:"asOfSeq"`
	Values  SessionProjectionValues  `json:"values"`
}

// ProjectionCheckpointRow is one unit's checkpoint: its internal state as
// detached plain JSON, the seq of the last folded event, and the unit
// stateVersion that produced it. JSON member order matches DSH.
type ProjectionCheckpointRow struct {
	Ver int                      `json:"ver"`
	Seq session.SessionSeqCursor `json:"seq"`
	Val json.RawMessage          `json:"val"`
}

// ProjectionCheckpoint is checkpoint rows keyed by projection key (one
// session's persisted cache value).
type ProjectionCheckpoint = map[ProjectionKey]ProjectionCheckpointRow

// erasedDefinition is the type-erased unit the drive machinery works with.
type erasedDefinition struct {
	key          ProjectionKey
	decode       func(json.RawMessage) (any, error)
	init         func(session.SessionHeader, session.SessionLogOffset) any
	apply        func(any, session.SessionEvent) any
	wire         *erasedWire
	stateVersion int
}

type erasedWire struct {
	validate func(any) error
	view     func(any) any
	summary  bool
}

func (w *erasedWire) parse(state any) (any, error) {
	value := w.view(state)
	if w.validate != nil {
		if err := w.validate(value); err != nil {
			return nil, err
		}
	}
	return value, nil
}

// viewSlot is one cached raw view; ok=false is DSH `undefined` (no cached
// comparison).
type viewSlot struct {
	value any
	ok    bool
}

// unitCell is the per-session per-unit watermark and fixed view buffer.
type unitCell struct {
	state       any
	observedSeq session.SessionSeqCursor
	views       [2]viewSlot
}

// registration is one shared unit and its per-session cells. refs counts
// live registrants; 0 marks a released predecessor.
type registration struct {
	def   *erasedDefinition
	cells map[weak.Pointer[session.Session]]*unitCell
	refs  int
}

type changeListenerEntry struct{ fn ProjectionChangeListener }

type eventListenerEntry struct{ fn ProjectionEventChangeListener }

// SessionProjectionRegistry is `ctx.sessionProjections`: the projection
// unit table and its drive. The service subscribes to `session/event` once;
// every committed event passes every registered unit's Apply (eager drive).
// Cells build lazily. Registrants sharing a key share one counted unit; the
// last release removes the unit from live drives, restores, and client
// snapshots, while checkpoints keep each Session's last cell until the key
// registers again. Retained handles still fold new events on demand.
//
// Safe for concurrent use: the table and every cell are guarded by one
// mutex, and listeners run outside it.
type SessionProjectionRegistry struct {
	ctx cordis.Context

	mu            sync.Mutex
	order         []ProjectionKey
	registrations map[ProjectionKey]*registration
	summaryKeySet ProjectionKeySelection
	listeners     []*changeListenerEntry
	eventLists    []*eventListenerEntry
	deprecated    map[ProjectionKey]bool
}

// NewSessionProjectionRegistry creates the registry and installs its
// `session/created` and `session/event` listeners on ctx.
func NewSessionProjectionRegistry(ctx cordis.Context) (*SessionProjectionRegistry, error) {
	r := &SessionProjectionRegistry{
		ctx:           ctx,
		registrations: map[ProjectionKey]*registration{},
		deprecated:    map[ProjectionKey]bool{},
	}
	if _, err := session.OnCreated(ctx, func(s *session.Session) error {
		if s.Seq() != 0 {
			return nil
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, key := range r.order {
			reg := r.registrations[key]
			if reg.refs == 0 {
				continue
			}
			if r.cellOf(reg, s) != nil {
				continue
			}
			r.setCell(reg, s, &unitCell{state: reg.def.init(s.Header(), s.InheritedEventCount()), observedSeq: -1})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if _, err := session.OnEvent(ctx, func(s *session.Session, event session.SessionEvent) {
		r.drive(s, event)
	}); err != nil {
		return nil, err
	}
	return r, nil
}

// Plugin mounts the registry as `sessionProjections` (DSH default-exports
// SessionProjectionRegistry, which injects nothing but listens to the
// `sessions` lifecycle events).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return ServiceName }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	registry, err := NewSessionProjectionRegistry(ctx)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, registry)
	return err
}

// --- weak per-session cells (DSH WeakMap<Session, UnitCell>) ---

func (r *SessionProjectionRegistry) cellOf(reg *registration, s *session.Session) *unitCell {
	return reg.cells[weak.Make(s)]
}

func (r *SessionProjectionRegistry) setCell(reg *registration, s *session.Session, cell *unitCell) {
	key := weak.Make(s)
	if _, exists := reg.cells[key]; !exists {
		runtime.AddCleanup(s, func(key weak.Pointer[session.Session]) {
			r.mu.Lock()
			defer r.mu.Unlock()
			delete(reg.cells, key)
		}, key)
	}
	reg.cells[key] = cell
}

// --- registration ---

// ProjectionHandle is an effect-owned registration with a reader retained
// independently of registration.
type ProjectionHandle[S any] struct {
	registry *SessionProjectionRegistry
	reg      *registration
	disposer *cordis.Disposer
}

// StateOf reads the current state, including after unregistering, by
// folding new Session events with this handle's original unit. Do not mutate
// the live value. After the final release, a read also advances the released
// cell that Checkpoint serves, until the key registers again.
func (h *ProjectionHandle[S]) StateOf(s *session.Session) S {
	h.registry.mu.Lock()
	cell, err := h.registry.cellFor(h.reg, s)
	if err != nil {
		// DSH's host-state read throws; a Go panic is that throw.
		h.registry.mu.Unlock()
		panic(err)
	}
	state := cell.state
	h.registry.mu.Unlock()
	return castState[S](state)
}

// ReaderFor creates a reader for one exact Session without reading state.
// The reader retains this unit after unregistration and owns no disposal.
func (h *ProjectionHandle[S]) ReaderFor(s *session.Session) func() S {
	return func() S { return h.StateOf(s) }
}

// Dispose unregisters from global drives and snapshots without invalidating
// this reader.
func (h *ProjectionHandle[S]) Dispose() { h.disposer.Dispose() }

// Disposer is the Cordis effect disposer of this registration.
func (h *ProjectionHandle[S]) Disposer() *cordis.Disposer { return h.disposer }

// foldUnit runs one unit fold and reports a refused fold as an error. DSH's
// `apply` throws; a reader face that returns an error translates that throw,
// while the host-state reads below (no error return) keep the throw.
func foldUnit(def *erasedDefinition, state any, event session.SessionEvent) (next any, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			next, err = state, foldFailure(recovered)
		}
	}()
	return def.apply(state, event), nil
}

// foldFailure renders a panic value as an error without losing an error value.
func foldFailure(value any) error {
	if err, ok := value.(error); ok {
		return err
	}
	return fmt.Errorf("%v", value)
}

func castState[S any](state any) S {
	if state == nil {
		var zero S
		return zero
	}
	return state.(S)
}

// Register installs one unit on owner's fiber (DSH
// `ctx.sessionProjections.register(definition)` from the registrant's
// context). Fiber or handle disposal releases one reference; the final
// release removes live participation. The registry is resolved from owner.
func Register[S any](owner cordis.Context, definition ProjectionDefinition[S]) (*ProjectionHandle[S], error) {
	registry, ok := owner.Get(Key)
	if !ok || registry == nil {
		return nil, errors.New("session projections: the sessionProjections service is not available")
	}
	return RegisterOn(registry, owner, definition)
}

// RegisterOn is Register against an explicit registry.
func RegisterOn[S any](registry *SessionProjectionRegistry, owner cordis.Context, definition ProjectionDefinition[S]) (*ProjectionHandle[S], error) {
	decode := definition.StateSchema
	if decode == nil {
		decode = DecodeJSONState[S](nil)
	}
	erased := &erasedDefinition{
		key: definition.Key,
		decode: func(raw json.RawMessage) (any, error) {
			state, err := decode(raw)
			return state, err
		},
		init: func(header session.SessionHeader, inherited session.SessionLogOffset) any {
			return definition.Init(header, inherited)
		},
		apply: func(state any, event session.SessionEvent) any {
			return definition.Apply(castState[S](state), event)
		},
		stateVersion: definition.StateVersion,
	}
	if wire := definition.Wire; wire != nil {
		erased.wire = &erasedWire{
			validate: wire.ViewSchema,
			view:     func(state any) any { return wire.View(castState[S](state)) },
			summary:  !wire.NoSummary,
		}
	}
	if definition.StateVersion < 0 || definition.StateVersion > maxSafeInteger {
		return nil, fmt.Errorf("session projection %s stateVersion must be a non-negative integer, got %d", jsonString(definition.Key), definition.StateVersion)
	}
	var reg *registration
	var refused error
	disposer, err := owner.EffectLabeled("sessionProjections.register()", func() cordis.Effect {
		registry.mu.Lock()
		defer registry.mu.Unlock()
		key := erased.key
		existing := registry.registrations[key]
		if existing == nil || existing.refs == 0 {
			reg = &registration{def: erased, cells: map[weak.Pointer[session.Session]]*unitCell{}, refs: 1}
			if existing == nil {
				registry.order = append(registry.order, key)
			}
			registry.registrations[key] = reg
			registry.summaryKeySet = nil
		} else {
			if existing.def.stateVersion != erased.stateVersion {
				refused = fmt.Errorf("session projection key %s is already registered at stateVersion %d; refusing to share it with stateVersion %d", jsonString(key), existing.def.stateVersion, erased.stateVersion)
				return nil
			}
			if summaryOf(existing.def) != summaryOf(erased) {
				refused = fmt.Errorf("session projection key %s is already registered with summary=%s; refusing to share it with summary=%s", jsonString(key), summaryOf(existing.def), summaryOf(erased))
				return nil
			}
			existing.refs++
			reg = existing
		}
		return cordis.Effect{cordis.CleanupOf(func() {
			registry.mu.Lock()
			defer registry.mu.Unlock()
			reg.refs--
			if reg.refs == 0 {
				registry.summaryKeySet = nil
			}
		})}
	})
	if err != nil {
		return nil, err
	}
	if refused != nil {
		disposer.Dispose()
		return nil, refused
	}
	return &ProjectionHandle[S]{registry: registry, reg: reg, disposer: disposer}, nil
}

// summaryOf renders `def.wire?.summary` the way DSH's String() does.
func summaryOf(def *erasedDefinition) string {
	if def.wire == nil {
		return "undefined"
	}
	return strconv.FormatBool(def.wire.summary)
}

// StateOf reads a currently registered unit after materializing every
// registered unit at the Session cursor. A released key has no value
// (ok=false). The first read of each key logs one deprecation warning.
//
// Deprecated: Use an awaited registration's handle.StateOf(session) or the
// owning domain service.
func (r *SessionProjectionRegistry) StateOf(s *session.Session, key ProjectionKey) (any, bool) {
	r.mu.Lock()
	warn := !r.deprecated[key]
	r.deprecated[key] = true
	r.mu.Unlock()
	if warn {
		r.ctx.Logger().Warn(fmt.Sprintf("sessionProjections.stateOf(session, %s) is deprecated; read handle.stateOf(session) from an awaited registration, or use the owning domain service", jsonString(key)), nil)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	reg := r.registrations[key]
	if reg == nil || reg.refs == 0 {
		return nil, false
	}
	r.materializeCells(s)
	cell, err := r.cellFor(reg, s)
	if err != nil {
		// DSH's host-state read throws; a Go panic is that throw.
		panic(err)
	}
	return cell.state, true
}

// OnChanged subscribes to the change feed on owner's fiber.
func (r *SessionProjectionRegistry) OnChanged(owner cordis.Context, listener ProjectionChangeListener) (func(), error) {
	entry := &changeListenerEntry{fn: listener}
	disposer, err := owner.EffectLabeled("sessionProjections.onChanged()", func() cordis.Effect {
		r.mu.Lock()
		r.listeners = append(r.listeners, entry)
		r.mu.Unlock()
		return cordis.Effect{cordis.CleanupOf(func() {
			r.mu.Lock()
			r.listeners = slices.DeleteFunc(r.listeners, func(e *changeListenerEntry) bool { return e == entry })
			r.mu.Unlock()
		})}
	})
	if err != nil {
		return nil, err
	}
	return disposer.Dispose, nil
}

// OnEventChanged subscribes to the event-level change feed on owner's
// fiber. The listener runs once per committed event after every unit was
// driven and after every OnChanged call for that event; if a unit or an
// OnChanged listener fails, it still receives the changes made before.
func (r *SessionProjectionRegistry) OnEventChanged(owner cordis.Context, listener ProjectionEventChangeListener) (func(), error) {
	entry := &eventListenerEntry{fn: listener}
	disposer, err := owner.EffectLabeled("sessionProjections.onEventChanged()", func() cordis.Effect {
		r.mu.Lock()
		r.eventLists = append(r.eventLists, entry)
		r.mu.Unlock()
		return cordis.Effect{cordis.CleanupOf(func() {
			r.mu.Lock()
			r.eventLists = slices.DeleteFunc(r.eventLists, func(e *eventListenerEntry) bool { return e == entry })
			r.mu.Unlock()
		})}
	})
	if err != nil {
		return nil, err
	}
	return disposer.Dispose, nil
}

// Snapshot is one consistent cut over every registered client-visible unit
// for one session, read from the watermark cache (missing cells fold lazily
// over the in-memory log). Only the selected units are computed. Each value
// passes its unit's ViewSchema.
func (r *SessionProjectionRegistry) Snapshot(s *session.Session, keys ProjectionKeySelection) (ProjectionSnapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	values := SessionProjectionValues{}
	for _, key := range r.order {
		reg := r.registrations[key]
		if reg.refs == 0 || reg.def.wire == nil || !selected(keys, key) {
			continue
		}
		cell, err := r.cellFor(reg, s)
		if err != nil {
			return ProjectionSnapshot{}, err
		}
		value, err := reg.def.wire.parse(cell.state)
		if err != nil {
			return ProjectionSnapshot{}, err
		}
		values[key] = value
	}
	return ProjectionSnapshot{AsOfSeq: cursorBefore(s.Seq()), Values: values}, nil
}

// CachedSnapshot reads only already-materialized client-visible cells
// without folding history; ok=false when no wire cell exists.
//
// Deprecated: Returns only values another read already computed and may omit
// keys; never use it to decide behavior.
func (r *SessionProjectionRegistry) CachedSnapshot(s *session.Session, keys ProjectionKeySelection) (ProjectionSnapshot, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	values := SessionProjectionValues{}
	asOfSeq, found := 0, false
	for _, key := range r.order {
		reg := r.registrations[key]
		if reg.refs == 0 || reg.def.wire == nil || !selected(keys, key) {
			continue
		}
		cell := r.cellOf(reg, s)
		if cell == nil {
			continue
		}
		value, err := reg.def.wire.parse(cell.state)
		if err != nil {
			return ProjectionSnapshot{}, false, err
		}
		values[key] = value
		if !found || cell.observedSeq < asOfSeq {
			asOfSeq, found = cell.observedSeq, true
		}
	}
	if !found {
		return ProjectionSnapshot{}, false, nil
	}
	return ProjectionSnapshot{AsOfSeq: asOfSeq, Values: values}, true, nil
}

// SummaryKeys returns the keys a Session summary carries: every registered
// client-visible key whose unit does not declare NoSummary. The returned set
// is the same instance until a registration or disposal changes the key
// table; do not mutate it.
// Keys returns every key ever registered, in registration order (DSH
// `registrations` Map iteration order; a released key keeps its slot). This
// is the member order of DSH checkpoint objects, which Go maps cannot carry.
func (r *SessionProjectionRegistry) Keys() []ProjectionKey {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ProjectionKey(nil), r.order...)
}

func (r *SessionProjectionRegistry) SummaryKeys() ProjectionKeySelection {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.summaryKeySet == nil {
		keys := ProjectionKeySelection{}
		for _, key := range r.order {
			reg := r.registrations[key]
			if reg.refs == 0 || reg.def.wire == nil || !reg.def.wire.summary {
				continue
			}
			keys[key] = struct{}{}
		}
		r.summaryKeySet = keys
	}
	return r.summaryKeySet
}

// Checkpoint is the state-level checkpoint of every persisted unit for one
// session. Every Val is a detached JSON copy. A released unit contributes
// the Session's last cell, when one exists.
func (r *SessionProjectionRegistry) Checkpoint(s *session.Session) (ProjectionCheckpoint, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rows := ProjectionCheckpoint{}
	for _, key := range r.order {
		reg := r.registrations[key]
		var cell *unitCell
		if reg.refs == 0 {
			cell = r.cellOf(reg, s)
		} else {
			advanced, err := r.cellFor(reg, s)
			if err != nil {
				return nil, err
			}
			cell = advanced
		}
		if cell == nil {
			continue
		}
		val, err := json.Marshal(cell.state)
		if err != nil {
			return nil, fmt.Errorf("session projection %s state is not plain JSON: %w", jsonString(key), err)
		}
		rows[key] = ProjectionCheckpointRow{Ver: reg.def.stateVersion, Seq: cell.observedSeq, Val: val}
	}
	return rows, nil
}

// RestoreFloor is the stored seq a Restore tail read over checkpoint must
// start at: one event below the lowest usable watermark (0 for an absent or
// version-mismatched row). ok=false when no live unit is registered.
func (r *SessionProjectionRegistry) RestoreFloor(checkpoint ProjectionCheckpoint) (session.SessionLogOffset, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	floor, found := 0, false
	for _, key := range r.order {
		reg := r.registrations[key]
		if reg.refs == 0 {
			continue
		}
		need := 0
		if row, ok := checkpoint[key]; ok && row.Ver == reg.def.stateVersion {
			need = max(row.Seq+1, 0)
		}
		if !found || need < floor {
			floor, found = need, true
		}
	}
	if !found {
		return 0, false
	}
	return session.SessionLogOffset(max(floor-1, 0)), true
}

// ViewCheckpoint views a checkpoint's rows without any log read: every
// registered client-visible unit whose row's `ver` matches serves the
// validated view of its validated stored state; mismatched, malformed, or
// absent rows leave their key absent.
func (r *SessionProjectionRegistry) ViewCheckpoint(checkpoint ProjectionCheckpoint, keys ProjectionKeySelection) (SessionProjectionValues, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	values := SessionProjectionValues{}
	for _, key := range r.order {
		reg := r.registrations[key]
		if reg.refs == 0 || reg.def.wire == nil || !selected(keys, key) {
			continue
		}
		row, ok := checkpoint[key]
		if !ok || row.Ver != reg.def.stateVersion {
			continue
		}
		state, err := reg.def.decode(row.Val)
		if err != nil {
			continue
		}
		value, err := reg.def.wire.parse(state)
		if err != nil {
			return nil, err
		}
		values[key] = value
	}
	return values, nil
}

// RestoreResult is Restore's snapshot cut and refreshed checkpoint rows.
type RestoreResult struct {
	Snapshot   ProjectionSnapshot
	Checkpoint ProjectionCheckpoint
}

// Restore is the cold read: fold every live unit over a stored log suffix,
// seeding each from its checkpoint row when usable. Call with the stored
// events at or past RestoreFloor(checkpoint) and that floor as baseSeq. A
// row is usable iff its `ver` matches, `seq >= baseSeq-1`, and `seq <=` the
// supplied end; an unusable row refolds from Init, which fails when
// baseSeq > 0 (re-read from seq 0).
func (r *SessionProjectionRegistry) Restore(
	checkpoint ProjectionCheckpoint,
	events []session.SessionEvent,
	baseSeq session.SessionLogOffset,
	header session.SessionHeader,
	inheritedEventCount session.SessionLogOffset,
) (RestoreResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	restored, err := r.restoreLocked(checkpoint, events, baseSeq, header, inheritedEventCount)
	if err != nil {
		return RestoreResult{}, err
	}
	rows := ProjectionCheckpoint{}
	for _, unit := range restored.units {
		val, err := json.Marshal(unit.state)
		if err != nil {
			return RestoreResult{}, fmt.Errorf("session projection %s state is not plain JSON: %w", jsonString(unit.reg.def.key), err)
		}
		rows[unit.reg.def.key] = ProjectionCheckpointRow{Ver: unit.reg.def.stateVersion, Seq: restored.endSeq, Val: val}
	}
	return RestoreResult{Snapshot: restored.snapshot, Checkpoint: rows}, nil
}

type restoredUnit struct {
	reg   *registration
	state any
}

type restoredCut struct {
	snapshot ProjectionSnapshot
	endSeq   session.SessionSeqCursor
	units    []restoredUnit
}

func (r *SessionProjectionRegistry) restoreLocked(
	checkpoint ProjectionCheckpoint,
	events []session.SessionEvent,
	baseSeq session.SessionLogOffset,
	header session.SessionHeader,
	inheritedEventCount session.SessionLogOffset,
) (restoredCut, error) {
	endSeq := cursorBefore(baseSeq)
	if len(events) > 0 {
		endSeq = int(events[len(events)-1].Seq)
	}
	beforeBase := cursorBefore(baseSeq)
	values := SessionProjectionValues{}
	var units []restoredUnit
	for _, key := range r.order {
		reg := r.registrations[key]
		if reg.refs == 0 {
			continue
		}
		def := reg.def
		row, hasRow := checkpoint[key]
		usable := hasRow && row.Ver == def.stateVersion && row.Seq >= beforeBase && row.Seq <= endSeq
		if !usable && baseSeq > 0 {
			return restoredCut{}, fmt.Errorf("session projection %s cannot restore from seq %d: its checkpoint row is missing, version-mismatched, or beyond the supplied log end; re-read from seq 0", jsonString(key), baseSeq)
		}
		var state any
		from := beforeBase
		if usable {
			decoded, err := def.decode(row.Val)
			if err != nil {
				return restoredCut{}, err
			}
			state, from = decoded, row.Seq
		} else {
			state = def.init(header, inheritedEventCount)
		}
		for index := from - int(baseSeq) + 1; index < len(events); index++ {
			expected := int(baseSeq) + index
			if index < 0 || int(events[index].Seq) != expected {
				return restoredCut{}, fmt.Errorf("session projection %s cannot restore across missing seq %d", jsonString(key), expected)
			}
			next, err := foldUnit(def, state, events[index])
			if err != nil {
				return restoredCut{}, err
			}
			state = next
		}
		if def.wire != nil {
			value, err := def.wire.parse(state)
			if err != nil {
				return restoredCut{}, err
			}
			values[key] = value
		}
		units = append(units, restoredUnit{reg: reg, state: state})
	}
	return restoredCut{snapshot: ProjectionSnapshot{AsOfSeq: endSeq, Values: values}, endSeq: endSeq, units: units}, nil
}

// Hydrate restores an exact cut and installs its states on the supplied
// prepared Session. A later publication reuses these cells; ordinary live
// reads and event drive advance any constructor-owned suffix exactly once.
func (r *SessionProjectionRegistry) Hydrate(
	s *session.Session,
	checkpoint ProjectionCheckpoint,
	events []session.SessionEvent,
	baseSeq session.SessionLogOffset,
) (ProjectionSnapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	endSeq := cursorBefore(baseSeq)
	if len(events) > 0 {
		endSeq = int(events[len(events)-1].Seq)
	}
	complete := true
	for _, key := range r.order {
		reg := r.registrations[key]
		if reg.refs == 0 {
			continue
		}
		if current := r.cellOf(reg, s); current == nil || current.observedSeq != endSeq {
			complete = false
			break
		}
	}
	if complete {
		values := SessionProjectionValues{}
		for _, key := range r.order {
			reg := r.registrations[key]
			if reg.refs == 0 || reg.def.wire == nil {
				continue
			}
			value, err := reg.def.wire.parse(r.cellOf(reg, s).state)
			if err != nil {
				return ProjectionSnapshot{}, err
			}
			values[key] = value
		}
		return ProjectionSnapshot{AsOfSeq: endSeq, Values: values}, nil
	}
	restored, err := r.restoreLocked(checkpoint, events, baseSeq, s.Header(), s.InheritedEventCount())
	if err != nil {
		return ProjectionSnapshot{}, err
	}
	for _, unit := range restored.units {
		if current := r.cellOf(unit.reg, s); current != nil && current.observedSeq > restored.endSeq {
			continue
		}
		r.setCell(unit.reg, s, &unitCell{state: unit.state, observedSeq: restored.endSeq})
	}
	return restored.snapshot, nil
}

// --- drive machinery (callers hold r.mu) ---

func (r *SessionProjectionRegistry) materializeCells(s *session.Session) {
	for _, key := range r.order {
		reg := r.registrations[key]
		if reg.refs == 0 {
			continue
		}
		if _, err := r.cellFor(reg, s); err != nil {
			// DSH's host-state read throws; a Go panic is that throw.
			panic(err)
		}
	}
}

func buildCell(def *erasedDefinition, header session.SessionHeader, inherited session.SessionLogOffset, events []session.SessionEvent) (*unitCell, error) {
	state := def.init(header, inherited)
	for _, event := range events {
		next, err := foldUnit(def, state, event)
		if err != nil {
			return nil, err
		}
		state = next
	}
	observed := -1
	if len(events) > 0 {
		observed = int(events[len(events)-1].Seq)
	}
	return &unitCell{state: state, observedSeq: observed}, nil
}

// cellFor reads (or lazily builds, folding the full in-memory log) one
// unit's cell, advancing it to the Session's current cursor.
func (r *SessionProjectionRegistry) cellFor(reg *registration, s *session.Session) (*unitCell, error) {
	cell := r.cellOf(reg, s)
	if cell == nil {
		//nolint:staticcheck // DSH: existing Session history read; migration deferred.
		built, err := buildCell(reg.def, s.Header(), s.InheritedEventCount(), s.SnapshotEvents(0, -1))
		if err != nil {
			return nil, err
		}
		cell = built
		r.setCell(reg, s, cell)
	} else if err := advanceCell(reg.def, cell, s, cursorBefore(s.Seq())); err != nil {
		return nil, err
	}
	return cell, nil
}

// advanceCell advances one existing cell through a contiguous Session prefix.
func advanceCell(def *erasedDefinition, cell *unitCell, s *session.Session, throughSeq session.SessionSeqCursor) error {
	for seq := cell.observedSeq + 1; seq <= throughSeq; seq++ {
		//nolint:staticcheck // DSH: existing Session history read; migration deferred.
		event, ok := s.EventAt(session.SessionSeq(seq))
		if !ok || int(event.Seq) != seq {
			return fmt.Errorf("session projection %s cannot advance across missing seq %d", jsonString(def.key), seq)
		}
		next, err := foldUnit(def, cell.state, event)
		if err != nil {
			// The refused event is not consumed: a later read retries and
			// reports the same contradiction (DSH leaves the cell un-advanced).
			return err
		}
		if !sameValue(next, cell.state) {
			cell.views[0] = cell.views[1]
			cell.views[1] = viewSlot{}
		}
		cell.state = next
		cell.observedSeq = seq
	}
	return nil
}

type pendingChange struct {
	key   ProjectionKey
	value any
}

// drive is the eager drive: pass one committed event through every unit,
// then notify per-key listeners for each changed raw view, then event
// listeners once. When a unit fails, event listeners still receive the
// changes collected before the failure, and the failure then propagates.
func (r *SessionProjectionRegistry) drive(s *session.Session, event session.SessionEvent) {
	var changes []pendingChange
	var failure any
	r.mu.Lock()
	listeners := slices.Clone(r.listeners)
	eventLists := slices.Clone(r.eventLists)
	observed := len(listeners) > 0 || len(eventLists) > 0
	func() {
		defer func() {
			if p := recover(); p != nil {
				failure = p
			}
		}()
		for _, key := range r.order {
			reg := r.registrations[key]
			if reg.refs == 0 {
				continue
			}
			cell := r.cellOf(reg, s)
			if cell != nil && cell.observedSeq >= int(event.Seq) {
				continue
			}
			if cell == nil {
				// Late build mid-stream: fold history before this event.
				//nolint:staticcheck // DSH: existing Session history read; migration deferred.
				built, err := buildCell(reg.def, s.Header(), s.InheritedEventCount(), s.SnapshotEvents(0, session.SessionLogOffset(event.Seq)))
				if err != nil {
					panic(err)
				}
				cell = built
				r.setCell(reg, s, cell)
			} else if err := advanceCell(reg.def, cell, s, int(event.Seq)-1); err != nil {
				panic(err)
			}
			previous := cell.state
			next := reg.def.apply(previous, event)
			changed := !sameValue(next, previous)
			cell.state = next
			cell.observedSeq = int(event.Seq)
			wire := reg.def.wire
			if changed && wire != nil {
				cell.views[0] = cell.views[1]
				if observed {
					cell.views[1] = viewSlot{value: wire.view(next), ok: true}
					if !cell.views[0].ok || !sameValue(cell.views[0].value, cell.views[1].value) {
						value := cell.views[1].value
						if wire.validate != nil {
							if err := wire.validate(value); err != nil {
								panic(err)
							}
						}
						changes = append(changes, pendingChange{key: key, value: value})
					}
				} else {
					cell.views[1] = viewSlot{}
				}
			}
		}
	}()
	r.mu.Unlock()

	if len(changes) > 0 && len(eventLists) > 0 {
		defer func() {
			list := make([]ProjectionChange, len(changes))
			for i, change := range changes {
				list[i] = ProjectionChange{Key: change.key, Val: change.value}
			}
			for _, entry := range eventLists {
				entry.fn(s, list, event.Seq)
			}
		}()
	}
	for _, change := range changes {
		for _, entry := range listeners {
			entry.fn(s, change.key, change.value, event.Seq)
		}
	}
	if failure != nil {
		panic(failure)
	}
}

// --- helpers ---

const maxSafeInteger = 1<<53 - 1

// cursorBefore converts a log offset to the inclusive cursor before it.
func cursorBefore(offset session.SessionLogOffset) session.SessionSeqCursor {
	if offset == 0 {
		return -1
	}
	return int(offset) - 1
}

func jsonString(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}

// sameValue is DSH `Object.is` over Go values: reference identity for
// pointers, maps, channels, functions, and slices (data pointer + length);
// `==` for other comparable values (NaN equals NaN); otherwise unequal.
func sameValue(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Type() != vb.Type() {
		return false
	}
	switch va.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Chan, reflect.Func, reflect.UnsafePointer:
		return va.Pointer() == vb.Pointer()
	case reflect.Slice:
		return va.Pointer() == vb.Pointer() && va.Len() == vb.Len()
	case reflect.Float32, reflect.Float64:
		fa, fb := va.Float(), vb.Float()
		if math.IsNaN(fa) && math.IsNaN(fb) {
			return true
		}
		return fa == fb && math.Signbit(fa) == math.Signbit(fb)
	}
	if !va.Comparable() || !vb.Comparable() {
		return false
	}
	return a == b
}
