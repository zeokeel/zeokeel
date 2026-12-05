// Port of DSH packages/boot/app-boot/src/index.ts: patch-list loading
// (loadOptionalPatches, loadOverlayPatches, parsePatchList with inserted-name
// anchoring), mountRootInclude, the startup audit (auditStartupEntries,
// StartupError and its diagnostics), and boot.
//
// Not ported (PARITY.md): `.env` layering (loadEnv/loadLayeredEnv), config
// dumps, fail-loud process hooks, profile recomposition/reload, compatibility
// preflight, profile-plugins, config schema, and the npm runtime resolution.

package appboot

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	"github.com/zeokeel/zeokeel/third_party/group"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// LoadOptionalPatches loads an optional patch list; a missing file is
// (nil, nil). A present but unreadable or malformed file fails loud.
func LoadOptionalPatches(binName, file string) ([]include.PatchOptions, error) {
	content, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: failed to read patches %s: %v", binName, file, err)
	}
	return parsePatchList(binName, file, string(content), "patches")
}

// LoadOverlayPatches loads a required overlay patch list: a bundle's
// `cordis.patch.yml` or a `--patch <path>` overlay; a missing file fails.
func LoadOverlayPatches(binName, file string) ([]include.PatchOptions, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("%s: failed to read overlay %s: %v", binName, file, err)
	}
	return parsePatchList(binName, file, string(content), "overlay")
}

// anchorInsertedPluginNames converts inserted filesystem paths to file URLs,
// anchoring relative paths beside the patch file; other names stay literal.
// Embedded bundle files have no filesystem directory, so their names stay
// literal (PARITY.md).
func anchorInsertedPluginNames(patches []include.PatchOptions, file string) []include.PatchOptions {
	if strings.HasPrefix(file, embeddedPrefix) {
		return patches
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		return patches
	}
	base := filepath.Dir(abs)
	var visit func(entry map[string]any)
	visit = func(entry map[string]any) {
		if name, ok := entry["name"].(string); ok &&
			(filepath.IsAbs(name) || strings.HasPrefix(name, "./") || strings.HasPrefix(name, "../")) {
			target := name
			if !filepath.IsAbs(name) {
				target = filepath.Join(base, name)
			}
			entry["name"] = fileURL(target)
		}
		if entry["group"] == true {
			if list, ok := loader.AsSlice(entry["config"]); ok {
				for _, child := range list {
					if m, ok := loader.AsMap(child); ok {
						visit(m)
					}
				}
			}
		}
	}
	for _, patch := range patches {
		if list, ok := loader.AsSlice(patch["insert"]); ok {
			for _, entry := range list {
				if m, ok := loader.AsMap(entry); ok {
					visit(m)
				}
			}
		}
	}
	return patches
}

// parsePatchList parses one loader patch list: a top-level YAML array of
// Include PatchOptions (`!!js` expressions allowed).
func parsePatchList(binName, file, content, label string) ([]include.PatchOptions, error) {
	parsed, err := include.ParseEntryYAML(content)
	if err != nil {
		return nil, fmt.Errorf("%s: failed to parse %s %s: %v", binName, label, file, err)
	}
	list, ok := parsed.([]any)
	if !ok {
		return nil, fmt.Errorf("%s: %s %s must be a top-level YAML array of loader patch entries", binName, label, file)
	}
	// Patch rows become the Go map carrier the loader mutates (a leaf entry's
	// `config` keeps its ordered object).
	list = include.NormalizeEntryRows(list)
	out := make([]include.PatchOptions, len(list))
	for index, entry := range list {
		m, ok := loader.AsMap(entry)
		if !ok {
			return nil, fmt.Errorf("%s: %s entry %d in %s must be a mapping (a loader patch entry)", binName, label, index+1, file)
		}
		out[index] = include.PatchOptions(m)
	}
	return anchorInsertedPluginNames(out, file), nil
}

// RootIncludeID is the pinned id of the bootstrap Include: app glue, not a
// config row, so its id stays stable in diagnostics.
const RootIncludeID = "include"

// MountRootInclude installs the `include` and `group` builtins and mounts the
// bootstrap Include over absoluteConfigPath with patches.
func MountRootInclude(l *loader.Loader, absoluteConfigPath string, patches []include.PatchOptions) (*loader.Entry, error) {
	l.Builtins["include"] = include.New
	l.Builtins["group"] = group.New
	config := map[string]any{"path": absoluteConfigPath}
	if len(patches) > 0 {
		list := make([]any, len(patches))
		for i, patch := range patches {
			list[i] = map[string]any(patch)
		}
		config["patches"] = list
	}
	id, err := l.Root.Create(loader.EntryOptions{"id": RootIncludeID, "name": "cordis:include", "config": config})
	if id == "" {
		id = RootIncludeID
	}
	entry, ok := l.Store(id)
	if !ok {
		if err == nil {
			err = errors.New("bootstrap include was not created")
		}
		return nil, err
	}
	return entry, nil
}

// includeResolutionBase is the root Include's module-resolution base: the
// directory holding its config path, resolved against the tree's own base
// (DSH `new URL('.', new URL(includeConfig.path, baseUrl)).href`).
func includeResolutionBase(l *loader.Loader, entry *loader.Entry) string {
	config, _ := loader.AsMap(entry.Config())
	requested, _ := config["path"].(string)
	if requested == "" {
		return ""
	}
	filename := requested
	if !filepath.IsAbs(filename) {
		base := l.EntryTree.BaseURL()
		parsed, err := url.Parse(base)
		if err != nil || parsed.Scheme != "file" {
			return ""
		}
		ref, err := url.Parse(requested)
		if err != nil {
			return ""
		}
		resolved := parsed.ResolveReference(ref)
		if resolved.Scheme != "file" {
			return ""
		}
		filename = filepath.FromSlash(resolved.Path)
	}
	return fileURL(filepath.Dir(filename)) + "/"
}

// requiredStartupEntryIds are the entry ids whose presence defines a usable
// application: an enabled listed entry must activate.
var requiredStartupEntryIds = map[string]bool{
	"agent-loop": true, "tool-registry-native": true, "tool-registry-ptc": true, "webserver": true,
	"web-runtime": true, "modules": true, "connection": true, "headless-runner": true, "acp": true,
	"sdk-jsonrpc-server": true,
}

// RequiredStartupEntryIDs lists the required ids (sorted).
func RequiredStartupEntryIDs() []string {
	out := make([]string, 0, len(requiredStartupEntryIds))
	for id := range requiredStartupEntryIds {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Outcome is an inactive entry's failure or missing services.
type Outcome struct {
	// Pending is true for an entry waiting for services; Missing lists them.
	Pending bool
	Missing []string
	// Err is the activation failure; Phase labels where it happened.
	Err   error
	Phase string
}

// InactiveEntry is one entry that did not activate.
type InactiveEntry struct {
	Entry   *loader.Entry
	ID      string
	Name    string
	Outcome Outcome
}

// StartupEntryDiagnostic is inactive plugin metadata without its Context or Fiber.
type StartupEntryDiagnostic struct {
	ID         string
	Module     string
	Required   bool
	FiberState cordis.FiberState
	Outcome    Outcome
}

// StartupError is a startup audit failure.
type StartupError struct {
	Message string
	Entries []StartupEntryDiagnostic
	// Composition is the plugin state captured before disposal.
	Composition *StartupCompositionDiagnostic
	// ConfigurationPath is the root configuration, attached by Boot.
	ConfigurationPath string
}

func (e *StartupError) Error() string { return e.Message }

// Unwrap returns the original activation failures.
func (e *StartupError) Unwrap() []error {
	var out []error
	for _, entry := range e.Entries {
		if entry.Outcome.Err != nil {
			out = append(out, entry.Outcome.Err)
		}
	}
	return out
}

// formatActivationError renders an error and its causes, one per line
// (Go errors carry no stacks).
func formatActivationError(err error) string {
	var details []string
	seen := map[error]bool{}
	var visit func(error)
	visit = func(e error) {
		if e == nil {
			return
		}
		if hashable(e) {
			if seen[e] {
				return
			}
			seen[e] = true
		}
		// The kernel wraps a plugin's own failure as `plugin failed: <message>`;
		// DSH prints the original error.
		var kernel *cordis.CordisError
		if errors.As(e, &kernel) && e == error(kernel) && kernel.Code() == cordis.CodePluginFailed {
			details = append(details, kernel.Detail())
		} else {
			details = append(details, e.Error())
		}
		switch u := e.(type) {
		case interface{ Unwrap() []error }:
			for _, child := range u.Unwrap() {
				visit(child)
			}
		case interface{ Unwrap() error }:
			if inner := u.Unwrap(); inner != nil && !strings.Contains(e.Error(), inner.Error()) {
				visit(inner)
			}
		}
	}
	visit(err)
	return strings.Join(details, "\n")
}

func hashable(e error) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	_ = map[error]bool{e: true}
	return true
}

// injectNames reads an entry `inject` option: a name list, or a mapping whose
// keys are names (a `{ required: false }` value does not gate activation).
func injectNames(value any) []string {
	var out []string
	if list, ok := loader.AsSlice(value); ok {
		for _, item := range list {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	if m, ok := loader.AsMap(value); ok {
		for name, spec := range m {
			if s, ok := loader.AsMap(spec); ok && s["required"] == false {
				continue
			}
			out = append(out, name)
		}
		sort.Strings(out)
	}
	return out
}

// Auditor inspects a settled Loader tree.
type Auditor struct {
	Loader *loader.Loader
	// Lookup resolves entry names to implementations (for missing-service
	// lists); nil uses registry.Lookup.
	Lookup func(name string) (registry.Factory, bool)
	// Include is the bootstrap Include, which must activate.
	Include *loader.Entry
}

func (a *Auditor) factory(name string) (registry.Factory, bool) {
	if rest, ok := strings.CutPrefix(name, "cordis:"); ok {
		f, ok := a.Loader.Builtins[rest]
		return f, ok
	}
	if a.Lookup != nil {
		return a.Lookup(name)
	}
	return registry.Lookup(name)
}

// missingServices lists the services a pending entry still waits for.
func (a *Auditor) missingServices(entry *loader.Entry, fiber *cordis.Fiber) []string {
	names := map[string]bool{}
	var ordered []string
	add := func(list []string) {
		for _, name := range list {
			if !names[name] {
				names[name] = true
				ordered = append(ordered, name)
			}
		}
	}
	if f, ok := a.factory(entry.Name()); ok {
		if injector, ok := f().(cordis.PluginInjector); ok {
			add(injector.Inject())
		}
	}
	add(injectNames(entry.Options()["inject"]))
	ctx, ok := fiber.Context()
	if !ok {
		ctx = a.Loader.Context()
	}
	var missing []string
	for _, name := range ordered {
		if _, ok := ctx.GetNamed(name); !ok {
			missing = append(missing, name)
		}
	}
	return missing
}

// InactiveEntries collects activation failures and pending entries. Entries
// whose name has no Go implementation are not failures here: they are listed
// by Loader.Unresolved (PARITY.md).
func (a *Auditor) InactiveEntries() []InactiveEntry {
	var failures []InactiveEntry
	for _, entry := range a.Loader.Entries() {
		if entry.Unresolved() || entry.Disabled() {
			continue
		}
		identify := InactiveEntry{Entry: entry, ID: entry.Options().ID(), Name: entry.Name()}
		fiber := entry.Fiber()
		if fiber == nil {
			identify.Outcome = Outcome{Err: errors.New("failed to import")}
			failures = append(failures, identify)
			continue
		}
		switch state := fiber.State(); state {
		case cordis.Active:
			continue
		case cordis.Failed:
			err := fiber.Error()
			if err == nil {
				err = errors.New("fiber state failed")
			}
			identify.Outcome = Outcome{Err: err}
		case cordis.Pending:
			identify.Outcome = Outcome{Pending: true, Missing: a.missingServices(entry, fiber)}
		default:
			identify.Outcome = Outcome{Err: fmt.Errorf("fiber state %s", state)}
		}
		failures = append(failures, identify)
	}
	return failures
}

func failureDetail(outcome Outcome) string {
	prefix := ""
	if outcome.Phase != "" {
		prefix = outcome.Phase + ": "
	}
	return prefix + formatActivationError(outcome.Err)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func missingList(missing []string) string {
	if len(missing) == 0 {
		return "unknown"
	}
	return strings.Join(missing, ", ")
}

// inactiveDiagnostic is the stable per-entry text.
func inactiveDiagnostic(failure InactiveEntry) string {
	detail := ""
	if failure.Outcome.Pending {
		detail = fmt.Sprintf("pending (waiting for %s: %s)", plural(len(failure.Outcome.Missing), "service", "services"), missingList(failure.Outcome.Missing))
	} else {
		detail = failureDetail(failure.Outcome)
	}
	return fmt.Sprintf("%s (%s): %s", failure.ID, failure.Name, detail)
}

// ActivationDiagnostic renders optional-only warnings.
func ActivationDiagnostic(binName string, failures []InactiveEntry) string {
	lines := make([]string, len(failures))
	for i, failure := range failures {
		lines[i] = inactiveDiagnostic(failure)
	}
	return fmt.Sprintf("%s: warning: %d %s did not activate\n%s\n", binName, len(failures), plural(len(failures), "entry", "entries"), strings.Join(lines, "\n"))
}

// startupDiagnostic groups startup failures and pending services, marking every required entry.
func startupDiagnostic(binName string, failures []InactiveEntry, required map[*loader.Entry]bool) string {
	lines := []string{fmt.Sprintf("%s: startup failed: %d required %s did not activate", binName, len(required), plural(len(required), "plugin", "plugins"))}
	var failed, pending []InactiveEntry
	for _, failure := range failures {
		if failure.Outcome.Pending {
			pending = append(pending, failure)
		} else {
			failed = append(failed, failure)
		}
	}
	sort.SliceStable(pending, func(i, j int) bool { return required[pending[i].Entry] && !required[pending[j].Entry] })
	label := func(failure InactiveEntry) string {
		if required[failure.Entry] {
			return failure.ID + " (required)"
		}
		return failure.ID
	}
	if len(failed) > 0 {
		lines = append(lines, "", fmt.Sprintf("Failed plugins (%d):", len(failed)))
		for _, failure := range failed {
			lines = append(lines, "  "+label(failure), "    Package: "+failure.Name)
			for _, line := range strings.Split(failureDetail(failure.Outcome), "\n") {
				lines = append(lines, "    "+line)
			}
		}
	}
	if len(pending) > 0 {
		width := len("Plugin")
		for _, failure := range pending {
			width = max(width, len(label(failure)))
		}
		width += 2
		pad := func(s string) string { return s + strings.Repeat(" ", max(0, width-len(s))) }
		lines = append(lines, "", fmt.Sprintf("Plugins waiting for services (%d):", len(pending)), "  "+pad("Plugin")+"Missing services")
		for _, failure := range pending {
			lines = append(lines, "  "+pad(label(failure))+missingList(failure.Outcome.Missing))
		}
	}
	return strings.Join(lines, "\n")
}

// AuditStartupEntries applies the startup policy to a settled Loader tree:
// an inactive bootstrap Include or required entry is a *StartupError (whose
// message includes optional failures too); other inactive entries produce one
// warning through warn.
func (a *Auditor) AuditStartupEntries(binName string, warn func(line string)) error {
	failures := a.InactiveEntries()
	required := map[*loader.Entry]bool{}
	for _, failure := range failures {
		if (a.Include != nil && failure.Entry == a.Include) || requiredStartupEntryIds[failure.ID] {
			required[failure.Entry] = true
		}
	}
	if len(required) > 0 {
		entries := make([]StartupEntryDiagnostic, len(failures))
		for i, failure := range failures {
			var state cordis.FiberState
			if fiber := failure.Entry.Fiber(); fiber != nil {
				state = fiber.State()
			}
			entries[i] = StartupEntryDiagnostic{ID: failure.ID, Module: failure.Name, Required: required[failure.Entry], FiberState: state, Outcome: failure.Outcome}
		}
		return &StartupError{Message: startupDiagnostic(binName, failures, required), Entries: entries}
	}
	if len(failures) > 0 && warn != nil {
		warn(ActivationDiagnostic(binName, failures))
	}
	return nil
}

// UnresolvedDiagnostic is the Go-only startup note listing every enabled row
// whose name has no Go implementation in this build. clientOnly marks rows
// whose package ships a browser half (served by client-modules); nil marks none.
func UnresolvedDiagnostic(binName string, rows []loader.UnresolvedEntry, clientOnly func(name string) bool) string {
	if len(rows) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: note: %d %s no Go implementation in this build (skipped by the Loader)\n", binName, len(rows), plural(len(rows), "entry has", "entries have"))
	for _, row := range rows {
		suffix := ""
		if clientOnly != nil && clientOnly(row.Name) {
			suffix = " [browser half served]"
		}
		fmt.Fprintf(&b, "  %s (%s)%s\n", row.ID, row.Name, suffix)
	}
	return b.String()
}

// BootOptions are the inputs of Boot.
type BootOptions struct {
	// Patches are overlay patches applied over the included tree.
	Patches []include.PatchOptions
	// Prepare is host setup run after Loader installation and before any
	// config-tree entry mounts.
	Prepare func(ctx cordis.Context) error
	// Lookup resolves entry names; nil uses registry.Lookup.
	Lookup func(name string) (registry.Factory, bool)
	// Home is the Harness home behind `dshHomePath(...)`; empty resolves
	// ZEOKEEL_HOME / ~/.zeokeel.
	Home string
	// Env overrides the `!!js` environment (HomePath and BaseURL are set by Boot).
	Env *loader.Env
	// Warn receives optional-entry warnings; nil writes to os.Stderr.
	Warn func(text string)
	// EnableLogs enables Loader apply/unload logs.
	EnableLogs bool
	// Root is the root context to boot on (Go-only, so the caller can attach
	// log exporters first); nil creates cordis.Root().
	Root *cordis.Context
}

// App is a booted application tree.
type App struct {
	// Ctx is the root context.
	Ctx    cordis.Context
	Loader *loader.Loader
	// Include is the bootstrap Include entry.
	Include *loader.Entry
	auditor *Auditor
}

// Auditor returns the startup auditor over this tree.
func (a *App) Auditor() *Auditor { return a.auditor }

// Unresolved lists the enabled rows without a Go implementation.
func (a *App) Unresolved() []loader.UnresolvedEntry { return a.Loader.Unresolved() }

// Dispose disposes the whole tree.
func (a *App) Dispose() error { return a.Ctx.DisposeAll() }

// Boot boots the Loader against absoluteConfigPath and returns after the whole
// tree settles and the startup audit passes. A *StartupError reports an
// inactive required entry; other errors are labelled `host preparation
// failed` (Prepare) or `plugin tree failed to load`. The tree is disposed
// before an error returns.
func Boot(binName, absoluteConfigPath string, options BootOptions) (*App, error) {
	root := cordis.Root()
	if options.Root != nil {
		root = *options.Root
	}
	warn := options.Warn
	if warn == nil {
		warn = func(text string) { _, _ = io.WriteString(os.Stderr, text) }
	}
	stage := "host preparation failed"
	fail := func(cause error) (*App, error) {
		_ = root.DisposeAll()
		var startup *StartupError
		if errors.As(cause, &startup) {
			startup.ConfigurationPath = absoluteConfigPath
			return nil, startup
		}
		return nil, fmt.Errorf("%s: %s: %w", binName, stage, cause)
	}
	home := options.Home
	if home == "" {
		home = homepaths.ResolveDshHome("", nil)
	}
	env := loader.DefaultEnv()
	if options.Env != nil {
		env = *options.Env
	}
	env.HomePath = func(segments ...string) (string, error) {
		return homepaths.DshHomePathIn(home, segments...), nil
	}
	env.CategoryPath = func(category string, segments ...string) (string, error) {
		return homepaths.DshPathIn(homepaths.DshPathLocation{Category: homepaths.DshHomeCategory(category), DshHome: home}, segments...), nil
	}
	// DSH provides the home-path services before it installs the Loader; a
	// `!!js` expression resolves `dshHomePath`/`dshPath` through the context
	// (`with (ctx)`), so the services and the hooks above answer the same
	// directory.
	if err := ProvideHomePaths(root, home); err != nil {
		return fail(err)
	}
	l, _, err := loader.Start(root, loader.Options{
		BaseDir:    filepath.Dir(absoluteConfigPath),
		Env:        &env,
		Lookup:     options.Lookup,
		EnableLogs: options.EnableLogs,
	})
	if err != nil {
		return fail(err)
	}
	if options.Prepare != nil {
		if err := options.Prepare(root); err != nil {
			return fail(err)
		}
	}
	stage = "plugin tree failed to load"
	// The launcher's own copy is prepared here: compatibility decisions must be
	// made before the root Include imports anything (DSH runs the same call
	// inside mountRootInclude). A profile composition becomes one insertion
	// patch over the profile's empty root, so the profile's own override
	// patches are not lost (PARITY.md).
	prepared, err := PrepareProfilePatches(root, options.Patches, fileURL(filepath.Dir(absoluteConfigPath))+"/", binName)
	if err != nil {
		return fail(err)
	}
	entry, err := MountRootInclude(l, absoluteConfigPath, prepared)
	if entry == nil {
		return fail(err)
	}
	root.WhenIdle()
	app := &App{Ctx: root, Loader: l, Include: entry, auditor: &Auditor{Loader: l, Lookup: options.Lookup, Include: entry}}
	if err := app.auditor.AuditStartupEntries(binName, warn); err != nil {
		var startup *StartupError
		if errors.As(err, &startup) {
			startup.Composition = CaptureStartupComposition(l, options.Lookup)
		}
		return fail(err)
	}
	return app, nil
}

// recordedFailure is DSH RecordedFailure: an inactive entry as a
// reconciliation found it before changing anything.
type recordedFailure struct {
	entry      *loader.Entry
	options    string
	diagnostic string
}

// optionsJSON is `JSON.stringify(failure.options)`, used only to compare an
// entry's options before and after an update.
func optionsJSON(entry *loader.Entry) string {
	if entry == nil {
		return ""
	}
	data, err := json.Marshal(map[string]any(entry.Options()))
	if err != nil {
		return fmt.Sprintf("%#v", map[string]any(entry.Options()))
	}
	return string(data)
}

// reloadDiagnostic is DSH reloadDiagnostic: the stable per-entry text,
// without stack frames.
func reloadDiagnostic(failure InactiveEntry) string { return inactiveDiagnostic(failure) }

// ReconcileProfilePatches is DSH reconcileProfilePatches (the
// `withResolution: false` path of `recompose`): it applies a complete patch
// list to the root Include and judges activation. A new or changed failure,
// or an inactive entry in requiredIDs (pending included), rejects; an entry
// waiting for a service is otherwise a warning. It returns the diagnostics of
// the inactive entries. See PARITY.md for the differences from DSH.
func ReconcileProfilePatches(l *loader.Loader, patches []include.PatchOptions, binName string, requiredIDs []string) ([]string, error) {
	entry, ok := l.Store(RootIncludeID)
	if !ok || entry == nil {
		return nil, errors.New(binName + ": profile reload requires the root Include entry")
	}
	// A reload re-admits the profile's composition: DSH prepares the patch list
	// again (`prepareProfilePatches`) before the Include updates, so a plugin
	// that became incompatible after a package change is denied here too.
	prepared, err := PrepareProfilePatches(l.Context(), patches, includeResolutionBase(l, entry), binName)
	if err != nil {
		return nil, err
	}
	patches = prepared
	auditor := &Auditor{Loader: l}
	var previous []recordedFailure
	for _, failure := range auditor.InactiveEntries() {
		previous = append(previous, recordedFailure{entry: failure.Entry, options: optionsJSON(failure.Entry), diagnostic: reloadDiagnostic(failure)})
	}
	config, _ := loader.AsMap(entry.Config())
	next := map[string]any{}
	for key, value := range config {
		next[key] = value
	}
	list := make([]any, len(patches))
	for i, patch := range patches {
		list[i] = map[string]any(loader.Clone(map[string]any(patch)).(map[string]any))
	}
	next["patches"] = list
	if err := l.EntryTree.Update(RootIncludeID, loader.EntryOptions{"config": next}); err != nil {
		return nil, err
	}
	l.Context().WhenIdle()
	failures := auditor.InactiveEntries()
	var introduced []InactiveEntry
	for _, failure := range failures {
		if slices.Contains(requiredIDs, failure.ID) {
			introduced = append(introduced, failure)
			continue
		}
		// An entry waiting for a service starts once a provider appears.
		if failure.Outcome.Pending {
			continue
		}
		same := false
		options, diagnostic := optionsJSON(failure.Entry), reloadDiagnostic(failure)
		for _, record := range previous {
			if record.entry == failure.Entry && record.options == options && record.diagnostic == diagnostic {
				same = true
				break
			}
		}
		if !same {
			introduced = append(introduced, failure)
		}
	}
	if len(introduced) > 0 {
		return nil, errors.New(strings.TrimRight(ActivationDiagnostic(binName, introduced), "\n"))
	}
	l.Context().Emit("app-boot/config-reload")
	warnings := make([]string, len(failures))
	for i, failure := range failures {
		warnings[i] = reloadDiagnostic(failure)
	}
	return warnings, nil
}
