package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// 沙箱内资源视图（ADR-268）：沙箱内看到的 CPU / 内存 = 分配给本次执行的配额。
//
// 父进程在放行 init 前计算 ResourceView（可见 CPU 编号、内存上限与启动时已用量）随 init 规格下发；
// init 挂好 /proc 与 /sys 后，在临时 tmpfs 生成 meminfo / cpuinfo / stat / cpu online 列表，只读 bind 覆盖，
// 再卸载临时 tmpfs（bind 挂载持有文件，源目录不留在沙箱内），并在 exec 前把自身 CPU 亲和性设为这 N 个 CPU。
// CPU 等内容是启动时快照（每次执行是一次性实例），执行期间不更新；/proc/meminfo 在有 cgroup 时由父进程每秒刷新（ADR-297，
// meminfo_live.go）；失败只告警。

// ResourceView 是一次执行的资源视图。
type ResourceView struct {
	CPUs          []int `json:"cpus"`          // 可见 CPU 编号（宿主原编号，升序）
	MemTotalBytes int64 `json:"memTotalBytes"` // 内存上限（memory.max）
	MemUsedBytes  int64 `json:"memUsedBytes"`  // 启动时 cgroup memory.current（无 cgroup 时 0）
	// MeminfoPath 非空时：父进程在宿主侧生成并持续刷新的 meminfo 文件（ADR-297），init 在 pivot 前把它只读 bind 到
	// /proc/meminfo（而不是在 tmpfs 生成静态快照）。路径在暂存目录（沙箱外），pivot 后沙箱内不可见。
	// 注意：不能用父进程打开的 fd（/proc/self/fd/N）作为 bind 源——它属于父进程的挂载命名空间，内核返回 EINVAL。
	MeminfoPath string `json:"meminfoPath,omitempty"`
}

// viewCPUCount 计算可见 CPU 数：ceil(millis/1000)，不超过宿主可用数，至少 1；millis<=0（不限）取宿主可用数。
func viewCPUCount(millis, hostCPUs int) int {
	n := hostCPUs
	if millis > 0 {
		n = (millis + 999) / 1000
		if hostCPUs > 0 && n > hostCPUs {
			n = hostCPUs
		}
	}
	if n < 1 {
		n = 1
	}
	return n
}

// pickCPUs 从可用 CPU 中取编号最小的 n 个（升序）。
func pickCPUs(avail []int, n int) []int {
	s := append([]int(nil), avail...)
	sort.Ints(s)
	if n < len(s) {
		s = s[:n]
	}
	return s
}

// cpuListString 把 CPU 编号列表写成内核 cpulist 格式（如 0-2,5）。
func cpuListString(cpus []int) string {
	s := append([]int(nil), cpus...)
	sort.Ints(s)
	var parts []string
	for i := 0; i < len(s); {
		j := i
		for j+1 < len(s) && s[j+1] == s[j]+1 {
			j++
		}
		if j > i {
			parts = append(parts, fmt.Sprintf("%d-%d", s[i], s[j]))
		} else {
			parts = append(parts, strconv.Itoa(s[i]))
		}
		i = j + 1
	}
	return strings.Join(parts, ",")
}

// renderMeminfo 生成 /proc/meminfo：总量 = 上限，空闲 = 上限 − 已用，不提供 swap。
func renderMeminfo(total, used int64) string {
	kb := func(b int64) int64 {
		if b < 0 {
			return 0
		}
		return b >> 10
	}
	free := total - used
	var b strings.Builder
	for _, kv := range []struct {
		k string
		v int64
	}{
		{"MemTotal", kb(total)}, {"MemFree", kb(free)}, {"MemAvailable", kb(free)},
		{"Buffers", 0}, {"Cached", 0}, {"SwapCached", 0},
		{"Active", kb(used)}, {"Inactive", 0}, {"Unevictable", 0}, {"Mlocked", 0},
		{"SwapTotal", 0}, {"SwapFree", 0}, {"Dirty", 0}, {"Writeback", 0},
		{"AnonPages", kb(used)}, {"Mapped", 0}, {"Shmem", 0},
		{"Slab", 0}, {"SReclaimable", 0}, {"SUnreclaim", 0},
		{"CommitLimit", kb(total)}, {"Committed_AS", kb(used)},
	} {
		fmt.Fprintf(&b, "%-15s %8d kB\n", kv.k+":", kv.v)
	}
	return b.String()
}

// filterCPUInfo 只保留给定编号的处理器条目，并把 "cpu cores"/"siblings" 改为可见核数。
// 格式无法识别（找不到 processor 段）时原样返回。
func filterCPUInfo(host string, cpus []int) string {
	keep := map[int]bool{}
	for _, c := range cpus {
		keep[c] = true
	}
	blocks := strings.Split(host, "\n\n")
	var out []string
	found := false
	for _, blk := range blocks {
		if strings.TrimSpace(blk) == "" {
			continue
		}
		id := -1
		for _, ln := range strings.Split(blk, "\n") {
			k, v, ok := strings.Cut(ln, ":")
			if ok && strings.TrimSpace(k) == "processor" {
				if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
					id = n
				}
			}
		}
		if id < 0 {
			// 非处理器段（如部分架构末尾的公共信息）：保留
			out = append(out, blk)
			continue
		}
		found = true
		if !keep[id] {
			continue
		}
		lines := strings.Split(blk, "\n")
		for i, ln := range lines {
			k, _, ok := strings.Cut(ln, ":")
			if !ok {
				continue
			}
			switch strings.TrimSpace(k) {
			case "cpu cores", "siblings":
				lines[i] = fmt.Sprintf("%s: %d", k, len(cpus))
			}
		}
		out = append(out, strings.Join(lines, "\n"))
	}
	if !found {
		return host
	}
	return strings.Join(out, "\n\n") + "\n\n"
}

// filterStat 只保留给定编号的 cpuN 行，并把汇总行 cpu 重算为它们之和；其它行原样保留。
func filterStat(host string, cpus []int) string {
	keep := map[string]bool{}
	for _, c := range cpus {
		keep["cpu"+strconv.Itoa(c)] = true
	}
	var sum []uint64
	var kept []string
	var rest []string
	aggIdx := -1
	for _, ln := range strings.Split(strings.TrimRight(host, "\n"), "\n") {
		f := strings.Fields(ln)
		if len(f) == 0 {
			continue
		}
		switch {
		case f[0] == "cpu":
			aggIdx = len(rest)
			rest = append(rest, "") // 占位，稍后填汇总
		case strings.HasPrefix(f[0], "cpu"):
			if !keep[f[0]] {
				continue
			}
			for i, v := range f[1:] {
				n, _ := strconv.ParseUint(v, 10, 64)
				if i >= len(sum) {
					sum = append(sum, 0)
				}
				sum[i] += n
			}
			kept = append(kept, ln)
		default:
			rest = append(rest, ln)
		}
	}
	vals := make([]string, len(sum))
	for i, v := range sum {
		vals[i] = strconv.FormatUint(v, 10)
	}
	agg := "cpu  " + strings.Join(vals, " ")
	var out []string
	if aggIdx < 0 {
		out = append(out, agg)
		out = append(out, kept...)
		out = append(out, rest...)
	} else {
		out = append(out, rest[:aggIdx]...)
		out = append(out, agg)
		out = append(out, kept...)
		out = append(out, rest[aggIdx+1:]...)
	}
	return strings.Join(out, "\n") + "\n"
}

// hostAffinityCPUs 返回当前进程可用的 CPU 编号（sched_getaffinity）。
func hostAffinityCPUs() []int {
	var set unix.CPUSet
	if err := unix.SchedGetaffinity(0, &set); err != nil {
		return nil
	}
	var out []int
	for i := 0; i < len(set)*64; i++ {
		if set.IsSet(i) {
			out = append(out, i)
		}
	}
	return out
}

// buildResourceView 由限额与（可选）cgroup 启动时内存用量计算本次执行的资源视图。
func buildResourceView(limits Limits, memUsed int64) *ResourceView {
	avail := hostAffinityCPUs()
	if len(avail) == 0 {
		return nil
	}
	n := viewCPUCount(limits.CPUMillis, len(avail))
	return &ResourceView{
		CPUs:          pickCPUs(avail, n),
		MemTotalBytes: int64(limits.MemoryMB) << 20,
		MemUsedBytes:  memUsed,
	}
}

// applyResourceView 在 init（新根挂载完成、pivot 之前）覆盖 /proc 与 /sys 中的资源文件，并设置 CPU 亲和性。
// 任何一步失败只告警，不阻断命令。
func applyResourceView(root string, v *ResourceView, warn func(string)) {
	if v == nil {
		return
	}
	if len(v.CPUs) > 0 {
		var set unix.CPUSet
		for _, c := range v.CPUs {
			set.Set(c)
		}
		if err := unix.SchedSetaffinity(0, &set); err != nil {
			warn(fmt.Sprintf("设置 CPU 亲和性失败（沙箱内 nproc 可能显示宿主核数）: %v", err))
		}
	}
	// 生成文件的临时 tmpfs：放在新根 /run 下（/run 已是 tmpfs，再叠一层独立小 tmpfs 便于整体卸载）。
	stage := filepath.Join(root, "run", ".zeokeel-view")
	if err := os.MkdirAll(stage, 0o700); err != nil {
		warn(fmt.Sprintf("资源视图暂存目录创建失败: %v", err))
		return
	}
	defer func() { _ = os.Remove(stage) }()
	if err := unix.Mount("tmpfs", stage, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "mode=755,size=4m"); err != nil {
		warn(fmt.Sprintf("资源视图暂存 tmpfs 挂载失败: %v", err))
		return
	}
	defer func() { _ = unix.Unmount(stage, unix.MNT_DETACH) }()

	files := map[string]string{}
	if v.MemTotalBytes > 0 {
		files["proc/meminfo"] = renderMeminfo(v.MemTotalBytes, v.MemUsedBytes)
	}
	if len(v.CPUs) > 0 {
		if b, err := os.ReadFile(filepath.Join(root, "proc", "cpuinfo")); err == nil {
			files["proc/cpuinfo"] = filterCPUInfo(string(b), v.CPUs)
		}
		if b, err := os.ReadFile(filepath.Join(root, "proc", "stat")); err == nil {
			files["proc/stat"] = filterStat(string(b), v.CPUs)
		}
		list := cpuListString(v.CPUs) + "\n"
		for _, f := range []string{"online", "possible", "present"} {
			files["sys/devices/system/cpu/"+f] = list
		}
	}
	names := make([]string, 0, len(files))
	for k := range files {
		names = append(names, k)
	}
	sort.Strings(names)
	for i, rel := range names {
		target := filepath.Join(root, rel)
		if _, err := os.Stat(target); err != nil {
			continue // 该内核没有此文件：跳过
		}
		src := filepath.Join(stage, strconv.Itoa(i))
		if rel == "proc/meminfo" && v.MeminfoPath != "" {
			// 父进程持续刷新的宿主侧文件；失败退回静态快照。
			if merr := unix.Mount(v.MeminfoPath, target, "", unix.MS_BIND, ""); merr != nil {
				warn(fmt.Sprintf("动态内存视图挂载失败（退回启动时快照）: %v", merr))
			} else {
				flags := uintptr(unix.MS_BIND | unix.MS_REMOUNT | unix.MS_RDONLY | unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC)
				if err := unix.Mount("", target, "", flags, ""); err != nil {
					warn(fmt.Sprintf("只读重挂 /%s 失败: %v", rel, err))
				}
				continue
			}
		}
		if err := os.WriteFile(src, []byte(files[rel]), 0o444); err != nil {
			warn(fmt.Sprintf("生成 /%s 视图失败: %v", rel, err))
			continue
		}
		if err := unix.Mount(src, target, "", unix.MS_BIND, ""); err != nil {
			warn(fmt.Sprintf("覆盖 /%s 失败（沙箱内将显示宿主值）: %v", rel, err))
			continue
		}
		flags := uintptr(unix.MS_BIND | unix.MS_REMOUNT | unix.MS_RDONLY | unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC)
		if err := unix.Mount("", target, "", flags, ""); err != nil {
			warn(fmt.Sprintf("只读重挂 /%s 失败: %v", rel, err))
		}
	}
}
