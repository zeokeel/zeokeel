package sandbox

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// 容器内启动准备（2026-12 单一镜像交付）：
//   - PrepareHostCgroup：把 compose 挂到 /host-cgroup 的宿主 cgroup v2 根委派出一棵子树，并 bind 到
//     /sys/fs/cgroup 后卸载 /host-cgroup，让本体进程只看到委派子树；不再需要独立 cgroup-init 服务。
//   - MountRootfsImage：把镜像内置的只读 ext4 rootfs.img 挂到 /run/zeokeel/rootfs/<sha>，供沙箱 overlay
//     作为 lowerdir；不在宿主机解压 rootfs 碎文件。

const (
	// DefaultHostCgroupDir 是 compose 挂载的宿主 cgroup 根。
	DefaultHostCgroupDir = "/host-cgroup"
	// DefaultCgroupTarget 是容器内的 cgroup2 挂载点。
	DefaultCgroupTarget = "/sys/fs/cgroup"
	// DefaultRootfsImage 是本体镜像内置的 rootfs 磁盘镜像。
	DefaultRootfsImage = "/app/rootfs.img"
	// DefaultRootfsMountDir 是 rootfs 镜像挂载父目录（容器内 tmpfs）。
	DefaultRootfsMountDir = "/run/zeokeel/rootfs"

	cgroup2SuperMagic = 0x63677270
)

// PrepareHostCgroup 在容器启动早期执行一次宿主 cgroup 委派。
//
// 若 hostDir 未被 compose 挂载（本地开发/非容器测试），返回 (false, nil)；
// 容器内正常挂载时必须成功创建 /host-cgroup/zeokeel、启用 cpu/memory/pids、bind 到 /sys/fs/cgroup，
// 并卸载 hostDir 以隐藏宿主 cgroup 根。整个过程幂等（重复执行的容器启动会重新创建）。
func PrepareHostCgroup(hostDir, target string) (bool, error) {
	if hostDir == "" {
		hostDir = DefaultHostCgroupDir
	}
	if target == "" {
		target = DefaultCgroupTarget
	}
	if _, err := os.Stat(hostDir); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("读取宿主 cgroup 挂载点 %q 失败: %w", hostDir, err)
	}
	var st unix.Statfs_t
	if err := unix.Statfs(target, &st); err != nil {
		return false, fmt.Errorf("读取 %q 文件系统类型失败: %w", target, err)
	}
	if st.Type != cgroup2SuperMagic {
		return false, fmt.Errorf("%q 不是 cgroup2 挂载（type=%x）；需要 Linux cgroup v2 宿主", target, st.Type)
	}

	delegated := filepath.Join(hostDir, "zeokeel")
	if err := os.MkdirAll(delegated, 0o755); err != nil {
		return false, fmt.Errorf("创建委派 cgroup 目录 %q 失败: %w", delegated, err)
	}
	// 先确认父 cgroup 可提供的控制器；再在本子树启用 cpu/memory/pids。
	controllers, err := os.ReadFile(filepath.Join(delegated, "cgroup.controllers"))
	if err != nil {
		return false, fmt.Errorf("读取 %q/cgroup.controllers 失败: %w", delegated, err)
	}
	avail := map[string]bool{}
	for _, c := range strings.Fields(string(controllers)) {
		avail[c] = true
	}
	for _, c := range []string{"cpu", "memory", "pids"} {
		if !avail[c] {
			return false, fmt.Errorf("宿主 cgroup 缺少控制器 %s（可用：%s）", c, strings.TrimSpace(string(controllers)))
		}
	}
	if err := os.WriteFile(filepath.Join(delegated, "cgroup.subtree_control"), []byte("+cpu +memory +pids\n"), 0o644); err != nil {
		return false, fmt.Errorf("委派 cgroup 控制器失败: %w", err)
	}
	if err := unix.Mount(delegated, target, "", unix.MS_BIND, ""); err != nil {
		return false, fmt.Errorf("将委派子树 bind 到 %q 失败: %w", target, err)
	}
	// 宿主 cgroup 根只用于启动时创建/委派子树；完成 bind 后立即卸载，容器内只保留 /sys/fs/cgroup 的委派视图。
	if err := unix.Unmount(hostDir, unix.MNT_DETACH); err != nil {
		return false, fmt.Errorf("隐藏宿主 cgroup 挂载点 %q 失败: %w", hostDir, err)
	}
	return true, nil
}

// MountRootfsImage 计算 rootfs.img 的 sha256，并以只读 loop 方式挂载到 rootfsDir/<sha>。
// 已挂载（目录下存在 rootfs 版本标记）时幂等返回；返回 sha256。
func MountRootfsImage(image, rootfsDir string) (string, error) {
	if image == "" {
		image = DefaultRootfsImage
	}
	if rootfsDir == "" {
		rootfsDir = DefaultRootfsMountDir
	}
	sha, err := rootfsImageSHA256(image)
	if err != nil {
		return "", fmt.Errorf("读取 rootfs 镜像 %q 失败: %w", image, err)
	}
	if err := os.MkdirAll(rootfsDir, 0o755); err != nil {
		return "", fmt.Errorf("创建 rootfs 挂载目录 %q 失败: %w", rootfsDir, err)
	}
	target := filepath.Join(rootfsDir, sha)
	if _, err := os.Stat(filepath.Join(target, "etc", "zeokeel-rootfs-release")); err == nil {
		return sha, nil
	}
	if err := os.RemoveAll(target); err != nil {
		return "", fmt.Errorf("清理未挂载的 rootfs 目录 %q 失败: %w", target, err)
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return "", fmt.Errorf("创建 rootfs 挂载点 %q 失败: %w", target, err)
	}
	if err := attachReadOnlyExt4(image, target); err != nil {
		_ = os.RemoveAll(target)
		return "", err
	}
	if _, err := os.Stat(filepath.Join(target, "etc", "zeokeel-rootfs-release")); err != nil {
		_ = unix.Unmount(target, unix.MNT_DETACH)
		_ = os.RemoveAll(target)
		return "", fmt.Errorf("rootfs 镜像已挂载但缺少 /etc/zeokeel-rootfs-release: %w", err)
	}
	return sha, nil
}

func rootfsImageSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// attachReadOnlyExt4 用 LOOP_CONFIGURE + AUTOCLEAR 把只读 ext4 镜像挂到 target。
func attachReadOnlyExt4(image, target string) error {
	imgF, err := os.Open(image)
	if err != nil {
		return fmt.Errorf("打开 rootfs 镜像失败: %w", err)
	}
	defer imgF.Close()
	if err := ensureLoopControlNode(); err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		ctl, err := os.OpenFile("/dev/loop-control", os.O_RDWR, 0)
		if err != nil {
			return fmt.Errorf("打开 /dev/loop-control 失败（需要宿主 loop 设备）: %w", err)
		}
		n, err := unix.IoctlRetInt(int(ctl.Fd()), unix.LOOP_CTL_GET_FREE)
		_ = ctl.Close()
		if err != nil {
			return fmt.Errorf("分配空闲 loop 设备失败: %w", err)
		}
		dev := "/dev/loop" + strconv.Itoa(n)
		if _, serr := os.Stat(dev); errors.Is(serr, os.ErrNotExist) {
			_ = unix.Mknod(dev, unix.S_IFBLK|0o660, int(unix.Mkdev(7, uint32(n))))
		}
		loopF, err := os.OpenFile(dev, os.O_RDWR, 0)
		if err != nil {
			lastErr = fmt.Errorf("打开 %s 失败: %w", dev, err)
			continue
		}
		cfg := unix.LoopConfig{Fd: uint32(imgF.Fd())}
		cfg.Info.Flags = unix.LO_FLAGS_AUTOCLEAR | unix.LO_FLAGS_READ_ONLY
		copy(cfg.Info.File_name[:], image)
		if err := unix.IoctlLoopConfigure(int(loopF.Fd()), &cfg); err != nil {
			_ = loopF.Close()
			lastErr = fmt.Errorf("配置 %s 失败: %w", dev, err)
			if errors.Is(err, unix.EBUSY) {
				continue
			}
			return lastErr
		}
		merr := unix.Mount(dev, target, "ext4", unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV, "")
		_ = loopF.Close()
		if merr != nil {
			return fmt.Errorf("只读挂载 rootfs 镜像到 %q 失败: %w", target, merr)
		}
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("没有可用的 loop 设备")
	}
	return lastErr
}

// ensureLoopControlNode 在容器 /dev 没有 loop-control 节点时按固定主次设备号（10:237）创建。
// 正常 Linux 宿主会由 devtmpfs 提供；容器内只授予 device_cgroup_rules、未 --device 映射时也能工作。
func ensureLoopControlNode() error {
	if _, err := os.Stat("/dev/loop-control"); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("检查 /dev/loop-control 失败: %w", err)
	}
	if err := unix.Mknod("/dev/loop-control", unix.S_IFCHR|0o660, int(unix.Mkdev(10, 237))); err != nil && !errors.Is(err, unix.EEXIST) {
		return fmt.Errorf("创建 /dev/loop-control 失败（需要 MKNOD 与 device_cgroup_rules 放行 c 10:237）: %w", err)
	}
	return nil
}
