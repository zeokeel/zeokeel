package platform

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// hostNetLockPath 是宿主测试网段（10.204.0.0/16、端口 34000 起）的跨进程锁：大包按用例拆分并行后（ADR-463），
// 不同进程里的真实网络用例会争用同一网关端口，持锁串行执行。
var hostNetLockPath = filepath.Join(os.TempDir(), "zeokeel-test-hostnet.lock")

// lockHostNetwork 持有宿主测试网段的独占锁直到用例结束。
func lockHostNetwork(t *testing.T) {
	t.Helper()
	f, err := os.OpenFile(hostNetLockPath, os.O_CREATE|os.O_RDWR, 0o666)
	if err != nil {
		t.Fatalf("打开宿主网络测试锁: %v", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		t.Fatalf("获取宿主网络测试锁: %v", err)
	}
	t.Cleanup(func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	})
}

// 锁是跨进程独占的：持锁期间另一个打开者拿不到非阻塞锁，释放后可以拿到。
func TestLockHostNetworkExclusive(t *testing.T) {
	probe := func() bool {
		f, err := os.OpenFile(hostNetLockPath, os.O_CREATE|os.O_RDWR, 0o666)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return false
		}
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return true
	}
	t.Run("持锁", func(t *testing.T) {
		lockHostNetwork(t)
		if probe() {
			t.Fatal("持锁期间不应再拿到锁")
		}
	})
	deadline := time.Now().Add(time.Second)
	for !probe() {
		if time.Now().After(deadline) {
			t.Fatal("释放后应能拿到锁")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
