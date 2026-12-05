// Go-only: the platform base that replaces Cua Driver's native SDK.
//
// DSH embeds `@trycua/cua-driver`, a Rust core loaded through uniffi: the SDK
// owns window discovery, screenshot capture, accessibility snapshots and input
// delivery. ZeoKeel has no Node and forbids cgo (HANDOFF §7 D9/D24), so the same
// host behaviour is kept and only the bottom layer changes: one `Backend`
// interface with three platform implementations.
//
//	Linux/X11  — the `xdotool` and ImageMagick `import` executables
//	Windows    — user32/gdi32 through golang.org/x/sys/windows lazy procs
//	macOS      — unavailable without cgo (AppKit/CoreGraphics are not reachable
//	             through golang.org/x/sys/unix), reported as a facility error
//
// Everything above this file (tool catalog, argument resolution, MCP result
// construction, coordinate mapping, availability classification) is platform
// independent and covered by tests with a fake backend.

package computerusecuadrivernative

import (
	"context"
	"errors"
	"fmt"
)

// Point is a window-relative or screen position in pixels.
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// WindowRef selects one desktop window.
type WindowRef struct {
	PID      int    `json:"pid"`
	WindowID uint64 `json:"window_id"`
}

// Bounds is a window rectangle in screen pixels.
type Bounds struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// WindowInfo is one window in the driver's inventory.
type WindowInfo struct {
	PID      int    `json:"pid"`
	WindowID uint64 `json:"window_id"`
	App      string `json:"app"`
	Title    string `json:"title"`
	Bounds   Bounds `json:"bounds"`
}

// WindowFilter narrows the inventory.
type WindowFilter struct {
	App     string
	Visible *bool
}

// Capture is one window screenshot with its encoded size.
type Capture struct {
	PNG    []byte
	Width  int
	Height int
	Title  string
	Bounds Bounds
}

// Permissions is the host desktop permission state.
type Permissions struct {
	Platform      string `json:"platform"`
	ScreenCapture bool   `json:"screen_capture"`
	Input         bool   `json:"input"`
	Accessibility bool   `json:"accessibility"`
	Detail        string `json:"detail,omitempty"`
}

// Button names the pointer button a click targets.
type Button string

// The pointer buttons the click tool accepts.
const (
	ButtonLeft   Button = "left"
	ButtonRight  Button = "right"
	ButtonMiddle Button = "middle"
)

// Backend is the platform desktop driver: the Go replacement for the Cua
// Driver native SDK handle.
type Backend interface {
	// Name is the platform implementation name used in diagnostics.
	Name() string
	// Delivery is how this platform delivers input: "background" when events
	// are addressed to the window, "foreground" when the pointer must move.
	Delivery() string
	// Windows lists the windows the filter selects.
	Windows(ctx context.Context, filter WindowFilter) ([]WindowInfo, error)
	// Capture returns one window screenshot as PNG.
	Capture(ctx context.Context, ref WindowRef) (*Capture, error)
	// Permissions reads (and, when prompt is true, requests) the host desktop
	// grants.
	Permissions(ctx context.Context, prompt bool) (Permissions, error)
	// Click delivers a click at a window-relative point.
	Click(ctx context.Context, ref WindowRef, at Point, button Button, count int) error
	// Move delivers a pointer move.
	Move(ctx context.Context, ref WindowRef, at Point) error
	// Scroll delivers a wheel scroll at a window-relative point.
	Scroll(ctx context.Context, ref WindowRef, at Point, dx, dy float64) error
	// Type delivers literal text.
	Type(ctx context.Context, ref WindowRef, text string) error
	// Key delivers one key chord (modifiers first, e.g. ctrl+l).
	Key(ctx context.Context, ref WindowRef, keys []string) error
	// Shutdown releases platform resources (never the host desktop itself).
	Shutdown(ctx context.Context) error
}

// FacilityUnavailable is DSH's `facility_unavailable` failure: the platform can
// do other operations but not this one (the upstream SDK reports the same word
// for cursor-overlay operations on a headless macOS host).
type FacilityUnavailable struct{ Facility string }

// Error reports DSH's literal diagnostic word followed by the facility.
func (e *FacilityUnavailable) Error() string { return "facility_unavailable: " + e.Facility }

// UnavailableError is a platform/build limitation that prevents activation: the
// Go replacement cannot drive this desktop at all. It carries the actionable
// guidance DSH gives when the native library cannot be created.
type UnavailableError struct {
	// Platform is the GOOS the provider runs on.
	Platform string
	// Reason names the missing capability.
	Reason string
	// Hint is the actionable next step (install or use another provider).
	Hint string
}

// Error renders one actionable sentence.
func (e *UnavailableError) Error() string {
	return fmt.Sprintf("Cua Driver native computer use is unavailable on %s: %s. %s", e.Platform, e.Reason, e.Hint)
}

// IsUnavailable reports whether err is a platform/build limitation.
func IsUnavailable(err error) bool {
	var unavailable *UnavailableError
	return errors.As(err, &unavailable)
}

// IsFacilityUnavailable reports whether err is one unsupported operation.
func IsFacilityUnavailable(err error) bool {
	var unavailable *FacilityUnavailable
	return errors.As(err, &unavailable)
}

// newBackend builds the platform backend. It is a variable so tests can install
// a fake desktop (the Go seam replacing DSH's `vi.mock('@trycua/cua-driver')`).
var newBackend = newPlatformBackend
