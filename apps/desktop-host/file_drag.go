// Port of DSH apps/desktop-host/src/file-drag.ts.
//
// Resolve desktop-only file references through the active Host filesystem and
// Session: a dragged file is authorized by the composed filesystem's actual
// read operations, and only its verified Host-local path and content identity
// travel back to the shell.

package desktophost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	workspacefiles "github.com/zeokeel/zeokeel/packages/api/workspace-files"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	workspacepath "github.com/zeokeel/zeokeel/packages/util/workspace-path"
)

// LocalDragResource is the private Host-to-main answer; never exposed to
// renderer JavaScript.
type LocalDragResource struct {
	// Path is the Host-local path the shell may read.
	Path string `json:"path"`
	// SHA256 is the content digest verified during authorization.
	SHA256 string `json:"sha256"`
	// Size is the verified byte length.
	Size int64 `json:"size"`
}

// dragReadTimeout bounds one drag authorization read (DSH
// `AbortSignal.timeout(10_000)`).
const dragReadTimeout = 10 * time.Second

// chunkSize is the authorization read window.
const chunkSize = 64 * 1024

// ScopeLookup is the workspace file service's Session lookup
// (`workspaceFiles.ScopeOf`), narrowed so the drag path is testable without a
// booted tree.
type ScopeLookup interface {
	ScopeOf(signal context.Context, sessionID string) (*workspacefiles.WorkspaceFileScope, error)
}

// ResolveLocalDragResource authorizes an unmodified local file through the
// composed filesystem's actual read operations.
//
// Relative paths resolve from the same workspace root the workspace file
// service uses for the Session. It returns (nil, nil) for nonlocal resources
// and an error for unscoped, missing, or unreadable ones. cancellation is
// combined with the read deadline.
func ResolveLocalDragResource(fileSystem fs.FileSystem, workspaceFileService ScopeLookup, address string, cancellation context.Context) (*LocalDragResource, error) {
	resource, ok := workspacepath.ParseFileAddress(address)
	if !ok || resource.Scope != workspacepath.ScopeSession {
		return nil, errors.New("File drag requires a Session resource")
	}
	if fileSystem == nil || workspaceFileService == nil {
		return nil, errors.New("File access unavailable")
	}
	signal, cancel := dragDeadline(cancellation)
	defer cancel()
	if err := signal.Err(); err != nil {
		return nil, err
	}
	scope, err := workspaceFileService.ScopeOf(signal, resource.SessionID)
	if err != nil {
		return nil, err
	}
	if scope == nil {
		return nil, errors.New("File drag Session unavailable")
	}
	cwd := scope.WorkspaceRoot
	entry, err := fileSystem.Lstat(signal, resource.Path, fs.ResolveOptions{Cwd: cwd})
	if err != nil {
		return nil, err
	}
	if entry == nil || entry.Type != "file" {
		return nil, nil
	}
	target, err := fileSystem.Resolve(signal, resource.Path, fs.ResolveOptions{Cwd: cwd})
	if err != nil {
		return nil, err
	}
	path := fileSystem.ProcessPath(target)
	mapped, ok := fileSystem.ProcessPathFromHostPath(path)
	if !ok {
		return nil, nil
	}
	roundTrip, err := fileSystem.Resolve(signal, mapped, fs.ResolveOptions{})
	if err != nil {
		return nil, err
	}
	if roundTrip.TargetKey != target.TargetKey {
		return nil, nil
	}
	info, err := fileSystem.Stat(signal, target)
	if err != nil {
		return nil, err
	}
	if info == nil || info.Type != "file" || info.Size == nil {
		return nil, nil
	}
	digest := sha256.New()
	var size int64
	for size < *info.Size {
		if err := signal.Err(); err != nil {
			return nil, err
		}
		length := int64(chunkSize)
		if remaining := *info.Size - size; remaining < length {
			length = remaining
		}
		data, err := fileSystem.ReadByteRange(signal, target, fs.ByteRange{Offset: size, Length: length})
		if err != nil {
			return nil, err
		}
		if len(data) == 0 {
			return nil, nil
		}
		digest.Write(data)
		size += int64(len(data))
	}
	// Even empty files require a read authorization check.
	if size == 0 {
		if _, err := fileSystem.ReadByteRange(signal, target, fs.ByteRange{Offset: 0, Length: 1}); err != nil {
			return nil, err
		}
	}
	after, err := fileSystem.Stat(signal, target)
	if err != nil {
		return nil, err
	}
	if err := signal.Err(); err != nil {
		return nil, err
	}
	if after == nil || after.Version != info.Version || after.Size == nil || *after.Size != size {
		return nil, nil
	}
	return &LocalDragResource{Path: path, Size: size, SHA256: hex.EncodeToString(digest.Sum(nil))}, nil
}

// dragDeadline combines caller cancellation with the read deadline
// (DSH `AbortSignal.any([cancellation, AbortSignal.timeout(10_000)])`).
func dragDeadline(cancellation context.Context) (context.Context, context.CancelFunc) {
	deadline, cancelDeadline := context.WithTimeout(context.Background(), dragReadTimeout)
	if cancellation == nil {
		return deadline, cancelDeadline
	}
	combined, cancelCombined := context.WithCancel(cancellation)
	stop := context.AfterFunc(deadline, cancelCombined)
	return combined, func() {
		stop()
		cancelCombined()
		cancelDeadline()
	}
}
