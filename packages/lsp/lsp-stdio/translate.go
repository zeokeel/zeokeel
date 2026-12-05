// Port of DSH packages/lsp/lsp-stdio/src/translate.ts.
//
// Pure protocol translation for the local host: what the server's
// capabilities allow, and how its `Location`/`LocationLink`/`Hover` payloads
// normalize into the seam's closed result unions. No I/O or process state.

package lspstdio

import (
	"fmt"
	"math"
	"strings"

	"github.com/zeokeel/zeokeel/packages/lsp/lsp"
)

// RequestMethod is the `textDocument/*` request method for each operation.
func RequestMethod(operation lsp.LspOperation) string {
	switch operation {
	case lsp.GoToDefinition:
		return "textDocument/definition"
	case lsp.FindReferences:
		return "textDocument/references"
	case lsp.GoToImplementation:
		return "textDocument/implementation"
	case lsp.Hover:
		return "textDocument/hover"
	}
	panic(fmt.Sprintf("requestMethod: unexpected value %q", string(operation)))
}

// capabilityValue is the `ServerCapabilities` provider field backing each operation.
func capabilityValue(capabilities WireServerCapabilities, operation lsp.LspOperation) (any, bool) {
	var key string
	switch operation {
	case lsp.GoToDefinition:
		key = "definitionProvider"
	case lsp.FindReferences:
		key = "referencesProvider"
	case lsp.GoToImplementation:
		key = "implementationProvider"
	case lsp.Hover:
		key = "hoverProvider"
	default:
		panic(fmt.Sprintf("capabilityValue: unexpected value %q", string(operation)))
	}
	value, ok := capabilities[key]
	return value, ok
}

// SupportsOperation reports whether the server advertises the operation: the
// provider slot is `true` or an options object (not `false`/absent).
func SupportsOperation(capabilities WireServerCapabilities, operation lsp.LspOperation) bool {
	value, ok := capabilityValue(capabilities, operation)
	if !ok {
		return false
	}
	if b, isBool := value.(bool); isBool {
		return b
	}
	return true
}

// SupportsTransientOpen reports whether a `textDocumentSync` value permits
// the transient `didOpen`/`didClose` this host relies on. The legacy enum form
// implies open/close for Full/Incremental; the options form requires an
// explicit `openClose: true`. present=false is an absent capability.
func SupportsTransientOpen(sync any, present bool) bool {
	if !present {
		return false
	}
	switch v := sync.(type) {
	case float64:
		return v == 1 || v == 2
	case int:
		return v == 1 || v == 2
	case map[string]any:
		return v["openClose"] == true
	}
	return false
}

// NegotiatePositionEncoding normalizes the negotiated position encoding. An
// omitted encoding defaults to `utf-16`; any other value fails with
// `LSP_UNSUPPORTED_ENCODING`.
func NegotiatePositionEncoding(encoding any, present bool) (string, error) {
	if !present || encoding == "utf-16" {
		return "utf-16", nil
	}
	return "", lsp.NewLspError(
		fmt.Sprintf("server negotiated unsupported position encoding \"%s\"; this host requires utf-16", jsString(encoding)),
		"LSP_UNSUPPORTED_ENCODING", nil)
}

// InitializeCapabilities reads the server capabilities from an untrusted
// `initialize` result.
func InitializeCapabilities(result any) (WireServerCapabilities, error) {
	record, ok := result.(map[string]any)
	if !ok {
		return nil, malformedResponse("LSP initialize result was not an object")
	}
	capabilities, ok := record["capabilities"].(map[string]any)
	if !ok {
		return nil, malformedResponse("LSP initialize result had no capabilities object")
	}
	return capabilities, nil
}

// toRange converts a structurally validated wire range.
func toRange(value any) lsp.LspRange {
	r := value.(map[string]any)
	return lsp.LspRange{Start: toPosition(r["start"]), End: toPosition(r["end"])}
}

func toPosition(value any) lsp.LspPosition {
	p := value.(map[string]any)
	return lsp.LspPosition{Line: int(p["line"].(float64)), Character: int(p["character"].(float64))}
}

func isLocationLink(value map[string]any) bool {
	_, ok := value["targetUri"].(string)
	return ok && isRange(value["targetSelectionRange"])
}

func isLocation(value map[string]any) bool {
	_, ok := value["uri"].(string)
	return ok && isRange(value["range"])
}

func isRange(value any) bool {
	r, ok := value.(map[string]any)
	return ok && isPosition(r["start"]) && isPosition(r["end"])
}

func isPosition(value any) bool {
	p, ok := value.(map[string]any)
	return ok && isProtocolCoordinate(p["line"]) && isProtocolCoordinate(p["character"])
}

func isProtocolCoordinate(value any) bool {
	n, ok := value.(float64)
	return ok && n == math.Trunc(n) && !math.IsInf(n, 0) && n >= 0
}

// NormalizeLocations normalizes a navigation result (`Location`,
// `Location[]`, `LocationLink[]`, or `null`) to the seam's locations. An
// absent result (undefined) or malformed entry fails with
// `LSP_MALFORMED_RESPONSE`.
func NormalizeLocations(payload any) ([]lsp.LspLocation, error) {
	if payload == nil {
		return []lsp.LspLocation{}, nil
	}
	if payload == undefined {
		return nil, malformedResponse("LSP navigation result was missing")
	}
	elements, isArray := payload.([]any)
	if !isArray {
		elements = []any{payload}
	}
	locations := []lsp.LspLocation{}
	for _, element := range elements {
		record, ok := element.(map[string]any)
		if !ok {
			return nil, malformedResponse("LSP navigation result contained a non-object entry")
		}
		switch {
		case isLocationLink(record):
			locations = append(locations, lsp.LspLocation{URI: record["targetUri"].(string), Range: toRange(record["targetSelectionRange"])})
		case isLocation(record):
			locations = append(locations, lsp.LspLocation{URI: record["uri"].(string), Range: toRange(record["range"])})
		default:
			return nil, malformedResponse("LSP navigation result contained neither a Location nor a LocationLink")
		}
	}
	return locations, nil
}

// renderMarkedString renders one validated MarkedString.
func renderMarkedString(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	record := value.(map[string]any)
	return "```" + record["language"].(string) + "\n" + record["value"].(string) + "\n```"
}

// NormalizeHover normalizes a `Hover` (or `null`) to the seam's hover; it
// returns nil when there is no content.
func NormalizeHover(payload any) (*lsp.LspHover, error) {
	if payload == nil {
		return nil, nil
	}
	if payload == undefined {
		return nil, malformedResponse("LSP hover result was missing")
	}
	hover, ok := payload.(map[string]any)
	if !ok {
		// JS `typeof payload !== 'object'`: an array is an object there, with no contents.
		if _, isArray := payload.([]any); !isArray {
			return nil, malformedResponse("LSP hover result was not an object")
		}
		hover = map[string]any{}
	}
	contentsValue, present := hover["contents"]
	if !present {
		contentsValue = undefined
	}
	contents, err := renderHoverContents(contentsValue)
	if err != nil {
		return nil, err
	}
	if contents == "" {
		return nil, nil
	}
	rangeValue, hasRange := hover["range"]
	if !hasRange {
		return &lsp.LspHover{Contents: contents}, nil
	}
	if !isRange(rangeValue) {
		return nil, malformedResponse("LSP hover result contained a malformed range")
	}
	r := toRange(rangeValue)
	return &lsp.LspHover{Contents: contents, Range: &r}, nil
}

func renderHoverContents(contents any) (string, error) {
	if contents == nil || contents == undefined {
		return "", malformedResponse("LSP hover result had no contents")
	}
	if s, ok := contents.(string); ok {
		return s, nil
	}
	if list, ok := contents.([]any); ok {
		parts := make([]string, 0, len(list))
		for _, value := range list {
			if !isMarkedString(value) {
				return "", malformedResponse("LSP hover contents contained a malformed MarkedString")
			}
			parts = append(parts, renderMarkedString(value))
		}
		return strings.Join(parts, "\n\n"), nil
	}
	record, ok := contents.(map[string]any)
	if !ok {
		return "", malformedResponse("LSP hover contents were not MarkupContent, MarkedString, or an array")
	}
	if kind := record["kind"]; kind == "markdown" || kind == "plaintext" {
		value, ok := record["value"].(string)
		if !ok {
			return "", malformedResponse("LSP hover MarkupContent value was not a string")
		}
		return value, nil
	}
	if isMarkedString(record) {
		return renderMarkedString(record), nil
	}
	return "", malformedResponse("LSP hover contents were not MarkupContent, MarkedString, or an array")
}

func isMarkedString(value any) bool {
	if _, ok := value.(string); ok {
		return true
	}
	record, ok := value.(map[string]any)
	if !ok {
		return false
	}
	_, hasLanguage := record["language"].(string)
	_, hasValue := record["value"].(string)
	return hasLanguage && hasValue
}

// jsString is JS String(value) for a decoded JSON value.
func jsString(value any) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case string:
		return v
	case float64:
		if v == math.Trunc(v) && math.Abs(v) < 1e21 {
			return fmt.Sprintf("%d", int64(v))
		}
		return fmt.Sprintf("%v", v)
	case bool:
		if v {
			return "true"
		}
		return "false"
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			if item != nil {
				parts[i] = jsString(item)
			}
		}
		return strings.Join(parts, ",")
	case map[string]any:
		return "[object Object]"
	}
	return fmt.Sprint(value)
}

// malformedResponse is the stable structured error for malformed server result payloads.
func malformedResponse(message string) *lsp.LspError {
	return lsp.NewLspError(message, "LSP_MALFORMED_RESPONSE", nil)
}
