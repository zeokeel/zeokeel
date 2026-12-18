package sandbox

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Prepare 创建/校正会话目录与其属主（20.2.2）：用户级 workspace 与用户/会话目录、会话级 upper。
//
// 属主策略（20.2.2「workspace 属主」）：workspace 保留在用户级目录；每次会话启动时保证本会话 host_uid 可读写——
// 若 workspace 顶层属主不是当前 host_uid，则递归 Lchown（不跟随符号链接）到当前 host_uid:host_gid 后再以 0700 开放。
// 同一用户不同会话使用不同 host_uid（20.2.2）；因此平台应避免同一用户的多个会话并发写同一 workspace
// （后启动的会话会改属主；本包按会话串行化同名同 runtime，不跨 runtime 加锁）。后续可用 idmapped mount 消除该限制。
func (m *Manager) Prepare(ctx context.Context, s Session) (SessionPaths, error) {
	if err := ctx.Err(); err != nil {
		return SessionPaths{}, err
	}
	s.Limits = s.Limits.Normalize(m.cfg.Limits)
	paths, err := m.validateSession(s)
	if err != nil {
		return SessionPaths{}, err
	}
	release, err := m.locks.lock(ctx, lockKey(s.UserID, s.RuntimeID))
	if err != nil {
		return SessionPaths{}, err
	}
	defer release()
	if err := m.prepareLocked(ctx, paths, s); err != nil {
		return SessionPaths{}, err
	}
	return paths, nil
}

// prepareLocked 在已持有会话锁的前提下创建/校正目录与属主（调用方需先 validateSession）。
func (m *Manager) prepareLocked(ctx context.Context, paths SessionPaths, s Session) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// 目录安全：所有目录必须是真实目录（不是符号链接），防止在 users 目录下预置符号链接把 chown/删除引向外部。
	ensureRealDir := func(path string, mode os.FileMode, uid, gid int) error {
		fi, err := os.Lstat(path)
		if err != nil {
			if !os.IsNotExist(err) {
				return fmt.Errorf("检查目录 %q 失败: %w", path, err)
			}
			if err := os.MkdirAll(path, mode); err != nil {
				return fmt.Errorf("创建目录 %q 失败: %w", path, err)
			}
			fi, err = os.Lstat(path)
			if err != nil {
				return fmt.Errorf("检查新建目录 %q 失败: %w", path, err)
			}
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return fmt.Errorf("%w：目录 %q 不是真实目录（疑似符号链接或文件）", ErrPathEscape, path)
		}
		if err := os.Chmod(path, mode); err != nil {
			return fmt.Errorf("设置目录 %q 权限失败: %w", path, err)
		}
		if uid >= 0 {
			if err := os.Lchown(path, uid, gid); err != nil {
				return fmt.Errorf("设置目录 %q 属主失败: %w", path, err)
			}
		}
		return nil
	}
	uid, gid := int(s.HostUID), int(s.HostGID)

	// users 根与用户目录：root 属主、0711（允许 host_uid 穿越，不能列举他人目录）
	if err := ensureRealDir(m.cfg.UsersDir, 0o711, 0, 0); err != nil {
		return err
	}
	// 每用户磁盘镜像（ADR-269）：确保镜像已挂在用户目录、大小与 disk_mb 一致（必要时迁移已有数据）。
	// 失败不阻断：该用户本次退回 measure（软限制），原因经 Exec 告警给出。
	_ = m.disks.ensure(ctx, s.UserID, paths.UserDir, s.Limits.DiskMB)
	if err := ensureRealDir(paths.UserDir, 0o711, 0, 0); err != nil {
		return err
	}
	// workspace：用户级持久目录，属主为当前会话 host_uid
	wsFi, err := os.Lstat(paths.WorkspaceDir)
	if err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("检查 workspace %q 失败: %w", paths.WorkspaceDir, err)
		}
		if err := ensureRealDir(paths.WorkspaceDir, 0o700, uid, gid); err != nil {
			return err
		}
	} else {
		if wsFi.Mode()&os.ModeSymlink != 0 || !wsFi.IsDir() {
			return fmt.Errorf("%w：workspace %q 不是真实目录（疑似符号链接或文件）", ErrPathEscape, paths.WorkspaceDir)
		}
		st, ok := wsFi.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("无法读取 workspace %q 的 stat", paths.WorkspaceDir)
		}
		if int(st.Uid) != uid || int(st.Gid) != gid {
			if err := chownTree(paths.WorkspaceDir, s.HostUID, s.HostGID); err != nil {
				return fmt.Errorf("调整 workspace 属主失败: %w", err)
			}
		}
		if err := os.Chmod(paths.WorkspaceDir, 0o700); err != nil {
			return fmt.Errorf("设置 workspace 权限失败: %w", err)
		}
	}

	// sessions 父目录：root 属主、0711；会话目录与 upper：host_uid 属主、0700
	sessionsDir := filepath.Join(paths.UserDir, "sessions")
	if err := ensureRealDir(sessionsDir, 0o711, 0, 0); err != nil {
		return err
	}
	// 会话临时镜像（ADR-462）：会话可写层与执行 work 目录放在独立镜像里，不计入工作区。
	// 失败不阻断：本会话的可写层留在工作区镜像里，原因经 Exec 告警给出。
	if err := m.disks.ensureSession(ctx, s.UserID, s.RuntimeID, paths.SessionDir, s.Limits.ScratchMB); err != nil {
		m.disks.addNotice(s.UserID, "会话临时空间暂与工作区共用："+err.Error())
	}
	// 会话目录若已存在且属主不同（异常复用），递归改属主；否则仅设置顶层
	if fi, err := os.Lstat(paths.SessionDir); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return fmt.Errorf("%w：会话目录 %q 不是真实目录", ErrPathEscape, paths.SessionDir)
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok || int(st.Uid) != uid || int(st.Gid) != gid {
			if err := chownTree(paths.SessionDir, s.HostUID, s.HostGID); err != nil {
				return fmt.Errorf("调整会话目录属主失败: %w", err)
			}
		}
	}
	if err := ensureRealDir(paths.SessionDir, 0o700, uid, gid); err != nil {
		return err
	}
	if err := ensureRealDir(paths.UpperDir, 0o700, uid, gid); err != nil {
		return err
	}
	// 在 upper 中预建与 lower 同名的目录骨架（属主 host_uid、补 0700 写位）：overlay 合并时 upper 目录的属主/权限覆盖
	// lower，使沙箱 root 可在 /etc、/root、/usr/local 等原有目录内创建/重命名文件；不复制任何文件内容。
	// 说明：lower 中已有文件仍是宿主 root 属主，沙箱 root 无法就地改写（copy-up 失败），见 README/报告「已知限制」。
	if err := mirrorRootfsDirs(paths.RootfsDir, paths.UpperDir, s.HostUID, s.HostGID); err != nil {
		return err
	}
	return nil
}

// DestroySession 销毁会话级运行时：删除 users/<user>/sessions/<runtime> 整个目录（upper 随之删除），workspace 保留（20.2.2）。
// 幂等；非法标识返回错误且不触碰任何路径。
func (m *Manager) DestroySession(ctx context.Context, userID, runtimeID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validatePathID("user", userID); err != nil {
		return err
	}
	if err := validatePathID("runtime", runtimeID); err != nil {
		return err
	}
	sessionDir, err := safeJoin(m.cfg.UsersDir, userID, "sessions", runtimeID)
	if err != nil {
		return err
	}
	release, err := m.locks.lock(ctx, lockKey(userID, runtimeID))
	if err != nil {
		return err
	}
	defer release()
	// 长驻进程不占会话锁：删目录前等它们全部退出（调用方已取消它们，这里只是等清理完成）。
	if err := m.procs.wait(ctx, lockKey(userID, runtimeID)); err != nil {
		return err
	}
	// 镜像模式：会话目录在用户镜像内，平台重启后需先挂上才能删到（否则会话可写层残留在镜像里占配额）。
	_ = m.disks.mountExisting(ctx, userID, filepath.Dir(filepath.Dir(sessionDir)))
	if err := m.disks.destroySession(ctx, userID, runtimeID, sessionDir); err != nil {
		return err
	}
	if err := os.RemoveAll(sessionDir); err != nil {
		return fmt.Errorf("删除会话目录 %q 失败: %w", sessionDir, err)
	}
	return nil
}

// DestroyWorkspace 删除用户级 workspace（zeokeel runtime gc 使用；会话目录由 DestroySession 单独清理）。
// 调用方应确保该用户没有活跃会话。幂等；非法标识返回错误。
func (m *Manager) DestroyWorkspace(ctx context.Context, userID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validatePathID("user", userID); err != nil {
		return err
	}
	ws, err := safeJoin(m.cfg.UsersDir, userID, "workspace")
	if err != nil {
		return err
	}
	userDir := filepath.Dir(ws)
	_ = m.disks.mountExisting(ctx, userID, userDir)
	if err := os.RemoveAll(ws); err != nil {
		return fmt.Errorf("删除 workspace %q 失败: %w", ws, err)
	}
	// 镜像内已无会话目录时连同镜像文件一起删除（释放数据盘空间）。
	if err := m.disks.removeImageIfIdle(ctx, userID, userDir); err != nil {
		return fmt.Errorf("删除用户磁盘镜像失败: %w", err)
	}
	return nil
}
