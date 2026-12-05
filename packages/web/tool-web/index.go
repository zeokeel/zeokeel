// Port of DSH packages/web/tool-web/src/index.ts.
//
// Model-facing `web_search` and `web_fetch` tools over `ctx.web`. This package
// owns schemas, validation, prompt guidance, limits, and presentation, never
// concrete providers. Enablement controls tool registration; an enabled tool
// remains visible when its provider is unavailable and fails with a structured
// error at execution time. An Agent sees `web_search` or `web_fetch` only while
// the seam reports that the selected provider can authenticate for the Agent's
// chat route.

package toolweb

import (
	"fmt"
	"math"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	web "github.com/zeokeel/zeokeel/packages/web/web"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name used by loader diagnostics.
const Name = "tool-web"

// DefaultWebToolTimeoutMs is the default cooperative tool-call timeout budget
// (ms) for the web tools.
const DefaultWebToolTimeoutMs = 30_000

// DefaultFetchMaxOutputChars caps one `web_fetch` output and the source
// characters converted synchronously. It leaves headroom above the local
// provider's default 100,000-character body cap while bounding custom providers
// and rendered output.
const DefaultFetchMaxOutputChars = 200_000

// Config is the plugin config decoded from the schema: which web tools to
// register, search bounds, per-tool budgets, and the fetch output cap.
type Config struct {
	// Search registers `web_search` (default true).
	Search bool `json:"search"`
	// Fetch registers `web_fetch` (default true).
	Fetch bool `json:"fetch"`
	// SearchMaxResults bounds the sources one `web_search` call returns.
	SearchMaxResults float64 `json:"searchMaxResults"`
	// SearchMaxQueries bounds the queries one `web_search` call accepts.
	SearchMaxQueries float64 `json:"searchMaxQueries"`
	// SearchSummaryMaxChars caps each source summary in `web_search` output.
	SearchSummaryMaxChars float64 `json:"searchSummaryMaxChars"`
	// FetchTimeoutMs is the cooperative budget (ms) for `web_fetch`.
	FetchTimeoutMs float64 `json:"fetchTimeoutMs"`
	// SearchTimeoutMs is the cooperative budget (ms) for `web_search`.
	SearchTimeoutMs float64 `json:"searchTimeoutMs"`
	// FetchMaxOutputChars caps converted source and complete output characters.
	FetchMaxOutputChars float64 `json:"fetchMaxOutputChars"`
}

// ConfigSchema is DSH `Config` (schemastery: every field defaulted).
var ConfigSchema = schemastery.Object(
	schemastery.Field("search", schemastery.Boolean().Default(true)),
	schemastery.Field("fetch", schemastery.Boolean().Default(true)),
	schemastery.Field("searchMaxResults", schemastery.Number().Default(WebSearchMaxResults)),
	schemastery.Field("searchMaxQueries", schemastery.Number().Default(WebSearchMaxQueries)),
	schemastery.Field("searchSummaryMaxChars", schemastery.Number().Default(WebSearchSummaryMaxChars)),
	schemastery.Field("fetchTimeoutMs", schemastery.Number().Default(DefaultWebToolTimeoutMs)),
	schemastery.Field("searchTimeoutMs", schemastery.Number().Default(DefaultWebToolTimeoutMs)),
	schemastery.Field("fetchMaxOutputChars", schemastery.Number().Default(DefaultFetchMaxOutputChars)),
)

// settings is the validated config, with integral bounds as Go ints.
type settings struct {
	search                bool
	fetch                 bool
	searchMaxResults      int
	searchMaxQueries      int
	searchSummaryMaxChars int
	fetchTimeoutMs        float64
	searchTimeoutMs       float64
	fetchMaxOutputChars   int
}

// assertPositiveInteger rejects a configured count, timeout, or character cap
// that is not a positive integer (DSH throws this exact message).
func assertPositiveInteger(name string, value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) || value < 1 {
		return fmt.Errorf("tool-web: %s must be a positive integer", name)
	}
	return nil
}

// resolveSettings validates the decoded config.
func resolveSettings(config Config) (*settings, error) {
	for _, check := range []struct {
		name  string
		value float64
	}{
		{"searchMaxResults", config.SearchMaxResults},
		{"searchMaxQueries", config.SearchMaxQueries},
		{"searchSummaryMaxChars", config.SearchSummaryMaxChars},
		{"fetchTimeoutMs", config.FetchTimeoutMs},
		{"searchTimeoutMs", config.SearchTimeoutMs},
		{"fetchMaxOutputChars", config.FetchMaxOutputChars},
	} {
		if err := assertPositiveInteger(check.name, check.value); err != nil {
			return nil, err
		}
	}
	return &settings{
		search:                config.Search,
		fetch:                 config.Fetch,
		searchMaxResults:      int(config.SearchMaxResults),
		searchMaxQueries:      int(config.SearchMaxQueries),
		searchSummaryMaxChars: int(config.SearchSummaryMaxChars),
		fetchTimeoutMs:        config.FetchTimeoutMs,
		searchTimeoutMs:       config.SearchTimeoutMs,
		fetchMaxOutputChars:   int(config.FetchMaxOutputChars),
	}, nil
}

// fetchRegistryHolder publishes the fetch registry to the search guidance, which
// asks whether the viewing scope currently has `web_fetch`.
type fetchRegistryHolder struct {
	mu       sync.RWMutex
	registry *tools.AgentToolRegistry
}

// set publishes the registry.
func (h *fetchRegistryHolder) set(registry *tools.AgentToolRegistry) {
	h.mu.Lock()
	h.registry = registry
	h.mu.Unlock()
}

// offered reports whether the viewing scope has the `web_fetch` tool.
func (h *fetchRegistryHolder) offered(viewing scope.ScopeKey) bool {
	h.mu.RLock()
	registry := h.registry
	h.mu.RUnlock()
	if registry == nil {
		return false
	}
	tool, err := registry.Get(webFetchToolName, viewing)
	return err == nil && tool != nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-tool-web`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `inject = ['tools', 'web', 'systemPrompt', 'agents']`.
func (*Plugin) Inject() []string {
	return []string{tools.ServiceName, web.ServiceName, systemprompt.ServiceName, agent.ServiceName}
}

// ConfigSchema implements cordis config validation.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the enabled web tools.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	if value == nil {
		value = map[string]any{}
	}
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	resolved, err := resolveSettings(config)
	if err != nil {
		return err
	}
	return apply(ctx, resolved)
}

// apply registers the enabled web tools. `search`/`fetch` default to true; a
// product that wants only one disables the other in config. Each tool's
// cooperative timeout budget is attached as its tool timeout for the tool-call
// timeout policy to enforce. The tools' disposers are fiber-scoped.
func apply(ctx cordis.Context, config *settings) error {
	// Search registers first so the declared tool order stays search, then fetch.
	holder := &fetchRegistryHolder{}
	if config.search {
		if _, err := applyWebSearchTool(ctx, config, holder.offered); err != nil {
			return err
		}
	}
	if config.fetch {
		registry, err := applyWebFetchTool(ctx, config)
		if err != nil {
			return err
		}
		holder.set(registry)
	}
	return nil
}
