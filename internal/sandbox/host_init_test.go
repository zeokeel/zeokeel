package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestSandboxImageDefaults(t *testing.T) {
	// ADR-461：镜像文件与挂载目录不再使用 rootfs 命名。
	require.Equal(t, "/app/sandbox.img", DefaultSandboxImage)
	require.Equal(t, "/run/zeokeel/sandbox", DefaultSandboxMountDir)
	require.Equal(t, "/sys/fs/cgroup", DefaultCgroupTarget)
}

func TestMountSandboxImageMissingImage(t *testing.T) {
	_, err := MountSandboxImage(context.Background(), filepath.Join(t.TempDir(), "missing.img"), filepath.Join(t.TempDir(), "sandbox"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "读取沙箱镜像")
}

func TestMountSandboxImageUnreadableImage(t *testing.T) {
	dir := t.TempDir()
	image := filepath.Join(dir, "not-a-directory.img")
	require.NoError(t, os.Mkdir(image, 0o755))
	_, err := MountSandboxImage(context.Background(), image, filepath.Join(dir, "sandbox"))
	require.Error(t, err)
}

// TestMountSandboxImageMountDirIgnoresUmask（ADR-461）：入口脚本 umask 027 时，挂载父目录仍必须是 0755，
// 否则沙箱 uid 无法穿越，overlay 挂载 lowerdir 返回 EACCES。
func TestMountSandboxImageMountDirIgnoresUmask(t *testing.T) {
	old := syscall.Umask(0o027)
	defer syscall.Umask(old)
	dir := t.TempDir()
	image := filepath.Join(dir, "sandbox.img")
	require.NoError(t, os.WriteFile(image, []byte("不是 SquashFS 镜像"), 0o644))
	mountDir := filepath.Join(dir, "run", "zeokeel", "sandbox")
	// 不是合法 SquashFS（非 root 时也拿不到 loop 设备），挂载必然失败；但挂载父目录必须已建好且可穿越。
	_, err := MountSandboxImage(context.Background(), image, mountDir)
	require.Error(t, err)
	// 新建的每一级（run、run/zeokeel、run/zeokeel/sandbox）都必须是 0755，不只是最后一级。
	for _, p := range []string{filepath.Join(dir, "run"), filepath.Join(dir, "run", "zeokeel"), mountDir} {
		st, err := os.Stat(p)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o755), st.Mode().Perm(), p)
	}
}

// TestMountSandboxImageSquashFS：只读 lower 镜像为 SquashFS（zstd）单层镜像，MountSandboxImage 以只读 loop 挂载后
// 能看到镜像内文件，且 /proc/self/mountinfo 记录的文件系统类型为 squashfs（ADR-558）。
func TestMountSandboxImageSquashFS(t *testing.T) {
	if testing.Short() {
		t.Skip("真实 loop 挂载测试")
	}
	if os.Geteuid() != 0 {
		t.Skip("需要 root 与 loop 设备")
	}
	mksquashfs, err := exec.LookPath("mksquashfs")
	if err != nil {
		t.Skip("缺少 mksquashfs（squashfs-tools）")
	}
	if _, err := os.Stat("/dev/loop-control"); err != nil {
		t.Skip("缺少 /dev/loop-control")
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "root")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "etc"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "etc", "zeokeel-rootfs-release"), []byte("ZEOKEEL_ROOTFS_VERSION=test\n"), 0o644))
	image := filepath.Join(dir, "sandbox.img")
	if out, err := exec.Command(mksquashfs, root, image, "-noappend", "-quiet", "-no-progress", "-comp", "zstd").CombinedOutput(); err != nil {
		t.Fatalf("生成 SquashFS 测试镜像失败: %v\n%s", err, out)
	}
	mountDir := filepath.Join(dir, "sandbox")
	sha, err := MountSandboxImage(context.Background(), image, mountDir)
	require.NoError(t, err)
	target := filepath.Join(mountDir, sha)
	defer func() {
		_ = unix.Unmount(target, unix.MNT_DETACH)
		_ = os.RemoveAll(mountDir)
	}()
	data, err := os.ReadFile(filepath.Join(target, "etc", "zeokeel-rootfs-release"))
	require.NoError(t, err)
	require.Contains(t, string(data), "ZEOKEEL_ROOTFS_VERSION=test")
	mountinfo, err := os.ReadFile("/proc/self/mountinfo")
	require.NoError(t, err)
	require.Contains(t, string(mountinfo), " - squashfs ")
}

func TestSandboxImageSHA256(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sandbox.img")
	require.NoError(t, os.WriteFile(p, []byte("zeokeel-rootfs-test"), 0o644))
	sha, err := sandboxImageSHA256(context.Background(), p)
	require.NoError(t, err)
	require.Equal(t, "5f36d318d351b82f62884d95e2b8a0cb6b5d3ef9d5defc5616cffaae7814f1c8", sha)
}

// fakeCgroupRoot 用普通目录模拟容器 cgroup namespace 根：cgroup.procs 里有两个进程。
func fakeCgroupRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "cgroup.procs"), []byte("1\n27\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "cgroup.controllers"), []byte("cpuset cpu io memory pids\n"), 0o644))
	return root
}

// TestDelegateNestedCgroup（ADR-457）：先把根上的进程迁入叶子 init，再在根与 zeokeel 子树启用 cpu/memory/pids。
func TestDelegateNestedCgroup(t *testing.T) {
	root := fakeCgroupRoot(t)
	var writes []string
	w := func(p, v string) error {
		writes = append(writes, strings.TrimPrefix(p, root)+"="+strings.TrimSpace(v))
		return nil
	}
	require.NoError(t, delegateNestedCgroup(context.Background(), root, w))
	require.Equal(t, []string{
		"/init/cgroup.procs=1",
		"/init/cgroup.procs=27",
		"/cgroup.subtree_control=+cpu +memory +pids",
		"/zeokeel/cgroup.subtree_control=+cpu +memory +pids",
	}, writes)
	require.DirExists(t, filepath.Join(root, "init"))
	require.DirExists(t, filepath.Join(root, "zeokeel"))
}

func TestDelegateNestedCgroupMissingController(t *testing.T) {
	root := fakeCgroupRoot(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, "cgroup.controllers"), []byte("cpu pids\n"), 0o644))
	err := delegateNestedCgroup(context.Background(), root, func(string, string) error { return nil })
	require.Error(t, err)
	require.Contains(t, err.Error(), "memory")
}

// TestDelegateNestedCgroupIgnoresExitedProcess：迁移期间进程已退出（ESRCH）不算失败。
func TestDelegateNestedCgroupIgnoresExitedProcess(t *testing.T) {
	root := fakeCgroupRoot(t)
	w := func(p, v string) error {
		if strings.HasSuffix(p, "/init/cgroup.procs") && strings.TrimSpace(v) == "27" {
			return &os.PathError{Op: "write", Path: p, Err: syscall.ESRCH}
		}
		return nil
	}
	require.NoError(t, delegateNestedCgroup(context.Background(), root, w))
}

func TestPrepareCgroupRejectsNonCgroup2(t *testing.T) {
	err := PrepareCgroup(context.Background(), t.TempDir())
	require.Error(t, err)
	require.Contains(t, err.Error(), "不是 cgroup2")
}
