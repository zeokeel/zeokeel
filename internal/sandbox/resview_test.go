package sandbox

import (
	"strings"
	"testing"
)

func TestResourceViewCPUCount(t *testing.T) {
	cases := []struct {
		millis, host, want int
	}{
		{1000, 4, 1},
		{1500, 4, 2},
		{2000, 4, 2},
		{2001, 4, 3},
		{8000, 4, 4}, // 不超过宿主可用核数
		{1, 4, 1},
		{0, 4, 4},  // 无限制：取宿主可用核数
		{-1, 4, 4}, // 同上
		{500, 0, 1},
	}
	for _, c := range cases {
		if got := viewCPUCount(c.millis, c.host); got != c.want {
			t.Errorf("viewCPUCount(%d,%d)=%d，期望 %d", c.millis, c.host, got, c.want)
		}
	}
}

func TestResourceViewPickCPUs(t *testing.T) {
	if got := pickCPUs([]int{5, 1, 3, 7}, 2); len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Fatalf("pickCPUs 应取编号最小的 2 个，得到 %v", got)
	}
	if got := pickCPUs([]int{0, 1}, 5); len(got) != 2 {
		t.Fatalf("pickCPUs 不应超过可用数，得到 %v", got)
	}
	if got := cpuListString([]int{0, 1, 2, 5, 7, 8}); got != "0-2,5,7-8" {
		t.Fatalf("cpuListString=%q", got)
	}
}

func TestResourceViewMeminfo(t *testing.T) {
	out := renderMeminfo(300<<20, 12<<20)
	for _, want := range []string{
		"MemTotal:         307200 kB\n",
		"MemFree:          294912 kB\n",
		"MemAvailable:     294912 kB\n",
		"SwapTotal:             0 kB\n",
		"SwapFree:              0 kB\n",
		"Buffers:               0 kB\n",
		"Cached:                0 kB\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("meminfo 缺少 %q：\n%s", want, out)
		}
	}
	if !strings.HasPrefix(out, "MemTotal:") {
		t.Errorf("MemTotal 应在第一行")
	}
	// 已用超过总量（不应出现，防御）：可用量不为负
	if out := renderMeminfo(100<<20, 200<<20); !strings.Contains(out, "MemFree:               0 kB") {
		t.Errorf("已用超过上限时 MemFree 应为 0：\n%s", out)
	}
}

const hostCPUInfo = `processor	: 0
vendor_id	: GenuineIntel
model name	: Test CPU
cpu cores	: 4

processor	: 1
vendor_id	: GenuineIntel
model name	: Test CPU
cpu cores	: 4

processor	: 2
vendor_id	: GenuineIntel
model name	: Test CPU
cpu cores	: 4

processor	: 3
vendor_id	: GenuineIntel
model name	: Test CPU
cpu cores	: 4

`

func TestResourceViewCPUInfo(t *testing.T) {
	out := filterCPUInfo(hostCPUInfo, []int{1, 2})
	if n := strings.Count(out, "processor\t:"); n != 2 {
		t.Fatalf("应只留 2 个处理器条目，得到 %d：\n%s", n, out)
	}
	if !strings.Contains(out, "processor\t: 1\n") || !strings.Contains(out, "processor\t: 2\n") || strings.Contains(out, "processor\t: 0\n") {
		t.Fatalf("应保留原编号 1、2：\n%s", out)
	}
	if !strings.Contains(out, "cpu cores\t: 2\n") {
		t.Errorf("cpu cores 应改为可见核数 2：\n%s", out)
	}
	// 非 x86 格式（无空行分隔的单段）不崩溃，至少返回原文
	if out := filterCPUInfo("weird", []int{0}); out == "" {
		t.Errorf("无法识别的格式应原样返回")
	}
}

const hostStat = `cpu  100 0 200 1000 0 0 0 0 0 0
cpu0 10 0 20 100 0 0 0 0 0 0
cpu1 20 0 40 200 0 0 0 0 0 0
cpu2 30 0 60 300 0 0 0 0 0 0
cpu3 40 0 80 400 0 0 0 0 0 0
intr 12345
ctxt 999
btime 1700000000
processes 42
procs_running 3
procs_blocked 0
`

func TestResourceViewStat(t *testing.T) {
	out := filterStat(hostStat, []int{1, 3})
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if lines[0] != "cpu  60 0 120 600 0 0 0 0 0 0" {
		t.Errorf("汇总行应为 cpu1+cpu3 之和，得到 %q", lines[0])
	}
	if !strings.Contains(out, "\ncpu1 20 ") || !strings.Contains(out, "\ncpu3 40 ") || strings.Contains(out, "\ncpu0 ") || strings.Contains(out, "\ncpu2 ") {
		t.Errorf("只应保留 cpu1、cpu3：\n%s", out)
	}
	if !strings.Contains(out, "btime 1700000000\n") || !strings.Contains(out, "processes 42\n") {
		t.Errorf("其它行应保留：\n%s", out)
	}
}
