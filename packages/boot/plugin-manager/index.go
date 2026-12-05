// Port of DSH packages/boot/plugin-manager/src/index.ts.
//
// Current-profile plugin and bundle management over the profile files. This
// build runs source plugins only (HANDOFF §7 D6): the manager lists the rows
// the compiled-in registry mounted, enables and disables them, selects and
// deselects bundle layers, and refuses installation, removal, updates, and
// registries with DSH's own failure shapes.
//
// The pnpm-backed half of the DSH constructor (package operations, install
// controls, bundle detail CDN reads, plugin references) is not ported; see
// PARITY.md.

package pluginmanager

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	boothmr "github.com/zeokeel/zeokeel/packages/boot/hmr"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	atomicwrite "github.com/zeokeel/zeokeel/packages/util/atomic-write"
	officialbundles "github.com/zeokeel/zeokeel/packages/util/official-bundles"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service key (`ctx.pluginManager`).
const ServiceName = "pluginManager"

// Namespace is the Remote namespace.
const Namespace = "pluginManager"

// Key resolves the manager.
var Key = cordis.NewServiceKey[*PluginManager](ServiceName)

// binName is the diagnostic prefix DSH passes to app-boot.
const binName = "dsh"

// NPMMirrorRegistry is DSH NPMMIRROR_REGISTRY: the public fallback registry.
const NPMMirrorRegistry = "https://registry.npmmirror.com/"

// registryURL is DSH REGISTRY_URL: an http(s) URL, as pnpm's `--registry` takes it.
const registryURL = `^https?://\S+$`

// npmFileSources are DSH NPM_FILE_SOURCES, in their configured order.
var npmFileSources = []string{"jsdelivr", "unpkg", "npmmirror"}

// compatibilityFilename is DSH PROFILE_COMPATIBILITY_FILENAME.
const compatibilityFilename = "compatibility.json"

// Config is the DSH `PluginManager.Config` schema. Every pnpm-facing field is
// validated and kept for schema parity with DSH; this build runs no package
// manager, so only the validation is observable.
var Config = schemastery.Object(
	schemastery.Field("pnpmCommand", schemastery.String().Default("pnpm")),
	schemastery.Field("outputBytes", schemastery.Number().Step(1).Min(1).Default(16384)),
	schemastery.Field("lockWaitMs", schemastery.Number().Step(1).Min(0).Default(120000)),
	schemastery.Field("inspectTimeoutMs", schemastery.Number().Step(1).Min(1000).Default(20000)),
	schemastery.Field("githubConnectionTimeoutMs", schemastery.Number().Step(1).Min(1000).Default(5000)),
	schemastery.Field("gitTransportTimeoutMs", schemastery.Number().Step(1).Min(1000).Default(5000)),
	schemastery.Field("idleTimeoutMs", schemastery.Number().Step(1).Min(1000).Default(600000)),
	schemastery.Field("registry", schemastery.String().Pattern(registryURL)),
	schemastery.Field("fallbackRegistries", schemastery.Array(schemastery.String().Pattern(registryURL)).Default([]any{NPMMirrorRegistry})),
	schemastery.Field("versionListLimit", schemastery.Number().Step(1).Min(1).Default(20)),
	schemastery.Field("versionLookupConcurrency", schemastery.Number().Step(1).Min(1).Default(4)),
	schemastery.Field("detailMaxBytes", schemastery.Natural().Min(1).Default(1024*1024)),
	schemastery.Field("detailImageMaxBytes", schemastery.Natural().Min(1).Default(5*1024*1024)),
	schemastery.Field("detailFetchTimeoutMs", schemastery.Natural().Min(1).Max(timeout.MaxTimerDelayMs).Default(15000)),
	schemastery.Field("detailNpmFileSources", schemastery.Array(
		schemastery.Union(npmFileSources[0], npmFileSources[1], npmFileSources[2]),
	).Min(1).Default([]any{npmFileSources[0], npmFileSources[1], npmFileSources[2]})),
)

// Options is the decoded Config.
type Options struct {
	PnpmCommand               string   `json:"pnpmCommand"`
	OutputBytes               int64    `json:"outputBytes"`
	LockWaitMs                int64    `json:"lockWaitMs"`
	InspectTimeoutMs          int64    `json:"inspectTimeoutMs"`
	GithubConnectionTimeoutMs int64    `json:"githubConnectionTimeoutMs"`
	GitTransportTimeoutMs     int64    `json:"gitTransportTimeoutMs"`
	IdleTimeoutMs             int64    `json:"idleTimeoutMs"`
	Registry                  string   `json:"registry"`
	FallbackRegistries        []string `json:"fallbackRegistries"`
	VersionListLimit          int64    `json:"versionListLimit"`
	VersionLookupConcurrency  int64    `json:"versionLookupConcurrency"`
	DetailMaxBytes            int64    `json:"detailMaxBytes"`
	DetailImageMaxBytes       int64    `json:"detailImageMaxBytes"`
	DetailFetchTimeoutMs      int64    `json:"detailFetchTimeoutMs"`
	DetailNpmFileSources      []string `json:"detailNpmFileSources"`
}

// Plugin mounts the manager.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "plugin-manager" }

// Inject is DSH `static inject = ['loader', 'profileContext']`.
func (*Plugin) Inject() []string { return []string{"loader", "profileContext"} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var options Options
	if err := schemastery.Decode(value, &options); err != nil {
		return err
	}
	l, ok := ctx.Get(loader.ServiceKey)
	if !ok || l == nil {
		return errors.New("plugin-manager: the loader service is not available")
	}
	profile, ok := ctx.Get(appboot.ProfileContextKey)
	if !ok || profile == nil {
		return errors.New("plugin-manager: the profileContext service is not available")
	}
	manager := &PluginManager{
		ctx: ctx, loader: l, profile: profile, options: options,
		packages: appboot.NewPluginPackages(profile.Dir, profile.Options),
	}
	if _, err := ctx.Provide(Key, manager); err != nil {
		return err
	}
	// DSH protects the bundles this process started with; their files may
	// become unreadable afterwards.
	for _, name := range profile.StartedBundles {
		manager.protectsManager(name)
	}
	if _, err := gateway.Register(ctx, methods...); err != nil {
		return err
	}
	// The bundle-detail image route needs the Connection fetch registry; DSH
	// mounts it through `ctx.inject(['connection'], ...)`, so its absence
	// leaves the manager running without the route.
	if connectionService, ok := ctx.Get(connection.Key); ok && connectionService != nil {
		if _, err := connectionService.RegisterFetch(ctx, connection.ConnectionFetchRoute{
			Path:        DetailFilePath,
			Methods:     []string{http.MethodGet},
			RequestBody: connection.BodyBuffered,
			Fetch:       manager.serveDetailFile,
		}); err != nil {
			return err
		}
	}
	return nil
}

// PluginManager is the Host service backing the `pluginManager` Remote
// namespace.
type PluginManager struct {
	ctx     cordis.Context
	loader  *loader.Loader
	profile *appboot.ProfileContext
	options Options
	// packages resolves package metadata without activating a plugin (DSH
	// `ctx.pluginPackages`); see PARITY.md for the resolution roots.
	packages *appboot.PluginPackages

	mu sync.Mutex
	// managementBundles are bundles that carry plugin management; they stay
	// protected if their files later become unreadable.
	managementBundles map[string]bool
}

// pluginManagerOf resolves the manager owning one `pluginManager` invocation.
// The Gateway already refused the call when the service is absent.
func pluginManagerOf(inv *gateway.Invocation) *PluginManager {
	return gateway.MustReceiver[*PluginManager](inv)
}

// service is the option every `pluginManager` method carries: the Cordis key
// checked (and resolved) at call time.
var service = gateway.WithService(ServiceName)

// methods declares every Remote method the DSH client may call. The ones this
// build cannot serve answer with DSH's own refusal shapes. Declared at package
// load (see packages/api/gateway/static.go).
var methods = []gateway.Method{
	gateway.Unary(Namespace, "listPlugins", func(inv *gateway.Invocation, _ noArgs) ([]PluginInfo, error) {
		return pluginManagerOf(inv).ListPlugins()
	}, service),
	gateway.Unary(Namespace, "setPluginEnabled", func(inv *gateway.Invocation, a setPluginEnabledArgs) (ChangeResult, error) {
		return pluginManagerOf(inv).SetPluginEnabled(a.ID, a.Enabled)
	}, service),
	gateway.Unary(Namespace, "listBundles", func(inv *gateway.Invocation, _ noArgs) ([]BundleInfo, error) {
		return pluginManagerOf(inv).ListBundles()
	}, service),
	gateway.Unary(Namespace, "setBundleEnabled", func(inv *gateway.Invocation, a setBundleEnabledArgs) (ChangeResult, error) {
		return pluginManagerOf(inv).SetBundleEnabled(a.Name, a.Enabled)
	}, service),
	gateway.Unary(Namespace, "registries", func(inv *gateway.Invocation, _ noArgs) (PluginRegistries, error) {
		return pluginManagerOf(inv).Registries()
	}, service),
	gateway.Unary(Namespace, "listVersionExemptions", func(inv *gateway.Invocation, _ noArgs) (VersionExemptions, error) {
		return pluginManagerOf(inv).ListVersionExemptions()
	}, service),
	gateway.Unary(Namespace, "setVersionExemption", func(inv *gateway.Invocation, a setVersionExemptionArgs) (ChangeResult, error) {
		return pluginManagerOf(inv).SetVersionExemption(a.PackageVersion, a.RuntimeVersion, a.Enabled, a.AcceptRisk)
	}, service),
	gateway.Unary(Namespace, "inspect", func(inv *gateway.Invocation, a inspectArgs) (PluginSpecInspection, error) {
		return pluginManagerOf(inv).Inspect(a.Spec, a.Options)
	}, service, gateway.WithCancellation()),
	gateway.Unary(Namespace, "listVersions", func(inv *gateway.Invocation, a listVersionsArgs) (PluginVersionList, error) {
		return pluginManagerOf(inv).ListVersions(a.Name, a.Options)
	}, service, gateway.WithCancellation()),
	gateway.Unary(Namespace, "installBundle", func(inv *gateway.Invocation, a installBundleArgs) (ChangeResult, error) {
		return pluginManagerOf(inv).InstallBundle(a.Spec, a.Options)
	}, service),
	gateway.Unary(Namespace, "updateBundle", func(inv *gateway.Invocation, a updateBundleArgs) (PluginUpdateResult, error) {
		return pluginManagerOf(inv).UpdateBundle(a.Name, a.Version, a.Options)
	}, service),
	gateway.Unary(Namespace, "removeBundle", func(inv *gateway.Invocation, a removeBundleArgs) (ChangeResult, error) {
		return pluginManagerOf(inv).RemoveBundle(a.Name)
	}, service),
	gateway.Unary(Namespace, "waitForInstall", func(inv *gateway.Invocation, a waitForInstallArgs) (*ChangeResult, error) {
		return pluginManagerOf(inv).WaitForInstall(a.RequestID)
	}, service),
	gateway.Unary(Namespace, "cancelInstall", func(inv *gateway.Invocation, a cancelInstallArgs) (PluginInstallCancellation, error) {
		return pluginManagerOf(inv).CancelInstall(a.RequestID)
	}, service),
	gateway.Unary(Namespace, "readBundleDetail", func(inv *gateway.Invocation, a readBundleDetailArgs) (BundleDetail, error) {
		return pluginManagerOf(inv).ReadBundleDetail(a.Name, a.Language, a.Options)
	}, service),
}

func init() { gateway.Declare(PackageName, methods...) }

// Remote argument records: the wire fields are DSH's parameter names.

type noArgs struct{}

type setPluginEnabledArgs struct {
	ID      PluginEntryID `remote:"id"`
	Enabled bool          `remote:"enabled"`
}

type setBundleEnabledArgs struct {
	Name    string `remote:"name"`
	Enabled bool   `remote:"enabled"`
}

type setVersionExemptionArgs struct {
	PackageVersion string `remote:"packageVersion"`
	RuntimeVersion string `remote:"runtimeVersion"`
	Enabled        bool   `remote:"enabled"`
	AcceptRisk     bool   `remote:"acceptRisk,optional"`
}

type inspectOptions struct {
	Registry *string `json:"registry,omitempty"`
}

type inspectArgs struct {
	Spec    string          `remote:"spec"`
	Options *inspectOptions `remote:"options,optional"`
}

type listVersionsArgs struct {
	Name    string          `remote:"name"`
	Options *inspectOptions `remote:"options,optional"`
}

// InstallBundleOptions is DSH InstallBundleOptions.
type InstallBundleOptions struct {
	Enabled        *bool    `json:"enabled,omitempty"`
	SaveExact      bool     `json:"saveExact,omitempty"`
	RequestID      string   `json:"requestId,omitempty"`
	ApprovedBuilds []string `json:"approvedBuilds,omitempty"`
	Registry       *string  `json:"registry,omitempty"`
	// Expected is the dependency the caller expects this install to replace.
	Expected *ExpectedDependency `json:"expected,omitempty"`
}

// ExpectedDependency is DSH's `{ name, version }` install expectation.
type ExpectedDependency struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// UpdateBundleOptions is DSH UpdateBundleOptions.
type UpdateBundleOptions struct {
	Registry       *string  `json:"registry,omitempty"`
	Spec           string   `json:"spec,omitempty"`
	RequestID      string   `json:"requestId,omitempty"`
	ApprovedBuilds []string `json:"approvedBuilds,omitempty"`
}

// ReadBundleDetailOptions is DSH readBundleDetail's options.
type ReadBundleDetailOptions struct {
	NPMFileSources []string `json:"npmFileSources,omitempty"`
}

type installBundleArgs struct {
	Spec    string                `remote:"spec"`
	Options *InstallBundleOptions `remote:"options,optional"`
}

type updateBundleArgs struct {
	Name    string               `remote:"name"`
	Version string               `remote:"version"`
	Options *UpdateBundleOptions `remote:"options,optional"`
}

type removeBundleArgs struct {
	Name string `remote:"name"`
}

type waitForInstallArgs struct {
	RequestID string `remote:"requestId"`
}

type cancelInstallArgs struct {
	RequestID string `remote:"requestId"`
}

type readBundleDetailArgs struct {
	Name     string                   `remote:"name"`
	Language string                   `remote:"language"`
	Options  *ReadBundleDetailOptions `remote:"options,optional"`
}

// ListPlugins reads current plugins, including why a row cannot be changed
// through the profile patch.
func (m *PluginManager) ListPlugins() ([]PluginInfo, error) {
	rows, err := m.profileRows()
	if err != nil {
		return nil, err
	}
	entries := readPluginInventory(m.loader, m.packages)
	live := m.loader.Entries()
	out := make([]PluginInfo, 0, len(entries))
	for _, entry := range entries {
		actual := liveEntry(live, entry.EntryID)
		var candidates []loader.EntryOptions
		var actualID string
		if actual != nil {
			actualID = actual.LocalID()
			for _, row := range rows {
				if row.ID() == actualID {
					candidates = append(candidates, row)
				}
			}
		}
		switch {
		case officialbundles.ProtectedPlugins[entry.ModuleName] || entry.EntryID == m.ownerEntryID():
			reason := ReadOnlyManagementRequired
			entry.ReadOnlyReason = &reason
		case len(candidates) != 1 || candidates[0].Name() != entry.ModuleName || !m.includeOwned(actual):
			reason := ReadOnlyUnaddressable
			entry.ReadOnlyReason = &reason
		default:
			id := candidates[0].ID()
			entry.PatchID = &id
		}
		out = append(out, entry)
	}
	return out, nil
}

// liveEntry finds the Loader entry with the given id.
func liveEntry(entries []*loader.Entry, id string) *loader.Entry {
	for _, entry := range entries {
		if entry.ID() == id {
			return entry
		}
	}
	return nil
}

// includeOwned reports DSH's `actual?.parent.tree.ctx.fiber.entry?.id ===
// 'include'`: only rows the root Include owns are addressable by the profile
// patch.
func (m *PluginManager) includeOwned(entry *loader.Entry) bool {
	if entry == nil {
		return false
	}
	parent := entry.Parent()
	if parent == nil || parent.Tree == nil {
		return false
	}
	owner := parent.Tree.Owner()
	return owner != nil && owner.ID() == appboot.RootIncludeID
}

// ownerEntryID is DSH `ctx.fiber.entry?.id`: the Loader row hosting this
// manager.
func (m *PluginManager) ownerEntryID() string {
	id, _ := m.loader.Locate(m.ctx.Fiber())
	return id
}

// profileRows is DSH `flatten(composeEntries([readProfilePatches(...)]))`: the
// profile's composed rows, in declaration order.
func (m *PluginManager) profileRows() ([]loader.EntryOptions, error) {
	var rows []loader.EntryOptions
	err := readProfileState(func() error {
		patches, err := appboot.ReadProfilePatches(binName, m.profile, nil)
		if err != nil {
			return err
		}
		rows = flattenRows(appboot.ComposeEntries([][]include.PatchOptions{patches}, nil))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// flattenRows is DSH `flatten`: entries in depth-first order, group children
// included.
func flattenRows(rows []loader.EntryOptions) []loader.EntryOptions {
	out := make([]loader.EntryOptions, 0, len(rows))
	for _, row := range rows {
		out = append(out, row)
		if row.IsGroup() {
			children, ok := loader.AsSlice(row.Config())
			if !ok {
				continue
			}
			nested := make([]loader.EntryOptions, 0, len(children))
			for _, child := range children {
				if mapped, ok := loader.AsMap(child); ok {
					nested = append(nested, loader.EntryOptions(mapped))
				}
			}
			out = append(out, flattenRows(nested)...)
		}
	}
	return out
}

// managementFailure is DSH ManagementFailure: an expected refusal whose code
// the caller's locale renders.
type managementFailure struct {
	code         string
	incompatible []IncompatiblePlugin
}

func (e *managementFailure) Error() string { return e.code }

func fail(code string) error { return &managementFailure{code: code} }

// managementError converts a failure the way DSH managementError does: an
// expected refusal keeps its code, anything else becomes an operation error
// carrying its exact diagnostic.
func managementError(err error) *ManagementError {
	var platform *appboot.UnsupportedBundlePlatformError
	if errors.As(err, &platform) {
		return &ManagementError{Code: CodeUnsupportedPlatform, Platforms: platform.Platforms}
	}
	var refusal *managementFailure
	if !errors.As(err, &refusal) {
		return &ManagementError{Code: CodeOperationError, Diagnostic: err.Error()}
	}
	out := &ManagementError{Code: refusal.code}
	if refusal.incompatible != nil {
		out.Incompatible = refusal.incompatible
	}
	return out
}

// pluginManagerError is DSH PluginManagerError: a typed failure thrown by a
// management call rather than reported in a change result.
type pluginManagerError struct {
	message string
	code    string
}

func (e *pluginManagerError) Error() string { return e.message }

// Error codes (DSH PLUGIN_MANAGER_ERROR_CODES).
const (
	// ErrorProfileReadFailed: a profile file could not be read or parsed.
	ErrorProfileReadFailed = "PLUGIN_MANAGER_PROFILE_READ_FAILED"
	// ErrorUnavailable: the manager was disposed before the change started.
	ErrorUnavailable = "PLUGIN_MANAGER_UNAVAILABLE"
)

// readProfileState runs one synchronous profile read, converting its failure
// (DSH readProfileState).
func readProfileState(read func() error) error {
	if err := read(); err != nil {
		return &pluginManagerError{
			message: "plugin-manager: failed to read the profile: " + err.Error(),
			code:    ErrorProfileReadFailed,
		}
	}
	return nil
}

// SetPluginEnabled persists a plugin entry's desired enablement and applies it
// on live profiles.
func (m *PluginManager) SetPluginEnabled(id PluginEntryID, enabled bool) (ChangeResult, error) {
	return m.change(func(result *ChangeResult) (string, error) {
		row, err := m.findPlugin(id)
		if err != nil {
			return "", err
		}
		if row == nil {
			return "", fail(CodeUnknownPlugin)
		}
		if row.ReadOnlyReason != nil {
			return "", fail(*row.ReadOnlyReason)
		}
		if err := m.writePluginEnabled(*row.PatchID, row.ModuleName, enabled); err != nil {
			return "", err
		}
		required := []string{}
		if enabled && row.PatchID != nil {
			required = append(required, *row.PatchID)
		}
		if err := m.reloadInto(result, required); err != nil {
			return "", err
		}
		if m.hmrActive() {
			if current, err := m.findPlugin(id); err == nil && current != nil && current.Enabled != enabled {
				return ApplicationOverridden, nil
			}
		}
		return "", nil
	}, changeRequest{Stage: StageEnable, Target: id, Enabled: &enabled}, "plugin")
}

// findPlugin lists the rows and returns the one with the given entry id.
func (m *PluginManager) findPlugin(id PluginEntryID) (*PluginInfo, error) {
	rows, err := m.ListPlugins()
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].EntryID == id {
			return &rows[i], nil
		}
	}
	return nil, nil
}

// hostHmr returns the host HMR service, when one is composed.
func (m *PluginManager) hostHmr() *boothmr.Hmr {
	service, ok := m.ctx.Get(boothmr.Key)
	if !ok {
		return nil
	}
	return service
}

// hmrActive reports whether changes apply live: DSH's `ownerContext.get('hmr')
// !== undefined`. The HMR service recomposes the running profile whenever it
// is composed (`packages/boot/hmr` installs app-boot's recomposition itself),
// so a saved enablement applies without a restart; a startup-only profile
// (no `hmr` row) saves and waits for the next start.
func (m *PluginManager) hmrActive() bool {
	return m.hostHmr() != nil
}

// configure runs a profile mutation under the HMR transaction when changes
// apply live, as DSH's configure does.
func (m *PluginManager) configure(operation func() (string, error)) (string, error) {
	if !m.hmrActive() {
		return operation()
	}
	service := m.hostHmr()
	return boothmr.RunExclusiveValue(service, operation)
}

// changeRequest is the caller-supplied part of a change result.
type changeRequest struct {
	Stage   string
	Target  string
	Enabled *bool
}

// changeIdentity is DSH's optional `identity` argument to `change`: the facts
// an operation record carries when they differ from the request (a version
// exemption records the canonical package name, not the raw
// package@version target).
type changeIdentity struct {
	// Target is the operation's target; nil records no target.
	Target *string
	// Version is the package version the operation names, when it has one.
	Version string
}

// change persists an operation under the profile lock and reports whether the
// profile files changed (DSH change).
func (m *PluginManager) change(
	operation func(result *ChangeResult) (string, error),
	request changeRequest,
	reason string,
	identity ...changeIdentity,
) (ChangeResult, error) {
	id := randomID()
	target := m.operationTarget(reason, request.Target)
	version := ""
	if len(identity) > 0 {
		target = identity[0].Target
		version = identity[0].Version
	}
	facts := PluginOperation{ID: id, Reason: reason, Stage: request.Stage, Target: target, Enabled: request.Enabled, Version: version, Phase: "started"}
	m.reportOperation(facts)

	lockFile := filepath.Join(m.profile.Dir, "package.json")
	settled, err := atomicwrite.WithFileLock(context.Background(), lockFile, func() (ChangeResult, error) {
		before, err := m.diskState()
		if err != nil {
			return ChangeResult{}, err
		}
		result := ChangeResult{
			Changed:     false,
			Application: ApplicationRestartRequired,
			Stage:       request.Stage,
			Target:      request.Target,
			Enabled:     request.Enabled,
		}
		if m.hmrActive() {
			result.Application = ApplicationApplied
		} else {
			result.RestartReason = RestartReasonNoHMR
		}
		outcome, opErr := m.configure(func() (string, error) { return operation(&result) })
		switch {
		case opErr != nil:
			result.Application = ApplicationFailed
			result.Error = managementError(opErr)
		case outcome != "":
			result.Application = outcome
		case result.Application == ApplicationApplied && result.RestartReason != "":
			result.Application = ApplicationRestartRequired
		}
		if result.Application != ApplicationRestartRequired {
			result.RestartReason = ""
		}
		after, err := m.diskState()
		if err != nil {
			return ChangeResult{}, err
		}
		result.Changed = before != after
		m.ctx.Emit("plugin-manager/changed", map[string]any{"reason": reason})
		return result, nil
	}, atomicwrite.WaitFor(time.Duration(m.options.LockWaitMs)*time.Millisecond))
	if err != nil {
		m.reportOperation(facts)
		return ChangeResult{}, err
	}
	settledFacts := facts
	settledFacts.Stage = settled.Stage
	settledFacts.Target = target
	if settled.Bundle != "" {
		settledFacts.Target = nil
	}
	settledFacts.Application = settled.Application
	changed := settled.Changed
	settledFacts.Changed = &changed
	if settled.Version != "" {
		settledFacts.Version = settled.Version
	}
	if settled.Error != nil {
		settledFacts.ErrorCode = settled.Error.Code
	}
	if settled.RestartReason != "" {
		settledFacts.RestartReason = settled.RestartReason
	}
	settledFacts.Phase = "settled"
	m.reportOperation(settledFacts)
	return settled, nil
}

// reportOperation announces one diagnostic event without letting a diagnostic
// failure change the management result (DSH reportOperation).
func (m *PluginManager) reportOperation(operation PluginOperation) {
	operation.Time = time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	m.ctx.ParallelAsync("plugin-manager/operation", operation)
}

// reloadInto is DSH reload: with a live HMR service the running profile is
// recomposed and the reload's warnings and restart reason reach the result;
// without one the saved patches only have to compose, and the change waits for
// the next start.
func (m *PluginManager) reloadInto(result *ChangeResult, requiredIDs []string) error {
	if service := m.hostHmr(); m.hmrActive() {
		reconciled, err := service.ReconcileProfile(requiredIDs)
		if err != nil {
			return err
		}
		if reconciled.Warnings != nil {
			result.Warnings = reconciled.Warnings
		}
		reason := reconciled.RestartReason
		if reason == "" && len(reconciled.Pending) > 0 {
			reason = reconciled.Pending[0].Reason
		}
		if reason != "" {
			result.RestartReason = reason
		}
		return nil
	}
	patches, err := appboot.ReadProfilePatches(binName, m.profile, nil)
	if err != nil {
		return err
	}
	appboot.ComposeEntries([][]include.PatchOptions{patches}, nil)
	return nil
}

// operationTarget is DSH operationTarget: the package name of an install or
// remove target, the entry id of a plugin target, else null.
func (m *PluginManager) operationTarget(reason, target string) *string {
	if reason != "plugin" {
		return nil
	}
	if len(target) > 256 {
		return nil
	}
	if liveEntry(m.loader.Entries(), target) == nil {
		return nil
	}
	return &target
}

// diskState is DSH diskState: the profile files an operation may rewrite,
// joined so a comparison sees any change. An absent file counts as empty; any
// other read failure rejects, as DSH's throwing reader does.
func (m *PluginManager) diskState() (string, error) {
	parts := make([]string, 0, 4)
	for _, name := range []string{"package.json", appboot.ProfilePatchFilename, "pnpm-workspace.yaml", compatibilityFilename} {
		data, err := os.ReadFile(filepath.Join(m.profile.Dir, name))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				parts = append(parts, "")
				continue
			}
			return "", err
		}
		parts = append(parts, string(data))
	}
	return strings.Join(parts, "\x00"), nil
}

// randomID is DSH `randomUUID()`.
func randomID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	hexed := hex.EncodeToString(buf[:])
	return hexed[0:8] + "-" + hexed[8:12] + "-" + hexed[12:16] + "-" + hexed[16:20] + "-" + hexed[20:32]
}
