package sandbox

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// DefaultCapacityCgroupDir 是本体容器自己的 cgroup（私有 cgroupns 下即命名空间根，ADR-457）。
const DefaultCapacityCgroupDir = "/sys/fs/cgroup"

// DefaultMeminfoPath 是宿主内存总量来源。
const DefaultMeminfoPath = "/proc/meminfo"

// Capacity 是本机（本体容器）可分给单次执行的 CPU 与内存上限（ADR-462：管理员设置限额时的容量校验）。
type Capacity struct {
	CPUMillis int `json:"cpuMillis"`
	MemoryMB  int `json:"memoryMB"`
}

// DetectCapacity 读取容器 cgroup 的 cpu.max / memory.max；不限或读不到时取宿主 CPU 数与 MemTotal，两者取较小值。
func DetectCapacity(ctx context.Context, cgroupDir, meminfoPath string) Capacity {
	c := Capacity{CPUMillis: runtime.NumCPU() * 1000, MemoryMB: hostMemTotalMB(meminfoPath)}
	if b, err := os.ReadFile(filepath.Join(cgroupDir, "cpu.max")); err == nil {
		if f := strings.Fields(string(b)); len(f) == 2 && f[0] != "max" {
			quota, qerr := strconv.ParseInt(f[0], 10, 64)
			period, perr := strconv.ParseInt(f[1], 10, 64)
			if qerr == nil && perr == nil && quota > 0 && period > 0 {
				if m := int(quota * 1000 / period); m < c.CPUMillis {
					c.CPUMillis = m
				}
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(cgroupDir, "memory.max")); err == nil {
		if s := strings.TrimSpace(string(b)); s != "max" {
			if n, perr := strconv.ParseInt(s, 10, 64); perr == nil && n > 0 {
				if mb := int(n >> 20); c.MemoryMB <= 0 || mb < c.MemoryMB {
					c.MemoryMB = mb
				}
			}
		}
	}
	return c
}

func hostMemTotalMB(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) >= 2 && f[0] == "MemTotal:" {
			if kb, err := strconv.ParseInt(f[1], 10, 64); err == nil {
				return int(kb / 1024)
			}
		}
	}
	return 0
}
