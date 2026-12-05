// Port of DSH packages/mcp/mcp-client/src/tools.ts: discovers MCP tools,
// registers them on the harness tool registry under deterministic
// server-qualified public names, and handles re-sync when the server's tool
// list changes.
//
// Naming contract: every MCP tool has the stable identity (serverName,
// rawName); the model-facing public name is `mcp__<serverName>__<rawName>`,
// normalized to the DeepSeek function-name constraints. The raw name is only
// ever sent on the wire (`tools/call`).

package mcpclient

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	attachment "github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	harnesserror "github.com/zeokeel/zeokeel/packages/util/error"
)

// Public-name contract constants.
const (
	// MaxPublicNameLength is the DeepSeek function-name limit.
	MaxPublicNameLength = 64
	// PublicNameHashLength is the hex chars of the identity hash appended on
	// lossy normalization.
	PublicNameHashLength = 12
)

// invalidNameChars are the characters the DeepSeek function-name contract
// refuses.
var invalidNameChars = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// ImageMediaTypes are the raster formats of the durable attachment
// vocabulary.
var ImageMediaTypes = []string{"image/png", "image/jpeg", "image/webp", "image/gif"}

// PublicToolName derives the model-facing public name of one MCP tool.
func PublicToolName(serverName, rawName string) string {
	joined := "mcp__" + serverName + "__" + rawName
	normalized := invalidNameChars.ReplaceAllString(joined, "_")
	if normalized == joined && len(normalized) <= MaxPublicNameLength {
		return normalized
	}
	sum := sha256.Sum256([]byte(serverName + "\x00" + rawName))
	hash := hex.EncodeToString(sum[:])[:PublicNameHashLength]
	keep := MaxPublicNameLength - PublicNameHashLength - 1
	if keep > len(normalized) {
		keep = len(normalized)
	}
	return normalized[:keep] + "_" + hash
}

// ToolBridgeOptions are the resolved options relevant to tool bridging.
type ToolBridgeOptions struct {
	ServerName        string
	ToolCallTimeoutMs float64
	// Signal is the generation cancellation combined with each execution's
	// signal.
	Signal context.Context
	// Redact removes secret values from tool-call failures (nil = keep them).
	Redact func(text string) string
	// Loader is the on-demand loader (nil = register eagerly).
	Loader *McpToolLoader
	// Registrar registers the generation's tools and records them.
	Registrar McpToolRegistrar
	// Recovery lets a call the server refused for its session be sent once
	// more after the reconnect.
	Recovery *McpCallRecovery
}

// McpToolSend is one attempt of an upstream tool call on the connection
// generation that listed the tool.
type McpToolSend func(ctx context.Context, args json.RawMessage, exec *tools.ToolExecution) (json.RawMessage, error)

// McpCallRecovery is the supervisor state a tool call needs to be sent again
// on a replacement connection.
type McpCallRecovery struct {
	// Refusal classifies a rejection of one request sent on the generation
	// being synchronized.
	Refusal func(err error) *McpSessionRefusal
	// Publish receives a generation's attempts once its tools are registered.
	Publish func(sends map[string]McpToolSend)
}

// McpSessionRefusal is the failure of a call the server refused because it no
// longer knows the session (MCP_SERVER_UNAVAILABLE).
type McpSessionRefusal struct {
	*McpToolError
	// Replacement resolves to the next generation's attempts, or nil when the
	// next attempt does not connect.
	Replacement func(ctx context.Context) (map[string]McpToolSend, error)
}

// SessionExpiredNotRun is what a request reports when the server refused it for
// its session and no second attempt returned a result.
const SessionExpiredNotRun = "MCP server session expired; this call was not run. A new call may succeed after the client reconnects. State the server kept for the expired session may be lost."

// NewMcpSessionRefusal builds the refusal failure.
func NewMcpSessionRefusal(replacement func(ctx context.Context) (map[string]McpToolSend, error)) *McpSessionRefusal {
	return &McpSessionRefusal{
		McpToolError: NewMcpToolError(SessionExpiredNotRun, CodeServerUnavailable, nil),
		Replacement:  replacement,
	}
}

// NewMcpToolRegistrationError builds the registration failure
// (MCP_TOOL_REGISTRATION_FAILED).
func NewMcpToolRegistrationError(message string, cause error) *McpLocalError {
	return NewMcpLocalError(message, CodeToolRegistrationFailed, cause)
}

// IsMcpToolRegistrationError reports the registration failure code.
func IsMcpToolRegistrationError(err error) bool {
	code, ok := harnesserror.CodeOf(err)
	return ok && code == CodeToolRegistrationFailed
}

// ToolDisposers maps registered public tool names to their unregister
// functions.
type ToolDisposers map[string]func()

// McpResult is the canonical MCP result exposed to programmatic callers.
type McpResult struct {
	Content           []json.RawMessage `json:"content"`
	StructuredContent json.RawMessage   `json:"structuredContent,omitempty"`
}

// definition is one built tool of the next generation.
type definition struct {
	rawName string
	tool    *tools.ToolDefinition
}

// SyncTools syncs the MCP server's tool list into the harness tool registry.
//
// Phase 1 fetches and builds the next generation without touching the
// registry; phase 2 swaps generations only for a sync still entitled to
// publish.
func SyncTools(ctx context.Context, client *Client, owner cordis.Context, options ToolBridgeOptions, previous ToolDisposers, eligible func() bool) (ToolDisposers, error) {
	if eligible == nil {
		eligible = func() bool { return true }
	}
	definitions := map[string]definition{}
	sends := map[string]McpToolSend{}
	var listed []Tool
	if client.ServerCapabilities().Tools != nil {
		toolsList, err := client.ListTools(ctx)
		if err != nil {
			return nil, err
		}
		listed = toolsList
	}
	for _, tool := range listed {
		publicName := PublicToolName(options.ServerName, tool.Name)
		if _, duplicate := definitions[publicName]; duplicate {
			return nil, fmt.Errorf("mcp-client(%s): server listed tool %q more than once — invalid tool list", options.ServerName, tool.Name)
		}
		if options.Loader != nil && publicName == options.Loader.Name {
			owner.Logger().Warn("mcp-client("+options.ServerName+"): server tool "+fmt.Sprintf("%q", tool.Name)+" is not offered because its name is the on-demand loader's", nil)
			continue
		}
		inputSchema := tool.InputSchema
		if len(inputSchema) == 0 {
			inputSchema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		rawName := tool.Name
		timeoutMs := options.ToolCallTimeoutMs
		taskRequired := tool.Execution != nil && tool.Execution.TaskSupport == "required"
		var outputSchema any
		if len(tool.OutputSchema) > 0 && string(tool.OutputSchema) != "null" {
			var decoded any
			if err := json.Unmarshal(tool.OutputSchema, &decoded); err == nil {
				outputSchema = decoded
			}
		}
		invalidResult := func(reason string) error {
			message := "Tool " + fmt.Sprintf("%q", rawName) + " returned an invalid MCP result: " + reason
			if options.Redact != nil {
				message = options.Redact(message)
			}
			return NewMcpToolError(message, CodeInvalidResult, nil)
		}
		send := func(callCtx context.Context, args json.RawMessage, exec *tools.ToolExecution) (json.RawMessage, error) {
			if options.Signal != nil && options.Signal.Err() != nil {
				return nil, NewMcpToolError("mcp-client("+options.ServerName+"): server is disconnected", CodeServerUnavailable, nil)
			}
			params := CallToolParams{Name: rawName, Arguments: args}
			callCtx, cancel := context.WithTimeout(callCtx, durationFromMs(timeoutMs))
			defer cancel()
			raw, err := client.CallTool(callCtx, params)
			if err != nil {
				if callCtx.Err() != nil && ctx.Err() == nil && options.Signal != nil && options.Signal.Err() == nil {
					return nil, NewMcpToolError("MCP request timed out", CodeTimeout, nil)
				}
				if options.Recovery != nil {
					if refusal := options.Recovery.Refusal(err); refusal != nil {
						return nil, refusal
					}
				}
				return nil, McpRequestError(err, "tool "+fmt.Sprintf("%q", rawName), options.Redact)
			}
			if outputSchema != nil {
				var result struct {
					StructuredContent json.RawMessage `json:"structuredContent"`
				}
				if err := json.Unmarshal(raw, &result); err != nil {
					return nil, invalidResult("its result is not a JSON object")
				}
				var structured any
				if len(result.StructuredContent) > 0 {
					_ = json.Unmarshal(result.StructuredContent, &structured)
				}
				if structured == nil {
					return nil, invalidResult("the tool has an output schema but returned no structured content")
				}
				if node, err := tools.AssertSupportedJsonSchema(outputSchema); err == nil {
					if violations := tools.ValidateJsonSchemaValue(node, structured, ""); len(violations) > 0 {
						return nil, invalidResult("structured content does not match the output schema: " + strings.Join(violations, "; "))
					}
				}
			}
			return raw, nil
		}
		sends[rawName] = send
		built, err := createMcpToolDefinition(ctx, owner, McpToolDefinitionOptions{
			Name:         publicName,
			RawName:      rawName,
			Description:  tool.Description,
			InputSchema:  inputSchema,
			OutputSchema: outputSchema,
			TaskRequired: taskRequired,
			TimeoutMs:    timeoutMs,
			Call: func(callCtx context.Context, args json.RawMessage, exec *tools.ToolExecution) (json.RawMessage, error) {
				raw, err := send(callCtx, args, exec)
				if err == nil {
					return raw, nil
				}
				refusal, ok := err.(*McpSessionRefusal)
				if !ok {
					return nil, err
				}
				return sendAgain(callCtx, rawName, refusal, args, exec, timeoutMs)
			},
		})
		if err != nil {
			return nil, err
		}
		definitions[publicName] = definition{rawName: rawName, tool: built}
	}

	if !eligible() {
		return previous, nil
	}
	for _, dispose := range previous {
		dispose()
	}
	disposers := ToolDisposers{}
	fail := func(err error) (ToolDisposers, error) {
		for _, dispose := range disposers {
			dispose()
		}
		owner.Logger().Error("mcp-client("+options.ServerName+"): tool registration failed, no tools registered: "+DescribeError(err), nil)
		return nil, NewMcpToolRegistrationError("MCP tool registration failed", err)
	}
	if options.Loader == nil {
		for publicName, entry := range definitions {
			dispose, err := options.Registrar.Register(owner, entry.tool)
			if err != nil {
				return fail(err)
			}
			disposers[publicName] = dispose
		}
	} else {
		offered := map[string]*tools.ToolDefinition{}
		for _, entry := range definitions {
			offered[entry.rawName] = entry.tool
		}
		dispose, err := options.Loader.Publish(offered)
		if err != nil {
			return fail(err)
		}
		disposers[options.Loader.Name] = dispose
	}
	if options.Recovery != nil {
		options.Recovery.Publish(sends)
	}
	return disposers, nil
}

// sendAgain sends a call the server refused for its session once more, on the
// connection that replaces the refused one.
func sendAgain(ctx context.Context, rawName string, refused *McpSessionRefusal, args json.RawMessage, exec *tools.ToolExecution, timeoutMs float64) (json.RawMessage, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	waitCtx, cancel := context.WithTimeout(ctx, durationFromMs(timeoutMs))
	defer cancel()
	sends, err := refused.Replacement(waitCtx)
	if err != nil || sends == nil {
		return nil, refused
	}
	send, ok := sends[rawName]
	if !ok {
		return nil, refused
	}
	return send(ctx, args, exec)
}

// McpToolDefinitionOptions are one upstream MCP tool and its raw-result
// callback.
type McpToolDefinitionOptions struct {
	Name         string
	RawName      string
	Description  string
	InputSchema  json.RawMessage
	OutputSchema any
	TaskRequired bool
	TimeoutMs    float64
	Call         func(ctx context.Context, args json.RawMessage, exec *tools.ToolExecution) (json.RawMessage, error)
}

// CreateMcpToolDefinition adapts one upstream MCP tool to canonical values and
// durable image content. It is the exported form of createMcpToolDefinition for
// in-process providers that produce MCP results without an MCP server: DSH's
// experimental computer-use-cua-driver-native imports the same function from
// this package, and Go has no module-internal import.
func CreateMcpToolDefinition(ctx context.Context, owner cordis.Context, options McpToolDefinitionOptions) (*tools.ToolDefinition, error) {
	return createMcpToolDefinition(ctx, owner, options)
}

// createMcpToolDefinition adapts an upstream MCP tool to canonical values and
// durable image content.
func createMcpToolDefinition(ctx context.Context, owner cordis.Context, options McpToolDefinitionOptions) (*tools.ToolDefinition, error) {
	outputSchema := json.RawMessage(`{}`)
	if schema, err := tools.AssertSupportedJsonSchema(options.OutputSchema); err == nil && schema != nil {
		encoded, marshalErr := json.Marshal(options.OutputSchema)
		if marshalErr == nil {
			outputSchema = encoded
		}
	}
	required := []string{"content"}
	if options.OutputSchema != nil {
		required = append(required, "structuredContent")
	}
	var structuredSchema any = map[string]any{}
	if options.OutputSchema != nil && len(outputSchema) > 0 {
		var decoded any
		if json.Unmarshal(outputSchema, &decoded) == nil {
			structuredSchema = decoded
		}
	}
	canonicalSchema, schemaErr := tools.AssertSupportedJsonSchema(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"content": map[string]any{"type": "array", "items": map[string]any{},
				"description": "MCP content blocks in order. An image block is an Image when the program can read it; otherwise it is the raw MCP block."},
			"structuredContent": structuredSchema,
		},
		"required":             required,
		"additionalProperties": false,
	})
	if schemaErr != nil {
		return nil, schemaErr
	}
	parameters := options.InputSchema
	if len(parameters) == 0 {
		parameters = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	var projections sync.Map // map[*tools.ToolExecution]preparedProjection
	definition := &tools.ToolDefinition{
		ToolSchema: llm.ToolSchema{Name: options.Name, Description: options.Description, Parameters: parameters},
		Output: tools.ToolOutputDefinition{
			Schema: canonicalSchema,
			Render: func(_ json.RawMessage, value json.RawMessage) ([]llm.ContentBlock, error) {
				var result McpResult
				if err := json.Unmarshal(value, &result); err != nil {
					return nil, err
				}
				return []llm.ContentBlock{llm.TextBlock(extractText(result.Content, options.RawName))}, nil
			},
		},
		TimeoutMs: options.TimeoutMs,
	}
	definition.Execute = func(args json.RawMessage, exec *tools.ToolExecution) (any, error) {
		if options.TaskRequired {
			return nil, NewMcpToolError("Tool "+fmt.Sprintf("%q", options.RawName)+" requires task-based execution, which this bridge does not support", CodeUnsupportedTask, nil)
		}
		arguments := args
		if len(arguments) == 0 || (arguments[0] != '{' && arguments[0] != '[') {
			// The model can emit any JSON value; {} lets the server produce a
			// specific "missing required param" error the model can learn from.
			arguments = json.RawMessage(`{}`)
		}
		signal := exec.Signal
		if signal == nil {
			signal = context.Background()
		}
		raw, err := options.Call(signal, arguments, exec)
		if err != nil {
			return nil, err
		}
		var result struct {
			Content           []json.RawMessage `json:"content"`
			StructuredContent json.RawMessage   `json:"structuredContent"`
			IsError           bool              `json:"isError"`
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, NewMcpToolError("Tool "+fmt.Sprintf("%q", options.RawName)+" returned an invalid MCP result: "+err.Error(), CodeInvalidResult, nil)
		}
		text := extractText(result.Content, options.RawName)
		if result.IsError {
			return nil, NewMcpToolError(text, CodeToolError, nil)
		}
		value := map[string]any{"content": contentValues(result.Content)}
		if len(result.StructuredContent) > 0 {
			value["structuredContent"] = json.RawMessage(result.StructuredContent)
		}
		if !containsImage(result.Content) {
			return value, nil
		}
		projected, refs := PrepareImageProjection(signal, owner, exec, result.Content, options.RawName)
		admitted := value
		if refs != nil {
			admitted = map[string]any{"content": admittedContent(result.Content, refs)}
			if len(result.StructuredContent) > 0 {
				admitted["structuredContent"] = json.RawMessage(result.StructuredContent)
			}
		}
		projections.Store(exec, preparedProjection{value: admitted, content: projected})
		return admitted, nil
	}
	definition.ProjectContent = func(exec *tools.ToolExecution, result *tools.ToolExecutionResult) []llm.ContentBlock {
		stored, ok := projections.LoadAndDelete(exec)
		if !ok || result.IsError {
			return nil
		}
		prepared := stored.(preparedProjection)
		if !jsonEqual(result.Value, prepared.value) {
			return nil
		}
		return prepared.content
	}
	return definition, nil
}

// preparedProjection is the async rich projection staged for one exact
// execution.
type preparedProjection struct {
	value   map[string]any
	content []llm.ContentBlock
}

// admittedContent replaces admitted images with their durable reference while
// keeping the canonical block order.
func admittedContent(content []json.RawMessage, refs map[int]attachment.ImageAttachmentRef) []any {
	out := make([]any, 0, len(content))
	for index, raw := range content {
		ref, ok := refs[index]
		if !ok {
			out = append(out, json.RawMessage(raw))
			continue
		}
		var block map[string]any
		if err := json.Unmarshal(raw, &block); err != nil {
			out = append(out, json.RawMessage(raw))
			continue
		}
		block["attachment"] = ref
		encoded, err := json.Marshal(block)
		if err != nil {
			out = append(out, json.RawMessage(raw))
			continue
		}
		out = append(out, json.RawMessage(encoded))
	}
	return out
}

// containsImage reports whether an untrusted MCP content array contains a
// declared image block.
func containsImage(content []json.RawMessage) bool {
	for _, raw := range content {
		var value any
		if json.Unmarshal(raw, &value) != nil {
			continue
		}
		if block, ok := value.(map[string]any); ok && stringField(block, "type", "") == "image" {
			return true
		}
	}
	return false
}

// jsonEqual compares two canonical values through their JSON encoding.
func jsonEqual(value json.RawMessage, other map[string]any) bool {
	otherEncoded, err := json.Marshal(other)
	if err != nil {
		return false
	}
	left, err := canonicalJSON(value)
	if err != nil {
		return false
	}
	right, err := canonicalJSON(otherEncoded)
	if err != nil {
		return false
	}
	return left == right
}

// canonicalJSON encodes a JSON value with sorted object keys.
func canonicalJSON(raw json.RawMessage) (string, error) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// contentValues renders raw MCP blocks as JSON values.
func contentValues(content []json.RawMessage) []any {
	out := make([]any, 0, len(content))
	for _, block := range content {
		out = append(out, json.RawMessage(block))
	}
	if out == nil {
		out = []any{}
	}
	return out
}

// extractText extracts text from an MCP content array into a single string.
func extractText(content []json.RawMessage, toolName string) string {
	blocks := projectContent(content, toolName, nil)
	lines := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if block.Type == llm.BlockText {
			lines = append(lines, block.Text)
		}
	}
	return strings.Join(lines, "\n")
}

// projectContent projects ordered MCP blocks into the core content vocabulary.
// Text-like runs are newline-coalesced; admitted images split those runs at
// their original position.
func projectContent(content []json.RawMessage, toolName string, image func(block map[string]any, index int) *llm.ContentBlock) []llm.ContentBlock {
	projected := []llm.ContentBlock{}
	text := []string{}
	flush := func() {
		if len(text) == 0 {
			return
		}
		projected = append(projected, llm.TextBlock(strings.Join(text, "\n")))
		text = text[:0]
	}
	for index, raw := range content {
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			text = append(text, "[unsupported MCP content block: expected an object]")
			continue
		}
		block, ok := value.(map[string]any)
		if !ok {
			text = append(text, "[unsupported MCP content block: expected an object]")
			continue
		}
		blockType, _ := block["type"].(string)
		switch blockType {
		case "text":
			if textValue, ok := block["text"].(string); ok {
				text = append(text, textValue)
			}
		case "image":
			flush()
			if image != nil {
				if projectedBlock := image(block, index); projectedBlock != nil {
					projected = append(projected, *projectedBlock)
					continue
				}
			}
			text = append(text, imageDiagnostic(block, "this result was not admitted to durable model context"))
		case "resource_link":
			name, hasName := block["name"].(string)
			uri, hasURI := block["uri"].(string)
			if !hasName || !hasURI {
				text = append(text, "[resource link unavailable: the MCP block is missing its name or URI]")
			} else {
				text = append(text, "Resource link: "+name+" ("+uri+")")
			}
		case "audio":
			text = append(text, "[audio result unsupported: "+stringField(block, "mimeType", "unknown media type")+"; raw audio data remains available to programmatic callers]")
		case "resource":
			text = append(text, "[embedded resource unsupported; raw resource data remains available to programmatic callers]")
		default:
			text = append(text, "[unsupported MCP content type: "+blockType+"]")
		}
	}
	flush()
	if len(projected) > 0 {
		return projected
	}
	return []llm.ContentBlock{llm.TextBlock("(" + toolName + " returned no model-visible content)")}
}

// imageDiagnostic is the stable diagnostic text of an image block that was not
// admitted.
func imageDiagnostic(block map[string]any, reason string) string {
	return "[image unavailable: " + stringField(block, "mimeType", "unknown media type") + "; " + reason + "; raw image data remains available to programmatic callers]"
}

func stringField(block map[string]any, key, fallback string) string {
	if value, ok := block[key].(string); ok && value != "" {
		return value
	}
	return fallback
}

// PrepareImageProjection decodes, preflights, and durably saves one MCP
// result's ordered image batch.
func PrepareImageProjection(ctx context.Context, owner cordis.Context, exec *tools.ToolExecution, content []json.RawMessage, toolName string) ([]llm.ContentBlock, map[int]attachment.ImageAttachmentRef) {
	type decoded struct {
		index int
		block map[string]any
		image attachment.SaveImageAttachment
		err   error
	}
	var candidates []decoded
	for index, raw := range content {
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			continue
		}
		block, ok := value.(map[string]any)
		if !ok || stringField(block, "type", "") != "image" {
			continue
		}
		saved, err := decodeImage(block)
		candidates = append(candidates, decoded{index: index, block: block, image: saved, err: err})
	}
	validation := map[int]string{}
	for _, candidate := range candidates {
		if candidate.err != nil {
			validation[candidate.index] = candidate.err.Error()
		}
	}
	if len(validation) > 0 {
		return projectContent(content, toolName, func(block map[string]any, index int) *llm.ContentBlock {
			reason := validation[index]
			if reason == "" {
				reason = "another image in the same result was invalid"
			}
			blockResult := llm.TextBlock(imageDiagnostic(block, reason))
			return &blockResult
		}), nil
	}
	store, err := resolveImageAdmission(ctx, owner, exec)
	if err != nil {
		reason := err.Error()
		return projectContent(content, toolName, func(block map[string]any, _ int) *llm.ContentBlock {
			blockResult := llm.TextBlock(imageDiagnostic(block, reason))
			return &blockResult
		}), nil
	}
	inputs := make([]attachment.SaveImageAttachment, len(candidates))
	for index, candidate := range candidates {
		inputs[index] = candidate.image
	}
	refs, err := store.SaveImages(inputs)
	if err != nil {
		reason := "durable image storage rejected the result"
		if attachment.IsImageAdmissionError(err) {
			reason = "image admission rejected the result: " + err.Error()
		}
		return projectContent(content, toolName, func(block map[string]any, _ int) *llm.ContentBlock {
			blockResult := llm.TextBlock(imageDiagnostic(block, reason))
			return &blockResult
		}), nil
	}
	byIndex := map[int]attachment.ImageAttachmentRef{}
	for offset, candidate := range candidates {
		byIndex[candidate.index] = refs[offset]
	}
	projected := projectContent(content, toolName, func(_ map[string]any, index int) *llm.ContentBlock {
		ref, ok := byIndex[index]
		if !ok {
			return nil
		}
		blockResult := llm.ImageBlock(ref)
		return &blockResult
	})
	return projected, byIndex
}

// decodeImage decodes one projected image without accepting base64 aliases.
func decodeImage(block map[string]any) (attachment.SaveImageAttachment, error) {
	var saved attachment.SaveImageAttachment
	mediaType := stringField(block, "mimeType", "")
	allowed := false
	for _, candidate := range ImageMediaTypes {
		if candidate == mediaType {
			allowed = true
			break
		}
	}
	if !allowed {
		return saved, fmt.Errorf("the declared media type is not PNG, JPEG, WebP, or GIF")
	}
	data, _ := block["data"].(string)
	if !canonicalBase64(data) {
		return saved, fmt.Errorf("the image data is not canonical base64")
	}
	decoded, err := base64.StdEncoding.DecodeString(data)
	if err != nil || base64.StdEncoding.EncodeToString(decoded) != data {
		return saved, fmt.Errorf("the image data is not canonical base64")
	}
	name, _ := block["name"].(string)
	var namePtr *string
	if name != "" {
		namePtr = &name
	}
	return attachment.SaveImageAttachment{Data: decoded, MediaType: attachment.ImageMediaType(mediaType), Name: namePtr}, nil
}

// canonicalBase64 matches canonical RFC 4648 base64, excluding whitespace and
// URL-safe aliases.
func canonicalBase64(value string) bool {
	if value == "" {
		return true
	}
	if len(value)%4 != 0 {
		return false
	}
	for _, char := range value {
		switch {
		case char >= 'A' && char <= 'Z', char >= 'a' && char <= 'z', char >= '0' && char <= '9', char == '+', char == '/', char == '=':
		default:
			return false
		}
	}
	return true
}

// resolveImageAdmission resolves the active model route and durable store for
// an image-bearing result.
func resolveImageAdmission(ctx context.Context, owner cordis.Context, exec *tools.ToolExecution) (attachment.AttachmentStore, error) {
	store, ok := cordis.Get(owner, attachment.Key)
	if !ok || store == nil {
		return nil, fmt.Errorf("no attachment store is mounted")
	}
	provider, model := modelRoute(exec)
	if provider == "" || model == "" {
		return nil, fmt.Errorf("the current model route could not be resolved")
	}
	runtime, ok := cordis.Get(owner, llm.Key)
	if !ok || runtime == nil {
		return nil, fmt.Errorf("the current model route could not be resolved")
	}
	info, err := runtime.ResolveModelInfo(ctx, provider, model)
	if err != nil {
		return nil, fmt.Errorf("the current model route could not be verified")
	}
	imageCapable := false
	for _, modality := range info.InputModalities {
		if modality == llm.ModalityImage {
			imageCapable = true
			break
		}
	}
	if !imageCapable {
		return nil, fmt.Errorf("model %q does not declare image input", model)
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("the tool call was canceled before image storage")
	}
	return store, nil
}

// modelRoute resolves the provider and model of one execution.
func modelRoute(exec *tools.ToolExecution) (string, string) {
	if exec == nil || exec.Agent == nil {
		return "", ""
	}
	if header := exec.Agent.Session().RequestHeader(); header != nil {
		if header.Config.Provider != "" && header.Config.Model != "" {
			return header.Config.Provider, header.Config.Model
		}
	}
	options := exec.Agent.Options()
	if options == nil {
		return "", ""
	}
	return options.Provider, options.Model
}
