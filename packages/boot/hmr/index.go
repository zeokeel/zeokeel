// Port of DSH packages/boot/hmr/src/index.ts (and src/watch-config.ts).
//
// DSH serializes caller mutations (`runExclusive`), module replacement,
// Include refreshes and profile-configuration reloads through one queue; it
// watches module roots and the profile's patch files with chokidar, compares
// loaded modules with disk and recomposes the profile through app-boot.
//
// Go deviation (PARITY.md, PORTING §7): there is no module graph to replace
// and no watcher. The service keeps the queue (`RunExclusive`, nesting and
// disposal semantics), the Config, `baseDir`, the profile readiness contract,
// the recomposition of the running profile (`ReconcileProfile` →
// app-boot's reconciliation over the profile's patch files) and
// `WatchConfig` registration bookkeeping; file events are never observed, so
// a composition only recomposes when an explicit caller (plugin-manager)
// asks, and no `hmr/*` event is emitted.

package hmr

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"

	cordis "github.com/zeokeel/zeokeel-kernel"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	vendorhmr "github.com/zeokeel/zeokeel/third_party/hmr"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
	"github.com/zeokeel/zeokeel/third_party/timer"
)

// ServiceName is the Cordis service name (DSH `ctx.hmr`).
const ServiceName = vendorhmr.ServiceName

// Key is the `hmr` service.
var Key = cordis.NewServiceKey[*Hmr](ServiceName)

// Event names (DSH `Events`), verbatim. Never emitted in Go.
const (
	EventChange = vendorhmr.EventChange
	EventReload = vendorhmr.EventReload
)

// Config is DSH `Hmr.Config` (identical to the vendored plugin's).
var Config = vendorhmr.Config

// HmrConfig is the decoded Config (DSH `HmrConfig`; chokidar options are not modelled).
type HmrConfig = vendorhmr.Options

// Error texts, verbatim from DSH.
var (
	ErrNested       = errors.New("HMR transactions cannot be nested")
	ErrDisposed     = errors.New("HMR is disposed")
	ErrNotExclusive = errors.New("HMR profile reconciliation must run inside runExclusive")
	ErrNoProfile    = errors.New("HMR profile reconciliation requires profileContext")
	ErrNoReadiness  = errors.New("Profile HMR requires application readiness")
	// ErrNoLoader is a Go-only guard (DSH always composes `ctx.loader` alongside
	// the hmr row, which injects it).
	ErrNoLoader = errors.New("HMR profile reconciliation requires the loader service")
)

// ProfileReconciliation is the outcome of ReconcileProfile (DSH interface).
type ProfileReconciliation struct {
	// Warnings are diagnostics for Loader entries left inactive.
	Warnings []string `json:"warnings"`
	// Pending are loaded modules whose files changed on disk (always empty in Go).
	Pending []PendingModule `json:"pending"`
	// RestartReason is `module-comparison` or `package-moved`, when set.
	RestartReason string `json:"restartReason,omitempty"`
}

// PendingModule is a changed module that loads only after a restart.
type PendingModule struct {
	URL    string `json:"url"`
	Reason string `json:"reason"`
}

// Recomposer recomposes the running profile from its current patch files
// (DSH app-boot `recomposeProfile`), with requiredIDs that must start.
type Recomposer func(ctx cordis.Context, requiredIDs []string) (ProfileReconciliation, error)

// BinName is the diagnostic prefix DSH passes to app-boot's recomposition
// (`recomposeProfile(ctx, patches, 'dsh', …)`), kept verbatim.
const BinName = "dsh"

// RecomposeProfile is the default Recomposer: DSH `recomposeProfile` for a
// build whose profile carries no runtime resolution to publish, i.e. app-boot's
// reconciliation half (`withResolution: false`), which config-editor also uses
// on every settings save. It re-reads the profile's complete patch list from
// disk — bundle layers, the profile patch file, the home patch layer and the
// command-line overlays, plus the telemetry switch — and applies it to the
// running root Include: rows the composition no longer lists stop, rows whose
// enablement changed start or stop, and an entry that fails or stays inactive
// (pending excepted) rejects the recomposition. The plugin installs this as
// Hmr.Recompose; a host may replace it.
func RecomposeProfile(ctx cordis.Context, requiredIDs []string) (ProfileReconciliation, error) {
	profile, ok := ctx.Get(appboot.ProfileContextKey)
	if !ok || profile == nil {
		return ProfileReconciliation{}, ErrNoProfile
	}
	l, ok := ctx.Get(loader.ServiceKey)
	if !ok || l == nil {
		// Go-only guard: DSH's `ctx.loader` is always composed when the hmr row
		// runs (it injects it), so this cannot happen there.
		return ProfileReconciliation{}, ErrNoLoader
	}
	patches, err := appboot.ReadProfilePatches(BinName, profile, nil)
	if err != nil {
		return ProfileReconciliation{}, err
	}
	warnings, err := appboot.ReconcileProfilePatches(l, patches, BinName, requiredIDs)
	return ProfileReconciliation{Warnings: warnings, Pending: []PendingModule{}}, err
}

// Hmr is the `hmr` service.
type Hmr struct {
	// BaseDir is the absolute base directory module watch roots resolve against.
	BaseDir string
	// Config is the validated configuration.
	Config HmrConfig
	// Recompose backs ReconcileProfile. Activate installs RecomposeProfile;
	// a host or test may replace it, and nil reports that reconciliation is
	// unavailable.
	Recompose Recomposer

	ctx cordis.Context
	// queue holds one token while an operation runs (DSH `operations` chain).
	queue chan struct{}
	// executing is the goroutine running the current operation (DSH
	// AsyncLocalStorage `executing`), 0 when idle.
	executing atomic.Uint64

	mu          sync.Mutex
	closing     bool
	configPaths map[string]bool
}

// Name implements the service name convention.
func (*Hmr) Name() string { return ServiceName }

func newHmr(ctx cordis.Context, config HmrConfig) *Hmr {
	return &Hmr{
		BaseDir:     vendorhmr.ResolveBaseDir(ctx, config.Base),
		Config:      config,
		ctx:         ctx,
		queue:       make(chan struct{}, 1),
		configPaths: map[string]bool{},
	}
}

func goroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	fields := bytes.Fields(buf[:n])
	if len(fields) < 2 {
		return 0
	}
	id, _ := strconv.ParseUint(string(fields[1]), 10, 64)
	return id
}

func (h *Hmr) inTransaction() bool {
	id := h.executing.Load()
	return id != 0 && id == goroutineID()
}

// RunExclusive serializes a caller-owned mutation with all reload paths and
// returns its error. A call from inside a running operation (same goroutine)
// fails with ErrNested; once the service is disposed, ErrDisposed.
func (h *Hmr) RunExclusive(operation func() error) error {
	_, err := RunExclusiveValue(h, func() (struct{}, error) { return struct{}{}, operation() })
	return err
}

// RunExclusiveValue is RunExclusive for an operation with a result (DSH
// `runExclusive<T>`).
func RunExclusiveValue[T any](h *Hmr, operation func() (T, error)) (T, error) {
	var zero T
	if h.inTransaction() {
		return zero, ErrNested
	}
	h.queue <- struct{}{}
	defer func() { <-h.queue }()
	h.mu.Lock()
	closing := h.closing
	h.mu.Unlock()
	if closing {
		return zero, ErrDisposed
	}
	h.executing.Store(goroutineID())
	defer h.executing.Store(0)
	return operation()
}

// WatchConfig registers a configuration path with the queue (DSH
// `watchConfig`). The path and its canonical spelling may be registered once.
// Go installs no watcher, so refresh is never called (PARITY.md); the
// returned disposer releases the registration.
func (h *Hmr) WatchConfig(filename string, refresh func() error) (func() error, error) {
	_ = refresh
	absolute, err := filepath.Abs(filename)
	if err != nil {
		return nil, err
	}
	canonical, err := canonicalPath(absolute)
	if err != nil {
		return nil, err
	}
	paths := []string{absolute, canonical}
	h.mu.Lock()
	for _, path := range paths {
		if h.configPaths[path] {
			h.mu.Unlock()
			return nil, errors.New("config path already registered: " + filename)
		}
	}
	for _, path := range paths {
		h.configPaths[path] = true
	}
	h.mu.Unlock()
	release := func() {
		h.mu.Lock()
		for _, path := range paths {
			delete(h.configPaths, path)
		}
		h.mu.Unlock()
	}
	disposer, err := h.ctx.EffectLabeled("hmr.watchConfig()", func() cordis.Effect {
		return cordis.Effect{release}
	})
	if err != nil {
		release()
		return nil, err
	}
	return func() error { disposer.Dispose(); return nil }, nil
}

// canonicalPath is DSH `canonicalPath`: the real path, resolving the nearest
// existing parent for a path that does not exist yet.
func canonicalPath(filename string) (string, error) {
	real, err := filepath.EvalSymlinks(filename)
	if err == nil {
		return real, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	parent := filepath.Dir(filename)
	if parent == filename {
		return "", err
	}
	resolved, err := canonicalPath(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(filename)), nil
}

// ReconcileProfile recomposes the running profile from its current patch
// files (DSH `reconcileProfile`). Callers run inside RunExclusive. Go has no
// module cache, so Pending is always empty and RestartReason is only ever
// `package-moved` — which needs a runtime resolution to publish, absent in
// this build, so it is never set here; the recomposition itself is delegated
// to Recompose, which the plugin installs as RecomposeProfile.
func (h *Hmr) ReconcileProfile(requiredIDs []string) (ProfileReconciliation, error) {
	if !h.inTransaction() {
		return ProfileReconciliation{}, ErrNotExclusive
	}
	if profile, ok := h.ctx.Get(appboot.ProfileContextKey); !ok || profile == nil {
		return ProfileReconciliation{}, ErrNoProfile
	}
	if h.Recompose == nil {
		return ProfileReconciliation{}, errors.New("HMR profile reconciliation is not available")
	}
	result, err := h.Recompose(h.ctx, requiredIDs)
	if result.Warnings == nil {
		result.Warnings = []string{}
	}
	if result.Pending == nil {
		result.Pending = []PendingModule{}
	}
	return result, err
}

// GetLinked returns direct module dependency URLs (always empty: no module cache).
func (*Hmr) GetLinked(string) []string { return []string{} }

// GetOuterStack omits internal HMR frames from import diagnostics (always empty).
func (*Hmr) GetOuterStack() []string { return []string{} }

// dispose is DSH's init disposer: mark closing and drain the queue unless
// running inside its own transaction.
func (h *Hmr) dispose() {
	h.mu.Lock()
	h.closing = true
	h.mu.Unlock()
	if h.inTransaction() {
		return
	}
	h.queue <- struct{}{}
	<-h.queue
}

// Plugin is the Loader row `@deepseek-ai/dsh-hmr`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject declares DSH's `@Inject('loader')`, `@Inject('timer')`.
func (*Plugin) Inject() []string { return []string{"loader", timer.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate provides `hmr`. With a `profileContext`, the launcher must provide
// `appReady` (DSH Service.init); Go then installs no profile watches, so a
// saved profile recomposes when a caller asks (DSH would also ask on a file
// change): `RecomposeProfile` is DSH's app-boot `recomposeProfile`, which is
// what lets a plugin enablement apply without a restart.
func (*Plugin) Activate(ctx cordis.Context, config cordis.Value) error {
	var options HmrConfig
	if err := schemastery.Decode(config, &options); err != nil {
		return err
	}
	h := newHmr(ctx, options)
	// DSH's `reconcileProfile` calls app-boot's `recomposeProfile` directly, so
	// the hook is present whenever the service is.
	h.Recompose = RecomposeProfile
	if _, err := ctx.EffectLabeled("hmr", func() cordis.Effect { return cordis.Effect{h.dispose} }); err != nil {
		return err
	}
	if profile, ok := ctx.Get(appboot.ProfileContextKey); ok && profile != nil {
		ready, ok := ctx.Get(cmdline.AppReadyKey)
		if !ok || ready == nil {
			return ErrNoReadiness
		}
		cancel := ready.OnReady(func() {})
		if _, err := ctx.EffectLabeled("hmr: application readiness", func() cordis.Effect { return cordis.Effect{cancel} }); err != nil {
			cancel()
			return err
		}
	}
	_, err := ctx.Provide(Key, h)
	return err
}
