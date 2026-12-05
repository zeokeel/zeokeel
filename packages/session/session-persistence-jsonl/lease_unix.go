//go:build !windows

// Port of the POSIX branch of DSH session-persistence-jsonl/src/lease.ts.

package sessionpersistencejsonl

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

type posixLock struct{ file *os.File }

func (l posixLock) release() error { return l.file.Close() }

// lockContention reports flock(2) contention; some libcs spell EWOULDBLOCK
// for EAGAIN.
func lockContention(err error) bool {
	return errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK)
}

func acquireLock(dir string, id session.SessionID) (heldLock, error) {
	path := filepath.Join(dir, LeaseFilename)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	for attempt := 0; attempt < 3; attempt++ {
		if hook := leaseRefusals.open; hook != nil {
			if err := hook(path); err != nil {
				return nil, err
			}
		}
		// Node open(path, 'w'): O_WRONLY|O_CREAT|O_TRUNC, mode 0o666.
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
		if err != nil {
			return nil, err
		}
		tryLock := leaseRefusals.tryLock
		if tryLock == nil {
			tryLock = func(fd int) error { return unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB) }
		}
		if err = tryLock(int(file.Fd())); err != nil {
			_ = file.Close()
			if lockContention(err) {
				return nil, alreadyOwned(id)
			}
			return nil, err
		}
		held, err := file.Stat()
		if err != nil {
			_ = file.Close()
			return nil, err
		}
		if hook := leaseRefusals.beforeStat; hook != nil {
			hook(path)
		}
		current, err := verifyStat(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			_ = file.Close()
			return nil, err
		}
		if err == nil && sameInode(held, current) {
			return posixLock{file: file}, nil
		}
		_ = file.Close()
	}
	return nil, alreadyOwned(id)
}

// verifyStat reads the lock path's current identity, or the injected refusal.
func verifyStat(path string) (os.FileInfo, error) {
	if hook := leaseRefusals.stat; hook != nil {
		if err := hook(path); err != nil {
			return nil, err
		}
	}
	return os.Stat(path)
}

func sameInode(a, b os.FileInfo) bool {
	sa, okA := a.Sys().(*syscall.Stat_t)
	sb, okB := b.Sys().(*syscall.Stat_t)
	return okA && okB && sa.Ino == sb.Ino && uint64(sa.Dev) == uint64(sb.Dev)
}
