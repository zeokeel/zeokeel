// Port of DSH packages/fs/tool-fs/tests/error.spec.ts.

package toolfs

import (
	"errors"
	"testing"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

func TestRemediateFsError(t *testing.T) {
	original := dshfs.NewFsError(`cannot edit "x": file changed since it was read`, "FS_STALE_VERSION", nil)
	remedied, ok := asFsError(RemediateFsError(original, "x"))
	if !ok || remedied.Message != `cannot edit "x": file changed since it was read — re-read the file, then retry` || remedied.Code != "FS_STALE_VERSION" || remedied.Cause != error(original) {
		t.Fatalf("%+v", remedied)
	}
	for _, source := range []*dshfs.FsError{
		dshfs.NewFsError(`edit requires reading "x" first`, "FS_NOT_OBSERVED", nil),
		dshfs.NewFsError(`cannot overwrite existing "x" without reading it first`, "FS_NOT_OBSERVED", nil),
	} {
		remedied, ok := asFsError(RemediateFsError(source, "x"))
		if !ok || remedied.Message != `cannot modify "x": file has not been read — read the file, then retry` || remedied.Code != "FS_NOT_OBSERVED" || remedied.Cause != error(source) {
			t.Fatalf("%+v", remedied)
		}
	}
	other := dshfs.NewFsError("no match anywhere", "FS_EDIT_NOT_FOUND", nil)
	if RemediateFsError(other, "x") != error(other) {
		t.Fatal("other codes pass through")
	}
	plain := errors.New("boom")
	if RemediateFsError(plain, "x") != plain {
		t.Fatal("non-FsError passes through")
	}
}
