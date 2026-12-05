// Port of DSH packages/experimental/cua/tests/protocol.spec.ts.

package cua

import (
	"math"
	"testing"
)

// merged is `{ ...base, ...extra }` over JSON literals; an extra value of
// the string "<undefined>" deletes the key.
func merged(t *testing.T, base string, extras ...string) *jsonObject {
	t.Helper()
	out := mustValue(t, base).(*jsonObject).Clone()
	for _, extra := range extras {
		object := mustValue(t, extra).(*jsonObject)
		for _, k := range object.Keys() {
			v, _ := object.Get(k)
			if v == "<undefined>" {
				out.Delete(k)
				continue
			}
			out.Set(k, v)
		}
	}
	return out
}

func call(method string, params any) *jsonObject {
	return newObject("method", method, "params", params)
}

func accepts(t *testing.T, schema zodSchema, value any) {
	t.Helper()
	parsed, err := zParse(schema, value)
	if err != nil {
		t.Fatalf("%s rejected: %v", stringifyJS(value), err)
	}
	// toEqual ignores key order; zod emits schema order.
	if !deepEqualJSON(toPlain(parsed), toPlain(value)) {
		t.Fatalf("parse changed %s to %s", stringifyJS(value), stringifyJS(parsed))
	}
}

func rejects(t *testing.T, schema zodSchema, value any) {
	t.Helper()
	if _, err := zParse(schema, value); err == nil {
		t.Fatalf("%s accepted", stringifyJS(value))
	}
}

func bothSchemas() []zodSchema { return []zodSchema{Request, SystemInputRequest} }

func TestProtocolPreservesOpaqueWindowIDs(t *testing.T) {
	accepts(t, Request, mustValue(t, `{"method":"screenshot","params":{"appHandle":"app","windowId":"window-main"}}`))
	windows := `[{"windowId":"window-main","appName":"Fixture","title":"Window","bounds":{"x":0,"y":0,"width":100,"height":80},"isOnScreen":true,"onCurrentSpace":null}]`
	accepts(t, WindowsResult, mustValue(t, windows))
	state := `{"appHandle":"app","windowId":"window-main","focusedWindowId":"window-main","snapshotId":"snapshot","tree":"","windows":` + windows + `,"truncated":false}`
	accepts(t, StateResult, mustValue(t, state))
	for _, truncated := range []string{"false", "true"} {
		accepts(t, StateResult, merged(t, state, `{"truncated":`+truncated+`,"hasUnreadableElements":true}`))
	}
	rejects(t, StateResult, merged(t, state, `{"hasUnreadableElements":"true"}`))
	show, err := zParse(ShowResult, mustValue(t, `{"dispatched":true,"foregroundChanged":false,"windowId":"window-main"}`))
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := show.(*jsonObject).Get("windowId"); id != "window-main" {
		t.Fatal(id)
	}
	image := `{"mimeType":"image/png","data":"AQ==","pixelWidth":1,"pixelHeight":1,"windowId":"window-main","bounds":{"x":0,"y":0,"width":100,"height":80},"coordinateSpace":"window-pixels"}`
	accepts(t, NativeScreenshotResult, mustValue(t, image))
	if _, err := zParse(ScreenshotResult, merged(t, image, `{"coordinateSpace":"screenshot-pixels"}`)); err != nil {
		t.Fatal(err)
	}
}

func TestProtocolScreenshotPixelDimensionsBounded(t *testing.T) {
	image := `{"mimeType":"image/png","data":"AQ==","pixelWidth":1,"pixelHeight":1,"windowId":"window-main","bounds":{"x":0,"y":0,"width":100,"height":80},"coordinateSpace":"window-pixels"}`
	for _, dimension := range []string{"0", "-1", "1.5", `"1"`, "4294967296"} {
		rejects(t, NativeScreenshotResult, merged(t, image, `{"pixelWidth":`+dimension+`}`))
		rejects(t, NativeScreenshotResult, merged(t, image, `{"pixelHeight":`+dimension+`}`))
	}
}

func TestProtocolAdmitsDiscoveryQueries(t *testing.T) {
	for _, query := range []string{`""`, `null`, `"Editor"`, `" \t\n"`} {
		accepts(t, Request, mustValue(t, `{"method":"findApps","params":{"query":`+query+`}}`))
	}
}

func TestProtocolLaunchAppOnlyForHandle(t *testing.T) {
	for _, schema := range bothSchemas() {
		accepts(t, schema, mustValue(t, `{"method":"launchApp","params":{"appHandle":"app"}}`))
		for _, params := range []string{`{}`, `{"appHandle":""}`, `{"appHandle":"app","windowId":"1"}`, `{"selector":"Editor"}`} {
			rejects(t, schema, call("launchApp", mustValue(t, params)))
		}
		rejects(t, schema, mustValue(t, `{"method":"launch","params":{"appHandle":"app"}}`))
	}
}

func TestProtocolRejectsAtOperationAdmission(t *testing.T) {
	for _, request := range []string{
		`{"method":"findApps","params":{}}`,
		`{"method":"findApps","params":{"query":7}}`,
		`{"method":"typeText","params":{"pid":17,"text":"hello"}}`,
		`{"method":"shutdown","params":{}}`,
		`{"method":"getState","params":{"appHandle":"app","maxElements":0}}`,
		`{"method":"listApps","params":{},"helperPath":"/untrusted/helper"}`,
		`{"method":"click","params":{"appHandle":"app","elementId":"0"}}`,
		`{"method":"click","params":{"appHandle":"app","snapshotId":"snapshot","elementId":0}}`,
		`{"method":"click","params":{"appHandle":"app","x":1,"y":2}}`,
		`{"method":"screenshot","params":{"appHandle":"app","windowId":7}}`,
		`{"method":"click","params":{"appHandle":"app","snapshotId":"snapshot","elementId":"0","windowId":"23","x":1,"y":2}}`,
		`{"method":"pressKey","params":{"appHandle":"app","key":"a","modifiers":["command",7]}}`,
		`{"method":"sendKeyEvent","params":{"appHandle":"app","key":"a","direction":"down","modifiers":[]}}`,
		`{"method":"sendKeyEvent","params":{"appHandle":"app","key":"a"}}`,
		`{"method":"sendKeyEvent","params":{"appHandle":"app","key":"a","direction":"press"}}`,
		`{"method":"sendKeyEvent","params":{"appHandle":"app","key":"","direction":"down"}}`,
	} {
		rejects(t, Request, mustValue(t, request))
	}
}

func TestProtocolPointerModifiers(t *testing.T) {
	for _, c := range []struct{ method, params string }{
		{"click", `{"appHandle":"app","windowId":"1","x":1,"y":2}`},
		{"drag", `{"appHandle":"app","windowId":"1","fromX":1,"fromY":2,"toX":3,"toY":4}`},
	} {
		accepts(t, Request, call(c.method, merged(t, c.params, `{"modifiers":["ctrl","alt","win"]}`)))
		for _, name := range []string{"cmd", "unknown"} {
			rejects(t, Request, call(c.method, merged(t, c.params, `{"modifiers":["`+name+`"]}`)))
		}
	}
}

func TestProtocolArbitraryKeyNames(t *testing.T) {
	accepts(t, Request, mustValue(t, `{"method":"pressKey","params":{"appHandle":"app","key":"PlatformKey","modifiers":["platform-modifier","shift"]}}`))
	accepts(t, Request, mustValue(t, `{"method":"sendKeyEvent","params":{"appHandle":"app","windowId":"23","key":"Command","direction":"down"}}`))
}

func TestProtocolToggleMouseEvents(t *testing.T) {
	for _, button := range []string{"left", "right", "middle"} {
		for _, schema := range bothSchemas() {
			for _, direction := range []string{"down", "up"} {
				accepts(t, schema, mustValue(t, `{"method":"toggleMouse","params":{"appHandle":"app","windowId":"23","mouseButton":"`+button+`","direction":"`+direction+`"}}`))
			}
		}
	}
	for _, use := range []string{"true", "false"} {
		request := mustValue(t, `{"method":"toggleMouse","params":{"appHandle":"a","windowId":"1","mouseButton":"left","direction":"down","useSystemInput":`+use+`}}`)
		rejects(t, Request, request)
		accepts(t, SystemInputRequest, request)
	}
	base := `{"appHandle":"app","windowId":"23","mouseButton":"left","direction":"down"}`
	for _, invalid := range []string{
		`{"mouseButton":"<undefined>"}`, `{"mouseButton":"back"}`, `{"direction":"<undefined>"}`, `{"direction":"press"}`,
		`{"appHandle":"<undefined>"}`, `{"windowId":"<undefined>"}`, `{"x":1}`, `{"y":2}`, `{"relative":true}`,
		`{"elementId":"0"}`, `{"snapshotId":"snapshot"}`, `{"modifiers":[]}`, `{"useSystemInput":"yes"}`,
	} {
		for _, schema := range bothSchemas() {
			rejects(t, schema, call("toggleMouse", merged(t, base, invalid)))
		}
	}
}

func TestProtocolHoldDuration(t *testing.T) {
	for _, params := range []string{
		`{"appHandle":"app","snapshotId":"snapshot","elementId":"0"}`,
		`{"appHandle":"app","windowId":"23","x":1,"y":2}`,
		`{"appHandle":"app","windowId":"23","x":1,"y":2,"relative":true}`,
	} {
		for _, hold := range []string{"0", "1", "800", "5000", "7000"} {
			accepts(t, Request, call("click", merged(t, params, `{"holdMs":`+hold+`}`)))
		}
		for _, hold := range []any{-1.0, 1.5, math.Inf(1), math.NaN(), "800", nil} {
			p := merged(t, params)
			p.Set("holdMs", hold)
			rejects(t, Request, call("click", p))
		}
	}
}

func TestProtocolRejectsNoncanonicalBase64(t *testing.T) {
	for _, data := range []string{"", "not base64!", "AQ", "AQ===", "AQ==\n", "A Q==", "AQ-_", "AB==", "AAF="} {
		value := mustValue(t, `{"mimeType":"image/png","data":"","pixelWidth":1,"pixelHeight":1,"windowId":"23","bounds":{"x":0,"y":0,"width":10,"height":10},"coordinateSpace":"screenshot-pixels"}`).(*jsonObject)
		value.Set("data", data)
		rejects(t, ScreenshotResult, value)
	}
}

func TestProtocolScreenshotMetadataValidation(t *testing.T) {
	base := `{"mimeType":"image/png","data":"AQ==","pixelWidth":1,"pixelHeight":1,"windowId":"23","bounds":{"x":0,"y":0,"width":10,"height":10},"coordinateSpace":"screenshot-pixels"}`
	accepts(t, ScreenshotResult, mustValue(t, base))
	for _, invalid := range []string{`{"mimeType":"application/octet-stream"}`, `{"pixelWidth":0}`, `{"pixelHeight":-1}`,
		`{"bounds":{"x":0,"y":0,"width":0,"height":10}}`, `{"coordinateSpace":"screen-pixels"}`} {
		rejects(t, ScreenshotResult, merged(t, base, invalid))
	}
}

func TestProtocolDisclosureAndTraversalLimits(t *testing.T) {
	params := `{"appHandle":"app","includeMenus":true,"details":false,"maxDepth":513,"maxElements":100001}`
	accepts(t, Request, call("getState", mustValue(t, params)))
	rejects(t, Request, call("getState", merged(t, params, `{"details":"all"}`)))
	rejects(t, Request, call("getState", merged(t, params, `{"maxDepth":-1}`)))
	for _, show := range []string{"true", "false"} {
		accepts(t, Request, call("getState", mustValue(t, `{"appHandle":"app","showDiff":`+show+`}`)))
		for _, invalid := range []string{`"true"`, "1", "null"} {
			rejects(t, Request, call("getState", mustValue(t, `{"appHandle":"app","showDiff":`+invalid+`}`)))
		}
	}
}

func TestProtocolMouseMoveTargets(t *testing.T) {
	for _, params := range []string{`{"appHandle":"app","snapshotId":"snapshot","elementId":"0"}`, `{"appHandle":"app","windowId":"23","x":1,"y":2}`} {
		accepts(t, Request, call("mouseMove", mustValue(t, params)))
		for _, extra := range []string{`{"mouseButton":"left"}`, `{"clickCount":1}`, `{"modifiers":["shift"]}`, `{"useSystemInput":"yes"}`} {
			rejects(t, Request, call("mouseMove", merged(t, params, extra)))
		}
	}
	for _, params := range []string{`{"appHandle":"app","elementId":"0"}`, `{"appHandle":"app","x":1,"y":2}`,
		`{"appHandle":"app","snapshotId":"snapshot","elementId":"0","windowId":"23","x":1,"y":2}`} {
		rejects(t, Request, call("mouseMove", mustValue(t, params)))
	}
	rejects(t, Request, mustValue(t, `{"method":"hover","params":{"appHandle":"app","snapshotId":"snapshot","elementId":"0"}}`))
}

func TestProtocolOpaqueElementIDs(t *testing.T) {
	for _, id := range []string{"0", "42.12345", "runtime:7/child", "e12"} {
		params := newObject("appHandle", "app", "snapshotId", "snapshot", "elementId", id)
		accepts(t, Request, call("click", params))
		empty := params.Clone()
		empty.Set("elementId", "")
		rejects(t, Request, call("click", empty))
	}
}

func TestProtocolActionQueries(t *testing.T) {
	for _, schema := range bothSchemas() {
		accepts(t, schema, mustValue(t, `{"method":"getActionSchema","params":{"action":"Transform.Resize"}}`))
		for _, invalid := range []string{`{}`, `{"action":""}`, `{"action":1}`, `{"action":"Transform.Resize","appHandle":"app"}`,
			`{"action":"Transform.Resize","windowId":"23"}`, `{"action":"Transform.Resize","snapshotId":"snapshot"}`,
			`{"action":"Transform.Resize","elementId":"0"}`, `{"action":"Transform.Resize","argument":null}`} {
			rejects(t, schema, call("getActionSchema", mustValue(t, invalid)))
		}
	}
	locator := `{"appHandle":"app","snapshotId":"snapshot","elementId":"42.12345"}`
	accepts(t, Request, call("listActions", mustValue(t, locator)))
	for _, invalid := range []string{`{"appHandle":"app","elementId":"0"}`, `{"appHandle":"app","snapshotId":"snapshot"}`,
		`{"appHandle":"app","snapshotId":"snapshot","elementId":""}`, `{"appHandle":"app","snapshotId":"snapshot","elementId":"0","action":"AXPress"}`} {
		rejects(t, Request, call("listActions", mustValue(t, invalid)))
	}
}

func TestProtocolPerformAction(t *testing.T) {
	base := `{"appHandle":"app","snapshotId":"snapshot","elementId":"0"`
	for _, rest := range []string{`,"action":"AXPress"}`, `,"action":"AXPress","argument":null}`,
		`,"action":"AXTextArea.AXValue.Set","argument":"hello"}`,
		`,"action":"AXTextArea.AXSelectedTextRange.Set","argument":{"location":0,"length":3}}`,
		`,"action":"AXWindow.AXPosition.Set","argument":{"x":10,"y":20}}`} {
		accepts(t, Request, call("performAction", mustValue(t, base+rest)))
	}
	for _, invalid := range []string{base + `}`, base + `,"action":""}`, `{"appHandle":"app","elementId":"0","action":"AXPress"}`,
		base + `,"action":"AXPress","extra":true}`} {
		rejects(t, Request, call("performAction", mustValue(t, invalid)))
	}
}

func TestProtocolInvokeLocatorOnly(t *testing.T) {
	params := `{"appHandle":"app","snapshotId":"snapshot","elementId":"42.12345"}`
	accepts(t, Request, call("invoke", mustValue(t, params)))
	for _, invalid := range []*jsonObject{
		mustValue(t, `{"appHandle":"app","elementId":"0"}`).(*jsonObject),
		mustValue(t, `{"appHandle":"app","snapshotId":"snapshot"}`).(*jsonObject),
		mustValue(t, `{"appHandle":"app","snapshotId":"snapshot","elementId":""}`).(*jsonObject),
		merged(t, params, `{"action":"AXPress"}`), merged(t, params, `{"argument":null}`),
		merged(t, params, `{"mouseButton":"left"}`), merged(t, params, `{"modifiers":["shift"]}`),
	} {
		rejects(t, Request, call("invoke", invalid))
	}
}

func TestProtocolSetValue(t *testing.T) {
	for _, value := range []string{`"First document"`, "42", "true", `["line"]`, `{"x":10,"y":20}`} {
		accepts(t, Request, call("setValue", mustValue(t, `{"appHandle":"app","snapshotId":"snapshot","elementId":"0","value":`+value+`}`)))
	}
	for _, invalid := range []string{`{"appHandle":"app","snapshotId":"snapshot","elementId":"0"}`, `{"appHandle":"app","elementId":"0","value":"text"}`,
		`{"appHandle":"app","snapshotId":"snapshot","elementId":"0","value":"text","attribute":"AXValue"}`} {
		rejects(t, Request, call("setValue", mustValue(t, invalid)))
	}
}

func TestProtocolRelativeCoordinateRange(t *testing.T) {
	for _, method := range []string{"click", "mouseMove", "scroll", "drag"} {
		params := `{"appHandle":"app","windowId":"7","relative":true`
		fields := []string{"x", "y"}
		if method == "drag" {
			params += `,"fromX":0,"fromY":0,"toX":999,"toY":999`
			fields = []string{"fromX", "fromY", "toX", "toY"}
		} else {
			params += `,"x":0,"y":999`
		}
		if method == "scroll" {
			params += `,"deltaLinesX":0,"deltaLinesY":-1`
		}
		params += "}"
		if _, err := zParse(Request, call(method, mustValue(t, params))); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		for _, field := range fields {
			for _, value := range []string{"-1", "1000", "0.5"} {
				rejects(t, Request, call(method, merged(t, params, `{"`+field+`":`+value+`}`)))
			}
			if _, err := zParse(Request, call(method, merged(t, params, `{"relative":false,"`+field+`":1000}`))); err != nil {
				t.Fatalf("%s %s absolute: %v", method, field, err)
			}
		}
	}
}

func TestProtocolCapabilities(t *testing.T) {
	for _, level := range []string{"true", "false"} {
		capabilities := `{"platform":"macos","permissions":{"accessibility":true,"screenRecording":false},"appLevelAccessibility":` + level +
			`,"keyboard":["app"],"sessionLocked":false,"methods":[],"coordinateSpace":"screenshot-pixels","browser":false}`
		parsed, err := zParse(CapabilitiesResult, mustValue(t, capabilities))
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := parsed.(*jsonObject).Get("systemInput"); got != false {
			t.Fatal("systemInput default missing")
		}
		rejects(t, CapabilitiesResult, merged(t, capabilities, `{"appLevelAccessibility":"<undefined>"}`))
	}
	base := `{"platform":"windows","permissions":{"accessibility":true,"screenRecording":true},"appLevelAccessibility":false,"sessionLocked":false,"methods":[],"coordinateSpace":"screenshot-pixels","browser":false}`
	for _, keyboard := range []string{`[]`, `["app"]`, `["window"]`, `["app","window"]`, `["app","app"]`} {
		if _, err := zParse(CapabilitiesResult, merged(t, base, `{"keyboard":`+keyboard+`}`)); err != nil {
			t.Fatal(keyboard, err)
		}
	}
	for _, keyboard := range []string{`["screen"]`, `["app","screen"]`, `["App"]`} {
		rejects(t, CapabilitiesResult, merged(t, base, `{"keyboard":`+keyboard+`}`))
	}
	rejects(t, CapabilitiesResult, mustValue(t, base))
}

func TestProtocolSystemPointerOnlyForSupportingProviders(t *testing.T) {
	for _, c := range []struct{ method, points string }{
		{"mouseMove", `{"x":0,"y":0}`},
		{"drag", `{"fromX":1,"fromY":2,"toX":3,"toY":4}`},
		{"drag", `{"relative":true,"fromX":1,"fromY":2,"toX":3,"toY":4}`},
	} {
		target := merged(t, `{"appHandle":"app","windowId":"1"}`, c.points)
		request := call(c.method, merged(t, stringifyJS(target), `{"useSystemInput":true}`))
		rejects(t, Request, request)
		if _, err := zParse(SystemInputRequest, request); err != nil {
			t.Fatal(err)
		}
		rejects(t, SystemInputRequest, call(c.method, merged(t, stringifyJS(target), `{"useSystemInput":"true"}`)))
		rejects(t, SystemInputRequest, call(c.method, merged(t, stringifyJS(target), `{"arbitraryField":true}`)))
	}
	for _, c := range []struct{ method, params string }{
		{"mouseMove", `{"appHandle":"a","windowId":"1","x":2,"y":3}`},
		{"toggleMouse", `{"appHandle":"a","windowId":"1","mouseButton":"left","direction":"down"}`},
		{"click", `{"appHandle":"a","windowId":"1","x":2,"y":3,"modifiers":["shift"]}`},
		{"drag", `{"appHandle":"a","windowId":"1","fromX":2,"fromY":3,"toX":4,"toY":5}`},
		{"pressKey", `{"appHandle":"a","key":"s","modifiers":["command"]}`},
		{"sendKeyEvent", `{"appHandle":"a","key":"shift","direction":"down"}`},
	} {
		for _, use := range []string{"true", "false"} {
			request := call(c.method, merged(t, c.params, `{"useSystemInput":`+use+`}`))
			accepts(t, SystemInputRequest, request)
			rejects(t, Request, request)
		}
		rejects(t, SystemInputRequest, call(c.method, merged(t, c.params, `{"useSystemPointer":true}`)))
	}
	for _, c := range []struct{ method, params string }{
		{"typeText", `{"appHandle":"a","text":"text"}`},
		{"paste", `{"appHandle":"a","text":"text"}`},
		{"scroll", `{"appHandle":"a","windowId":"1","x":2,"y":3,"deltaLinesX":0,"deltaLinesY":1}`},
		{"invoke", `{"appHandle":"a","snapshotId":"snapshot","elementId":"button"}`},
	} {
		rejects(t, SystemInputRequest, call(c.method, merged(t, c.params, `{"useSystemInput":true}`)))
	}
}
