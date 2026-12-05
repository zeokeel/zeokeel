// Go-only glue (no DSH file): supply the per-entry Config facts the synced
// config publisher projects, from the live Loader.
//
// DSH reads them off the fiber (`fiber.runtime.Config` for the schema and
// `fiber.effectiveConfig` for the values). The Go kernel keeps no Schemastery
// runtime schema on a fiber, so the schema comes from the compile-time registry
// (a fresh instance of the row's plugin, whose ConfigSchema is the package-level
// schema) and the values from `fiber.Config()`, the config the Loader validated
// and default-filled for the running instance — the same object DSH's
// effective config holds.

package modules

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// LoaderSyncedConfig reads per-entry Config facts from a Loader: the row's
// declared schema and the running root fiber's resolved Config. A row whose
// name has no Go implementation, or whose plugin declares no schema, carries no
// facts (and therefore no `config` in the graph), exactly as DSH publishes a
// plugin without a Config schema.
func LoaderSyncedConfig(l *loader.Loader) SyncedConfigSource {
	return func(loaderName string) (SyncedConfig, bool) {
		fiber := runningFiber(l, loaderName)
		if fiber == nil {
			return SyncedConfig{}, false
		}
		factory, ok := registry.Lookup(loaderName)
		if !ok {
			return SyncedConfig{}, false
		}
		declarer, ok := factory().(cordis.PluginConfigSchema)
		if !ok {
			return SyncedConfig{}, false
		}
		schema, ok := declarer.ConfigSchema().(*schemastery.Schema)
		if !ok || schema == nil {
			return SyncedConfig{}, false
		}
		return SyncedConfig{
			Schema: schema,
			// The config the Loader validated and default-filled for this
			// activation (DSH `fiber.effectiveConfig`); `fiber.Config()` is the
			// kernel's pre-validation copy and still holds `!!js` expressions.
			Effective: entryActiveConfig(l, loaderName),
			// DSH `fiber.resolveConfig(fiber.rawConfig)`: the object activation
			// will receive, for a plugin that has not activated yet.
			Resolve: func(raw any) (any, error) { return schema.Validate(raw) },
			Raw:     fiber.RawConfig(),
		}, true
	}
}

// entryActiveConfig is the config the entry's last activation received: the raw
// config interpolated and validated (default-filled) by the row's schema.
func entryActiveConfig(l *loader.Loader, loaderName string) any {
	var config any
	for _, entry := range l.Entries() {
		if entry.Options().Name() == loaderName {
			config = entry.ActiveConfig()
		}
	}
	return config
}

// runningFiber finds the live root fiber of a Loader entry name; of entries
// sharing a name, the one seen last (DSH `SyncedConfigPublisher.track`).
func runningFiber(l *loader.Loader, loaderName string) *cordis.Fiber {
	var fiber *cordis.Fiber
	for _, entry := range l.Entries() {
		if entry.Options().Name() != loaderName {
			continue
		}
		if candidate := entry.Fiber(); candidate != nil {
			fiber = candidate
		}
	}
	return fiber
}
