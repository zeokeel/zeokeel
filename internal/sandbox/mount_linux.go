package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// isMountUnsupported 判断挂载/命名空间类系统调用失败是否源于环境能力缺失（用于 UNSUPPORTED 分类与自动禁用判定）。
func isMountUnsupported(err error) bool {
	for _, target := range []error{unix.EPERM, unix.EACCES, unix.EINVAL, unix.ENOSYS, unix.EOPNOTSUPP} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// enableLoopback 在新 net namespace 中启用 lo（初始为 down）。该 netns 由本 userns 拥有，故可直接 ioctl。
func enableLoopback() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("创建 ioctl socket 失败: %w", err)
	}
	defer unix.Close(fd)
	ifr, err := unix.NewIfreq("lo")
	if err != nil {
		return err
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFFLAGS, ifr); err != nil {
		return fmt.Errorf("读取 lo 标志失败: %w", err)
	}
	ifr.SetUint16(ifr.Uint16() | unix.IFF_UP | unix.IFF_RUNNING)
	if err := unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, ifr); err != nil {
		return fmt.Errorf("设置 lo up 失败: %w", err)
	}
	return nil
}

// mountOverlay 挂载 lower(rootfs 只读) + upper(会话级可写) + workdir(执行级) 的 overlay。
// overlay 根带 nosuid,nodev 加固（用户二进制仍可执行；setuid 位与设备节点不生效）。
//
// 优先 userxattr（ADR-190）：userns 内的 overlay 写不了 trusted.overlay.* 扩展属性，删除「lower 自带、upper 也有骨架」
// 的目录时内核要给 upper 目录打 opaque/whiteout 标记，trusted 模式下返回 EIO；userxattr（内核 ≥5.11）改用
// user.overlay.*，属主为沙箱 uid 的 upper 可写，删除/替换 rootfs 自带目录随之可用。文件系统不支持 user xattr
// （或内核较旧）时回退默认模式（此时删除 rootfs 自带目录仍会 EIO，见规格 20.2.2 已知限制）。
// 安全前提：upper 的骨架预建已改为基于目录 fd 且不跟随符号链接（fsown.go），沙箱把 upper 目录换成符号链接不再能误导宿主。
func mountOverlay(spec initSpec) error {
	opts := fmt.Sprintf("lowerdir=%s,upperdir=%s,workdir=%s", spec.RootfsDir, spec.UpperDir, spec.WorkDirHost)
	// ADR-268：/proc/mounts 不暴露宿主绝对路径——基础镜像先 bind 到执行目录下的 lower，再在会话目录内以相对路径挂载
	// （内核按调用时的 cwd 解析并原样显示相对路径）。任一步失败退回绝对路径（只是信息泄露，不影响隔离）。
	if rel, ok := relativeOverlayOpts(spec); ok {
		opts = rel
	}
	flags := uintptr(unix.MS_NOSUID | unix.MS_NODEV)
	err := unix.Mount("overlay", spec.RootMountDir, "overlay", flags, opts+",userxattr")
	if err != nil && isMountUnsupported(err) {
		if err2 := unix.Mount("overlay", spec.RootMountDir, "overlay", flags, opts); err2 == nil {
			return nil
		} else {
			err = err2
		}
	}
	if err != nil {
		return ifail("overlay", isMountUnsupported(err), "挂载 overlay（lower=%s upper=%s）失败: %v", spec.RootfsDir, spec.UpperDir, err)
	}
	return nil
}

// relativeOverlayOpts 把基础镜像 bind 到 <exec>/lower 并 chdir 到会话目录，返回相对路径形式的 overlay 选项。
func relativeOverlayOpts(spec initSpec) (string, bool) {
	sessionDir := filepath.Dir(spec.UpperDir)
	execDir := filepath.Dir(spec.WorkDirHost)
	if filepath.Dir(execDir) != sessionDir {
		return "", false
	}
	lower := filepath.Join(execDir, "lower")
	if err := os.Mkdir(lower, 0o700); err != nil && !os.IsExist(err) {
		return "", false
	}
	if err := unix.Mount(spec.RootfsDir, lower, "", unix.MS_BIND, ""); err != nil {
		return "", false
	}
	if err := unix.Chdir(sessionDir); err != nil {
		_ = unix.Unmount(lower, unix.MNT_DETACH)
		return "", false
	}
	execName := filepath.Base(execDir)
	return fmt.Sprintf("lowerdir=%s/lower,upperdir=%s,workdir=%s/%s", execName, filepath.Base(spec.UpperDir), execName, filepath.Base(spec.WorkDirHost)), true
}

// mountProc 在新根内挂载本 pid namespace 的 /proc，并把 /proc/sys 收紧为只读。
// 说明：本容器 /proc 含锁定子挂载时，内核 mount_too_revealing 会拒绝在 userns 中挂 proc；
// 父进程已通过暂存一份 proc 挂载点（随 clone 复制进子进程 mntns）满足可见性检查。
func mountProc(root string) error {
	target := filepath.Join(root, "proc")
	if err := unix.Mount("proc", target, "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return ifail("mount-proc", isMountUnsupported(err), "挂载 /proc 失败: %v", err)
	}
	// /proc/sys 收紧：直接 remount 子目录无效；先 bind 自身再 remount 为 ro,nosuid,nodev,noexec。
	if err := bindRemountRO(filepath.Join(target, "sys")); err != nil {
		// 降级：卸载后以只读方式整体挂载 /proc（比规格更严格，/proc/sys 自然只读）。
		_ = unix.Unmount(target, unix.MNT_DETACH)
		if err2 := unix.Mount("proc", target, "proc", unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err2 != nil {
			return ifail("harden-proc", isMountUnsupported(err2), "收紧 /proc/sys 失败（%v），退化为只读 /proc 也失败: %v", err, err2)
		}
	}
	return nil
}

// bindRemountRO 把已存在目录绑定到自身并重挂为 ro,nosuid,nodev,noexec。
func bindRemountRO(path string) error {
	return bindRemount(path, path, true)
}

// bindRemount 把 src 绑定到 dst 并重挂为 ro,nosuid,nodev（noexec 为 true 时再加 noexec）。
// 重挂只读失败时卸载并返回错误：不允许留下可写挂载。
func bindRemount(src, dst string, noexec bool) error {
	if err := unix.Mount(src, dst, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("bind %q 到 %q 失败: %w", src, dst, err)
	}
	flags := uintptr(unix.MS_BIND | unix.MS_REMOUNT | unix.MS_RDONLY | unix.MS_NOSUID | unix.MS_NODEV)
	if noexec {
		flags |= unix.MS_NOEXEC
	}
	if err := unix.Mount("", dst, "", flags, ""); err != nil {
		if err2 := unix.Mount(dst, dst, "", flags, ""); err2 != nil {
			if src != dst {
				_ = unix.Unmount(dst, unix.MNT_DETACH)
			}
			return fmt.Errorf("remount ro %q 失败: %w", dst, err2)
		}
	}
	return nil
}

// bindReadOnlyMounts 把只读挂载（ADR-385）绑定到新根：在 overlay upper 中建目标目录，bind 后重挂 ro,nosuid,nodev（允许执行）。
// 必须在 pivot_root 之前调用（源路径在旧根）。
func bindReadOnlyMounts(spec initSpec) error {
	for _, m := range spec.ReadOnly {
		dst := filepath.Join(spec.RootMountDir, m.Target)
		if err := os.MkdirAll(dst, 0o755); err != nil {
			return ifail("readonly-mount", false, "创建只读挂载点 %s 失败: %v", m.Target, err)
		}
		if err := bindRemount(m.Source, dst, false); err != nil {
			return ifail("readonly-mount", isMountUnsupported(err), "只读挂载 %s 失败: %v", m.Target, err)
		}
	}
	return nil
}

// mountSysfs 以只读（ro,nosuid,nodev,noexec）挂载 sysfs；/sys/fs/cgroup 随 sysfs 只读（未挂 cgroup2，
// 沙箱内不可见 cgroup 控制文件，杜绝 release_agent 等写路径；16.7）。
func mountSysfs(spec initSpec) error {
	if !spec.MountSysfs {
		return ifail("mount-sysfs", true, "未提供 sysfs 暂存挂载点，无法以只读 /sys 收紧 /sys/fs/cgroup")
	}
	target := filepath.Join(spec.RootMountDir, "sys")
	if err := unix.Mount("sysfs", target, "sysfs", unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return ifail("mount-sysfs", isMountUnsupported(err), "挂载只读 /sys 失败: %v", err)
	}
	return nil
}

// setupDev 在 tmpfs 上构建最小 /dev：仅绑定安全设备节点（不绑定宿主 /dev 目录或可写敏感路径），
// 并创建标准符号链接；/dev/shm 为独立 tmpfs，/dev/pts 尝试 devpts（可选，失败告警）。
func setupDev(spec initSpec, warn func(string)) error {
	root := spec.RootMountDir
	dev := filepath.Join(root, "dev")
	if err := unix.Mount("tmpfs", dev, "tmpfs", unix.MS_NOSUID|unix.MS_NOEXEC, "mode=755,size=16m"); err != nil {
		return ifail("mount-dev", isMountUnsupported(err), "挂载 /dev tmpfs 失败: %v", err)
	}
	// userns 内不能 mknod（无 CAP_MKNOD/设备 cgroup 限制），只能从宿主 bind 设备节点。
	// /dev/null 必须可用；其余为可选，缺失时告警并跳过。
	devices := []string{"/dev/null", "/dev/zero", "/dev/full", "/dev/random", "/dev/urandom"}
	for _, src := range devices {
		dst := filepath.Join(dev, filepath.Base(src))
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY, 0o666)
		if err != nil {
			if src == "/dev/null" {
				return ifail("dev-null", false, "创建 /dev/null 挂载点失败: %v", err)
			}
			warn(fmt.Sprintf("跳过设备 %s：创建挂载点失败: %v", src, err))
			continue
		}
		_ = f.Close()
		if err := unix.Mount(src, dst, "", unix.MS_BIND, ""); err != nil {
			if src == "/dev/null" {
				return ifail("dev-null", isMountUnsupported(err), "绑定 /dev/null 失败: %v", err)
			}
			_ = os.Remove(dst)
			warn(fmt.Sprintf("跳过设备 %s：绑定失败: %v", src, err))
		}
	}
	for link, target := range map[string]string{
		"fd":     "/proc/self/fd",
		"stdin":  "/proc/self/fd/0",
		"stdout": "/proc/self/fd/1",
		"stderr": "/proc/self/fd/2",
	} {
		_ = os.Symlink(target, filepath.Join(dev, link))
	}
	shm := filepath.Join(dev, "shm")
	if err := os.MkdirAll(shm, 0o1777); err == nil {
		_ = os.Chmod(shm, 0o1777)
		if err := unix.Mount("tmpfs", shm, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "mode=1777,size=64m"); err != nil {
			warn(fmt.Sprintf("/dev/shm 挂载失败（降级为普通目录）: %v", err))
		}
	}
	pts := filepath.Join(dev, "pts")
	if err := os.MkdirAll(pts, 0o755); err == nil {
		if err := unix.Mount("devpts", pts, "devpts", unix.MS_NOSUID|unix.MS_NOEXEC, "newinstance,ptmxmode=0666,mode=0620"); err == nil {
			_ = os.Symlink("pts/ptmx", filepath.Join(dev, "ptmx"))
		} else {
			warn(fmt.Sprintf("/dev/pts 挂载失败（无 PTY 支持）: %v", err))
		}
	}
	return nil
}

// setupTmpAndRun 挂载 /tmp（可执行、nosuid,nodev，大小按内存限额收敛）与 /run（noexec）。
func setupTmpAndRun(spec initSpec) error {
	root := spec.RootMountDir
	tmpSize := fmt.Sprintf("mode=1777,size=%dm", spec.TmpfsMB)
	if err := unix.Mount("tmpfs", filepath.Join(root, "tmp"), "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, tmpSize); err != nil {
		return ifail("mount-tmp", isMountUnsupported(err), "挂载 /tmp tmpfs 失败: %v", err)
	}
	// /tmp 不设 noexec：go test / 构建产物需要在 /tmp 执行。
	if err := unix.Mount("tmpfs", filepath.Join(root, "run"), "tmpfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "mode=755,size=16m"); err != nil {
		return ifail("mount-run", isMountUnsupported(err), "挂载 /run tmpfs 失败: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "run", "zeokeel"), 0o700); err != nil {
		return ifail("run-zeokeel", false, "创建 /run/zeokeel 失败: %v", err)
	}
	return nil
}

// bindWorkspace 把用户级 workspace 绑定到新根 /mnt/workspace（20.2.2），并重挂 nosuid,nodev（保持可写、可执行）。
func bindWorkspace(spec initSpec) error {
	target := filepath.Join(spec.RootMountDir, "mnt", "workspace")
	if err := unix.Mount(spec.WorkspaceDir, target, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return ifail("bind-workspace", isMountUnsupported(err), "绑定 workspace %q → /mnt/workspace 失败: %v", spec.WorkspaceDir, err)
	}
	flags := uintptr(unix.MS_REMOUNT | unix.MS_BIND | unix.MS_NOSUID | unix.MS_NODEV)
	if err := unix.Mount("", target, "", flags, ""); err != nil {
		if err2 := unix.Mount(target, target, "", flags, ""); err2 != nil {
			return ifail("bind-workspace-remount", false, "重挂 workspace（nosuid,nodev）失败: %v", err2)
		}
	}
	return nil
}

// 桥注入相关路径（20.3.11）：pivot 前把宿主 socket bind 到新根 /run/zeokeel 下的暂存点，pivot 后再 bind 到
// 最终 /run/zeokeel/<task_id>.sock 并卸载暂存点，保证最终 socket 挂载在 pivot_root 之后完成且只留一个目标文件。
const (
	bridgeRunDir     = "/run/zeokeel"
	bridgeSourceName = ".bridge-src"
	bridgeTokenName  = "token"
	bridgeLinkName   = "bridge.sock"
)

// bindBridgeSource 在 pivot_root 之前把宿主桥 socket 绑定到新根 /run/zeokeel/.bridge-src 暂存挂载点。
// 源路径是宿主侧 socket（Bridge.AddTask 创建，目录 0711、socket 属主 host_uid 0600），init 以映射后的 host_uid 可解析。
func bindBridgeSource(spec initSpec) error {
	if spec.Bridge == nil {
		return nil
	}
	dst := filepath.Join(spec.RootMountDir, "run", "zeokeel", bridgeSourceName)
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return ifail("bridge-source", false, "创建桥 socket 暂存挂载点失败: %v", err)
	}
	_ = f.Close()
	if err := unix.Mount(spec.Bridge.SocketHostPath, dst, "", unix.MS_BIND, ""); err != nil {
		_ = os.Remove(dst)
		return ifail("bridge-source", isMountUnsupported(err), "绑定桥 socket 源 %q 失败: %v", spec.Bridge.SocketHostPath, err)
	}
	return nil
}

// injectBridge 在 pivot_root 之后、清 fd/降权之前完成桥注入（20.3.11）：
//  1. 把 /run/zeokeel/.bridge-src（pivot 前暂存的 socket 挂载）bind 到 /run/zeokeel/<task_id>.sock；
//  2. 卸载并删除暂存点（最终只保留任务 socket 挂载）；
//  3. 写 /run/zeokeel/token（0600，属主为 userns 内 0 = 宿主 host_uid，由 WriteTokenFileInUserNS 校验）；
//  4. 建稳定符号链接 /run/zeokeel/bridge.sock → <task_id>.sock（zeokeel-call 默认入口；失败仅告警）。
//
// 所有挂载/文件都在沙箱 mntns 的 /run tmpfs 内，退出时随命名空间销毁；宿主无挂载残留，宿主 socket 由平台 RemoveTask 删除。
func injectBridge(spec initSpec, warn func(string)) error {
	if spec.Bridge == nil {
		return nil
	}
	src := filepath.Join(bridgeRunDir, bridgeSourceName)
	taskSock := filepath.Join(bridgeRunDir, spec.Bridge.TaskID+".sock")
	f, err := os.OpenFile(taskSock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return ifail("bridge-mount", false, "创建沙箱内桥 socket 目标失败: %v", err)
	}
	_ = f.Close()
	if err := unix.Mount(src, taskSock, "", unix.MS_BIND, ""); err != nil {
		return ifail("bridge-mount", isMountUnsupported(err), "挂载桥 socket 到 %s 失败: %v", taskSock, err)
	}
	if err := unix.Unmount(src, unix.MNT_DETACH); err != nil {
		return ifail("bridge-mount", false, "卸载桥 socket 暂存挂载点失败: %v", err)
	}
	_ = os.Remove(src)
	fi, err := os.Lstat(taskSock)
	if err != nil {
		return ifail("bridge-mount", false, "桥 socket 挂载后校验失败: %v", err)
	}
	if fi.Mode()&os.ModeSocket == 0 {
		return ifail("bridge-mount", false, "桥 socket 挂载后类型异常（期望 socket）: %v", fi.Mode())
	}
	if err := WriteTokenFileInUserNS(context.Background(), bridgeRunDir, bridgeTokenName, spec.Bridge.Token); err != nil {
		return ifail("bridge-token", false, "写桥 token 文件失败: %v", err)
	}
	if err := os.Symlink(spec.Bridge.TaskID+".sock", filepath.Join(bridgeRunDir, bridgeLinkName)); err != nil && warn != nil {
		warn("创建 /run/zeokeel/bridge.sock 符号链接失败（zeokeel-call 仍可经 ZEOKEEL_BRIDGE_SOCKET 或扫描 *.sock 连接）: " + err.Error())
	}
	return nil
}

// pivotNewRoot 切换根文件系统：pivot_root(newroot, newroot/.old) → chdir("/") → 卸载旧根 → 删除 /.old。
// 顺序要点（20.2.2）：所有新根内挂载必须先完成（本函数由 setupSandbox 在所有挂载之后调用），
// 否则卸载旧根会遮住已 bind 的 workspace。
func pivotNewRoot(spec initSpec) error {
	root := spec.RootMountDir
	old := filepath.Join(root, ".old")
	if err := unix.PivotRoot(root, old); err != nil {
		return ifail("pivot-root", isMountUnsupported(err), "pivot_root(%q, %q) 失败: %v", root, old, err)
	}
	if err := unix.Chdir("/"); err != nil {
		return ifail("chdir-root", false, "pivot_root 后 chdir / 失败: %v", err)
	}
	if err := unix.Unmount("/.old", unix.MNT_DETACH); err != nil {
		return ifail("umount-oldroot", false, "卸载旧根 /.old 失败: %v", err)
	}
	if err := unix.Rmdir("/.old"); err != nil {
		return ifail("rmdir-oldroot", false, "删除 /.old 失败（旧根应已卸载）: %v", err)
	}
	return nil
}

// dropPrivileges 按 20.2.2/16.7 的顺序降权：PR_SET_NO_NEW_PRIVS → capset(全空) → setgid/setuid（映射后的 0）→ 校验。
// 容器内 uid 0 即宿主 host_uid（uid_map 0 host_uid 1），因此用户命令在宿主侧以非特权 uid 运行。
func dropPrivileges() error {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("设置 NO_NEW_PRIVS 失败: %w", err)
	}
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	empty := [2]unix.CapUserData{}
	if err := unix.Capset(&hdr, &empty[0]); err != nil {
		return fmt.Errorf("清空 capabilities 失败: %w", err)
	}
	if err := unix.Setresgid(0, 0, 0); err != nil {
		return fmt.Errorf("setresgid 到映射 gid 失败: %w", err)
	}
	if err := unix.Setresuid(0, 0, 0); err != nil {
		return fmt.Errorf("setresuid 到映射 uid 失败: %w", err)
	}
	// 校验：无任何有效/允许/继承能力，NO_NEW_PRIVS=1，身份为映射后的 0
	var gh unix.CapUserHeader
	gh.Version = unix.LINUX_CAPABILITY_VERSION_3
	var got [2]unix.CapUserData
	if err := unix.Capget(&gh, &got[0]); err != nil {
		return fmt.Errorf("读取 capabilities 校验失败: %w", err)
	}
	for i := range got {
		if got[i].Effective != 0 || got[i].Permitted != 0 || got[i].Inheritable != 0 {
			return fmt.Errorf("capabilities 未清空: %+v", got)
		}
	}
	nnp, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	if err != nil || nnp != 1 {
		return fmt.Errorf("NO_NEW_PRIVS 未生效: nnp=%d err=%v", nnp, err)
	}
	if unix.Getuid() != 0 || unix.Geteuid() != 0 || unix.Getgid() != 0 || unix.Getegid() != 0 {
		return fmt.Errorf("身份不是映射的 0: uid=%d euid=%d gid=%d egid=%d", unix.Getuid(), unix.Geteuid(), unix.Getgid(), unix.Getegid())
	}
	return nil
}
