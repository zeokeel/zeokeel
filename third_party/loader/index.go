// Port of vendor/loader/src/index.ts (@deepseek-ai/cordis-plugin-loader).
//
// internal.ts and resolve.ts (Node ESM loader internals and the `.cordis/`
// resolve helper) have no Go counterpart: names resolve through the
// compile-time registry (internal/registry) and the loader's builtins.
package loader

import (
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/internal/registry"
)

// ServiceKey is the `loader` service (DSH `ctx.loader`).
var ServiceKey = cordis.NewServiceKey[*Loader]("loader")

// Options configures a Loader (DSH `Loader.Config` plus the Go-only
// injection points).
type Options struct {
	// BaseDir is the directory relative paths and `baseUrl` resolve against
	// (DSH `baseUrl`).
	BaseDir string
	// Env is the `!!js` evaluation environment. Nil uses DefaultEnv(); its
	// Service field is always bound to the evaluating context.
	Env *Env
	// Lookup resolves an entry name to an implementation. Nil uses registry.Lookup.
	Lookup func(name string) (registry.Factory, bool)
	// Builtins are the `cordis:<name>` plugins (DSH `loader.builtins`).
	Builtins map[string]registry.Factory
	// EnableLogs enables apply/reload/unload logs for the root tree.
	EnableLogs bool
}

// Loader owns the root entry tree and starts configured plugins.
type Loader struct {
	*EntryTree

	// Builtins are the `cordis:<name>` plugins (DSH `loader.builtins`).
	Builtins map[string]registry.Factory

	ctx    cordis.Context
	env    Env
	lookup func(name string) (registry.Factory, bool)

	mu sync.Mutex
}

// New creates a loader on ctx without providing the service; most callers
// use Start or Plugin instead.
func New(ctx cordis.Context, options Options) *Loader {
	env := DefaultEnv()
	if options.Env != nil {
		env = *options.Env
	}
	lookup := options.Lookup
	if lookup == nil {
		lookup = registry.Lookup
	}
	builtins := map[string]registry.Factory{}
	for name, f := range options.Builtins {
		builtins[name] = f
	}
	l := &Loader{
		Builtins: builtins,
		ctx:      ctx,
		env:      env,
		lookup:   lookup,
	}
	l.EntryTree = newEntryTree(l, ctx, nil, options.BaseDir)
	l.EntryTree.EnableLogs = options.EnableLogs
	return l
}

// SetBuiltin installs a `cordis:<name>` implementation while the loader runs
// (DSH assigns `ctx.loader.builtins[name]` directly).
func (l *Loader) SetBuiltin(name string, factory registry.Factory) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Builtins == nil {
		l.Builtins = map[string]registry.Factory{}
	}
	l.Builtins[name] = factory
}

// Context is the loader's context.
func (l *Loader) Context() cordis.Context { return l.ctx }

// Env returns a copy of the loader's evaluation environment.
func (l *Loader) Env() Env { return l.env }

// envFor binds the evaluation environment to ctx (services) and tree (baseUrl).
func (l *Loader) envFor(ctx cordis.Context, tree *EntryTree) Env {
	env := l.env
	if env.Service == nil {
		env.Service = func(name string) (any, bool) { return ctx.GetNamed(name) }
	}
	if tree != nil && tree.BaseDir != "" {
		env.BaseURL = tree.BaseURL()
	}
	return env
}

func (l *Loader) logger() *cordis.Logger { return l.ctx.LoggerNamed("loader") }

func (l *Loader) showLog(entry *Entry, kind string) {
	l.mu.Lock()
	group := entry.options.IsGroup()
	name := entry.options.Name()
	enabled := entry.parent != nil && entry.parent.Tree.EnableLogs || entry.parent == nil && l.EnableLogs
	l.mu.Unlock()
	if group || !enabled {
		return
	}
	l.logger().Info(fmt.Sprintf("%s plugin %s", kind, name), nil)
}

// Locate returns the loader entry id that owns fiber, if any.
func (l *Loader) Locate(fiber *cordis.Fiber) (string, bool) {
	if fiber == nil {
		return "", false
	}
	for _, entry := range l.Entries() {
		if f := entry.Fiber(); f != nil && f.ID() == fiber.ID() {
			return entry.ID(), true
		}
	}
	return "", false
}

// LocateLocalID returns the tree-local id (`options.id`) of the entry that
// owns fiber — not the uid derived from where the entry sits. DSH reads
// `ctx.fiber.entry?.options.id` for exactly this: a plugin nested in an
// `include` entry keeps its plain id, while the uid carries the `include:`
// nesting prefix (`include:llm-deepseek`), which is not a settings namespace.
// Callers deriving a settings namespace from the owning entry must use this,
// not Locate.
func (l *Loader) LocateLocalID(fiber *cordis.Fiber) (string, bool) {
	if fiber == nil {
		return "", false
	}
	for _, entry := range l.Entries() {
		if f := entry.Fiber(); f != nil && f.ID() == fiber.ID() {
			id := entry.LocalID()
			return id, id != ""
		}
	}
	return "", false
}

// UnresolvedEntry is an enabled entry whose name has no implementation.
type UnresolvedEntry struct {
	ID   string
	Name string
}

// Unresolved lists the entries whose name had no implementation when they
// last tried to start, in tree order.
func (l *Loader) Unresolved() []UnresolvedEntry {
	var out []UnresolvedEntry
	for _, entry := range l.Entries() {
		if entry.Unresolved() {
			out = append(out, UnresolvedEntry{ID: entry.ID(), Name: entry.Name()})
		}
	}
	return out
}

// EntryInfo is a snapshot of one entry for inspection (client-modules, dumps).
type EntryInfo struct {
	ID         string
	Name       string
	Group      bool
	Disabled   bool
	Active     bool
	Unresolved bool
	// Config is a deep copy of the raw config (JsExpr nodes kept).
	Config any
	// Options is a deep copy of the raw options.
	Options EntryOptions
}

// Info snapshots the entry.
func (e *Entry) Info() EntryInfo {
	opts := e.Options()
	return EntryInfo{
		ID:         e.ID(),
		Name:       opts.Name(),
		Group:      opts.IsGroup(),
		Disabled:   e.Disabled(),
		Active:     e.Active(),
		Unresolved: e.Unresolved(),
		Config:     opts["config"],
		Options:    opts,
	}
}

// Mount reconciles the root group with an entry list (what Include does
// after reading and patching its file).
func (l *Loader) Mount(entries []EntryOptions) error {
	list := make([]any, len(entries))
	for i, e := range entries {
		list[i] = e
	}
	return l.Root.Update(list)
}

// Stop drops every root entry.
func (l *Loader) Stop() { l.Root.Stop() }

// Plugin is the cordis plugin providing the `loader` service
// (DSH `ctx.plugin(Loader)`).
type Plugin struct {
	Options Options

	mu     sync.Mutex
	loader *Loader
}

// NewPlugin creates the loader plugin.
func NewPlugin(options Options) *Plugin { return &Plugin{Options: options} }

// Name implements cordis.Plugin.
func (p *Plugin) Name() string { return "loader" }

// Activate implements cordis.Plugin: it creates the Loader on the fiber
// context and provides it as the `loader` service.
func (p *Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	l := New(ctx, p.Options)
	if _, err := ctx.Provide(ServiceKey, l); err != nil {
		return err
	}
	// Report plugins that dispose their own fiber as `disabled` entries
	// (DSH's `internal/plugin` half of the tree reports).
	if err := l.WatchSelfDispose(); err != nil {
		return err
	}
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(l.Stop)}
	}); err != nil {
		return err
	}
	p.mu.Lock()
	p.loader = l
	p.mu.Unlock()
	return nil
}

// Loader returns the loader created by the last activation.
func (p *Plugin) Loader() *Loader {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loader
}

// Start plugs the loader into ctx and returns it with its fiber.
func Start(ctx cordis.Context, options Options) (*Loader, *cordis.Fiber, error) {
	p := NewPlugin(options)
	fiber, err := ctx.Plugin(p, nil)
	if err != nil {
		return nil, nil, err
	}
	if p.Loader() == nil {
		if ferr := fiber.Error(); ferr != nil {
			return nil, fiber, ferr
		}
		return nil, fiber, fmt.Errorf("loader did not activate (state %s)", fiber.State())
	}
	return p.Loader(), fiber, nil
}

// EventLoaderUnload is the log kind a self-disposed plugin is reported with
// (DSH `loader` log "unload").
const EventLoaderUnload = "unload"

// WatchSelfDispose installs the internal/status observer that turns a plugin's
// own `ctx.fiber.dispose()` back into `disabled: true` on its loader entry
// (DSH binds this to Cordis's `internal/plugin` signal). DSH also reports a
// programmatic `fiber.update()` there, which needs the raw config the kernel
// does not hand to its update hook — see docs/KERNEL-REQUESTS.md.
//
// The observer is owned by the loader fiber, so it stops with it. Start does
// this for every loader it creates; a Loader made with New and not provided as
// a service keeps the loader-driven behavior only (no self-dispose report).
func (l *Loader) WatchSelfDispose() error {
	_, err := l.ctx.OnInternalStatus(func(fiber *cordis.Fiber, old cordis.FiberState) {
		if fiber == nil || old == cordis.Disposed || fiber.State() != cordis.Disposed {
			return
		}
		l.reportSelfDispose(fiber)
	})
	return err
}

// reportSelfDispose marks the entry of a fiber that disposed itself as
// `disabled: true` and reports the change to its tree, so the file-backed tree
// persists it (DSH `internal/plugin`, cases 2–8).
func (l *Loader) reportSelfDispose(fiber *cordis.Fiber) {
	entry, group := l.entryByFiber(fiber)
	if entry == nil || group == nil {
		return
	}
	if !l.selfDisposed(entry, group) {
		return
	}
	l.showLog(entry, EventLoaderUnload)
	l.mu.Lock()
	legacy := EntryOptions(Clone(entry.options).(EntryOptions))
	entry.options["disabled"] = true
	entry.fiber, entry.carrier = nil, nil
	// The report is journaled outside the lock, so it owns its data.
	options := EntryOptions(Clone(entry.options).(EntryOptions))
	id := options.ID()
	l.mu.Unlock()
	group.Tree.commit(EntryChange{ID: id, Group: group, Options: options, Legacy: legacy})
}

// entryByFiber finds the entry (and its group) whose current fiber is fiber.
func (l *Loader) entryByFiber(fiber *cordis.Fiber) (*Entry, *EntryGroup) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, entry := range l.EntryTree.entriesLocked() {
		if entry.fiber != nil && entry.fiber.ID() == fiber.ID() {
			return entry, entry.parent
		}
	}
	return nil, nil
}

// selfDisposed is DSH's set of conditions under which a disposed fiber is taken
// for a plugin that disposed itself rather than for one the loader (or a
// teardown above it) took away.
func (l *Loader) selfDisposed(entry *Entry, group *EntryGroup) bool {
	tree := group.Tree
	l.mu.Lock()
	// the entry is being removed by the loader: EntryGroup.Remove unregisters it
	// before it disposes the fiber
	registered := tree.store[entry.options.ID()] == entry
	owner := group.owner
	l.mu.Unlock()
	if !registered {
		return false
	}
	// the entry's tree is being disposed, which takes every entry with it
	if !contextAlive(tree.ctx) {
		return false
	}
	// the entry's parent is being unloaded, which takes the entry with it
	if owner != nil && !contextAlive(group.ctx) {
		return false
	}
	// fiber disposed by loader behavior (config update, removed, group disabled)
	return !entry.Disabled()
}

// contextAlive reports whether the fiber hosting ctx is still running; an
// unloading or disposed fiber means its whole subtree is going away.
func contextAlive(ctx cordis.Context) bool {
	fiber := ctx.Fiber()
	if fiber == nil {
		return false
	}
	switch fiber.State() {
	case cordis.Disposed, cordis.Unloading:
		return false
	}
	return true
}
