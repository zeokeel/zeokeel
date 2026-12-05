// Port of DSH packages/fs/tool-fs/src/session-cwd.ts.
//
// Resolution options for filesystem calls in the Session's current
// directory. Non-agent calls leave directory defaults to the filesystem
// provider.

package toolfs

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

// sessionResolveOptions resolves the current directory for a filesystem
// call; the cancellation is exec.Signal, passed to each fs method.
func sessionResolveOptions(ctx cordis.Context, exec *tools.ToolExecution) (dshfs.ResolveOptions, error) {
	if exec.Agent == nil {
		return dshfs.ResolveOptions{}, nil
	}
	service, ok := cordis.Get(ctx, workingdirectory.Key)
	if !ok || service == nil {
		return dshfs.ResolveOptions{}, nil
	}
	cwd, err := service.Ensure(exec.Signal, exec.Agent)
	if err != nil {
		return dshfs.ResolveOptions{}, err
	}
	return dshfs.ResolveOptions{Cwd: cwd}, nil
}
