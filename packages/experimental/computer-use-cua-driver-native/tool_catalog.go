// Go-only: the tool catalog that Cua Driver's native SDK used to enumerate.
//
// DSH asks the SDK for `listToolsJson()` and registers whatever it returns
// (`cua_driver_native__<rawName>`); the Go replacement owns the same inventory
// locally, because the SDK's Rust core is not part of this build. Names,
// parameter shapes, result shapes and the "one snapshot invalidates earlier
// element tokens" contract follow the guidance the provider itself publishes,
// so the model-visible surface keeps the same vocabulary; the upstream schemas
// are not byte-comparable without the SDK (PARITY §偏差 1).

package computerusecuadrivernative

import (
	"encoding/json"
	"fmt"
)

// ToolNamePrefix is DSH's public prefix (`cua_driver_native__<rawName>`).
const ToolNamePrefix = "cua_driver_native__"

// targetFragment is the element-or-window selector shared by every acting tool.
// DSH's guidance makes `target` and the legacy `pid`/`window_id` alternatives,
// never both.
const targetFragment = `"target":{"type":"object","properties":{"pid":{"type":"integer"},"window_id":{"type":"integer"}},"required":["pid","window_id"],"additionalProperties":false},"pid":{"type":"integer","description":"Legacy window selector: process id."},"window_id":{"type":"integer","description":"Legacy window selector: window id."}`

// catalogTool is one driver tool: its public schema plus the closure that
// produces its MCP result.
type catalogTool struct {
	// Name is the raw driver name; the public name adds ToolNamePrefix.
	Name string
	// Description is the model-facing description.
	Description string
	// InputSchema is the JSON Schema of the arguments.
	InputSchema json.RawMessage
	// OutputSchema is the JSON Schema of `structuredContent`.
	OutputSchema any
}

// Catalog is the driver inventory in registration order (DSH: the order the
// SDK reports, which becomes the tool-definition order of every request).
var Catalog = []catalogTool{
	{
		Name:        "check_permissions",
		Description: "Read the host desktop permissions the driver needs without prompting unless prompt is true. Screenshots, background input and accessibility snapshots may be granted separately.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"boolean","description":"Ask the operating system for missing grants instead of only reading them."}},"additionalProperties":false}`),
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"platform":       map[string]any{"type": "string"},
				"permissions":    map[string]any{"type": "object"},
				"screen_capture": map[string]any{"type": "boolean"},
				"input":          map[string]any{"type": "boolean"},
				"accessibility":  map[string]any{"type": "boolean"},
			},
			"required":             []string{"platform", "permissions"},
			"additionalProperties": false,
		},
	},
	{
		Name:        "list_windows",
		Description: "List desktop windows with their process and window identifiers. Discover the exact app and window before acting on it.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"app":{"type":"string","description":"Only windows owned by an application whose name or bundle identifier contains this text."},"visible":{"type":"boolean","description":"Only visible (true) or hidden (false) windows."}},"additionalProperties":false}`),
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"windows": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
			},
			"required":             []string{"windows"},
			"additionalProperties": false,
		},
	},
	{
		Name:        "get_window_state",
		Description: "Capture a fresh window snapshot: the window screenshot plus its size. A new snapshot of that window invalidates its earlier element tokens.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` + targetFragment + `,"include_image":{"type":"boolean","description":"Include the PNG screenshot in the result (default true)."}},"additionalProperties":false}`),
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pid":       map[string]any{"type": "integer"},
				"window_id": map[string]any{"type": "integer"},
				"title":     map[string]any{"type": "string"},
				"width":     map[string]any{"type": "integer"},
				"height":    map[string]any{"type": "integer"},
				"elements":  map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
			},
			"required":             []string{"pid", "window_id", "width", "height"},
			"additionalProperties": false,
		},
	},
	{
		Name:        "click",
		Description: "Click inside a window. Pass coordinates from a fresh screenshot, or element_token from a fresh snapshot of that same window; do not combine a target with the legacy pid/window_id fields.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` + targetFragment + `,"element_token":{"type":"string","description":"Element token from a fresh snapshot of the same window."},"x":{"type":"number","description":"Window-relative x coordinate."},"y":{"type":"number","description":"Window-relative y coordinate."},"button":{"type":"string","enum":["left","right","middle"],"description":"Pointer button (default left)."},"click_count":{"type":"integer","minimum":1,"description":"Number of clicks (default 1)."}},"additionalProperties":false}`),
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pid":         map[string]any{"type": "integer"},
				"window_id":   map[string]any{"type": "integer"},
				"x":           map[string]any{"type": "number"},
				"y":           map[string]any{"type": "number"},
				"button":      map[string]any{"type": "string"},
				"click_count": map[string]any{"type": "integer"},
				"delivered":   map[string]any{"type": "string"},
			},
			"required":             []string{"pid", "window_id", "x", "y", "button", "click_count", "delivered"},
			"additionalProperties": false,
		},
	},
	{
		Name:        "move_mouse",
		Description: "Move the pointer inside a window without pressing a button.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` + targetFragment + `,"x":{"type":"number","description":"Window-relative x coordinate."},"y":{"type":"number","description":"Window-relative y coordinate."}},"additionalProperties":false}`),
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"x":         map[string]any{"type": "number"},
				"y":         map[string]any{"type": "number"},
				"delivered": map[string]any{"type": "string"},
			},
			"required":             []string{"x", "y", "delivered"},
			"additionalProperties": false,
		},
	},
	{
		Name:        "scroll",
		Description: "Scroll the wheel inside a window by dx/dy wheel steps at a window-relative point.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` + targetFragment + `,"x":{"type":"number","description":"Window-relative x coordinate."},"y":{"type":"number","description":"Window-relative y coordinate."},"dx":{"type":"number","description":"Horizontal wheel steps; positive scrolls right."},"dy":{"type":"number","description":"Vertical wheel steps; positive scrolls down."}},"additionalProperties":false}`),
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"dx":        map[string]any{"type": "number"},
				"dy":        map[string]any{"type": "number"},
				"delivered": map[string]any{"type": "string"},
			},
			"required":             []string{"dx", "dy", "delivered"},
			"additionalProperties": false,
		},
	},
	{
		Name:        "type_text",
		Description: "Type literal text into the selected window.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` + targetFragment + `,"text":{"type":"string","description":"Literal text to type."}},"required":["text"],"additionalProperties":false}`),
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pid":        map[string]any{"type": "integer"},
				"window_id":  map[string]any{"type": "integer"},
				"characters": map[string]any{"type": "integer"},
				"delivered":  map[string]any{"type": "string"},
			},
			"required":             []string{"pid", "window_id", "characters", "delivered"},
			"additionalProperties": false,
		},
	},
	{
		Name:        "key_press",
		Description: "Press one key chord in the selected window, for example [\"ctrl\",\"l\"] or [\"Return\"].",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` + targetFragment + `,"keys":{"type":"array","items":{"type":"string"},"minItems":1,"description":"Key chord: modifiers first, then the key."}},"required":["keys"],"additionalProperties":false}`),
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pid":       map[string]any{"type": "integer"},
				"window_id": map[string]any{"type": "integer"},
				"keys":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"delivered": map[string]any{"type": "string"},
			},
			"required":             []string{"pid", "window_id", "keys", "delivered"},
			"additionalProperties": false,
		},
	},
}

// publicName renders the registered tool name for one raw driver name.
func publicName(rawName string) string { return ToolNamePrefix + rawName }

// validateCatalog applies DSH's catalog rules: the public name must fit the
// protocol function-name alphabet, and a raw name may appear once.
func validateCatalog(tools []catalogTool) error {
	seen := make(map[string]bool, len(tools))
	for _, tool := range tools {
		name := publicName(tool.Name)
		if !toolNamePattern.MatchString(name) {
			return fmt.Errorf("Cua Driver tool %q exceeds the supported function-name format", tool.Name)
		}
		if seen[name] {
			return fmt.Errorf("Cua Driver listed tool %q more than once", tool.Name)
		}
		seen[name] = true
	}
	return nil
}
