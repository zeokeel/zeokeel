// Port of DSH packages/fs/tool-fs/src/mutation-result.ts.
//
// Shared observation and result fields for successful file mutations.

package toolfs

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

// recordMutation records the new file version and returns the canonical
// process path the result exposes (DSH `mutationResult` minus the field
// spread, which the typed result structs carry).
func recordMutation(ctx cordis.Context, fs dshfs.FileSystem, target dshfs.FsTarget, version dshfs.FsVersion, exec *tools.ToolExecution) string {
	dshfs.EmitObserved(ctx, target, dshfs.FsObservation{Kind: "present", Version: version}, exec)
	return fs.ProcessPath(target)
}
