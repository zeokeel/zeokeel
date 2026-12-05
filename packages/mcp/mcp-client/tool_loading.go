// Port of DSH packages/mcp/mcp-client/src/tool-loading.ts: on-demand tool
// loading for one MCP server. The server's tools stay out of the tool registry,
// a system prompt section lists them, and the server's loader tool registers
// the selected ones in the calling agent's own scope.

package mcpclient

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// LoaderRawName is the raw name of the loader tool inside the server's
// `mcp__<serverName>__` namespace.
const LoaderRawName = "load_tools"

// agentLoads is one agent's loaded tools from this server.
type agentLoads struct {
	scope      *scope.Scope
	names      map[string]bool
	registered map[string]func()
}

// McpToolLoader owns one on-demand server's loader tool, its prompt catalog,
// and each agent's loaded tools.
type McpToolLoader struct {
	// Name is the model-facing name of this server's loader tool.
	Name string

	ctx                  cordis.Context
	serverName           string
	descriptionMaxLength int
	registrar            McpToolRegistrar
	tool                 *tools.ToolDefinition

	mu      sync.Mutex
	offered map[string]*tools.ToolDefinition
	loads   map[coreagent.Agent]*agentLoads
}

// loaderParameters is DSH's loader `parameters` record projected to wire JSON
// Schema (`{type, properties, required}`, an implicit open object). It is built
// through the shared projection rather than written as a literal: a literal drifts
// from DSH's bytes (an earlier one carried `additionalProperties: false`, which the
// projection never emits — found by `make e2e-tool-matrix`).
var loaderParameters = mustEncodeParameters(tools.ParameterSchemaSpec{
	tools.Prop("tools", tools.ValueSchemaSpec{
		Type:        "array",
		Required:    true,
		Items:       &tools.ValueSchemaSpec{Type: "string"},
		Description: "Tool names exactly as that list shows them.",
	}),
})

// mustEncodeParameters projects a static author schema, panicking on an author
// error (DSH's projection throws for the same mistake, at module load).
func mustEncodeParameters(spec tools.ParameterSchemaSpec) json.RawMessage {
	schema, err := tools.ParameterSchemaSpecToJsonSchema(spec)
	if err != nil {
		panic("mcp-client: loader parameters: " + err.Error())
	}
	encoded, err := schema.MarshalJSON()
	if err != nil {
		panic("mcp-client: loader parameters: " + err.Error())
	}
	return encoded
}

// NewMcpToolLoader defines the loader and releases each agent's loaded tools
// with the agent.
func NewMcpToolLoader(ctx cordis.Context, serverName string, descriptionMaxLength float64, registrar McpToolRegistrar) *McpToolLoader {
	loader := &McpToolLoader{
		Name: PublicToolName(serverName, LoaderRawName), ctx: ctx, serverName: serverName,
		descriptionMaxLength: int(descriptionMaxLength), registrar: registrar,
		offered: map[string]*tools.ToolDefinition{}, loads: map[coreagent.Agent]*agentLoads{},
	}
	loader.tool = &tools.ToolDefinition{
		ToolSchema: llm.ToolSchema{
			Name:        loader.Name,
			Description: "Add tools from MCP server " + serverName + " to your tool list. The system prompt lists them under \"On-demand tools from MCP server " + serverName + "\".",
			Parameters:  loaderParameters,
		},
		Output: tools.ToolOutputDefinition{
			Schema: stringSchema(),
			Render: func(_ json.RawMessage, value json.RawMessage) ([]llm.ContentBlock, error) {
				var text string
				if err := json.Unmarshal(value, &text); err != nil {
					return nil, err
				}
				return []llm.ContentBlock{llm.TextBlock(text)}, nil
			},
		},
		Guidance: &tools.ToolGuidance{
			Section:  "mcp:" + serverName + ":tools",
			Order:    "MCP_SERVERS",
			TextFunc: func([]string) string { return loader.Catalog() },
		},
		Execute: func(args json.RawMessage, exec *tools.ToolExecution) (any, error) {
			var parsed struct {
				Tools []string `json:"tools"`
			}
			if err := json.Unmarshal(args, &parsed); err != nil {
				return nil, tools.NewToolArgsError([]string{"tools: expected an array of strings"})
			}
			agent := coreagent.Agent(nil)
			if exec != nil {
				agent = exec.Agent
			}
			return loader.Load(parsed.Tools, agent)
		},
	}
	if _, err := coreagent.OnDisposed(ctx, func(payload coreagent.DisposedPayload) error {
		loader.mu.Lock()
		loads := loader.loads[payload.Agent]
		delete(loader.loads, payload.Agent)
		loader.mu.Unlock()
		if loads != nil && loads.scope != nil {
			_ = loads.scope.Dispose()
		}
		return nil
	}); err != nil {
		ctx.Logger().Warn("mcp-client("+serverName+"): agent/disposed listener is unavailable: "+DescribeError(err), nil)
	}
	return loader
}

// stringSchema is the loader tool's `{ type: 'string' }` output schema.
func stringSchema() *tools.JsonSchemaNode {
	node, err := tools.AssertSupportedJsonSchema(map[string]any{"type": "string"})
	if err != nil {
		return &tools.JsonSchemaNode{}
	}
	return node
}

// Size is the number of tools the published generation offers.
func (l *McpToolLoader) Size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.offered)
}

// Publish registers the loader and re-registers every agent's loaded tools the
// generation still offers.
func (l *McpToolLoader) Publish(offered map[string]*tools.ToolDefinition) (func(), error) {
	unregister, err := l.registrar.Register(l.ctx, l.tool)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	l.offered = offered
	loads := make([]*agentLoads, 0, len(l.loads))
	agents := make([]coreagent.Agent, 0, len(l.loads))
	for agent, entry := range l.loads {
		agents = append(agents, agent)
		loads = append(loads, entry)
	}
	l.mu.Unlock()
	for index, entry := range loads {
		names := make([]string, 0, len(entry.names))
		for name := range entry.names {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			definition, ok := offered[name]
			if !ok {
				l.mu.Lock()
				delete(entry.names, name)
				l.mu.Unlock()
				continue
			}
			l.register(agents[index], entry, name, definition)
		}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			unregister()
			l.mu.Lock()
			l.offered = map[string]*tools.ToolDefinition{}
			entries := make([]*agentLoads, 0, len(l.loads))
			for _, entry := range l.loads {
				entries = append(entries, entry)
			}
			l.mu.Unlock()
			for _, entry := range entries {
				for _, dispose := range entry.registered {
					dispose()
				}
				entry.registered = map[string]func(){}
			}
		})
	}, nil
}

// Catalog renders the system prompt catalog of the published generation.
func (l *McpToolLoader) Catalog() string {
	l.mu.Lock()
	offered := l.offered
	l.mu.Unlock()
	if len(offered) == 0 {
		return ""
	}
	names := make([]string, 0, len(offered))
	for name := range offered {
		names = append(names, name)
	}
	sort.Strings(names)
	lines := make([]string, 0, len(names))
	for _, name := range names {
		summary := l.summary(offered[name].Description)
		if summary == "" {
			lines = append(lines, "- "+name)
		} else {
			lines = append(lines, "- "+name+": "+summary)
		}
	}
	return "### On-demand tools from MCP server " + l.serverName + "\n\n" +
		"These tools are not in your tool list. Before calling one, load it with " + l.Name + ".\n\n" +
		strings.Join(lines, "\n")
}

// summary is the first description line with whitespace collapsed, capped at
// the configured length. DSH measures the cap in JavaScript string length, so
// the budget is UTF-16 code units rather than bytes or runes.
func (l *McpToolLoader) summary(description string) string {
	first := strings.TrimSpace(description)
	if index := strings.IndexByte(first, '\n'); index >= 0 {
		first = first[:index]
	}
	fields := strings.Fields(first)
	line := strings.Join(fields, " ")
	if utf16Length(line) <= l.descriptionMaxLength {
		return line
	}
	return truncateWithoutSplittingSurrogatePair(line, l.descriptionMaxLength-3) + "..."
}

// utf16Length is the JavaScript string length of the same text: one unit per
// BMP code point, two per astral one.
func utf16Length(value string) int {
	units := 0
	for _, character := range value {
		if character > 0xFFFF {
			units += 2
		} else {
			units++
		}
	}
	return units
}

// truncateWithoutSplittingSurrogatePair cuts a string to at most limit UTF-16
// code units without splitting a surrogate pair.
func truncateWithoutSplittingSurrogatePair(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	units := 0
	for index, character := range value {
		width := 1
		if character > 0xFFFF {
			width = 2
		}
		if units+width > limit {
			return value[:index]
		}
		units += width
	}
	return value
}

// Load validates every requested name before registering any in the agent's own
// scope.
func (l *McpToolLoader) Load(requested []string, agent coreagent.Agent) (string, error) {
	if agent == nil {
		return "", fmt.Errorf("%s requires an agent", l.Name)
	}
	if len(requested) == 0 {
		return "", fmt.Errorf("%s requires at least one tool name", l.Name)
	}
	l.mu.Lock()
	offered := l.offered
	l.mu.Unlock()
	var unknown []string
	for _, name := range requested {
		if _, ok := offered[name]; !ok {
			unknown = append(unknown, fmt.Sprintf("%q", name))
		}
	}
	if len(unknown) > 0 {
		return "", fmt.Errorf("MCP server %s does not offer %s; use names from its on-demand tool list", l.serverName, strings.Join(unknown, ", "))
	}
	l.mu.Lock()
	entry := l.loads[agent]
	if entry == nil {
		entry = &agentLoads{names: map[string]bool{}, registered: map[string]func(){}}
		l.loads[agent] = entry
	}
	l.mu.Unlock()
	if entry.scope == nil {
		created, err := scope.CreateScope(l.ctx, agent, nil)
		if err != nil {
			return "", err
		}
		entry.scope = created
	}
	var loaded, present []string
	seen := map[string]bool{}
	for _, name := range requested {
		if seen[name] {
			continue
		}
		seen[name] = true
		definition := offered[name]
		if _, ok := entry.registered[name]; ok {
			present = append(present, definition.Name)
			continue
		}
		dispose, err := l.registrar.Register(entry.scope.Ctx, definition)
		if err != nil {
			return "", err
		}
		entry.registered[name] = dispose
		entry.names[name] = true
		loaded = append(loaded, definition.Name)
	}
	lines := []string{}
	if len(loaded) > 0 {
		lines = append(lines, "Loaded: "+strings.Join(loaded, ", ")+".")
	}
	if len(present) > 0 {
		lines = append(lines, "Already loaded: "+strings.Join(present, ", ")+".")
	}
	return strings.Join(lines, "\n"), nil
}

// register registers one loaded tool for one agent; a failure drops only that
// tool for that agent.
func (l *McpToolLoader) register(agent coreagent.Agent, entry *agentLoads, name string, definition *tools.ToolDefinition) {
	if entry.scope == nil {
		return
	}
	dispose, err := l.registrar.Register(entry.scope.Ctx, definition)
	if err != nil {
		l.mu.Lock()
		delete(entry.names, name)
		l.mu.Unlock()
		l.ctx.Logger().Error("mcp-client("+l.serverName+"): could not restore loaded tool "+fmt.Sprintf("%q", name)+" for an agent: "+DescribeError(err), nil)
		return
	}
	l.mu.Lock()
	entry.registered[name] = dispose
	l.mu.Unlock()
}
