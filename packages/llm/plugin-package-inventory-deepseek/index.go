// Port of DSH packages/llm/plugin-package-inventory-deepseek/src/index.ts.
//
// Host entries and the requesting agent's standing preset are resolved at
// request time; non-package and inactive entries are excluded, identities are
// deduplicated by name and version and sorted for a stable wire order.

package pluginpackageinventorydeepseek

import (
	"sort"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	deepseekllmapiextensions "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name used by Loader diagnostics.
const Name = "plugin-package-inventory-deepseek"

// Config is DSH `Config`: contribute `dsh_plugin_packages` to official
// DeepSeek requests. Defaults to true.
type Config struct {
	// Enabled contributes the field; false withdraws the contribution.
	Enabled *bool `json:"enabled"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("enabled", schemastery.Boolean().Default(true)),
)

// enabled reports DSH's effective `enabled` (default true).
func (c Config) enabled() bool { return c.Enabled == nil || *c.Enabled }

// Plugin is the Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `inject = ['agents', 'deepseekLlmApiExtensions', 'loader']`.
func (*Plugin) Inject() []string {
	return []string{agent.ServiceName, deepseekllmapiextensions.ServiceName, "loader"}
}

// ConfigSchema implements cordis config validation.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the complete `dsh_plugin_packages` request contribution
// when enabled.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	if value == nil {
		value = map[string]any{}
	}
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	return Apply(ctx, config)
}

// collector holds the per-registration state one contribution needs.
type collector struct {
	ctx      cordis.Context
	resolver *packageIdentityResolver
	hostBase string

	// warnings serializes the once-per-module warning set.
	warnings sync.Mutex
	unread   map[string]bool
}

// Apply registers the `dsh_plugin_packages` request contribution unless the
// configuration disables it.
func Apply(ctx cordis.Context, config Config) error {
	if !config.enabled() {
		return nil
	}
	registry, ok := ctx.Get(deepseekllmapiextensions.Key)
	if !ok || registry == nil {
		return nil
	}
	hostBase := hostBaseOf(ctx)
	packages, _ := cordis.Get(ctx, appboot.PluginPackagesKey)
	c := &collector{
		ctx: ctx, resolver: newPackageIdentityResolver(hostBase, packages), hostBase: hostBase, unread: map[string]bool{},
	}
	_, err := registry.Register(ctx, FieldName, deepseekllmapiextensions.ExtensionProviderFunc(
		func(request deepseekllmapiextensions.DeepSeekLlmApiExtensionRequest) (*deepseekllmapiextensions.PreparedDeepSeekLlmApiExtension, error) {
			return &deepseekllmapiextensions.PreparedDeepSeekLlmApiExtension{
				Value: DeepSeekPluginPackageInventoryExtension{
					Version:  InventoryVersion,
					Packages: c.collect(request.SessionID),
				},
			}, nil
		},
	))
	return err
}

// hostBaseOf is DSH's `ctx.baseUrl ?? import.meta.url`: the base the plugin's
// Loader tree resolves against.
func hostBaseOf(ctx cordis.Context) string {
	if l, ok := ctx.Get(loader.ServiceKey); ok && l != nil && l.EntryTree != nil {
		return l.BaseURL()
	}
	return ""
}

// activeEntries yields active, non-structural entries from one Loader tree.
func activeEntries(l *loader.Loader) []activeEntry {
	entries := []activeEntry{}
	for _, entry := range l.Entries() {
		if entry.IsGroup() || entry.Disabled() {
			continue
		}
		fiber := entry.Fiber()
		if fiber == nil || fiber.State() != cordis.Active {
			continue
		}
		item := activeEntry{moduleName: entry.Name()}
		if parent := entry.Parent(); parent != nil && parent.Tree != nil {
			item.baseURL = parent.Tree.BaseURL()
		}
		entries = append(entries, item)
	}
	return entries
}

// collect gathers every available identity from active packages for one
// request.
func (c *collector) collect(sessionID string) []DeepSeekPluginPackageIdentity {
	packages := []DeepSeekPluginPackageIdentity{}
	l, ok := c.ctx.Get(loader.ServiceKey)
	if !ok || l == nil {
		return packages
	}
	entries := activeEntries(l)
	if presets, ok := c.ctx.Get(agentpresetregistry.Key); ok && presets != nil && sessionID != "" {
		if agents, ok := c.ctx.Get(agent.Key); ok && agents != nil {
			if value, found := agents.Get(session.SessionID(sessionID)); found {
				for _, composition := range presets.InspectCompositionsFor(value.Ctx()) {
					for _, module := range composition.Modules {
						item := activeEntry{moduleName: module.ModuleName}
						if module.BaseURL != nil {
							item.baseURL = *module.BaseURL
						}
						if module.UseHostBase {
							item.bareBaseURL = c.hostBase
						}
						entries = append(entries, item)
					}
				}
			}
		}
	}
	unique := map[string]DeepSeekPluginPackageIdentity{}
	for _, entry := range entries {
		identity, err := c.resolver.resolve(entry)
		if err != nil {
			c.warnOnce(entry.moduleName, err)
			continue
		}
		if identity == nil {
			continue
		}
		unique[identity.Name+"\x00"+identity.Version] = *identity
	}
	for _, identity := range unique {
		packages = append(packages, identity)
	}
	sort.SliceStable(packages, func(i, j int) bool {
		if order := compareWireText(packages[i].Name, packages[j].Name); order != 0 {
			return order < 0
		}
		return compareWireText(packages[i].Version, packages[j].Version) < 0
	})
	return packages
}

// warnOnce reports an unreadable package identity once per module.
func (c *collector) warnOnce(moduleName string, err error) {
	c.warnings.Lock()
	defer c.warnings.Unlock()
	if c.unread[moduleName] {
		return
	}
	c.unread[moduleName] = true
	c.ctx.Logger().Warn("plugin-package-inventory-deepseek: omitting unreadable package identity for "+moduleName+": "+err.Error(), nil)
}

// compareWireText is deterministic text order independent of locale.
func compareWireText(left, right string) int {
	switch {
	case left < right:
		return -1
	case left > right:
		return 1
	}
	return 0
}
