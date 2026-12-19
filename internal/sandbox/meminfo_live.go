package sandbox

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/zeokeel/zeokeel/internal/run"
)

// liveMeminfo 是父进程侧持续刷新的 /proc/meminfo 视图（ADR-297，修订 ADR-268 的静态快照）。
//
// 文件放在本次执行的暂存目录（沙箱外）；init 在 pivot 前按路径把它只读 bind 到 /proc/meminfo（init 以沙箱用户身份解析路径，
// 因此暂存目录与本次目录放开为 0711 仅可穿越、文件 0444）；
// 命令运行期间父进程按 cgroup memory.current 原地覆盖（renderMeminfo 定宽，长度不变，读者不会读到半截文件）。
type liveMeminfo struct {
	path    string
	view    string
	mounted bool     // view 是父进程挂的 tmpfs：子进程 clone 后即可卸载（子进程挂载表里有副本，写端 fd 仍有效）
	f       *os.File // 父进程写端
	ro      *os.File // 只读端（测试读取用）
	total   int64
	cg      *cgroup
}

func newLiveMeminfo(dir string, total int64, cg *cgroup) (*liveMeminfo, error) {
	for _, d := range []string{filepath.Dir(dir), dir} {
		if err := os.Chmod(d, 0o711); err != nil {
			return nil, fmt.Errorf("放开暂存目录穿越权限: %w", err)
		}
	}
	// 文件放在本次目录下的独立小 tmpfs（view/）：沙箱内 /proc/self/mountinfo 只显示 tmpfs 内的相对路径，
	// 不泄露宿主 users_dir 路径（ADR-268 的约束）。挂载失败（非 root 单测）时退回普通文件。
	view := filepath.Join(dir, "view")
	if err := os.MkdirAll(view, 0o755); err != nil {
		return nil, fmt.Errorf("创建内存视图目录: %w", err)
	}
	mounted := unix.Mount("tmpfs", view, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "mode=755,size=64k") == nil
	if mounted {
		// 私有传播：不把这个临时 tmpfs 传播到宿主其它挂载命名空间。
		_ = unix.Mount("", view, "", unix.MS_PRIVATE, "")
	}
	path := filepath.Join(view, "meminfo")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o444)
	if err != nil {
		return nil, fmt.Errorf("创建内存视图文件: %w", err)
	}
	if err := f.Chmod(0o444); err != nil {
		_ = f.Close()
		return nil, err
	}
	l := &liveMeminfo{path: path, view: view, mounted: mounted, f: f, total: total, cg: cg}
	if err := l.refresh(); err != nil {
		_ = f.Close()
		return nil, err
	}
	ro, err := os.Open(path)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("打开内存视图文件: %w", err)
	}
	l.ro = ro
	return l, nil
}

func (l *liveMeminfo) refresh() error {
	b := []byte(renderMeminfo(l.total, l.cg.memoryCurrent()))
	if _, err := l.f.WriteAt(b, 0); err != nil {
		return fmt.Errorf("刷新内存视图: %w", err)
	}
	if fi, err := l.f.Stat(); err == nil && fi.Size() > int64(len(b)) {
		_ = l.f.Truncate(int64(len(b)))
	}
	return nil
}

// start 每 interval 刷新一次，返回停止函数（停止后不再写入）。
func (l *liveMeminfo) start(interval time.Duration) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	run.Go(ctx, "sandbox-meminfo", func(ctx context.Context) error {
		defer close(done)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
				_ = l.refresh()
			}
		}
	}, run.LogError)
	return func() {
		cancel()
		<-done
	}
}

// unmountView 卸载父进程侧的 view tmpfs（执行结束时；崩溃遗留由 CleanupStale 卸载）。
func (l *liveMeminfo) unmountView() {
	if l.mounted {
		_ = unix.Unmount(l.view, unix.MNT_DETACH)
		l.mounted = false
	}
}

func (l *liveMeminfo) close() {
	l.unmountView()
	if l.ro != nil {
		_ = l.ro.Close()
	}
	_ = l.f.Close()
}
