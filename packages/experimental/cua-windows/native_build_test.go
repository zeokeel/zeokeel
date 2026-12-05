// Port of DSH packages/experimental/cua-windows/tests/native-build.spec.ts:
// source preparation publishes for the selected Windows architecture;
// installed helpers never compile.

package cuawindows

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

type buildFixture struct {
	executable string
	handle     *fakeHandle
	spec       NativeBuildSpec
	mu         sync.Mutex
	spawns     []subprocess.SpawnSpec
}

func (f *buildFixture) spawned() []subprocess.SpawnSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]subprocess.SpawnSpec(nil), f.spawns...)
}

func newBuildFixture(t *testing.T, source bool, architecture NativeArchitecture, asar bool, exitCode int) *buildFixture {
	t.Helper()
	root := t.TempDir()
	packageRoot := filepath.Join(root, "packages", "experimental", "cua-windows")
	if !source {
		parts := []string{root}
		if asar {
			parts = append(parts, "app.asar")
		}
		packageRoot = filepath.Join(append(parts, "node_modules", "@deepseek-ai", "dsh-cua-windows")...)
	}
	executable := NativeExecutablePath(packageRoot, architecture)
	local := filepath.Join(packageRoot, "native", "bin", "local", "dsh-cua-windows.exe")
	other := ArchArm64
	if architecture == ArchArm64 {
		other = ArchX64
	}
	for _, path := range []string{executable, local, NativeExecutablePath(packageRoot, other)} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("helper"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if source {
		if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"@deepseek-ai/dsh-root"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := &buildFixture{executable: executable, handle: newFakeHandle()}
	f.handle.resolve(exit(exitCode), "")
	f.spec = NativeBuildSpec{PackageRoot: packageRoot, Architecture: architecture,
		Subprocess: fakeRuntime{spawn: func(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
			f.mu.Lock()
			f.spawns = append(f.spawns, spec)
			f.mu.Unlock()
			return f.handle, nil
		}}, TimeoutMs: 60000, GraceMs: 100, Signal: context.Background()}
	return f
}

func TestAcceptsTheWindowsRuntime(t *testing.T) {
	for _, architecture := range []string{"x64", "arm64"} {
		if got, err := NativeHostArchitecture("win32", architecture); err != nil || string(got) != architecture {
			t.Fatalf("%s = %v, %v", architecture, got, err)
		}
	}
}

func TestRejectsUnsupportedRuntimes(t *testing.T) {
	for _, pair := range [][2]string{{"darwin", "arm64"}, {"linux", "x64"}, {"win32", "ia32"}} {
		if _, err := NativeHostArchitecture(pair[0], pair[1]); err == nil || !strings.Contains(err.Error(), "requires Windows") {
			t.Fatalf("%v = %v", pair, err)
		}
	}
}

func TestPublishesSourceOutputEvenWhenThatOutputExists(t *testing.T) {
	for _, architecture := range []NativeArchitecture{ArchX64, ArchArm64} {
		t.Run(string(architecture), func(t *testing.T) {
			f := newBuildFixture(t, true, architecture, false, 0)
			got, err := PrepareNativeExecutable(f.spec)
			if err != nil || got != f.executable {
				t.Fatalf("prepare = %q, %v", got, err)
			}
			nativeRoot := filepath.Join(f.spec.PackageRoot, "native")
			spawns := f.spawned()
			if len(spawns) != 1 {
				t.Fatalf("spawns = %d", len(spawns))
			}
			want := []string{"dotnet", "publish", filepath.Join(nativeRoot, "entry", "CuaWindows.csproj"),
				"--configuration", "Release", "--runtime", "win-" + string(architecture), "--self-contained", "true",
				"--output", filepath.Join(nativeRoot, "bin", "win-"+string(architecture)), "-p:EnableWindowsTargeting=true"}
			if !reflect.DeepEqual(spawns[0].Argv, want) || spawns[0].Cwd != f.spec.PackageRoot || spawns[0].GraceMs != f.spec.GraceMs {
				t.Fatalf("spawn = %#v", spawns[0])
			}
			if f.handle.terminated.Load() != 1 || f.handle.waits.Load() != 1 {
				t.Fatalf("terminate %d, wait %d", f.handle.terminated.Load(), f.handle.waits.Load())
			}
		})
	}
}

func TestRejectsMissingPublishedOutputWithoutFallingBackToLocalOrAnotherArchitecture(t *testing.T) {
	f := newBuildFixture(t, true, ArchX64, false, 0)
	if err := os.Remove(f.executable); err != nil {
		t.Fatal(err)
	}
	_, err := PrepareNativeExecutable(f.spec)
	if NodeErrorCode(err) != "ENOENT" {
		t.Fatalf("err = %v", err)
	}
	if err.Error() != "ENOENT: no such file or directory, access '"+f.executable+"'" {
		t.Fatalf("text = %q", err.Error())
	}
	if len(f.spawned()) != 1 {
		t.Fatalf("spawns = %d", len(f.spawned()))
	}
}

func TestRejectsBuildFailureEvenWhenPreviousOutputExists(t *testing.T) {
	f := newBuildFixture(t, true, ArchX64, false, 1)
	if _, err := PrepareNativeExecutable(f.spec); err == nil || !strings.Contains(err.Error(), "native preparation failed") {
		t.Fatalf("err = %v", err)
	}
	if f.handle.waits.Load() != 1 {
		t.Fatalf("waits = %d", f.handle.waits.Load())
	}
}

func TestUsesThePlaceholderInstalledPackagePath(t *testing.T) {
	for _, architecture := range []NativeArchitecture{ArchX64, ArchArm64} {
		t.Run(string(architecture), func(t *testing.T) {
			f := newBuildFixture(t, false, architecture, false, 0)
			if got, err := PrepareNativeExecutable(f.spec); err != nil || got != f.executable {
				t.Fatalf("prepare = %q, %v", got, err)
			}
			if err := os.Remove(f.executable); err != nil {
				t.Fatal(err)
			}
			if _, err := PrepareNativeExecutable(f.spec); NodeErrorCode(err) != "ENOENT" {
				t.Fatalf("missing = %v", err)
			}
			if len(f.spawned()) != 0 {
				t.Fatalf("spawns = %d", len(f.spawned()))
			}
		})
	}
}

func TestUsesTheUnpackedElectronPayloadForThePlaceholderInstalledLayout(t *testing.T) {
	f := newBuildFixture(t, false, ArchX64, true, 0)
	if got, err := PrepareNativeExecutable(f.spec); err != nil || got != f.executable {
		t.Fatalf("prepare = %q, %v", got, err)
	}
	if len(f.spawned()) != 0 || !strings.Contains(f.executable, "app.asar.unpacked") {
		t.Fatalf("executable = %q", f.executable)
	}
	// Only the first app.asar segment is replaced, and only as a whole segment.
	if got := unpacked("/a/app.asar/b/app.asar/c"); got != "/a/app.asar.unpacked/b/app.asar/c" {
		t.Fatalf("unpacked = %q", got)
	}
	if got := unpacked("/a/app.asarx/b"); got != "/a/app.asarx/b" {
		t.Fatalf("unpacked = %q", got)
	}
}

func TestRejectsCanceledHelperPreparationBeforeCompilation(t *testing.T) {
	f := newBuildFixture(t, true, ArchX64, false, 0)
	signal, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("provider unloaded"))
	f.spec.Signal = signal
	if _, err := PrepareNativeExecutable(f.spec); err == nil || err.Error() != "provider unloaded" {
		t.Fatalf("err = %v", err)
	}
	if len(f.spawned()) != 0 {
		t.Fatalf("spawns = %d", len(f.spawned()))
	}
}
