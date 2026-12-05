// Port of DSH packages/client/modules/src/config-sync.ts.
//
// Host-side publication of browser-synced plugin configuration: each graph
// row carries the projected volatile values of its Loader entry's plugin, and
// a change of those values republishes the graph.
//
// Go deviation (PARITY.md): the ported Loader has no volatile config
// (`loader/volatile-update`) and fibers expose no Schemastery runtime schema,
// so the per-entry schema and effective Config come from a SyncedConfigSource
// seam. With no source (the default) no row carries values, which is what DSH
// publishes for plugins without top-level volatile fields. Republish is the
// hook a future `loader/volatile-update` listener calls.

package modules

import (
	"reflect"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// SyncedConfig is one live plugin's Config facts for projection.
type SyncedConfig struct {
	// Schema is the plugin's Host Config schema (nil: no synced fields).
	Schema *schemastery.Schema
	// Effective is the fiber's effective Config (nil before activation).
	Effective any
	// Resolve resolves a raw config with the instance's own schema; used for
	// the pre-activation effective Config and the empty-config defaults.
	Resolve func(raw any) (any, error)
	// Raw is the fiber's raw config.
	Raw any
}

// SyncedConfigSource looks up the live root plugin of a Loader entry name.
type SyncedConfigSource func(loaderName string) (SyncedConfig, bool)

// SyncedConfigPublisher holds the synced values per graph row, owned by the
// client module registry.
type SyncedConfigPublisher struct {
	logger  *cordis.Logger
	source  SyncedConfigSource
	changed func()

	mu sync.Mutex
	// values are the last published values per row; nil for a plugin without top-level volatile fields.
	values map[string]SyncedConfigValues
	// defaults are the values the row's schema resolves from an empty Config, served to every non-owner Peer.
	defaults map[string]SyncedConfigValues
	// rows maps each row of the last composed graph to its Loader entry name.
	rows map[string]string
}

// NewSyncedConfigPublisher creates the publisher; changed recomposes and
// republishes the graph after a row's values change.
func NewSyncedConfigPublisher(logger *cordis.Logger, source SyncedConfigSource, changed func()) *SyncedConfigPublisher {
	return &SyncedConfigPublisher{
		logger: logger, source: source, changed: changed,
		values: map[string]SyncedConfigValues{}, defaults: map[string]SyncedConfigValues{}, rows: map[string]string{},
	}
}

// Apply attaches current synced values to composed rows, and drops the values
// of rows that left the graph. records maps row id → Loader entry name.
func (p *SyncedConfigPublisher) Apply(entries []WebBootEntry, records map[string]string) []WebBootEntry {
	p.mu.Lock()
	p.rows = map[string]string{}
	for id, loaderName := range records {
		p.rows[id] = loaderName
	}
	for id := range p.values {
		if _, ok := p.rows[id]; !ok {
			delete(p.values, id)
		}
	}
	for id := range p.defaults {
		if _, ok := p.rows[id]; !ok {
			delete(p.defaults, id)
		}
	}
	rows := make(map[string]string, len(p.rows))
	for id, name := range p.rows {
		rows[id] = name
	}
	p.mu.Unlock()
	for id, loaderName := range rows {
		p.refresh(id, loaderName)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]WebBootEntry, len(entries))
	for i, row := range entries {
		row.Config = p.values[row.ID]
		out[i] = row
	}
	return out
}

// GraphFor is the graph one Peer receives. The owner receives the configured
// values; every other Peer receives each row's schema defaults instead.
func (p *SyncedConfigPublisher) GraphFor(graph WebBootGraph, principal *webserver.Principal) WebBootGraph {
	if principal == nil || principal.Kind == webserver.PrincipalOwner {
		return graph
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	out := graph
	out.Entries = make([]WebBootEntry, len(graph.Entries))
	for i, row := range graph.Entries {
		row.Config = p.defaults[row.ID]
		out.Entries[i] = row
	}
	return out
}

// Republish recomputes the rows of one Loader entry name and recomposes when
// any changed (DSH: `loader/volatile-update`, `internal/plugin`, `internal/status`).
func (p *SyncedConfigPublisher) Republish(name string) {
	p.mu.Lock()
	var ids []string
	for id, loaderName := range p.rows {
		if loaderName == name {
			ids = append(ids, id)
		}
	}
	p.mu.Unlock()
	changed := false
	for _, id := range ids {
		if p.refresh(id, name) {
			changed = true
		}
	}
	if changed && p.changed != nil {
		p.changed()
	}
}

// refresh recomputes one row's values; equal values change nothing.
func (p *SyncedConfigPublisher) refresh(id, loaderName string) bool {
	var live SyncedConfig
	found := false
	if p.source != nil {
		live, found = p.source(loaderName)
	}
	if !found {
		return false
	}
	var schema *schemastery.Schema
	if live.Schema != nil && HasSyncedFields(live.Schema) {
		schema = live.Schema
	}
	var defaults SyncedConfigValues
	if schema != nil {
		defaults = p.defaultValues(schema, live, id)
	}
	effective := live.Effective
	if schema != nil && effective == nil && live.Resolve != nil {
		resolved, err := live.Resolve(live.Raw)
		if err != nil {
			// A config expression may read an injection the pending plugin is still waiting for.
			p.logger.Debug(err.Error(), nil)
		} else {
			effective = resolved
		}
	}
	var values SyncedConfigValues
	if schema != nil && effective != nil {
		projected, err := SyncedValues(schema, effective, id)
		if err != nil {
			// Containment: one plugin's unsyncable value keeps its last published values.
			p.logger.Error(err.Error(), nil)
			p.mu.Lock()
			p.defaults[id] = defaults
			p.mu.Unlock()
			return false
		}
		values = projected
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.defaults[id] = defaults
	if reflect.DeepEqual(p.values[id], values) {
		return false
	}
	p.values[id] = values
	return true
}

func (p *SyncedConfigPublisher) defaultValues(schema *schemastery.Schema, live SyncedConfig, id string) SyncedConfigValues {
	if live.Resolve == nil {
		return nil
	}
	resolved, err := live.Resolve(map[string]any{})
	if err != nil {
		// A schema with a required field that has no default rejects an empty Config.
		p.logger.Debug(err.Error(), nil)
		return nil
	}
	values, err := SyncedValues(schema, resolved, id)
	if err != nil {
		p.logger.Debug(err.Error(), nil)
		return nil
	}
	return values
}
