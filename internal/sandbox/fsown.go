package sandbox

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// 宿主 root 在用户可控目录树（会话 upper、用户 workspace）上的属主/目录操作（ADR-190）。
//
// 这两棵树的内容由沙箱（宿主非特权 uid）写入：沙箱可以把其中任何目录换成指向宿主路径的符号链接，
// 甚至在遍历进行中替换。按路径字符串操作（MkdirAll/Lchown(path)）会在中间分量上跟随符号链接，
// 让宿主 root 在任意宿主位置建目录或改属主。因此这里一律基于目录 fd 逐级 openat(O_NOFOLLOW|O_DIRECTORY)，
// 所有 mkdirat / fchownat 都相对于已打开、确认不是符号链接的父目录 fd，并带 AT_SYMLINK_NOFOLLOW；
// 遇到符号链接或非目录直接跳过该子树（不报错：那是沙箱自己的内容）。

const dirOpenFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// openDirNoFollow 打开根目录（根本身不得是符号链接）。
func openDirNoFollow(path string) (int, error) {
	fd, err := unix.Open(path, dirOpenFlags, 0)
	if err != nil {
		if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
			return -1, fmt.Errorf("%w：%q 不是真实目录（疑似符号链接）", ErrPathEscape, path)
		}
		return -1, fmt.Errorf("打开目录 %q 失败: %w", path, err)
	}
	return fd, nil
}

// mirrorRootfsDirs 在 upper 中预建 lower 的目录骨架（仅目录，不复制文件内容）。
// 已存在的 upper 条目若是符号链接/非目录（沙箱创建的内容或白化设备）一律不动，并跳过其整个子树。
func mirrorRootfsDirs(rootfs, upper string, uid, gid uint32) error {
	ufd, err := openDirNoFollow(upper)
	if err != nil {
		return err
	}
	defer unix.Close(ufd)
	return mirrorDirAt(rootfs, ufd, uid, gid)
}

// mirrorDirAt 把 lowerDir（宿主 root 属主、只读、可信）下的子目录逐个镜像到 upperFd 下。
func mirrorDirAt(lowerDir string, upperFd int, uid, gid uint32) error {
	entries, err := os.ReadDir(lowerDir)
	if err != nil {
		return fmt.Errorf("遍历 rootfs 目录 %q 失败: %w", lowerDir, err)
	}
	for _, d := range entries {
		if !d.IsDir() {
			continue
		}
		name := d.Name()
		mode := fs.FileMode(0o755)
		if info, ierr := d.Info(); ierr == nil {
			mode = info.Mode().Perm() | 0o700
		}
		var st unix.Stat_t
		serr := unix.Fstatat(upperFd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
		switch {
		case serr == nil:
			if st.Mode&unix.S_IFMT != unix.S_IFDIR {
				continue // 符号链接/文件/白化：沙箱内容，跳过整个子树
			}
			if st.Uid != uid || st.Gid != gid {
				_ = unix.Fchownat(upperFd, name, int(uid), int(gid), unix.AT_SYMLINK_NOFOLLOW)
			}
		case errors.Is(serr, unix.ENOENT):
			if merr := unix.Mkdirat(upperFd, name, uint32(mode)); merr != nil && !errors.Is(merr, unix.EEXIST) {
				return fmt.Errorf("在 upper 预建目录 %q 失败: %w", filepath.Join(lowerDir, name), merr)
			}
			if cerr := unix.Fchownat(upperFd, name, int(uid), int(gid), unix.AT_SYMLINK_NOFOLLOW); cerr != nil {
				return fmt.Errorf("设置 upper 目录 %q 属主失败: %w", name, cerr)
			}
			_ = unix.Fchmodat(upperFd, name, uint32(mode), 0) // fchmodat 不跟随最后分量以外的链接；刚建的是目录
		default:
			continue
		}
		cfd, oerr := unix.Openat(upperFd, name, dirOpenFlags, 0)
		if oerr != nil {
			continue // 期间被换成符号链接（ELOOP）或已删除：跳过
		}
		err := mirrorDirAt(filepath.Join(lowerDir, name), cfd, uid, gid)
		unix.Close(cfd)
		if err != nil {
			return err
		}
	}
	return nil
}

// chownTree 递归改属主（不跟随符号链接；符号链接本身改属主，目标不变）。基于目录 fd，遍历期间
// 目录被换成符号链接也不会逃出 root。
func chownTree(root string, uid, gid uint32) error {
	fd, err := openDirNoFollow(root)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := unix.Fchown(fd, int(uid), int(gid)); err != nil {
		return fmt.Errorf("lchown %q: %w", root, err)
	}
	return chownDirAt(fd, root, uid, gid)
}

func chownDirAt(dirFd int, label string, uid, gid uint32) error {
	// 复制 fd 交给 os.File 读目录项（Close 不影响调用方持有的 dirFd）。
	dup, err := unix.Dup(dirFd)
	if err != nil {
		return fmt.Errorf("读取目录 %q 失败: %w", label, err)
	}
	f := os.NewFile(uintptr(dup), label)
	names, err := f.Readdirnames(-1)
	_ = f.Close()
	if err != nil {
		return fmt.Errorf("读取目录 %q 失败: %w", label, err)
	}
	for _, name := range names {
		if err := unix.Fchownat(dirFd, name, int(uid), int(gid), unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if errors.Is(err, unix.ENOENT) {
				continue
			}
			return fmt.Errorf("lchown %q: %w", filepath.Join(label, name), err)
		}
		cfd, oerr := unix.Openat(dirFd, name, dirOpenFlags, 0)
		if oerr != nil {
			continue // 非目录、符号链接（ELOOP/ENOTDIR）或已删除
		}
		err := chownDirAt(cfd, filepath.Join(label, name), uid, gid)
		unix.Close(cfd)
		if err != nil {
			return err
		}
	}
	return nil
}
