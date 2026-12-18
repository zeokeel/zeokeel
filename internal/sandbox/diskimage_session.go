package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/unix"
)

// 会话临时镜像（第 20.2.7 节，ADR-462）：image 模式下每个会话一个稀疏 ext4 镜像
// users_dir/.disks/sessions/<runtime>.img，挂到 users_dir/<user>/sessions/<runtime>（挂载点目录在工作区镜像里）；
// upper/ 与各次执行的 work/ 都在里面，因此会话可写层不计入工作区，df / 显示会话临时空间上限。
// 大小在会话创建时确定（之后不扩缩）；DestroySession 卸载并删除，重置即销毁后重建。

// SessionDisksDirName 是 .disks 下存放会话临时镜像的子目录。
const SessionDisksDirName = "sessions"

func (d *diskManager) sessionImagePath(runtimeID string) (string, error) {
	if err := validatePathID("runtime", runtimeID); err != nil {
		return "", err
	}
	return safeJoin(d.disksDir, SessionDisksDirName, runtimeID+".img")
}

// ensureSession 确保会话临时镜像已挂在 sessionDir。用户未使用工作区镜像（measure 或退回）时不做任何事。
// 返回错误表示本会话退回「可写层在工作区镜像里」（调用方记告警，不阻断命令）。
// 与工作区镜像的扩缩容共用用户锁：缩小工作区镜像时要先卸下其中的会话临时镜像（见 shrink）。
func (d *diskManager) ensureSession(ctx context.Context, userID, runtimeID, sessionDir string, wantMB int) error {
	if d.userMode(userID) != DiskModeImage {
		return nil
	}
	img, err := d.sessionImagePath(runtimeID)
	if err != nil {
		return err
	}
	release, err := d.locks.lock(ctx, userID)
	if err != nil {
		return err
	}
	defer release()
	if _, ok := d.mountedDev(sessionDir); ok {
		return nil
	}
	if dev, ok := imageAttached(img); ok {
		return fmt.Errorf("会话临时镜像已被 %s 使用（可能是同机另一个实例）", dev)
	}
	dir := filepath.Dir(img)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建会话临时镜像目录 %q 失败: %w", dir, err)
	}
	created := false
	if _, err := os.Stat(img); errors.Is(err, os.ErrNotExist) {
		if nonEmptyDir(sessionDir) {
			// 功能上线前创建的会话：可写层已在工作区镜像里，沿用到会话结束（不迁移）。
			return nil
		}
		if wantMB <= 0 {
			wantMB = DefaultScratchMB
		}
		if err := createSparseImage(ctx, img, int64(wantMB)*diskMiB); err != nil {
			return fmt.Errorf("创建会话临时镜像失败: %w", err)
		}
		created = true
	} else if err != nil {
		return fmt.Errorf("检查会话临时镜像失败: %w", err)
	} else if nonEmptyDir(sessionDir) {
		return fmt.Errorf("会话目录 %q 在临时镜像挂载前已有内容", sessionDir)
	}
	if err := os.MkdirAll(sessionDir, 0o700); err != nil {
		return fmt.Errorf("创建会话目录失败: %w", err)
	}
	if err := attachAndMount(img, sessionDir); err != nil {
		return err
	}
	if !created {
		return nil
	}
	// 新建镜像：ext4 元数据占去一部分，在线补足到可见容量 = 上限（与工作区镜像相同，df / 显示设置值）。
	dev, _ := d.mountedDev(sessionDir)
	return d.grow(ctx, img, dev, sessionDir, int64(wantMB)*diskMiB)
}

// destroySession 卸载并删除会话临时镜像（幂等）。
func (d *diskManager) destroySession(ctx context.Context, userID, runtimeID, sessionDir string) error {
	img, err := d.sessionImagePath(runtimeID)
	if err != nil {
		return err
	}
	release, err := d.locks.lock(ctx, userID)
	if err != nil {
		return err
	}
	defer release()
	if _, ok := d.mountedDev(sessionDir); ok {
		if err := unix.Unmount(sessionDir, 0); err != nil {
			if derr := unix.Unmount(sessionDir, unix.MNT_DETACH); derr != nil {
				return fmt.Errorf("卸载会话临时镜像失败: %w", errors.Join(err, derr))
			}
		}
	}
	if err := os.Remove(img); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("删除会话临时镜像失败: %w", err)
	}
	return nil
}

// sessionUsage 返回会话临时镜像的 statfs 用量；未挂载返回 false。
func (d *diskManager) sessionUsage(sessionDir string) (DiskUsage, bool) {
	if _, ok := d.mountedDev(sessionDir); !ok {
		return DiskUsage{}, false
	}
	u, err := statfsUsage(sessionDir)
	if err != nil {
		return DiskUsage{}, false
	}
	return u, true
}

// unmountNested 卸下 dir 之下的会话临时镜像（缩小工作区镜像前；调用方持有用户锁且该用户没有命令在执行）。
// 镜像文件保留，下次 Prepare 时由 ensureSession 重新挂上。
func unmountNested(dir string) error {
	for _, mp := range loopMountsUnder(readMountInfoText(), dir) {
		if err := unix.Unmount(mp, 0); err != nil {
			return fmt.Errorf("卸载会话临时镜像 %q 失败（仍在使用）: %w", mp, err)
		}
	}
	return nil
}

// loopMountsUnder 返回 base 之下全部 loop 挂载点，深的在前（先卸会话镜像，再卸工作区镜像）。
func loopMountsUnder(mountinfo, base string) []string {
	var out []string
	seen := map[string]bool{}
	prefix := filepath.Clean(base) + "/"
	for _, ln := range strings.Split(mountinfo, "\n") {
		mp, src, good := parseMountInfoLine(ln)
		if !good || !strings.HasPrefix(mp, prefix) || seen[mp] || !strings.HasPrefix(src, "/dev/loop") {
			continue
		}
		seen[mp] = true
		out = append(out, mp)
	}
	sort.Slice(out, func(i, j int) bool { return strings.Count(out[i], "/") > strings.Count(out[j], "/") })
	return out
}

// SessionDiskUsage 返回会话临时镜像用量（ADR-462）；未使用临时镜像返回 false。
func (m *Manager) SessionDiskUsage(userID, runtimeID string) (DiskUsage, bool) {
	if validatePathID("user", userID) != nil || validatePathID("runtime", runtimeID) != nil {
		return DiskUsage{}, false
	}
	dir, err := safeJoin(m.cfg.UsersDir, userID, "sessions", runtimeID)
	if err != nil {
		return DiskUsage{}, false
	}
	return m.disks.sessionUsage(dir)
}
