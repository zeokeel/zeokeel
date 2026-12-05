//go:build unix

package fslocal

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

// statPath is `stat`/`lstat` with Node's BigIntStats fields.
func statPath(path string, follow bool) (*rawStat, error) {
	var stat syscall.Stat_t
	var err error
	for {
		if follow {
			err = syscall.Stat(path, &stat)
		} else {
			err = syscall.Lstat(path, &stat)
		}
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		op := "stat"
		if !follow {
			op = "lstat"
		}
		return nil, &fs.PathError{Op: op, Path: path, Err: err}
	}
	out := &rawStat{
		dev: devOf(&stat), ino: uint64(stat.Ino), size: stat.Size,
		mtimeNs: mtimeNsOf(&stat), ctimeNs: ctimeNsOf(&stat), mode: uint32(stat.Mode) & 0o7777,
	}
	switch stat.Mode & syscall.S_IFMT {
	case syscall.S_IFREG:
		out.kind = kindFile
	case syscall.S_IFDIR:
		out.kind = kindDirectory
	case syscall.S_IFLNK:
		out.kind = kindSymlink
	}
	return out, nil
}

// realpathNative is `fs.realpath.native` (libc realpath): every symlink
// resolved, parent segments resolved physically.
func realpathNative(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		var pathErr *fs.PathError
		var errno syscall.Errno
		if !errors.As(err, &pathErr) && !errors.As(err, &errno) {
			// EvalSymlinks reports a link cycle as a plain "too many links".
			return "", &fs.PathError{Op: "realpath", Path: path, Err: syscall.ELOOP}
		}
		return "", err
	}
	return filepath.Abs(resolved)
}

// errnoName is the Node errno code for a host errno.
func errnoName(errno syscall.Errno) string {
	if code := sandbox.ErrnoCode(errno); code != "" {
		return code
	}
	switch errno {
	case syscall.EXDEV:
		return "EXDEV"
	case syscall.ENOTEMPTY:
		return "ENOTEMPTY"
	case syscall.EMLINK:
		return "EMLINK"
	case syscall.ENOTSUP:
		return "ENOTSUP"
	}
	return "E" + errno.Error()
}

// removeRegularFile is non-recursive `rm(path)`: unlink, which refuses a
// directory (EISDIR/EPERM) instead of removing it.
func removeRegularFile(path string) error {
	info, err := os.Lstat(path)
	if err == nil && info.IsDir() {
		return &fs.PathError{Op: "rm", Path: path, Err: syscall.EISDIR}
	}
	if err := syscall.Unlink(path); err != nil {
		return &fs.PathError{Op: "unlink", Path: path, Err: err}
	}
	return nil
}

// CopyFileDaclWin32 is a Windows-only boundary; it is never reached off
// Windows unless a test overrides the platform (and then the boundary).
func CopyFileDaclWin32(source, destination string) error {
	return &fs.PathError{Op: "SetFileSecurityW", Path: destination, Err: errors.ErrUnsupported}
}

// ReplaceFileWin32 is a Windows-only boundary (see CopyFileDaclWin32).
func ReplaceFileWin32(replaced, replacement string) error {
	return &fs.PathError{Op: "ReplaceFileW", Path: replaced, Err: errors.ErrUnsupported}
}
