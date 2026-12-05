// Port of DSH packages/fs/fs-local/tests (version token shape, Linux stat fields).

package fslocal

import (
	"fmt"
	"path/filepath"
	"syscall"
	"testing"
)

func TestVersionShape(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "v.txt")
	write(t, path, "abc")
	info, _ := Probe(path)
	var stat syscall.Stat_t
	_ = syscall.Stat(path, &stat)
	want := fmt.Sprintf("%d:%d:3:%d:%d", stat.Dev, stat.Ino, stat.Mtim.Nano(), stat.Ctim.Nano())
	if string(info.Version) != want || info.Mode != 0o644 {
		t.Fatal(info, want)
	}
}
