//go:build windows

// Port of DSH packages/session/session-persistence-jsonl/src/win32.ts:
// no-overwrite publication through MoveFileExW(MOVEFILE_WRITE_THROUGH) and
// durable directory creation by publishing a staged directory. The
// platform-independent vocabulary and algorithm live in win32_durable.go.

package sessionpersistencejsonl

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// publishNewFile publishes existing at replacement without overwriting; the
// move must stay within the volume (no copy fallback flag is set).
func publishNewFile(existing, replacement string) error {
	from, err := windows.UTF16PtrFromString(longPath(existing))
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(longPath(replacement))
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH); err != nil {
		var code windows.Errno
		if !errors.As(err, &code) {
			code = windows.ERROR_GEN_FAILURE
		}
		return newWin32PathError(win32MoveFileExSyscall, uint32(code), existing, replacement)
	}
	return nil
}

// PublishNewFileWin32 is DSH's publishNewFileWin32 for another backend that
// keeps an identical copy of win32.ts: session-persistence-sqlite publishes
// routing records and cold archives through it, so both backends share one
// verified implementation.
func PublishNewFileWin32(existing, replacement string) error {
	return publishNewFile(existing, replacement)
}

// EnsureDurableDirectoryWin32 is DSH's ensureDurableDirectoryWin32 for a
// backend that keeps an identical copy of win32.ts.
func EnsureDurableDirectoryWin32(target string) error { return ensureDurableDirectory(target) }

// longPath is node:path toNamespacedPath for an absolute drive path.
func longPath(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil || strings.HasPrefix(absolute, `\\`) {
		return path
	}
	return `\\?\` + absolute
}

// windowsVolumeName splits an absolute path into its volume root.
func windowsVolumeName(absolute string) string { return filepath.VolumeName(absolute) + `\` }

// ensureDurableDirectory creates each missing segment by publishing a staged
// directory.
func ensureDurableDirectory(target string) error {
	absolute, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	root := windowsVolumeName(absolute)
	return ensureDurableDirectoryAt(root, splitDurablePath(absolute, root), namespaceOps{
		assert:    assertDirectory,
		publish:   publishNewFile,
		removeAll: func(path string) error { return os.RemoveAll(path) },
	})
}

func syncDir(string) error { return nil }

// materializeDirs prepares the root/project/session directories durably.
func materializeDirs(root, project, dir string) error {
	for _, path := range []string{root, project, dir} {
		if err := ensureDurableDirectory(path); err != nil {
			return err
		}
	}
	return nil
}
