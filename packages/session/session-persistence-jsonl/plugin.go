// Port of the plugin face of DSH session-persistence-jsonl/src/index.ts:
// `name`, `Config` and `apply`.

package sessionpersistencejsonl

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// JsonlCompressionSchema is the `compression` config schema.
var JsonlCompressionSchema = schemastery.Union(schemastery.Const("zstd"), schemastery.Const("none")).Default(string(defaultCompression))

// ConfigSchema is DSH's `Config` schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("root", schemastery.String().Required()),
	schemastery.Field("compression", JsonlCompressionSchema),
	schemastery.Field("listConcurrency", schemastery.Natural().Min(1).Default(defaultListConcurrency)),
)

// Plugin is the `session-persistence-jsonl` plugin: it installs the live
// routing tracker and provides `sessionPersistence`.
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
	tracker := NewJsonlBackendTracker(Name)
	persistence, err := NewJsonlSessionPersistence(config, tracker, func(message string) { logger.Warn(message, nil) })
	if err != nil {
		return err
	}
	// The tracker's handle-closing effect is registered before the service
	// so the service is withdrawn first (DSH: a child service fiber).
	if err := tracker.Install(ctx); err != nil {
		return err
	}
	_, err = ctx.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(persistence))
	return err
}
