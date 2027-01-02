package sandbox

import (
	"context"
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

// 容器内启动准备（单一镜像交付）：
//   - PrepareCgroup（ADR-457）：compose 使用 cgroup: private，不挂载宿主 cgroup 树。把容器自己的 /sys/fs/cgroup
//     重新挂成可写 cgroup2，把现有进程迁入叶子 init，再在根与 zeokeel 子树启用 cpu/memory/pids；
//     沙箱 cgroup 嵌套在容器 cgroup 之下，受容器资源限制约束。
//   - MountSandboxImage（ADR-455、ADR-461、ADR-558）：把镜像内置的只读 SquashFS（zstd）sandbox.img 挂到 /run/zeokeel/sandbox/<sha>，
//     供沙箱 overlay 作为 lowerdir；挂载父目录固定 0755，不受入口脚本 umask 影响。

const (
	// DefaultCgroupTarget 是容器内的 cgroup2 挂载点。
	DefaultCgroupTarget = "/sys/fs/cgroup"
	// DefaultSandboxImage 是本体镜像内置的沙箱基础镜像（SquashFS + zstd 单层只读镜像）。
	DefaultSandboxImage = "/app/sandbox.img"
	// DefaultSandboxMountDir 是沙箱基础镜像的挂载父目录（容器内 tmpfs）。
	DefaultSandboxMountDir = "/run/zeokeel/sandbox"

	cgroup2SuperMagic = 0x63677270

	// 嵌套委派的叶子与子树名（ADR-457）。
	cgroupInitLeaf   = "init"
	cgroupDelegated  = "zeokeel"
	sandboxMountMode = 0o755
)

var delegatedControllers = []string{"cpu", "memory", "pids"}

// PrepareCgroup 在容器启动早期执行一次 cgroup 委派（幂等）。target 必须是 cgroup2 挂载点。
func PrepareCgroup(ctx context.Context, target string) error {
	if target == "" {
		target = DefaultCgroupTarget
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var st unix.Statfs_t
	if err := unix.Statfs(target, &st); err != nil {
		return fmt.Errorf("读取 %q 文件系统类型失败: %w", target, err)
	}
	if st.Type != cgroup2SuperMagic {
		return fmt.Errorf("%q 不是 cgroup2 挂载（type=%x）；需要 Linux cgroup v2 宿主", target, st.Type)
	}
	if err := ensureWritableCgroup2(target); err != nil {
		return err
	}
	return delegateNestedCgroup(ctx, target, writeCgroupFile)
}

// ensureWritableCgroup2 处理 docker 以只读方式挂载容器 cgroup2 的情况：卸载后以 nosuid,nodev,noexec 重新挂载。
// 私有 cgroup namespace 下新挂载的根就是容器自己的 cgroup，看不到宿主 cgroup 树。
func ensureWritableCgroup2(target string) error {
	if unix.Access(target, unix.W_OK) == nil {
		return nil
	}
	if err := unix.Unmount(target, unix.MNT_DETACH); err != nil {
		return fmt.Errorf("卸载只读 cgroup2 %q 失败: %w", target, err)
	}
	if err := unix.Mount("cgroup2", target, "cgroup2", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return fmt.Errorf("以可写方式重新挂载 cgroup2 到 %q 失败（需要 SYS_ADMIN 与 cgroup: private）: %w", target, err)
	}
	return nil
}

// delegateNestedCgroup 把 root 上的进程迁入叶子 init，再在 root 与 root/zeokeel 启用委派控制器。
// cgroup v2 不允许有进程的节点给子节点启用控制器，所以必须先迁移。write 便于测试替换。
func delegateNestedCgroup(ctx context.Context, root string, write func(path, content string) error) error {
	controllers, err := os.ReadFile(filepath.Join(root, "cgroup.controllers"))
	if err != nil {
		return fmt.Errorf("读取 %q/cgroup.controllers 失败: %w", root, err)
	}
	avail := map[string]bool{}
	for _, c := range strings.Fields(string(controllers)) {
		avail[c] = true
	}
	for _, c := range delegatedControllers {
		if !avail[c] {
			return fmt.Errorf("容器 cgroup 缺少控制器 %s（可用：%s）", c, strings.TrimSpace(string(controllers)))
		}
	}
	leaf := filepath.Join(root, cgroupInitLeaf)
	if err := os.MkdirAll(leaf, 0o755); err != nil {
		return fmt.Errorf("创建 cgroup 叶子 %q 失败: %w", leaf, err)
	}
	procs, err := os.ReadFile(filepath.Join(root, "cgroup.procs"))
	if err != nil {
		return fmt.Errorf("读取 %q/cgroup.procs 失败: %w", root, err)
	}
	for _, pid := range strings.Fields(string(procs)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := write(filepath.Join(leaf, "cgroup.procs"), pid+"\n"); err != nil && !errors.Is(err, unix.ESRCH) {
			return fmt.Errorf("迁移进程 %s 到 %q 失败: %w", pid, leaf, err)
		}
	}
	enable := "+" + strings.Join(delegatedControllers, " +") + "\n"
	if err := write(filepath.Join(root, "cgroup.subtree_control"), enable); err != nil {
		return fmt.Errorf("在 cgroup 根启用控制器失败: %w", err)
	}
	sub := filepath.Join(root, cgroupDelegated)
	if err := os.MkdirAll(sub, 0o755); err != nil {
		return fmt.Errorf("创建委派子树 %q 失败: %w", sub, err)
	}
	if err := write(filepath.Join(sub, "cgroup.subtree_control"), enable); err != nil {
		return fmt.Errorf("在委派子树启用控制器失败: %w", err)
	}
	return nil
}

// MountSandboxImage 计算 sandbox.img 的 sha256，并以只读 loop 方式挂载 SquashFS 镜像到 mountDir/<sha>。
// 已挂载（目录下存在 rootfs 版本标记）时幂等返回；返回 sha256。
func MountSandboxImage(ctx context.Context, image, mountDir string) (string, error) {
	if image == "" {
		image = DefaultSandboxImage
	}
	if mountDir == "" {
		mountDir = DefaultSandboxMountDir
	}
	if err := ensureTraversableDir(mountDir); err != nil {
		return "", err
	}
	sha, err := sandboxImageSHA256(ctx, image)
	if err != nil {
		return "", fmt.Errorf("读取沙箱镜像 %q 失败: %w", image, err)
	}
	target := filepath.Join(mountDir, sha)
	if _, err := os.Stat(filepath.Join(target, "etc", "zeokeel-rootfs-release")); err == nil {
		return sha, nil
	}
	if err := os.RemoveAll(target); err != nil {
		return "", fmt.Errorf("清理未挂载的沙箱镜像目录 %q 失败: %w", target, err)
	}
	if err := ensureTraversableDir(target); err != nil {
		return "", err
	}
	if err := attachReadOnlySquashFS(image, target); err != nil {
		_ = os.RemoveAll(target)
		return "", err
	}
	if _, err := os.Stat(filepath.Join(target, "etc", "zeokeel-rootfs-release")); err != nil {
		_ = unix.Unmount(target, unix.MNT_DETACH)
		_ = os.RemoveAll(target)
		return "", fmt.Errorf("沙箱镜像已挂载但缺少 /etc/zeokeel-rootfs-release: %w", err)
	}
	return sha, nil
}

// ensureTraversableDir 创建目录，并把本次新建的每一级与目标目录本身显式设为 0755：MkdirAll 的权限会被 umask 削减
// （入口脚本 umask 027 → 0750），沙箱 uid 无法穿越时 overlay 挂载 lowerdir 返回 EACCES（ADR-461）。
// 已存在的上级目录不改（不擅自放宽别人的目录）；doctor 的 sandbox-traverse 会报告它们。
func ensureTraversableDir(dir string) error {
	var created []string
	for p := filepath.Clean(dir); ; p = filepath.Dir(p) {
		if _, err := os.Lstat(p); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("检查目录 %q 失败: %w", p, err)
		}
		created = append(created, p)
		if filepath.Dir(p) == p {
			break
		}
	}
	if err := os.MkdirAll(dir, sandboxMountMode); err != nil {
		return fmt.Errorf("创建目录 %q 失败: %w", dir, err)
	}
	if len(created) == 0 {
		created = []string{filepath.Clean(dir)}
	}
	for _, p := range created {
		if err := os.Chmod(p, sandboxMountMode); err != nil {
			return fmt.Errorf("设置目录 %q 权限失败: %w", p, err)
		}
	}
	return nil
}

func sandboxImageSHA256(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, ctxReader{ctx: ctx, r: f}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// attachReadOnlySquashFS 用 LOOP_CONFIGURE + AUTOCLEAR 把只读 SquashFS（zstd）镜像挂到 target。
func attachReadOnlySquashFS(image, target string) error {
	imgF, err := os.Open(image)
	if err != nil {
		return fmt.Errorf("打开沙箱镜像失败: %w", err)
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
		merr := unix.Mount(dev, target, "squashfs", unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV, "")
		_ = loopF.Close()
		if merr != nil {
			return fmt.Errorf("只读挂载沙箱镜像到 %q 失败: %w", target, merr)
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
