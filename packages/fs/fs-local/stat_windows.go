//go:build windows

package fslocal

import (
	"io/fs"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// filetimeEpoch is the FILETIME of the Unix epoch (100 ns units).
const filetimeEpoch = 116444736000000000

// fileBasicInfo is FILE_BASIC_INFO.
type fileBasicInfo struct {
	CreationTime   int64
	LastAccessTime int64
	LastWriteTime  int64
	ChangedTime    int64
	FileAttributes uint32
	_              uint32
}

// filetimeNs is libuv's FILETIME_TO_TIMESPEC folded into nanoseconds.
func filetimeNs(value int64) int64 { return (value - filetimeEpoch) * 100 }

// statPath is libuv's handle-based stat: volume serial (`dev`), file index
// (`ino`), EndOfFile (`size`), LastWriteTime and ChangeTime. `lstat` opens
// the reparse point itself.
func statPath(path string, follow bool) (*rawStat, error) {
	op := "stat"
	if !follow {
		op = "lstat"
	}
	var info fs.FileInfo
	var err error
	if follow {
		info, err = os.Stat(path)
	} else {
		info, err = os.Lstat(path)
	}
	if err != nil {
		return nil, err
	}
	out := &rawStat{size: info.Size(), mode: uint32(info.Mode().Perm())}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		out.kind = kindSymlink
	case info.Mode().IsRegular():
		out.kind = kindFile
	case info.IsDir():
		out.kind = kindDirectory
		out.size = 0
	}
	out.mtimeNs = info.ModTime().UnixNano()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &fs.PathError{Op: op, Path: path, Err: err}
	}
	flags := uint32(windows.FILE_FLAG_BACKUP_SEMANTICS)
	if !follow {
		flags |= windows.FILE_FLAG_OPEN_REPARSE_POINT
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		// Metadata from the path query alone (e.g. a locked system file).
		return out, nil
	}
	defer windows.CloseHandle(handle)
	var byHandle windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(handle, &byHandle) == nil {
		out.dev = uint64(byHandle.VolumeSerialNumber)
		out.ino = uint64(byHandle.FileIndexHigh)<<32 | uint64(byHandle.FileIndexLow)
	}
	var basic fileBasicInfo
	if windows.GetFileInformationByHandleEx(handle, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))) == nil {
		out.mtimeNs = filetimeNs(basic.LastWriteTime)
		out.ctimeNs = filetimeNs(basic.ChangedTime)
	}
	return out, nil
}

// realpathNative is Node's realpathSync.native on Windows (libuv
// uv_fs_realpath): open the path, GetFinalPathNameByHandleW, and strip the
// `\\?\` / `\\?\UNC\` prefixes.
func realpathNative(path string) (string, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", &fs.PathError{Op: "realpath", Path: path, Err: err}
	}
	handle, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", &fs.PathError{Op: "realpath", Path: path, Err: err}
	}
	defer windows.CloseHandle(handle)
	buffer := make([]uint16, windows.MAX_LONG_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), 0)
		if err != nil {
			return "", &fs.PathError{Op: "realpath", Path: path, Err: err}
		}
		if int(n) < len(buffer) {
			resolved := windows.UTF16ToString(buffer[:n])
			switch {
			case strings.HasPrefix(resolved, `\\?\UNC\`):
				return `\\` + resolved[len(`\\?\UNC\`):], nil
			case strings.HasPrefix(resolved, `\\?\`):
				return resolved[len(`\\?\`):], nil
			}
			return resolved, nil
		}
		buffer = make([]uint16, n)
	}
}

// errnoName is libuv's uv_translate_sys_error for the Win32 codes fs-local
// distinguishes.
func errnoName(errno syscall.Errno) string {
	switch errno {
	case windows.ERROR_FILE_NOT_FOUND, windows.ERROR_PATH_NOT_FOUND, windows.ERROR_INVALID_NAME,
		windows.ERROR_INVALID_DRIVE, windows.ERROR_BAD_NETPATH, windows.ERROR_BAD_PATHNAME, windows.ERROR_MOD_NOT_FOUND:
		return "ENOENT"
	case windows.ERROR_ACCESS_DENIED, windows.ERROR_PRIVILEGE_NOT_HELD:
		return "EPERM"
	case windows.ERROR_NOACCESS, windows.ERROR_CANT_ACCESS_FILE:
		return "EACCES"
	case windows.ERROR_ALREADY_EXISTS, windows.ERROR_FILE_EXISTS:
		return "EEXIST"
	case windows.ERROR_DIRECTORY:
		return "ENOTDIR"
	case windows.ERROR_DIR_NOT_EMPTY:
		return "ENOTEMPTY"
	case windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION, windows.ERROR_BUSY:
		return "EBUSY"
	case windows.ERROR_CANT_RESOLVE_FILENAME:
		return "ELOOP"
	case windows.ERROR_NOT_SAME_DEVICE:
		return "EXDEV"
	case windows.ERROR_DISK_FULL, windows.ERROR_HANDLE_DISK_FULL:
		return "ENOSPC"
	case windows.ERROR_WRITE_PROTECT:
		return "EROFS"
	case windows.ERROR_FILENAME_EXCED_RANGE:
		return "ENAMETOOLONG"
	case windows.ERROR_NOT_SUPPORTED:
		return "ENOTSUP"
	}
	return "EIO"
}

// removeRegularFile is non-recursive `rm(path)`: DeleteFileW, which refuses
// a directory.
func removeRegularFile(path string) error {
	info, err := os.Lstat(path)
	if err == nil && info.IsDir() {
		return &fs.PathError{Op: "rm", Path: path, Err: windows.ERROR_DIRECTORY}
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return &fs.PathError{Op: "unlink", Path: path, Err: err}
	}
	if err := windows.DeleteFile(name); err != nil {
		return &fs.PathError{Op: "unlink", Path: path, Err: err}
	}
	return nil
}
