// Port of DSH packages/session/session-persistence-sqlite/src/index.ts.
//
// Provide SQLite persistence and retain storage resources through consumer
// unload. DSH nests a `session-segment-resources` fiber (owning the store's
// teardown and live routing) around the `session-persistence-sqlite-service`
// fiber; the Go plugin registers the teardown effect before providing the
// service, so the service is withdrawn first.

package sessionpersistencesqlite

import (
	"context"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Loader label of the SQLite Session persistence provider.
const Name = "session-persistence-sqlite"

// Config is the storage root, the JSONL settings used when importing legacy
// Sessions, the database recovery mode and the cold-archive age.
type Config struct {
	Root            string `json:"root"`
	Compression     string `json:"compression,omitempty"`
	ListConcurrency int    `json:"listConcurrency,omitempty"`
	Recovery        string `json:"recovery,omitempty"`
	// ColdAfterDays: days without an open or append before archiving an idle
	// Session, 0 disables; nil = default 30.
	ColdAfterDays *int `json:"coldAfterDays,omitempty"`
}

// ConfigSchema is DSH's `Config` schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("root", schemastery.String().Required()),
	schemastery.Field("compression", jsonl.JsonlCompressionSchema),
	schemastery.Field("listConcurrency", schemastery.Natural().Min(1).Default(3)),
	schemastery.Field("recovery", schemastery.Union(schemastery.Const("replace"), schemastery.Const("report")).Default("replace")),
	schemastery.Field("coldAfterDays", schemastery.Natural().Max(36500).Default(30)),
)

type cordisLogger struct{ logger *cordis.Logger }

func (l cordisLogger) Info(message string)  { l.logger.Info(message, nil) }
func (l cordisLogger) Warn(message string)  { l.logger.Warn(message, nil) }
func (l cordisLogger) Error(message string) { l.logger.Error(message, nil) }

// Plugin is the `session-persistence-sqlite` plugin.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	logger := ctx.Logger()
	legacy, err := jsonl.NewJsonlSessionPersistence(jsonl.Config{Root: config.Root, Compression: jsonl.JsonlCompression(config.Compression),
		ListConcurrency: config.ListConcurrency}, jsonl.NewJsonlBackendTracker(Name), func(message string) { logger.Warn(message, nil) })
	if err != nil {
		return err
	}
	persistence, err := NewSqliteSessionPersistence(config, legacy, cordisLogger{logger})
	if err != nil {
		return err
	}
	if err := persistence.Install(ctx); err != nil {
		return err
	}
	_, err = ctx.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(persistence))
	return err
}

// Install registers live-event and durability listeners for the provider
// lifetime and the teardown that settles imports and closes the store.
func (p *SqliteSessionPersistence) Install(ctx cordis.Context) error {
	logger := ctx.Logger()
	if _, err := ctx.EffectLabeled("session-persistence-sqlite resources", func() cordis.Effect {
		return cordis.Effect{func() {
			if err := p.Close(); err != nil {
				logger.Warn(err.Error(), nil)
			}
		}}
	}); err != nil {
		return err
	}
	store := p.sqlite
	if _, err := session.OnEvent(ctx, func(s *session.Session, event session.SessionEvent) {
		if handle := store.writer(s.ID()); handle != nil {
			if err := handle.receive(event); err != nil {
				logger.Error(fmt.Sprintf("SQLite persistence failed for %s: %s", s.ID(), jsErrorString(err)), nil)
			}
		}
	}); err != nil {
		return err
	}
	if _, err := session.OnFlush(ctx, func(c context.Context, s *session.Session) error {
		if handle := store.writer(s.ID()); handle != nil {
			return handle.Flush(c)
		}
		return nil
	}); err != nil {
		return err
	}
	_, err := session.OnDisposed(ctx, func(s *session.Session) {
		if handle := store.writer(s.ID()); handle != nil {
			go func() {
				if err := handle.Close(); err != nil {
					logger.Error(fmt.Sprintf("SQLite handle close failed for %s: %s", s.ID(), jsErrorString(err)), nil)
				}
			}()
		}
	})
	return err
}
