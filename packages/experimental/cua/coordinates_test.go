// Port of DSH packages/experimental/cua/tests/coordinates.spec.ts.

package cua

import (
	"encoding/json"
	"strings"
	"testing"
)

const coordHandle = CuaAppHandle("app")

func geometry(width, height float64) []windowGeometry {
	return []windowGeometry{{windowID: "7", width: width, height: height}}
}

// mustValue decodes a JSON literal into the ordered representation.
func mustValue(t *testing.T, source string) any {
	t.Helper()
	value, err := decodeJSON([]byte(source))
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// coordCall parses `{method, params: {appHandle, windowId: '7', ...params}}`.
func coordCall(t *testing.T, method, params string) CuaOperation {
	t.Helper()
	merged := newObject("appHandle", string(coordHandle), "windowId", "7")
	extra := mustValue(t, params).(*jsonObject)
	for _, k := range extra.Keys() {
		v, _ := extra.Get(k)
		merged.Set(k, v)
	}
	return parseOperation(t, Request, newObject("method", method, "params", merged))
}

func parseOperation(t *testing.T, schema zodSchema, value any) CuaOperation {
	t.Helper()
	parsed, err := zParse(schema, value)
	if err != nil {
		t.Fatal(err)
	}
	object := parsed.(*jsonObject)
	method, _ := object.Get("method")
	params, _ := object.Get("params")
	return CuaOperation{Method: method.(string), Params: params.(*jsonObject)}
}

// expectMatch checks that every key in want equals the parameter output.
func expectMatch(t *testing.T, c *CuaCoordinates, request CuaOperation, want string) {
	t.Helper()
	got, err := c.Parameters(request)
	if err != nil {
		t.Fatalf("unexpected error %v", err)
	}
	expected := mustValue(t, want).(*jsonObject)
	for _, k := range expected.Keys() {
		w, _ := expected.Get(k)
		g, _ := got.Get(k)
		if stringifyJS(w) != stringifyJS(g) {
			t.Fatalf("%s: got %s want %s (all %s)", k, stringifyJS(g), stringifyJS(w), stringifyJS(got))
		}
	}
}

func expectEqual(t *testing.T, c *CuaCoordinates, request CuaOperation, want string) {
	t.Helper()
	got, err := c.Parameters(request)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	_ = json.Unmarshal([]byte(stringifyJS(got)), &a)
	_ = json.Unmarshal([]byte(want), &b)
	if stringifyJS(fromPlain(a)) != stringifyJS(fromPlain(b)) {
		t.Fatalf("got %s want %s", stringifyJS(got), want)
	}
}

func expectThrow(t *testing.T, c *CuaCoordinates, request CuaOperation, code string) {
	t.Helper()
	_, err := c.Parameters(request)
	if err == nil || !strings.Contains(err.Error(), code) {
		t.Fatalf("expected %s, got %v", code, err)
	}
}

func TestCoordinatesDistinctWindowsIndependentlyMapped(t *testing.T) {
	c := NewCuaCoordinates()
	c.Screenshot(coordHandle, "window-main", frameSize{640, 480}, frameSize{640, 480})
	c.Screenshot(coordHandle, "window-secondary", frameSize{1280, 960}, frameSize{640, 480})
	expectMatch(t, c, coordCall(t, "click", `{"windowId":"window-main","x":10,"y":20}`), `{"windowId":"window-main","x":10,"y":20}`)
	expectMatch(t, c, coordCall(t, "click", `{"windowId":"window-secondary","x":10,"y":20}`), `{"windowId":"window-secondary","x":20,"y":40}`)
	c.Observe(coordHandle, nil, "window-main", true)
	expectThrow(t, c, coordCall(t, "click", `{"windowId":"window-main","x":10,"y":20}`), "STALE_SNAPSHOT")
	expectMatch(t, c, coordCall(t, "click", `{"windowId":"window-secondary","x":10,"y":20}`), `{"windowId":"window-secondary","x":20,"y":40}`)
}

func TestCoordinatesRetinaAndDownscaledMapToSamePoint(t *testing.T) {
	c := NewCuaCoordinates()
	for _, pixels := range []frameSize{{1280, 960}, {320, 240}} {
		c.Screenshot(coordHandle, "7", frameSize{640, 480}, pixels)
		for _, method := range []string{"click", "mouseMove", "scroll"} {
			extra := ""
			if method == "scroll" {
				extra = `,"deltaLinesX":0,"deltaLinesY":-1`
			}
			request := coordCall(t, method, `{"x":`+jsNumber(pixels.width/2)+`,"y":`+jsNumber(pixels.height/4)+extra+`}`)
			expectMatch(t, c, request, `{"x":320,"y":120}`)
		}
	}
}

func TestCoordinatesThousandthScalingAcrossResolutions(t *testing.T) {
	for _, method := range []string{"click", "mouseMove", "scroll"} {
		t.Run(method, func(t *testing.T) {
			c := NewCuaCoordinates()
			c.Observe(coordHandle, geometry(1200, 900), "", false)
			extra := `"relative":true`
			if method == "scroll" {
				extra += `,"deltaLinesX":0,"deltaLinesY":-1`
			}
			assertPoints := func() {
				expectMatch(t, c, coordCall(t, method, `{`+extra+`,"x":500,"y":250}`), `{"x":600,"y":225}`)
				expectMatch(t, c, coordCall(t, method, `{`+extra+`,"x":999,"y":999}`), `{"x":1198.8,"y":899}`)
				expectMatch(t, c, coordCall(t, method, `{`+extra+`,"x":0,"y":0}`), `{"x":0,"y":0}`)
			}
			assertPoints()
			for _, image := range []frameSize{{2400, 1800}, {300, 225}} {
				c.Screenshot(coordHandle, "7", frameSize{1200, 900}, image)
				assertPoints()
			}
		})
	}
}

func TestCoordinatesRelativeDragAndOnePointWindow(t *testing.T) {
	c := NewCuaCoordinates()
	c.Observe(coordHandle, geometry(1200, 900), "", false)
	expectEqual(t, c, coordCall(t, "drag", `{"fromX":0,"fromY":250,"toX":999,"toY":500,"relative":true}`),
		`{"appHandle":"app","windowId":"7","fromX":0,"fromY":225,"toX":1198.8,"toY":450}`)
	c.Observe(coordHandle, geometry(1, 1), "", false)
	expectMatch(t, c, coordCall(t, "click", `{"x":999,"y":999,"relative":true}`), `{"x":0,"y":0}`)
}

func TestCoordinatesDragEndpointsPreserveOptions(t *testing.T) {
	c := NewCuaCoordinates()
	c.Screenshot(coordHandle, "7", frameSize{640, 480}, frameSize{1280, 960})
	expectEqual(t, c, coordCall(t, "drag", `{"fromX":320,"fromY":240,"toX":640,"toY":480,"relative":false,"snapshotId":"snapshot","mouseButton":"right","modifiers":["shift"]}`),
		`{"appHandle":"app","windowId":"7","fromX":160,"fromY":120,"toX":320,"toY":240,"snapshotId":"snapshot","mouseButton":"right","modifiers":["shift"]}`)
}

func TestCoordinatesMovementKeepsPixelsResizeAndCloseInvalidate(t *testing.T) {
	c := NewCuaCoordinates()
	c.Screenshot(coordHandle, "7", frameSize{640, 480}, frameSize{1280, 960})
	request := coordCall(t, "click", `{"x":640,"y":480}`)
	c.Observe(coordHandle, geometry(640, 480), "", false) // moved to x=-900; only size matters
	expectMatch(t, c, request, `{"x":320,"y":240}`)
	c.Observe(coordHandle, geometry(800, 600), "", false)
	expectThrow(t, c, request, "SCREENSHOT_REQUIRED")
	expectMatch(t, c, coordCall(t, "click", `{"x":999,"y":999,"relative":true}`), `{"x":799,"y":599}`)
	c.Observe(coordHandle, nil, "", false)
	expectThrow(t, c, request, "STALE_SNAPSHOT")
}

func TestCoordinatesRejectUnobservedEmptyAndOutOfImage(t *testing.T) {
	c := NewCuaCoordinates()
	expectThrow(t, c, coordCall(t, "mouseMove", `{"x":1,"y":1}`), "STALE_SNAPSHOT")
	c.Observe(coordHandle, geometry(0, 480), "", false)
	expectThrow(t, c, coordCall(t, "mouseMove", `{"x":0,"y":0,"relative":true}`), "STALE_SNAPSHOT")
	c.Observe(coordHandle, geometry(640, 0), "", false)
	expectThrow(t, c, coordCall(t, "mouseMove", `{"x":0,"y":0,"relative":true}`), "STALE_SNAPSHOT")
	c.Screenshot(coordHandle, "7", frameSize{640, 480}, frameSize{320, 240})
	expectThrow(t, c, coordCall(t, "click", `{"x":320,"y":0}`), "INVALID_ARGUMENT")
	expectThrow(t, c, coordCall(t, "click", `{"x":0,"y":240}`), "INVALID_ARGUMENT")
}

func TestCoordinatesIndependentAppsAndElementActionsUnchanged(t *testing.T) {
	c := NewCuaCoordinates()
	c.Observe(coordHandle, geometry(640, 480), "", false)
	c.Screenshot(coordHandle, "7", frameSize{640, 480}, frameSize{1280, 960})
	c.Screenshot("other", "7", frameSize{100, 100}, frameSize{100, 100})
	expectMatch(t, c, coordCall(t, "click", `{"x":640,"y":480}`), `{"x":320,"y":240}`)
	request := parseOperation(t, Request, mustValue(t, `{"method":"mouseMove","params":{"appHandle":"app","snapshotId":"s","elementId":"2"}}`))
	got, err := c.Parameters(request)
	if err != nil || stringifyJS(got) != stringifyJS(request.Params) {
		t.Fatalf("got %v %v", stringifyJS(got), err)
	}
}

func TestCoordinatesScopedObservationOnlyRemovesScopedWindow(t *testing.T) {
	c := NewCuaCoordinates()
	c.Screenshot(coordHandle, "7", frameSize{640, 480}, frameSize{1280, 960})
	c.Observe(coordHandle, []windowGeometry{{windowID: "8", width: 640, height: 480}}, "8", true)
	expectMatch(t, c, coordCall(t, "click", `{"x":640,"y":480}`), `{"x":320,"y":240}`)
	c.Observe(coordHandle, nil, "8", true)
	expectMatch(t, c, coordCall(t, "click", `{"x":640,"y":480}`), `{"x":320,"y":240}`)
	c.Observe(coordHandle, nil, "7", true)
	expectThrow(t, c, coordCall(t, "click", `{"x":0,"y":0}`), "STALE_SNAPSHOT")
}
