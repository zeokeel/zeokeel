// Port of DSH packages/fs/tool-fs/src/read-target.ts.
//
// Shared path resolution and regular-file validation for model-facing read
// tools.

package toolfs

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

// resolveRegularReadTarget resolves a model-supplied path, observes absence,
// and requires a regular file; it returns the target and its single stat.
func resolveRegularReadTarget(ctx cordis.Context, fs dshfs.FileSystem, exec *tools.ToolExecution, requestedPath string) (dshfs.FsTarget, *dshfs.FsInfo, error) {
	options, err := sessionResolveOptions(ctx, exec)
	if err != nil {
		return dshfs.FsTarget{}, nil, err
	}
	target, err := fs.Resolve(exec.Signal, requestedPath, options)
	if err != nil {
		return dshfs.FsTarget{}, nil, err
	}
	info, err := fs.Stat(exec.Signal, target)
	if err != nil {
		return dshfs.FsTarget{}, nil, err
	}
	if info == nil {
		dshfs.EmitObserved(ctx, target, dshfs.FsObservation{Kind: "absent"}, exec)
		return dshfs.FsTarget{}, nil, dshfs.NewFsError(`cannot read "`+target.DisplayPath+`": not found`, "FS_NOT_FOUND", nil)
	}
	if info.Type != "file" {
		return dshfs.FsTarget{}, nil, dshfs.NewFsError(`cannot read "`+target.DisplayPath+`": not a regular file`, "FS_NOT_REGULAR_FILE", nil)
	}
	return target, info, nil
}
