package platform

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 镜像内置的连接器包（第 23.5.1.1 节，ADR-492）：本体镜像构建时带上飞书、钉钉、企业微信的连接器包，
// serve 启动时自动导入 connectors.dir，开箱即用；之后仍可用 zeokeel connector import 离线导入其他版本。

// connectorBundleMarker 记录已导入的内置包 sha256，同一个包重启时不再解压。
const connectorBundleMarker = "bundle.sha256"

// BundledConnectorsResult 是一次内置包导入的结果；Skipped 表示没有内置包或已导入过。
type BundledConnectorsResult struct {
	Skipped bool
	ConnectorImportResult
}

// ImportBundledConnectors 导入镜像内置的连接器包 tarPath（不存在时跳过）。已有更新的当前版本时不切换。
func ImportBundledConnectors(ctx context.Context, dir, tarPath string, now func() time.Time) (BundledConnectorsResult, error) {
	if tarPath == "" {
		return BundledConnectorsResult{Skipped: true}, nil
	}
	if _, err := os.Stat(tarPath); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return BundledConnectorsResult{Skipped: true}, nil
		}
		return BundledConnectorsResult{}, fmt.Errorf("读取内置连接器包失败: %w", err)
	}
	sum, _, err := sandbox.FileSHA256(ctx, tarPath)
	if err != nil {
		return BundledConnectorsResult{}, err
	}
	marker := filepath.Join(dir, connectorImportsDir, connectorBundleMarker)
	if b, err := os.ReadFile(marker); err == nil && strings.TrimSpace(string(b)) == sum {
		return BundledConnectorsResult{Skipped: true}, nil
	}
	res, err := ImportConnectors(ctx, ConnectorImportOptions{Dir: dir, TarPath: tarPath, Now: now, KeepNewer: true, RefreshSameSource: true})
	if err != nil {
		return BundledConnectorsResult{}, err
	}
	if err := ensureDir0755(filepath.Dir(marker)); err != nil {
		return BundledConnectorsResult{}, err
	}
	if err := writeFileAtomic(marker, []byte(sum+"\n")); err != nil {
		return BundledConnectorsResult{}, fmt.Errorf("记录内置连接器包失败: %w", err)
	}
	return BundledConnectorsResult{ConnectorImportResult: res}, nil
}

// compareConnectorVersions 比较两个版本号：按 "." 分段，数字段按数值比较；带 "-" 预发布后缀的低于同号正式版。
func compareConnectorVersions(a, b string) int {
	am, ap, _ := strings.Cut(a, "-")
	bm, bp, _ := strings.Cut(b, "-")
	as, bs := strings.Split(am, "."), strings.Split(bm, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		x, y := "0", "0"
		if i < len(as) {
			x = as[i]
		}
		if i < len(bs) {
			y = bs[i]
		}
		if c := compareVersionPart(x, y); c != 0 {
			return c
		}
	}
	switch {
	case ap == bp:
		return 0
	case ap == "":
		return 1
	case bp == "":
		return -1
	}
	return strings.Compare(ap, bp)
}

func compareVersionPart(x, y string) int {
	xi, ex := strconv.ParseUint(x, 10, 64)
	yi, ey := strconv.ParseUint(y, 10, 64)
	if ex == nil && ey == nil {
		switch {
		case xi < yi:
			return -1
		case xi > yi:
			return 1
		}
		return 0
	}
	return strings.Compare(x, y)
}
