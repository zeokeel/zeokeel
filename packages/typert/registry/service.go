// Port of DSH packages/typert/registry/src/service.ts.
//
// DSH constructs one TypertRegistry per `typert` service instance and binds
// every view to the calling `ctx`. Go has no `this.ctx` mixin: each
// registering method takes the owning Context explicitly, and the registry
// instance is per kernel root (Of) so the Gateway and in-process
// registrations agree on it whether or not the `typert` plugin is loaded
// (see PARITY.md).

package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

// ServiceName is the Cordis service name (`ctx.typert`).
const ServiceName = "typert"

// Key is the `typert` service.
var Key = cordis.NewServiceKey[*TypertRegistry](ServiceName)

// Plugin provides `typert`: the kernel root's TypertRegistry.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return ServiceName }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, Of(ctx))
	return err
}

var (
	rootsMu sync.Mutex
	roots   = map[*cordis.Registry]*TypertRegistry{}
)

// Of returns the TypertRegistry of ctx's kernel root, creating it on first
// use.
func Of(ctx cordis.Context) *TypertRegistry {
	rootsMu.Lock()
	defer rootsMu.Unlock()
	key := ctx.Registry()
	registry := roots[key]
	if registry == nil {
		registry = newRegistry(ctx)
		roots[key] = registry
	}
	return registry
}

// TypertKey composes the global key of one generated schema:
// `<package>#<name>`.
func TypertKey(packageName, name string) string { return packageName + "#" + name }

// TypertPackageKey composes the identity of one package-face model:
// `<package>#<face>`.
func TypertPackageKey(packageName string, face Face) string { return packageName + "#" + face }

// TypertEndpoint composes the endpoint key `<namespace>/<method>`.
func TypertEndpoint(descriptor *protocol.InvocationDescriptor) string {
	return descriptor.Namespace + "/" + descriptor.Method
}

type owner struct{ _ byte }

type reportFunc func(change protocol.RegistryChange, recovered any)

// effect registers body as a labelled effect of ctx; its cleanup runs on
// unload or when the returned disposer is called.
// A body error (a registration that lost a race to a concurrent duplicate)
// fails the registration.
func effect(ctx cordis.Context, label string, body func() (func(), error)) (protocol.Disposer, error) {
	var bodyErr error
	disposer, err := ctx.EffectLabeled(label, func() cordis.Effect {
		cleanup, err := body()
		if err != nil {
			bodyErr = err
			return nil
		}
		return cordis.Effect{cordis.CleanupOf(cleanup)}
	})
	if err == nil {
		err = bodyErr
	}
	if err != nil {
		if disposer != nil {
			disposer.Dispose()
		}
		return nil, err
	}
	return disposer.Dispose, nil
}

// --- change source ---

type changeSource struct {
	mu        sync.Mutex
	listeners map[*protocol.RegistryListener]struct{}
	order     []*protocol.RegistryListener
	report    reportFunc
}

func newChangeSource(report reportFunc) *changeSource {
	return &changeSource{listeners: map[*protocol.RegistryListener]struct{}{}, report: report}
}

func (c *changeSource) subscribe(ctx cordis.Context, listener protocol.RegistryListener) (protocol.Disposer, error) {
	entry := &listener
	return effect(ctx, "typert registry subscription", func() (func(), error) {
		c.mu.Lock()
		c.listeners[entry] = struct{}{}
		c.order = append(c.order, entry)
		c.mu.Unlock()
		return func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			delete(c.listeners, entry)
			for i, candidate := range c.order {
				if candidate == entry {
					c.order = append(c.order[:i:i], c.order[i+1:]...)
					break
				}
			}
		}, nil
	})
}

func (c *changeSource) emit(change protocol.RegistryChange) {
	c.mu.Lock()
	listeners := append([]*protocol.RegistryListener(nil), c.order...)
	c.mu.Unlock()
	for _, listener := range listeners {
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					c.report(change, recovered)
				}
			}()
			(*listener)(change)
		}()
	}
}

// --- descriptor store ---

type descriptorEntry struct {
	descriptor *protocol.InvocationDescriptor
	owner      *owner
}

type descriptorStore struct {
	kind    string
	mu      *sync.Mutex
	entries map[string]*descriptorEntry
	order   []string
	ids     map[string]*descriptorEntry
	history map[string]bool
	changes *changeSource
}

func newDescriptorStore(kind string, mu *sync.Mutex, report reportFunc) *descriptorStore {
	return &descriptorStore{
		kind: kind, mu: mu,
		entries: map[string]*descriptorEntry{}, ids: map[string]*descriptorEntry{},
		history: map[string]bool{}, changes: newChangeSource(report),
	}
}

// validate requires the caller to hold mu.
func (s *descriptorStore) validate(descriptors []*protocol.InvocationDescriptor) error {
	endpoints := map[string]bool{}
	ids := map[string]bool{}
	for _, descriptor := range descriptors {
		if err := validateInvocation(descriptor); err != nil {
			return err
		}
		endpoint := TypertEndpoint(descriptor)
		if endpoints[endpoint] || s.entries[endpoint] != nil {
			return fmt.Errorf("typert: %s endpoint %q is already registered", s.kind, endpoint)
		}
		if ids[descriptor.ID] || s.ids[descriptor.ID] != nil {
			return fmt.Errorf("typert: %s invocation id %q is already registered", s.kind, descriptor.ID)
		}
		endpoints[endpoint] = true
		ids[descriptor.ID] = true
	}
	return nil
}

// commit requires the caller to hold mu; it returns the changes to emit.
func (s *descriptorStore) commit(o *owner, descriptors []*protocol.InvocationDescriptor) []protocol.RegistryChange {
	changes := make([]protocol.RegistryChange, 0, len(descriptors))
	for _, descriptor := range descriptors {
		entry := &descriptorEntry{descriptor, o}
		endpoint := TypertEndpoint(descriptor)
		s.entries[endpoint] = entry
		s.order = append(s.order, endpoint)
		s.ids[descriptor.ID] = entry
		s.history[endpoint] = true
		changes = append(changes, protocol.RegistryChange{Kind: s.kind, Key: endpoint})
	}
	return changes
}

// withdraw requires the caller to hold mu; it returns the changes to emit.
func (s *descriptorStore) withdraw(o *owner, descriptors []*protocol.InvocationDescriptor) []protocol.RegistryChange {
	var changes []protocol.RegistryChange
	for _, descriptor := range descriptors {
		endpoint := TypertEndpoint(descriptor)
		entry := s.entries[endpoint]
		if entry == nil || entry.owner != o {
			continue
		}
		delete(s.entries, endpoint)
		for i, candidate := range s.order {
			if candidate == endpoint {
				s.order = append(s.order[:i:i], s.order[i+1:]...)
				break
			}
		}
		if s.ids[descriptor.ID] == entry {
			delete(s.ids, descriptor.ID)
		}
		changes = append(changes, protocol.RegistryChange{Kind: s.kind, Key: endpoint})
	}
	return changes
}

func (s *descriptorStore) emit(changes []protocol.RegistryChange) {
	for _, change := range changes {
		s.changes.emit(change)
	}
}

// Get returns the live descriptor of endpoint, or nil.
func (s *descriptorStore) Get(endpoint string) *protocol.InvocationDescriptor {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.entries[endpoint]; entry != nil {
		return entry.descriptor
	}
	return nil
}

// HasSeen reports whether endpoint was ever registered in this registry.
func (s *descriptorStore) HasSeen(endpoint string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.history[endpoint]
}

// List returns the live descriptors in registration order.
func (s *descriptorStore) List() []*protocol.InvocationDescriptor {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*protocol.InvocationDescriptor, 0, len(s.order))
	for _, endpoint := range s.order {
		out = append(out, s.entries[endpoint].descriptor)
	}
	return out
}

// Subscribe observes changes until ctx unloads or the disposer is called.
func (s *descriptorStore) Subscribe(ctx cordis.Context, listener protocol.RegistryListener) (protocol.Disposer, error) {
	return s.changes.subscribe(ctx, listener)
}

// LocalRegistry is the current-environment invocation definitions
// (TypertLocalRegistry).
type LocalRegistry struct{ *descriptorStore }

// RemoteRegistry is the consumer-selected Remote definitions
// (TypertRemoteRegistry).
type RemoteRegistry struct {
	*descriptorStore
	packages map[string]*owner
}

// Register registers one Remote contribution owned by ctx.
func (r *RemoteRegistry) Register(ctx cordis.Context, contribution protocol.RemoteContribution) (protocol.Disposer, error) {
	if err := validateSegment("Remote package name", contribution.Package); err != nil {
		return nil, err
	}
	r.mu.Lock()
	if r.packages[contribution.Package] != nil {
		r.mu.Unlock()
		return nil, fmt.Errorf("typert: Remote package %q is already registered", contribution.Package)
	}
	if err := r.validate(contribution.Descriptors); err != nil {
		r.mu.Unlock()
		return nil, err
	}
	r.mu.Unlock()
	o := &owner{}
	return effect(ctx, fmt.Sprintf("typert.remotes.register(%s)", jsonQuote(contribution.Package)), func() (func(), error) {
		r.mu.Lock()
		if r.packages[contribution.Package] != nil {
			r.mu.Unlock()
			return nil, fmt.Errorf("typert: Remote package %q is already registered", contribution.Package)
		}
		if err := r.validate(contribution.Descriptors); err != nil {
			r.mu.Unlock()
			return nil, err
		}
		r.packages[contribution.Package] = o
		changes := r.commit(o, contribution.Descriptors)
		r.mu.Unlock()
		r.emit(changes)
		return func() {
			r.mu.Lock()
			if r.packages[contribution.Package] == o {
				delete(r.packages, contribution.Package)
			}
			changes := r.withdraw(o, contribution.Descriptors)
			r.mu.Unlock()
			r.emit(changes)
		}, nil
	})
}

// --- lookups ---

type providerEntry[P any] struct {
	provider P
	owner    *owner
}

// LookupRegistry is the Host object lookup providers (TypertLookupRegistry).
type LookupRegistry struct {
	mu          sync.Mutex
	providers   map[string]*providerEntry[protocol.LookupProvider]
	order       []string
	resolvers   map[string]*providerEntry[protocol.LookupResolver]
	definitions map[string]protocol.LookupDefinition
	defOrder    []string
	changes     *changeSource
}

// Get returns the live provider of key with its configured resolver
// applied; ok false when absent.
func (l *LookupRegistry) Get(key string) (protocol.LookupProvider, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry := l.providers[key]
	if entry == nil {
		return protocol.LookupProvider{}, false
	}
	provider := entry.provider
	if resolver := l.resolvers[key]; resolver != nil {
		provider.Resolve = resolver.provider
	}
	return provider, true
}

// Definitions returns the retained wire declarations.
func (l *LookupRegistry) Definitions() []protocol.LookupDefinition {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]protocol.LookupDefinition, 0, len(l.defOrder))
	for _, key := range l.defOrder {
		out = append(out, l.definitions[key])
	}
	return out
}

// Keys returns the keys with a live provider.
func (l *LookupRegistry) Keys() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.order...)
}

// Subscribe observes lookup changes.
func (l *LookupRegistry) Subscribe(ctx cordis.Context, listener protocol.RegistryListener) (protocol.Disposer, error) {
	return l.changes.subscribe(ctx, listener)
}

// Configure overrides the resolver of key while ctx is live.
func (l *LookupRegistry) Configure(ctx cordis.Context, key string, resolver protocol.LookupResolver) (protocol.Disposer, error) {
	if err := validateSegment("lookup key", key); err != nil {
		return nil, err
	}
	l.mu.Lock()
	configured := l.resolvers[key] != nil
	l.mu.Unlock()
	if configured {
		return nil, fmt.Errorf("typert: lookup %q resolver is already configured", key)
	}
	entry := &providerEntry[protocol.LookupResolver]{resolver, &owner{}}
	return effect(ctx, fmt.Sprintf("typert.lookups.configure(%s)", jsonQuote(key)), func() (func(), error) {
		l.mu.Lock()
		if l.resolvers[key] != nil {
			l.mu.Unlock()
			return nil, fmt.Errorf("typert: lookup %q resolver is already configured", key)
		}
		l.resolvers[key] = entry
		l.mu.Unlock()
		l.changes.emit(protocol.RegistryChange{Kind: "lookup", Key: key})
		return func() {
			l.mu.Lock()
			if l.resolvers[key] != entry {
				l.mu.Unlock()
				return
			}
			delete(l.resolvers, key)
			l.mu.Unlock()
			l.changes.emit(protocol.RegistryChange{Kind: "lookup", Key: key})
		}, nil
	})
}

// Register registers the provider of key owned by ctx. Its wire declaration
// is retained for this registry's lifetime and may not change.
func (l *LookupRegistry) Register(ctx cordis.Context, key string, provider protocol.LookupProvider) (protocol.Disposer, error) {
	for _, check := range []error{
		validateSegment("lookup key", key),
		validateSegment("lookup parameter", provider.Parameter),
		validateWireName("lookup wire field", provider.Wire),
		validateNonempty("lookup Host type symbol", provider.HostTypeSymbol),
		validateNonempty("lookup wire type symbol", provider.WireTypeSymbol),
	} {
		if check != nil {
			return nil, check
		}
	}
	definition := protocol.LookupDefinition{
		Key: key, Parameter: provider.Parameter, Wire: provider.Wire,
		HostTypeSymbol: provider.HostTypeSymbol, WireTypeSymbol: provider.WireTypeSymbol,
	}
	l.mu.Lock()
	registered := l.providers[key] != nil
	known, hasKnown := l.definitions[key]
	l.mu.Unlock()
	if registered {
		return nil, fmt.Errorf("typert: lookup %q is already registered", key)
	}
	if hasKnown && known != definition {
		return nil, fmt.Errorf("typert: lookup %q changed its wire declaration during this registry lifetime", key)
	}
	entry := &providerEntry[protocol.LookupProvider]{provider, &owner{}}
	return effect(ctx, fmt.Sprintf("typert.lookups.register(%s)", jsonQuote(key)), func() (func(), error) {
		l.mu.Lock()
		if l.providers[key] != nil {
			l.mu.Unlock()
			return nil, fmt.Errorf("typert: lookup %q is already registered", key)
		}
		if known, ok := l.definitions[key]; ok && known != definition {
			l.mu.Unlock()
			return nil, fmt.Errorf("typert: lookup %q changed its wire declaration during this registry lifetime", key)
		}
		if _, ok := l.definitions[key]; !ok {
			l.defOrder = append(l.defOrder, key)
		}
		l.definitions[key] = definition
		l.providers[key] = entry
		l.order = append(l.order, key)
		l.mu.Unlock()
		l.changes.emit(protocol.RegistryChange{Kind: "lookup", Key: key})
		return func() {
			l.mu.Lock()
			if l.providers[key] != entry {
				l.mu.Unlock()
				return
			}
			delete(l.providers, key)
			l.order = removeString(l.order, key)
			l.mu.Unlock()
			l.changes.emit(protocol.RegistryChange{Kind: "lookup", Key: key})
		}, nil
	})
}

// --- contexts ---

// ClientContextAdapter is the Client side of one scoped Context
// (TypertClientContextAdapter); its shape belongs to the Client runtime.
type ClientContextAdapter = any

// ContextRegistry is the Host and Client Context adapters
// (TypertContextRegistry).
type ContextRegistry struct {
	mu            sync.Mutex
	hosts         map[string]*providerEntry[protocol.HostContextAdapter]
	hostResolvers map[string]*providerEntry[protocol.HostContextResolver]
	clients       map[string]*providerEntry[ClientContextAdapter]
	changes       *changeSource
}

// GetHost returns the live Host adapter of key with its configured resolver
// applied.
func (c *ContextRegistry) GetHost(key string) (protocol.HostContextAdapter, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.hosts[key]
	if entry == nil {
		return protocol.HostContextAdapter{}, false
	}
	adapter := entry.provider
	if resolver := c.hostResolvers[key]; resolver != nil {
		adapter.Resolve = resolver.provider
	}
	return adapter, true
}

// GetClient returns the live Client adapter of key.
func (c *ContextRegistry) GetClient(key string) (ClientContextAdapter, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry := c.clients[key]; entry != nil {
		return entry.provider, true
	}
	return nil, false
}

// Subscribe observes Context changes.
func (c *ContextRegistry) Subscribe(ctx cordis.Context, listener protocol.RegistryListener) (protocol.Disposer, error) {
	return c.changes.subscribe(ctx, listener)
}

// ConfigureHost overrides the Host resolver of key while ctx is live.
func (c *ContextRegistry) ConfigureHost(ctx cordis.Context, key string, resolver protocol.HostContextResolver) (protocol.Disposer, error) {
	if err := validateSegment("Context key", key); err != nil {
		return nil, err
	}
	c.mu.Lock()
	configured := c.hostResolvers[key] != nil
	c.mu.Unlock()
	if configured {
		return nil, fmt.Errorf("typert: host-context %q resolver is already configured", key)
	}
	entry := &providerEntry[protocol.HostContextResolver]{resolver, &owner{}}
	return effect(ctx, fmt.Sprintf("typert.contexts.configureHost(%s)", jsonQuote(key)), func() (func(), error) {
		c.mu.Lock()
		if c.hostResolvers[key] != nil {
			c.mu.Unlock()
			return nil, fmt.Errorf("typert: host-context %q resolver is already configured", key)
		}
		c.hostResolvers[key] = entry
		c.mu.Unlock()
		c.changes.emit(protocol.RegistryChange{Kind: "host-context", Key: key})
		return func() {
			c.mu.Lock()
			if c.hostResolvers[key] != entry {
				c.mu.Unlock()
				return
			}
			delete(c.hostResolvers, key)
			c.mu.Unlock()
			c.changes.emit(protocol.RegistryChange{Kind: "host-context", Key: key})
		}, nil
	})
}

// RegisterHost registers the Host adapter of key owned by ctx.
func (c *ContextRegistry) RegisterHost(ctx cordis.Context, key string, adapter protocol.HostContextAdapter) (protocol.Disposer, error) {
	for _, check := range []error{
		validateSegment("Context key", key),
		validateWireName("Context wire field", adapter.Wire),
		validateNonempty("Context wire type symbol", adapter.WireTypeSymbol),
	} {
		if check != nil {
			return nil, check
		}
	}
	return registerProvider(ctx, c, c.hosts, "host-context", key, adapter)
}

// RegisterClient registers the Client adapter of key owned by ctx.
func (c *ContextRegistry) RegisterClient(ctx cordis.Context, key string, adapter ClientContextAdapter) (protocol.Disposer, error) {
	if err := validateSegment("Context key", key); err != nil {
		return nil, err
	}
	return registerProvider(ctx, c, c.clients, "client-context", key, adapter)
}

func registerProvider[P any](ctx cordis.Context, c *ContextRegistry, table map[string]*providerEntry[P], kind, key string, provider P) (protocol.Disposer, error) {
	c.mu.Lock()
	exists := table[key] != nil
	c.mu.Unlock()
	if exists {
		return nil, fmt.Errorf("typert: %s provider %q is already registered", kind, key)
	}
	entry := &providerEntry[P]{provider, &owner{}}
	return effect(ctx, fmt.Sprintf("typert.contexts.register(%s)", jsonQuote(key)), func() (func(), error) {
		c.mu.Lock()
		if table[key] != nil {
			c.mu.Unlock()
			return nil, fmt.Errorf("typert: %s provider %q is already registered", kind, key)
		}
		table[key] = entry
		c.mu.Unlock()
		c.changes.emit(protocol.RegistryChange{Kind: kind, Key: key})
		return func() {
			c.mu.Lock()
			if table[key] != entry {
				c.mu.Unlock()
				return
			}
			delete(table, key)
			c.mu.Unlock()
			c.changes.emit(protocol.RegistryChange{Kind: kind, Key: key})
		}, nil
	})
}

// --- resources ---

// ResourceRegistry is the default identity extraction of resource kinds
// (TypertResourceRegistry).
type ResourceRegistry struct {
	mu           sync.Mutex
	declarations map[string]*providerEntry[protocol.ResourceDeclaration]
	order        []string
	changes      *changeSource
}

// Get returns the declaration of kind.
func (r *ResourceRegistry) Get(kind string) (protocol.ResourceDeclaration, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry := r.declarations[kind]; entry != nil {
		return entry.provider, true
	}
	return protocol.ResourceDeclaration{}, false
}

// Entries returns the declarations in registration order.
func (r *ResourceRegistry) Entries() []protocol.ResourceEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]protocol.ResourceEntry, 0, len(r.order))
	for _, kind := range r.order {
		declaration := r.declarations[kind].provider
		out = append(out, protocol.ResourceEntry{Kind: kind, Field: declaration.Field, Resolve: declaration.Resolve})
	}
	return out
}

// Subscribe observes resource changes.
func (r *ResourceRegistry) Subscribe(ctx cordis.Context, listener protocol.RegistryListener) (protocol.Disposer, error) {
	return r.changes.subscribe(ctx, listener)
}

// Register registers the declaration of kind owned by ctx; Resolve wins
// over Field.
func (r *ResourceRegistry) Register(ctx cordis.Context, kind string, declaration protocol.ResourceDeclaration) (protocol.Disposer, error) {
	if err := validateSegment("resource kind", kind); err != nil {
		return nil, err
	}
	if kind == protocol.GlobalResourceKind {
		return nil, fmt.Errorf("typert: resource kind %q is reserved for the built-in global resource", protocol.GlobalResourceKind)
	}
	r.mu.Lock()
	exists := r.declarations[kind] != nil
	r.mu.Unlock()
	if exists {
		return nil, fmt.Errorf("typert: resource kind %q is already registered", kind)
	}
	var provider protocol.ResourceDeclaration
	switch {
	case declaration.Resolve != nil:
		provider = protocol.ResourceDeclaration{Resolve: declaration.Resolve}
	case declaration.Field != "":
		if err := validateWireName("resource field", declaration.Field); err != nil {
			return nil, err
		}
		provider = protocol.ResourceDeclaration{Field: declaration.Field}
	default:
		return nil, fmt.Errorf("typert: resource kind %q declares neither a field nor a resolve function", kind)
	}
	entry := &providerEntry[protocol.ResourceDeclaration]{provider, &owner{}}
	return effect(ctx, fmt.Sprintf("typert.resources.register(%s)", jsonQuote(kind)), func() (func(), error) {
		r.mu.Lock()
		if r.declarations[kind] != nil {
			r.mu.Unlock()
			return nil, fmt.Errorf("typert: resource kind %q is already registered", kind)
		}
		r.declarations[kind] = entry
		r.order = append(r.order, kind)
		r.mu.Unlock()
		r.changes.emit(protocol.RegistryChange{Kind: "resource", Key: kind})
		return func() {
			r.mu.Lock()
			if r.declarations[kind] != entry {
				r.mu.Unlock()
				return
			}
			delete(r.declarations, kind)
			r.order = removeString(r.order, kind)
			r.mu.Unlock()
			r.changes.emit(protocol.RegistryChange{Kind: "resource", Key: kind})
		}, nil
	})
}

// --- registry ---

type schemaFactoryRecord struct {
	SchemaFactory
	pkg   string
	face  Face
	key   string
	once  sync.Once
	value protocol.Schema
}

// TypertRegistry is the registry of generated schemas, package reflection,
// invocations and Remote dependency providers.
type TypertRegistry struct {
	mu          sync.Mutex
	schemas     map[string]*schemaFactoryRecord
	schemaOrder []string
	packages    map[string]*PackageRecord
	pkgOrder    []string

	local     *LocalRegistry
	remotes   *RemoteRegistry
	lookups   *LookupRegistry
	contexts  *ContextRegistry
	resources *ResourceRegistry
}

func newRegistry(ctx cordis.Context) *TypertRegistry {
	logger := ctx.Logger()
	report := func(change protocol.RegistryChange, recovered any) {
		if logger == nil {
			return
		}
		logger.Warn(fmt.Sprintf("typert: %s observer for %q failed", change.Kind, change.Key), nil)
		logger.Warn(fmt.Sprint(recovered), nil)
	}
	r := &TypertRegistry{schemas: map[string]*schemaFactoryRecord{}, packages: map[string]*PackageRecord{}}
	r.local = &LocalRegistry{newDescriptorStore("local", &r.mu, report)}
	remoteMu := &sync.Mutex{}
	r.remotes = &RemoteRegistry{newDescriptorStore("remote", remoteMu, report), map[string]*owner{}}
	r.lookups = &LookupRegistry{
		providers:   map[string]*providerEntry[protocol.LookupProvider]{},
		resolvers:   map[string]*providerEntry[protocol.LookupResolver]{},
		definitions: map[string]protocol.LookupDefinition{},
		changes:     newChangeSource(report),
	}
	r.contexts = &ContextRegistry{
		hosts:         map[string]*providerEntry[protocol.HostContextAdapter]{},
		hostResolvers: map[string]*providerEntry[protocol.HostContextResolver]{},
		clients:       map[string]*providerEntry[ClientContextAdapter]{},
		changes:       newChangeSource(report),
	}
	r.resources = &ResourceRegistry{
		declarations: map[string]*providerEntry[protocol.ResourceDeclaration]{},
		changes:      newChangeSource(report),
	}
	return r
}

// Local is the current-environment invocation definitions.
func (r *TypertRegistry) Local() *LocalRegistry { return r.local }

// Remotes is the consumer-selected Remote definitions.
func (r *TypertRegistry) Remotes() *RemoteRegistry { return r.remotes }

// Lookups is the Host object lookup providers.
func (r *TypertRegistry) Lookups() *LookupRegistry { return r.lookups }

// Contexts is the Host and Client Context adapters.
func (r *TypertRegistry) Contexts() *ContextRegistry { return r.contexts }

// Resources is the default wire fields of resource kinds.
func (r *TypertRegistry) Resources() *ResourceRegistry { return r.resources }

// Register registers one generated contribution atomically for ctx's fiber.
// Duplicate package-face identities, schemas, invocation ids or endpoints
// reject the whole batch.
func (r *TypertRegistry) Register(ctx cordis.Context, contribution Contribution) (protocol.Disposer, error) {
	r.mu.Lock()
	packageRecord, err := r.validatePackage(contribution)
	var schemaRecords []*schemaFactoryRecord
	if err == nil {
		schemaRecords, err = r.validateSchemas(contribution)
	}
	if err == nil {
		err = r.local.validate(contribution.Invocations)
	}
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	o := &owner{}
	invocations := contribution.Invocations
	return effect(ctx, "typert.register()", func() (func(), error) {
		r.mu.Lock()
		if err := r.recheck(packageRecord, schemaRecords, invocations); err != nil {
			r.mu.Unlock()
			return nil, err
		}
		r.packages[packageRecord.Key] = packageRecord
		r.pkgOrder = append(r.pkgOrder, packageRecord.Key)
		for _, record := range schemaRecords {
			r.schemas[record.key] = record
			r.schemaOrder = append(r.schemaOrder, record.key)
		}
		changes := r.local.commit(o, invocations)
		r.mu.Unlock()
		r.local.emit(changes)
		return func() {
			r.mu.Lock()
			if r.packages[packageRecord.Key] == packageRecord {
				delete(r.packages, packageRecord.Key)
				r.pkgOrder = removeString(r.pkgOrder, packageRecord.Key)
			}
			for _, record := range schemaRecords {
				if r.schemas[record.key] == record {
					delete(r.schemas, record.key)
					r.schemaOrder = removeString(r.schemaOrder, record.key)
				}
			}
			changes := r.local.withdraw(o, invocations)
			r.mu.Unlock()
			r.local.emit(changes)
		}, nil
	})
}

// RegisterLocal is Go-only: it registers local invocation descriptors owned
// by ctx without a package contribution (hand-written Go Remote methods have
// no generated package reflection). The validation, messages and change
// notifications are those of Register.
func (r *TypertRegistry) RegisterLocal(ctx cordis.Context, descriptors ...*protocol.InvocationDescriptor) (protocol.Disposer, error) {
	r.mu.Lock()
	err := r.local.validate(descriptors)
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	o := &owner{}
	return effect(ctx, "typert.register()", func() (func(), error) {
		r.mu.Lock()
		if err := r.local.validate(descriptors); err != nil {
			r.mu.Unlock()
			return nil, err
		}
		changes := r.local.commit(o, descriptors)
		r.mu.Unlock()
		r.local.emit(changes)
		return func() {
			r.mu.Lock()
			changes := r.local.withdraw(o, descriptors)
			r.mu.Unlock()
			r.local.emit(changes)
		}, nil
	})
}

// Get looks up one schema by `<package>#<name>`; ok false when absent.
func (r *TypertRegistry) Get(key string) (SchemaRecord, bool) {
	r.mu.Lock()
	record := r.schemas[key]
	r.mu.Unlock()
	if record == nil {
		return SchemaRecord{}, false
	}
	return materializeSchema(record), true
}

// Resolve resolves one required schema.
func (r *TypertRegistry) Resolve(key string) (SchemaRecord, error) {
	if record, ok := r.Get(key); ok {
		return record, nil
	}
	hash := strings.Index(key, "#")
	if hash <= 0 || hash == len(key)-1 {
		return SchemaRecord{}, fmt.Errorf("typert: invalid schema key %q — expected \"<package>#<name>\"", key)
	}
	packageName := key[:hash]
	r.mu.Lock()
	registered := false
	for _, candidate := range r.packages {
		if candidate.Package == packageName {
			registered = true
			break
		}
	}
	r.mu.Unlock()
	if registered {
		return SchemaRecord{}, fmt.Errorf("typert: cannot resolve %q — package %q is registered but contributes no schema named %q", key, packageName, key[hash+1:])
	}
	return SchemaRecord{}, fmt.Errorf("typert: cannot resolve %q — package %q has no registered contribution", key, packageName)
}

// List enumerates live schemas in registration order.
func (r *TypertRegistry) List(filter Filter) []SchemaRecord {
	r.mu.Lock()
	records := make([]*schemaFactoryRecord, 0, len(r.schemaOrder))
	for _, key := range r.schemaOrder {
		records = append(records, r.schemas[key])
	}
	r.mu.Unlock()
	out := []SchemaRecord{}
	for _, record := range records {
		if matches(record.pkg, record.face, filter) {
			out = append(out, materializeSchema(record))
		}
	}
	return out
}

// GetPackage looks up the reflection of one package face; face "" means
// host.
func (r *TypertRegistry) GetPackage(packageName string, face Face) (PackageRecord, bool) {
	if face == "" {
		face = FaceHost
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if record := r.packages[TypertPackageKey(packageName, face)]; record != nil {
		return *record, true
	}
	return PackageRecord{}, false
}

// ListPackages enumerates package reflection in registration order.
func (r *TypertRegistry) ListPackages(filter Filter) []PackageRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []PackageRecord{}
	for _, key := range r.pkgOrder {
		record := r.packages[key]
		if matches(record.Package, record.Face, filter) {
			out = append(out, *record)
		}
	}
	return out
}

// ErrNoJSONSchema is returned by ToJSONSchema for a schema without a JSON
// Schema projection.
var ErrNoJSONSchema = errors.New("typert: schema has no JSON Schema projection")

// ToJSONSchema projects a live schema to JSON Schema without caching.
func (r *TypertRegistry) ToJSONSchema(key string) (map[string]any, error) {
	record, err := r.Resolve(key)
	if err != nil {
		return nil, err
	}
	projector, ok := record.Schema.(JSONSchemaProjector)
	if !ok {
		return nil, ErrNoJSONSchema
	}
	return projector.JSONSchema()
}

// recheck repeats the duplicate checks under mu when the registration
// effect runs; the caller holds mu.
func (r *TypertRegistry) recheck(record *PackageRecord, schemas []*schemaFactoryRecord, invocations []*protocol.InvocationDescriptor) error {
	if r.packages[record.Key] != nil {
		return fmt.Errorf("typert: package face %q is already registered", record.Key)
	}
	for _, schema := range schemas {
		if r.schemas[schema.key] != nil {
			return fmt.Errorf("typert: schema %q is already registered", schema.key)
		}
	}
	return r.local.validate(invocations)
}

func (r *TypertRegistry) validatePackage(contribution Contribution) (*PackageRecord, error) {
	if err := validateSegment("package name", contribution.Package); err != nil {
		return nil, err
	}
	if contribution.Face != FaceHost && contribution.Face != FaceClient {
		return nil, fmt.Errorf("typert: invalid face %s — expected \"host\" or \"client\"", jsonQuote(contribution.Face))
	}
	key := TypertPackageKey(contribution.Package, contribution.Face)
	if r.packages[key] != nil {
		return nil, fmt.Errorf("typert: package face %q is already registered", key)
	}
	return &PackageRecord{Package: contribution.Package, Face: contribution.Face, Key: key, Model: contribution.Model}, nil
}

func (r *TypertRegistry) validateSchemas(contribution Contribution) ([]*schemaFactoryRecord, error) {
	var records []*schemaFactoryRecord
	batch := map[string]bool{}
	for _, schema := range contribution.Schemas {
		if err := validateSegment("schema name", schema.Name); err != nil {
			return nil, err
		}
		if schema.Create == nil {
			return nil, fmt.Errorf("typert: schema %q has no create() factory", schema.Name)
		}
		key := TypertKey(contribution.Package, schema.Name)
		if batch[key] || r.schemas[key] != nil {
			return nil, fmt.Errorf("typert: schema %q is already registered", key)
		}
		batch[key] = true
		records = append(records, &schemaFactoryRecord{SchemaFactory: schema, pkg: contribution.Package, face: contribution.Face, key: key})
	}
	return records, nil
}

func materializeSchema(record *schemaFactoryRecord) SchemaRecord {
	record.once.Do(func() { record.value = record.Create() })
	return SchemaRecord{Name: record.Name, Schema: record.value, Package: record.pkg, Face: record.face, Key: record.key}
}

func matches(pkg string, face Face, filter Filter) bool {
	return (filter.Package == "" || pkg == filter.Package) && (filter.Face == "" || face == filter.Face)
}

func validateInvocation(descriptor *protocol.InvocationDescriptor) error {
	if descriptor == nil {
		return errors.New("typert: invalid invocation — must be nonempty")
	}
	id := descriptor.ID
	checks := []error{
		validateNonempty("invocation id", id),
		validateSegment("invocation service key", descriptor.Service),
		validateWireName("invocation namespace", descriptor.Namespace),
		validateWireName("invocation method", descriptor.Method),
	}
	if descriptor.Implementation != "" {
		checks = append(checks, validateWireName("invocation implementation method", descriptor.Implementation))
	}
	checks = append(checks, validateCodec(descriptor.Result, id+" result"))
	for _, check := range checks {
		if check != nil {
			return check
		}
	}
	wires := map[string]bool{}
	for _, parameter := range descriptor.Parameters {
		if err := validateWireName("parameter name", parameter.Name); err != nil {
			return err
		}
		if err := validateWireName("parameter wire field", parameter.Wire); err != nil {
			return err
		}
		if wires[parameter.Wire] {
			return fmt.Errorf("typert: invocation %q repeats wire field %q", id, parameter.Wire)
		}
		wires[parameter.Wire] = true
		if parameter.Source == protocol.SourceLookup {
			if parameter.AcceptsUndefined {
				return fmt.Errorf("typert: invocation %q lookup parameter %q cannot accept undefined", id, parameter.Name)
			}
			if parameter.Lookup == "" {
				return fmt.Errorf("typert: invocation %q lookup parameter %q has no lookup key", id, parameter.Name)
			}
			if err := validateSegment("lookup key", parameter.Lookup); err != nil {
				return err
			}
		} else if parameter.Lookup != "" {
			return fmt.Errorf("typert: invocation %q JSON parameter %q declares a lookup key", id, parameter.Name)
		}
		if err := validateCodec(parameter.Codec, id+" parameter "+parameter.Name); err != nil {
			return err
		}
	}
	if descriptor.Cancellation != nil && descriptor.Cancellation.Parameter != "signal" {
		return fmt.Errorf("typert: invocation %q cancellation parameter must be \"signal\"", id)
	}
	if descriptor.Mode != "" && descriptor.Mode != protocol.ModeStream {
		return fmt.Errorf("typert: invocation %q mode must be \"stream\"", id)
	}
	if descriptor.Uplink != nil {
		if err := validateCodec(descriptor.Uplink.Codec, id+" uplink"); err != nil {
			return err
		}
	}
	if scope := descriptor.Scope; scope != nil {
		if descriptor.Invocation.Kind != protocol.ReceiverDirect {
			return fmt.Errorf("typert: invocation %q Context receiver cannot declare a direct scope projection", id)
		}
		if err := validateSegment("scope Context key", scope.Context); err != nil {
			return err
		}
		if err := validateWireName("scope wire field", scope.Wire); err != nil {
			return err
		}
		var lookups []protocol.InvocationParameterDescriptor
		for _, candidate := range descriptor.Parameters {
			if candidate.Source == protocol.SourceLookup {
				lookups = append(lookups, candidate)
			}
		}
		if len(lookups) != 1 || lookups[0].Wire != scope.Wire || lookups[0].Lookup != scope.Context {
			return fmt.Errorf("typert: invocation %q scope wire %q must select its only lookup parameter", id, scope.Wire)
		}
	}
	if descriptor.Invocation.Kind == protocol.ReceiverContext {
		if err := validateSegment("Context key", descriptor.Invocation.Context); err != nil {
			return err
		}
		if err := validateWireName("Context wire field", descriptor.Invocation.Wire); err != nil {
			return err
		}
		if wires[descriptor.Invocation.Wire] {
			return fmt.Errorf("typert: invocation %q repeats wire field %q", id, descriptor.Invocation.Wire)
		}
		if err := validateCodec(descriptor.Invocation.Codec, id+" Context"); err != nil {
			return err
		}
	}
	return nil
}

func validateCodec(codec protocol.Codec, subject string) error {
	if codec.Mode == protocol.CodecSrcJSON {
		return nil
	}
	if err := validateNonempty(subject+" type symbol", codec.TypeSymbol); err != nil {
		return err
	}
	if codec.Create == nil {
		return fmt.Errorf("typert: %s strict codec has no create() factory", subject)
	}
	return nil
}

var wireNamePattern = regexp.MustCompile(`^[A-Za-z0-9_$.-]+$`)

func validateWireName(subject, value string) error {
	if value == "." || value == ".." || !wireNamePattern.MatchString(value) {
		return fmt.Errorf("typert: invalid %s %q — must contain only RPC endpoint segment characters", subject, value)
	}
	return nil
}

func validateSegment(subject, value string) error {
	if value == "" || strings.Contains(value, "#") {
		return fmt.Errorf("typert: invalid %s %q — must be nonempty and must not contain \"#\"", subject, value)
	}
	return nil
}

func validateNonempty(subject, value string) error {
	if value == "" {
		return fmt.Errorf("typert: invalid %s — must be nonempty", subject)
	}
	return nil
}

func jsonQuote(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func removeString(list []string, value string) []string {
	for i, candidate := range list {
		if candidate == value {
			return append(list[:i:i], list[i+1:]...)
		}
	}
	return list
}
