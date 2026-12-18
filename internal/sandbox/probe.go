package sandbox

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Check 是环境自检的单条结果（供 `zeokeel runtime doctor` 与 /admin/runtime 显式降级提示使用，20.2.5/15.3.3）。
type Check struct {
	Name     string // 检查项标识
	OK       bool   // 是否通过
	Required bool   // 是否为沙箱运行必需项
	Detail   string // 说明或失败原因
}

// ProbeReport 是环境自检报告。Supported 表示全部必需项通过；任一必需项失败时调用方应显式禁用沙箱，
// 不得静默降级（20.2.5）。
type ProbeReport struct {
	Checks    []Check
	Supported bool
}

// Failed 返回所有未通过的必需项名称。
func (r ProbeReport) Failed() []string {
	var out []string
	for _, c := range r.Checks {
		if c.Required && !c.OK {
			out = append(out, c.Name)
		}
	}
	return out
}

// Check 按 name 返回检查项。
func (r ProbeReport) Check(name string) (Check, bool) {
	for _, c := range r.Checks {
		if c.Name == name {
			return c, true
		}
	}
	return Check{}, false
}

// Probe 探测当前环境是否满足沙箱运行前置（只做能力检查，不执行用户命令）。
//
// 说明：检查过程会短暂创建/删除暂时目录、在父进程挂载命名空间挂载并立即卸载 proc/sysfs 暂存点，
// 以及在 CgroupRoot 下做一次 mkdir/rmdir 探测；不修改持久配置，不触碰用户 workspace。
// 与 `zeokeel runtime doctor` 的只读要求相比，这里为了真实验证挂载/委派能力做了临时探测（均会清理）；
// 若 doctor 需严格只读，可把 staging/cgroup-writable 子项拆为显式 --probe 模式。
func (m *Manager) Probe(ctx context.Context) ProbeReport {
	var checks []Check
	add := func(name string, required, ok bool, detail string) {
		checks = append(checks, Check{Name: name, OK: ok, Required: required, Detail: detail})
	}
	_ = ctx

	// 1) 平台与身份
	if runtime.GOOS == "linux" {
		add("linux", true, true, "Linux 宿主")
	} else {
		add("linux", true, false, fmt.Sprintf("不支持的操作系统: %s（20.2.5 仅支持 Linux）", runtime.GOOS))
	}
	if os.Geteuid() == 0 {
		add("root", true, true, "进程以 root 运行")
	} else {
		add("root", true, false, fmt.Sprintf("进程 euid=%d，沙箱运行时要求以 root 启动（15.3.3；CLONE_NEWUSER 需要 root 或 userns 内 root）", os.Geteuid()))
	}

	// 2) user namespace 内核开关
	if ok, detail := usernsAvailable(); ok {
		add("userns", true, true, detail)
	} else {
		add("userns", true, false, detail)
	}

	// 3) cgroup v2 与委派
	if m.cfg.DisableCgroup {
		add("cgroup", false, true, "已通过 runtime.disable_cgroup 显式关闭 cgroup 限额（仅测试/无委派环境降级；生产不应关闭）")
	} else {
		ok, detail := probeCgroup(m.cfg.CgroupRoot)
		add("cgroup", true, ok, detail)
	}

	// 4) rootfs 目录
	if fi, err := os.Stat(m.cfg.RootfsDir); err != nil {
		add("rootfs", true, false, fmt.Sprintf("rootfs 目录 %q 不可用: %v（检查 sandbox.img 只读 loop 挂载日志与宿主 /dev/loop-control）", m.cfg.RootfsDir, err))
	} else if !fi.IsDir() {
		add("rootfs", true, false, fmt.Sprintf("rootfs 路径 %q 不是目录", m.cfg.RootfsDir))
	} else {
		add("rootfs", true, true, fmt.Sprintf("rootfs 目录存在: %s", m.cfg.RootfsDir))
	}

	// 5) users 目录可写（用户级 workspace 与会话级 upper 的根）
	if detail, err := probeWritableDir(m.cfg.UsersDir); err != nil {
		add("users", true, false, fmt.Sprintf("users 目录 %q 不可写: %v（15.3.3 需把 /var/lib/zeokeel/users 挂为可写卷）", m.cfg.UsersDir, err))
	} else {
		add("users", true, true, detail)
	}

	// 6) 父进程暂存 proc/sysfs 挂载点能力（决定 userns 内能否挂载 /proc、/sys；本容器 /proc 含锁定子挂载时必需）
	if ok, detail := probeStagingMounts(m.cfg.StagingDir); ok {
		add("staging-mounts", true, true, detail)
	} else {
		add("staging-mounts", true, false, detail)
	}

	rep := ProbeReport{Checks: checks, Supported: true}
	for _, c := range checks {
		if c.Required && !c.OK {
			rep.Supported = false
		}
	}
	return rep
}

// usernsAvailable 检查内核 user namespace 开关（/proc/sys/user/max_user_namespaces 与 unprivileged_userns_clone）。
func usernsAvailable() (bool, string) {
	var problems []string
	if b, err := os.ReadFile("/proc/sys/user/max_user_namespaces"); err != nil {
		problems = append(problems, fmt.Sprintf("无法读取 /proc/sys/user/max_user_namespaces: %v", err))
	} else {
		n, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || n <= 0 {
			problems = append(problems, fmt.Sprintf("max_user_namespaces=%q（需 > 0）", strings.TrimSpace(string(b))))
		}
	}
	if b, err := os.ReadFile("/proc/sys/kernel/unprivileged_userns_clone"); err == nil {
		if strings.TrimSpace(string(b)) == "0" {
			problems = append(problems, "kernel.unprivileged_userns_clone=0（禁用了非特权 user namespace）")
		}
	}
	if len(problems) > 0 {
		return false, strings.Join(problems, "；")
	}
	return true, "user namespace 内核开关可用"
}

// probeCgroup 探测 cgroup v2 挂载与委派（可创建/删除子目录，且 cpu/memory/pids 控制器可用）。
func probeCgroup(root string) (bool, string) {
	if !isCgroup2("/sys/fs/cgroup") {
		return false, "/sys/fs/cgroup 不是 cgroup2 挂载（需 cgroup v2 统一层级）"
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return false, fmt.Sprintf("无法创建 cgroup 父目录 %q: %v（容器需可写 /sys/fs/cgroup 并委派 cgroup v2 子树）", root, err)
	}
	if !isCgroup2(root) {
		return false, fmt.Sprintf("%q 不在 cgroup2 挂载上", root)
	}
	b, err := os.ReadFile(filepath.Join(root, "cgroup.controllers"))
	if err != nil {
		return false, fmt.Sprintf("无法读取 %s/cgroup.controllers: %v", root, err)
	}
	avail := map[string]bool{}
	for _, f := range strings.Fields(string(b)) {
		avail[f] = true
	}
	var missing []string
	for _, ctl := range []string{"cpu", "memory", "pids"} {
		if !avail[ctl] {
			missing = append(missing, ctl)
		}
	}
	if len(missing) > 0 {
		return false, fmt.Sprintf("cgroup 控制器未委派：%q 缺少 %s（可用: %s；需容器运行时在父 cgroup 的 subtree_control 启用控制器）", root, strings.Join(missing, "、"), strings.TrimSpace(string(b)))
	}
	// 可写性探测：创建并删除一个临时子 cgroup 目录
	probe := filepath.Join(root, ".probe-"+strconv.Itoa(os.Getpid()))
	if err := os.Mkdir(probe, 0o755); err != nil {
		return false, fmt.Sprintf("cgroup 子树不可写（mkdir %q 失败: %v）", probe, err)
	}
	_ = os.Remove(probe)
	return true, fmt.Sprintf("cgroup v2 可委派（%q，控制器: %s）", root, strings.TrimSpace(string(b)))
}

// probeWritableDir 探测目录可写（创建并删除临时条目）。
func probeWritableDir(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o711); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".probe-*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	_ = f.Close()
	if err := os.Remove(name); err != nil {
		return "", err
	}
	return fmt.Sprintf("目录可写: %s", dir), nil
}

// probeStagingMounts 验证父进程能在暂存目录挂载 proc/sysfs（userns 内挂载它们的可见性前提），随后卸载清理。
func probeStagingMounts(stagingDir string) (bool, string) {
	if err := os.MkdirAll(stagingDir, 0o700); err != nil {
		return false, fmt.Sprintf("无法创建暂存目录 %q: %v", stagingDir, err)
	}
	base, err := os.MkdirTemp(stagingDir, "probe-")
	if err != nil {
		return false, fmt.Sprintf("无法创建暂存子目录: %v", err)
	}
	defer func() { _ = os.RemoveAll(base) }()
	procDir := filepath.Join(base, "proc")
	sysDir := filepath.Join(base, "sys")
	if err := os.MkdirAll(procDir, 0o700); err != nil {
		return false, fmt.Sprintf("创建暂存 proc 目录失败: %v", err)
	}
	if err := os.MkdirAll(sysDir, 0o700); err != nil {
		return false, fmt.Sprintf("创建暂存 sysfs 目录失败: %v", err)
	}
	if err := unix.Mount("proc", procDir, "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return false, fmt.Sprintf("父进程无法暂存 proc 挂载点（%v）；需 CAP_SYS_ADMIN 且 /proc 在父挂载命名空间可挂载", err)
	}
	defer func() { _ = unix.Unmount(procDir, unix.MNT_DETACH) }()
	if err := unix.Mount("sysfs", sysDir, "sysfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return false, fmt.Sprintf("父进程无法暂存 sysfs 挂载点（%v）", err)
	}
	defer func() { _ = unix.Unmount(sysDir, unix.MNT_DETACH) }()
	return true, "父进程可在暂存目录挂载 proc/sysfs（支持 userns 内挂载 /proc 与只读 /sys）"
}
