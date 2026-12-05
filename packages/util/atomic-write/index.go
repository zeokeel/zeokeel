// Port of DSH packages/util/atomic-write/src/index.ts.
//
// Atomic file replacement and writer coordination. WriteFileAtomic writes a
// random-suffix sibling with exclusive create and the caller's permission
// bits, then renames it over the target, so readers observe either the old or
// the new complete content and a replaced file ends up with exactly the stated
// mode. WithFileLock serializes cross-process writers of one file through an
// exclusively created `<file>.lock` sibling, so a read-modify-write cycle can
// never resurrect a state another writer just replaced; readers stay lock-free
// because the rename commit is atomic. A lock whose recorded holder process no
// longer exists is taken over.

package atomicwrite

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// Seams the spec replaces (DSH mocks node:fs/promises and process.platform).
var (
	platform     = runtime.GOOS
	renameFile   = os.Rename
	removeFile   = removeForce
	writeNewFile = writeExclusive
	readFile     = os.ReadFile
	lstatFile    = os.Lstat
	probe        = probeProcess
	currentPID   = os.Getpid
	sleep        = sleepContext
	now          = time.Now
)

var transientWindowsRenameErrors = map[string]bool{"EACCES": true, "EBUSY": true, "EPERM": true}

const (
	windowsRenameRetryInitial = 20 * time.Millisecond
	windowsRenameRetryMax     = 200 * time.Millisecond
	windowsRenameRetryLimit   = 8
)

// isTransientWindowsRenameError reports whether Windows reported temporary
// interference with an atomic replacement.
func isTransientWindowsRenameError(err error) bool {
	if platform != "windows" {
		return false
	}
	return transientWindowsRenameErrors[errCode(err)]
}

// renameAtomicTemp replaces the target after bounded retries for transient
// Windows interference.
func renameAtomicTemp(temp, filename string) error {
	delay := windowsRenameRetryInitial
	for retries := 0; ; retries++ {
		err := renameFile(temp, filename)
		if err == nil {
			return nil
		}
		if !isTransientWindowsRenameError(err) || retries >= windowsRenameRetryLimit {
			return err
		}
		_ = sleep(context.Background(), delay)
		delay = min(delay*2, windowsRenameRetryMax)
	}
}

// WriteFileAtomicOptions are the filesystem options for WriteFileAtomic; Mode
// is required so the permission decision stays visible at every call site.
type WriteFileAtomicOptions struct {
	// Mode is stamped on the fresh temp inode and carried through the rename
	// (subject to the process umask, like every fresh inode).
	Mode fs.FileMode
	// DirMode is the permission for parent directories this call creates
	// (subject to the umask; existing directories keep their mode). Zero uses
	// the mkdir default 0o777 — pass 0o700 when the tree holds user-private
	// data.
	DirMode fs.FileMode
}

// WriteFileAtomic replaces filename with content in one atomic step, creating
// parent directories. The content is first written to a random-suffix sibling
// (`<filename>.<12 hex>.tmp`) opened with exclusive create: the open refuses
// to follow a symlink planted at the temp path, and the fresh inode carries
// Mode through the rename, so replacing a wider-permission file narrows it
// without a chmod race. The rename also replaces a symlinked target itself
// instead of writing through to its referent, and the same-directory sibling
// keeps the rename on one filesystem. Windows replacement retries transient
// EACCES, EBUSY, and EPERM failures for a bounded interval while the complete
// temp file remains the rename source. On any remaining failure the temp file
// is removed and the failure returned. Crash durability (fsync) is out of
// scope, exactly as in DSH.
func WriteFileAtomic(filename string, content []byte, options WriteFileAtomicOptions) error {
	dirMode := options.DirMode
	if dirMode == 0 {
		dirMode = 0o777
	}
	if err := os.MkdirAll(filepath.Dir(filename), dirMode); err != nil {
		return err
	}
	// TODO(settings-atomic-durability): Use a replacement that fsyncs the file
	// and parent directory and preserves owner-only permissions on Windows.
	temp := filename + "." + randomHex(6) + ".tmp"
	err := writeNewFile(temp, content, options.Mode)
	if err == nil {
		err = renameAtomicTemp(temp, filename)
	}
	if err != nil {
		_ = removeFile(temp)
		return err
	}
	return nil
}

// isLockContention reports whether an exclusive create found an existing lock.
func isLockContention(err error, lockPath string) bool {
	switch errCode(err) {
	case "EEXIST":
		return true
	case "EPERM":
		// Keep the original EPERM authoritative when lock existence is unproven.
		_, statErr := lstatFile(lockPath)
		return statErr == nil
	}
	return false
}

var pidRecord = regexp.MustCompile(`^\d+\n$`)

// holderExited reports whether the holder a `<pid>\n` record names is proven
// gone: a signal probe finds no such process.
func holderExited(record string) bool {
	// Any other content is being written or was cut short, which proves
	// nothing about its holder.
	if !pidRecord.MatchString(record) {
		return false
	}
	pid, err := strconv.ParseUint(strings.TrimSpace(record), 10, 64)
	// PID 0 addresses the caller's process group, and the probe accepts only
	// positive int32 PIDs.
	if err != nil || pid == 0 || pid > 0x7fffffff {
		return false
	}
	// This process is running; a runtime whose probe cannot see itself must
	// not take over its own lock.
	if int(pid) == currentPID() {
		return false
	}
	// EPERM means the process exists under another user.
	return errCode(probe(int(pid))) == "ESRCH"
}

// readLockRecord returns the lock file's content, or false when it cannot be
// read. A lock that vanished, or that Windows is still deleting, proves
// nothing about a holder.
func readLockRecord(lockPath string) (string, bool) {
	data, err := readFile(lockPath)
	if err != nil {
		return "", false
	}
	return string(data), true
}

// afterClaim is a test seam run right after a takeover claim is created.
var afterClaim func(claim string)

// takeOverExitedLock removes the lock when its recorded holder exited.
// Contenders that read the same record serialize on a claim file named after
// it. Under the claim, the claimant re-reads the lock and probes its PID
// again, and removes it only when it still holds that record and that PID is
// still gone: the record's holder can no longer release it, and no other
// contender can remove it without the claim, so a removal never deletes a lock
// another contender acquired after the dead holder's, including one whose
// holder reused the PID. It reports whether this call removed the lock.
func takeOverExitedLock(lockPath string) (bool, error) {
	record, ok := readLockRecord(lockPath)
	if !ok || !holderExited(record) {
		return false, nil
	}
	sum := sha256.Sum256([]byte(record))
	claim := lockPath + ".takeover-" + hex.EncodeToString(sum[:])[:16]
	if err := writeNewFile(claim, []byte(strconv.Itoa(currentPID())+"\n"), 0o600); err != nil {
		// Another contender owns the claim for this record, or Windows still
		// deletes the claim it released.
		if code := errCode(err); code == "EEXIST" || code == "EPERM" {
			return false, nil
		}
		return false, err
	}
	if afterClaim != nil {
		afterClaim(claim)
	}
	// A claim left behind names a record that is no longer the lock, so it
	// blocks no later takeover.
	defer func() { _ = removeFile(claim) }()
	if again, ok := readLockRecord(lockPath); !ok || again != record || !holderExited(record) {
		return false, nil
	}
	if err := removeFile(lockPath); err != nil {
		// Windows can refuse the removal while other software briefly holds
		// the file; the next attempt retries.
		return false, nil
	}
	return true, nil
}

// Retry cadence for a contended lock. These stay robustness invariants of the
// cross-process write protocol rather than deployment tunables.
const (
	lockRetryInitial = 20 * time.Millisecond
	lockRetryMax     = 200 * time.Millisecond
)

// DefaultLockWait is how long a contender waits when the caller states no
// limit — sized for the render-and-rename cycle every call site had when DSH
// wrote this package. Expiry fails the contender rather than guessing whether
// the existing lock still has an owner.
const DefaultLockWait = 2_000 * time.Millisecond

// FileLockOptions are the options for one WithFileLock acquisition.
// Cancellation (DSH `signal`) is the context passed to WithFileLock.
type FileLockOptions struct {
	// Wait is the maximum time to wait for the lock (DSH `waitMs`); nil waits
	// DefaultLockWait. State one when the holder's operation legitimately runs
	// longer than file work — a credential mutation that refreshes a token
	// performs a network round trip while holding the lock. A pointer because
	// an explicit zero is meaningful: try once (with takeover), never wait.
	Wait *time.Duration
}

// WaitFor is a convenience for FileLockOptions{Wait: &d}.
func WaitFor(d time.Duration) FileLockOptions { return FileLockOptions{Wait: &d} }

// FileLockErrorCode is the code of a lock acquisition timeout.
const FileLockErrorCode = "FILE_LOCK_TIMEOUT"

// FileLockError is a WithFileLock acquisition failure. `FILE_LOCK_TIMEOUT`:
// another writer still held the lock at the wait deadline and the operation
// did not start, so the caller may retry after that writer finishes.
type FileLockError struct {
	*dsherror.HarnessError
	// LockPath is the contended `<filename>.lock` path.
	LockPath string
}

func newFileLockError(lockPath string) *FileLockError {
	return &FileLockError{
		HarnessError: dsherror.Named("FileLockError",
			"atomic-write: timed out waiting for the writer lock at "+lockPath, FileLockErrorCode, nil),
		LockPath: lockPath,
	}
}

// WithFileLock holds the cross-process writer lock for filename around one
// operation. The lock is an exclusively created sibling (`<filename>.lock`);
// paired with the rename-based commit of WriteFileAtomic, readers stay
// lock-free and only writers contend. EEXIST is contention directly; an EPERM
// is contention only when a fresh lstat confirms the lock path exists,
// covering Windows exclusive-create behavior. Windows retries one unconfirmed
// EPERM because the holder can release before the probe; a repeated
// unconfirmed permission error is returned. The lock records its holder's PID.
// A contender removes the lock and retries at once when no process with that
// PID exists (ESRCH); any other lock, including one whose holder exists under
// another user (EPERM) or whose record is incomplete, is waited for.
// Contention backs off exponentially and times out after the deadline with a
// *FileLockError. A holder whose PID a live process reused keeps its lock
// until an operator removes it. PIDs are compared on the contender's host, so
// writers on other hosts or in other PID namespaces sharing the file are
// unsupported. The parent directory must exist.
//
// ctx cancels acquisition and contention waits (DSH `signal`); the operation
// owns cancellation after it starts. The lock releases on both outcomes; a
// release failure replaces the result, as DSH's `finally` does.
func WithFileLock[T any](ctx context.Context, filename string, operation func() (T, error), options FileLockOptions) (result T, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	lockPath := filename + ".lock"
	wait := DefaultLockWait
	if options.Wait != nil {
		wait = *options.Wait
	}
	deadline := now().Add(wait)
	delay := lockRetryInitial
	retriedUnconfirmedPermissionError := false
	for {
		if cause := abortCause(ctx); cause != nil {
			return result, cause
		}
		createErr := writeNewFile(lockPath, []byte(strconv.Itoa(currentPID())+"\n"), 0o600)
		if createErr == nil {
			break
		}
		if !isLockContention(createErr, lockPath) {
			// Windows can release the competing lock between exclusive create
			// and lstat.
			if platform != "windows" || errCode(createErr) != "EPERM" || retriedUnconfirmedPermissionError {
				return result, createErr
			}
			retriedUnconfirmedPermissionError = true
		} else {
			took, takeErr := takeOverExitedLock(lockPath)
			if takeErr != nil {
				return result, takeErr
			}
			if took {
				continue
			}
		}
		if !now().Before(deadline) {
			return result, newFileLockError(lockPath)
		}
		if err := sleep(ctx, delay); err != nil {
			return result, err
		}
		delay = min(delay*2, lockRetryMax)
	}
	defer func() {
		if removeErr := removeFile(lockPath); removeErr != nil {
			var zero T
			result, err = zero, removeErr
		}
	}()
	if cause := abortCause(ctx); cause != nil {
		return result, cause
	}
	return operation()
}

func abortCause(ctx context.Context) error {
	if ctx.Err() == nil {
		return nil
	}
	return context.Cause(ctx)
}

// sleepContext waits d, or returns the context's cause when it ends first
// (node:timers/promises setTimeout with a signal).
func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// writeExclusive is `writeFile(path, data, { mode, flag: 'wx' })`.
func writeExclusive(path string, data []byte, mode fs.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	return errors.Join(writeErr, closeErr)
}

// removeForce is `rm(path, { force: true })`: a missing path is not an error.
func removeForce(path string) error {
	err := os.Remove(path)
	if err != nil && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// randomHex is `randomBytes(n).toString('hex')`.
func randomHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
