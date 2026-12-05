// Go-only: the Windows desktop backend.
//
// Zero cgo (HANDOFF §7 D24): user32/gdi32 are reached through
// golang.org/x/sys/windows, partly through its generated wrappers and partly
// through lazy system DLL procs (the same pattern packages/fs/fs-local uses for
// its Win32 helpers).
//
//   inventory   EnumWindows + GetWindowTextW + GetWindowRect
//   capture     PrintWindow into a DIB section (BitBlt from the window DC when
//               PrintWindow refuses), PNG through the standard library
//   input       SetCursorPos + mouse_event for pointer delivery, SendInput with
//               KEYEVENTF_UNICODE for text and virtual-key chords for keys
//
// Windows input moves the shared pointer, so delivery is reported as
// "foreground". Cross-compiled and vetted on Linux; real execution is a
// Windows-only verification item (PARITY §偏差).

//go:build windows

package computerusecuadrivernative

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")

	procGetWindowTextW   = user32.NewProc("GetWindowTextW")
	procGetWindowRect    = user32.NewProc("GetWindowRect")
	procGetDC            = user32.NewProc("GetDC")
	procGetWindowDC      = user32.NewProc("GetWindowDC")
	procReleaseDC        = user32.NewProc("ReleaseDC")
	procPrintWindow      = user32.NewProc("PrintWindow")
	procSetCursorPos     = user32.NewProc("SetCursorPos")
	procMouseEvent       = user32.NewProc("mouse_event")
	procSendInput        = user32.NewProc("SendInput")
	procCreateCompatible = gdi32.NewProc("CreateCompatibleDC")
	procCreateDIBSection = gdi32.NewProc("CreateDIBSection")
	procSelectObject     = gdi32.NewProc("SelectObject")
	procDeleteObject     = gdi32.NewProc("DeleteObject")
	procDeleteDC         = gdi32.NewProc("DeleteDC")
	procBitBlt           = gdi32.NewProc("BitBlt")
	procGdiFlush         = gdi32.NewProc("GdiFlush")
)

// GDI and input constants.
const (
	biRGB             = 0
	dibRGBColors      = 0
	srcCopy           = 0x00CC0020
	pwRenderFull      = 0x00000002
	mouseEventLeftDn  = 0x0002
	mouseEventLeftUp  = 0x0004
	mouseEventRightDn = 0x0008
	mouseEventRightUp = 0x0010
	mouseEventMidDn   = 0x0020
	mouseEventMidUp   = 0x0040
	mouseEventWheel   = 0x0800
	mouseEventHWheel  = 0x01000
	wheelStep         = 120
	keyEventKeyUp     = 0x0002
	keyEventUnicode   = 0x0004
	inputKeyboard     = 1
)

// rect is one Win32 RECT.
type rect struct {
	Left, Top, Right, Bottom int32
}

// bitmapInfoHeader is BITMAPINFOHEADER.
type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

// keybdInput is KEYBDINPUT inside the SendInput INPUT union.
type keybdInput struct {
	Vk        uint16
	Scan      uint16
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

// input is one SendInput INPUT record (type, alignment padding, union). The
// record is sized for 64-bit windows: INPUT is 40 bytes there and 28 on 386,
// and ZeoKeel ships amd64/arm64 only.
type input struct {
	Type uint32
	_    uint32
	Data [32]byte
}

// windowsBackend is the Windows backend.
type windowsBackend struct{}

// newPlatformBackend builds the Windows backend.
func newPlatformBackend() (Backend, error) {
	if err := user32.Load(); err != nil {
		return nil, &UnavailableError{Platform: "windows", Reason: "user32.dll could not be loaded: " + err.Error(),
			Hint: "Run the host in an interactive desktop session."}
	}
	if err := gdi32.Load(); err != nil {
		return nil, &UnavailableError{Platform: "windows", Reason: "gdi32.dll could not be loaded: " + err.Error(),
			Hint: "Run the host in an interactive desktop session."}
	}
	return &windowsBackend{}, nil
}

// Name implements Backend.
func (*windowsBackend) Name() string { return "win32" }

// Delivery implements Backend: SetCursorPos/mouse_event move the shared pointer.
func (*windowsBackend) Delivery() string { return "foreground" }

// Shutdown implements Backend.
func (*windowsBackend) Shutdown(context.Context) error { return nil }

// windowText reads one window title.
func windowText(hwnd windows.HWND) string {
	buffer := make([]uint16, 512)
	length, _, _ := procGetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	if length == 0 {
		return ""
	}
	return windows.UTF16ToString(buffer[:length])
}

// windowRect reads one window rectangle.
func windowRect(hwnd windows.HWND) (rect, bool) {
	var value rect
	ok, _, _ := procGetWindowRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&value)))
	return value, ok != 0
}

// processName reads the owning executable's base name.
func processName(pid uint32) string {
	if pid == 0 {
		return ""
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(handle)
	buffer := make([]uint16, windows.MAX_PATH)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(handle, 0, &buffer[0], &size); err != nil {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(buffer[:size]))
}

// Windows implements Backend.
func (*windowsBackend) Windows(ctx context.Context, filter WindowFilter) ([]WindowInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var infos []WindowInfo
	var visitErr error
	callback := syscall.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		if ctx.Err() != nil {
			return 0
		}
		if filter.Visible != nil && windows.IsWindowVisible(hwnd) != *filter.Visible {
			return 1
		}
		var pid uint32
		if _, err := windows.GetWindowThreadProcessId(hwnd, &pid); err != nil {
			return 1
		}
		app := processName(pid)
		if filter.App != "" && !strings.Contains(strings.ToLower(app), strings.ToLower(filter.App)) {
			return 1
		}
		bounds, ok := windowRect(hwnd)
		if !ok {
			return 1
		}
		infos = append(infos, WindowInfo{
			PID: int(pid), WindowID: uint64(hwnd), App: app,
			Title: windowText(hwnd),
			Bounds: Bounds{
				X: int(bounds.Left), Y: int(bounds.Top),
				Width: int(bounds.Right - bounds.Left), Height: int(bounds.Bottom - bounds.Top),
			},
		})
		return 1
	})
	if err := windows.EnumWindows(callback, nil); err != nil {
		visitErr = err
	}
	if visitErr != nil {
		return nil, visitErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return infos, nil
}

// Capture implements Backend.
func (*windowsBackend) Capture(ctx context.Context, ref WindowRef) (*Capture, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ref.PID <= 0 || ref.WindowID == 0 {
		return nil, errors.New("window not found; discover it with list_windows")
	}
	hwnd := windows.HWND(ref.WindowID)
	bounds, ok := windowRect(hwnd)
	if !ok {
		return nil, errors.New("window not found; discover it with list_windows")
	}
	width := int(bounds.Right - bounds.Left)
	height := int(bounds.Bottom - bounds.Top)
	if width <= 0 || height <= 0 {
		return nil, errors.New("the window has no drawable area")
	}
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return nil, errors.New("the desktop device context is unavailable")
	}
	defer procReleaseDC.Call(0, screenDC)
	memoryDC, _, _ := procCreateCompatible.Call(screenDC)
	if memoryDC == 0 {
		return nil, errors.New("a memory device context could not be created")
	}
	defer procDeleteDC.Call(memoryDC)

	header := bitmapInfoHeader{
		Size: uint32(unsafe.Sizeof(bitmapInfoHeader{})), Width: int32(width), Height: -int32(height),
		Planes: 1, BitCount: 32, Compression: biRGB,
	}
	var bits unsafe.Pointer
	dib, _, _ := procCreateDIBSection.Call(memoryDC, uintptr(unsafe.Pointer(&header)), dibRGBColors,
		uintptr(unsafe.Pointer(&bits)), 0, 0)
	if dib == 0 || bits == nil {
		return nil, errors.New("a DIB section could not be created")
	}
	defer procDeleteObject.Call(dib)
	previous, _, _ := procSelectObject.Call(memoryDC, dib)
	defer procSelectObject.Call(memoryDC, previous)

	if printed, _, _ := procPrintWindow.Call(uintptr(hwnd), memoryDC, pwRenderFull); printed == 0 {
		windowDC, _, _ := procGetWindowDC.Call(uintptr(hwnd))
		if windowDC == 0 {
			return nil, errors.New("the window device context is unavailable")
		}
		defer procReleaseDC.Call(uintptr(hwnd), windowDC)
		if copied, _, _ := procBitBlt.Call(memoryDC, 0, 0, uintptr(width), uintptr(height),
			windowDC, 0, 0, srcCopy); copied == 0 {
			return nil, errors.New("the window could not be copied into the capture buffer")
		}
	}
	procGdiFlush.Call()

	pixels := unsafe.Slice((*byte)(bits), width*height*4)
	rgba := image.NewRGBA(image.Rect(0, 0, width, height))
	for index := 0; index < width*height; index++ {
		blue := pixels[index*4]
		green := pixels[index*4+1]
		red := pixels[index*4+2]
		alpha := pixels[index*4+3]
		if alpha == 0 {
			alpha = 0xFF
		}
		rgba.SetRGBA(index%width, index/width, color.RGBA{R: red, G: green, B: blue, A: alpha})
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, rgba); err != nil {
		return nil, err
	}
	return &Capture{
		PNG: encoded.Bytes(), Width: width, Height: height, Title: windowText(hwnd),
		Bounds: Bounds{X: int(bounds.Left), Y: int(bounds.Top), Width: width, Height: height},
	}, nil
}

// Permissions implements Backend: Windows grants desktop access per session, so
// the report states what the current session can do.
func (*windowsBackend) Permissions(context.Context, bool) (Permissions, error) {
	return Permissions{Platform: "windows", ScreenCapture: true, Input: true,
		Detail: "Windows grants desktop access per session; Secure Desktop prompts (UAC) are not reachable."}, nil
}

// windowOrigin returns the screen position of the window's client origin.
func windowOrigin(hwnd windows.HWND) (int32, int32, bool) {
	bounds, ok := windowRect(hwnd)
	if !ok {
		return 0, 0, false
	}
	return bounds.Left, bounds.Top, true
}

// pointerTo positions the pointer at a window-relative point.
func (*windowsBackend) pointerTo(ref WindowRef, at Point) error {
	originX, originY, ok := windowOrigin(windows.HWND(ref.WindowID))
	if !ok {
		return errors.New("window not found; discover it with list_windows")
	}
	moved, _, _ := procSetCursorPos.Call(uintptr(originX+int32(at.X)), uintptr(originY+int32(at.Y)))
	if moved == 0 {
		return errors.New("the pointer could not be moved (the desktop may be locked)")
	}
	return nil
}

// Click implements Backend.
func (b *windowsBackend) Click(_ context.Context, ref WindowRef, at Point, button Button, count int) error {
	if err := b.pointerTo(ref, at); err != nil {
		return err
	}
	var down, up uintptr
	switch button {
	case ButtonLeft:
		down, up = mouseEventLeftDn, mouseEventLeftUp
	case ButtonRight:
		down, up = mouseEventRightDn, mouseEventRightUp
	case ButtonMiddle:
		down, up = mouseEventMidDn, mouseEventMidUp
	default:
		return fmt.Errorf("unsupported button %q", string(button))
	}
	for click := 0; click < count; click++ {
		procMouseEvent.Call(down, 0, 0, 0, 0)
		procMouseEvent.Call(up, 0, 0, 0, 0)
	}
	return nil
}

// Move implements Backend.
func (b *windowsBackend) Move(_ context.Context, ref WindowRef, at Point) error {
	return b.pointerTo(ref, at)
}

// Scroll implements Backend.
func (b *windowsBackend) Scroll(_ context.Context, ref WindowRef, at Point, dx, dy float64) error {
	if err := b.pointerTo(ref, at); err != nil {
		return err
	}
	if dy != 0 {
		procMouseEvent.Call(mouseEventWheel, 0, 0, uintptr(int32(-dy*wheelStep)), 0)
	}
	if dx != 0 {
		procMouseEvent.Call(mouseEventHWheel, 0, 0, uintptr(int32(dx*wheelStep)), 0)
	}
	return nil
}

// sendKeyboard sends one virtual-key event.
func sendKeyboard(vk uint16, flags uint32) error {
	var record input
	record.Type = inputKeyboard
	keyboard := (*keybdInput)(unsafe.Pointer(&record.Data[0]))
	keyboard.Vk = vk
	keyboard.Flags = flags
	sent, _, err := procSendInput.Call(1, uintptr(unsafe.Pointer(&record)), unsafe.Sizeof(record))
	if sent == 0 {
		return fmt.Errorf("SendInput was refused: %v", err)
	}
	return nil
}

// Type implements Backend with unicode keyboard events.
func (*windowsBackend) Type(_ context.Context, ref WindowRef, text string) error {
	if ref.PID <= 0 || ref.WindowID == 0 {
		return errors.New("window not found; discover it with list_windows")
	}
	units, err := windows.UTF16FromString(text)
	if err != nil {
		return err
	}
	for _, unit := range units {
		if unit == 0 {
			break
		}
		if err := sendUnicode(unit, false); err != nil {
			return err
		}
		if err := sendUnicode(unit, true); err != nil {
			return err
		}
	}
	return nil
}

// sendUnicode sends one UTF-16 code unit as key down or key up.
func sendUnicode(unit uint16, up bool) error {
	flags := uint32(keyEventUnicode)
	if up {
		flags |= keyEventKeyUp
	}
	var record input
	record.Type = inputKeyboard
	keyboard := (*keybdInput)(unsafe.Pointer(&record.Data[0]))
	keyboard.Scan = unit
	keyboard.Flags = flags
	sent, _, err := procSendInput.Call(1, uintptr(unsafe.Pointer(&record)), unsafe.Sizeof(record))
	if sent == 0 {
		return fmt.Errorf("SendInput was refused: %v", err)
	}
	return nil
}

// Key implements Backend: modifiers down, key down/up, modifiers up.
func (*windowsBackend) Key(_ context.Context, ref WindowRef, keys []string) error {
	if ref.PID <= 0 || ref.WindowID == 0 {
		return errors.New("window not found; discover it with list_windows")
	}
	if len(keys) == 0 {
		return errors.New("keys must list at least one key")
	}
	virtual, err := virtualKeys(keys)
	if err != nil {
		return err
	}
	for index := 0; index < len(virtual)-1; index++ {
		if err := sendKeyboard(virtual[index], 0); err != nil {
			return err
		}
	}
	last := virtual[len(virtual)-1]
	if err := sendKeyboard(last, 0); err != nil {
		return err
	}
	if err := sendKeyboard(last, keyEventKeyUp); err != nil {
		return err
	}
	for index := len(virtual) - 2; index >= 0; index-- {
		if err := sendKeyboard(virtual[index], keyEventKeyUp); err != nil {
			return err
		}
	}
	return nil
}

// keyNames maps the key vocabulary to virtual-key codes.
var keyNames = map[string]uint16{
	"ctrl": 0x11, "control": 0x11, "shift": 0x10, "alt": 0x12, "win": 0x5B,
	"return": 0x0D, "enter": 0x0D, "tab": 0x09, "escape": 0x1B, "esc": 0x1B,
	"space": 0x20, "backspace": 0x08, "delete": 0x2E, "del": 0x2E, "insert": 0x2D,
	"home": 0x24, "end": 0x23, "pageup": 0x21, "pagedown": 0x22,
	"up": 0x26, "down": 0x28, "left": 0x25, "right": 0x27,
	"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73, "f5": 0x74, "f6": 0x75,
	"f7": 0x76, "f8": 0x77, "f9": 0x78, "f10": 0x79, "f11": 0x7A, "f12": 0x7B,
}

// virtualKeys maps one chord's key names.
func virtualKeys(keys []string) ([]uint16, error) {
	virtual := make([]uint16, 0, len(keys))
	for _, key := range keys {
		name := strings.ToLower(strings.TrimSpace(key))
		if code, ok := keyNames[name]; ok {
			virtual = append(virtual, code)
			continue
		}
		if len(name) == 1 {
			character := name[0]
			switch {
			case character >= 'a' && character <= 'z':
				virtual = append(virtual, uint16('A'+character-'a'))
				continue
			case character >= '0' && character <= '9':
				virtual = append(virtual, uint16(character))
				continue
			}
		}
		return nil, fmt.Errorf("unsupported key %q", key)
	}
	return virtual, nil
}
