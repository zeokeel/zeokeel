// Port of DSH packages/experimental/cua-windows/src/windows-host.ts: Windows
// desktop execution from native Windows or a WSL process.

package cuawindows

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	atomicwrite "github.com/zeokeel/zeokeel/packages/util/atomic-write"
	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

// WindowsHost is the DSH execution environment, independently of the
// Windows desktop it controls.
type WindowsHost string

// Host kinds.
const (
	HostWindows WindowsHost = "windows"
	HostWSL     WindowsHost = "wsl"
)

// WindowsHostOf resolves the Host before compiling or launching native code;
// omitted facts use the current Host. Ordinary Linux has no Windows desktop
// provider.
func WindowsHostOf(facts nativecommand.HostEnvironmentFacts) (WindowsHost, error) {
	platform := facts.Platform
	if platform == "" {
		platform = HostPlatform()
	}
	if platform == "win32" {
		return HostWindows, nil
	}
	if nativecommand.IsWsl(facts) {
		return HostWSL, nil
	}
	return "", cua.NewNativeError("UNSUPPORTED", "Windows Computer Use requires native Windows or WSL; ordinary Linux is unsupported", nil)
}

// WSLPreparation is the managed command lifetime for WSL capability and
// path queries.
type WSLPreparation struct {
	Subprocess     Spawner
	Signal         context.Context
	TimeoutMs      float64
	GraceMs        float64
	PowerShellPath string
}

// abortedByTimeout is the reason AbortSignal.timeout reports.
var abortedByTimeout = errors.New("The operation was aborted due to timeout")

// runCommand runs one collected managed command (DSH `command`).
func runCommand(spec WSLPreparation, argv []string) (text string, err error) {
	if spec.Signal.Err() != nil {
		return "", context.Cause(spec.Signal)
	}
	signal, cancel := context.WithTimeoutCause(spec.Signal, msDuration(spec.TimeoutMs), abortedByTimeout)
	defer cancel()
	cwd, _ := os.Getwd()
	handle, err := spec.Subprocess.Spawn(subprocess.SpawnSpec{
		Argv: argv, Cwd: cwd, Signal: signal, GraceMs: spec.GraceMs,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinIgnore},
			Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 8192}),
			Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 8192}),
		},
	})
	if err != nil {
		return "", err
	}
	defer func() {
		handle.Terminate()
		exited, waitErr := handle.WaitForExit(context.Background())
		if waitErr != nil {
			err = waitErr
		} else if !exited {
			err = cua.NewNativeError("NATIVE_CLEANUP", "Windows preparation process did not exit", nil)
		}
	}()
	outcome, doneErr := handle.Done()
	if doneErr != nil {
		return "", doneErr
	}
	if signal.Err() != nil {
		return "", context.Cause(signal)
	}
	collected := handle.Collected()
	if !succeeded(outcome) {
		detail := formatExit(outcome.ExitCode)
		if collected.Stderr != nil {
			detail = collected.Stderr.ReadFromByte(0).Text
		}
		return "", cua.NewNativeError("WSL_INTEROP", "Windows interoperation failed: "+detail, nil)
	}
	if collected.Stdout == nil {
		return "", nil
	}
	return strings.TrimSpace(collected.Stdout.ReadFromByte(0).Text), nil
}

// WSLResult is the Windows architecture and a WSL-visible cache directory on
// the Windows filesystem.
type WSLResult struct {
	Architecture   NativeArchitecture
	CacheDirectory string
}

// wslScript asks Windows PowerShell for the OS architecture and the user
// cache directory.
const wslScript = "[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false); @{ architecture = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant(); cache = [IO.Path]::Combine([Environment]::GetFolderPath('LocalApplicationData'), 'DeepSeekHarness', 'cua') } | ConvertTo-Json -Compress"

// PrepareWSL verifies that WSL can start Windows programs and resolves the
// Windows runtime architecture.
func PrepareWSL(spec WSLPreparation) (result WSLResult, err error) {
	defer func() {
		if err != nil {
			if spec.Signal.Err() != nil {
				err = context.Cause(spec.Signal)
				return
			}
			err = cua.NewNativeError("WSL_INTEROP", "WSL cannot prepare Windows Computer Use; check Windows interoperation and windowsPowerShellPath", err)
		}
	}()
	output, err := runCommand(spec, []string{spec.PowerShellPath, "-NoProfile", "-NonInteractive", "-Command", wslScript})
	if err != nil {
		return WSLResult{}, err
	}
	var value map[string]any
	if err := json.Unmarshal([]byte(output), &value); err != nil {
		return WSLResult{}, err
	}
	// z.object({ architecture: enum, cache: win32-absolute string }).strict()
	architecture, _ := value["architecture"].(string)
	cache, cacheIsString := value["cache"].(string)
	if len(value) != 2 || (architecture != "x64" && architecture != "arm64") || !cacheIsString || !isWindowsAbsolute(cache) {
		return WSLResult{}, errors.New("Windows capability output does not match { architecture: 'x64' | 'arm64', cache: <absolute Windows path> }")
	}
	directory, err := runCommand(spec, []string{"wslpath", "-u", cache})
	if err != nil {
		return WSLResult{}, err
	}
	if !strings.HasPrefix(directory, "/") {
		return WSLResult{}, cua.NewNativeError("WSL_INTEROP", "wslpath did not return an absolute cache directory", nil)
	}
	return WSLResult{Architecture: NativeArchitecture(architecture), CacheDirectory: directory}, nil
}

// isWindowsAbsolute is Node's `path.win32.isAbsolute`.
func isWindowsAbsolute(value string) bool {
	if value == "" {
		return false
	}
	if value[0] == '\\' || value[0] == '/' {
		return true
	}
	return len(value) >= 3 && value[1] == ':' && (value[2] == '\\' || value[2] == '/') &&
		(value[0]|0x20 >= 'a' && value[0]|0x20 <= 'z')
}

// RetainWSLHelper retains the helper on the Windows filesystem so Explorer
// can launch the shared desktop service. It returns a content-addressed
// executable path without modifying the source payload.
func RetainWSLHelper(helperPath, cacheDirectory string, signal context.Context) (string, error) {
	if signal != nil && signal.Err() != nil {
		return "", context.Cause(signal)
	}
	payload, err := os.ReadFile(helperPath)
	if err != nil {
		return "", nodeFSError("open", helperPath, err)
	}
	digest := sha256.Sum256(payload)
	directory := filepath.Join(cacheDirectory, hex.EncodeToString(digest[:]))
	retained := filepath.Join(directory, "dsh-cua-windows.exe")
	if err := os.MkdirAll(directory, 0o777); err != nil {
		return "", nodeFSError("mkdir", directory, err)
	}
	existing, readErr := os.ReadFile(retained)
	if readErr != nil {
		if !errors.Is(readErr, os.ErrNotExist) {
			return "", nodeFSError("read", retained, readErr)
		}
		existing = nil
	}
	if signal != nil && signal.Err() != nil {
		return "", context.Cause(signal)
	}
	if readErr == nil && !bytes.Equal(existing, payload) {
		return "", cua.NewNativeError("NATIVE_STARTUP", "The cached Windows helper does not match its executable digest", nil)
	}
	if readErr != nil {
		if err := atomicwrite.WriteFileAtomic(retained, payload, atomicwrite.WriteFileAtomicOptions{Mode: 0o755}); err != nil {
			return "", err
		}
	}
	if signal != nil && signal.Err() != nil {
		return "", context.Cause(signal)
	}
	return retained, nil
}
