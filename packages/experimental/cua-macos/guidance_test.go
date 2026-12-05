// Port of DSH packages/experimental/cua-macos/tests/guidance.spec.ts: the
// model-facing guidance lists the object API with platform availability and
// input constraints.

package cuamacos

import (
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
)

const getActionSchemaLine = "- getActionSchema(action: string) -> JSON Schema — query the parameter schema for an action."

// line returns the first catalog line starting with prefix ("" when none).
func line(catalog, prefix string) string {
	for _, entry := range strings.Split(catalog, "\n") {
		if strings.HasPrefix(entry, prefix) {
			return entry
		}
	}
	return ""
}

func mustContain(t *testing.T, text, part string) {
	t.Helper()
	if !strings.Contains(text, part) {
		t.Fatalf("missing %q", part)
	}
}

func mustNotContain(t *testing.T, text, part string) {
	t.Helper()
	if strings.Contains(text, part) {
		t.Fatalf("unexpected %q", part)
	}
}

func withSystemInput(t *testing.T, catalog string) string {
	t.Helper()
	text, err := cua.WithSystemInputGuidance(catalog)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

var catalogs = map[string]string{"GUIDANCE": GUIDANCE, "PROGRAM_GUIDANCE": PROGRAM_GUIDANCE}

func TestKeepsFileToolInstructionsInPTCAndLimitsTheProgramGuidanceToAvailableBindings(t *testing.T) {
	for _, name := range []string{"tools.write", "tools.grep", "tools.read"} {
		mustContain(t, GUIDANCE, name)
		mustNotContain(t, PROGRAM_GUIDANCE, name)
	}
	mustContain(t, PROGRAM_GUIDANCE, "node:fs/promises")
	mustContain(t, PROGRAM_GUIDANCE, "session’s file tools")
}

func TestPlacesObservationChaptersBeforeSimulatedInputWithScreenshotsInTheirOwnChapter(t *testing.T) {
	headings := regexp.MustCompile(`(?m)^## .+$`)
	for _, catalog := range []string{cua.COMMON_GUIDANCE, GUIDANCE, PROGRAM_GUIDANCE} {
		if got := headings.FindAllString(catalog, -1); !reflect.DeepEqual(got, []string{"## Accessibility tree", "## Screenshots", "## Simulated mouse", "## Simulated keyboard"}) {
			t.Fatal(got)
		}
		screenshots := catalog[strings.Index(catalog, "## Screenshots"):strings.Index(catalog, "## Simulated mouse")]
		mustContain(t, screenshots, "- getScreenshot() -> Image")
		mustNotContain(t, catalog[strings.Index(catalog, "## Simulated mouse"):], "- getScreenshot(")
	}
}

func TestPrefixesConcisePlatformGuidanceBeforeTheSharedCatalog(t *testing.T) {
	if !strings.HasPrefix(GUIDANCE, PlatformGuidance+"\n\nUse cua") {
		t.Fatal("platform guidance is not the prefix")
	}
	mustNotContain(t, PlatformGuidance, "##")
}

func TestExplainsWhenMacOSMouseInputNeedsASystemPointerPrompt(t *testing.T) {
	for name, catalog := range catalogs {
		t.Run(name, func(t *testing.T) {
			instructions := withSystemInput(t, catalog)
			mustContain(t, strings.Split(catalog, "- mouseMove(")[0], "Leave useSystemInput unset")
			mustContain(t, instructions, "When approval is enabled, the first explicit system input requests permission;")
			mustContain(t, instructions, "Omitting the option or passing false uses the provider default.")
			mustContain(t, instructions, "direction: 'down' | 'up', options?: { useSystemInput?: boolean }")
			mustContain(t, instructions, "Pass useSystemInput: true on each down")
			drag := line(instructions, "- drag(")
			mustContain(t, drag, "useSystemInput?: boolean")
			mustContain(t, drag, "Omitting useSystemInput or passing false directs the drag to the window without asking for mouse control.")
			mustNotContain(t, cua.COMMON_GUIDANCE, "window-directed drag")
		})
	}
}

func TestStatesTheMacOSAccessibilityKeyboardAndMouseLevels(t *testing.T) {
	mustContain(t, PlatformGuidance, "accessibility tree operations are available at app or window level")
	mustContain(t, PlatformGuidance, "Simulated keyboard input is available at app level")
	mustContain(t, PlatformGuidance, "Simulated mouse input is available at window level")
	pressKey := line(GUIDANCE, "- pressKey(")
	mustContain(t, GUIDANCE, "sendKeyEvent(key: string, direction: 'down' | 'up')")
	mustNotContain(t, cua.COMMON_GUIDANCE, "sendKeyEvent and toggleMouse remain held across programs and turns")
	mustContain(t, cua.WithHeldInputGuidance(cua.COMMON_GUIDANCE), "sendKeyEvent and toggleMouse remain held across programs and turns")
	mustContain(t, cua.WithHeldInputGuidance(cua.COMMON_GUIDANCE), "a system reminder lists any remaining keys and mouse buttons")
	shared := line(cua.COMMON_GUIDANCE, "- sendKeyEvent(")
	if shared == "" {
		t.Fatal("shared sendKeyEvent entry missing")
	}
	mustContain(t, line(GUIDANCE, "- sendKeyEvent("), shared)
	mustContain(t, pressKey, line(cua.COMMON_GUIDANCE, "- pressKey("))
	mustContain(t, GUIDANCE, "W down, D down, D up, W up")
	hover := line(GUIDANCE, "- mouseMove(")
	for _, term := range []string{"AXShowAlternateUI", "AXShowDefaultUI", "HOVER_UNAVAILABLE"} {
		mustContain(t, hover, term)
	}
	click := line(GUIDANCE, "- click(")
	mustContain(t, click, "await app.getWindow(windowId), then call win.click(target)")
	mustContain(t, click, "use app.invoke(id)")
	for _, step := range []string{"call app.activate() first", "outside the window", "screenshot pixels", "before typing or retrying"} {
		mustContain(t, click, step)
	}
	for _, detail := range []string{"macOS", "AXShowAlternateUI", "AXRaise", "HOVER_UNAVAILABLE", "mouse-down"} {
		mustNotContain(t, cua.COMMON_GUIDANCE, detail)
	}
}

func TestDocumentsExplicitMouseButtonEventsImmediatelyAfterMouseMove(t *testing.T) {
	lines := strings.Split(cua.COMMON_GUIDANCE, "\n")
	index := slices.IndexFunc(lines, func(entry string) bool { return strings.HasPrefix(entry, "- toggleMouse(") })
	if !strings.HasPrefix(lines[index-1], "- mouseMove(") {
		t.Fatal(lines[index-1])
	}
	if lines[index] != "- toggleMouse(mouseButton: 'left' | 'right' | 'middle', direction: 'down' | 'up') -> ActionResult — press or release the specified mouse button at the current pointer position without moving it. No coordinates are accepted. Send 'up' to release a held button immediately." {
		t.Fatal(lines[index])
	}
	if index <= slices.Index(lines, "## Simulated mouse") || index >= slices.Index(lines, "## Simulated keyboard") {
		t.Fatal("toggleMouse is outside the mouse chapter")
	}
}

func TestDocumentsTheDefaultWindowReleaseAndTheOptionalSystemHold(t *testing.T) {
	for name, catalog := range catalogs {
		t.Run(name, func(t *testing.T) {
			entry := line(catalog, "- toggleMouse(")
			mustContain(t, entry, "By default the window receives the events, even a release outside it, and the system button stays up.")
			mustContain(t, entry, "Pass useSystemInput: true on each down to hold multiple system buttons in the same window.")
		})
	}
}

func TestEnumeratesEveryPublicMethodOnceInItsCatalogEntry(t *testing.T) {
	signatures := []string{}
	for _, name := range []string{"getCapabilities", "listApps", "findApps", "getState", "getApp"} {
		signatures = append(signatures, "cua."+name+"(")
	}
	for _, name := range []string{"launch", "activate", "getWindows", "getWindow"} {
		signatures = append(signatures, "app."+name+"(")
	}
	signatures = append(signatures, "app.show(", "window.show(")
	for _, name := range []string{"getAccessibilityTree", "listActions", "getActionSchema", "invoke", "performAction", "setValue", "selectText",
		"getScreenshot", "mouseMove", "toggleMouse", "click", "scroll", "drag", "typeText", "paste", "pressKey", "sendKeyEvent"} {
		signatures = append(signatures, name+"(")
	}
	for _, catalog := range []string{cua.COMMON_GUIDANCE, GUIDANCE, PROGRAM_GUIDANCE} {
		for _, signature := range signatures {
			count := 0
			for _, entry := range strings.Split(catalog, "\n") {
				if strings.HasPrefix(entry, "- "+signature) {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("%s appears %d times", signature, count)
			}
		}
	}
	if len(signatures) != 28 {
		t.Fatal(len(signatures))
	}
	names := map[string]bool{}
	for _, signature := range signatures {
		names[signature[strings.Index(signature, ".")+1:len(signature)-1]] = true
	}
	if len(names) != 27 {
		t.Fatal(len(names))
	}
	mustContain(t, cua.COMMON_GUIDANCE, "app.appHandle")
	mustContain(t, cua.COMMON_GUIDANCE, "window.windowId")
}

func TestDocumentsGetActionSchemaBesideListActionsWithOnlyAnActionArgument(t *testing.T) {
	lines := strings.Split(cua.COMMON_GUIDANCE, "\n")
	listActions := slices.IndexFunc(lines, func(entry string) bool { return strings.HasPrefix(entry, "- listActions(") })
	if lines[listActions+1] != getActionSchemaLine {
		t.Fatal(lines[listActions+1])
	}
	if strings.Split(getActionSchemaLine, " — ")[0] != "- getActionSchema(action: string) -> JSON Schema" {
		t.Fatal("signature drifted")
	}
	if regexp.MustCompile(`\bAX\b`).MatchString(cua.COMMON_GUIDANCE) {
		t.Fatal("shared guidance names AX")
	}
}

func TestKeepsActionSchemaGuidanceFocusedOnItsPurpose(t *testing.T) {
	for name, catalog := range catalogs {
		t.Run(name, func(t *testing.T) {
			if entry := line(catalog, "- getActionSchema("); entry != getActionSchemaLine {
				t.Fatal(entry)
			}
			mustNotContain(t, cua.COMMON_GUIDANCE, "Role.Attribute.Set")
		})
	}
}

func TestDocumentsOptionFieldsAndReturnFields(t *testing.T) {
	for _, token := range []string{"includeMenus", "details", "maxElements", "maxDepth", "relative", "mouseButton", "clickCount", "holdMs", "modifiers", "format", "prefix", "suffix", "selectionType",
		"dispatched", "foregroundChanged", "hoverRoute", "systemPointerMoved", "path", "width", "height", "windowId"} {
		mustContain(t, cua.COMMON_GUIDANCE, token)
	}
}

func TestInlinesCapabilityWindowRestorationAndMouseMoveReturnRecords(t *testing.T) {
	record := regexp.MustCompile(` -> \(?\{ `)
	for _, name := range []string{"cua.getCapabilities", "cua.getState", "app.getWindows", "app.show", "window.show", "mouseMove"} {
		if !record.MatchString(line(cua.COMMON_GUIDANCE, "- "+name+"(")) {
			t.Fatalf("%s does not inline its record", name)
		}
	}
	mustContain(t, cua.COMMON_GUIDANCE, "{ platform: string, permissions: { accessibility: boolean, screenRecording: boolean }, appLevelAccessibility: boolean, systemInput: boolean, keyboard: ('app' | 'window')[], sessionLocked: boolean | null, methods: string[], coordinateSpace: 'screenshot-pixels', browser: false }")
	mustContain(t, cua.COMMON_GUIDANCE, "getScreenshot() -> Image")
	mustContain(t, cua.COMMON_GUIDANCE, "bounds: { x: number, y: number, width: number, height: number }, isOnScreen: boolean, onCurrentSpace: boolean | null")
}

func TestReusesCuaAppInfoForRunningAndDiscoverableApplicationRows(t *testing.T) {
	definition := "CuaAppInfo = { id: string, displayName: string, identity: string | null, isRunning: boolean, pid?: number }"
	mustContain(t, cua.COMMON_GUIDANCE, definition+". Pass id unchanged to cua.getApp.")
	if entry := line(cua.COMMON_GUIDANCE, "- cua.listApps("); entry != "- cua.listApps() -> CuaAppInfo[] — list running applications exposed by the provider." {
		t.Fatal(entry)
	}
	findApps := line(cua.COMMON_GUIDANCE, "- cua.findApps(")
	mustContain(t, findApps, "- cua.findApps(query: string | null) -> CuaAppInfo[] — query is a partial-match search string for discoverable applications, including stopped apps.")
	mustContain(t, findApps, "Pass an empty string or null to list all discoverable apps without a match-count limit.")
	if entry := line(cua.COMMON_GUIDANCE, "- cua.getState("); entry != "- cua.getState() -> { apps: CuaAppInfo[], browsers: [] } — return the running application list from listApps(), together with an empty browser list." {
		t.Fatal(entry)
	}
	mustContain(t, GUIDANCE, "Each row represents one running process.")
	mustContain(t, GUIDANCE, "Each row represents an installation.")
	for _, catalog := range catalogs {
		mustContain(t, catalog, "On macOS, identity comes from the canonical application bundle path. For installations sharing an id, pass their non-null identity unchanged to cua.getApp. To select a specific running instance, pass String(pid); instances of the same installation can share both id and identity. Running records include a pid; stopped records omit it.")
	}
}

func TestNamesAccessibilityOperationsWithoutAXAbbreviationsInSharedGuidance(t *testing.T) {
	mustContain(t, cua.COMMON_GUIDANCE, "return without reading the accessibility tree or requesting activation")
	mustContain(t, cua.COMMON_GUIDANCE, "do not read or replace the current accessibility snapshot")
	mustContain(t, cua.COMMON_GUIDANCE, "based on the current accessibility observation or screenshot")
	if regexp.MustCompile(`\bAX\b`).MatchString(cua.COMMON_GUIDANCE) {
		t.Fatal("shared guidance names AX")
	}
}

func TestDocumentsSharedTypesWhileLeavingModifierMembersPlatformDefined(t *testing.T) {
	signatures := []string{}
	for _, entry := range strings.Split(cua.COMMON_GUIDANCE, "\n") {
		if strings.HasPrefix(entry, "- ") {
			signatures = append(signatures, strings.Split(entry, " — ")[0])
		}
	}
	joined := regexp.MustCompile(`'[^']*'`).ReplaceAllString(strings.Join(signatures, "\n"), "")
	unique := map[string]bool{}
	for _, name := range regexp.MustCompile(`\b[A-Z][A-Za-z0-9_]*\b`).FindAllString(joined, -1) {
		unique[name] = true
	}
	names := []string{}
	for name := range unique {
		names = append(names, name)
	}
	sort.Strings(names)
	if !reflect.DeepEqual(names, []string{"ActionResult", "App", "CuaAppInfo", "Image", "JSON", "JsonValue", "Modifier", "Schema", "Window"}) {
		t.Fatal(names)
	}
	mustContain(t, cua.COMMON_GUIDANCE, "ActionResult = { dispatched: boolean, foregroundChanged?: boolean | null }")
	mustContain(t, cua.COMMON_GUIDANCE, "JsonValue = string | number | boolean | null | JsonValue[] | { [key: string]: JsonValue }")
	mustContain(t, cua.COMMON_GUIDANCE, "App is the application object with readonly app.appHandle: string (opaque) and the methods listed below for app level")
	mustContain(t, cua.COMMON_GUIDANCE, "Window is the window object with readonly window.windowId: string and the methods listed below for window level")
	mustContain(t, cua.COMMON_GUIDANCE, "Signatures show resolved return values after await")
}

func TestReferencesModifierWithoutDefiningItsMembersInSharedGuidance(t *testing.T) {
	for _, name := range []string{"click", "drag", "pressKey"} {
		entry := line(cua.COMMON_GUIDANCE, "- "+name+"(")
		mustContain(t, entry, "modifiers?: Modifier[]")
		mustNotContain(t, entry, "members of Modifier")
	}
	mustContain(t, PlatformGuidance, "pressKey, click, and drag accept command, control (or ctrl), option (or alt), shift, and fn. pressKey also accepts cmd for command.")
	mustContain(t, cua.COMMON_GUIDANCE, "\n\nSupported modifier names depend on the platform and the operation; see the platform guidance.\n\n")
	if regexp.MustCompile(`(?:type|enum) Modifier\b|Modifier\s*=`).MatchString(cua.COMMON_GUIDANCE) {
		t.Fatal("shared guidance defines Modifier")
	}
	mustNotContain(t, cua.COMMON_GUIDANCE, "Supported modifiers:")
	mustContain(t, cua.COMMON_GUIDANCE, "Key names are platform-defined strings")
}

func TestStatesPlatformDependentLevelsWithoutQualifyingGroupedMethodNames(t *testing.T) {
	mustContain(t, cua.COMMON_GUIDANCE, "## Screenshots\nUse an explicit window for screenshots.")
	mustContain(t, cua.COMMON_GUIDANCE, "## Simulated mouse\nUse an explicit window for pointer input.")
	for _, heading := range []string{"Accessibility tree", "Simulated keyboard"} {
		mustContain(t, cua.COMMON_GUIDANCE, "## "+heading+"\nAvailable at app or window level depending on the platform.")
	}
	if regexp.MustCompile(`\bsurface\b`).MatchString(GUIDANCE) {
		t.Fatal("GUIDANCE names surface")
	}
	groups := cua.COMMON_GUIDANCE[strings.Index(cua.COMMON_GUIDANCE, "## Accessibility tree"):]
	if regexp.MustCompile(`(?m)^- (?:surface|window|app)\.`).MatchString(groups) {
		t.Fatal("grouped methods are qualified")
	}
	mustContain(t, cua.COMMON_GUIDANCE, "target: string | [number, number]")
	mustContain(t, cua.COMMON_GUIDANCE, "from: [number, number]")
}

func TestGuidesComplexInputCombinationsThroughPlatformSupportedPrimitiveOperations(t *testing.T) {
	advice := "click, drag, and pressKey are convenience operations; sendKeyEvent, mouseMove, and toggleMouse are primitive operations. For complex action combinations, decompose convenience operations into sequences of primitive operations supported by the current platform."
	for _, catalog := range []string{cua.COMMON_GUIDANCE, GUIDANCE, PROGRAM_GUIDANCE} {
		mustContain(t, catalog, advice)
		if strings.Index(catalog, advice) <= strings.Index(catalog, "- sendKeyEvent(") {
			t.Fatal("advice precedes sendKeyEvent")
		}
	}
}

func TestKeepsConsentLockObservationAndNoReplayRules(t *testing.T) {
	for _, part := range []string{"consent", "SESSION_LOCKED", "Never replay uncertain input", "Read fresh state after actions"} {
		mustContain(t, cua.COMMON_GUIDANCE, part)
	}
	if !regexp.MustCompile(`(?i)element ids are opaque strings`).MatchString(cua.COMMON_GUIDANCE) {
		t.Fatal("opaque element ids are undocumented")
	}
}

func TestOmitsRawProtocolDetailsFromOperationGuidance(t *testing.T) {
	for _, catalog := range []string{cua.COMMON_GUIDANCE, GUIDANCE, PROGRAM_GUIDANCE} {
		for _, part := range []string{"Raw tools use { method, params }", "cua.getState maps to findApps", "snapshotId"} {
			mustNotContain(t, catalog, part)
		}
	}
}

func TestPrioritizesReportedAPIAvailabilityOverInstructionTextInThePrologue(t *testing.T) {
	prologue := strings.Split(cua.COMMON_GUIDANCE, "\n\n")[0]
	mustContain(t, prologue, "Always use cua.getCapabilities() to confirm whether a specific API is available on the current platform; its reported capabilities take precedence over availability statements in these instructions.")
}

func TestDocumentsExplicitInspectionAndSeparateKeyArguments(t *testing.T) {
	mustContain(t, cua.COMMON_GUIDANCE, "Call inspect(...values) to display selected observation results.")
	mustContain(t, cua.COMMON_GUIDANCE, "do not pack them into a chord string")
	mustContain(t, cua.COMMON_GUIDANCE, "perform a left-button double-click")
}

func TestOmitsStaleNamesAndUnrelatedOperations(t *testing.T) {
	for _, stale := range []string{"getAXState", "emit", "disableDiffing", "performSecondaryAction", "hover(", "keyChord", "window.typeText", "window.pressKey", "elementIndex", "verified: false", "browser tabs"} {
		mustNotContain(t, GUIDANCE, stale)
	}
}

func TestAddsSystemInputSelectionToExactlyTheSixSupportedMethods(t *testing.T) {
	catalog := withSystemInput(t, PROGRAM_GUIDANCE)
	selected := []string{}
	for _, entry := range strings.Split(catalog, "\n") {
		if strings.HasPrefix(entry, "- ") && strings.Contains(strings.Split(entry, " -> ")[0], "useSystemInput") {
			selected = append(selected, entry[2:strings.Index(entry, "(")])
		}
	}
	if !reflect.DeepEqual(selected, []string{"mouseMove", "toggleMouse", "click", "drag", "pressKey", "sendKeyEvent"}) {
		t.Fatal(selected)
	}
}

func TestRejectsMalformedProviderInputSignaturesInsteadOfTruncatingTheirText(t *testing.T) {
	if _, err := cua.WithSystemInputGuidance("- click(target)"); err == nil || !strings.Contains(err.Error(), "missing the result separator for click") {
		t.Fatal(err)
	}
}

// Go-only: the activity notice guidance follows the configured lookback
// (DSH macosGuidance(kind, activityEnabled)).
func TestSelectsActivityGuidanceForTheConfiguredLookback(t *testing.T) {
	for _, kind := range []string{"raw", "standalone"} {
		mustContain(t, Guidance(kind, true), "Recent activity notices identify")
		mustNotContain(t, Guidance(kind, false), "Recent activity notices")
		if !strings.HasPrefix(Guidance(kind, true), Guidance(kind, false)+"\n\n") {
			t.Fatal("activity guidance is not appended")
		}
	}
}
