package sandbox

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPrepareHostCgroupMissingDirIsNoop(t *testing.T) {
	ok, err := PrepareHostCgroup(filepath.Join(t.TempDir(), "no-such-host-cgroup"), filepath.Join(t.TempDir(), "cgroup"))
	require.NoError(t, err)
	require.False(t, ok)
}

func TestMountRootfsImageMissingImage(t *testing.T) {
	_, err := MountRootfsImage(filepath.Join(t.TempDir(), "missing.img"), filepath.Join(t.TempDir(), "rootfs"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "读取 rootfs 镜像")
}

func TestMountRootfsImageUnreadableImage(t *testing.T) {
	dir := t.TempDir()
	image := filepath.Join(dir, "not-a-directory.img")
	require.NoError(t, os.Mkdir(image, 0o755))
	_, err := MountRootfsImage(image, filepath.Join(dir, "rootfs"))
	require.Error(t, err)
	require.Error(t, err)
}

func TestRootfsImageSHA256(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "rootfs.img")
	require.NoError(t, os.WriteFile(p, []byte("zeokeel-rootfs-test"), 0o644))
	sha, err := rootfsImageSHA256(p)
	require.NoError(t, err)
	require.Len(t, sha, 64)
	require.Equal(t, "5f36d318d351b82f62884d95e2b8a0cb6b5d3ef9d5defc5616cffaae7814f1c8", sha)
}
