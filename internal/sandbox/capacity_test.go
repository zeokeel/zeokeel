package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func writeCapFiles(t *testing.T, cpuMax, memMax string) (cg, meminfo string) {
	t.Helper()
	dir := t.TempDir()
	cg = filepath.Join(dir, "cg")
	if err := os.MkdirAll(cg, 0o755); err != nil {
		t.Fatal(err)
	}
	if cpuMax != "" {
		if err := os.WriteFile(filepath.Join(cg, "cpu.max"), []byte(cpuMax), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if memMax != "" {
		if err := os.WriteFile(filepath.Join(cg, "memory.max"), []byte(memMax), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	meminfo = filepath.Join(dir, "meminfo")
	if err := os.WriteFile(meminfo, []byte("MemTotal:       16384000 kB\nMemFree:        1 kB\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return cg, meminfo
}

// TestDetectCapacityFromCgroup（ADR-462）：容器有 cpu.max / memory.max 限制时以 cgroup 为准。
func TestDetectCapacityFromCgroup(t *testing.T) {
	cg, mi := writeCapFiles(t, "250000 100000\n", "4294967296\n")
	got := DetectCapacity(context.Background(), cg, mi)
	if got.CPUMillis != 2500 || got.MemoryMB != 4096 {
		t.Fatalf("got %+v，want 2500m / 4096MB", got)
	}
}

// TestDetectCapacityUnlimited：cgroup 不限（max 或文件不存在）时取宿主 CPU 数与 MemTotal。
func TestDetectCapacityUnlimited(t *testing.T) {
	want := Capacity{CPUMillis: runtime.NumCPU() * 1000, MemoryMB: 16384000 / 1024}
	for _, c := range [][2]string{{"max 100000\n", "max\n"}, {"", ""}} {
		cg, mi := writeCapFiles(t, c[0], c[1])
		if got := DetectCapacity(context.Background(), cg, mi); got != want {
			t.Fatalf("%q: got %+v，want %+v", c, got, want)
		}
	}
}

// TestDetectCapacityCgroupAboveHost：cgroup 上限比宿主还大时取较小值。
func TestDetectCapacityCgroupAboveHost(t *testing.T) {
	cg, mi := writeCapFiles(t, "100000000 100000\n", "999999999999999\n")
	got := DetectCapacity(context.Background(), cg, mi)
	if got.CPUMillis != runtime.NumCPU()*1000 || got.MemoryMB != 16384000/1024 {
		t.Fatalf("got %+v", got)
	}
}
