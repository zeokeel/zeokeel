// Port of DSH packages/mcp/mcp-resources/src/tools.ts: three shared tools
// adapt model arguments to scoped resource operations.

package mcpresources

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// RequestResource is the caller-aware resource operation of one tool call.
type RequestResource func(server string, request McpResourceRequest, exec *tools.ToolExecution) (json.RawMessage, error)

// serverParameter and cursorParameter are the shared parameter declarations.
// DSH declares these as a `parameters` record and lets the projection produce
// `{type, properties, required}`; that record carries no object openness, so the
// wire schema is an implicit open object. A hand-written literal with
// `additionalProperties: false` here made the model see a stricter schema than
// DSH's (found by `make e2e-tool-matrix`), so the projection is used instead.
var (
	serverParameter = tools.Prop("server", tools.ValueSchemaSpec{
		Type:        "string",
		Required:    true,
		Description: "Configured MCP server name.",
	})
	cursorParameter = tools.Prop("cursor", tools.ValueSchemaSpec{
		Type:        "string",
		Description: "Continuation cursor returned by this server.",
	})
	uriParameter = tools.Prop("uri", tools.ValueSchemaSpec{
		Type:        "string",
		Required:    true,
		Description: "Resource URI to read.",
	})
)

// encodeParameters projects an author-facing parameter list into wire JSON
// Schema, byte-identical to what the other tools' projections send.
func encodeParameters(spec tools.ParameterSchemaSpec) (json.RawMessage, error) {
	schema, err := tools.ParameterSchemaSpecToJsonSchema(spec)
	if err != nil {
		return nil, err
	}
	return schema.MarshalJSON()
}

// listArgs is one list tool's arguments.
type listArgs struct {
	Server string `json:"server"`
	Cursor string `json:"cursor,omitempty"`
}

// readArgs is the read tool's arguments.
type readArgs struct {
	Server string `json:"server"`
	URI    string `json:"uri"`
}

// resourceOutput renders one resource result, attributed to the server the
// call named.
func resourceOutput() tools.ToolOutputDefinition {
	schema, err := tools.AssertSupportedJsonSchema(map[string]any{})
	if err != nil {
		schema = &tools.JsonSchemaNode{}
	}
	return tools.ToolOutputDefinition{
		Schema: schema,
		Render: func(args json.RawMessage, value json.RawMessage) ([]llm.ContentBlock, error) {
			var parsed struct {
				Server string `json:"server"`
			}
			_ = json.Unmarshal(args, &parsed)
			return RenderResourceResult(parsed.Server, value), nil
		},
	}
}

// RegisterResourceTools registers the three resource operations in the
// consumer's tool scope.
func RegisterResourceTools(ctx cordis.Context, request RequestResource) (func(), error) {
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok {
		return nil, fmt.Errorf("mcp-resources: the tools service is not available")
	}
	list := func(name, description, method string) (*tools.ToolDefinition, error) {
		parameters, err := encodeParameters(tools.ParameterSchemaSpec{serverParameter, cursorParameter})
		if err != nil {
			return nil, err
		}
		definition := &tools.ToolDefinition{
			ToolSchema:        llm.ToolSchema{Name: name, Description: description, Parameters: parameters},
			Output:            resourceOutput(),
			IsConcurrencySafe: func(json.RawMessage) bool { return true },
		}
		definition.Execute = func(args json.RawMessage, exec *tools.ToolExecution) (any, error) {
			var parsed listArgs
			if err := json.Unmarshal(args, &parsed); err != nil {
				return nil, tools.NewToolArgsError([]string{"server: expected a configured MCP server name"})
			}
			return request(parsed.Server, McpResourceRequest{Method: method, Cursor: parsed.Cursor}, exec)
		}
		return definition, nil
	}
	listResources, err := list("list_mcp_resources", "List resources available from an MCP server.", MethodList)
	if err != nil {
		return nil, err
	}
	listTemplates, err := list("list_mcp_resource_templates", "List parameterized resource URI templates from an MCP server.", MethodTemplatesList)
	if err != nil {
		return nil, err
	}
	readParameters, err := encodeParameters(tools.ParameterSchemaSpec{serverParameter, uriParameter})
	if err != nil {
		return nil, err
	}
	read := &tools.ToolDefinition{
		ToolSchema: llm.ToolSchema{
			Name:        "read_mcp_resource",
			Description: "Read an MCP resource by URI from the named server. Use a listed URI or an expanded resource template.",
			Parameters:  readParameters,
		},
		Output:            resourceOutput(),
		IsConcurrencySafe: func(json.RawMessage) bool { return true },
	}
	read.Execute = func(args json.RawMessage, exec *tools.ToolExecution) (any, error) {
		var parsed readArgs
		if err := json.Unmarshal(args, &parsed); err != nil {
			return nil, tools.NewToolArgsError([]string{"uri: expected a resource URI"})
		}
		return request(parsed.Server, McpResourceRequest{Method: MethodRead, URI: parsed.URI}, exec)
	}
	disposers := make([]func(), 0, 3)
	for _, definition := range []*tools.ToolDefinition{listResources, listTemplates, read} {
		disposer, err := service.Register(ctx, definition)
		if err != nil {
			for _, dispose := range disposers {
				dispose()
			}
			return nil, err
		}
		disposers = append(disposers, disposer.Dispose)
	}
	var disposed bool
	return func() {
		if disposed {
			return
		}
		disposed = true
		for _, dispose := range disposers {
			dispose()
		}
	}, nil
}

// RenderResourceResult renders one resource result while keeping binary
// payloads out of model history.
func RenderResourceResult(server string, value json.RawMessage) []llm.ContentBlock {
	rendered := redactBlobs(value)
	return []llm.ContentBlock{llm.TextBlock("MCP server: " + server + "\n" + rendered)}
}

// redactBlobs replaces each base64 `blob` string with a description, keeping
// the raw value for programmatic callers. Object key order is preserved (DSH
// renders JSON.stringify of the protocol value, and key order is model-facing
// bytes).
func redactBlobs(value json.RawMessage) string {
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.UseNumber()
	var out strings.Builder
	if err := encodeOrdered(decoder, &out, ""); err != nil {
		return string(value)
	}
	return out.String()
}

// encodeOrdered re-encodes one JSON value, substituting `blob` strings.
func encodeOrdered(decoder *json.Decoder, out *strings.Builder, key string) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	switch typed := token.(type) {
	case json.Delim:
		switch typed {
		case '{':
			out.WriteByte('{')
			first := true
			for decoder.More() {
				nameToken, err := decoder.Token()
				if err != nil {
					return err
				}
				name, _ := nameToken.(string)
				if !first {
					out.WriteByte(',')
				}
				first = false
				encodedName, err := json.Marshal(name)
				if err != nil {
					return err
				}
				out.Write(encodedName)
				out.WriteByte(':')
				if err := encodeOrdered(decoder, out, name); err != nil {
					return err
				}
			}
			if _, err := decoder.Token(); err != nil {
				return err
			}
			out.WriteByte('}')
		case '[':
			out.WriteByte('[')
			first := true
			for decoder.More() {
				if !first {
					out.WriteByte(',')
				}
				first = false
				if err := encodeOrdered(decoder, out, ""); err != nil {
					return err
				}
			}
			if _, err := decoder.Token(); err != nil {
				return err
			}
			out.WriteByte(']')
		}
	case string:
		if key == "blob" {
			out.WriteString(fmt.Sprintf("[binary resource: %d base64 characters; available to programmatic callers]", len(typed)))
			return nil
		}
		encoded, err := json.Marshal(typed)
		if err != nil {
			return err
		}
		out.Write(encoded)
	case json.Number:
		out.WriteString(typed.String())
	case bool:
		if typed {
			out.WriteString("true")
		} else {
			out.WriteString("false")
		}
	case nil:
		out.WriteString("null")
	}
	return nil
}
