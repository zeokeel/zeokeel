//go:build !windows

// Non-Windows stand-ins for DSH win32-dialog-host.ts / win32-dialog-bindings.ts.

package directorypickernative

import "errors"

var errNoWin32 = errors.New("the Win32 folder dialog is only available on Windows")

func spawnDialogWorker(title string) Win32DialogWorker {
	return startWorker(title, func(string, func(uint32)) (*string, error) { return nil, errNoWin32 })
}

func closeThreadWindows(uint32) error { return errNoWin32 }
