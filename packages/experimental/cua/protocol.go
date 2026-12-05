// Port of DSH packages/experimental/cua/src/protocol.ts.
//
// JSON validation shared by model tool admission and the native object
// facade.

package cua

var (
	pWindowID        = zStr().Min(1)
	pPixelDimension  = zNum().Int().Positive().Max(4294967295)
	pPoint           = zNum().Nonnegative()
	pRelativePoint   = zNum().Int().Min(0).Max(999)
	pTraversalLimit  = zNum().Min(1).MultipleOf(1)
	pNativeTraversal = zObject(
		"maxElements", zNum().Int().Min(1).Max(10000),
		"maxDepth", zNum().Int().Min(1).Max(100),
	).Strict()
	pApp         = []any{"appHandle", zStr().Min(1)}
	pMouseButton = zEnum("left", "right", "middle")
	pPointer     = []any{
		"mouseButton", zOptional(pMouseButton),
		"modifiers", zOptional(zArray(zEnum("command", "control", "ctrl", "option", "alt", "shift", "win", "fn"))),
	}
	pClick = concat(pPointer,
		"clickCount", zOptional(zUnion(zLit(1), zLit(2))),
		"holdMs", zOptional(zNum().Int().Nonnegative()).Describe("Milliseconds between each mouse press and release; omitted for an ordinary click."),
	)
	pWindow    = concat(pApp, "windowId", pWindowID)
	pJSONValue = zJSON()
	// ElementID is the provider-issued element reference from an
	// accessibility observation (DSH `elementId`).
	ElementID = zStr().Min(1).Describe("Opaque string defined by the platform provider, valid for at least the lifetime of one snapshot.")
	pSnapshot = concat(pApp, "windowId", zOptional(pWindowID), "snapshotId", zStr().Min(1), "elementId", ElementID)
	pCoord    = concat(pWindow, "snapshotId", zOptional(zStr().Min(1)), "x", pPoint, "y", pPoint)
	pAbsolute = concat(pCoord, "relative", zOptional(zLit(false)).Describe("Omitted or false uses pixels in the latest screenshot returned by this tool."))
	pRelative = withFields(pCoord,
		"relative", zLit(true).Describe("Use integer thousandths of the window width and height, from 0 to 999."),
		"x", pRelativePoint, "y", pRelativePoint)
	pBounds = zObject("x", zNum(), "y", zNum(), "width", zNum().Nonnegative(), "height", zNum().Nonnegative())
	// imageBase64 rejects non-canonical image data by exact re-encoding.
	pImageBase64 = zStr().Min(1).Refine(func(value string) string {
		if canonicalBase64(value) {
			return ""
		}
		return "Expected canonical base64 image data"
	})
	pSystemInputOption = []any{
		"useSystemInput", zOptional(zBool()).Describe("True sends system keyboard or mouse input and presses any requested keyboard modifiers. Omitted or false uses the provider default."),
	}
)

// concat appends pairs to a copied shape.
func concat(shape []any, pairs ...any) []any {
	return append(append([]any(nil), shape...), pairs...)
}

// withFields is a JS object spread: later keys replace earlier values in
// place.
func withFields(shape []any, pairs ...any) []any {
	out := append([]any(nil), shape...)
	for i := 0; i+1 < len(pairs); i += 2 {
		replaced := false
		for n := 0; n+1 < len(out); n += 2 {
			if out[n] == pairs[i] {
				out[n+1] = pairs[i+1]
				replaced = true
			}
		}
		if !replaced {
			out = append(out, pairs[i], pairs[i+1])
		}
	}
	return out
}

func operation(method string, params ...any) *zObjectSchema {
	return zObject("method", zLit(method), "params", zObject(params...).Strict()).Strict()
}

func operationOf(method string, params zodSchema) *zObjectSchema {
	return zObject("method", zLit(method), "params", params).Strict()
}

// MouseMoveTargets are the shared hover target variants; providers may add
// options without replacing a target or its coordinate mode.
var MouseMoveTargets = []*zObjectSchema{
	zObject(pSnapshot...).Strict(), zObject(pAbsolute...).Strict(), zObject(pRelative...).Strict(),
}

var dragTargets = []*zObjectSchema{
	zObject(concat(concat(pWindow, pPointer...), "snapshotId", zOptional(zStr().Min(1)), "relative", zOptional(zLit(false)),
		"fromX", pPoint, "fromY", pPoint, "toX", pPoint, "toY", pPoint)...).Strict(),
	zObject(concat(concat(pWindow, pPointer...), "snapshotId", zOptional(zStr().Min(1)),
		"relative", zLit(true).Describe("Use integer thousandths of the window width and height, from 0 to 999."),
		"fromX", pRelativePoint, "fromY", pRelativePoint, "toX", pRelativePoint, "toY", pRelativePoint)...).Strict(),
}

func extendAll(targets []*zObjectSchema, input []any) []zodSchema {
	out := make([]zodSchema, len(targets))
	for i, target := range targets {
		out[i] = target.Extend(input...)
	}
	return out
}

func requestSchema(input []any) *zDiscriminated {
	toggle := zObject(concat(pWindow, "mouseButton", pMouseButton, "direction", zEnum("down", "up"))...).Strict()
	deltas := []any{"deltaLinesX", zNum().Int().Min(-10).Max(10), "deltaLinesY", zNum().Int().Min(-10).Max(10)}
	return zDiscriminatedUnion("method",
		operation("getCapabilities"), operation("listApps"),
		operation("findApps", "query", zNullable(zStr())),
		operation("getApp", "selector", zStr().Min(1)),
		operation("launchApp", pApp...),
		operation("activate", pApp...),
		operation("show", concat(pApp, "windowId", zOptional(pWindowID))...),
		operation("listWindows", pApp...),
		operation("getState", concat(pApp, "windowId", zOptional(pWindowID),
			"includeMenus", zOptional(zBool()).Describe("Expand menu contents; omitted or false shows menu-bar entries only."),
			"details", zOptional(zBool()).Describe("Include identifiers, global native bounds and complete action names."),
			"showDiff", zOptional(zBool()).Describe("Request changes since the previous comparable tree. Omit or pass false to request the full tree."),
			"maxElements", zOptional(pTraversalLimit).Describe("Maximum nodes to visit on this read. Omission uses the provider setting."),
			"maxDepth", zOptional(pTraversalLimit).Describe("Maximum depth to traverse on this read. Omission uses the provider setting."),
		)...),
		operation("listActions", pSnapshot...),
		operation("getActionSchema", "action", zStr().Min(1)),
		operation("performAction", concat(pSnapshot, "action", zStr().Min(1), "argument", zOptional(pJSONValue))...),
		operation("invoke", pSnapshot...),
		operationOf("toggleMouse", toggle.Extend(input...)),
		operationOf("mouseMove", zUnion(extendAll(MouseMoveTargets, input)...)),
		operationOf("click", zUnion(
			zObject(concat(concat(pSnapshot, pClick...), input...)...).Strict(),
			zObject(concat(concat(pAbsolute, pClick...), input...)...).Strict(),
			zObject(concat(concat(pRelative, pClick...), input...)...).Strict(),
		)),
		operation("setValue", concat(pSnapshot, "value", pJSONValue)...),
		operation("selectText", concat(pSnapshot, "text", zStr().Min(1), "prefix", zOptional(zStr()), "suffix", zOptional(zStr()),
			"selectionType", zOptional(zEnum("text", "cursor_before", "cursor_after")))...),
		operation("typeText", concat(pApp, "windowId", zOptional(pWindowID), "text", zStr())...),
		operation("paste", concat(pApp, "windowId", zOptional(pWindowID), "text", zStr(), "format", zOptional(zEnum("text", "html")))...),
		operation("pressKey", concat(concat(pApp, input...), "windowId", zOptional(pWindowID), "key", zStr().Min(1), "modifiers", zOptional(zArray(zStr())))...),
		operation("sendKeyEvent", concat(concat(pApp, input...), "windowId", zOptional(pWindowID), "key", zStr().Min(1), "direction", zEnum("down", "up"))...),
		operationOf("scroll", zUnion(
			zObject(concat(pAbsolute, deltas...)...).Strict(),
			zObject(concat(pRelative, deltas...)...).Strict(),
		)),
		operationOf("drag", zUnion(extendAll(dragTargets, input)...)),
		operation("screenshot", pWindow...),
	)
}

var (
	// Request admits portable operations for providers without explicit
	// system-input selection.
	Request = requestSchema(nil)
	// SystemInputRequest admits operations for providers supporting explicit
	// system mouse input and keyboard modifiers.
	SystemInputRequest = requestSchema(pSystemInputOption)
)

// NativeResourceParameters are the native resource fields supplied or
// completed by the Host before dispatch.
var NativeResourceParameters = map[string]*zObjectSchema{
	"getState": pNativeTraversal,
	"drag":     zObject("durationMs", zNum().Int().Min(1).Max(5000), "steps", zNum().Int().Min(1).Max(240)).Strict(),
	"paste": zObject(concat([]any{"maxClipboardBytes", zNum().Int().Min(1024), "pasteReadTimeoutMs", zNum().Int().Min(1).Max(2147483647)},
		pNativeTraversal.Shape()...)...).Strict(),
	"findApps": zObject("maxAppMatches", zNum().Int().Min(1).Max(1000)).Strict(),
}

// nativeResourceOrder is NativeResourceParameters' declaration order.
var nativeResourceOrder = []string{"getState", "drag", "paste", "findApps"}

var permissionName = zEnum("accessibility", "screenRecording")

// NativeOnlyOperations are native permission, application-icon, and
// held-input operations; absent from model arguments.
var NativeOnlyOperations = []*zObjectSchema{
	operation("permissionStatus"),
	operation("applicationIcons", "paths", zArray(zStr().Min(1))),
	operation("requestPermission", "permission", permissionName),
	operation("openPermissionSettings", "permission", permissionName),
	operation("getHeldInputs"), operation("releaseHeldInputs"),
}

// AppResult is the application selection returned only after a successful
// app selection.
var AppResult = zObject("appHandle", zStr().Min(1), "name", zStr(), "bundleId", zOptional(zStr()), "running", zBool())

var (
	pProcessID  = zNum().Int().Positive().Max(2147483647)
	pAppProcess = zDiscriminatedUnion("isRunning",
		zObject("isRunning", zLit(true), "pid", zOptional(pProcessID)),
		zObject("isRunning", zLit(false)),
	)
	pAppIdentity = zNullable(zStr().Min(1))
)

// NativeAppsResult is the native list records before application names and
// identifiers are normalized.
var NativeAppsResult = zArray(zIntersection(zUnion(
	pAppProcess,
	zObject("isRunning", zDefault(zLit(true), true), "pid", pProcessID),
), zObject("id", zOptional(zStr().Min(1)), "identity", pAppIdentity, "name", zStr(), "bundleId", zOptional(zStr()))))

// AppsResult is application discovery records with opaque selectors.
var AppsResult = zArray(zIntersection(pAppProcess, zObject("id", zStr().Min(1), "identity", pAppIdentity, "displayName", zStr())))

var windowRecord = zObject("windowId", pWindowID, "appName", zStr(), "title", zStr(), "bounds", pBounds,
	"isOnScreen", zBool(), "onCurrentSpace", zNullable(zBool()))

// WindowsResult is the current windows and their global native bounds.
var WindowsResult = zArray(windowRecord)

// StateResult is observed state for the selected application or window.
var StateResult = zObject(
	"appHandle", zStr().Min(1),
	"windowId", zNullable(pWindowID),
	"focusedWindowId", zOptional(zNullable(pWindowID)),
	"snapshotId", zStr().Min(1),
	"tree", zStr(), "windows", WindowsResult, "truncated", zBool(), "hasUnreadableElements", zOptional(zBool()),
)

// ActionNamesResult is provider-defined action names for one element.
var ActionNamesResult = zArray(zStr())

// ActionSchemaResult validates CUA response fields and JSON values.
var ActionSchemaResult = zObject(
	"type", zLit("object"),
	"properties", zObject("argument", zRecord(zStr(), pJSONValue)).Strict(),
	"required", zUnion(zTuple(), zTuple(zLit("argument"))),
	"additionalProperties", zLit(false),
).Strict()

// NativeScreenshotResult is the original native PNG and platform window
// geometry before Host image preparation.
var NativeScreenshotResult = zObject(
	"mimeType", zLit("image/png"), "data", pImageBase64, "pixelWidth", pPixelDimension, "pixelHeight", pPixelDimension,
	"windowId", pWindowID,
	"bounds", pBounds.Extend("width", zNum().Positive(), "height", zNum().Positive()),
	"coordinateSpace", zEnum("window-points", "window-pixels"),
)

// ScreenshotResult is the encoded model-request image.
var ScreenshotResult = NativeScreenshotResult.Extend(
	"mimeType", zEnum("image/png", "image/jpeg", "image/webp", "image/gif"), "coordinateSpace", zLit("screenshot-pixels"),
)

// CapabilitiesResult reports permissions without opening system dialogs.
var CapabilitiesResult = zObject(
	"platform", zStr(), "permissions", zObject("accessibility", zBool(), "screenRecording", zBool()),
	"appLevelAccessibility", zBool(),
	"systemInput", zDefault(zBool(), false),
	"keyboard", zArray(zEnum("app", "window")),
	"sessionLocked", zNullable(zBool()),
	"methods", zArray(zStr()), "coordinateSpace", zLit("screenshot-pixels"), "browser", zLit(false),
)

// ActionResult reports whether the provider executed the operation.
var ActionResult = zObject("dispatched", zBool(), "foregroundChanged", zOptional(zNullable(zBool())))

// HoverResult reports whether the selected route moved the system pointer.
var HoverResult = ActionResult.Extend("hoverRoute", zEnum("accessibility", "system-pointer"), "systemPointerMoved", zBool())

// ShowResult is background restoration dispatch and sampled foreground
// changes.
var ShowResult = ActionResult.Extend("windowId", zNullable(pWindowID), "foregroundChanged", zNullable(zBool()))

// ApplicationIcon is a bounded native PNG thumbnail for human presentation.
var ApplicationIcon = zStr().Max(65536).Regex(`^data:image\/png;base64,[A-Za-z0-9+/]+={0,2}$`)
