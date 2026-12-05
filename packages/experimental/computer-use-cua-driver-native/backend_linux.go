// Go-only: the Linux/X11 desktop backend.
//
// Zero cgo (HANDOFF §7 D24) rules out calling libX11/libXtst directly, so the
// backend drives the two executables this platform already ships: `xdotool`
// (window inventory, pointer and keyboard delivery, addressed to the window so
// input stays in the background) and ImageMagick's `import` (PNG capture from a
// window id). A missing `xdotool` is a build/host limitation that rejects
// activation with DSH-style guidance; a missing `import` only disables
// screenshots so the acting tools still work.

//go:build linux

package computerusecuadrivernative

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
)

// X11 button numbers.
const (
	x11ButtonLeft   = "1"
	x11ButtonMiddle = "2"
	x11ButtonRight  = "3"
	x11ScrollUp     = "4"
	x11ScrollDown   = "5"
	x11ScrollLeft   = "6"
	x11ScrollRight  = "7"
)

// x11Backend is the Linux/X11 backend.
type x11Backend struct {
	xdotool string
	capture string
}

// newPlatformBackend builds the Linux backend when its executables exist.
func newPlatformBackend() (Backend, error) {
	xdotool, err := exec.LookPath("xdotool")
	if err != nil {
		return nil, &UnavailableError{
			Platform: "linux",
			Reason:   "the `xdotool` executable was not found in PATH",
			Hint:     "Install it (for example `apt-get install xdotool`) or mount the installed Cua Driver MCP provider (@deepseek-ai/dsh-experimental-computer-use-cua-driver-mcp) instead.",
		}
	}
	backend := &x11Backend{xdotool: xdotool}
	if capture, lookupErr := exec.LookPath("import"); lookupErr == nil {
		backend.capture = capture
	}
	return backend, nil
}

// Name implements Backend.
func (*x11Backend) Name() string { return "x11" }

// Delivery implements Backend: `xdotool --window` addresses events to the
// window, so no pointer capture or foreground focus is required.
func (*x11Backend) Delivery() string { return "background" }

// Shutdown implements Backend: the backend owns no child process.
func (*x11Backend) Shutdown(context.Context) error { return nil }

// requireDisplay rejects calls outside a graphical session.
func (b *x11Backend) requireDisplay() error {
	if strings.TrimSpace(os.Getenv("DISPLAY")) == "" {
		return errors.New("no X display is available (DISPLAY is unset); start the host inside a graphical session")
	}
	return nil
}

// requireCapture rejects screenshots when ImageMagick is not installed.
func (b *x11Backend) requireCapture() error {
	if b.capture == "" {
		return &FacilityUnavailable{Facility: "window capture needs ImageMagick's `import` executable"}
	}
	return nil
}

// run executes one xdotool command and returns its trimmed stdout.
func (b *x11Backend) run(ctx context.Context, arguments ...string) (string, error) {
	if err := b.requireDisplay(); err != nil {
		return "", err
	}
	command := exec.CommandContext(ctx, b.xdotool, arguments...)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return "", fmt.Errorf("xdotool %s: %s", strings.Join(arguments, " "), message)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// searchWindows lists visible window ids; an empty pattern matches every
// window.
func (b *x11Backend) searchWindows(ctx context.Context, onlyVisible bool) ([]uint64, error) {
	arguments := []string{"search"}
	if onlyVisible {
		arguments = append(arguments, "--onlyvisible")
	}
	arguments = append(arguments, "--name", ".*")
	output, err := b.run(ctx, arguments...)
	if err != nil {
		return nil, err
	}
	var windows []uint64
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		id, parseErr := strconv.ParseUint(line, 10, 64)
		if parseErr != nil {
			continue
		}
		windows = append(windows, id)
	}
	sort.Slice(windows, func(first, second int) bool { return windows[first] < windows[second] })
	return windows, nil
}

// title reads one window title.
func (b *x11Backend) title(ctx context.Context, window uint64) string {
	output, err := b.run(ctx, "getwindowname", strconv.FormatUint(window, 10))
	if err != nil {
		return ""
	}
	return output
}

// pid reads one window's owning process id.
func (b *x11Backend) pid(ctx context.Context, window uint64) int {
	output, err := b.run(ctx, "getwindowpid", strconv.FormatUint(window, 10))
	if err != nil {
		return 0
	}
	value, parseErr := strconv.Atoi(strings.TrimSpace(output))
	if parseErr != nil {
		return 0
	}
	return value
}

// bounds reads one window rectangle.
func (b *x11Backend) bounds(ctx context.Context, window uint64) Bounds {
	output, err := b.run(ctx, "getwindowgeometry", "--shell", strconv.FormatUint(window, 10))
	if err != nil {
		return Bounds{}
	}
	bounds := Bounds{}
	for _, line := range strings.Split(output, "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if !found {
			continue
		}
		number, parseErr := strconv.Atoi(strings.TrimSpace(value))
		if parseErr != nil {
			continue
		}
		switch key {
		case "X":
			bounds.X = number
		case "Y":
			bounds.Y = number
		case "WIDTH":
			bounds.Width = number
		case "HEIGHT":
			bounds.Height = number
		}
	}
	return bounds
}

// appName reads the owning process's command name.
func appName(pid int) string {
	if pid <= 0 {
		return ""
	}
	content, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(content))
}

// Windows implements Backend.
func (b *x11Backend) Windows(ctx context.Context, filter WindowFilter) ([]WindowInfo, error) {
	if filter.Visible != nil && !*filter.Visible {
		return nil, &FacilityUnavailable{Facility: "hidden windows are not enumerable on this X11 host"}
	}
	windows, err := b.searchWindows(ctx, true)
	if err != nil {
		return nil, err
	}
	infos := make([]WindowInfo, 0, len(windows))
	for _, window := range windows {
		pid := b.pid(ctx, window)
		app := appName(pid)
		if filter.App != "" && !strings.Contains(strings.ToLower(app), strings.ToLower(filter.App)) {
			continue
		}
		infos = append(infos, WindowInfo{
			PID: pid, WindowID: window, App: app,
			Title:  b.title(ctx, window),
			Bounds: b.bounds(ctx, window),
		})
	}
	return infos, nil
}

// Capture implements Backend.
func (b *x11Backend) Capture(ctx context.Context, ref WindowRef) (*Capture, error) {
	if err := b.requireDisplay(); err != nil {
		return nil, err
	}
	if err := b.requireCapture(); err != nil {
		return nil, err
	}
	if ref.PID <= 0 || ref.WindowID == 0 {
		return nil, errors.New("window not found; discover it with list_windows")
	}
	command := exec.CommandContext(ctx, b.capture, "-window", strconv.FormatUint(ref.WindowID, 10), "png:-")
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return nil, fmt.Errorf("import -window %d: %s", ref.WindowID, message)
	}
	decoded, err := png.Decode(bytes.NewReader(stdout.Bytes()))
	if err != nil {
		return nil, fmt.Errorf("the captured window is not a PNG image: %w", err)
	}
	bounds := decoded.Bounds()
	return &Capture{
		PNG:    stdout.Bytes(),
		Width:  bounds.Dx(),
		Height: bounds.Dy(),
		Title:  b.title(ctx, ref.WindowID),
		Bounds: b.bounds(ctx, ref.WindowID),
	}, nil
}

// Permissions implements Backend: X11 has no per-application grants, so the
// report reflects what this host can actually do.
func (b *x11Backend) Permissions(context.Context, bool) (Permissions, error) {
	permissions := Permissions{Platform: "linux"}
	if strings.TrimSpace(os.Getenv("DISPLAY")) != "" {
		permissions.Input = true
		permissions.ScreenCapture = b.capture != ""
	}
	switch {
	case !permissions.Input:
		permissions.Detail = "No DISPLAY is set: start the host inside a graphical session."
	case !permissions.ScreenCapture:
		permissions.Detail = "Screenshots need ImageMagick's `import` executable in PATH."
	}
	return permissions, nil
}

// Click implements Backend.
func (b *x11Backend) Click(ctx context.Context, ref WindowRef, at Point, button Button, count int) error {
	if err := b.pointerTo(ctx, ref, at); err != nil {
		return err
	}
	number := x11ButtonLeft
	switch button {
	case ButtonRight:
		number = x11ButtonRight
	case ButtonMiddle:
		number = x11ButtonMiddle
	case ButtonLeft:
	default:
		return fmt.Errorf("unsupported button %q", string(button))
	}
	for click := 0; click < count; click++ {
		if _, err := b.run(ctx, "click", "--window", strconv.FormatUint(ref.WindowID, 10), number); err != nil {
			return err
		}
	}
	return nil
}

// Move implements Backend.
func (b *x11Backend) Move(ctx context.Context, ref WindowRef, at Point) error {
	return b.pointerTo(ctx, ref, at)
}

// pointerTo positions the pointer inside the window.
func (b *x11Backend) pointerTo(ctx context.Context, ref WindowRef, at Point) error {
	if ref.PID <= 0 || ref.WindowID == 0 {
		return errors.New("window not found; discover it with list_windows")
	}
	_, err := b.run(ctx, "mousemove", "--window", strconv.FormatUint(ref.WindowID, 10),
		"--sync", formatNumber(at.X), formatNumber(at.Y))
	return err
}

// Scroll implements Backend.
func (b *x11Backend) Scroll(ctx context.Context, ref WindowRef, at Point, dx, dy float64) error {
	if err := b.pointerTo(ctx, ref, at); err != nil {
		return err
	}
	window := strconv.FormatUint(ref.WindowID, 10)
	if err := b.wheel(ctx, window, dy < 0, x11ScrollUp, x11ScrollDown, dy); err != nil {
		return err
	}
	return b.wheel(ctx, window, dx < 0, x11ScrollLeft, x11ScrollRight, dx)
}

// wheel repeats one wheel button the requested number of steps.
func (b *x11Backend) wheel(ctx context.Context, window string, negative bool, negativeButton, positiveButton string, steps float64) error {
	button := positiveButton
	if negative {
		button = negativeButton
	}
	repeats := int(steps)
	if repeats < 0 {
		repeats = -repeats
	}
	if repeats == 0 {
		return nil
	}
	_, err := b.run(ctx, "click", "--window", window, "--repeat", strconv.Itoa(repeats), "--delay", "0", button)
	return err
}

// Type implements Backend.
func (b *x11Backend) Type(ctx context.Context, ref WindowRef, text string) error {
	if ref.PID <= 0 || ref.WindowID == 0 {
		return errors.New("window not found; discover it with list_windows")
	}
	if text == "" {
		return nil
	}
	_, err := b.run(ctx, "type", "--window", strconv.FormatUint(ref.WindowID, 10),
		"--clearmodifiers", "--delay", "0", "--", text)
	return err
}

// Key implements Backend: one chord, modifiers first.
func (b *x11Backend) Key(ctx context.Context, ref WindowRef, keys []string) error {
	if ref.PID <= 0 || ref.WindowID == 0 {
		return errors.New("window not found; discover it with list_windows")
	}
	if len(keys) == 0 {
		return errors.New("keys must list at least one key")
	}
	_, err := b.run(ctx, "key", "--window", strconv.FormatUint(ref.WindowID, 10),
		"--clearmodifiers", "--delay", "0", strings.Join(keys, "+"))
	return err
}
