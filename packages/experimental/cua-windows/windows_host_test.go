// Port of DSH packages/experimental/cua-windows/tests/windows-host.spec.ts:
// WSL classification is independent of Windows interoperation and
// executable preparation.

package cuawindows

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

func TestDistinguishesWindowsNodeWSLLinuxNodeAndOrdinaryLinux(t *testing.T) {
	if host, err := WindowsHostOf(nativecommand.HostEnvironmentFacts{Platform: "win32",
		Env: map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}}); err != nil || host != HostWindows {
		t.Fatalf("win32 = %v, %v", host, err)
	}
	if host, err := WindowsHostOf(nativecommand.HostEnvironmentFacts{Platform: "linux", Env: map[string]string{},
		OSRelease: "6.6.87-microsoft-standard-WSL2"}); err != nil || host != HostWSL {
		t.Fatalf("wsl = %v, %v", host, err)
	}
	_, err := WindowsHostOf(nativecommand.HostEnvironmentFacts{Platform: "linux", Env: map[string]string{}, OSRelease: "6.8.0-generic"})
	native, ok := cua.AsNativeError(err)
	if !ok || native.Code != "UNSUPPORTED" || !strings.Contains(err.Error(), "ordinary Linux") {
		t.Fatalf("linux = %v", err)
	}
	if err.Error() != "UNSUPPORTED: Windows Computer Use requires native Windows or WSL; ordinary Linux is unsupported" {
		t.Fatalf("text = %q", err.Error())
	}
}

// wslFixture is DSH's `fixture(output, exitCode, translated)`.
type wslFixture struct {
	spec      WSLPreparation
	mu        sync.Mutex
	argvs     [][]string
	handles   []*fakeHandle
	available bool
	joined    []bool
}

const wslCapabilities = `{"architecture":"arm64","cache":"C:\\Users\\test user\\AppData\\Local\\DeepSeekHarness\\cua"}`

func newWSLFixture(output string, exitCode int, translated string) *wslFixture {
	f := &wslFixture{available: true}
	f.spec = WSLPreparation{Subprocess: spawnFunc(func(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.argvs = append(f.argvs, spec.Argv)
		text := output
		if spec.Argv[0] == "wslpath" {
			text = translated
		}
		handle := newFakeHandle()
		if f.available {
			handle.collected = subprocess.CollectedOutputs{Stdout: collectedText(text)}
		}
		if len(f.joined) > 0 {
			joined := f.joined[0]
			f.joined = f.joined[1:]
			handle.waitForExit = func() (bool, error) { return joined, nil }
		}
		handle.resolve(exit(exitCode), "")
		f.handles = append(f.handles, handle)
		return handle, nil
	}), Signal: context.Background(), TimeoutMs: 10000, GraceMs: 1000, PowerShellPath: "powershell.exe"}
	return f
}

func (f *wslFixture) waits() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	total := 0
	for _, handle := range f.handles {
		total += int(handle.waits.Load())
	}
	return total
}

func TestUsesTheWindowsArchitectureAndTranslatesTheCacheWithoutShellInterpolation(t *testing.T) {
	f := newWSLFixture(wslCapabilities, 0, "/mnt/c/Users/test user/AppData/Local/DeepSeekHarness/cua\n")
	result, err := PrepareWSL(f.spec)
	if err != nil {
		t.Fatal(err)
	}
	if result != (WSLResult{Architecture: ArchArm64, CacheDirectory: "/mnt/c/Users/test user/AppData/Local/DeepSeekHarness/cua"}) {
		t.Fatalf("result = %#v", result)
	}
	if want := []string{"wslpath", "-u", `C:\Users\test user\AppData\Local\DeepSeekHarness\cua`}; !reflect.DeepEqual(f.argvs[1], want) {
		t.Fatalf("wslpath argv = %q", f.argvs[1])
	}
	if want := []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", wslScript}; !reflect.DeepEqual(f.argvs[0], want) {
		t.Fatalf("powershell argv = %q", f.argvs[0])
	}
	if f.waits() != 2 {
		t.Fatalf("waitForExit calls = %d", f.waits())
	}
}

func TestRejectsInvalidWindowsCapabilityOutputBeforeUsingItAsAPath(t *testing.T) {
	for _, output := range []string{"not json", `{"architecture":"ia32","cache":"C:\\cache"}`, `{"architecture":"x64","cache":"relative"}`} {
		t.Run(output, func(t *testing.T) {
			f := newWSLFixture(output, 0, "/mnt/c/cache")
			_, err := PrepareWSL(f.spec)
			if err == nil || !strings.Contains(err.Error(), "WSL cannot prepare") {
				t.Fatalf("err = %v", err)
			}
			if len(f.argvs) != 1 || f.waits() != 1 {
				t.Fatalf("spawned %d, waited %d", len(f.argvs), f.waits())
			}
		})
	}
}

func TestReportsUnavailableInteroperationAndDoesNotLaunchPathConversion(t *testing.T) {
	f := newWSLFixture("", 1, "/mnt/c/cache")
	_, err := PrepareWSL(f.spec)
	if err == nil || !strings.Contains(err.Error(), "WSL cannot prepare") {
		t.Fatalf("err = %v", err)
	}
	native, _ := cua.AsNativeError(err)
	if native == nil || native.Code != "WSL_INTEROP" {
		t.Fatalf("code = %#v", err)
	}
	if len(f.argvs) != 1 {
		t.Fatalf("spawned %d", len(f.argvs))
	}
}

func TestRejectsCanceledPreparationBeforeStartingAWindowsCommand(t *testing.T) {
	f := newWSLFixture(wslCapabilities, 0, "/mnt/c/cache")
	signal, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("provider unloaded"))
	f.spec.Signal = signal
	_, err := PrepareWSL(f.spec)
	if err == nil || err.Error() != "provider unloaded" {
		t.Fatalf("err = %v", err)
	}
	if len(f.argvs) != 0 {
		t.Fatalf("spawned %d", len(f.argvs))
	}
}

func TestRetainsExactHelperBytesOnceAndRejectsAChangedCachedExecutable(t *testing.T) {
	directory := t.TempDir()
	helper := filepath.Join(directory, "source.exe")
	payload := []byte("signed payload bytes")
	if err := os.WriteFile(helper, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	signal := context.Background()
	result, err := RetainWSLHelper(helper, filepath.Join(directory, "cache"), signal)
	if err != nil {
		t.Fatal(err)
	}
	if contents, err := os.ReadFile(result); err != nil || string(contents) != string(payload) {
		t.Fatalf("retained = %q, %v", contents, err)
	}
	if again, err := RetainWSLHelper(helper, filepath.Join(directory, "cache"), signal); err != nil || again != result {
		t.Fatalf("second = %q, %v", again, err)
	}
	if err := os.WriteFile(result, []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RetainWSLHelper(helper, filepath.Join(directory, "cache"), signal); err == nil || !strings.Contains(err.Error(), "digest") {
		t.Fatalf("err = %v", err)
	}
}

func TestDefaultsPlatformClassificationToTheRunningNodeProcess(t *testing.T) {
	host, err := WindowsHostOf(nativecommand.HostEnvironmentFacts{Env: map[string]string{}, OSRelease: "generic"})
	if runtime.GOOS == "windows" {
		if err != nil || host != HostWindows {
			t.Fatalf("windows = %v, %v", host, err)
		}
	} else if err == nil || !strings.Contains(err.Error(), "ordinary Linux") {
		t.Fatalf("err = %v", err)
	}
}

func TestRejectsARelativeWSLCacheDirectoryBeforeRetainingAHelper(t *testing.T) {
	f := newWSLFixture(wslCapabilities, 0, "relative")
	_, err := PrepareWSL(f.spec)
	cause := errors.Unwrap(errors.Unwrap(err))
	if cause == nil || cause.Error() != "WSL_INTEROP: wslpath did not return an absolute cache directory" {
		t.Fatalf("err = %v, cause = %v", err, cause)
	}
}

func TestReportsMissingCommandOutputAndProcessCleanupFailures(t *testing.T) {
	f := newWSLFixture(wslCapabilities, 0, "/mnt/c/cache")
	f.available = false
	_, err := PrepareWSL(f.spec)
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		t.Fatalf("missing output = %#v", err)
	}
	f.available = true
	f.joined = []bool{false}
	_, err = PrepareWSL(f.spec)
	var cleanup *cua.NativeError
	if !errors.As(errors.Unwrap(errors.Unwrap(err)), &cleanup) || cleanup.Code != "NATIVE_CLEANUP" {
		t.Fatalf("cleanup = %v", err)
	}
}

func TestPropagatesAReadFailureForAnExistingCacheEntry(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "source.exe")
	if err := os.WriteFile(source, []byte("helper"), 0o644); err != nil {
		t.Fatal(err)
	}
	signal := context.Background()
	retained, err := RetainWSLHelper(source, directory, signal)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(retained); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(retained, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = RetainWSLHelper(source, directory, signal)
	if NodeErrorCode(err) != "EISDIR" || !errors.Is(err, syscall.EISDIR) {
		t.Fatalf("err = %v (%s)", err, NodeErrorCode(err))
	}
	if err.Error() != "EISDIR: illegal operation on a directory, read '"+retained+"'" {
		t.Fatalf("text = %q", err.Error())
	}
}
