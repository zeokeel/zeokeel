package sandbox

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ADR-297：父进程侧 meminfo 文件按 cgroup memory.current 刷新，原地同长度覆盖（只读 fd 读到的始终是完整文件）。
func TestLiveMeminfoRefresh(t *testing.T) {
	cgDir := t.TempDir()
	write := func(v string) {
		if err := os.WriteFile(filepath.Join(cgDir, "memory.current"), []byte(v+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("0")
	dir := t.TempDir()
	lm, err := newLiveMeminfo(dir, 300<<20, &cgroup{dir: cgDir})
	if err != nil {
		t.Fatal(err)
	}
	defer lm.close()
	read := func() string {
		b := make([]byte, 4096)
		n, _ := lm.ro.ReadAt(b, 0)
		return string(b[:n])
	}
	first := read()
	if !strings.Contains(first, "MemAvailable:     307200 kB") {
		t.Fatalf("初始内容：\n%s", first)
	}
	write(strconv.FormatInt(100<<20, 10))
	stop := lm.start(10 * time.Millisecond)
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(read(), "MemAvailable:     204800 kB") {
		if time.Now().After(deadline) {
			t.Fatalf("应刷新为已用 100MB：\n%s", read())
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	if got := read(); len(got) != len(first) {
		t.Fatalf("刷新后长度应不变：%d → %d", len(first), len(got))
	}
}
