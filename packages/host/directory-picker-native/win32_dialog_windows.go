//go:build windows

// Port of DSH packages/host/directory-picker-native/src/win32-dialog-bindings.ts
// and win32-dialog-host.ts: koffi COM calls replaced by x/sys/windows
// syscalls on an OS-locked goroutine.

package directorypickernative

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole32                            = windows.NewLazySystemDLL("ole32.dll")
	user32                           = windows.NewLazySystemDLL("user32.dll")
	procCoInitializeEx               = ole32.NewProc("CoInitializeEx")
	procCoUninitialize               = ole32.NewProc("CoUninitialize")
	procCoCreateInstance             = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree                = ole32.NewProc("CoTaskMemFree")
	procSetThreadDpiAwarenessContext = user32.NewProc("SetThreadDpiAwarenessContext")
	procKeybdEvent                   = user32.NewProc("keybd_event")
	procEnumThreadWindows            = user32.NewProc("EnumThreadWindows")
	procPostMessageW                 = user32.NewProc("PostMessageW")
)

const (
	coinitApartmentThreaded = 0x2
	clsctxInprocServer      = 0x1
	sigdnFileSysPath        = 0x80058000
	wmClose                 = 0x10
	vkMenu                  = 0x12
	keyeventfKeyUp          = 0x2

	slotRelease        = 2
	slotShow           = 3
	slotSetOptions     = 9
	slotSetTitle       = 17
	slotGetResult      = 20
	slotGetDisplayName = 5
)

// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, _PER_MONITOR_AWARE, _SYSTEM_AWARE.
var dpiAwarenessContexts = []int{-4, -3, -2}

var (
	clsidFileOpenDialog = windows.GUID{Data1: 0xdc1c5a9c, Data2: 0xe88a, Data3: 0x4dde, Data4: [8]byte{0xa5, 0xa1, 0x60, 0xf8, 0x2a, 0x20, 0xae, 0xf7}}
	iidIFileOpenDialog  = windows.GUID{Data1: 0xd57c7288, Data2: 0xd4ad, Data3: 0x4768, Data4: [8]byte{0xbe, 0x02, 0x9d, 0x96, 0x95, 0x32, 0xd9, 0x60}}
)

func hresult(r uintptr) int32 { return int32(uint32(r)) }

// comCall invokes vtable slot of the COM object at obj.
func comCall(obj unsafe.Pointer, slot int, args ...uintptr) uintptr {
	vtable := *(*unsafe.Pointer)(obj)
	fn := *(*uintptr)(unsafe.Add(vtable, uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(obj)}, args...)...)
	return r
}

type comDialog struct{ self unsafe.Pointer }

func (d *comDialog) SetOptions(options uint32) int32 {
	return hresult(comCall(d.self, slotSetOptions, uintptr(options)))
}

func (d *comDialog) SetTitle(title string) int32 {
	text, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return -2147024809 // E_INVALIDARG
	}
	r := comCall(d.self, slotSetTitle, uintptr(unsafe.Pointer(text)))
	runtime.KeepAlive(text)
	return hresult(r)
}

func (d *comDialog) Show() int32 { return hresult(comCall(d.self, slotShow, 0)) }

func (d *comDialog) ResultPath() Win32FolderDialogResult {
	var item unsafe.Pointer
	got := hresult(comCall(d.self, slotGetResult, uintptr(unsafe.Pointer(&item))))
	if got < 0 {
		return Win32FolderDialogResult{HR: got}
	}
	defer comCall(item, slotRelease)
	var name *uint16
	gotName := hresult(comCall(item, slotGetDisplayName, uintptr(sigdnFileSysPath), uintptr(unsafe.Pointer(&name))))
	if gotName < 0 {
		return Win32FolderDialogResult{HR: gotName}
	}
	path := windows.UTF16PtrToString(name)
	_, _, _ = procCoTaskMemFree.Call(uintptr(unsafe.Pointer(name)))
	return Win32FolderDialogResult{HR: gotName, Path: path}
}

func (d *comDialog) Release() { comCall(d.self, slotRelease) }

type comBindings struct{}

func (comBindings) SetThreadDpiAwareness() {
	if procSetThreadDpiAwarenessContext.Find() != nil {
		return
	}
	for _, context := range dpiAwarenessContexts {
		if r, _, _ := procSetThreadDpiAwarenessContext.Call(uintptr(context)); r != 0 {
			return
		}
	}
}

func (comBindings) CoInitializeSta() int32 {
	r, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	return hresult(r)
}

func (comBindings) CoUninitialize() { _, _, _ = procCoUninitialize.Call() }

func (comBindings) CurrentThreadID() uint32 { return windows.GetCurrentThreadId() }

func (comBindings) PressAltForForeground() {
	_, _, _ = procKeybdEvent.Call(vkMenu, 0, 0, 0)
	_, _, _ = procKeybdEvent.Call(vkMenu, 0, keyeventfKeyUp, 0)
}

func (comBindings) CreateFolderDialog() (Win32FolderDialog, error) {
	var dialog unsafe.Pointer
	r, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidFileOpenDialog)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIFileOpenDialog)), uintptr(unsafe.Pointer(&dialog)))
	if created := hresult(r); created < 0 {
		return nil, fmt.Errorf("CoCreateInstance(FileOpenDialog) failed: HRESULT 0x%x", uint32(created))
	}
	return &comDialog{self: dialog}, nil
}

func spawnDialogWorker(title string) Win32DialogWorker {
	return startWorker(title, func(title string, onShowing func(uint32)) (*string, error) {
		// COM STA and the modal loop belong to one OS thread.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		return RunFolderDialog(comBindings{}, title, onShowing)
	})
}

var closeWindowProc = windows.NewCallback(func(hwnd, _ uintptr) uintptr {
	_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
	return 1
})

// closeThreadWindows posts WM_CLOSE to every top-level window of the dialog
// thread (the modal dialog ends its Show with ERROR_CANCELLED).
func closeThreadWindows(threadID uint32) error {
	_, _, _ = procEnumThreadWindows.Call(uintptr(threadID), closeWindowProc, 0)
	return nil
}
