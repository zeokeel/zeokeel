// Port of DSH packages/experimental/cua/src/native-observation.ts.
//
// Host-only decoding of native window observations before tool results
// reach a caller.

package cua

var (
	nativeWindows = zArray(windowRecord.Extend("cacheOnly", zOptional(zLit(true))))
	nativeState   = StateResult.Extend("windows", nativeWindows)
)

func windowGeometries(windows []any) []windowGeometry {
	out := make([]windowGeometry, 0, len(windows))
	for _, item := range windows {
		window := item.(*jsonObject)
		id, _ := window.Get("windowId")
		bounds, _ := window.Get("bounds")
		b := bounds.(*jsonObject)
		width, _ := b.Get("width")
		height, _ := b.Get("height")
		out = append(out, windowGeometry{windowID: id.(string), width: width.(float64), height: height.(float64)})
	}
	return out
}

// observeNativeWindows keeps geometry for every live window but returns only
// discovered or explicitly selected windows, with private fields removed.
func observeNativeWindows(request CuaOperation, result any, coordinates *CuaCoordinates) (any, error) {
	appHandle, _ := request.stringParam("appHandle")
	selected, hasSelected := request.stringParam("windowId")
	observe := func(windows []any) []any {
		coordinates.Observe(CuaAppHandle(appHandle), windowGeometries(windows), selected, hasSelected)
		out := []any{}
		for _, item := range windows {
			window := item.(*jsonObject)
			cacheOnly, _ := window.Get("cacheOnly")
			id, _ := window.Get("windowId")
			if cacheOnly == true && !(hasSelected && id == selected) {
				continue
			}
			public := window.Clone()
			public.Delete("cacheOnly")
			out = append(out, public)
		}
		return out
	}
	if request.Method == "listWindows" {
		parsed, err := zParse(nativeWindows, result)
		if err != nil {
			return nil, err
		}
		return observe(parsed.([]any)), nil
	}
	parsed, err := zParse(nativeState, result)
	if err != nil {
		return nil, err
	}
	state := parsed.(*jsonObject)
	stateHandle, _ := state.Get("appHandle")
	stateWindow, _ := state.Get("windowId")
	var expected any
	if hasSelected {
		expected = selected
	}
	if stateHandle != appHandle || stateWindow != expected {
		return nil, NewNativeError("NATIVE_PROTOCOL", "Native observation belongs to another application or window", nil)
	}
	windows, _ := state.Get("windows")
	out := state.Clone()
	out.Set("windows", observe(windows.([]any)))
	return out, nil
}
