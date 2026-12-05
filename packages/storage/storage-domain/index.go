// Port of DSH packages/storage/storage-domain/src/index.ts.
//
// Domain data form (`ctx.storage.domain`): schema-validated, change-emitting
// KV domains over storage backends. Plugin Config is Schemastery; record
// schemas inside domain specs are Go Schema values (DSH: zod).

package storagedomain

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "storage-domain"

// FormName is the hub form key (`ctx.storage.domain`).
const FormName = "domain"

// ServiceName is the Cordis service name of the facility.
const ServiceName = "storageDomain"

// Key is the `storageDomain` service.
var Key = cordis.NewServiceKey[*DomainFacility](ServiceName)

// Config decides which backend serves which domain: Backend is the default
// route and Routes overrides it per domain name. A route naming an
// unregistered backend fails loud at Open with `backend-not-found`.
type Config struct {
	// Backend is the default backend name. Required.
	Backend string `json:"backend"`
	// Routes are per-domain overrides: domain name → backend name.
	Routes map[string]string `json:"routes"`
}

// ConfigSchema is the DSH Schemastery schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("backend", schemastery.String().Required()),
	schemastery.Field("routes", schemastery.Dict(schemastery.String()).Default(map[string]any{})),
)

// Of returns the mounted domain facility of a hub (DSH `ctx.storage.domain`).
func Of(hub *storage.Storage) (*DomainFacility, error) {
	form, err := hub.Form(FormName)
	if err != nil {
		return nil, err
	}
	return form.(*DomainFacility), nil
}

// DomainFacility opens declared domains over routed backends; one facility
// owns the open-domain table and enforces single-open per domain name.
type DomainFacility struct {
	ctx    cordis.Context
	config Config

	mu       sync.Mutex
	domains  map[string]*Domain
	reserved map[string]bool
}

// NewDomainFacility builds a facility; open-domain effects and change events
// attach to ctx.
func NewDomainFacility(ctx cordis.Context, config Config) *DomainFacility {
	return &DomainFacility{ctx: ctx, config: config, domains: map[string]*Domain{}, reserved: map[string]bool{}}
}

// Open opens one declared domain. Steps, each failing the whole call: reject
// a name that is already open (`already-open`); resolve the backend route
// (`backend-not-found`); require its kv facet (`facet-unsupported`); open
// the unit projected from the spec (backend errors pass through); load and
// validate every stored record (`invalid-record`, unless the spec declares
// `backup-and-skip` and the unit can move documents aside); construct the
// domain. The caller owns the returned handle and closes it.
func (f *DomainFacility) Open(spec DomainSpec) (domain *Domain, err error) {
	f.mu.Lock()
	if f.reserved[spec.Name] {
		f.mu.Unlock()
		return nil, &DomainError{Code: CodeAlreadyOpen, Message: fmt.Sprintf("domain '%s' is already open", spec.Name)}
	}
	f.reserved[spec.Name] = true
	f.mu.Unlock()
	defer func() {
		if err != nil {
			// Any failure means the domain never registered.
			f.mu.Lock()
			delete(f.reserved, spec.Name)
			f.mu.Unlock()
		}
	}()
	backendName := f.config.Backend
	if route, ok := f.config.Routes[spec.Name]; ok {
		backendName = route
	}
	hub, err := f.ctx.Require(storage.Key)
	if err != nil {
		return nil, err
	}
	backend, err := hub.Backend.Get(backendName)
	if err != nil {
		return nil, err
	}
	kv := backend.KV()
	if kv == nil {
		return nil, &DomainError{Code: CodeFacetUnsupported, Message: fmt.Sprintf("backend '%s' routed for domain '%s' has no kv facet", backendName, spec.Name)}
	}
	unit, err := kv.Open(DescriptorOf(spec))
	if err != nil {
		return nil, err
	}
	domain, err = f.load(spec, unit)
	if err != nil {
		_ = unit.Close()
		return nil, err
	}
	return domain, nil
}

func (f *DomainFacility) load(spec DomainSpec, unit storage.KvUnit) (*Domain, error) {
	snapshot, err := unit.LoadAll()
	if err != nil {
		return nil, err
	}
	tables := map[string][]TableEntry{}
	for _, tableSpec := range spec.Tables {
		records := []TableEntry{}
		for _, entry := range snapshot.Tables[tableSpec.Name] {
			parsed, err := parseRecord(spec.Name, tableSpec.Name, entry.Key, tableSpec.ValueSchema, entry.Value)
			if err != nil {
				backuper, canBackup := unit.(storage.RecordBackuper)
				if spec.InvalidRecords != InvalidRecordsBackupAndSkip || !canBackup {
					return nil, err
				}
				moved, backupErr := backuper.BackupRecord(tableSpec.Name, entry.Key)
				if backupErr != nil {
					return nil, backupErr
				}
				f.ctx.Logger().Error(fmt.Sprintf("domain '%s': stored record '%s' in table '%s' failed schema validation; "+
					"moved to '%s' and treated as absent. Cause: %v", spec.Name, entry.Key, tableSpec.Name, moved, err.(*DomainError).Cause), nil)
				continue
			}
			records = append(records, TableEntry{entry.Key, parsed})
		}
		tables[tableSpec.Name] = records
	}
	// A nil stored global means "never written": serve Initial without
	// materializing it — the first Set writes.
	var globalValue any
	if spec.Global != nil {
		if snapshot.Global == nil {
			globalValue = spec.Global.Initial
		} else if globalValue, err = parseRecord(spec.Name, "", "", spec.Global.Schema, snapshot.Global); err != nil {
			return nil, err
		}
	}
	var domain *Domain
	domain = newDomain(f.ctx, spec, unit, tables, globalValue, func() {
		f.mu.Lock()
		if f.domains[spec.Name] == domain {
			delete(f.domains, spec.Name)
		}
		delete(f.reserved, spec.Name)
		f.mu.Unlock()
	})
	f.mu.Lock()
	f.domains[spec.Name] = domain
	f.mu.Unlock()
	return domain, nil
}

// Get looks up an open domain by name (diagnostic surface); nil when not
// open.
func (f *DomainFacility) Get(name string) *Domain {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.domains[name]
}

// CloseAll closes every domain still open on this facility.
func (f *DomainFacility) CloseAll() error {
	f.mu.Lock()
	domains := make([]*Domain, 0, len(f.domains))
	for _, domain := range f.domains {
		domains = append(domains, domain)
	}
	f.mu.Unlock()
	var wg sync.WaitGroup
	for _, domain := range domains {
		wg.Add(1)
		go func() { defer wg.Done(); _ = domain.Close() }()
	}
	wg.Wait()
	return nil
}

// parseRecord runs one schema parse, translating failure to
// `invalid-record` with its location.
func parseRecord(domain, table, key string, schema Schema, raw json.RawMessage) (any, error) {
	if raw == nil {
		raw = json.RawMessage("null")
	}
	parsed, err := schema.Parse(raw)
	if err == nil {
		return parsed, nil
	}
	slot := "global"
	if table != "" {
		slot = fmt.Sprintf("record '%s' in table '%s'", key, table)
	}
	return nil, &DomainError{
		Code:    CodeInvalidRecord,
		Message: fmt.Sprintf("domain '%s': stored %s does not match its schema", domain, slot),
		Detail:  &InvalidRecordDetail{Table: table, Key: key},
		Cause:   err,
	}
}

// Plugin mounts the domain data form on the storage hub.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject: the storage hub must be present before the form can mount.
func (Plugin) Inject() []string { return []string{storage.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// BackendServices are the lifecycle services the form waits for.
func BackendServices(config Config) []string {
	names := []string{config.Backend}
	routes := make([]string, 0, len(config.Routes))
	for _, backend := range config.Routes {
		routes = append(routes, backend)
	}
	sort.Strings(routes)
	for _, backend := range routes {
		if !slices.Contains(names, backend) {
			names = append(names, backend)
		}
	}
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = storage.StorageBackendServiceKey(name)
	}
	return out
}

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	_, err = ctx.Inject(BackendServices(config), func(domainCtx cordis.Context) error {
		hub, err := domainCtx.Require(storage.Key)
		if err != nil {
			return err
		}
		facility := NewDomainFacility(domainCtx, config)
		var mountErr error
		if _, err := domainCtx.Effect(func() cordis.Effect {
			unmount, err := hub.Mount(FormName, facility)
			if err != nil {
				mountErr = err
				return nil
			}
			return cordis.Effect{func() {
				// Close leftovers before unmounting: draining writes still
				// emit domain/changed.
				_ = facility.CloseAll()
				unmount()
			}}
		}); err != nil {
			return err
		}
		if mountErr != nil {
			return mountErr
		}
		_, err = domainCtx.Provide(Key, facility)
		return err
	})
	return err
}
