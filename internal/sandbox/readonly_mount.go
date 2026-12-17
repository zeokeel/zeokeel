package sandbox

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 可配置只读挂载（ADR-385，第 23.5.1.1 节）：平台把连接器目录等宿主目录只读挂进沙箱 /opt/zeokeel/ 下。
// 与 /proc/sys 的收紧不同，这里的挂载允许执行（连接器程序要能运行），但只读、nosuid、nodev。

// ReadOnlyMountRoot 是只读挂载目标必须位于的沙箱内目录。
const ReadOnlyMountRoot = "/opt/zeokeel/"

// maxReadOnlyMounts 是一次执行最多的只读挂载数。
const maxReadOnlyMounts = 32

// ReadOnlyMount 是一条只读挂载：宿主目录 Source → 沙箱内 Target。
type ReadOnlyMount struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

// validReadOnlyTarget 校验目标路径：规范化绝对路径，位于 /opt/zeokeel/ 之下（不含其本身）。
func validReadOnlyTarget(t string) error {
	if t == "" || strings.ContainsRune(t, 0) || !filepath.IsAbs(t) {
		return fmt.Errorf("只读挂载目标必须是绝对路径：%q", t)
	}
	if filepath.Clean(t) != t {
		return fmt.Errorf("只读挂载目标必须是规范化路径：%q", t)
	}
	if !strings.HasPrefix(t, ReadOnlyMountRoot) || len(t) <= len(ReadOnlyMountRoot) {
		return fmt.Errorf("只读挂载目标必须位于 %s 之下：%q", ReadOnlyMountRoot, t)
	}
	return nil
}

// validateReadOnlyMountFields 只校验字段格式（init 内使用，不访问宿主文件系统）。
func validateReadOnlyMountFields(ms []ReadOnlyMount) error {
	if len(ms) > maxReadOnlyMounts {
		return fmt.Errorf("只读挂载最多 %d 个，当前 %d 个", maxReadOnlyMounts, len(ms))
	}
	for i, m := range ms {
		if m.Source == "" || strings.ContainsRune(m.Source, 0) || !filepath.IsAbs(m.Source) || filepath.Clean(m.Source) != m.Source {
			return fmt.Errorf("只读挂载源必须是规范化的绝对路径：%q", m.Source)
		}
		if err := validReadOnlyTarget(m.Target); err != nil {
			return err
		}
		for _, o := range ms[:i] {
			if withinDir(o.Target, m.Target) || withinDir(m.Target, o.Target) {
				return fmt.Errorf("只读挂载目标互相重叠：%q 与 %q", o.Target, m.Target)
			}
		}
	}
	return nil
}

// validateReadOnlyMounts 校验字段并确认每个源目录在宿主上存在（父进程调用）。
func validateReadOnlyMounts(ms []ReadOnlyMount) error {
	if err := validateReadOnlyMountFields(ms); err != nil {
		return err
	}
	for _, m := range ms {
		fi, err := os.Stat(m.Source)
		if err != nil {
			if os.IsNotExist(err) {
				return fmt.Errorf("只读挂载源不存在：%q", m.Source)
			}
			return fmt.Errorf("读取只读挂载源 %q 失败: %w", m.Source, err)
		}
		if !fi.IsDir() {
			return fmt.Errorf("只读挂载源不是目录：%q", m.Source)
		}
	}
	return nil
}

// ExtractTarSafe 把 tar（或 tar.gz）安全解压到 dest（与 rootfs 导入同一规则：拒绝路径穿越与经符号链接写出、
// 跳过设备文件、权限归一）；供连接器包导入复用（ADR-382）。非法包返回 ErrRootfsInvalid。
func ExtractTarSafe(ctx context.Context, tarPath, dest string) (entries, skipped int, err error) {
	return extractRootfsTar(ctx, tarPath, dest)
}

// FileSHA256 计算文件的 sha256（十六进制）与大小。
func FileSHA256(ctx context.Context, p string) (string, int64, error) {
	return fileSHA256(ctx, p)
}
