package headless

import (
	"path/filepath"
	"testing"
)

// realTempDir is t.TempDir with symlinks resolved: the run records
// fs.processPath(fs.resolve('.')) (DSH headless, a realpath), so on macOS a
// /var/folders temp dir is recorded as its /private/var real path.
func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
