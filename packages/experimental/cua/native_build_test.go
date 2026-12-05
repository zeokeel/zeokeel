// Port of DSH packages/experimental/cua/tests/native-build.spec.ts, plus
// SourceNativePackage checks.

package cua

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

type fakeCompiler struct {
	exitCode   int
	exited     bool
	terminated atomic.Int32
	waited     atomic.Int32
}

func (f *fakeCompiler) Stdin() io.WriteCloser                  { return nil }
func (f *fakeCompiler) Stdout() io.ReadCloser                  { return nil }
func (f *fakeCompiler) Stderr() io.ReadCloser                  { return nil }
func (f *fakeCompiler) Control() io.ReadWriteCloser            { return nil }
func (f *fakeCompiler) Collected() subprocess.CollectedOutputs { return subprocess.CollectedOutputs{} }
func (f *fakeCompiler) Done() (subprocess.Outcome, error) {
	code := f.exitCode
	return subprocess.Outcome{ExitCode: &code}, nil
}
func (f *fakeCompiler) Settled() <-chan struct{} { ch := make(chan struct{}); close(ch); return ch }
func (f *fakeCompiler) Terminate()               { f.terminated.Add(1) }
func (f *fakeCompiler) WaitForExit(context.Context) (bool, error) {
	f.waited.Add(1)
	return f.exited, nil
}

type fakeSpawner struct {
	subprocess.Runtime
	handle *fakeCompiler
}

func (s fakeSpawner) Spawn(subprocess.SpawnSpec) (subprocess.Handle, error) { return s.handle, nil }

func buildFixture(t *testing.T, exitCode int, exited bool) (NativeCompilerBuild, *fakeCompiler, string, *atomic.Int32) {
	root := t.TempDir()
	handle := &fakeCompiler{exitCode: exitCode, exited: exited}
	executable := filepath.Join(root, "bin", "helper.exe")
	var resolved atomic.Int32
	spec := NativeCompilerBuild{
		PackageRoot: root, Subprocess: fakeSpawner{handle: handle}, Signal: context.Background(),
		TimeoutMs: 60_000, GraceMs: 100, Argv: []string{"fixture-compiler"},
		LockPath: filepath.Join(root, "locks", "compiler"),
		ResolveExecutable: func() (string, error) {
			if handle.waited.Load() != 1 {
				t.Error("executable resolved before process cleanup")
			}
			resolved.Add(1)
			return executable, nil
		},
	}
	return spec, handle, executable, &resolved
}

func TestNativeBuildReturnsExecutableAfterCompilerExits(t *testing.T) {
	spec, handle, executable, resolved := buildFixture(t, 0, true)
	got, err := BuildNativeExecutable(spec)
	if err != nil || got != executable {
		t.Fatalf("%q %v", got, err)
	}
	if handle.terminated.Load() != 1 || resolved.Load() != 1 {
		t.Fatal("terminate or resolve not called once")
	}
}

func TestNativeBuildDoesNotResolveAfterFailure(t *testing.T) {
	for _, c := range []struct {
		exitCode int
		exited   bool
	}{{1, true}, {0, false}} {
		spec, handle, _, resolved := buildFixture(t, c.exitCode, c.exited)
		if _, err := BuildNativeExecutable(spec); err == nil {
			t.Fatalf("%v: expected failure", c)
		}
		if handle.terminated.Load() != 1 || handle.waited.Load() != 1 || resolved.Load() != 0 {
			t.Fatalf("%v: terminate %d wait %d resolve %d", c, handle.terminated.Load(), handle.waited.Load(), resolved.Load())
		}
	}
}

func TestNativeBuildFailureMessage(t *testing.T) {
	spec, _, _, _ := buildFixture(t, 2, true)
	_, err := BuildNativeExecutable(spec)
	if err == nil || err.Error() != "Computer Use native preparation failed (2, null): " {
		t.Fatalf("%v", err)
	}
}

func TestSourceNativePackage(t *testing.T) {
	root := t.TempDir()
	pkg := filepath.Join(root, "packages", "experimental", "cua-macos")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	if ok, err := SourceNativePackage(pkg, "packages/experimental/cua-macos"); ok || err != nil {
		t.Fatalf("no manifest: %v %v", ok, err)
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"@deepseek-ai/dsh-root"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if ok, err := SourceNativePackage(pkg, "packages/experimental/cua-macos"); !ok || err != nil {
		t.Fatalf("checkout: %v %v", ok, err)
	}
	if ok, _ := SourceNativePackage(pkg, "packages/experimental/cua-windows"); ok {
		t.Fatal("wrong directory accepted")
	}
}
