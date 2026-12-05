// Port of DSH packages/storage/storage-json/src/index.ts.
//
// JSON storage backend: one human-readable document per unit under a
// configured root — a whole-unit file (`single` layout) or one document per
// record (`per-record` layout), published by atomic rewrite. Registers as
// backend `json` on the storage hub.

package storagejson

import (
	"fmt"
	"os"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "storage-json"

// BackendName is the hub registration name.
const BackendName = "json"

// Config is the plugin configuration. Root has NO default on purpose: a cwd
// fallback would scatter unit files wherever the process happens to start;
// assemblies state the location explicitly.
type Config struct {
	// Root is the directory holding one `<unit>.json` file (or `<unit>/`
	// tree) per unit.
	Root string `json:"root"`
}

// ConfigSchema is the DSH Schemastery schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("root", schemastery.String().Required()),
)

// JSONStorageBackend owns the file-tree root and serves the `kv` facet.
type JSONStorageBackend struct {
	root string

	mu      sync.Mutex
	open    map[string]storage.KvUnit
	opening map[string]chan struct{}
	closed  bool
}

// NewJSONStorageBackend returns a backend over root.
func NewJSONStorageBackend(root string) *JSONStorageBackend {
	return &JSONStorageBackend{root: root, open: map[string]storage.KvUnit{}, opening: map[string]chan struct{}{}}
}

// KV implements storage.StorageBackend.
func (b *JSONStorageBackend) KV() storage.KvFacet { return jsonKvFacet{b} }

type jsonKvFacet struct{ b *JSONStorageBackend }

func (f jsonKvFacet) Open(descriptor storage.KvUnitDescriptor) (storage.KvUnit, error) {
	return f.b.Open(descriptor)
}

func closedError() error {
	return storage.NewStorageError(storage.CodeClosed, "json backend is closed", nil)
}

// Open opens one unit (the `kv.open` facet member).
func (b *JSONStorageBackend) Open(descriptor storage.KvUnitDescriptor) (storage.KvUnit, error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, closedError()
	}
	if err := validateDescriptor(descriptor); err != nil {
		b.mu.Unlock()
		return nil, err
	}
	_, isOpen := b.open[descriptor.Name]
	_, isOpening := b.opening[descriptor.Name]
	if isOpen || isOpening {
		b.mu.Unlock()
		// Double-open is a caller bug, not a medium condition.
		return nil, fmt.Errorf("unit '%s' is already open; a unit has exactly one live handle", descriptor.Name)
	}
	done := make(chan struct{})
	b.opening[descriptor.Name] = done
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.opening, descriptor.Name)
		b.mu.Unlock()
		close(done)
	}()
	return b.openUnit(descriptor)
}

func (b *JSONStorageBackend) openUnit(descriptor storage.KvUnitDescriptor) (storage.KvUnit, error) {
	if err := os.MkdirAll(b.root, 0o700); err != nil {
		return nil, err
	}
	onClose := func() {
		b.mu.Lock()
		delete(b.open, descriptor.Name)
		b.mu.Unlock()
	}
	var unit storage.KvUnit
	var err error
	if descriptor.Layout == storage.LayoutPerRecord {
		unit, err = openPerRecordUnit(descriptor, b.root, onClose)
	} else {
		unit, err = openSingleUnit(descriptor, b.root, onClose)
	}
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		// The backend closed while this open was in flight: do not hand out a
		// live unit past Close().
		_ = unit.Close()
		return nil, closedError()
	}
	b.open[descriptor.Name] = unit
	b.mu.Unlock()
	return unit, nil
}

// Close closes the backend: waits for in-flight opens, then closes every
// open unit. Idempotent.
func (b *JSONStorageBackend) Close() error {
	b.mu.Lock()
	b.closed = true
	pending := make([]chan struct{}, 0, len(b.opening))
	for _, done := range b.opening {
		pending = append(pending, done)
	}
	b.mu.Unlock()
	for _, done := range pending {
		<-done
	}
	b.mu.Lock()
	units := make([]storage.KvUnit, 0, len(b.open))
	for _, unit := range b.open {
		units = append(units, unit)
	}
	b.mu.Unlock()
	for _, unit := range units {
		_ = unit.Close()
	}
	return nil
}

func validateDescriptor(descriptor storage.KvUnitDescriptor) error {
	if !storage.UnitNameRE.MatchString(descriptor.Name) {
		return storage.NewStorageError(storage.CodeMalformedMedium, fmt.Sprintf("invalid unit name '%s'", descriptor.Name), nil)
	}
	for _, table := range descriptor.Tables {
		if !storage.UnitNameRE.MatchString(table) {
			return storage.NewStorageError(storage.CodeMalformedMedium, fmt.Sprintf("invalid table name '%s' in unit '%s'", table, descriptor.Name), nil)
		}
	}
	return nil
}

// Plugin registers the `json` backend on the storage hub.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject: the hub must exist before the backend can register.
func (Plugin) Inject() []string { return []string{storage.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	hub, err := ctx.Require(storage.Key)
	if err != nil {
		return err
	}
	backend := NewJSONStorageBackend(config.Root)
	var registerErr error
	if _, err := ctx.Effect(func() cordis.Effect {
		unregister, err := hub.Backend.Register(BackendName, backend)
		if err != nil {
			registerErr = err
			return nil
		}
		return cordis.Effect{func() {
			unregister()
			_ = backend.Close()
		}}
	}); err != nil {
		return err
	}
	if registerErr != nil {
		return registerErr
	}
	_, err = ctx.Provide(storage.BackendServiceKey(BackendName), storage.StorageBackend(backend))
	return err
}
