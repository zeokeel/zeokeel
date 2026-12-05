// Port of DSH packages/fs/fs-observation-policy/src/index.ts.
//
// Event-only filesystem observation policy; it registers no service. A weak
// owner/target map records every authoritative presence/absence
// observation, single-slot intent listeners derive guards from that state,
// and the provider performs the atomic freshness/no-clobber check. Without
// this plugin, tools retain the bare provider's unconditional mutation
// behavior.

package fsobservationpolicy

import (
	"context"
	"fmt"
	"reflect"
	"runtime"
	"sync"
	"weak"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

// Name is the Cordis plugin name used by loader diagnostics.
const Name = "fs-observation-policy"

// ownerKey is the map identity of an owner: a weak pointer for a live
// *session.Session (collected sessions free their state), the owner itself
// otherwise.
type ownerKey struct {
	session weak.Pointer[session.Session]
	other   any
}

// ObservedStateGate is the per-context observed-file state and the `fs/*`
// decisions over it. One instance is created per Activate so disposal drops
// all state.
type ObservedStateGate struct {
	mu       sync.Mutex
	observed map[ownerKey]map[dshfs.FsTargetKey]dshfs.FsObservation
}

// NewObservedStateGate returns an empty gate.
func NewObservedStateGate() *ObservedStateGate {
	return &ObservedStateGate{observed: map[ownerKey]map[dshfs.FsTargetKey]dshfs.FsObservation{}}
}

// owner derives the observed-state owner from the opaque actor — normally
// the active agent session; nil when none can be derived (e.g. a direct
// tool call with no agent): such calls read freely but cannot satisfy the
// write/edit prior-observation policy.
func (g *ObservedStateGate) owner(actor any) any {
	view, ok := actor.(FsObservationActor)
	if !ok {
		return nil
	}
	owner := view.AgentSession()
	if owner == nil {
		return nil
	}
	if value := reflect.ValueOf(owner); value.Kind() == reflect.Pointer && value.IsNil() {
		return nil
	}
	return owner
}

func keyOf(owner any) ownerKey {
	if live, ok := owner.(*session.Session); ok {
		return ownerKey{session: weak.Make(live)}
	}
	return ownerKey{other: owner}
}

func (g *ObservedStateGate) get(owner any, targetKey dshfs.FsTargetKey) (dshfs.FsObservation, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	observation, ok := g.observed[keyOf(owner)][targetKey]
	return observation, ok
}

func (g *ObservedStateGate) set(owner any, targetKey dshfs.FsTargetKey, observation dshfs.FsObservation) {
	key := keyOf(owner)
	g.mu.Lock()
	defer g.mu.Unlock()
	byTarget, ok := g.observed[key]
	if !ok {
		byTarget = map[dshfs.FsTargetKey]dshfs.FsObservation{}
		g.observed[key] = byTarget
		if live, isSession := owner.(*session.Session); isSession {
			// WeakMap semantics: a collected session frees its state.
			runtime.AddCleanup(live, func(key ownerKey) {
				g.mu.Lock()
				defer g.mu.Unlock()
				delete(g.observed, key)
			}, key)
		}
	}
	byTarget[targetKey] = observation
}

// Clear drops all recorded state (disposal).
func (g *ObservedStateGate) Clear() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.observed = map[ownerKey]map[dshfs.FsTargetKey]dshfs.FsObservation{}
}

// WriteIntent decides the write intent: unseen or confirmed absent ⇒
// `createIfAbsent`; confirmed present ⇒ `replaceIfVersion` at the observed
// version.
func (g *ObservedStateGate) WriteIntent(target dshfs.FsTarget, actor any) *dshfs.FsWriteIntent {
	if owner := g.owner(actor); owner != nil {
		if prior, ok := g.get(owner, target.TargetKey); ok && prior.Kind == "present" {
			return &dshfs.FsWriteIntent{Kind: "replaceIfVersion", Version: prior.Version}
		}
	}
	return &dshfs.FsWriteIntent{Kind: "createIfAbsent"}
}

// EditIntent decides the edit version guard: unseen rejects with
// FS_NOT_OBSERVED, confirmed absence rejects with FS_NOT_FOUND, and presence
// supplies the observed version as the CAS basis.
func (g *ObservedStateGate) EditIntent(target dshfs.FsTarget, actor any) (*dshfs.FsVersion, error) {
	return g.requirePresent(target, actor, "edit")
}

// DeleteIntent requires the same authoritative present observation as editing.
func (g *ObservedStateGate) DeleteIntent(target dshfs.FsTarget, actor any) (*dshfs.FsVersion, error) {
	return g.requirePresent(target, actor, "delete")
}

func (g *ObservedStateGate) requirePresent(target dshfs.FsTarget, actor any, verb string) (*dshfs.FsVersion, error) {
	owner := g.owner(actor)
	var prior dshfs.FsObservation
	found := false
	if owner != nil {
		prior, found = g.get(owner, target.TargetKey)
	}
	if owner == nil || !found {
		return nil, dshfs.NewFsError(fmt.Sprintf("%s requires reading %q first", verb, target.DisplayPath), "FS_NOT_OBSERVED", nil)
	}
	if prior.Kind == "absent" {
		return nil, dshfs.NewFsError(fmt.Sprintf("cannot %s %q: not found", verb, target.DisplayPath), "FS_NOT_FOUND", nil)
	}
	version := prior.Version
	return &version, nil
}

// Observe records an authoritative present or absent observation for this
// owner and target.
func (g *ObservedStateGate) Observe(target dshfs.FsTarget, observation dshfs.FsObservation, actor any) {
	if owner := g.owner(actor); owner != nil {
		g.set(owner, target.TargetKey, observation)
	}
}

// Plugin is the Loader row `@deepseek-ai/dsh-fs-observation-policy`. No
// inject — it reads no services.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Activate registers the four `fs/*` listeners.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	gate := NewObservedStateGate()
	// Drop all recorded state on disposal so a reloaded plugin starts clean.
	if _, err := ctx.EffectLabeled("fs-observation-policy observed-state teardown", func() cordis.Effect {
		return cordis.Effect{gate.Clear}
	}); err != nil {
		return err
	}
	// fs/write-intent: occupy the single decision slot — do NOT call next().
	if _, err := dshfs.OnWriteIntent(ctx, func(_ context.Context, target dshfs.FsTarget, actor any, _ func() (*dshfs.FsWriteIntent, error)) (*dshfs.FsWriteIntent, error) {
		return gate.WriteIntent(target, actor), nil
	}); err != nil {
		return err
	}
	if _, err := dshfs.OnEditIntent(ctx, func(_ context.Context, target dshfs.FsTarget, actor any, _ func() (*dshfs.FsVersion, error)) (*dshfs.FsVersion, error) {
		return gate.EditIntent(target, actor)
	}); err != nil {
		return err
	}
	if _, err := dshfs.OnDeleteIntent(ctx, func(_ context.Context, target dshfs.FsTarget, actor any, _ func() (*dshfs.FsVersion, error)) (*dshfs.FsVersion, error) {
		return gate.DeleteIntent(target, actor)
	}); err != nil {
		return err
	}
	// fs/observed must remain synchronous and non-throwing.
	_, err := dshfs.OnObserved(ctx, gate.Observe)
	return err
}
