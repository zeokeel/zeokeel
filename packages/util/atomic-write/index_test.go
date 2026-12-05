// Port of DSH packages/util/atomic-write/tests/atomic-write.spec.ts.
//
// DSH mocks node:fs/promises, process.platform and process.kill through
// vi.mock; the Go spec replaces the package seams the same way.

package atomicwrite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type mockState struct {
	mu                     sync.Mutex
	afterClaim             func(claim string)
	claimFailure           string
	claimRemovalFails      bool
	lockRemovalFails       bool
	lockPermissionFailures int
	releaseLockBeforeProbe bool
	renameAttempts         int
	renameFailures         []string
}

func injected(code, what string) error {
	return &codeError{code: code, message: code + ": " + what}
}

// installMocks wires the spec's vi.mock of node:fs/promises.
func installMocks(t *testing.T) *mockState {
	t.Helper()
	state := &mockState{}
	saved := struct {
		platform     string
		renameFile   func(string, string) error
		removeFile   func(string) error
		writeNewFile func(string, []byte, fs.FileMode) error
		probe        func(int) error
		sleep        func(context.Context, time.Duration) error
		afterClaim   func(string)
	}{platform, renameFile, removeFile, writeNewFile, probe, sleep, afterClaim}
	t.Cleanup(func() {
		platform, renameFile, removeFile, writeNewFile = saved.platform, saved.renameFile, saved.removeFile, saved.writeNewFile
		probe, sleep, afterClaim = saved.probe, saved.sleep, saved.afterClaim
	})
	renameFile = func(from, to string) error {
		state.mu.Lock()
		state.renameAttempts++
		var code string
		if len(state.renameFailures) > 0 {
			code, state.renameFailures = state.renameFailures[0], state.renameFailures[1:]
		}
		state.mu.Unlock()
		if code == "NO_CODE" {
			return errors.New("injected rename failure without a code")
		}
		if code != "" {
			return injected(code, "injected rename failure")
		}
		return os.Rename(from, to)
	}
	removeFile = func(path string) error {
		state.mu.Lock()
		claimFails, lockFails := state.claimRemovalFails, state.lockRemovalFails
		state.mu.Unlock()
		if claimFails && strings.Contains(path, ".lock.takeover-") {
			return injected("EBUSY", "injected claim removal failure")
		}
		if lockFails && strings.HasSuffix(path, ".lock") {
			return injected("EBUSY", "injected lock removal failure")
		}
		return removeForce(path)
	}
	writeNewFile = func(path string, data []byte, mode fs.FileMode) error {
		if strings.Contains(path, ".lock.takeover-") {
			state.mu.Lock()
			failure := state.claimFailure
			state.mu.Unlock()
			if failure != "" {
				return injected(failure, "injected claim failure")
			}
			return writeExclusive(path, data, mode)
		}
		state.mu.Lock()
		fail := state.lockPermissionFailures > 0 && strings.HasSuffix(path, ".lock")
		if fail {
			state.lockPermissionFailures--
		}
		release := state.releaseLockBeforeProbe
		state.mu.Unlock()
		if fail {
			if release {
				_ = os.Remove(path)
			}
			return injected("EPERM", "injected exclusive-create failure")
		}
		return writeExclusive(path, data, mode)
	}
	afterClaim = func(claim string) {
		state.mu.Lock()
		hook := state.afterClaim
		state.mu.Unlock()
		if hook != nil {
			hook(claim)
		}
	}
	return state
}

// instantSleep stands in for vitest's fake timers.
func instantSleep(ctx context.Context, _ time.Duration) error { return ctx.Err() }

// exitedPID is a PID the probe reports as absent.
const exitedPID = 2_000_000_000

// probeExited makes the signal probe report pids as absent, responses times
// each when given (negative: always).
func probeExited(pids []int, responses int) {
	var mu sync.Mutex
	remaining := responses
	probe = func(pid int) error {
		if !slices.Contains(pids, pid) {
			return probeProcess(pid)
		}
		mu.Lock()
		defer mu.Unlock()
		if responses >= 0 && remaining <= 0 {
			return nil
		}
		remaining--
		return injected("ESRCH", "injected")
	}
}

func record(pid int) string { return strconv.Itoa(pid) + "\n" }

func readString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeString(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, entry := range list {
		names = append(names, entry.Name())
	}
	return names
}

func tmpEntries(t *testing.T, dir string) []string {
	var out []string
	for _, name := range entries(t, dir) {
		if strings.Contains(name, ".tmp") {
			out = append(out, name)
		}
	}
	return out
}

func waitForLock(lockPath string) {
	for {
		if _, err := os.Stat(lockPath); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func nothing() (struct{}, error) { return struct{}{}, nil }

func expectTimeout(t *testing.T, err error, lockPath string) {
	t.Helper()
	var lockErr *FileLockError
	if !errors.As(err, &lockErr) {
		t.Fatalf("want FileLockError, got %v", err)
	}
	if !strings.Contains(err.Error(), "timed out waiting for the writer lock") ||
		lockErr.Name != "FileLockError" || lockErr.Code != "FILE_LOCK_TIMEOUT" || lockErr.LockPath != lockPath {
		t.Fatalf("unexpected lock error %+v", lockErr)
	}
}

// --- writeFileAtomic ---

func TestPreservesNonUTF8BinaryContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "native-helper")
	bytes := []byte{0, 255, 128, 0xcf, 0xfa, 0xed, 0xfe}
	if err := WriteFileAtomic(path, bytes, WriteFileAtomicOptions{Mode: 0o700}); err != nil {
		t.Fatal(err)
	}
	if got := readString(t, path); got != string(bytes) {
		t.Fatalf("got %q", got)
	}
}

func TestCreatesTheFileAndItsParentsWithExactlyTheStatedMode(t *testing.T) {
	target := filepath.Join(t.TempDir(), "nested", "deep", "doc.yaml")
	if err := WriteFileAtomic(target, []byte("a: 1\n"), WriteFileAtomicOptions{DirMode: 0o700, Mode: 0o600}); err != nil {
		t.Fatal(err)
	}
	if got := readString(t, target); got != "a: 1\n" {
		t.Fatalf("got %q", got)
	}
	if platform != "windows" {
		dirInfo, _ := os.Stat(filepath.Dir(target))
		fileInfo, _ := os.Stat(target)
		if dirInfo.Mode().Perm() != 0o700 || fileInfo.Mode().Perm() != 0o600 {
			t.Fatalf("modes %v %v", dirInfo.Mode(), fileInfo.Mode())
		}
	}
}

func TestReplacesExistingContentAndNarrowsAWiderPermissionFile(t *testing.T) {
	target := filepath.Join(t.TempDir(), "doc.yaml")
	writeString(t, target, "old")
	_ = os.Chmod(target, 0o644)
	if err := WriteFileAtomic(target, []byte("new"), WriteFileAtomicOptions{Mode: 0o600}); err != nil {
		t.Fatal(err)
	}
	if got := readString(t, target); got != "new" {
		t.Fatalf("got %q", got)
	}
	if info, _ := os.Stat(target); platform != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
}

func TestReplacesASymlinkedTargetItself(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim")
	writeString(t, victim, "victim-content")
	target := filepath.Join(dir, "doc.yaml")
	if err := os.Symlink(victim, target); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if err := WriteFileAtomic(target, []byte("replaced"), WriteFileAtomicOptions{Mode: 0o600}); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Lstat(target); info.Mode()&fs.ModeSymlink != 0 {
		t.Fatal("target is still a symlink")
	}
	if readString(t, target) != "replaced" || readString(t, victim) != "victim-content" {
		t.Fatal("wrote through the symlink")
	}
}

func TestRetriesTransientWindowsRenameInterference(t *testing.T) {
	state := installMocks(t)
	platform, sleep = "windows", instantSleep
	dir := t.TempDir()
	target := filepath.Join(dir, "document")
	writeString(t, target, "old")
	state.renameFailures = []string{"EACCES", "EBUSY", "EPERM"}

	if err := WriteFileAtomic(target, []byte("new"), WriteFileAtomicOptions{Mode: 0o600}); err != nil {
		t.Fatal(err)
	}
	if state.renameAttempts != 4 || readString(t, target) != "new" || len(tmpEntries(t, dir)) != 0 {
		t.Fatalf("attempts=%d", state.renameAttempts)
	}
}

func TestLeavesNoTempSiblingAfterBoundedWindowsRenameRetriesExpire(t *testing.T) {
	state := installMocks(t)
	platform, sleep = "windows", instantSleep
	dir := t.TempDir()
	target := filepath.Join(dir, "document")
	writeString(t, target, "old")
	for range 9 {
		state.renameFailures = append(state.renameFailures, "EPERM")
	}
	err := WriteFileAtomic(target, []byte("new"), WriteFileAtomicOptions{Mode: 0o600})
	if errCode(err) != "EPERM" {
		t.Fatalf("err = %v", err)
	}
	if state.renameAttempts != 9 || readString(t, target) != "old" || len(tmpEntries(t, dir)) != 0 {
		t.Fatalf("attempts=%d", state.renameAttempts)
	}
}

func TestDoesNotRetryAWindowsRenameFailureWithoutATransientCode(t *testing.T) {
	state := installMocks(t)
	platform = "windows"
	dir := t.TempDir()
	state.renameFailures = []string{"NO_CODE"}
	err := WriteFileAtomic(filepath.Join(dir, "document"), []byte("new"), WriteFileAtomicOptions{Mode: 0o600})
	if err == nil || !strings.Contains(err.Error(), "without a code") {
		t.Fatalf("err = %v", err)
	}
	if state.renameAttempts != 1 || len(tmpEntries(t, dir)) != 0 {
		t.Fatalf("attempts=%d", state.renameAttempts)
	}
}

func TestDoesNotRetryRenamePermissionFailuresOutsideWindows(t *testing.T) {
	state := installMocks(t)
	platform = "linux"
	state.renameFailures = []string{"EPERM"}
	err := WriteFileAtomic(filepath.Join(t.TempDir(), "document"), []byte("new"), WriteFileAtomicOptions{Mode: 0o600})
	if errCode(err) != "EPERM" || state.renameAttempts != 1 {
		t.Fatalf("err=%v attempts=%d", err, state.renameAttempts)
	}
}

func TestTempSiblingNaming(t *testing.T) {
	installMocks(t)
	var seen string
	writeNewFile = func(path string, data []byte, mode fs.FileMode) error {
		seen = path
		return writeExclusive(path, data, mode)
	}
	target := filepath.Join(t.TempDir(), "doc.yaml")
	if err := WriteFileAtomic(target, []byte("x"), WriteFileAtomicOptions{Mode: 0o600}); err != nil {
		t.Fatal(err)
	}
	suffix := strings.TrimPrefix(seen, target+".")
	if len(suffix) != len("0123456789ab.tmp") || !strings.HasSuffix(suffix, ".tmp") {
		t.Fatalf("temp path %q", seen)
	}
	if _, err := hex.DecodeString(strings.TrimSuffix(suffix, ".tmp")); err != nil {
		t.Fatalf("temp suffix %q", suffix)
	}
}

// --- withFileLock ---

func TestCancelsAWaitingWriterWithoutReleasingTheCurrentHolder(t *testing.T) {
	target := filepath.Join(t.TempDir(), "document")
	release := make(chan struct{})
	entered := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		_, err := WithFileLock(context.Background(), target, func() (struct{}, error) {
			close(entered)
			<-release
			return struct{}{}, nil
		}, FileLockOptions{})
		holderDone <- err
	}()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	var called atomic.Bool
	operation := func() (struct{}, error) { called.Store(true); return struct{}{}, nil }
	waiter := make(chan error, 1)
	go func() {
		_, err := WithFileLock(ctx, target, operation, WaitFor(10*time.Second))
		waiter <- err
	}()
	cancel()
	if err := <-waiter; err == nil {
		t.Fatal("waiter was not cancelled")
	}
	if called.Load() || readString(t, target+".lock") != record(os.Getpid()) {
		t.Fatal("holder lost its lock")
	}
	if _, err := WithFileLock(ctx, target, operation, FileLockOptions{}); err == nil {
		t.Fatal("pre-cancelled acquisition ran")
	}
	close(release)
	if err := <-holderDone; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target + ".lock"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lock not released: %v", err)
	}
}

func TestRetriesEPERMOnlyWhenTheLockPathCurrentlyExists(t *testing.T) {
	state := installMocks(t)
	target := filepath.Join(t.TempDir(), "document")
	lockPath := target + ".lock"
	writeString(t, lockPath, "holder\n")
	timer := time.AfterFunc(50*time.Millisecond, func() { _ = os.Remove(lockPath) })
	defer timer.Stop()
	state.lockPermissionFailures = 1
	called := false
	if _, err := WithFileLock(context.Background(), target, func() (struct{}, error) { called = true; return struct{}{}, nil }, FileLockOptions{}); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("operation did not run")
	}
}

func TestPreservesPersistentEPERMWhenNoLockPathExists(t *testing.T) {
	for _, plat := range []string{"windows", "linux"} {
		t.Run(plat, func(t *testing.T) {
			state := installMocks(t)
			platform = plat
			state.lockPermissionFailures = 2
			called := false
			_, err := WithFileLock(context.Background(), filepath.Join(t.TempDir(), "document"),
				func() (struct{}, error) { called = true; return struct{}{}, nil }, FileLockOptions{})
			if errCode(err) != "EPERM" || called {
				t.Fatalf("err=%v called=%v", err, called)
			}
		})
	}
}

func TestAcquiresTheWindowsLockWhenItsHolderReleasesBeforeTheProbe(t *testing.T) {
	state := installMocks(t)
	platform = "windows"
	dir := t.TempDir()
	target := filepath.Join(dir, "document")
	writeString(t, target+".lock", "holder\n")
	state.lockPermissionFailures = 1
	state.releaseLockBeforeProbe = true
	calls := 0
	got, err := WithFileLock(context.Background(), target, func() (string, error) { calls++; return "acquired", nil }, FileLockOptions{})
	if err != nil || got != "acquired" || calls != 1 || len(entries(t, dir)) != 0 {
		t.Fatalf("got=%q err=%v calls=%d entries=%v", got, err, calls, entries(t, dir))
	}
}

func TestRejectsAnInvalidParentHierarchyBeforeRunningTheOperation(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "not-a-directory")
	writeString(t, parent, "occupied")
	called := false
	_, err := WithFileLock(context.Background(), filepath.Join(parent, "document"),
		func() (struct{}, error) { called = true; return struct{}{}, nil }, FileLockOptions{})
	if err == nil || called {
		t.Fatalf("err=%v called=%v", err, called)
	}
	if code := errCode(err); code != "ENOENT" && code != "ENOTDIR" {
		t.Fatalf("code %q: %v", code, err)
	}
}

func TestTakesOverALockWhoseHolderExited(t *testing.T) {
	installMocks(t)
	probeExited([]int{exitedPID}, -1)
	dir := t.TempDir()
	target := filepath.Join(dir, "document")
	writeString(t, target+".lock", record(exitedPID))
	got, err := WithFileLock(context.Background(), target, func() (string, error) {
		data, err := os.ReadFile(target + ".lock")
		return string(data), err
	}, WaitFor(0))
	if err != nil || got != record(os.Getpid()) || len(entries(t, dir)) != 0 {
		t.Fatalf("got=%q err=%v entries=%v", got, err, entries(t, dir))
	}
}

func TestTakesOverTheLockOfAProcessThatReallyExited(t *testing.T) {
	if platform == "windows" {
		t.Skip("Windows reissues an exited PID almost at once")
	}
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Skip("cannot spawn:", err)
	}
	target := filepath.Join(t.TempDir(), "document")
	writeString(t, target+".lock", record(cmd.ProcessState.Pid()))
	got, err := WithFileLock(context.Background(), target, func() (string, error) { return "acquired", nil }, WaitFor(0))
	if err != nil || got != "acquired" {
		t.Fatalf("got=%q err=%v", got, err)
	}
}

func TestAdmitsOneContenderAtATimeWhenSeveralTakeOverTheSameExitedHolder(t *testing.T) {
	installMocks(t)
	probeExited([]int{exitedPID}, -1)
	dir := t.TempDir()
	target := filepath.Join(dir, "document")
	writeString(t, target+".lock", record(exitedPID))
	var active atomic.Int32
	var overlapped atomic.Bool
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			_, err := WithFileLock(context.Background(), target, func() (struct{}, error) {
				if active.Add(1) > 1 {
					overlapped.Store(true)
				}
				time.Sleep(5 * time.Millisecond)
				active.Add(-1)
				return struct{}{}, nil
			}, WaitFor(10*time.Second))
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if overlapped.Load() || len(entries(t, dir)) != 0 {
		t.Fatalf("overlapped=%v entries=%v", overlapped.Load(), entries(t, dir))
	}
}

func TestWaitsForTheLockOfHoldersThatAreNotProvenGone(t *testing.T) {
	cases := []struct{ label, held string }{
		{"a live holder", record(os.Getppid())},
		{"this process", record(os.Getpid())},
		{"an empty record", ""},
		{"an incomplete record", "12"},
		{"a record that is not a PID", "holder\n"},
		{"a record naming a process group", record(0)},
		{"a record beyond the int32 range", "2147483648\n"},
		{"a record beyond the safe integer range", "99999999999999999999\n"},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "document")
			writeString(t, target+".lock", tc.held)
			called := false
			_, err := WithFileLock(context.Background(), target, func() (struct{}, error) { called = true; return struct{}{}, nil }, WaitFor(50*time.Millisecond))
			expectTimeout(t, err, target+".lock")
			if called || readString(t, target+".lock") != tc.held {
				t.Fatal("lock was taken over")
			}
		})
	}
}

func TestWaitsForAHolderWhoseProcessExistsUnderAnotherUser(t *testing.T) {
	installMocks(t)
	probe = func(pid int) error {
		if pid == exitedPID {
			return injected("EPERM", "injected")
		}
		return probeProcess(pid)
	}
	target := filepath.Join(t.TempDir(), "document")
	writeString(t, target+".lock", record(exitedPID))
	_, err := WithFileLock(context.Background(), target, nothing, WaitFor(50*time.Millisecond))
	expectTimeout(t, err, target+".lock")
}

func TestKeepsItsOwnLockWhenTheRuntimeCannotProbeItself(t *testing.T) {
	installMocks(t)
	probeExited([]int{os.Getpid()}, -1)
	target := filepath.Join(t.TempDir(), "document")
	release := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		_, err := WithFileLock(context.Background(), target, func() (struct{}, error) { <-release; return struct{}{}, nil }, FileLockOptions{})
		holderDone <- err
	}()
	waitForLock(target + ".lock")
	_, err := WithFileLock(context.Background(), target, nothing, WaitFor(50*time.Millisecond))
	expectTimeout(t, err, target+".lock")
	close(release)
	if err := <-holderDone; err != nil {
		t.Fatal(err)
	}
}

func TestKeepsALockWhoseHolderReusedTheExitedPIDWhileThisContenderClaimedIt(t *testing.T) {
	state := installMocks(t)
	probeExited([]int{exitedPID}, 1)
	target := filepath.Join(t.TempDir(), "document")
	held := record(exitedPID)
	writeString(t, target+".lock", held)
	state.afterClaim = func(string) {
		state.afterClaim = nil
		_ = os.Remove(target + ".lock")
		writeString(t, target+".lock", held)
	}
	_, err := WithFileLock(context.Background(), target, nothing, WaitFor(50*time.Millisecond))
	expectTimeout(t, err, target+".lock")
	if readString(t, target+".lock") != held {
		t.Fatal("lock replaced")
	}
}

func TestWaitsWhenTheExitedHoldersLockCannotBeRemoved(t *testing.T) {
	state := installMocks(t)
	probeExited([]int{exitedPID}, -1)
	target := filepath.Join(t.TempDir(), "document")
	writeString(t, target+".lock", record(exitedPID))
	state.lockRemovalFails = true
	called := false
	_, err := WithFileLock(context.Background(), target, func() (struct{}, error) { called = true; return struct{}{}, nil }, WaitFor(50*time.Millisecond))
	expectTimeout(t, err, target+".lock")
	if called {
		t.Fatal("operation ran")
	}
}

func TestWaitsForALockItCannotRead(t *testing.T) {
	target := filepath.Join(t.TempDir(), "document")
	if err := os.Mkdir(target+".lock", 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := WithFileLock(context.Background(), target, nothing, WaitFor(50*time.Millisecond))
	expectTimeout(t, err, target+".lock")
}

func TestLeavesAnExitedHoldersLockToTheContenderThatClaimedItsRecord(t *testing.T) {
	installMocks(t)
	probeExited([]int{exitedPID}, -1)
	target := filepath.Join(t.TempDir(), "document")
	held := record(exitedPID)
	writeString(t, target+".lock", held)
	sum := sha256.Sum256([]byte(held))
	writeString(t, target+".lock.takeover-"+hex.EncodeToString(sum[:])[:16], "1\n")
	_, err := WithFileLock(context.Background(), target, nothing, WaitFor(50*time.Millisecond))
	expectTimeout(t, err, target+".lock")
	if readString(t, target+".lock") != held {
		t.Fatal("lock replaced")
	}
}

func TestKeepsALockThatAnotherContenderAcquiredWhileThisOneClaimedTheExitedRecord(t *testing.T) {
	state := installMocks(t)
	probeExited([]int{exitedPID}, -1)
	dir := t.TempDir()
	target := filepath.Join(dir, "document")
	writeString(t, target+".lock", record(exitedPID))
	successor := record(os.Getpid())
	state.afterClaim = func(string) {
		state.afterClaim = nil
		writeString(t, target+".lock", successor)
	}
	_, err := WithFileLock(context.Background(), target, nothing, WaitFor(50*time.Millisecond))
	expectTimeout(t, err, target+".lock")
	if readString(t, target+".lock") != successor || !slices.Equal(entries(t, dir), []string{"document.lock"}) {
		t.Fatalf("entries=%v", entries(t, dir))
	}
}

func TestRetriesAfterAClaimIsRefusedWithEPERM(t *testing.T) {
	state := installMocks(t)
	probeExited([]int{exitedPID}, -1)
	target := filepath.Join(t.TempDir(), "document")
	writeString(t, target+".lock", record(exitedPID))
	state.claimFailure = "EPERM"
	timer := time.AfterFunc(30*time.Millisecond, func() { state.mu.Lock(); state.claimFailure = ""; state.mu.Unlock() })
	defer timer.Stop()
	got, err := WithFileLock(context.Background(), target, func() (string, error) { return "acquired", nil }, WaitFor(10*time.Second))
	if err != nil || got != "acquired" {
		t.Fatalf("got=%q err=%v", got, err)
	}
}

func TestSurfacesAClaimFailureThatIsNotContention(t *testing.T) {
	state := installMocks(t)
	probeExited([]int{exitedPID}, -1)
	target := filepath.Join(t.TempDir(), "document")
	writeString(t, target+".lock", record(exitedPID))
	state.claimFailure = "EIO"
	called := false
	_, err := WithFileLock(context.Background(), target, func() (struct{}, error) { called = true; return struct{}{}, nil }, FileLockOptions{})
	if errCode(err) != "EIO" || called {
		t.Fatalf("err=%v called=%v", err, called)
	}
}

func TestRunsTheOperationWhenItsClaimCannotBeRemovedAfterwards(t *testing.T) {
	state := installMocks(t)
	probeExited([]int{exitedPID}, -1)
	target := filepath.Join(t.TempDir(), "document")
	writeString(t, target+".lock", record(exitedPID))
	state.claimRemovalFails = true
	got, err := WithFileLock(context.Background(), target, func() (string, error) { return "acquired", nil }, WaitFor(0))
	if err != nil || got != "acquired" {
		t.Fatalf("got=%q err=%v", got, err)
	}
}

func TestWaitsForTheCallerStatedLimitRatherThanTheProtocolDefault(t *testing.T) {
	target := filepath.Join(t.TempDir(), "document")
	release := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		_, err := WithFileLock(context.Background(), target, func() (struct{}, error) { <-release; return struct{}{}, nil }, FileLockOptions{})
		holderDone <- err
	}()
	waitForLock(target + ".lock")

	startedAt := time.Now()
	_, err := WithFileLock(context.Background(), target, func() (string, error) { return "impatient", nil }, WaitFor(50*time.Millisecond))
	expectTimeout(t, err, target+".lock")
	if time.Since(startedAt) >= time.Second {
		t.Fatal("waited past the stated limit")
	}

	patient := make(chan string, 1)
	go func() {
		got, _ := WithFileLock(context.Background(), target, func() (string, error) { return "patient", nil }, WaitFor(10*time.Second))
		patient <- got
	}()
	close(release)
	if err := <-holderDone; err != nil {
		t.Fatal(err)
	}
	if got := <-patient; got != "patient" {
		t.Fatalf("got %q", got)
	}
}
