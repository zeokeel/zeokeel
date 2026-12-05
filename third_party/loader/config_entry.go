// Port of vendor/loader/src/config/entry.ts (@deepseek-ai/cordis-plugin-loader).
//
// Volatile config (`_commitVolatile`) is committed into the running fiber's
// references without a remount, see volatile.go; source-location tracing is not
// ported (see PARITY.md).
package loader

import (
	"errors"
	"fmt"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

// EntryOptions is the serialized plugin entry options stored in loader config
// files: `id`, `name`, `config`, `group`, `disabled`, `inject`, `intercept`,
// `isolate`, and any other key a patch writes. It is a plain map so that key
// presence (`'config' in overrides`) and unknown keys behave as in DSH.
type EntryOptions map[string]any

// AsMap returns the options as a plain map (shared, not copied).
func (o EntryOptions) AsMap() map[string]any { return map[string]any(o) }

// ID is the tree-local entry id ("" when absent).
func (o EntryOptions) ID() string { s, _ := o["id"].(string); return s }

// Name is the module specifier (DSH package name or `cordis:<builtin>`).
func (o EntryOptions) Name() string { s, _ := o["name"].(string); return s }

// Config is the raw config passed to the plugin (may hold JsExpr nodes).
func (o EntryOptions) Config() any { return o["config"] }

// IsGroup reports `group: true`.
func (o EntryOptions) IsGroup() bool { return o["group"] == true }

// HasKey reports whether the key is present (JS `key in options`).
func (o EntryOptions) HasKey(key string) bool { _, ok := o[key]; return ok }

// ToEntryOptions views a plain object as EntryOptions sharing its storage.
func ToEntryOptions(v any) (EntryOptions, bool) {
	m, ok := asMap(v)
	if !ok {
		return nil, false
	}
	return EntryOptions(m), true
}

// Merge merges partial options into target; a nullish value deletes its key.
func Merge(target, options EntryOptions) EntryOptions {
	for key, value := range options {
		if isNullable(value) {
			delete(target, key)
		} else {
			target[key] = value
		}
	}
	return target
}

// EntryAware is implemented by plugins that need the loader entry hosting
// them (DSH reads `ctx.fiber.entry`). The loader calls BindEntry on each fresh
// plugin instance before activation.
type EntryAware interface {
	BindEntry(entry *Entry)
}

// TreeCarrier marks plugins whose config is a child entry tree (Group,
// Include; DSH `EntryGroup.key`). Their config is not interpolated, because
// the child entries own their expressions, and a config change is dispatched
// to UpdateConfig instead of restarting the fiber.
//
// seq is the tree sequence the delivered config was computed from
// (EntryTree.Seq). DSH never needs it: it reconciles in the microtask queue, so
// a stale composition can never be delivered after a newer write. A Go tree
// reconciles on a worker goroutine, so a config computed before a nested
// tree's own write can still arrive after it; the sequence lets the nested
// tree tell that stale echo (seq older than its last local write) from a
// genuine new value, without comparing any content.
type TreeCarrier interface {
	UpdateConfig(config any, seq uint64) error
}

// Entry is one configured plugin node inside an EntryTree.
type Entry struct {
	loader *Loader

	parent   *EntryGroup
	options  EntryOptions
	fiber    *cordis.Fiber
	carrier  TreeCarrier
	subgroup *EntryGroup
	subtree  *EntryTree
	// inner is the plugin implementation of the last start (nil before the
	// first one); the volatile commit and the config resolver read its schema.
	inner cordis.Plugin
	// schema is the plugin's config schema of the last start (DSH
	// `fiber.runtime.Config`), nil when the plugin declares none.
	schema cordis.ConfigSchema
	// pendingRaw is the raw config of a volatile-only update, kept for the next
	// activation (DSH sets `fiber.rawConfig`; the Go kernel has no setter).
	pendingRaw    any
	hasPendingRaw bool
	unresolved    bool
	// inject is the dependency list of the last start (DSH `fiber.inject`).
	inject []string
	// activateErr is the raw error of the last failed activation (the kernel
	// keeps only its text).
	activateErr error
	// importErr is the diagnostic of the last failed import (ModuleNotFoundError,
	// relocated to the `name` option when the tree has a source).
	importErr error
	// activeConfig is the config the last activation received: interpolated and
	// validated by the entry's schema (Go-only seam for DSH `fiber.effectiveConfig`,
	// which consumers such as client-modules' synced config read).
	activeConfig cordis.Value
	// configCheck is the running plugin's `internal/config` write-time check
	// (DSH `ctx.on('internal/config', ...)` for this entry's own fiber). The
	// resolver runs it on every candidate; a returned error rejects the write.
	configCheck    func(candidate cordis.Value) error
	configCheckSeq uint64
}

func newEntry(loader *Loader) *Entry {
	e := &Entry{loader: loader, options: EntryOptions{}}
	loader.ctx.Emit("loader/entry-init", e)
	return e
}

// ID is the full entry id: nested trees prefix their owner's id and `:`.
func (e *Entry) ID() string {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return e.idLocked()
}

// optionsLocked returns a snapshot of the entry's option map for code that runs
// outside the loader lock. The map itself must not escape the lock: another
// goroutine merges options into it (`Entry.update`) or stores a new config
// (`Entry.SaveConfig`) under the lock, so a reader outside it would race. The
// values are shared — a key is replaced, never mutated in place — so the
// snapshot is what a start or a journal record needs. The caller holds
// loader.mu.
func (e *Entry) optionsLocked() EntryOptions {
	out := make(EntryOptions, len(e.options))
	for key, value := range e.options {
		out[key] = value
	}
	return out
}

func (e *Entry) idLocked() string {
	id := e.options.ID()
	if e.parent != nil && e.parent.Tree.owner != nil {
		id = e.parent.Tree.owner.idLocked() + Sep + id
	}
	return id
}

// LocalID is the tree-local id (`options.id`).
func (e *Entry) LocalID() string {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return e.options.ID()
}

// Name is the entry's module specifier.
func (e *Entry) Name() string {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return e.options.Name()
}

// Options returns a deep copy of the entry's raw options.
func (e *Entry) Options() EntryOptions {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return Clone(e.options).(EntryOptions)
}

// Config returns a deep copy of the raw (uninterpolated) config.
func (e *Entry) Config() any {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return Clone(e.options["config"])
}

// ActiveConfig is the config the entry's last activation received: the raw
// config interpolated by `!!js` and validated (default-filled) by the plugin's
// schema. Go-only seam: DSH consumers read the equivalent object from
// `fiber.effectiveConfig`. Nil before the first activation.
func (e *Entry) ActiveConfig() any {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return Clone(e.activeConfig)
}

// IsGroup reports `group: true`.
func (e *Entry) IsGroup() bool {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return e.options.IsGroup()
}

// Fiber is the entry's fiber (nil when not started).
func (e *Entry) Fiber() *cordis.Fiber {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return e.fiber
}

// Active reports whether the entry's fiber is in the Active state.
func (e *Entry) Active() bool {
	f := e.Fiber()
	return f != nil && f.State() == cordis.Active
}

// Unresolved reports whether the entry's name has no implementation
// (registry miss or unknown `cordis:` builtin) as of its last start.
func (e *Entry) Unresolved() bool {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return e.unresolved
}

// Inject is the dependency list the entry's plugin was last started with
// (the plugin's own Inject plus the entry `inject` option; DSH
// `Object.keys(fiber.inject)`).
func (e *Entry) Inject() []string {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return append([]string(nil), e.inject...)
}

// ActivationError is the unwrapped error the entry's last activation failed
// with (nil when it did not fail); the fiber's own error carries only its
// text.
func (e *Entry) ActivationError() error {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return e.activateErr
}

// Subtree is the nested tree an Include entry mounts (nil otherwise).
func (e *Entry) Subtree() *EntryTree {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return e.subtree
}

// Parent is the group holding this entry.
func (e *Entry) Parent() *EntryGroup {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return e.parent
}

// Disabled is true when this entry or any owning parent entry is disabled.
// A `!!js` value is evaluated against the loader context; an evaluation
// error counts as disabled.
func (e *Entry) Disabled() bool {
	disabled, err := e.disabled()
	return disabled || err != nil
}

// DisabledState is Disabled with the evaluation error of a `!!js` value kept
// apart (DSH: the `entry.disabled` getter throws).
func (e *Entry) DisabledState() (bool, error) { return e.disabled() }

func (e *Entry) disabled() (bool, error) {
	e.loader.mu.Lock()
	// group is always enabled
	if e.options.IsGroup() {
		e.loader.mu.Unlock()
		return false, nil
	}
	var chain []any
	for entry := e; entry != nil; {
		chain = append(chain, entry.options["disabled"])
		if entry.parent == nil {
			break
		}
		entry = entry.parent.owner
	}
	e.loader.mu.Unlock()
	for _, value := range chain {
		disabled, err := e.resolveDisabled(value)
		if err != nil || disabled {
			return disabled, err
		}
	}
	return false, nil
}

// resolveDisabled: a `!!js` expression evaluates against the loader context.
// The raw node stays in the options, so write-back keeps the form.
func (e *Entry) resolveDisabled(value any) (bool, error) {
	if expr, ok := jsExprOf(value); ok {
		v, err := e.Evaluate(expr)
		if err != nil {
			return false, err
		}
		return truthy(v), nil
	}
	return truthy(value), nil
}

// Evaluate evaluates an expression against the loader context.
func (e *Entry) Evaluate(expr string) (any, error) {
	env := e.loader.envFor(e.loader.ctx, e.tree())
	return Evaluate(&env, expr)
}

func (e *Entry) tree() *EntryTree {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	if e.parent == nil {
		return e.loader.EntryTree
	}
	return e.parent.Tree
}

func (e *Entry) alive() bool {
	if e.fiber == nil {
		return false
	}
	switch e.fiber.State() {
	case cordis.Disposed, cordis.Failed:
		return false
	}
	return true
}

// Refresh starts the entry if it is not running and not disabled.
func (e *Entry) Refresh() error {
	if e.Fiber() != nil {
		return nil
	}
	if e.Disabled() {
		return nil
	}
	return e.init()
}

func (e *Entry) disposeFiber() {
	e.loader.mu.Lock()
	fiber := e.fiber
	e.fiber, e.carrier = nil, nil
	e.loader.mu.Unlock()
	if fiber != nil {
		if err := fiber.Dispose(); err != nil {
			e.loader.logger().Warn(err.Error(), nil)
		}
	}
}

// update merges new options, restarting as needed. seq is the tree sequence the
// new config was computed from (see TreeCarrier.UpdateConfig).
func (e *Entry) update(options EntryOptions, create, force bool, seq uint64) error {
	e.loader.mu.Lock()
	legacy := EntryOptions{}
	for k, v := range e.options {
		legacy[k] = v
	}

	// step 1: update options
	if create {
		e.options = options
		e.pendingRaw, e.hasPendingRaw = nil, false
	} else {
		Merge(e.options, options)
	}
	e.loader.mu.Unlock()

	// step 2: execute
	disabled, err := e.disabled()
	if err != nil {
		return err
	}
	if disabled {
		e.disposeFiber()
		return nil
	}

	// step 3: check if options are changed
	e.loader.mu.Lock()
	alive := e.alive()
	var changes []string
	if alive {
		keys := map[string]bool{}
		for k := range e.options {
			keys[k] = true
		}
		for k := range legacy {
			keys[k] = true
		}
		for k := range keys {
			if !DeepEqual(e.options[k], legacy[k]) {
				changes = append(changes, k)
			}
		}
	}
	carrier, fiber, config, schema := e.carrier, e.fiber, e.options["config"], e.schema
	e.loader.mu.Unlock()

	if !alive {
		return e.init()
	}
	if len(changes) == 0 && !force {
		return nil
	}
	// Only an active fiber in an unchanged context takes volatile-only config
	// changes without a remount. A change to any other option re-derives the
	// entry context, so it is never volatile-only.
	volatileOnly := len(changes) == 1 && changes[0] == "config" && fiber.State() == cordis.Active &&
		EqualExceptVolatile(legacy["config"], config, schema)
	pending := changes
	if volatileOnly {
		// The raw config stays retained for the next activation.
		e.loader.mu.Lock()
		e.pendingRaw, e.hasPendingRaw = config, true
		e.loader.mu.Unlock()
		if e.commitVolatile() {
			pending = nil
		}
	} else {
		e.loader.mu.Lock()
		e.pendingRaw, e.hasPendingRaw = nil, false
		e.loader.mu.Unlock()
	}
	if len(pending) == 0 && !force {
		return nil
	}
	e.loader.ctx.Emit("loader/partial-dispose", e, legacy, true)
	if len(pending) == 0 {
		return nil
	}
	if !(len(pending) == 1 && pending[0] == "config") {
		// A context change (isolate, intercept, inject, name) restarts the entry;
		// its next start derives the context through the same
		// `loader/patch-context` waterfall (DSH patches the live context here
		// instead, see PARITY.md).
		e.disposeFiber()
		return e.init()
	}
	// A config-only change patches the running context in place, which the
	// waterfall may wrap or veto.
	base := e.parentContext()
	if fiberCtx, ok := fiber.Context(); ok {
		base = fiberCtx
	}
	return e.patchRunning(base, carrier, fiber, config, seq)
}

// patchRunning runs the `loader/patch-context` waterfall around an in-place
// config update of a running entry (DSH `Entry._patchContext`): the terminal
// hands the new config to the tree carrier (groups, includes) or to the live
// fiber, and a listener may wrap it or veto the update by not calling next.
func (e *Entry) patchRunning(base cordis.Context, carrier TreeCarrier, fiber *cordis.Fiber, config any, seq uint64) error {
	value := base.Waterfall(EventPatchContext, []cordis.Value{e}, func([]cordis.Value) cordis.Value {
		if carrier != nil {
			switch err := carrier.UpdateConfig(config, seq); {
			case err == nil:
				return nil
			case errors.Is(err, ErrCarrierDeclined):
				// The carrier cannot serve the new config in place (an Include
				// whose path changed does `return next()` in DSH): restart it.
				e.disposeFiber()
				if err := e.init(); err != nil {
					return err
				}
				return nil
			default:
				return err
			}
		}
		if fiber == nil {
			return nil
		}
		e.loader.showLog(e, "reload")
		if err := fiber.Update(config); err != nil {
			return err
		}
		return nil
	})
	if err, ok := value.(error); ok {
		return err
	}
	return nil
}

// SaveConfig stores a new raw config on the entry and reports the change to
// its parent tree without restarting the plugin. DSH gets this from a fiber
// config save: `internal/commit` stores the simplified config on the entry and
// commits it, which is how a nested tree writes its patches back into the file
// that holds it.
//
// It returns the parent tree's sequence after the commit: the tree-side write
// is now part of that tree's history, and a config the tree computes from an
// older snapshot carries an older sequence (see TreeCarrier.UpdateConfig).
//
// Both the previous and the new options are cloned under the loader lock. The
// commit hook (a file-backed tree journals the change) runs without that lock,
// so handing it the live map would let it read a map another goroutine is
// filling in — EntryGroup.Create/update and syncOwnerLocked write
// `entry.options` under the lock, not around it. The clone is also why the
// journal owns its records instead of aliasing the running tree.
func (e *Entry) SaveConfig(config any) uint64 {
	e.loader.mu.Lock()
	legacy := EntryOptions(Clone(e.options).(EntryOptions))
	e.options["config"] = config
	parent := e.parent
	options := EntryOptions(Clone(e.options).(EntryOptions))
	localID := options.ID()
	e.loader.mu.Unlock()
	if parent == nil {
		return 0
	}
	parent.Tree.commit(EntryChange{ID: localID, Group: parent, Options: options, Legacy: legacy})
	return parent.Tree.Seq()
}

// Plugin is the implementation instance the entry last started (nil before the
// first activation); DSH exposes the same object as `fiber.runtime.callback`.
func (e *Entry) Plugin() cordis.Plugin {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return e.inner
}

// Schema is the config schema of the plugin the entry last started (DSH
// `fiber.runtime.Config`); nil when it declares none.
func (e *Entry) Schema() cordis.ConfigSchema {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return e.schema
}

// ResolveConfig parses a raw config through this entry's own pipeline: `!!js`
// interpolation against the entry's context, then validation and default
// filling by the plugin's schema. It never activates the plugin and never
// changes the running fiber (DSH `fiber.resolveConfig`). The zero value of the
// returned config is nil when the entry has not started yet.
func (e *Entry) ResolveConfig(raw any) (any, error) {
	return e.resolveConfig(raw)
}

// resolveConfig is the implementation of ResolveConfig.
func (e *Entry) resolveConfig(raw any) (cordis.Value, error) {
	tree := e.tree()
	e.loader.mu.Lock()
	inner, fiber := e.inner, e.fiber
	e.loader.mu.Unlock()
	ctx := e.parentContext()
	if fiber != nil {
		if fiberCtx, ok := fiber.Context(); ok {
			ctx = fiberCtx
		}
	}
	resolved, err := resolveEntryConfig(e.loader, inner, ctx, tree, raw)
	if err != nil {
		return nil, err
	}
	// DSH `fiber.resolveConfig` ends with the plugin's own `internal/config`
	// hooks, so a hook rejection (a name another plugin already registers, a
	// candidate the plugin cannot serve) fails the write before it is stored.
	if err := e.CheckConfigCandidate(resolved); err != nil {
		return nil, err
	}
	return resolved, nil
}

// CheckConfigCandidate runs the entry's `internal/config` write-time check on
// an already interpolated and validated candidate. It is how a host that
// resolves a candidate itself (config-editor's pre-write validation) gets the
// running plugin's hook semantics. No check registered: nil.
func (e *Entry) CheckConfigCandidate(candidate cordis.Value) error {
	e.loader.mu.Lock()
	check := e.configCheck
	e.loader.mu.Unlock()
	if check == nil {
		return nil
	}
	return check(candidate)
}

// OnConfigCandidate registers the entry's `internal/config` write-time check,
// or replaces the previous one. The loader asks it only about this entry's own
// candidates, so the plugin needs no fiber comparison of its own. The returned
// function withdraws the registration; it is a no-op once a newer check (or the
// entry's next activation) has replaced it.
func (e *Entry) OnConfigCandidate(check func(candidate cordis.Value) error) (func(), error) {
	if check == nil {
		return nil, fmt.Errorf("loader: nil config candidate check")
	}
	e.loader.mu.Lock()
	e.configCheck = check
	e.configCheckSeq++
	seq := e.configCheckSeq
	e.loader.mu.Unlock()
	return func() {
		e.loader.mu.Lock()
		if e.configCheckSeq == seq {
			e.configCheck = nil
		}
		e.loader.mu.Unlock()
	}, nil
}

func (e *Entry) parentContext() cordis.Context {
	parent := e.Parent()
	if parent == nil {
		return e.loader.ctx
	}
	return parent.Context()
}

// resolveEntryConfig is the config pipeline shared by activation and volatile
// commits: tree carriers keep the expressions owned by their child entries,
// every other config is interpolated against ctx and validated by the plugin's
// schema.
func resolveEntryConfig(l *Loader, inner cordis.Plugin, ctx cordis.Context, tree *EntryTree, config cordis.Value) (cordis.Value, error) {
	if _, ok := inner.(TreeCarrier); !ok {
		env := l.envFor(ctx, tree)
		resolved, err := Interpolate(&env, config)
		if err != nil {
			return nil, err
		}
		config = resolved
	}
	if schema, ok := inner.(cordis.PluginConfigSchema); ok {
		if s := schema.ConfigSchema(); s != nil {
			// The schema walk reads plain Go objects, so ordered config objects
			// are handed to it as maps; restoreConfigOrder then puts the
			// declaration order back on the validated value (D12). No schema
			// ordering rule is involved: the schema never sees the order.
			validated, err := s.Validate(plainJSONValue(config))
			if err != nil {
				return nil, err
			}
			config = restoreConfigOrder(config, validated)
		}
	}
	return config, nil
}

// plainJSONValue replaces the ordered config objects in a value with plain Go
// maps for a consumer that reads Go objects (a schemastery schema walk).
func plainJSONValue(value any) any {
	switch x := value.(type) {
	case *sf.Object:
		if x == nil {
			return nil
		}
		out := make(map[string]any, x.Len())
		x.Range(func(key string, item sf.Value) bool {
			out[key] = plainJSONValue(item)
			return true
		})
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = plainJSONValue(item)
		}
		return out
	}
	return value
}

// RestoreConfigOrder rebuilds a validated config in the member order of the raw
// one, the way JavaScript keeps a member where it was written and appends a
// schema default. It is exported because another consumer validates a config
// with a schema directly (the settings service projects the effective config
// for the browser) and needs the same ordering rule (D12, D29).
func RestoreConfigOrder(raw, validated any) any { return restoreConfigOrder(raw, validated) }

// restoreConfigOrder rebuilds a validated config in the declaration order of the
// raw one: JavaScript keeps a member where it was written and appends a schema
// default. Members the schema added carry no order of their own, so they follow
// in sorted order.
func restoreConfigOrder(raw, validated any) any {
	switch input := raw.(type) {
	case *sf.Object:
		object, ok := validated.(map[string]any)
		if !ok {
			return validated
		}
		out := sf.NewObject()
		input.Range(func(key string, value sf.Value) bool {
			if item, ok := object[key]; ok {
				out.Set(key, restoreConfigOrder(value, item))
			}
			return true
		})
		added := make([]string, 0, len(object))
		for key := range object {
			if !out.Has(key) {
				added = append(added, key)
			}
		}
		for _, key := range sf.SortedKeys(added) {
			out.Set(key, object[key])
		}
		return out
	case []any:
		list, ok := validated.([]any)
		if !ok || len(list) != len(input) {
			return validated
		}
		out := make([]any, len(list))
		for i := range list {
			out[i] = restoreConfigOrder(input[i], list[i])
		}
		return out
	}
	return validated
}

// commitVolatile parses a volatile-only raw config change and commits its
// values into the running fiber's references (DSH `Entry._commitVolatile`).
// An invalid candidate is logged and leaves the running references unchanged;
// the raw config stays retained for the next activation. It returns false when
// an ordinary effective value changed, so the caller applies the ordinary
// update lifecycle.
func (e *Entry) commitVolatile() bool {
	e.loader.mu.Lock()
	fiber, active := e.fiber, e.activeConfig
	raw := e.options["config"]
	schema := e.schema
	id := e.idLocked()
	e.loader.mu.Unlock()
	if fiber == nil {
		return true
	}
	refs := cosmokit.VolatileEntries(active)
	if len(refs) == 0 {
		return true
	}
	candidate, err := e.resolveConfig(raw)
	if err != nil {
		// The values are not committed; the raw config stays for the next
		// activation, which re-parses and reports it.
		e.loader.logger().Warn(fmt.Sprintf("volatile config update failed for %s", id), nil)
		e.loader.logger().Warn(err.Error(), nil)
		return true
	}
	if !cosmokit.DeepEqual(active, candidate, true) {
		e.loader.logger().Debug(fmt.Sprintf(
			"ordinary config values of %s changed with its volatile values; applying the ordinary update", id), nil)
		return false
	}
	var paths []any
	for _, entry := range orderedVolatileEntries(schema, active) {
		source, ok := resolveVolatilePath(candidate, entry.Path)
		if !ok {
			// Both configs come from the same schema, so every reference path
			// exists in the candidate; a miss keeps the reference untouched.
			continue
		}
		if cosmokit.DeepEqual(entry.Ref.Get(), source.Get(), true) {
			continue
		}
		cosmokit.UpdateVolatile(entry.Ref, source)
		path := make([]any, len(entry.Path))
		for i, key := range entry.Path {
			path[i] = key
		}
		paths = append(paths, path)
	}
	if len(paths) == 0 {
		return true
	}
	// Every value is committed before dispatch: a listener observes a fully
	// updated config. A listener failure must not fail the entry update.
	if ctx, ok := fiber.Context(); ok {
		ctx.Emit("loader/volatile-update", paths)
	}
	return true
}

// moduleNotFound records and reports an entry whose name has no implementation.
func (e *Entry) moduleNotFound(name string) {
	err := e.reportImport(name)
	e.loader.mu.Lock()
	e.unresolved = true
	e.importErr = err
	e.loader.mu.Unlock()
	e.loader.logger().Error(err.Error(), nil)
	// Go-only signal (PARITY.md §8a): an unresolved row starts no fiber, so
	// client-modules would otherwise not observe a browser-only row arriving.
	e.loader.ctx.Emit("loader/entry-unresolved", e)
}

// reportImport builds the diagnostic for a name with no implementation and
// points it at the `name` option when the tree has a source (DSH
// `Entry._reportImport`). Node's hints after the first line are kept as is.
func (e *Entry) reportImport(name string) error {
	err := error(&ModuleNotFoundError{Specifier: name})
	location := e.GetLocation([]any{"name"})
	if location == nil {
		return err
	}
	first, hints, _ := strings.Cut(err.Error(), "\n")
	message := first + " (at name, " + FormatLocation(*location) + ")"
	if hints != "" {
		message += "\n" + hints
	}
	return Relocate(err, message, e.GetOuterStack())
}

// ImportError is the diagnostic of the entry's last failed import, with the
// source position of its `name` option when the tree knows it (DSH's logged
// `ModuleNotFoundError`); nil when the last start found its implementation.
func (e *Entry) ImportError() error {
	e.loader.mu.Lock()
	defer e.loader.mu.Unlock()
	return e.importErr
}

// init imports and starts the configured plugin if it is not already running.
func (e *Entry) init() error {
	e.loader.mu.Lock()
	name := e.options.Name()
	tree := e.loader.EntryTree
	if e.parent != nil {
		tree = e.parent.Tree
	}
	stale := e.fiber
	e.fiber, e.carrier, e.activeConfig = nil, nil, nil
	e.loader.mu.Unlock()
	if stale != nil {
		_ = stale.Dispose()
	}

	factory, ok := tree.importPlugin(name)
	if !ok {
		e.moduleNotFound(name)
		return nil
	}
	plugin := factory()
	if plugin == nil {
		e.moduleNotFound(name)
		return nil
	}
	if aware, ok := plugin.(EntryAware); ok {
		aware.BindEntry(e)
	}
	e.loader.mu.Lock()
	e.unresolved = false
	// The start path reads the options outside the lock (context derivation,
	// inject, the plugin's raw config), so it takes a snapshot.
	options := e.optionsLocked()
	parentCtx := e.loader.ctx
	if e.parent != nil {
		parentCtx = e.parent.ctx
	}
	e.loader.mu.Unlock()

	ctx := waterfallContext(parentCtx, e, func() cordis.Context { return patchContext(parentCtx, options) })
	wrapper := &entryPlugin{entry: e, inner: plugin, inject: resolveInject(options["inject"])}
	var pluginSchema cordis.ConfigSchema
	if schema, ok := plugin.(cordis.PluginConfigSchema); ok {
		pluginSchema = schema.ConfigSchema()
	}
	e.loader.mu.Lock()
	e.inject = wrapper.Inject()
	e.inner, e.schema = plugin, pluginSchema
	e.loader.mu.Unlock()
	e.loader.showLog(e, "apply")
	if carrier, ok := plugin.(TreeCarrier); ok {
		e.loader.mu.Lock()
		e.carrier = carrier
		e.loader.mu.Unlock()
	}
	fiber, err := ctx.Plugin(wrapper, options["config"])
	e.loader.mu.Lock()
	e.fiber = fiber
	e.loader.mu.Unlock()
	if err != nil {
		e.loader.logger().Error(err.Error(), nil)
		return err
	}
	if fiber != nil && fiber.State() == cordis.Failed {
		if ferr := fiber.Error(); ferr != nil {
			e.loader.logger().Error(fmt.Sprintf("%s: %v", name, ferr), nil)
			return ferr
		}
	}
	return nil
}

// entryPlugin wraps a registry plugin for one entry: it adds the entry's
// `inject`, interpolates `!!js` config against the fiber context (DSH's
// `internal/config` listener) and then validates it with the plugin's schema.
type entryPlugin struct {
	entry  *Entry
	inner  cordis.Plugin
	inject []string
}

func (p *entryPlugin) Name() string { return p.inner.Name() }

func (p *entryPlugin) PluginKey() cordis.PluginKey {
	if keyer, ok := p.inner.(cordis.PluginKeyer); ok {
		return keyer.PluginKey()
	}
	return cordis.NamedPluginKey(p.inner.Name())
}

func (p *entryPlugin) Inject() []string {
	var out []string
	seen := map[string]bool{}
	if injector, ok := p.inner.(cordis.PluginInjector); ok {
		for _, name := range injector.Inject() {
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	for _, name := range p.inject {
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

func (p *entryPlugin) Activate(ctx cordis.Context, config cordis.Value) error {
	err := p.activate(ctx, config)
	p.entry.loader.mu.Lock()
	p.entry.activateErr = err
	p.entry.loader.mu.Unlock()
	return err
}

func (p *entryPlugin) activate(ctx cordis.Context, config cordis.Value) error {
	// Record the entry's fiber before it activates: ctx.Plugin only returns it
	// after activation, while observers (typert-loader, client-modules) may
	// already ask Locate/Entry.Fiber about it from another goroutine. In DSH
	// those observers run as microtasks, after the synchronous mount.
	if fiber := ctx.Fiber(); fiber != nil {
		p.entry.loader.mu.Lock()
		p.entry.fiber = fiber
		p.entry.loader.mu.Unlock()
	}
	// A raw config of a volatile-only update is the one this activation must
	// resolve (DSH `fiber.rawConfig` updated by `_commitVolatile`).
	p.entry.loader.mu.Lock()
	if p.entry.hasPendingRaw {
		config = p.entry.pendingRaw
		p.entry.pendingRaw, p.entry.hasPendingRaw = nil, false
	}
	p.entry.loader.mu.Unlock()
	resolved, err := resolveEntryConfig(p.entry.loader, p.inner, ctx, p.entry.tree(), config)
	if err != nil {
		// The config came from the entry's own options, so its positions are
		// known: point every rejected value at the file that writes it (DSH's
		// prepended `internal/config` listener).
		return p.entry.TraceValidation(err)
	}
	config = resolved
	p.entry.loader.mu.Lock()
	p.entry.activeConfig = config
	p.entry.loader.mu.Unlock()
	return p.inner.Activate(ctx, config)
}

// resolveInject reads the entry `inject` option: a name list, or a mapping
// whose keys are names (a value `{ required: false }` is optional and does
// not gate activation).
func resolveInject(value any) []string {
	if list, ok := asSlice(value); ok {
		var out []string
		for _, item := range list {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	if m, ok := asMap(value); ok {
		var out []string
		for _, name := range sortedKeys(m) {
			if spec, ok := asMap(m[name]); ok && spec["required"] == false {
				continue
			}
			out = append(out, name)
		}
		return out
	}
	return nil
}

// ErrCarrierDeclined tells the loader that a tree carrier cannot serve the new
// config in place and its entry must restart instead (DSH's `return next()`
// from a carrier's `internal/update` listener).
var ErrCarrierDeclined = errors.New("loader: config requires an entry restart")

// ModuleNotFoundError is a configured plugin module that cannot be found.
type ModuleNotFoundError struct {
	// Specifier is the entry `name` that failed to resolve.
	Specifier string
}

func (e *ModuleNotFoundError) Error() string {
	return fmt.Sprintf("Cannot find package '%s'", e.Specifier)
}

// Code mirrors Node's `ERR_MODULE_NOT_FOUND`.
func (e *ModuleNotFoundError) Code() string { return "ERR_MODULE_NOT_FOUND" }
