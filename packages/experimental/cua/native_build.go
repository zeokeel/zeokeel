// Port of DSH packages/experimental/cua/src/native-build.ts.
//
// Managed native compilation and platform-owned executable resolution.

package cua

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	atomicwrite "github.com/zeokeel/zeokeel/packages/util/atomic-write"
)

// NativeCompilerBuild is the compiler invocation and lock shared by
// preparations using the same scratch files.
type NativeCompilerBuild struct {
	PackageRoot string
	Subprocess  subprocess.Runtime
	Signal      context.Context
	TimeoutMs   float64
	GraceMs     float64
	Argv        []string
	// LockPath is the compiler lock target; shared across outputs that
	// write the same intermediate build files.
	LockPath string
	// ResolveExecutable locates the built executable.
	ResolveExecutable func() (string, error)
}

// SourceNativePackage recognizes a declared package directory inside a DSH
// source checkout: packageRoot is the real directory containing the
// platform package, directory its repository-relative source directory.
func SourceNativePackage(packageRoot, directory string) (bool, error) {
	root := filepath.Clean(filepath.Join(packageRoot, "../../.."))
	if filepath.Join(root, directory) != packageRoot {
		return false, nil
	}
	raw, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	var manifest any
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return false, err
	}
	object, ok := manifest.(map[string]any)
	return ok && object["name"] == "@deepseek-ai/dsh-root", nil
}

// BuildNativeExecutable runs the compiler under its build lock, then
// resolves the platform-owned executable after managed process cleanup.
func BuildNativeExecutable(spec NativeCompilerBuild) (string, error) {
	parent := spec.Signal
	if parent == nil {
		parent = context.Background()
	}
	if err := throwIfAborted(parent); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(spec.LockPath), 0o777); err != nil {
		return "", err
	}
	timeout := time.Duration(spec.TimeoutMs * float64(time.Millisecond))
	signal, cancel := context.WithTimeoutCause(parent, timeout, errors.New("The operation was aborted due to timeout"))
	defer cancel()
	result, err := atomicwrite.WithFileLock(signal, spec.LockPath, func() (string, error) {
		if err := compileNative(spec, signal); err != nil {
			return "", err
		}
		return spec.ResolveExecutable()
	}, atomicwrite.FileLockOptions{Wait: &timeout})
	if err != nil && signal.Err() != nil && isAbort(err) {
		return "", abortReason(signal)
	}
	return result, err
}

func compileNative(spec NativeCompilerBuild, signal context.Context) (err error) {
	handle, err := spec.Subprocess.Spawn(subprocess.SpawnSpec{
		Argv: spec.Argv, Cwd: spec.PackageRoot, Signal: signal, GraceMs: spec.GraceMs,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinIgnore},
			Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 65_536}),
			Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 65_536}),
		},
	})
	if err != nil {
		return err
	}
	outcome, doneErr := handle.Done()
	handle.Terminate()
	exited, waitErr := handle.WaitForExit(context.Background())
	if waitErr == nil && !exited {
		waitErr = errors.New("Computer use preparation did not release its managed process range")
	}
	if waitErr != nil {
		return waitErr
	}
	if doneErr != nil {
		return doneErr
	}
	if err := throwIfAborted(signal); err != nil {
		return err
	}
	if outcome.ExitCode == nil || *outcome.ExitCode != 0 || outcome.Signal != "" {
		diagnostics := ""
		collected := handle.Collected()
		if collected.Stdout != nil {
			diagnostics += collected.Stdout.ReadFromByte(0).Text
		}
		if collected.Stderr != nil {
			diagnostics += collected.Stderr.ReadFromByte(0).Text
		}
		code, sig := "null", "null"
		if outcome.ExitCode != nil {
			code = fmt.Sprint(*outcome.ExitCode)
		}
		if outcome.Signal != "" {
			sig = outcome.Signal
		}
		return fmt.Errorf("Computer Use native preparation failed (%s, %s): %s", code, sig, diagnostics)
	}
	return nil
}
