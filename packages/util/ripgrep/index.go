// Port of DSH packages/util/ripgrep/src/index.ts.
//
// Packaged ripgrep resolution and subprocess execution, independent of tool or
// Remote consumers, over the @deepseek-ai/dsh-subprocess seam.

package ripgrep

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// Resolution seams (DSH mocks process.execPath/platform and node:fs).
var (
	goos       = runtime.GOOS
	executable = os.Executable
	fileExists = func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && !info.IsDir()
	}
	lookPath = exec.LookPath
)

// ErrRipgrepNotFound reports that no ripgrep executable could be resolved.
var ErrRipgrepNotFound = errors.New("ripgrep: no packaged rg sidecar beside the executable and no rg on PATH")

var (
	rgPathOnce  sync.Once
	rgPath      string
	rgPathError error
)

// sidecarPath is the `-rg` sidecar beside the executable:
// `<exe>-rg` on POSIX, `<dir>/<name>-rg.exe` on Windows.
func sidecarPath(execPath string) string {
	if goos == "windows" {
		dir, base := filepath.Dir(execPath), filepath.Base(execPath)
		name := strings.TrimSuffix(base, filepath.Ext(base))
		return filepath.Join(dir, name+"-rg.exe")
	}
	return execPath + "-rg"
}

func resolve() (string, error) {
	if execPath, err := executable(); err == nil {
		if sidecar := sidecarPath(execPath); fileExists(sidecar) {
			return sidecar, nil
		}
	}
	// DEVIATION (PARITY.md): DSH falls back to the @vscode/ripgrep binary it
	// ships in node_modules and never uses a system executable. A Go build has
	// no node_modules, so the fallback is `rg` on PATH.
	if path, err := lookPath("rg"); err == nil {
		if abs, absErr := filepath.Abs(path); absErr == nil {
			return abs, nil
		}
		return path, nil
	}
	return "", ErrRipgrepNotFound
}

// ResolveRgPath resolves the ripgrep executable lazily, once per process (a
// failure is remembered too, like DSH's cached promise). A single-file runtime
// uses an existing `-rg` sidecar beside the executable; otherwise `rg` on
// PATH. Resolution failures fail this call, not package loading.
func ResolveRgPath() (string, error) {
	rgPathOnce.Do(func() { rgPath, rgPathError = resolve() })
	return rgPath, rgPathError
}

// RipgrepArgv is `[rg, "--no-config", ...args]`: the resolved executable and
// `--no-config`, so ambient configuration cannot enable a preprocessor.
func RipgrepArgv(args []string) ([]string, error) {
	executable, err := ResolveRgPath()
	if err != nil {
		return nil, err
	}
	return append([]string{executable, "--no-config"}, args...), nil
}

// Spawner is DSH's `Pick<SubprocessRuntime, 'spawn'>`.
type Spawner interface {
	Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error)
}

// SpawnRipgrep starts ripgrep with explicit subprocess settings. spec's argv
// contains only rg arguments, without an executable; this prepends the
// resolved rg executable and `--no-config`. The caller owns exit
// classification and process cleanup. Resolution and synchronous spawn
// failures are returned unchanged.
func SpawnRipgrep(runtime Spawner, spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	argv, err := RipgrepArgv(spec.Argv)
	if err != nil {
		return nil, err
	}
	spec.Argv = argv
	return runtime.Spawn(spec)
}

// RipgrepLinesResult is the exit facts and whether the line consumer
// requested early termination.
type RipgrepLinesResult struct {
	Outcome subprocess.Outcome
	Stopped bool
}

// ErrStdoutNotPiped is DSH's `ripgrep requires piped stdout`.
var ErrStdoutNotPiped = errors.New("ripgrep requires piped stdout")

// ReadRipgrepLines reads UTF-8 stdout records without retaining the complete
// output. separator is '\n' for text output, or 0 for file paths that may
// contain newlines. onLine is the synchronous record consumer: false requests
// early termination (the process is terminated and remaining records are
// suppressed); an error fails the read after terminating. Records are decoded
// as UTF-8, so bytes of a name that is not valid UTF-8 arrive replaced with
// U+FFFD. Completion, callback failure and stream failure all await process
// quiescence; provider failures are returned. Exit codes and cancellation
// remain consumer-owned.
func ReadRipgrepLines(handle subprocess.Handle, separator byte, onLine func(line string) (bool, error)) (RipgrepLinesResult, error) {
	stdout := handle.Stdout()
	if stdout == nil {
		handle.Terminate()
		_, _ = handle.Done()
		_, _ = handle.WaitForExit(context.Background())
		return RipgrepLinesResult{}, ErrStdoutNotPiped
	}

	var stopped bool
	readDone := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(stdout)
		for {
			record, err := reader.ReadBytes(separator)
			terminated := err == nil
			if terminated {
				record = record[:len(record)-1]
			}
			if !stopped && (terminated || len(record) > 0) {
				keep, callbackErr := onLine(strings.ToValidUTF8(string(record), "�"))
				if callbackErr != nil {
					readDone <- callbackErr
					return
				}
				if !keep {
					stopped = true
					handle.Terminate()
				}
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					err = nil
				}
				readDone <- err
				return
			}
		}
	}()
	type outcomeResult struct {
		outcome subprocess.Outcome
		err     error
	}
	outcomeDone := make(chan outcomeResult, 1)
	go func() {
		outcome, err := handle.Done()
		outcomeDone <- outcomeResult{outcome, err}
	}()

	// Promise.all: the first failure wins; otherwise wait for both.
	var (
		failure            error
		outcome            subprocess.Outcome
		gotRead, gotResult bool
	)
	for !(gotRead && gotResult) && failure == nil {
		select {
		case err := <-readDone:
			gotRead = true
			failure = err
		case r := <-outcomeDone:
			gotResult = true
			outcome, failure = r.outcome, r.err
		}
	}
	if failure != nil {
		handle.Terminate()
		_ = stdout.Close()
	}
	if !gotRead {
		<-readDone
	}
	if !gotResult {
		<-outcomeDone
	}
	if _, err := handle.WaitForExit(context.Background()); err != nil && failure == nil {
		failure = err
	}
	if failure != nil {
		return RipgrepLinesResult{}, failure
	}
	return RipgrepLinesResult{Outcome: outcome, Stopped: stopped}, nil
}
