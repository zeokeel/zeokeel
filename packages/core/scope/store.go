// Port of DSH packages/core/scope/src/store.ts.
//
// Shared insertion-ordered storage and effect ownership for scope-aware
// registries.

package scope

import (
	"fmt"
	"iter"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// ScopeLayer is one scope's aggregate contribution to a registry.
type ScopeLayer interface {
	// IsEmpty reports whether every table in this layer is empty.
	IsEmpty() bool
}

// slot is one insertion; removed slots stay in the generation's order list so
// live iterators skip them (JavaScript Map iteration semantics).
type slot[K comparable, V any] struct {
	key     K
	value   V
	removed bool
}

// table is one generation of an insertion-ordered map.
type table[K comparable, V any] struct {
	order []*slot[K, V]
	index map[K]*slot[K, V]
}

func newTable[K comparable, V any]() *table[K, V] {
	return &table[K, V]{index: map[K]*slot[K, V]{}}
}

// ordered is the insertion-ordered storage shared by both entry tables:
// iterators are live within one nonempty generation; draining the table
// detaches them from later insertions.
type ordered[K comparable, V any] struct {
	mu   sync.Mutex
	data *table[K, V]
}

func (o *ordered[K, V]) init() {
	if o.data == nil {
		o.data = newTable[K, V]()
	}
}

func (o *ordered[K, V]) add(key K, value V) func() {
	data := o.data
	entry := &slot[K, V]{key: key, value: value}
	data.order = append(data.order, entry)
	data.index[key] = entry
	active := true
	return func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		if !active {
			return
		}
		active = false
		entry.removed = true
		delete(data.index, key)
		if len(data.index) == 0 && o.data == data {
			o.data = newTable[K, V]()
		}
	}
}

// walk iterates the generation current at the call, live.
func (o *ordered[K, V]) walk() iter.Seq2[K, V] {
	o.mu.Lock()
	o.init()
	data := o.data
	o.mu.Unlock()
	return func(yield func(K, V) bool) {
		for i := 0; ; i++ {
			o.mu.Lock()
			if i >= len(data.order) {
				o.mu.Unlock()
				return
			}
			entry := data.order[i]
			key, value, removed := entry.key, entry.value, entry.removed
			o.mu.Unlock()
			if removed {
				continue
			}
			if !yield(key, value) {
				return
			}
		}
	}
}

func (o *ordered[K, V]) size() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.init()
	return len(o.data.index)
}

// NamedEntries are insertion-ordered named entries with caller-owned
// duplicate diagnostics. Values are borrowed; each successful insertion
// returns an idempotent undo for that exact entry.
type NamedEntries[V any] struct {
	store          ordered[string, V]
	duplicateError func(name string) error
}

// NewNamedEntries creates a table whose duplicate insertions fail with
// duplicateError(name).
func NewNamedEntries[V any](duplicateError func(name string) error) *NamedEntries[V] {
	return &NamedEntries[V]{duplicateError: duplicateError}
}

// Insert inserts one unique name, returning an idempotent undo that removes
// only this insertion.
func (n *NamedEntries[V]) Insert(name string, value V) (func(), error) {
	n.store.mu.Lock()
	defer n.store.mu.Unlock()
	n.store.init()
	if _, dup := n.store.data.index[name]; dup {
		if n.duplicateError == nil {
			return nil, fmt.Errorf("duplicate entry: %s", name)
		}
		return nil, n.duplicateError(name)
	}
	return n.store.add(name, value), nil
}

// Get reads one named value.
func (n *NamedEntries[V]) Get(name string) (V, bool) {
	n.store.mu.Lock()
	defer n.store.mu.Unlock()
	n.store.init()
	entry, ok := n.store.data.index[name]
	if !ok {
		var zero V
		return zero, false
	}
	return entry.value, true
}

// Has tests one name for membership.
func (n *NamedEntries[V]) Has(name string) bool {
	_, ok := n.Get(name)
	return ok
}

// Keys iterates live names in insertion order.
func (n *NamedEntries[V]) Keys() iter.Seq[string] {
	all := n.store.walk()
	return func(yield func(string) bool) {
		for key := range all {
			if !yield(key) {
				return
			}
		}
	}
}

// Entries iterates live entries in insertion order.
func (n *NamedEntries[V]) Entries() iter.Seq2[string, V] { return n.store.walk() }

// Values iterates live values in insertion order.
func (n *NamedEntries[V]) Values() iter.Seq[V] {
	all := n.store.walk()
	return func(yield func(V) bool) {
		for _, value := range all {
			if !yield(value) {
				return
			}
		}
	}
}

// IsEmpty reports whether this table has no entries.
func (n *NamedEntries[V]) IsEmpty() bool { return n.store.size() == 0 }

// AnonymousEntries are insertion-ordered anonymous entries with independent
// registration identity: equal values remain separate registrations.
type AnonymousEntries[V any] struct {
	store ordered[*struct{ _ byte }, V]
}

// Append appends one independently owned value, returning an idempotent undo
// for this exact append.
func (a *AnonymousEntries[V]) Append(value V) func() {
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	a.store.init()
	return a.store.add(&struct{ _ byte }{}, value)
}

// Values iterates live values in insertion order.
func (a *AnonymousEntries[V]) Values() iter.Seq[V] {
	all := a.store.walk()
	return func(yield func(V) bool) {
		for _, value := range all {
			if !yield(value) {
				return
			}
		}
	}
}

// IsEmpty reports whether this table has no entries.
func (a *AnonymousEntries[V]) IsEmpty() bool { return a.store.size() == 0 }

// ScopedLayers own the global and exact-scope layers for one registry. Reads
// never create scoped layers; registrations derive both visibility and effect
// ownership from the supplied Cordis context, collect undo before
// notification, and reclaim only a completely empty aggregate layer.
type ScopedLayers[L ScopeLayer] struct {
	// Global is the eagerly constructed context-global layer.
	Global L

	mu          sync.Mutex
	scoped      map[ScopeKey]L
	createLayer func(scope ScopeKey) (L, error)
	onChange    func() error
}

// NewScopedLayers constructs the global layer eagerly. onChange may be nil.
func NewScopedLayers[L ScopeLayer](createLayer func(scope ScopeKey) (L, error), onChange func() error) (*ScopedLayers[L], error) {
	global, err := createLayer(nil)
	if err != nil {
		return nil, err
	}
	return &ScopedLayers[L]{Global: global, scoped: map[ScopeKey]L{}, createLayer: createLayer, onChange: onChange}, nil
}

// Peek reads an existing exact-scope overlay without creating one.
// Deliberately chain-blind: use ChainLayers where inheritance is the point.
func (s *ScopedLayers[L]) Peek(scope ScopeKey) (L, bool) {
	var zero L
	if scope == nil {
		return zero, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	layer, ok := s.scoped[scope]
	return layer, ok
}

// ChainLayers returns the existing overlays along the scope's parent chain,
// farthest ancestor first and the exact scope last.
func (s *ScopedLayers[L]) ChainLayers(scope ScopeKey) []L {
	chain := ScopeChainOf(scope)
	layers := []L{}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(chain) - 1; i >= 0; i-- {
		if layer, ok := s.scoped[chain[i]]; ok {
			layers = append(layers, layer)
		}
	}
	return layers
}

// Merged is an insertion-ordered effective map (DSH `Map<string, V>`).
type Merged[V any] struct {
	// Names in insertion order (a shadowed name keeps its first position).
	Names  []string
	Values map[string]V
}

func (m *Merged[V]) set(name string, value V) {
	if _, ok := m.Values[name]; !ok {
		m.Names = append(m.Names, name)
	}
	m.Values[name] = value
}

// Merge materializes global named entries followed by scope-chain shadows,
// farthest ancestor first, so the nearest scope's entry wins a name.
func Merge[L ScopeLayer, V any](s *ScopedLayers[L], scope ScopeKey, pick func(layer L) *NamedEntries[V]) *Merged[V] {
	merged := &Merged[V]{Values: map[string]V{}}
	for name, value := range pick(s.Global).Entries() {
		merged.set(name, value)
	}
	for _, layer := range s.ChainLayers(scope) {
		for name, value := range pick(layer).Entries() {
			merged.set(name, value)
		}
	}
	return merged
}

// EffectOptions are the Cordis effect label and the change notification.
type EffectOptions struct {
	Label string
	// NoNotify suppresses onChange (DSH `notify: false`).
	NoNotify bool
}

// Effect attaches one synchronous layer mutation to its registration
// context; it returns the exact disposer of the context effect. A failing
// layer factory, action or notification rolls the registration back and
// returns the error.
func (s *ScopedLayers[L]) Effect(ctx cordis.Context, action func(layer L) (func(), error), options EffectOptions) (*cordis.Disposer, error) {
	scope := ScopeOf(ctx)
	notify := !options.NoNotify
	var failure error
	disposer, err := ctx.EffectLabeled(options.Label, func() cordis.Effect {
		var layer L
		created := false
		if scope == nil {
			layer = s.Global
		} else {
			s.mu.Lock()
			existing, ok := s.scoped[scope]
			s.mu.Unlock()
			if ok {
				layer = existing
			} else {
				fresh, err := s.createLayer(scope)
				if err != nil {
					failure = err
					return nil
				}
				layer = fresh
				s.mu.Lock()
				s.scoped[scope] = layer
				s.mu.Unlock()
				created = true
			}
		}
		undo, err := action(layer)
		if err != nil {
			if scope != nil && created && layer.IsEmpty() {
				s.mu.Lock()
				delete(s.scoped, scope)
				s.mu.Unlock()
			}
			failure = err
			return nil
		}
		cleanup := func() {
			if undo != nil {
				undo()
			}
			if scope != nil && layer.IsEmpty() {
				s.mu.Lock()
				if current, ok := s.scoped[scope]; ok && any(current) == any(layer) {
					delete(s.scoped, scope)
				}
				s.mu.Unlock()
			}
			if notify {
				_ = s.change()
			}
		}
		if notify {
			if err := s.change(); err != nil {
				// DSH: the throw after `yield` unwinds the generator effect,
				// running its yielded cleanup.
				failure = err
				cleanup()
				return nil
			}
		}
		return cordis.Effect{cleanup}
	})
	if err != nil {
		return nil, err
	}
	if failure != nil {
		disposer.Dispose()
		return nil, failure
	}
	return disposer, nil
}

func (s *ScopedLayers[L]) change() error {
	if s.onChange == nil {
		return nil
	}
	return s.onChange()
}
