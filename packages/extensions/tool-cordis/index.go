// Port of DSH packages/extensions/tool-cordis/src/index.ts and src/present.ts.
//
// Read-only Host and Client runtime API discovery for plugin development: the
// `cordis_inspect` tool lists the inspect provider directory, then queries one
// exact entry from it. The providers live in the `cordisInspect` registry of
// the Cordis host runner; this build registers no dynamic runner, so the
// directory is empty and every query answers DSH's own refusals.

package toolcordis

import (
	"encoding/json"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	cordishostrunner "github.com/zeokeel/zeokeel/packages/extensions/cordis-host-runner"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// Name is the Cordis plugin name used by Loader diagnostics.
const Name = "tool-cordis"

// toolName is the model-facing tool name.
const toolName = "cordis_inspect"

// PlatformEnum lists the inspect platforms.
var platformEnum = []any{cordishostrunner.InspectPlatformHost, cordishostrunner.InspectPlatformClient}

// Plugin is the Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `inject = ['tools', 'cordisInspect']`.
func (*Plugin) Inject() []string {
	return []string{tools.ServiceName, cordishostrunner.InspectServiceName}
}

// Activate registers the read-only inspection tool.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	service, err := ctx.Require(tools.Key)
	if err != nil {
		return err
	}
	definition, err := tools.DefineTool(tools.DefineToolOptions[InspectArgs, any]{
		Name: toolName,
		Description: "Inspect runtime APIs before writing or configuring plugins. Omit query to discover providers, methods, and input schemas; " +
			"then query an exact entry from that directory. Read-only: cannot invoke business Service methods or modify the runtime. " +
			"Client queries require a connected page.",
		Parameters: inspectParameters(),
		Output: tools.DefineToolOutput[InspectArgs, any]{
			Schema: tools.ValueSchemaSpec{Type: "json"},
			Render: func(_ InspectArgs, value any) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(prettyJSON(value))}
			},
		},
		// Provider methods are read-only, and each Client query settles by its
		// own request id.
		IsConcurrencySafe: func(InspectArgs) bool { return true },
		Execute:           executeInspect(ctx),
		PresentCall:       PresentInspectCall,
	})
	if err != nil {
		return err
	}
	_, err = service.Register(ctx, definition)
	return err
}

// InspectArgs are the `cordis_inspect` arguments: an optional query target.
type InspectArgs struct {
	Query *InspectQuery `json:"query"`
}

// InspectQuery is one exact query from the discovered directory.
type InspectQuery struct {
	// Platform is the provider platform.
	Platform string `json:"platform"`
	// Provider is the provider ID from the directory.
	Provider string `json:"provider"`
	// Method is the method name from the directory.
	Method string `json:"method"`
	// Input are the arguments matching the method's input schema.
	Input json.RawMessage `json:"input"`
}

// inspectParameters are DSH's `parameters`.
func inspectParameters() tools.ParameterSchemaSpec {
	return tools.ParameterSchemaSpec{
		tools.Prop("query", tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Closed,
			Properties: tools.ParameterSchemaSpec{
				tools.Prop("platform", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: platformEnum,
					Description: "Provider platform."}),
				tools.Prop("provider", tools.ValueSchemaSpec{Type: "string", Required: true,
					Description: "Provider ID from the directory."}),
				tools.Prop("method", tools.ValueSchemaSpec{Type: "string", Required: true,
					Description: "Method name from the directory."}),
				tools.Prop("input", tools.ValueSchemaSpec{Type: "json",
					Description: "Arguments matching the method's input schema."}),
			}}),
	}
}

// executeInspect runs one `cordis_inspect` call.
func executeInspect(ctx cordis.Context) func(InspectArgs, *tools.ToolExecution) (any, error) {
	return func(args InspectArgs, exec *tools.ToolExecution) (any, error) {
		inspect, ok := ctx.Get(cordishostrunner.InspectKey)
		if !ok || inspect == nil {
			return nil, tools.NewToolContextUnavailableError(
				"Cordis inspection requires the Cordis inspect registry", nil)
		}
		if args.Query == nil {
			return map[string]any{"providers": inspect.List()}, nil
		}
		who, err := requireAgent(exec)
		if err != nil {
			return nil, err
		}
		data, err := inspect.Query(args.Query.Platform, args.Query.Provider, args.Query.Method,
			args.Query.Input, who, exec.Signal)
		if err != nil {
			return nil, err
		}
		return orderedInspectResult(args.Query.Platform, args.Query.Provider, args.Query.Method, data), nil
	}
}

// requireAgent is DSH's `requireAgent`: inspection needs an Agent-backed
// session.
func requireAgent(exec *tools.ToolExecution) (agent.Agent, error) {
	if exec == nil || exec.Agent == nil {
		return nil, tools.NewToolContextUnavailableError("Cordis inspection requires an Agent-backed session", nil)
	}
	return exec.Agent, nil
}

// inspectResult is the answer of one query, in DSH's member order.
type inspectResult struct {
	Platform string `json:"platform"`
	Provider string `json:"provider"`
	Method   string `json:"method"`
	Data     any    `json:"data"`
}

// orderedInspectResult keeps DSH's result order (`platform`, `provider`,
// `method`, `data`).
func orderedInspectResult(platform, provider, method string, data any) any {
	return inspectResult{Platform: platform, Provider: provider, Method: method, Data: data}
}

// prettyJSON renders a value the way DSH's `JSON.stringify(value, null, 2)`
// does.
func prettyJSON(value any) string {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

// PresentInspectCall renders a provider directory or one exact query.
func PresentInspectCall(args InspectArgs) tools.ToolCallView {
	title := "List Cordis Inspect Providers"
	if args.Query != nil {
		title = "Query Cordis " + args.Query.Platform + " " + args.Query.Provider + "." + args.Query.Method
	}
	return tools.GenericCallView{Title: title, Kind: tools.KindRead}
}
