package platform

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func currentVersion(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name, "current"))
	require.NoError(t, err)
	return strings.TrimSpace(string(b))
}

// 镜像内置的连接器包（ADR-492）：启动时自动导入；同一个包只导入一次；管理员另行导入的更新版本不被内置包覆盖。
func TestImportBundledConnectors(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "connectors")
	now := func() time.Time { return time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC) }

	// 没有内置包：什么都不做
	res, err := ImportBundledConnectors(ctx, dir, filepath.Join(t.TempDir(), "none.tar"), now)
	require.NoError(t, err)
	assert.True(t, res.Skipped)
	_, err = os.Stat(dir)
	assert.True(t, os.IsNotExist(err))

	// 首次启动：导入并设为当前版本
	b1 := writeConnectorTar(t, demoConnectorFiles("demo", "1.0.0"))
	res, err = ImportBundledConnectors(ctx, dir, b1, now)
	require.NoError(t, err)
	assert.False(t, res.Skipped)
	require.Len(t, res.Items, 1)
	assert.Equal(t, "1.0.0", currentVersion(t, dir, "demo"))

	// 重启（同一个包）：跳过，不再解压
	res, err = ImportBundledConnectors(ctx, dir, b1, now)
	require.NoError(t, err)
	assert.True(t, res.Skipped)

	// 管理员离线导入更新的 1.2.0；升级后的镜像内置 1.1.0：导入但不切换当前版本
	_, err = ImportConnectors(ctx, ConnectorImportOptions{Dir: dir, TarPath: writeConnectorTar(t, demoConnectorFiles("demo", "1.2.0")), Now: now})
	require.NoError(t, err)
	res, err = ImportBundledConnectors(ctx, dir, writeConnectorTar(t, demoConnectorFiles("demo", "1.1.0")), now)
	require.NoError(t, err)
	assert.False(t, res.Skipped)
	assert.Equal(t, "1.2.0", currentVersion(t, dir, "demo"))
	_, err = os.Stat(filepath.Join(dir, "demo", "1.1.0"))
	assert.NoError(t, err)

	// 内置包版本更新（1.10.0 > 1.2.0，按数字比较）：切换
	_, err = ImportBundledConnectors(ctx, dir, writeConnectorTar(t, demoConnectorFiles("demo", "1.10.0")), now)
	require.NoError(t, err)
	assert.Equal(t, "1.10.0", currentVersion(t, dir, "demo"))

	pkgs, err := ListConnectors(dir)
	require.NoError(t, err)
	assert.Len(t, pkgs, 4, "标记文件不影响清点")
}

func TestCompareConnectorVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"1.0.101", "1.0.72", 1},
		{"1.0.72", "1.0.101", -1},
		{"1.3.6", "1.3.6", 0},
		{"2", "1.9.9", 1},
		{"1.0", "1.0.1", -1},
		{"1.0.0-beta", "1.0.0", -1},
	} {
		assert.Equal(t, c.want, compareConnectorVersions(c.a, c.b), "%s vs %s", c.a, c.b)
	}
}
