//go:build windows

// Port of the win32 branches of DSH session-persistence-jsonl/src/lease.ts
// and win32.ts (acquireLockHandleWin32 / releaseLockHandleWin32): the lease
// is the named semaphore `Local\dsh-session-lock-<sha256(lower(resolve(path)))>`
// with count 1, taken with a zero-timeout wait. DSH does not lock the file on
// Windows; using the same semaphore name keeps DSH and ZeoKeel mutually
// exclusive. The name derivation and error vocabulary live in
// win32_durable.go so they are verified on every host.

package sessionpersistencejsonl

import (
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

var (
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	procCreateSemaphoreW = kernel32.NewProc("CreateSemaphoreW")
	procReleaseSemaphore = kernel32.NewProc("ReleaseSemaphore")
)

type win32Lock struct{ handle windows.Handle }

func (l win32Lock) release() error {
	r, _, releaseErr := procReleaseSemaphore.Call(uintptr(l.handle), 1, 0)
	closeErr := windows.CloseHandle(l.handle)
	if r == 0 {
		code := uint32(windows.ERROR_GEN_FAILURE)
		if errno, ok := releaseErr.(windows.Errno); ok {
			code = uint32(errno)
		}
		_ = closeErr
		return newWin32PathError(win32ReleaseSemaphore, code, "handle", "handle")
	}
	if closeErr != nil {
		var code windows.Errno
		if !errors.As(closeErr, &code) {
			code = windows.ERROR_GEN_FAILURE
		}
		return newWin32PathError(win32ReleaseSemaphore, uint32(code), "handle", "handle")
	}
	return nil
}

func acquireLock(dir string, id session.SessionID) (heldLock, error) {
	path := filepath.Join(dir, LeaseFilename)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	name := lockSemaphoreName(path)
	name16, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	r, _, createErr := procCreateSemaphoreW.Call(0, 1, 1, uintptr(unsafe.Pointer(name16)))
	if r == 0 {
		code := uint32(windows.ERROR_GEN_FAILURE)
		if errno, ok := createErr.(windows.Errno); ok {
			code = uint32(errno)
		}
		return nil, newWin32PathError(win32CreateSemaphoreSyscall, code, path, name)
	}
	handle := windows.Handle(r)
	wait, waitErr := windows.WaitForSingleObject(handle, 0)
	if wait == windows.WAIT_OBJECT_0 {
		return win32Lock{handle: handle}, nil
	}
	_ = windows.CloseHandle(handle)
	if wait == uint32(windows.WAIT_TIMEOUT) {
		return nil, alreadyOwned(id)
	}
	code := uint32(windows.ERROR_GEN_FAILURE)
	if errno, ok := waitErr.(windows.Errno); ok {
		code = uint32(errno)
	}
	return nil, newWin32PathError(win32WaitSyscall, code, path, name)
}
