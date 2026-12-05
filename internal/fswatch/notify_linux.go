//go:build linux

package fswatch

import (
	"os"
	"sync"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

const inotifyMask = unix.IN_CREATE | unix.IN_DELETE | unix.IN_MODIFY | unix.IN_ATTRIB |
	unix.IN_MOVED_FROM | unix.IN_MOVED_TO | unix.IN_DELETE_SELF | unix.IN_MOVE_SELF | unix.IN_CLOSE_WRITE

type inotify struct {
	file    *os.File
	fd      int
	mu      sync.Mutex
	wds     map[string]int
	signal  chan struct{}
	failed  atomic.Bool
	stopped chan struct{}
}

// newNotifier returns an inotify notifier, or nil when inotify is unavailable
// (the watcher then polls).
func newNotifier() notifier {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil
	}
	n := &inotify{
		file: os.NewFile(uintptr(fd), "inotify"), fd: fd, wds: map[string]int{},
		signal: make(chan struct{}, 1), stopped: make(chan struct{}),
	}
	go n.read()
	return n
}

func (n *inotify) read() {
	defer close(n.stopped)
	buffer := make([]byte, 64*1024)
	for {
		count, err := n.file.Read(buffer)
		if err != nil || count <= 0 {
			if err != nil {
				n.failed.Store(true)
			}
			return
		}
		select {
		case n.signal <- struct{}{}:
		default:
		}
	}
}

func (n *inotify) add(dir string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	wd, err := unix.InotifyAddWatch(n.fd, dir, inotifyMask)
	if err != nil {
		return false
	}
	n.wds[dir] = wd
	return true
}

func (n *inotify) remove(dir string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if wd, ok := n.wds[dir]; ok {
		delete(n.wds, dir)
		// The same inode may still be registered under another path.
		for _, other := range n.wds {
			if other == wd {
				return
			}
		}
		_, _ = unix.InotifyRmWatch(n.fd, uint32(wd))
	}
}

func (n *inotify) wake() <-chan struct{} { return n.signal }

func (n *inotify) healthy() bool { return !n.failed.Load() }

func (n *inotify) close() {
	_ = n.file.Close()
	<-n.stopped
}
