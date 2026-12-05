// Port of DSH packages/fs/tool-fs/src/error.ts.
//
// Model-facing diagnostics for guarded-mutation failures. Providers and
// policies retain operation-specific causes, while this package owns the
// stable message shown to the model.

package toolfs

import (
	"errors"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

// asFsError reports the FsError err is (DSH `instanceof FsError`).
func asFsError(err error) (*dshfs.FsError, bool) {
	var fsErr *dshfs.FsError
	if errors.As(err, &fsErr) && fsErr != nil && fsErr.HarnessError != nil {
		return fsErr, true
	}
	return nil, false
}

// RemediateFsError renders the stable model-facing diagnostic for a
// guarded-mutation failure. `FS_STALE_VERSION` keeps the provider's reason
// and appends its re-read remedy; `FS_NOT_OBSERVED` replaces the
// operation-specific text with one path-aware reason and read remedy. Both
// keep the code and chain the original as cause; anything else passes
// through untouched.
func RemediateFsError(err error, displayPath string) error {
	fsErr, ok := asFsError(err)
	if !ok {
		return err
	}
	switch fsErr.Code {
	case "FS_NOT_OBSERVED":
		return dshfs.NewFsError(`cannot modify "`+displayPath+`": file has not been read — read the file, then retry`, fsErr.Code, err)
	case "FS_STALE_VERSION":
		return dshfs.NewFsError(fsErr.Message+" — re-read the file, then retry", fsErr.Code, err)
	}
	return err
}
