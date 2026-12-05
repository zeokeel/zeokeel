package sdkserver

import (
	"path/filepath"
	"testing"
)

// realTempDir is t.TempDir with symlinks resolved. Session cwds are recorded
// through fs.resolve (realpath, as DSH does) and bash's pwd prints the
// physical directory, so on macOS a /var/folders temp dir surfaces as its
// /private/var real path; expectations must use that form.
func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
