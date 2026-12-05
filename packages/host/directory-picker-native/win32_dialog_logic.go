// Port of DSH packages/host/directory-picker-native/src/win32-dialog-logic.ts.
//
// The platform-independent COM conversation of the Win32 folder dialog:
// outcome mapping and the release-on-every-path guarantee over injectable
// bindings.

package directorypickernative

import (
	"fmt"
)

// HRESULT_FROM_WIN32(ERROR_CANCELLED): the operator dismissed the dialog.
const HresultCancelled = int32(-2147023673) // 0x800704c7

// IFileDialog option flags.
const (
	FosPickFolders     = 0x20
	FosForceFileSystem = 0x40
	FosNoChangeDir     = 0x8
)

// Win32FolderDialogResult is GetResult + GetDisplayName(SIGDN_FILESYSPATH).
type Win32FolderDialogResult struct {
	HR   int32
	Path string
}

// Win32FolderDialog is one IFileOpenDialog instance.
type Win32FolderDialog interface {
	SetOptions(options uint32) int32
	SetTitle(title string) int32
	Show() int32
	ResultPath() Win32FolderDialogResult
	Release()
}

// Win32DialogBindings are the native calls the conversation needs.
type Win32DialogBindings interface {
	SetThreadDpiAwareness()
	CoInitializeSta() int32
	CoUninitialize()
	CreateFolderDialog() (Win32FolderDialog, error)
	CurrentThreadID() uint32
	PressAltForForeground()
}

func check(hr int32, what string) error {
	if hr < 0 {
		return fmt.Errorf("%s failed: HRESULT 0x%x", what, uint32(hr))
	}
	return nil
}

// RunFolderDialog runs the folder dialog on the calling (OS-locked) thread:
// DPI awareness, STA, options, title, the showing notice, the foreground Alt
// press, Show, and result extraction; the dialog and apartment are released
// on every path. It returns nil when the operator cancels.
func RunFolderDialog(bindings Win32DialogBindings, title string, onShowing func(threadID uint32)) (*string, error) {
	bindings.SetThreadDpiAwareness()
	if err := check(bindings.CoInitializeSta(), "CoInitializeEx"); err != nil {
		return nil, err
	}
	defer bindings.CoUninitialize()
	dialog, err := bindings.CreateFolderDialog()
	if err != nil {
		return nil, err
	}
	defer dialog.Release()
	if err := check(dialog.SetOptions(FosPickFolders|FosForceFileSystem|FosNoChangeDir), "SetOptions"); err != nil {
		return nil, err
	}
	if err := check(dialog.SetTitle(title), "SetTitle"); err != nil {
		return nil, err
	}
	onShowing(bindings.CurrentThreadID())
	bindings.PressAltForForeground()
	shown := dialog.Show()
	if shown == HresultCancelled {
		return nil, nil
	}
	if err := check(shown, "Show"); err != nil {
		return nil, err
	}
	result := dialog.ResultPath()
	if err := check(result.HR, "GetResult"); err != nil {
		return nil, err
	}
	path := result.Path
	return &path, nil
}
