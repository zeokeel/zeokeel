// Port of DSH packages/typert/loader/src/index.ts.
//
// DSH resolves each Loader entry's package.json and dynamically imports its
// `./typert` export (a generated `TYPERT` manifest). Go cannot import at run
// time: a package that contributes Typert reflection calls Contribute from
// its init() (next to its internal/registry row), and that compile-time table
// stands in for the `./typert` export. Everything after resolution — entry
// qualification, per-package caching, the activation aggregate, steady-state
// logging and withdrawal on unmount — follows DSH (see PARITY.md).

package loader

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	internal "github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// TypertHostExport is the package.json exports key naming a package's
// host-face typert artifact.
const TypertHostExport = "./typert"

// Name is the Cordis plugin name.
const Name = "typert-loader"

// Config is the explicit package artifacts whose owning plugins are nested
// behind another Loader entry.
var Config = schemastery.Object(
	schemastery.Field("packages", schemastery.Array(schemastery.String().Min(1)).Default([]any{})),
)

// Options is the decoded Config.
type Options struct {
	// Packages are exact npm package names that must resolve and export
	// `./typert`.
	Packages []string `json:"packages"`
}

// ManifestFactory produces one package's host-face contribution (DSH: the
// `TYPERT` export of its `./typert` module).
type ManifestFactory func() (registry.Contribution, error)

var (
	contributorsMu sync.RWMutex
	contributors   = map[string]ManifestFactory{}
)

// Contribute declares that packageName exports `./typert`, produced by
// factory. Call it from the contributing package's init(); declaring a
// package twice panics (a compile-time assembly error).
func Contribute(packageName string, factory ManifestFactory) {
	contributorsMu.Lock()
	defer contributorsMu.Unlock()
	if _, dup := contributors[packageName]; dup {
		panic(fmt.Sprintf("typert-loader: %s contributes twice", packageName))
	}
	contributors[packageName] = factory
}

func contributorOf(packageName string) (ManifestFactory, bool) {
	contributorsMu.RLock()
	defer contributorsMu.RUnlock()
	factory, ok := contributors[packageName]
	return factory, ok
}

// Plugin is the `typert-loader` plugin.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject requires the registry this plugin feeds and the Loader it observes.
func (*Plugin) Inject() []string { return []string{registry.ServiceName, "loader"} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// ValidateTypertManifest narrows one package's contribution: it must be
// owned by pkgName, be the host face, and carry well-formed reflection and
// invocation descriptors. Failures name the package and defect.
func ValidateTypertManifest(pkgName string, manifest *registry.Contribution) (registry.Contribution, error) {
	fail := func(format string, args ...any) (registry.Contribution, error) {
		return registry.Contribution{}, fmt.Errorf("typert-loader: "+pkgName+" "+format, args...)
	}
	if manifest == nil {
		return fail("exports %q but its module has no TYPERT manifest object", TypertHostExport)
	}
	if manifest.Package != pkgName {
		return fail("TYPERT manifest names package %s — the manifest must be owned by the package that exports it", jsonQuote(manifest.Package))
	}
	if manifest.Face != registry.FaceHost {
		return fail("exports %q but TYPERT.face is not \"host\"", TypertHostExport)
	}
	for _, schema := range manifest.Schemas {
		if schema.Name == "" {
			return fail("schema has a missing or empty name")
		}
		if schema.Create == nil {
			return fail("TYPERT schema %q has no create() factory", schema.Name)
		}
	}
	for _, service := range manifest.Model.Services {
		if err := requireStrings(pkgName, "service", map[string]string{"key": service.Key, "exportName": service.ExportName}, "key", "exportName"); err != nil {
			return registry.Contribution{}, err
		}
		if err := requireMembers(pkgName, service.Members, service.Types, fmt.Sprintf("service %q", service.Key)); err != nil {
			return registry.Contribution{}, err
		}
	}
	for _, event := range manifest.Model.Events {
		if event.Name == "" {
			return fail("event has a missing or empty name")
		}
		if event.Signature == "" {
			return fail("event %q has a missing or empty signature", event.Name)
		}
	}
	for _, object := range manifest.Model.Objects {
		if err := requireStrings(pkgName, "object", map[string]string{"name": object.Name, "exportName": object.ExportName}, "name", "exportName"); err != nil {
			return registry.Contribution{}, err
		}
		if err := requireMembers(pkgName, object.Members, object.Types, fmt.Sprintf("object %q", object.Name)); err != nil {
			return registry.Contribution{}, err
		}
	}
	for _, invocation := range manifest.Invocations {
		if err := requireInvocation(pkgName, invocation); err != nil {
			return registry.Contribution{}, err
		}
	}
	return *manifest, nil
}

var memberKinds = map[string]bool{"property": true, "method": true, "getter": true, "setter": true, "call": true, "construct": true, "index": true}

func requireStrings(pkgName, subject string, values map[string]string, keys ...string) error {
	for _, key := range keys {
		if values[key] == "" {
			return fmt.Errorf("typert-loader: %s %s has a missing or empty %s", pkgName, subject, key)
		}
	}
	return nil
}

func requireMembers(pkgName string, members []registry.MemberModel, types []registry.TypeModel, subject string) error {
	for _, member := range members {
		if err := requireStrings(pkgName, subject+" member", map[string]string{"name": member.Name, "signature": member.Signature}, "name", "signature"); err != nil {
			return err
		}
		if !memberKinds[member.Kind] {
			return fmt.Errorf("typert-loader: %s %s member %q has invalid kind", pkgName, subject, member.Name)
		}
	}
	for _, typ := range types {
		if err := requireStrings(pkgName, subject+" type", map[string]string{"name": typ.Name, "declaration": typ.Declaration}, "name", "declaration"); err != nil {
			return err
		}
	}
	return nil
}

func requireInvocation(pkgName string, invocation *protocol.InvocationDescriptor) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("typert-loader: "+pkgName+" "+format, args...)
	}
	if invocation == nil {
		return fail("invocation must be an object")
	}
	if err := requireStrings(pkgName, "invocation", map[string]string{
		"id": invocation.ID, "service": invocation.Service, "namespace": invocation.Namespace, "method": invocation.Method,
	}, "id", "service", "namespace", "method"); err != nil {
		return err
	}
	id := invocation.ID
	if invocation.Mode != "" && invocation.Mode != protocol.ModeStream {
		return fail("invocation %q mode must be \"stream\" when present", id)
	}
	receiver := invocation.Invocation
	switch receiver.Kind {
	case protocol.ReceiverContext:
		subject := fmt.Sprintf("invocation %q Context receiver", id)
		if err := requireStrings(pkgName, subject, map[string]string{"context": receiver.Context, "wire": receiver.Wire}, "context", "wire"); err != nil {
			return err
		}
		if err := requireStrictCodec(pkgName, receiver.Codec, fmt.Sprintf("invocation %q Context codec", id)); err != nil {
			return err
		}
	case protocol.ReceiverDirect:
	default:
		return fail("invocation %q receiver kind must be \"direct\" or \"context\"", id)
	}
	wires := map[string]bool{}
	parameters := map[string]protocol.InvocationParameterDescriptor{}
	lookupCount := 0
	for _, parameter := range invocation.Parameters {
		if err := requireStrings(pkgName, fmt.Sprintf("invocation %q parameter", id), map[string]string{"name": parameter.Name, "wire": parameter.Wire}, "name", "wire"); err != nil {
			return err
		}
		if wires[parameter.Wire] {
			return fail("invocation %q repeats wire field %q", id, parameter.Wire)
		}
		wires[parameter.Wire] = true
		switch parameter.Source {
		case protocol.SourceLookup:
			lookupCount++
			if parameter.Lookup == "" {
				return fail("invocation %q lookup parameter has a missing or empty lookup", id)
			}
		case protocol.SourceJSON:
			if parameter.Lookup != "" {
				return fail("invocation %q JSON parameter declares a lookup", id)
			}
		default:
			return fail("invocation %q parameter source must be \"json\" or \"lookup\"", id)
		}
		parameters[parameter.Wire] = parameter
		if err := requireStrictCodec(pkgName, parameter.Codec, fmt.Sprintf("invocation %q parameter codec", id)); err != nil {
			return err
		}
	}
	if invocation.Cancellation != nil && invocation.Cancellation.Parameter != "signal" {
		return fail("invocation %q cancellation parameter must be \"signal\"", id)
	}
	if scope := invocation.Scope; scope != nil {
		if receiver.Kind != protocol.ReceiverDirect {
			return fail("invocation %q Context receiver cannot declare a direct scope projection", id)
		}
		if err := requireStrings(pkgName, fmt.Sprintf("invocation %q scope", id), map[string]string{"context": scope.Context, "wire": scope.Wire}, "context", "wire"); err != nil {
			return err
		}
		parameter, ok := parameters[scope.Wire]
		if lookupCount != 1 || !ok || parameter.Source != protocol.SourceLookup || parameter.Lookup != scope.Context {
			return fail("invocation %q scope wire %q must select its only lookup parameter", id, scope.Wire)
		}
	}
	if receiver.Kind == protocol.ReceiverContext && wires[receiver.Wire] {
		return fail("invocation %q repeats Context wire field %q", id, receiver.Wire)
	}
	if err := requireStrictCodec(pkgName, invocation.Result, fmt.Sprintf("invocation %q result codec", id)); err != nil {
		return err
	}
	if location := invocation.SourceLocation; location != nil {
		if location.File == "" {
			return fail("invocation %q sourceLocation has a missing or empty file", id)
		}
		if location.Line < 1 {
			return fail("invocation %q sourceLocation.line must be a positive integer", id)
		}
		if location.Column < 1 {
			return fail("invocation %q sourceLocation.column must be a positive integer", id)
		}
	}
	return nil
}

func requireStrictCodec(pkgName string, codec protocol.Codec, subject string) error {
	if codec.Mode != protocol.CodecStrict {
		return fmt.Errorf("typert-loader: %s %s must use a strict codec", pkgName, subject)
	}
	if codec.TypeSymbol == "" {
		return fmt.Errorf("typert-loader: %s %s has a missing or empty typeSymbol", pkgName, subject)
	}
	if codec.Create == nil {
		return fmt.Errorf("typert-loader: %s %s has no create() factory", pkgName, subject)
	}
	return nil
}

// ContributorsError is the activation failure aggregating every typert
// contributor among the existing entries that failed (DSH AggregateError).
type ContributorsError struct {
	Errors []error
}

func (e *ContributorsError) Error() string {
	lines := make([]string, len(e.Errors))
	for i, err := range e.Errors {
		lines[i] = "  - " + err.Error()
	}
	return fmt.Sprintf("typert-loader: %d typert contributor(s) failed to register:\n%s", len(e.Errors), strings.Join(lines, "\n"))
}

// Unwrap exposes the individual failures.
func (e *ContributorsError) Unwrap() []error { return e.Errors }

type manifestResult struct {
	once     sync.Once
	manifest registry.Contribution
	err      error
}

// state is one activation's reconciliation state (DSH apply closure).
type state struct {
	ctx        cordis.Context
	typert     *registry.TypertRegistry
	loader     *loader.Loader
	configured map[string]bool

	mu          sync.Mutex
	registered  map[string]protocol.Disposer
	artifacts   map[string]string // entry name -> package name ("" = not a contributor)
	manifests   map[string]*manifestResult
	dirty       map[string]bool
	dirtyOrder  []string
	fibers      []*cordis.Fiber
	flushQueued bool
	active      bool
	flushMu     sync.Mutex
}

// Activate scans the current Loader entries, then follows entry mounts and
// unmounts for this plugin's lifetime.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var options Options
	if err := schemastery.Decode(value, &options); err != nil {
		return err
	}
	typert, err := cordis.Require(ctx, registry.Key)
	if err != nil {
		return err
	}
	l, err := cordis.Require(ctx, loader.ServiceKey)
	if err != nil {
		return err
	}
	s := &state{
		ctx: ctx, typert: typert, loader: l, configured: map[string]bool{},
		registered: map[string]protocol.Disposer{}, artifacts: map[string]string{},
		manifests: map[string]*manifestResult{}, dirty: map[string]bool{}, active: true,
	}
	for _, name := range options.Packages {
		s.configured[name] = true
	}
	if _, err := ctx.EffectLabeled("typert loader lifetime", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.active = false
			s.dirty, s.dirtyOrder = map[string]bool{}, nil
		})}
	}); err != nil {
		return err
	}

	// Subscribe before seeding so an entry arriving mid-activation lands in
	// the same dirty set.
	hook := func(fiber *cordis.Fiber) { s.observe(fiber) }
	if _, err := ctx.OnInternalPlugin(hook); err != nil {
		return err
	}
	if _, err := ctx.OnInternalStatus(func(fiber *cordis.Fiber, _ cordis.FiberState) { hook(fiber) }); err != nil {
		return err
	}

	for _, name := range options.Packages {
		s.markDirty(name)
	}
	for _, entry := range l.Entries() {
		s.markDirty(entry.Name())
	}
	var failures []error
	s.flush(func(err error) { failures = append(failures, err) })
	if len(failures) > 0 {
		return &ContributorsError{Errors: failures}
	}
	return nil
}

// observe queues fiber for reconciliation. The hook only records it: the
// Loader is consulted on the flush goroutine (DSH queueMicrotask), after the
// kernel finished this emission.
func (s *state) observe(fiber *cordis.Fiber) {
	s.mu.Lock()
	if !s.active {
		s.mu.Unlock()
		return
	}
	s.fibers = append(s.fibers, fiber)
	if s.flushQueued {
		s.mu.Unlock()
		return
	}
	s.flushQueued = true
	s.mu.Unlock()
	go func() {
		s.mu.Lock()
		s.flushQueued = false
		fibers := s.fibers
		s.fibers = nil
		active := s.active
		s.mu.Unlock()
		if !active {
			return
		}
		for _, fiber := range fibers {
			s.locate(fiber)
		}
		s.flush(func(err error) { s.ctx.Logger().Error(err.Error(), nil) })
	}()
}

// locate marks the entry owning fiber dirty. A fiber the Loader no longer
// locates (an unmounted entry) re-checks every registered entry instead.
func (s *state) locate(fiber *cordis.Fiber) {
	if id, ok := s.loader.Locate(fiber); ok {
		for _, entry := range s.loader.Entries() {
			if entry.ID() == id {
				s.markDirty(entry.Name())
			}
		}
		return
	}
	s.mu.Lock()
	names := make([]string, 0, len(s.registered))
	for name := range s.registered {
		names = append(names, name)
	}
	s.mu.Unlock()
	for _, name := range names {
		s.markDirty(name)
	}
}

func (s *state) markDirty(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dirty[name] {
		s.dirty[name] = true
		s.dirtyOrder = append(s.dirtyOrder, name)
	}
}

func (s *state) flush(onError func(error)) {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.mu.Lock()
	names := s.dirtyOrder
	s.dirty, s.dirtyOrder = map[string]bool{}, nil
	s.mu.Unlock()
	for _, name := range names {
		if err := s.processOne(name); err != nil {
			onError(err)
		}
	}
}

func (s *state) qualifies(entryName string) bool {
	if s.configured[entryName] {
		return true
	}
	for _, entry := range s.loader.Entries() {
		if entry.Name() == entryName && entry.Fiber() != nil && !entry.Disabled() {
			return true
		}
	}
	return false
}

// processOne reconciles one entry name against the live Loader entries.
func (s *state) processOne(entryName string) error {
	if !s.qualifies(entryName) {
		s.mu.Lock()
		dispose := s.registered[entryName]
		delete(s.registered, entryName)
		s.mu.Unlock()
		if dispose != nil {
			dispose()
		}
		return nil
	}
	s.mu.Lock()
	_, done := s.registered[entryName]
	s.mu.Unlock()
	if done {
		return nil
	}
	packageName, err := s.resolveArtifact(entryName)
	if err != nil || packageName == "" {
		return err
	}
	manifest, err := s.loadManifest(packageName)
	if err != nil {
		return err
	}
	s.mu.Lock()
	active := s.active
	s.mu.Unlock()
	if !active || !s.qualifies(entryName) {
		return nil
	}
	dispose, err := s.typert.Register(s.ctx, manifest)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.registered[entryName] = dispose
	s.mu.Unlock()
	return nil
}

// resolveArtifact returns the contributing package of entryName, "" when
// the entry is permanently not a typert contributor. Verdicts never expire.
func (s *state) resolveArtifact(pkgName string) (string, error) {
	s.mu.Lock()
	cached, ok := s.artifacts[pkgName]
	s.mu.Unlock()
	if ok {
		return cached, nil
	}
	unresolvable := fmt.Errorf("typert-loader: configured package %q cannot be resolved from the config tree — add it to the composition package dependencies or remove it from packages", pkgName)
	firstSlash := strings.Index(pkgName, "/")
	if firstSlash >= 0 && (pkgName[0] != '@' || strings.Contains(pkgName[firstSlash+1:], "/")) {
		if s.configured[pkgName] {
			return "", unresolvable
		}
		s.remember(pkgName, "")
		return "", nil
	}
	_, contributes := contributorOf(pkgName)
	if !contributes {
		if !s.resolvable(pkgName) {
			if s.configured[pkgName] {
				return "", unresolvable
			}
			s.remember(pkgName, "")
			return "", nil
		}
		if s.configured[pkgName] {
			return "", fmt.Errorf("typert-loader: configured package %q does not export %q", pkgName, TypertHostExport)
		}
		s.remember(pkgName, "")
		return "", nil
	}
	s.remember(pkgName, pkgName)
	return pkgName, nil
}

// resolvable stands in for resolving `<pkg>/package.json` from the config
// tree: the name has a compiled-in implementation or is a Loader entry.
func (s *state) resolvable(pkgName string) bool {
	if _, known := internal.Lookup(pkgName); known {
		return true
	}
	for _, entry := range s.loader.Entries() {
		if entry.Name() == pkgName {
			return true
		}
	}
	return false
}

func (s *state) remember(pkgName, artifact string) {
	s.mu.Lock()
	s.artifacts[pkgName] = artifact
	s.mu.Unlock()
}

// loadManifest produces and validates one package's manifest, once per
// package per activation.
func (s *state) loadManifest(pkgName string) (registry.Contribution, error) {
	s.mu.Lock()
	result := s.manifests[pkgName]
	if result == nil {
		result = &manifestResult{}
		s.manifests[pkgName] = result
	}
	s.mu.Unlock()
	result.once.Do(func() {
		factory, _ := contributorOf(pkgName)
		manifest, err := callFactory(factory)
		if err != nil {
			result.err = fmt.Errorf("typert-loader: %s exports %q but importing it failed: %w", pkgName, TypertHostExport, err)
			return
		}
		result.manifest, result.err = ValidateTypertManifest(pkgName, &manifest)
	})
	return result.manifest, result.err
}

func callFactory(factory ManifestFactory) (manifest registry.Contribution, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%v", recovered)
		}
	}()
	if factory == nil {
		return registry.Contribution{}, errors.New("no manifest factory")
	}
	return factory()
}

func jsonQuote(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
