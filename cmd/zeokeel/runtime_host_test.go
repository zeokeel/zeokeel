package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// ADR-457/461：cgroup-setup 不再接受 --host-cgroup；基础镜像挂载命令改名为 sandbox-mount。
func TestRuntimeHostCommands(t *testing.T) {
	root := newRootCmd(&deps{})
	cg := findCmd(t, root, "runtime cgroup-setup")
	require.Nil(t, cg.Flags().Lookup("host-cgroup"), "cgroup-setup 不应再有 --host-cgroup（不挂载宿主 cgroup 树）")
	require.Equal(t, "/sys/fs/cgroup", cg.Flags().Lookup("target").DefValue)

	sm := findCmd(t, root, "runtime sandbox-mount")
	require.True(t, sm.Hidden)
	require.Equal(t, "/app/sandbox.img", sm.Flags().Lookup("image").DefValue)
	require.Equal(t, "/run/zeokeel/sandbox", sm.Flags().Lookup("mount-dir").DefValue)

	c, _, err := root.Find([]string{"runtime", "rootfs-mount"})
	require.True(t, err != nil || c.Name() != "rootfs-mount", "旧命令 rootfs-mount 应删除")
}

func TestRuntimeSandboxMountMissingImage(t *testing.T) {
	_, err := runCmd(t, nil, "runtime", "sandbox-mount", "--image", filepath.Join(t.TempDir(), "none.img"), "--mount-dir", filepath.Join(t.TempDir(), "sb"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "读取沙箱镜像")
}

// ADR-461：基础镜像挂载目录及其父目录必须允许沙箱 uid 穿越（o+x）。
func TestCheckRuntimeSandboxTraversable(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "run", "sandbox")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	// t.TempDir 的两级目录是 0700，放开为 0755，只让被测目录决定结果。
	for p := dir; p != filepath.Dir(filepath.Dir(base)); p = filepath.Dir(p) {
		require.NoError(t, os.Chmod(p, 0o755))
	}
	st, detail := checkRuntimeSandboxTraversable(dir)
	require.Equal(t, "ok", st, detail)

	require.NoError(t, os.Chmod(dir, 0o750))
	st, detail = checkRuntimeSandboxTraversable(dir)
	require.Equal(t, "error", st)
	require.True(t, strings.Contains(detail, dir) && strings.Contains(detail, "750"), detail)
}
