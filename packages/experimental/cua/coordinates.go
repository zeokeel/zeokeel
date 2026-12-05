// Port of DSH packages/experimental/cua/src/coordinates.ts.
//
// Agent-owned mapping from observed screenshot pixels or integer ratios to
// native window coordinates.

package cua

import (
	"math"
	"sync"
)

// CuaOperation is one admitted operation (the parsed request): its method
// and its ordered parameters.
type CuaOperation struct {
	Method string
	Params *jsonObject
}

func (o CuaOperation) stringParam(name string) (string, bool) {
	v, ok := o.Params.Get(name)
	s, isString := v.(string)
	return s, ok && isString
}

func (o CuaOperation) numberParam(name string) float64 {
	v, _ := o.Params.Get(name)
	f, _ := v.(float64)
	return f
}

type frameSize struct{ width, height float64 }

type frame struct {
	width, height float64
	image         *frameSize
}

// CuaCoordinates tracks only the current window geometry and last
// successfully prepared screenshot.
type CuaCoordinates struct {
	mu           sync.Mutex
	applications map[CuaAppHandle]map[string]frame
}

// NewCuaCoordinates returns an empty coordinate cache.
func NewCuaCoordinates() *CuaCoordinates {
	return &CuaCoordinates{applications: map[CuaAppHandle]map[string]frame{}}
}

// windowGeometry is the observed part of one window record.
type windowGeometry struct {
	windowID      string
	width, height float64
}

// Observe invalidates screenshot mappings when a window closes or changes
// size. selected is the window of a scoped observation; "" (hasSelected
// false) means a complete application inventory.
func (c *CuaCoordinates) Observe(appHandle CuaAppHandle, windows []windowGeometry, selected string, hasSelected bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	previous := c.applications[appHandle]
	current := map[string]frame{}
	if hasSelected {
		for k, v := range previous {
			current[k] = v
		}
		found := false
		for _, window := range windows {
			if window.windowID == selected {
				found = true
			}
		}
		if !found {
			delete(current, selected)
		}
	}
	for _, window := range windows {
		old, ok := previous[window.windowID]
		if ok && old.width == window.width && old.height == window.height {
			current[window.windowID] = old
		} else {
			current[window.windowID] = frame{width: window.width, height: window.height}
		}
	}
	c.applications[appHandle] = current
}

// Screenshot binds the exact image delivered to the model to its native
// window size.
func (c *CuaCoordinates) Screenshot(appHandle CuaAppHandle, windowID string, bounds, image frameSize) {
	c.mu.Lock()
	defer c.mu.Unlock()
	frames := c.applications[appHandle]
	if frames == nil {
		frames = map[string]frame{}
		c.applications[appHandle] = frames
	}
	frames[windowID] = frame{width: bounds.width, height: bounds.height, image: &frameSize{image.width, image.height}}
}

// Parameters converts admitted coordinate arguments once, before native
// dispatch, returning native parameters with Host-only coordinate options
// removed.
func (c *CuaCoordinates) Parameters(request CuaOperation) (*jsonObject, error) {
	params := request.Params
	native := params.Clone()
	if !params.Has("x") && !params.Has("fromX") {
		return native, nil
	}
	appHandle, _ := request.stringParam("appHandle")
	windowID, _ := request.stringParam("windowId")
	c.mu.Lock()
	fr, ok := c.applications[CuaAppHandle(appHandle)][windowID]
	c.mu.Unlock()
	if !ok || fr.width <= 0 || fr.height <= 0 {
		return nil, NewNativeError("STALE_SNAPSHOT", "Read fresh window state before coordinate input", nil)
	}
	relativeValue, _ := params.Get("relative")
	relative := relativeValue == true
	if !relative && fr.image == nil {
		return nil, NewNativeError("SCREENSHOT_REQUIRED", "Take a fresh screenshot before using absolute pixel coordinates", nil)
	}
	convert := func(value float64, width bool) (float64, error) {
		axis := fr.height
		if width {
			axis = fr.width
		}
		pixels := axis
		if fr.image != nil {
			pixels = fr.image.height
			if width {
				pixels = fr.image.width
			}
		}
		if relative {
			return math.Min(value/1000*axis, math.Max(0, axis-1)), nil
		}
		if value >= pixels {
			return 0, NewNativeError("INVALID_ARGUMENT", "Coordinate is outside the latest screenshot", nil)
		}
		return value * axis / pixels, nil
	}
	native.Delete("relative")
	var names []string
	if params.Has("x") {
		names = []string{"x", "y"}
	} else {
		names = []string{"fromX", "fromY", "toX", "toY"}
	}
	for _, name := range names {
		value, err := convert(request.numberParam(name), name == "x" || name == "fromX" || name == "toX")
		if err != nil {
			return nil, err
		}
		native.Set(name, value)
	}
	return native, nil
}
