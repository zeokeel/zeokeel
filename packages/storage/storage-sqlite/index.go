// Port of DSH packages/storage/storage-sqlite/src/index.ts.
//
// SQLite storage backend for the storage hub: one database file hosts every
// routed unit, document-per-row (`key TEXT` / `value TEXT` JSON). Registers
// as backend `sqlite`; the disposer unregisters first, then closes the
// medium.

package storagesqlite

import (
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "storage-sqlite"

// BackendName is the hub registration name.
const BackendName = "sqlite"

// Config is the plugin configuration.
type Config struct {
	// Path is the SQLite database file path; `:memory:` opens an in-process
	// database (tests).
	Path string `json:"path"`
	// JournalMode is the SQLite `journal_mode` pragma (default `wal`).
	JournalMode JournalMode `json:"journalMode,omitempty"`
}

// ConfigSchema is the DSH Schemastery schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("path", schemastery.String().Required()),
	schemastery.Field("journalMode", schemastery.Union(
		schemastery.Const("wal"), schemastery.Const("delete"), schemastery.Const("truncate"), schemastery.Const("persist"),
	).Default("wal")),
)

// SqliteStorageBackend is the SQLite StorageBackend. It owns one connection
// and the open-unit table; `kv.open` validates names, enforces the per-unit
// version stamp in `units`, and ensures the unit's record tables. A failed
// rollback makes all reads, writes, and opens reject the retained failure;
// close the backend and recreate it before further use.
//
// DSH runs every primitive on one event loop; mu serializes the Go calls the
// same way.
type SqliteStorageBackend struct {
	mu       sync.Mutex
	db       *database
	readyErr error
	units    map[string]*sqliteKvUnit
	closing  bool
	failure  *storage.StorageError
}

// NewSqliteStorageBackend opens the configured database. An open failure is
// retained and surfaces from every later primitive, as DSH's `ready` promise.
func NewSqliteStorageBackend(config Config) *SqliteStorageBackend {
	mode := config.JournalMode
	if mode == "" {
		mode = JournalWAL
	}
	db, err := openDatabase(config.Path, mode)
	return &SqliteStorageBackend{db: db, readyErr: err, units: map[string]*sqliteKvUnit{}}
}

// KV implements storage.StorageBackend.
func (b *SqliteStorageBackend) KV() storage.KvFacet { return kvFacet{b} }

type kvFacet struct{ b *SqliteStorageBackend }

func (f kvFacet) Open(descriptor storage.KvUnitDescriptor) (storage.KvUnit, error) {
	return f.b.openUnit(descriptor)
}

func (b *SqliteStorageBackend) openUnit(descriptor storage.KvUnitDescriptor) (storage.KvUnit, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closing {
		return nil, storage.NewStorageError(storage.CodeClosed, "sqlite storage backend is closed", nil)
	}
	if b.failure != nil {
		return nil, b.failure
	}
	if !storage.UnitNameRE.MatchString(descriptor.Name) {
		return nil, fmt.Errorf("kv unit name '%s' violates %s", descriptor.Name, storage.UnitNameSource)
	}
	for _, table := range descriptor.Tables {
		if !storage.UnitNameRE.MatchString(table) {
			return nil, fmt.Errorf("kv table name '%s' in unit '%s' violates %s", table, descriptor.Name, storage.UnitNameSource)
		}
	}
	if _, ok := b.units[descriptor.Name]; ok {
		return nil, fmt.Errorf("kv unit '%s' is already open (double-open is a caller bug)", descriptor.Name)
	}
	unit, err := b.materializeUnit(descriptor)
	if err != nil {
		return nil, err
	}
	b.units[descriptor.Name] = unit
	return unit, nil
}

func (b *SqliteStorageBackend) materializeUnit(descriptor storage.KvUnitDescriptor) (*sqliteKvUnit, error) {
	if b.readyErr != nil {
		return nil, b.readyErr
	}
	if err := b.ensureUsable(); err != nil {
		return nil, err
	}
	db := b.db
	var stored int
	found := true
	if err := db.conn.QueryRowContext(bg, "SELECT version FROM units WHERE name = ?", descriptor.Name).Scan(&stored); err != nil {
		if !isNoRows(err) {
			return nil, err
		}
		found = false
	}
	if !found {
		if _, err := db.exec("INSERT INTO units (name, version) VALUES (?, ?)", descriptor.Name, descriptor.Version); err != nil {
			return nil, err
		}
	} else if stored != descriptor.Version && !containsInt(descriptor.CompatibleVersions, stored) {
		return nil, storage.NewStorageError(storage.CodeVersionMismatch,
			fmt.Sprintf("kv unit '%s' is stamped version %d on the medium, incompatible with descriptor version %d", descriptor.Name, stored, descriptor.Version), nil)
	}
	for _, table := range descriptor.Tables {
		// Both segments passed UnitNameRE, so the identifier is safe in DDL.
		if _, err := db.exec(`
        CREATE TABLE IF NOT EXISTS "` + recordTableName(descriptor.Name, table) + `" (
          key   TEXT PRIMARY KEY,
          value TEXT NOT NULL
        ) STRICT
      `); err != nil {
			return nil, err
		}
	}
	storedVersion := descriptor.Version
	if found {
		storedVersion = stored
	}
	return newSqliteKvUnit(b, descriptor, storedVersion)
}

func containsInt(values []int, value int) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

// ensureUsable rejects use of a connection whose rollback failed. Caller holds mu.
func (b *SqliteStorageBackend) ensureUsable() error {
	if b.failure != nil {
		return b.failure
	}
	return nil
}

// Close closes every open unit and releases the database. Idempotent.
func (b *SqliteStorageBackend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closing {
		return nil
	}
	b.closing = true
	if b.readyErr != nil {
		// The medium never opened; that failure already rejected every caller.
		return nil
	}
	for _, unit := range b.units {
		unit.closeLocked()
	}
	b.units = map[string]*sqliteKvUnit{}
	return b.db.close()
}

// Plugin registers the `sqlite` backend on the storage hub.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject: the backend registers on the storage hub.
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
	backend := NewSqliteStorageBackend(config)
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
		_ = backend.Close()
		return registerErr
	}
	_, err = ctx.Provide(storage.BackendServiceKey(BackendName), storage.StorageBackend(backend))
	return err
}
