// Port of DSH packages/experimental/cua-macos/src/guidance.ts: platform setup
// guidance prefixed to the shared application and window instructions.

package cuamacos

import (
	"regexp"
	"strings"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
)

// PlatformGuidance is the macOS operation-level preface.
const PlatformGuidance = "macOS: accessibility tree operations are available at app or window level. Simulated keyboard input is available at app level. Simulated mouse input is available at window level. pressKey, click, and drag accept command, control (or ctrl), option (or alt), shift, and fn. pressKey also accepts cmd for command. For pointer input on a sheet, select its window ID with app.getWindow(id). For menu items outside a window, use app.invoke(id). findApps searches /Applications, /System/Applications, and ~/Applications. Use the Computer Use permission page to grant the helper application Accessibility and Screen Recording permissions in System Settings. Native window and AX bounds use macOS points, while delivered screenshots carry their own pixel dimensions. show does not switch Spaces, and Stage Manager can present reduced window geometry; explain any required foreground step before calling app.activate() or performing an advertised AXRaise action."

const mouseGuidance = "Leave useSystemInput unset for ordinary mouseMove, toggleMouse, click, drag, pressKey, and sendKeyEvent calls, even after approval. Prefer selectText for a supported text range and ordinary window-directed drag for a draggable control. If the effect is unclear, inspect the window before choosing another action. Request system input only when the user explicitly asks for it or the intended effect requires it."

const macAppInfo = " On macOS, identity comes from the canonical application bundle path. For installations sharing an id, pass their non-null identity unchanged to cua.getApp. To select a specific running instance, pass String(pid); instances of the same installation can share both id and identity. Running records include a pid; stopped records omit it."

// methodDetails are the macOS-specific additions to catalog entries.
var methodDetails = map[string]string{
	"app.show":     "If a window is already visible, no action is taken. Otherwise restore a minimized window or ask the running app to reopen once. The resulting window ID may be new. With Stage Manager, show can add a window from the strip to the active group. A thumbnail alone does not count as displayed.",
	"window.show":  "If the selected window was closed, call app.show() and use the returned windowId. Use app.activate() to keep the app in front.",
	"cua.listApps": "Each row represents one running process.",
	"cua.findApps": "Each row represents an installation.",
	"sendKeyEvent": "For example W down, D down, D up, W up. A repeated 'down' for an ordinary held key sends one repeat without adding another hold. System down requires the selected foreground app; use the same useSystemInput value for explicit key up.",
	"mouseMove":    "With useSystemInput omitted or false, macOS uses accessibility hover without asking for mouse control. This requires both AXShowAlternateUI and AXShowDefaultUI on an enabled element or ancestor. Without that route, HOVER_UNAVAILABLE is returned before sending input. Physical movement requires an unobscured foreground target. Explain any necessary activation and observe the target again.",
	"toggleMouse":  "Press over the selected foreground window. By default the window receives the events, even a release outside it, and the system button stays up. Pass useSystemInput: true on each down to hold multiple system buttons in the same window. Up uses the route and window saved for that button. Physical moves can then drag, including your own mouse movements.",
	"pressKey":     "System input requires the selected foreground application and sends modifiers and the main key through the system keyboard queue, then releases them in reverse order.",
	"drag":         "Omitting useSystemInput or passing false directs the drag to the window without asking for mouse control. System input requires an unobscured foreground target, presses the requested keyboard modifiers, and releases the mouse button before those modifiers, including on cancellation.",
	"click":        "click is a Window method: select a window with const win = await app.getWindow(windowId), then call win.click(target). For a background control’s default action, use app.invoke(id). For a mouse click on a background app, call app.activate() first and re-read the target. Both target forms send mouse-down and mouse-up events. click(id) uses the center of the full element bounds. If that center is outside the window, take a fresh win.getScreenshot() and use click([x, y]) on a visible part of the control in screenshot pixels. A background app can ignore the events even when dispatched is true. With useSystemInput: true, the system pointer moves to the target and keyboard modifiers are pressed around the click, including release on cancellation. Verify the expected effect before typing or retrying.",
}

// accessTreeDetail carries the two environment-specific tree instructions.
func accessTreeDetail(treeAdvice string) string {
	return "Pass showDiff: true for a numbered tree, then apply edits in order: ~ updates a row, + inserts one, > moves its subtree. The position suffix ^P means first child of P (^root for the first root); >S means after sibling S. Unanchored + rows continue an insertion by indentation (first child or next sibling). Remove the listed IDs last. Use current actionable IDs for input. Omit showDiff or pass false for a full tree. macOS accepts maxElements up to 100000 and maxDepth up to 512. If the tree is truncated, select a narrower window or raise the reported limit on the next read. " + treeAdvice + " Use element ids from the file only while that observation is current."
}

const rawTreeAdvice = "In persistent PTC, capture a large tree with const tree = await win.getAccessibilityTree(). Filter its lines in memory, or save it with await tools.write({ file_path: path, content: tree }) to a new workspace file. Search its contents with tools.grep({ path, pattern }) and use tools.read around a matching line. Use inspect to display the matches you need."
const standaloneTreeAdvice = "Capture a large tree with const tree = await win.getAccessibilityTree(). Filter its lines in memory and use inspect to display the matches you need. If needed, save it to a new workspace file with node:fs/promises and use the session’s file tools to search it."

const activityGuidance = "Recent activity notices identify when another agent or external input was last detected on a window you observed. You may continue using the window. Recheck its state if your next action depends on what you saw."

var (
	appInfoPattern = regexp.MustCompile(`(?m)^CuaAppInfo = .*$`)
	entryPattern   = regexp.MustCompile(`(?m)^- ([\w.]+)\(.*$`)
)

// operationGuidance builds the catalog for one program environment.
func operationGuidance(treeAdvice string) string {
	catalog := cua.COMMON_GUIDANCE
	// DSH `.replace(/^CuaAppInfo = .*$/m, '$& …')` extends the first match.
	if location := appInfoPattern.FindStringIndex(catalog); location != nil {
		catalog = catalog[:location[1]] + macAppInfo + catalog[location[1]:]
	}
	catalog = strings.Replace(catalog, "## Simulated mouse\n", "## Simulated mouse\n"+mouseGuidance+"\n\n", 1)
	details := map[string]string{}
	for key, value := range methodDetails {
		details[key] = value
	}
	details["getAccessibilityTree"] = accessTreeDetail(treeAdvice)
	catalog = entryPattern.ReplaceAllStringFunc(catalog, func(entry string) string {
		match := entryPattern.FindStringSubmatch(entry)
		if match == nil {
			return entry
		}
		if detail, ok := details[match[1]]; ok {
			return entry + " " + detail
		}
		return entry
	})
	return PlatformGuidance + "\n\n" + catalog
}

// Guidance selects operation guidance for the current configuration.
func Guidance(kind string, activityEnabled bool) string {
	treeAdvice := rawTreeAdvice
	if kind == "standalone" {
		treeAdvice = standaloneTreeAdvice
	}
	text := operationGuidance(treeAdvice)
	if activityEnabled {
		return text + "\n\n" + activityGuidance
	}
	return text
}

// GUIDANCE is the default native PTC guidance.
var GUIDANCE = Guidance("raw", true)

// PROGRAM_GUIDANCE is the default standalone program guidance.
var PROGRAM_GUIDANCE = Guidance("standalone", true)
