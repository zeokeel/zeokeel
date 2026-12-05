// Port of DSH packages/lsp/tool-lsp/src/index.ts.
//
// Model-facing `lsp` tool over `ctx.lsp`. One read-only tool with four
// operations (`goToDefinition`/`findReferences`/`goToImplementation`/`hover`);
// it converts one-based UTF-16 cursor coordinates to the seam's zero-based
// positions, requires the session workspace with no fallback, caps and
// renders results, and attaches a configurable timeout budget for
// `dsh-tool-call-timeout-policy` to enforce.

package toollsp

import (
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/lsp/lsp"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name for loader diagnostics.
const Name = "tool-lsp"

// Inject is the services required by this plugin.
var Inject = []string{tools.ServiceName, lsp.ServiceName, systemprompt.ServiceName, workingdirectory.ServiceName}

// DEFAULT_LSP_TOOL_TIMEOUT_MS is the default tool-call timeout budget (ms),
// covering the queued open/query/close lifecycle.
const DEFAULT_LSP_TOOL_TIMEOUT_MS = 60_000

// LSP_PROMPT_TEXT is the stable system-prompt guidance positioning LSP as a
// precision aid.
const LSP_PROMPT_TEXT = "Use search/read for ordinary navigation. Use lsp when textual matches are ambiguous or before a change requires precise definitions, implementations, or references. Positions are one-based line and character (UTF-16) at the cursor; an off-symbol position may return no results. findReferences always includes the declaration."

// Config is the plugin configuration: result caps and the timeout budget.
type Config struct {
	// MaxLocations is the largest number of rendered locations before an
	// omission marker (default 100).
	MaxLocations float64 `json:"maxLocations"`
	// MaxResultChars is the largest complete rendered result in characters,
	// including truncation metadata (default 16000).
	MaxResultChars float64 `json:"maxResultChars"`
	// TimeoutMs is the tool-call timeout budget in ms (default 60000).
	TimeoutMs float64 `json:"timeoutMs"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxLocations", schemastery.Number().Default(DEFAULT_MAX_LOCATIONS)),
	schemastery.Field("maxResultChars", schemastery.Number().Default(DEFAULT_MAX_RESULT_CHARS)),
	schemastery.Field("timeoutMs", schemastery.Number().Max(timeout.MaxTimerDelayMs).Default(DEFAULT_LSP_TOOL_TIMEOUT_MS)),
)

func positionSchema(required bool) tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{
		Type:                 "object",
		AdditionalProperties: tools.Bool(false),
		Required:             required,
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("line", tools.ValueSchemaSpec{Type: "integer", Required: true}),
			tools.Prop("character", tools.ValueSchemaSpec{Type: "integer", Required: true}),
		},
	}
}

func rangeSchema(required bool) tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{
		Type:                 "object",
		AdditionalProperties: tools.Bool(false),
		Required:             required,
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("start", positionSchema(true)),
			tools.Prop("end", positionSchema(true)),
		},
	}
}

func outputSchema() tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{OneOf: []tools.ValueSchemaSpec{
		{
			Type:                 "object",
			AdditionalProperties: tools.Bool(false),
			Properties: tools.ParameterSchemaSpec{
				tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true, Const: "locations", HasConst: true}),
				tools.Prop("locations", tools.ValueSchemaSpec{Type: "array", Required: true, Items: &tools.ValueSchemaSpec{
					Type:                 "object",
					AdditionalProperties: tools.Bool(false),
					Properties: tools.ParameterSchemaSpec{
						tools.Prop("uri", tools.ValueSchemaSpec{Type: "string", Required: true}),
						tools.Prop("range", rangeSchema(true)),
					},
				}}),
				tools.Prop("resolvedWorkspaceUri", tools.ValueSchemaSpec{Type: "string", Required: true}),
			},
		},
		{
			Type:                 "object",
			AdditionalProperties: tools.Bool(false),
			Properties: tools.ParameterSchemaSpec{
				tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true, Const: "hover", HasConst: true}),
				tools.Prop("hover", tools.ValueSchemaSpec{Required: true, OneOf: []tools.ValueSchemaSpec{
					{Type: "null"},
					{
						Type:                 "object",
						AdditionalProperties: tools.Bool(false),
						Properties: tools.ParameterSchemaSpec{
							tools.Prop("contents", tools.ValueSchemaSpec{Type: "string", Required: true}),
							tools.Prop("range", rangeSchema(false)),
						},
					},
				}}),
			},
		},
	}}
}

func operationEnum() []any {
	out := make([]any, len(LSP_OPERATIONS))
	for i, op := range LSP_OPERATIONS {
		out[i] = string(op)
	}
	return out
}

// Apply registers the `lsp` tool and its system-prompt guidance over a
// resolved configuration.
func Apply(ctx cordis.Context, config Config) error {
	maxLocations, err := assertPositiveInteger("maxLocations", config.MaxLocations)
	if err != nil {
		return err
	}
	maxResultChars, err := assertPositiveInteger("maxResultChars", config.MaxResultChars)
	if err != nil {
		return err
	}
	if err := assertTimer("timeoutMs", config.TimeoutMs); err != nil {
		return err
	}
	prompt, ok := cordis.Get(ctx, systemprompt.Key)
	if !ok {
		return fmt.Errorf("tool-lsp: systemPrompt service is unavailable")
	}
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok {
		return fmt.Errorf("tool-lsp: tools service is unavailable")
	}
	retirement := "The lsp tool is no longer available. Its guidance no longer applies."
	if _, err := prompt.Section(ctx, systemprompt.PromptSection{
		Name:       "tool:lsp",
		Order:      prompt.GetSectionOrder("TOOL_LSP"),
		Text:       LSP_PROMPT_TEXT,
		Retirement: &retirement,
	}); err != nil {
		return err
	}
	definition, err := tools.DefineTool(tools.DefineToolOptions[LspToolArgs, lsp.LspQueryResult]{
		Name:        "lsp",
		Description: "Query a language server for precise code navigation. operation is one of goToDefinition, findReferences, goToImplementation, hover. line and character are one-based UTF-16 cursor coordinates. findReferences includes the declaration.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("operation", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: operationEnum(), Description: "goToDefinition, findReferences, goToImplementation, or hover."}),
			tools.Prop("file_path", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "The source file to query, relative to the workspace or absolute."}),
			tools.Prop("line", tools.ValueSchemaSpec{Type: "number", Required: true, Description: "One-based line of the cursor."}),
			tools.Prop("character", tools.ValueSchemaSpec{Type: "number", Required: true, Description: "One-based UTF-16 column of the cursor."}),
		},
		Output: tools.DefineToolOutput[LspToolArgs, lsp.LspQueryResult]{
			Schema: outputSchema(),
			Render: func(_ LspToolArgs, value lsp.LspQueryResult) []llm.ContentBlock {
				if value.Kind == "hover" {
					return []llm.ContentBlock{llm.TextBlock(FormatHover(value.Hover, maxResultChars))}
				}
				return []llm.ContentBlock{llm.TextBlock(FormatLocations(value.Locations, value.ResolvedWorkspaceUri, maxLocations, maxResultChars))}
			},
		},
		TimeoutMs: config.TimeoutMs,
		Execute: func(args LspToolArgs, exec *tools.ToolExecution) (lsp.LspQueryResult, error) {
			input, err := ParseLspArgs(args)
			if err != nil {
				return lsp.LspQueryResult{}, err
			}
			workspaceRoot := ""
			if exec.Agent != nil {
				directories, ok := cordis.Get(ctx, workingdirectory.Key)
				if !ok {
					return lsp.LspQueryResult{}, fmt.Errorf("tool-lsp: workingDirectory service is unavailable")
				}
				workspaceRoot, err = directories.Ensure(exec.Signal, exec.Agent)
				if err != nil {
					return lsp.LspQueryResult{}, err
				}
			}
			if workspaceRoot == "" {
				return lsp.LspQueryResult{}, lsp.NewLspError("the lsp tool requires a session workspace cwd", "LSP_WORKSPACE_REQUIRED", nil)
			}
			registry, ok := cordis.Get(ctx, lsp.Key)
			if !ok {
				return lsp.LspQueryResult{}, fmt.Errorf("tool-lsp: lsp service is unavailable")
			}
			result, err := registry.Query(exec.Signal, lsp.LspQueryRequest{
				Operation:     input.Operation,
				FilePath:      input.FilePath,
				Position:      input.Position,
				WorkspaceRoot: workspaceRoot,
			})
			if err != nil {
				return lsp.LspQueryResult{}, err
			}
			switch result.Kind {
			case "locations":
				locations := make([]lsp.LspLocation, len(result.Locations))
				copy(locations, result.Locations)
				return lsp.LocationsResult(locations, result.ResolvedWorkspaceUri), nil
			case "hover":
				if result.Hover == nil {
					return lsp.HoverResult(nil), nil
				}
				hover := *result.Hover
				if hover.Range != nil {
					r := *hover.Range
					hover.Range = &r
				}
				return lsp.HoverResult(&hover), nil
			default:
				return lsp.LspQueryResult{}, fmt.Errorf("unexpected tool-lsp result: %q", result.Kind)
			}
		},
		PresentCall: func(args LspToolArgs) tools.ToolCallView { return PresentLspCall(args) },
	})
	if err != nil {
		return err
	}
	_, err = service.Register(ctx, definition)
	return err
}

// assertPositiveInteger rejects a non-positive-integer config value at load,
// so misconfiguration fails loud.
func assertPositiveInteger(name string, value float64) (int, error) {
	if value != float64(int64(value)) || value < 1 {
		return 0, fmt.Errorf("tool-lsp: %s must be a positive integer", name)
	}
	return int(value), nil
}

// assertTimer rejects a timer value Node would clamp instead of scheduling
// as configured.
func assertTimer(name string, value float64) error {
	if value != float64(int64(value)) || value < 1 || value > timeout.MaxTimerDelayMs {
		return fmt.Errorf("tool-lsp: %s must be a positive integer no greater than %d", name, timeout.MaxTimerDelayMs)
	}
	return nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-tool-lsp` (DSH namespace plugin).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInjector.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	validated, err := ConfigSchema.Validate(value)
	if err != nil {
		return err
	}
	var config Config
	if err := schemastery.Decode(validated, &config); err != nil {
		return err
	}
	return Apply(ctx, config)
}
