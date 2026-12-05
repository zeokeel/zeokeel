// Port of DSH packages/preset/agent-preset-registry/src/mount.ts: runtime
// plugin trees shared by Agents selecting one preset revision.

package agentpresetregistry

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// PresetMount is one live revision shared by Agents and scoped readers.
type PresetMount struct {
	// PresetID is the preset the subtree was composed from.
	PresetID string
	// Fiber is the mounted subtree's fiber (the revision scope's fiber).
	Fiber *cordis.Fiber
	// Tree is the Loader entry tree whose active rows form this standing
	// composition. It is detached: the Loader's own entry listing never
	// includes it (DSH `PresetTree`).
	Tree *loader.EntryTree
	// Key is the standing scope key agents are parented to.
	Key scope.ScopeKey

	services *serviceTracker
}

// providedService is one service implementation published by a fiber inside
// a mount.
type providedService struct {
	name   string
	value  cordis.ServiceValue
	fiber  uint64
	leaked bool
}

// serviceTracker records the services the mounted subtree publishes (Go-only
// replacement for DSH's walk over `ctx.reflect.store`: the kernel exposes no
// service-store enumeration, so the mount observes `internal/service`).
type serviceTracker struct {
	root  cordis.Context
	mount *cordis.Fiber

	mu       sync.Mutex
	provided []providedService
}

// withinFiber reports whether fiber is root itself or is mounted anywhere
// inside its subtree. Membership is identity of the kernel fiber id, which is
// unique per runtime registry.
func withinFiber(fiber, root *cordis.Fiber) bool {
	for current := fiber; current != nil; {
		if current.ID() == root.ID() {
			return true
		}
		parent, ok := current.Parent()
		if !ok {
			return false
		}
		next := parent.Fiber()
		if next == nil || next.ID() == current.ID() {
			return false
		}
		current = next
	}
	return false
}

// sameService is DSH's store-slot identity: the root realm resolves name to
// exactly this implementation.
func sameService(a, b any) bool {
	if a == nil || b == nil {
		return false
	}
	ra, rb := reflect.ValueOf(a), reflect.ValueOf(b)
	if ra.Type() != rb.Type() {
		return false
	}
	switch ra.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return ra.Pointer() == rb.Pointer()
	case reflect.Slice:
		return ra.Pointer() == rb.Pointer() && ra.Len() == rb.Len()
	}
	if ra.Type().Comparable() {
		return a == b
	}
	return false
}

func (t *serviceTracker) observe(c cordis.Context, name string, value cordis.ServiceValue, present bool) {
	fiber := c.Fiber()
	if fiber == nil || !withinFiber(fiber, t.mount) {
		return
	}
	if present {
		// A provider without an isolate realm resolves from the root realm
		// to exactly this implementation; an isolated provider does not.
		rootValue, ok := t.root.GetNamed(name)
		leaked := ok && sameService(rootValue, value)
		t.mu.Lock()
		t.provided = append(t.provided, providedService{name: name, value: value, fiber: fiber.ID(), leaked: leaked})
		t.mu.Unlock()
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, row := range t.provided {
		if row.name == name && row.fiber == fiber.ID() {
			t.provided = append(t.provided[:i:i], t.provided[i+1:]...)
			return
		}
	}
}

// LeakedServices lists the service names the mounted subtree published into
// the root realm, in lexical order.
func (m *PresetMount) LeakedServices() []string {
	leaked := []string{}
	if m.services == nil {
		return leaked
	}
	m.services.mu.Lock()
	for _, row := range m.services.provided {
		if row.leaked {
			leaked = append(leaked, row.name)
		}
	}
	m.services.mu.Unlock()
	sort.SliceStable(leaked, func(i, j int) bool { return localeCompare(leaked[i], leaked[j]) < 0 })
	return leaked
}

// ServiceFor reads a service implementation owned by the retained revision,
// including isolated realms (DSH `serviceForMount`).
func (m *PresetMount) ServiceFor(name string) (any, bool) {
	if m.services == nil {
		return nil, false
	}
	m.services.mu.Lock()
	defer m.services.mu.Unlock()
	for _, row := range m.services.provided {
		if row.name == name {
			return row.value, true
		}
	}
	return nil, false
}

// RowAudit is the rows that did not reach a usable state, each rendered as
// one diagnostic line.
type RowAudit struct {
	// Failed rows never started or their activation failed.
	Failed []string
	// Pending rows wait for a service the composition does not supply. A
	// Host provider still activating completes such a row later; only a
	// settled Host tree tells that case from a genuinely missing service.
	Pending []string
}

// notPortedRows are preset rows naming a package this build deliberately does
// not implement. A row naming one of them is skipped and is a documented
// deviation. The dynamic Cordis runner (D5) and the plugin market (D4 revision)
// used to be here; their rows now resolve (empty inventory / the market service
// with installation delegated to the plugin manager), so a preset naming them
// starts normally. Only the optional bundle layer itself stays listed: bundle
// packages are patch data, not Loader rows.
var notPortedRows = []string{
	"@deepseek-ai/dsh-experimental-plugin-market-bundle",
}

// pendingPortRows are preset rows whose package this build has not ported yet.
// They are skipped so the shipped presets are not reported broken for plugins a
// later wave adds, and each one is listed as a deviation in
// packages/preset/agent-preset/PARITY.md. A row outside both lists that never
// started breaks the preset, exactly as DSH's auditRows reports a row without a
// fiber (HANDOFF §7 D2): a package this build merely failed to link must not
// look usable.
//
// The list must not rot: TestAgentPresetSkipListsDoNotRot fails when one of
// these names starts resolving, so linking a package forces its entry out.
var pendingPortRows = []string{}

// NotPortedRows returns the preset rows this build deliberately does not
// implement.
func NotPortedRows() []string { return append([]string(nil), notPortedRows...) }

// PendingPortRows returns the preset rows whose package this build has not
// ported yet.
func PendingPortRows() []string { return append([]string(nil), pendingPortRows...) }

// listedRow reports whether name is one of rows or a subpath entry of one.
func listedRow(name string, rows []string) bool {
	for _, row := range rows {
		if name == row || strings.HasPrefix(name, row+"/") {
			return true
		}
	}
	return false
}

// skippedUnresolvedRow reports a row this build knowingly leaves without a
// plugin: deliberately not implemented, or still to be ported.
func skippedUnresolvedRow(entry *loader.Entry) bool {
	if !entry.Unresolved() {
		return false
	}
	return listedRow(entry.Name(), notPortedRows) || listedRow(entry.Name(), pendingPortRows)
}

// activationCause is the plugin's own activation error (the kernel's fiber
// error wraps it as "plugin failed: <text>" and drops its causes), else err.
func activationCause(entry *loader.Entry, err error) error {
	if cause := entry.ActivationError(); cause != nil {
		return cause
	}
	return err
}

// AuditRows audits the rows of a mounted subtree: it waits for every row to
// settle, then reports activation failures and rows waiting for services the
// composition does not supply.
func AuditRows(tree *loader.EntryTree) RowAudit {
	audit := RowAudit{Failed: []string{}, Pending: []string{}}
	for _, entry := range tree.Entries() {
		if entry.Disabled() {
			continue
		}
		label := fmt.Sprintf("%s (%s)", entry.LocalID(), entry.Name())
		fiber := entry.Fiber()
		if fiber == nil {
			if skippedUnresolvedRow(entry) {
				continue
			}
			audit.Failed = append(audit.Failed, label+": never started")
			continue
		}
		if err := fiber.AwaitSettled(); err != nil {
			audit.Failed = append(audit.Failed, label+": "+mountDetail(activationCause(entry, err)))
			continue
		}
		if fiber.State() == cordis.Failed {
			err := fiber.Error()
			if err == nil {
				err = errors.New("activation failed")
			}
			audit.Failed = append(audit.Failed, label+": "+mountDetail(activationCause(entry, err)))
			continue
		}
		fiberCtx, ok := fiber.Context()
		if !ok {
			continue
		}
		var missing []string
		for _, name := range entry.Inject() {
			if _, ok := fiberCtx.GetNamed(name); !ok {
				missing = append(missing, name)
			}
		}
		if len(missing) > 0 {
			audit.Pending = append(audit.Pending, label+": waiting for "+strings.Join(missing, ", "))
		}
	}
	return audit
}

// detailBranches is the causes of err whose detail its own message does not
// already carry: the members of a joined error, or of a joined cause.
func detailBranches(err error) []error {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		return joined.Unwrap()
	}
	if cause := errors.Unwrap(err); cause != nil {
		if joined, ok := cause.(interface{ Unwrap() []error }); ok {
			return joined.Unwrap()
		}
	}
	return nil
}

// mountDetail is the reportable text of a mount failure: the message, with
// each joined member's text beneath it.
func mountDetail(err error) string {
	branches := detailBranches(err)
	if len(branches) == 0 {
		return err.Error()
	}
	message := err.Error()
	texts := make([]string, len(branches))
	for i, branch := range branches {
		texts[i] = branch.Error()
	}
	if message == strings.Join(texts, "\n") {
		// errors.Join's own text is its members' texts; DSH's AggregateError
		// carries a separate message, which a plain join has not.
		message = "multiple errors"
	}
	lines := []string{message}
	for _, branch := range branches {
		lines = append(lines, "- "+strings.ReplaceAll(mountDetail(branch), "\n", "\n  "))
	}
	return strings.Join(lines, "\n")
}

// MountPreset loads and audits one revision under its registry-owned scope.
// Failed rows and root-realm service leaks reject the mount. Rows waiting for
// a Host service stay mounted: they activate once the provider finishes, and
// the registry re-audits them after the Host tree settles. ld hosts the tree,
// owner is the entry whose id prefixes the rows (nil for none) and baseDir is
// the declaring Loader's resolution base.
func MountPreset(ctx cordis.Context, ld *loader.Loader, owner *loader.Entry, baseDir, id string, plugins any) (*PresetMount, error) {
	key := scope.ScopeOf(ctx)
	if ld == nil {
		return nil, errors.New("agent-preset: mounting requires the loader")
	}
	if key == nil {
		return nil, errors.New("agent-preset: mounting requires a scope")
	}
	fiber := ctx.Fiber()
	if fiber == nil {
		return nil, cordis.ErrDisposed
	}
	if err := fiber.AwaitSettled(); err != nil {
		return nil, err
	}
	// The Loader context stands for the root realm (DSH `ctx[Context.root]`):
	// it is mounted without isolate realms.
	tracker := &serviceTracker{root: ld.Context(), mount: fiber}
	if _, err := ctx.OnInternalService(tracker.observe); err != nil {
		return nil, err
	}
	tree := loader.NewDetachedTree(ld, ctx, owner, baseDir)
	if _, err := ctx.EffectLabeled("agent-preset.tree", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(tree.Root.Stop)}
	}); err != nil {
		return nil, err
	}
	// DSH runs `prepareProfileEntries` (profile compatibility policy) first, so
	// a row whose declared dsh requirements conflict with this runtime reaches
	// the Loader already denied and its module is never imported. A row without
	// a profile context, or without a resolvable manifest, keeps the Loader's
	// own diagnosis.
	// The Loader assigns ids into the options it mounts; the declaration
	// stays as declared (readDocument and the definition inventory read it).
	list, err := appboot.PrepareProfileEntries(ctx, mustList(loader.Clone(plugins)), tree.BaseURL(), "", nil)
	if err != nil {
		return nil, err
	}
	if err := tree.Root.Update(list); err != nil {
		return nil, err
	}
	mount := &PresetMount{PresetID: id, Fiber: fiber, Tree: tree, Key: key, services: tracker}
	audit := AuditRows(tree)
	leaked := mount.LeakedServices()
	if len(audit.Failed) > 0 {
		return nil, errors.New(strings.Join(audit.Failed, "\n"))
	}
	if len(leaked) > 0 {
		return nil, errors.New("Preset services require isolate realms: " + strings.Join(leaked, ", "))
	}
	return mount, nil
}

// mustList reads a cloned plugin list; a non-list declaration mounts nothing.
func mustList(value any) []any {
	list, _ := asList(value)
	return list
}
