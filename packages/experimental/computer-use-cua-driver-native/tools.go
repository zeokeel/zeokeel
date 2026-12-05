// Go-only: tool semantics above the platform base (the half Cua Driver's SDK
// implemented for DSH).
//
// Every tool returns one MCP result object (`{content, structuredContent}`);
// the shared MCP result adapter turns it into canonical text, structured output
// and durable image references. Argument and target resolution, coordinate
// mapping and error classification live here and are tested with a fake
// backend.

package computerusecuadrivernative

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// driver owns one platform backend and answers the catalog's calls.
type driver struct {
	backend  Backend
	rawNames map[string]bool
}

// newDriver builds the driver over one backend.
func newDriver(backend Backend) *driver {
	names := make(map[string]bool, len(Catalog))
	for _, tool := range Catalog {
		names[tool.Name] = true
	}
	return &driver{backend: backend, rawNames: names}
}

// lists reports whether rawName is part of this driver's catalog.
func (d *driver) lists(rawName string) bool { return d.rawNames[rawName] }

// call runs one tool and returns its MCP result object.
func (d *driver) call(ctx context.Context, rawName string, args json.RawMessage) (any, error) {
	arguments, err := parseArguments(args)
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	switch rawName {
	case "check_permissions":
		return d.checkPermissions(ctx, arguments)
	case "list_windows":
		return d.listWindows(ctx, arguments)
	case "get_window_state":
		return d.getWindowState(ctx, arguments)
	case "click":
		return d.click(ctx, arguments)
	case "move_mouse":
		return d.moveMouse(ctx, arguments)
	case "scroll":
		return d.scroll(ctx, arguments)
	case "type_text":
		return d.typeText(ctx, arguments)
	case "key_press":
		return d.keyPress(ctx, arguments)
	}
	return nil, NewCuaDriverError(fmt.Sprintf("Cua Driver tool %q is not part of this driver", rawName), CodeDriverFailed, nil)
}

// arguments is one parsed argument object; decoding stays lazy so each tool
// reports its own field errors.
type arguments map[string]json.RawMessage

// parseArguments decodes the argument object; `null` and empty are `{}`.
func parseArguments(raw json.RawMessage) (arguments, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return arguments{}, nil
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, fmt.Errorf("arguments must be a JSON object: %w", err)
	}
	if decoded == nil {
		return arguments{}, nil
	}
	return decoded, nil
}

// has reports whether the key is present and not null.
func (a arguments) has(key string) bool {
	raw, ok := a[key]
	if !ok {
		return false
	}
	return strings.TrimSpace(string(raw)) != "null"
}

// text decodes one string field.
func (a arguments) text(key string) (string, bool, error) {
	if !a.has(key) {
		return "", false, nil
	}
	var value string
	if err := json.Unmarshal(a[key], &value); err != nil {
		return "", false, fmt.Errorf("%s must be a string", key)
	}
	return value, true, nil
}

// number decodes one numeric field.
func (a arguments) number(key string) (float64, bool, error) {
	if !a.has(key) {
		return 0, false, nil
	}
	var value float64
	if err := json.Unmarshal(a[key], &value); err != nil {
		return 0, false, fmt.Errorf("%s must be a number", key)
	}
	return value, true, nil
}

// integer decodes one integral field.
func (a arguments) integer(key string) (int, bool, error) {
	value, present, err := a.number(key)
	if err != nil || !present {
		return 0, present, err
	}
	if value != float64(int(value)) {
		return 0, false, fmt.Errorf("%s must be an integer", key)
	}
	return int(value), true, nil
}

// boolean decodes one boolean field.
func (a arguments) boolean(key string) (bool, bool, error) {
	if !a.has(key) {
		return false, false, nil
	}
	var value bool
	if err := json.Unmarshal(a[key], &value); err != nil {
		return false, false, fmt.Errorf("%s must be a boolean", key)
	}
	return value, true, nil
}

// texts decodes one string array field.
func (a arguments) texts(key string) ([]string, bool, error) {
	if !a.has(key) {
		return nil, false, nil
	}
	var value []string
	if err := json.Unmarshal(a[key], &value); err != nil {
		return nil, false, fmt.Errorf("%s must be an array of strings", key)
	}
	return value, true, nil
}

// required rejects a missing field with the tool argument name.
func (a arguments) required(key string) error {
	if !a.has(key) {
		return fmt.Errorf("%s is required", key)
	}
	return nil
}

// target resolves the window selector: either `target` or the legacy
// `pid`/`window_id` pair, never both (the provider guidance states the same
// rule).
func (a arguments) target() (WindowRef, error) {
	hasTarget := a.has("target")
	hasPID := a.has("pid")
	hasWindow := a.has("window_id")
	if hasTarget && (hasPID || hasWindow) {
		return WindowRef{}, fmt.Errorf("select either target or the legacy pid/window_id fields; do not combine them")
	}
	if hasTarget {
		var target struct {
			PID      *int    `json:"pid"`
			WindowID *uint64 `json:"window_id"`
		}
		if err := json.Unmarshal(a["target"], &target); err != nil {
			return WindowRef{}, fmt.Errorf("target must be an object with pid and window_id")
		}
		if target.PID == nil || target.WindowID == nil {
			return WindowRef{}, fmt.Errorf("target must carry both pid and window_id")
		}
		return WindowRef{PID: *target.PID, WindowID: *target.WindowID}, nil
	}
	if !hasPID && !hasWindow {
		return WindowRef{}, fmt.Errorf("window target is missing: pass a target window or the legacy pid/window_id fields")
	}
	if !hasPID || !hasWindow {
		return WindowRef{}, fmt.Errorf("the legacy window selector needs both pid and window_id")
	}
	pid, _, err := a.integer("pid")
	if err != nil {
		return WindowRef{}, err
	}
	window, _, err := a.integer("window_id")
	if err != nil {
		return WindowRef{}, err
	}
	if pid < 0 || window < 0 {
		return WindowRef{}, fmt.Errorf("pid and window_id must not be negative")
	}
	return WindowRef{PID: pid, WindowID: uint64(window)}, nil
}

// point reads the window-relative coordinates a pointer tool needs.
func (a arguments) point() (Point, error) {
	if err := a.required("x"); err != nil {
		return Point{}, err
	}
	if err := a.required("y"); err != nil {
		return Point{}, err
	}
	x, _, err := a.number("x")
	if err != nil {
		return Point{}, err
	}
	y, _, err := a.number("y")
	if err != nil {
		return Point{}, err
	}
	return Point{X: x, Y: y}, nil
}

// elementToken rejects the accessibility path this host cannot provide.
func (a arguments) elementToken() error {
	token, present, err := a.text("element_token")
	if err != nil {
		return err
	}
	if present && token != "" {
		return &FacilityUnavailable{Facility: "accessibility element tokens are not provided by this host; use coordinates from get_window_state"}
	}
	return nil
}

// mcpResult builds one MCP result object. image is the optional PNG bytes that
// the shared adapter admits as a durable attachment.
func mcpResult(text string, image []byte, structured map[string]any) map[string]any {
	content := []any{map[string]any{"type": "text", "text": text}}
	if len(image) > 0 {
		content = append(content, map[string]any{
			"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(image),
		})
	}
	result := map[string]any{"content": content}
	if structured != nil {
		result["structuredContent"] = structured
	}
	return result
}

// checkPermissions reports the host desktop grants.
func (d *driver) checkPermissions(ctx context.Context, arguments arguments) (any, error) {
	prompt, _, err := arguments.boolean("prompt")
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	permissions, err := d.backend.Permissions(ctx, prompt)
	if err != nil {
		return nil, classify(err)
	}
	text := describePermissions(permissions)
	return mcpResult(text, nil, map[string]any{
		"platform":       permissions.Platform,
		"screen_capture": permissions.ScreenCapture,
		"input":          permissions.Input,
		"accessibility":  permissions.Accessibility,
		"permissions": map[string]any{
			"screen_capture": permissions.ScreenCapture,
			"input":          permissions.Input,
			"accessibility":  permissions.Accessibility,
		},
	}), nil
}

// describePermissions renders the human-readable permission summary.
func describePermissions(permissions Permissions) string {
	state := func(granted bool) string {
		if granted {
			return "granted"
		}
		return "not granted"
	}
	summary := fmt.Sprintf("Desktop permissions on %s: screen capture %s, input %s, accessibility %s.",
		permissions.Platform, state(permissions.ScreenCapture), state(permissions.Input), state(permissions.Accessibility))
	if permissions.Detail != "" {
		summary += " " + permissions.Detail
	}
	return summary
}

// listWindows lists the selected windows.
func (d *driver) listWindows(ctx context.Context, arguments arguments) (any, error) {
	app, _, err := arguments.text("app")
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	visible, present, err := arguments.boolean("visible")
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	filter := WindowFilter{App: app}
	if present {
		filter.Visible = &visible
	}
	windows, err := d.backend.Windows(ctx, filter)
	if err != nil {
		return nil, classify(err)
	}
	entries := make([]any, 0, len(windows))
	lines := make([]string, 0, len(windows))
	for _, window := range windows {
		entries = append(entries, map[string]any{
			"pid":       window.PID,
			"window_id": window.WindowID,
			"app":       window.App,
			"title":     window.Title,
			"bounds": map[string]any{
				"x": window.Bounds.X, "y": window.Bounds.Y,
				"width": window.Bounds.Width, "height": window.Bounds.Height,
			},
		})
		lines = append(lines, fmt.Sprintf("%s [pid %d window %d] %s", window.App, window.PID, window.WindowID, window.Title))
	}
	text := "No matching windows."
	if len(lines) > 0 {
		text = strings.Join(lines, "\n")
	}
	return mcpResult(text, nil, map[string]any{"windows": entries}), nil
}

// getWindowState captures one fresh window snapshot.
func (d *driver) getWindowState(ctx context.Context, arguments arguments) (any, error) {
	target, err := arguments.target()
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	includeImage, present, err := arguments.boolean("include_image")
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	capture, err := d.backend.Capture(ctx, target)
	if err != nil {
		return nil, classify(err)
	}
	text := fmt.Sprintf("Window %d:%d %q (%dx%d)", target.PID, target.WindowID, capture.Title, capture.Width, capture.Height)
	var image []byte
	if !present || includeImage {
		image = capture.PNG
	}
	// This host has no accessibility snapshot: `elements` stays empty and click
	// reports facility_unavailable for element tokens.
	return mcpResult(text, image, map[string]any{
		"pid":       target.PID,
		"window_id": target.WindowID,
		"title":     capture.Title,
		"width":     capture.Width,
		"height":    capture.Height,
		"elements":  []any{},
	}), nil
}

// click delivers one pointer click.
func (d *driver) click(ctx context.Context, arguments arguments) (any, error) {
	target, err := arguments.target()
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	if err := arguments.elementToken(); err != nil {
		return nil, classify(err)
	}
	at, err := arguments.point()
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	button, present, err := arguments.text("button")
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	if !present || button == "" {
		button = string(ButtonLeft)
	}
	switch Button(button) {
	case ButtonLeft, ButtonRight, ButtonMiddle:
	default:
		return nil, NewCuaDriverError(`button must be "left", "right" or "middle"`, CodeDriverFailed, nil)
	}
	count, present, err := arguments.integer("click_count")
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	if !present || count == 0 {
		count = 1
	}
	if count < 1 {
		return nil, NewCuaDriverError("click_count must be at least 1", CodeDriverFailed, nil)
	}
	if err := d.backend.Click(ctx, target, at, Button(button), count); err != nil {
		return nil, classify(err)
	}
	delivered := d.backend.Delivery()
	text := fmt.Sprintf("Clicked %s at (%s, %s) in window %d:%d.", button, formatNumber(at.X), formatNumber(at.Y), target.PID, target.WindowID)
	if count > 1 {
		text = fmt.Sprintf("Clicked %s %d times at (%s, %s) in window %d:%d.", button, count, formatNumber(at.X), formatNumber(at.Y), target.PID, target.WindowID)
	}
	return mcpResult(text, nil, map[string]any{
		"pid": target.PID, "window_id": target.WindowID,
		"x": at.X, "y": at.Y, "button": button, "click_count": count, "delivered": delivered,
	}), nil
}

// moveMouse moves the pointer.
func (d *driver) moveMouse(ctx context.Context, arguments arguments) (any, error) {
	target, err := arguments.target()
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	at, err := arguments.point()
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	if err := d.backend.Move(ctx, target, at); err != nil {
		return nil, classify(err)
	}
	text := fmt.Sprintf("Moved the pointer to (%s, %s) in window %d:%d.", formatNumber(at.X), formatNumber(at.Y), target.PID, target.WindowID)
	return mcpResult(text, nil, map[string]any{
		"x": at.X, "y": at.Y, "delivered": d.backend.Delivery(),
	}), nil
}

// scroll delivers wheel steps.
func (d *driver) scroll(ctx context.Context, arguments arguments) (any, error) {
	target, err := arguments.target()
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	at, err := arguments.point()
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	dx, _, err := arguments.number("dx")
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	dy, _, err := arguments.number("dy")
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	if dx == 0 && dy == 0 {
		return nil, NewCuaDriverError("scroll needs a non-zero dx or dy", CodeDriverFailed, nil)
	}
	if err := d.backend.Scroll(ctx, target, at, dx, dy); err != nil {
		return nil, classify(err)
	}
	text := fmt.Sprintf("Scrolled by (%s, %s) at (%s, %s) in window %d:%d.",
		formatNumber(dx), formatNumber(dy), formatNumber(at.X), formatNumber(at.Y), target.PID, target.WindowID)
	return mcpResult(text, nil, map[string]any{
		"dx": dx, "dy": dy, "delivered": d.backend.Delivery(),
	}), nil
}

// typeText types literal text.
func (d *driver) typeText(ctx context.Context, arguments arguments) (any, error) {
	target, err := arguments.target()
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	if err := arguments.required("text"); err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	text, _, err := arguments.text("text")
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	if err := d.backend.Type(ctx, target, text); err != nil {
		return nil, classify(err)
	}
	summary := fmt.Sprintf("Typed %d characters into window %d:%d.", len([]rune(text)), target.PID, target.WindowID)
	return mcpResult(summary, nil, map[string]any{
		"pid": target.PID, "window_id": target.WindowID,
		"characters": len([]rune(text)), "delivered": d.backend.Delivery(),
	}), nil
}

// keyPress presses one key chord.
func (d *driver) keyPress(ctx context.Context, arguments arguments) (any, error) {
	target, err := arguments.target()
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	keys, present, err := arguments.texts("keys")
	if err != nil {
		return nil, NewCuaDriverError(err.Error(), CodeDriverFailed, err)
	}
	if !present || len(keys) == 0 {
		return nil, NewCuaDriverError("keys must list at least one key", CodeDriverFailed, nil)
	}
	if err := d.backend.Key(ctx, target, keys); err != nil {
		return nil, classify(err)
	}
	text := fmt.Sprintf("Pressed %s in window %d:%d.", strings.Join(keys, "+"), target.PID, target.WindowID)
	return mcpResult(text, nil, map[string]any{
		"pid": target.PID, "window_id": target.WindowID,
		"keys": keys, "delivered": d.backend.Delivery(),
	}), nil
}

// classify maps one backend failure to DSH's failure classes: platform/build
// limitations keep their own type so the model sees the actionable text, a
// canceled call propagates its cause unchanged (the pipeline records ABORTED),
// and every other backend error is CUA_DRIVER_FAILED with the driver's message.
func classify(err error) error {
	if err == nil {
		return nil
	}
	if IsUnavailable(err) || IsFacilityUnavailable(err) {
		return err
	}
	if contextCause := canceledCause(err); contextCause != nil {
		return contextCause
	}
	return NewCuaDriverError(err.Error(), CodeDriverFailed, err)
}

// canceledCause reports the cancellation a backend error stands for, if any.
func canceledCause(err error) error {
	if err == nil {
		return nil
	}
	if IsCancellation(err) {
		return err
	}
	return nil
}

// formatNumber renders a coordinate the way JavaScript prints a number.
func formatNumber(value float64) string {
	if value == float64(int64(value)) {
		return fmt.Sprintf("%d", int64(value))
	}
	return fmt.Sprintf("%g", value)
}
