// Port of DSH packages/core/scope/src/index.ts.
//
// Scoped-context primitive: mint a Cordis context that tags registrations with
// an opaque identity and build routing-only event carriers for that identity.

package scope

import (
	"context"
	"errors"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// ScopeKey is an opaque, identity-compared scope key. Go compares keys with
// ==, so a key must be a comparable value; pointers give DSH's object
// identity. nil stands for DSH `undefined` (no scope).
type ScopeKey = any

// kScope is the Context metadata key written by CreateScope (DSH: the
// `dsh.scope` symbol).
const kScope = "dsh.scope"

// scopeTag wraps a key in context metadata.
type scopeTag struct{ key ScopeKey }

// ErrScopeCycle is DSH's cycle diagnostic.
var ErrScopeCycle = errors.New("dsh-scope: scope parent link would form a cycle")

// ErrScopeAlreadyBound is DSH's re-bind diagnostic.
var ErrScopeAlreadyBound = errors.New("dsh-scope: scope key is already bound to a parent; re-linking requires the binding returned by the original bind")

var (
	// scopeParents is the enclosing scope of each key (DSH: a WeakMap; see
	// PARITY.md — Go keeps the links for the key's process lifetime).
	scopeParentsMu sync.RWMutex
	scopeParents   = map[ScopeKey]ScopeKey{}
)

// ScopeParentBinding is the privileged handle to move one scope key's parent
// link.
type ScopeParentBinding struct{ key ScopeKey }

// Rebind re-links the bound key to a different parent, with the same cycle
// check as the bind. Valid only while nothing produced under the old parent is
// retained.
func (b *ScopeParentBinding) Rebind(parent ScopeKey) error {
	return linkScopeParent(b.key, parent)
}

// linkScopeParent is the cycle-checked write shared by the bind and every
// rebind; the caller must not hold scopeParentsMu.
func linkScopeParent(key, parent ScopeKey) error {
	scopeParentsMu.Lock()
	defer scopeParentsMu.Unlock()
	return linkScopeParentLocked(key, parent)
}

func linkScopeParentLocked(key, parent ScopeKey) error {
	for cursor := parent; cursor != nil; cursor = scopeParents[cursor] {
		if cursor == key {
			return ErrScopeCycle
		}
	}
	scopeParents[key] = parent
	return nil
}

// BindScopeParent binds parent as key's enclosing scope, once. A key that
// already has a parent fails with ErrScopeAlreadyBound; a link that would
// close a cycle fails with ErrScopeCycle.
func BindScopeParent(key, parent ScopeKey) (*ScopeParentBinding, error) {
	scopeParentsMu.Lock()
	defer scopeParentsMu.Unlock()
	if _, bound := scopeParents[key]; bound {
		return nil, ErrScopeAlreadyBound
	}
	if err := linkScopeParentLocked(key, parent); err != nil {
		return nil, err
	}
	return &ScopeParentBinding{key: key}, nil
}

// ScopeParentOf reads one key's enclosing scope (nil for a root scope).
func ScopeParentOf(key ScopeKey) ScopeKey {
	if key == nil {
		return nil
	}
	scopeParentsMu.RLock()
	defer scopeParentsMu.RUnlock()
	return scopeParents[key]
}

// ScopeChainOf returns the chain from a key to its root ancestor,
// nearest-first: [key, parent, grandparent, …]; nil gives the empty chain.
func ScopeChainOf(key ScopeKey) []ScopeKey {
	chain := []ScopeKey{}
	scopeParentsMu.RLock()
	defer scopeParentsMu.RUnlock()
	for cursor := key; cursor != nil; cursor = scopeParents[cursor] {
		chain = append(chain, cursor)
	}
	return chain
}

// Scope is a minted registration scope and its quiescent disposal boundaries.
type Scope struct {
	// Ctx is the context through which scope-owned registrations are made.
	Ctx cordis.Context
	// RawDispose is the exact Cordis disposer of the backing fiber, used when
	// nesting this scope in an ordered composite effect.
	RawDispose func() error
	fiber      *cordis.Fiber
	once       sync.Once
	err        error
}

// Dispose disposes every scope-owned registration, awaiting asynchronous
// cleanups; racing calls await the same completion.
func (s *Scope) Dispose() error {
	s.once.Do(func() { s.err = s.fiber.DisposeAsync(context.Background()) })
	return s.err
}

// scopePlugin is the shared no-op plugin used as the backing scope fiber.
type scopePlugin struct{}

func (scopePlugin) Name() string                                { return "scope" }
func (scopePlugin) Activate(cordis.Context, cordis.Value) error { return nil }

// CreateScopeOptions are the options accepted by CreateScope.
type CreateScopeOptions struct {
	// Parent is the enclosing scope bound via BindScopeParent before the scope
	// is usable; the binding stays internal.
	Parent ScopeKey
}

// CreateScope mints a scope under ctx. The scoped context inherits the minting
// plugin's dependency API and owns every registration made through it.
func CreateScope(ctx cordis.Context, key ScopeKey, options *CreateScopeOptions) (*Scope, error) {
	if options != nil && options.Parent != nil {
		if _, err := BindScopeParent(key, options.Parent); err != nil {
			return nil, err
		}
	}
	fiber, err := ctx.Plugin(scopePlugin{}, nil)
	if err != nil {
		return nil, err
	}
	fiberCtx, ok := fiber.Context()
	if !ok {
		return nil, cordis.ErrDisposed
	}
	meta := cordis.NewContextMeta()
	meta.Insert(kScope, scopeTag{key})
	return &Scope{Ctx: fiberCtx.ExtendMeta(*meta), RawDispose: fiber.Dispose, fiber: fiber}, nil
}

// ScopeOf reads the nearest scope tag inherited by a context (nil for an
// unscoped context).
func ScopeOf(ctx cordis.Context) ScopeKey {
	tag, ok := cordis.Meta[scopeTag](ctx, kScope)
	if !ok {
		return nil
	}
	return tag.key
}

// Filterer is a subject with a Cordis receiver filter (DSH
// `[Context.filter](ctx)`), preserved by ScopeTarget.
type Filterer interface {
	Filter(ctx cordis.Context) bool
}

// Scoped is a routing-only event receiver built by ScopeTarget. It does not
// expose the subject; event payloads carry the real subject.
type Scoped struct {
	base Filterer
	key  ScopeKey
}

// Filter is the carrier's Cordis receiver filter: it preserves the base
// filter, admits untagged listener contexts, and admits tagged ones for a
// matching key or any of its ancestors.
func (s *Scoped) Filter(ctx cordis.Context) bool {
	if s.base != nil && !s.base.Filter(ctx) {
		return false
	}
	tag := ScopeOf(ctx)
	if tag == nil {
		return true
	}
	scopeParentsMu.RLock()
	defer scopeParentsMu.RUnlock()
	for cursor := s.key; cursor != nil; cursor = scopeParents[cursor] {
		if cursor == tag {
			return true
		}
	}
	return false
}

// ScopeTarget builds an opaque receiver for key (nil for an unscoped
// subject). A base implementing Filterer keeps its filter.
func ScopeTarget(base any, key ScopeKey) *Scoped {
	carrier := &Scoped{key: key}
	if filterer, ok := base.(Filterer); ok {
		carrier.base = filterer
	}
	return carrier
}

// IsScopeCarrier tests whether a value is a scope carrier.
func IsScopeCarrier(value any) bool {
	carrier, ok := value.(*Scoped)
	return ok && carrier != nil
}

// CarrierKeyOf reads a carrier's routing key (nil for an unkeyed carrier or a
// non-carrier).
func CarrierKeyOf(value any) ScopeKey {
	if carrier, ok := value.(*Scoped); ok && carrier != nil {
		return carrier.key
	}
	return nil
}
