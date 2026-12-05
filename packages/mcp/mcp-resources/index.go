// Port of DSH packages/mcp/mcp-resources/src/index.ts: scoped MCP resource
// providers plus the three tools shared by configured MCP servers.

package mcpresources

import (
	"encoding/json"
	"sort"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// ServiceName is the Cordis service name (`ctx.mcpResources`).
const ServiceName = "mcpResources"

// Key is the typed handle of the `mcpResources` service.
var Key = cordis.NewServiceKey[*McpResourceRuntime](ServiceName)

// Resource operations.
const (
	MethodList          = "resources/list"
	MethodTemplatesList = "resources/templates/list"
	MethodRead          = "resources/read"
)

// McpResourceRequest is one supported resource operation, with server-owned
// cursors and URIs.
type McpResourceRequest struct {
	Method string
	Cursor string
	URI    string
}

// McpResourceProvider is one configured server's resource access, owned by its
// MCP connection plugin.
type McpResourceProvider struct {
	// Request runs an operation against one live connection generation.
	Request func(request McpResourceRequest, exec *tools.ToolExecution) (json.RawMessage, error)
}

// resourceLayer is one scope's aggregate resource contribution.
type resourceLayer struct {
	servers      *scope.NamedEntries[McpResourceProvider]
	disposeTools func()
}

// IsEmpty implements scope.ScopeLayer.
func (l *resourceLayer) IsEmpty() bool { return l.servers.IsEmpty() }

// McpResourceRuntime is scoped resource access plus three tools shared by
// configured MCP servers.
type McpResourceRuntime struct {
	owner cordis.Context
	// layers holds the global and exact-scope providers.
	layers *scope.ScopedLayers[*resourceLayer]

	mu      sync.Mutex
	mergeMu sync.Mutex
}

// NewMcpResourceRuntime builds the service and registers its prompt section.
func NewMcpResourceRuntime(ctx cordis.Context) (*McpResourceRuntime, error) {
	layers, err := scope.NewScopedLayers(func(scopeKey scope.ScopeKey) (*resourceLayer, error) {
		return &resourceLayer{servers: scope.NewNamedEntries[McpResourceProvider](func(name string) error {
			return &DuplicateServerError{Server: name}
		})}, nil
	}, nil)
	if err != nil {
		return nil, err
	}
	runtime := &McpResourceRuntime{owner: ctx, layers: layers}
	if _, err := ctx.Inject([]string{systemprompt.ServiceName}, func(inner cordis.Context) error {
		service, ok := cordis.Get(inner, systemprompt.Key)
		if !ok {
			return nil
		}
		interpolate := false
		retirement := "The instructions for mcp-resource-servers no longer apply."
		_, err := service.Section(inner, systemprompt.PromptSection{
			Name:        "mcp-resource-servers",
			Order:       service.GetSectionOrder("MCP_SERVERS"),
			Interpolate: &interpolate,
			Retirement:  &retirement,
			TextFunc: func(assemble *systemprompt.AssembleContext) string {
				var viewing scope.ScopeKey
				if assemble != nil {
					viewing = assemble.Scope
				}
				names := runtime.serverNames(viewing)
				if len(names) == 0 {
					return ""
				}
				encoded, err := json.Marshal(names)
				if err != nil {
					return ""
				}
				return "## MCP resource servers\n\n" +
					"Use list_mcp_resources, list_mcp_resource_templates, or read_mcp_resource with one of these names " +
					"as the server argument: " + string(encoded) + "."
			},
		})
		return err
	}); err != nil {
		return nil, err
	}
	return runtime, nil
}

// DuplicateServerError is the duplicate-registration diagnostic.
type DuplicateServerError struct{ Server string }

// Error implements error.
func (e *DuplicateServerError) Error() string {
	return "MCP resource server \"" + e.Server + "\" is already registered in this scope"
}

// serverNames lists the caller-visible server names, sorted.
func (r *McpResourceRuntime) serverNames(viewing scope.ScopeKey) []string {
	merged := scope.Merge(r.layers, viewing, func(layer *resourceLayer) *scope.NamedEntries[McpResourceProvider] {
		return layer.servers
	})
	names := append([]string(nil), merged.Names...)
	sort.Strings(names)
	return names
}

// Register registers one server and exposes resource tools while that scope has
// providers.
func (r *McpResourceRuntime) Register(server string, provider McpResourceProvider) (func(), error) {
	registrationScope := scope.ScopeOf(r.owner)
	disposer, err := r.layers.Effect(r.owner, func(layer *resourceLayer) (func(), error) {
		first := layer.servers.IsEmpty()
		remove, err := layer.servers.Insert(server, provider)
		if err != nil {
			return nil, err
		}
		if first {
			disposeTools, err := r.registerTools(registrationScope)
			if err != nil {
				remove()
				return nil, err
			}
			layer.disposeTools = disposeTools
		}
		return func() {
			remove()
			if layer.servers.IsEmpty() && layer.disposeTools != nil {
				layer.disposeTools()
				layer.disposeTools = nil
			}
		}, nil
	}, scope.EffectOptions{Label: "mcpResources.provider(" + server + ")"})
	if err != nil {
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(disposer.Dispose) }, nil
}

// registerTools owns one scope's tools independently of its server plugins.
func (r *McpResourceRuntime) registerTools(registrationScope scope.ScopeKey) (func(), error) {
	toolCtx := r.owner
	var owned *scope.Scope
	if registrationScope != nil {
		created, err := scope.CreateScope(r.owner, registrationScope, nil)
		if err != nil {
			return nil, err
		}
		owned = created
		toolCtx = created.Ctx
	}
	disposeTools, err := RegisterResourceTools(toolCtx, func(server string, request McpResourceRequest, exec *tools.ToolExecution) (json.RawMessage, error) {
		return r.request(server, request, exec)
	})
	if err != nil {
		if owned != nil {
			_ = owned.Dispose()
		}
		return nil, err
	}
	return func() {
		disposeTools()
		if owned != nil {
			_ = owned.Dispose()
		}
	}, nil
}

// request resolves the caller-visible server before starting any operation.
func (r *McpResourceRuntime) request(server string, request McpResourceRequest, exec *tools.ToolExecution) (json.RawMessage, error) {
	var viewing scope.ScopeKey
	if exec != nil && exec.Agent != nil {
		viewing = exec.Agent
	}
	merged := scope.Merge(r.layers, viewing, func(layer *resourceLayer) *scope.NamedEntries[McpResourceProvider] {
		return layer.servers
	})
	provider, ok := merged.Values[server]
	if !ok {
		return nil, tools.NewToolArgsError([]string{"server: MCP resource server \"" + server + "\" is unavailable in this agent's scope"})
	}
	return provider.Request(request, exec)
}

var _ coreagent.Agent
