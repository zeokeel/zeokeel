// Port of DSH session-persistence-jsonl/tests/win32.spec.ts: the Win32 error
// vocabulary, the lease semaphore name, and the durable namespace algorithm.
// DSH mocks the kernel32 bindings and runs the same assertions on every host;
// Go keeps the algorithm and vocabulary in win32_durable.go (no build tag) and
// binds the publication primitive to ordinary filesystem calls here, so this
// file runs on Linux while win32_windows.go supplies MoveFileExW.

package sessionpersistencejsonl

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

func TestWin32ErrnoVocabulary(t *testing.T) {
	cases := []struct {
		code     uint32
		name     string
		sentinel error
	}{
		{win32ErrorFileNotFound, "ENOENT", fs.ErrNotExist},
		{win32ErrorPathNotFound, "ENOENT", fs.ErrNotExist},
		{win32ErrorAccessDenied, "EACCES", fs.ErrPermission},
		{win32ErrorNotSameDevice, "EXDEV", syscall.EXDEV},
		{win32ErrorSharingViolation, "EBUSY", syscall.EBUSY},
		{win32ErrorFileExists, "EEXIST", fs.ErrExist},
		{win32ErrorAlreadyExists, "EEXIST", fs.ErrExist},
		{win32ErrorInvalidName, "EINVAL", syscall.EINVAL},
		{9999, "EIO", nil},
	}
	for _, c := range cases {
		if got := win32ErrnoName(c.code); got != c.name {
			t.Fatalf("win32ErrnoName(%d) = %q, want %q", c.code, got, c.name)
		}
		err := newWin32PathError(win32MoveFileExSyscall, c.code, "from", "to")
		if c.sentinel == nil {
			continue
		}
		if !errors.Is(err, c.sentinel) {
			t.Fatalf("Win32 %d does not unwrap to %v: %v", c.code, c.sentinel, err)
		}
	}
	// The message keeps DSH's shape: syscall, errno, Win32 code and both paths.
	err := newWin32PathError(win32MoveFileExSyscall, win32ErrorFileExists, "from", "to")
	if err.Error() != "MoveFileExW EEXIST (Win32 80): from -> to" {
		t.Fatalf("message: %q", err.Error())
	}
	var coded interface{ Win32Code() uint32 }
	if !errors.As(err, &coded) || coded.Win32Code() != win32ErrorFileExists {
		t.Fatalf("win32 code lost: %v", err)
	}
}

func TestWin32PublishReportsNoOverwriteFailure(t *testing.T) {
	root := t.TempDir()
	from, to := filepath.Join(root, "from"), filepath.Join(root, "to")
	must(t, os.WriteFile(from, []byte("x"), 0o600))
	must(t, os.WriteFile(to, []byte("y"), 0o600))
	err := newWin32PathError(win32MoveFileExSyscall, win32ErrorAlreadyExists, from, to)
	if !errors.Is(err, fs.ErrExist) {
		t.Fatalf("already-exists: %v", err)
	}
}

func TestLockSemaphoreName(t *testing.T) {
	name := lockSemaphoreName(`C:\s\session.lock`)
	if !regexp.MustCompile(`^Local\\dsh-session-lock-[0-9a-f]{64}$`).MatchString(name) {
		t.Fatalf("name %q", name)
	}
	// Windows paths are case-insensitive: the name folds case.
	if upper := lockSemaphoreName(`C:\S\SESSION.LOCK`); upper != name {
		t.Fatalf("case folding: %q != %q", upper, name)
	}
	if other := lockSemaphoreName(`C:\s\other.lock`); other == name {
		t.Fatal("distinct paths share a name")
	}
}

// racePublish is the no-overwrite directory publication of the test stand-in:
// a real rename that reports EEXIST instead of replacing an existing target.
func racePublish(racing map[string]bool) func(staging, target string) error {
	return func(staging, target string) error {
		if racing[target] {
			delete(racing, target)
			if err := os.Mkdir(target, 0o700); err != nil {
				return err
			}
			return &win32PathError{syscall: win32MoveFileExSyscall, code: win32ErrorAlreadyExists, path: staging, dest: target}
		}
		if _, err := os.Stat(target); err == nil {
			return &win32PathError{syscall: win32MoveFileExSyscall, code: win32ErrorAlreadyExists, path: staging, dest: target}
		}
		return os.Rename(staging, target)
	}
}

// posixNamespace is the test stand-in for the Windows bindings DSH mocks: the
// same algorithm over `/`-rooted paths.
func posixNamespace(racing map[string]bool, publishErr error) namespaceOps {
	publish := racePublish(racing)
	if publishErr != nil {
		publish = func(string, string) error { return publishErr }
	}
	return namespaceOps{
		assert:    assertDirectory,
		publish:   publish,
		removeAll: func(path string) error { return os.RemoveAll(path) },
	}
}

func ensureViaNamespace(t *testing.T, target string, ops namespaceOps) error {
	t.Helper()
	absolute, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	root := filepath.VolumeName(absolute) + string(filepath.Separator)
	return ensureDurableDirectoryAt(root, splitDurablePath(absolute, root), ops)
}

func TestWin32DurableDirectoryCreatesMissingAncestors(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "a", "b")
	must(t, ensureViaNamespace(t, target, posixNamespace(nil, nil)))
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Fatalf("target: %v", err)
	}
	// Idempotent: every segment already exists.
	must(t, ensureViaNamespace(t, target, posixNamespace(nil, nil)))
	// A racing creator wins; the loser accepts the winner only if it is a
	// directory.
	raced := filepath.Join(root, "raced")
	must(t, ensureViaNamespace(t, raced, posixNamespace(map[string]bool{raced: true}, nil)))
	if info, err := os.Stat(raced); err != nil || !info.IsDir() {
		t.Fatalf("raced target: %v", err)
	}
}

func TestWin32DurableDirectoryStagingNameFitsMaxComponent(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, strings.Repeat("x", 255))
	must(t, ensureViaNamespace(t, target, posixNamespace(nil, nil)))
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("max-length target: %v", err)
	}
	// The staging sibling keeps its own short prefix and leaves nothing behind.
	entries, err := os.ReadDir(root)
	must(t, err)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), win32StagingPrefix) {
			t.Fatalf("staging residue %q", entry.Name())
		}
	}
}

func TestWin32DurableDirectorySurfacesPublicationFailure(t *testing.T) {
	root := t.TempDir()
	denied := newWin32PathError(win32MoveFileExSyscall, win32ErrorAccessDenied, "staging", filepath.Join(root, "denied"))
	err := ensureViaNamespace(t, filepath.Join(root, "denied"), posixNamespace(nil, denied))
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("publication failure: %v", err)
	}
	// The staging sibling is cleaned up on failure.
	entries, readErr := os.ReadDir(root)
	must(t, readErr)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), win32StagingPrefix) {
			t.Fatalf("staging residue %q", entry.Name())
		}
	}
}

func TestWin32DurableDirectoryRejectsNonDirectoryComponent(t *testing.T) {
	root := t.TempDir()
	blocked := filepath.Join(root, "blocked")
	must(t, os.WriteFile(blocked, []byte("x"), 0o600))
	err := ensureViaNamespace(t, filepath.Join(blocked, "child"), posixNamespace(nil, nil))
	var notDir interface{ Code() string }
	if !errors.As(err, &notDir) || notDir.Code() != "ENOTDIR" {
		t.Fatalf("non-directory component: %v", err)
	}
}

func TestWin32DurableDirectoryKeepsDriveRootProbeNative(t *testing.T) {
	// DSH probes a bare drive root without the extended-length namespace and
	// namespaces descendants; the Go split keeps the root as its own probe.
	root := `/`
	segments := splitDurablePath(`/a/b`, root)
	if strings.Join(segments, "|") != "a|b" {
		t.Fatalf("segments %v", segments)
	}
	if got := splitDurablePath(`C:\work\a`, `C:\`); strings.Join(got, "|") != "work|a" {
		t.Fatalf("drive segments %v", got)
	}
}
