// Port of DSH packages/skill/tool-workspace-dependencies/tests/
// {tool-workspace-dependencies,primary-runtime-copy}.spec.ts. DSH's
// `vi.mock('node:fs/promises')` substitutions are the package's osfs seams.

package toolworkspacedependencies

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// mockFS restores osfs after the test (DSH afterEach vi.resetAllMocks).
func mockFS(t *testing.T) *fsOps {
	t.Helper()
	saved := osfs
	t.Cleanup(func() { osfs = saved })
	return &osfs
}

func pathError(op, path string, errno syscall.Errno) error {
	return &fs.PathError{Op: op, Path: path, Err: errno}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func expectMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s: %v", path, err)
	}
}

func writeManifest(t *testing.T, source string, manifest any) {
	t.Helper()
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(source, "runtime.json"), string(data))
}

// merge returns manifest with the given top-level fields replaced (nil
// deletes the field), as a JS spread over a JSON object.
func merge(t *testing.T, manifest any, fields map[string]any) map[string]any {
	t.Helper()
	data, _ := json.Marshal(manifest)
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	for key, value := range fields {
		if value == nil {
			delete(out, key)
		} else {
			out[key] = value
		}
	}
	return out
}

type runtimeFixture struct {
	source    string
	root      string
	manifest  PrimaryRuntimeManifest
	directory string
}

func fixture(t *testing.T) runtimeFixture {
	t.Helper()
	directory := t.TempDir()
	source := filepath.Join(directory, "resources")
	root := filepath.Join(directory, "home", "dsh-runtimes", "dsh-primary-runtime")
	manifest := PrimaryRuntimeManifest{
		DesktopVersion: "1.0.0", Platform: processPlatform(), Arch: processArch(),
		Python: "3.12.14", Node: "24.21.0", Pnpm: "11.7.0",
		PythonPackages: Distributions{{"python-docx", "1.2.0"}, {"python-pptx", "1.0.2"}, {"openpyxl", "3.1.5"}},
	}
	paths := WorkspaceDependencyPaths(source, manifest)
	for _, path := range []string{paths.Python, paths.Node, paths.Pnpm} {
		writeFile(t, path, "interpreter")
	}
	for _, path := range []string{paths.PythonPackages, paths.NodePackages} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeManifest(t, source, manifest)
	return runtimeFixture{source: source, root: root, manifest: manifest, directory: directory}
}

func expectCode(t *testing.T, err error, code string) *WorkspaceDependencyError {
	t.Helper()
	var typed *WorkspaceDependencyError
	if !errors.As(err, &typed) || typed.Code != code || typed.Name != "WorkspaceDependencyError" {
		t.Fatalf("expected %s, got %v", code, err)
	}
	return typed
}

func expectErrorContains(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Fatalf("expected %q, got %v", text, err)
	}
}

func mustInstall(t *testing.T, source, root string) WorkspaceDependencies {
	t.Helper()
	paths, err := InstallPrimaryRuntime(source, root)
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

func mustRead(t *testing.T, root string) PrimaryRuntimeManifest {
	t.Helper()
	manifest, err := ReadPrimaryRuntime(root)
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func environment() []string {
	env := os.Environ()
	slices.Sort(env)
	return env
}

// ---- primary-runtime-copy.spec.ts ----

type copyFixture struct {
	source, destination, bin, executable string
	manifest                             PrimaryRuntimeManifest
}

func newCopyFixture(t *testing.T, platform string) copyFixture {
	t.Helper()
	root := t.TempDir()
	source := filepath.Join(root, "source")
	bin := filepath.Join(source, "dependencies", "python")
	executable := "python.exe"
	if platform != "win32" {
		bin = filepath.Join(bin, "bin")
		executable = "python3.12"
	}
	writeFile(t, filepath.Join(bin, executable), "interpreter bytes")
	return copyFixture{source: source, destination: filepath.Join(root, "destination"), bin: bin, executable: executable,
		manifest: PrimaryRuntimeManifest{DesktopVersion: "1", Platform: platform, Arch: "x64", Python: "3.12.14", PythonPackages: Distributions{}}}
}

type symlinkCall struct{ target, path string }

// aliases models `python`/`python3` links to target without OS symlink
// privileges; symlink calls are recorded and written with exclusive create.
func aliases(t *testing.T, ops *fsOps, bin, target string) *[]symlinkCall {
	t.Helper()
	paths := []string{filepath.Join(bin, "python"), filepath.Join(bin, "python3")}
	for _, path := range paths {
		writeFile(t, path, "uncopied alias placeholder")
	}
	actualLstat, actualReadlink := ops.lstat, ops.readlink
	ops.lstat = func(path string) (fs.FileInfo, error) {
		info, err := actualLstat(path)
		if err == nil && slices.Contains(paths, path) {
			return symlinkInfo{info}, nil
		}
		return info, err
	}
	ops.readlink = func(path string) (string, error) {
		if slices.Contains(paths, path) {
			return target, nil
		}
		return actualReadlink(path)
	}
	return recordSymlinks(ops)
}

func recordSymlinks(ops *fsOps) *[]symlinkCall {
	calls := &[]symlinkCall{}
	ops.symlink = func(target, path string) error {
		*calls = append(*calls, symlinkCall{target, path})
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		_, err = file.WriteString(target)
		return errors.Join(err, file.Close())
	}
	return calls
}

type symlinkInfo struct{ fs.FileInfo }

func (s symlinkInfo) Mode() fs.FileMode { return s.FileInfo.Mode()&^fs.ModeType | fs.ModeSymlink }

func TestCopiesAPayloadUsingItsDeclaredLayout(t *testing.T) {
	for _, platform := range []string{"linux", "darwin", "win32"} {
		t.Run(platform, func(t *testing.T) {
			ops := mockFS(t)
			f := newCopyFixture(t, platform)
			calls := recordSymlinks(ops)
			if platform != "win32" {
				calls = aliases(t, ops, f.bin, f.executable)
			}
			if err := CopyPrimaryRuntime(f.source, f.destination, f.manifest); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(f.source); err != nil {
				t.Fatal(err)
			}
			installedBin := filepath.Join(f.destination, "dependencies", "python")
			if platform != "win32" {
				installedBin = filepath.Join(installedBin, "bin")
			}
			if got := readFile(t, filepath.Join(installedBin, f.executable)); got != "interpreter bytes" {
				t.Fatal(got)
			}
			if platform == "win32" {
				if len(*calls) != 0 {
					t.Fatal(*calls)
				}
				return
			}
			if len(*calls) != 2 {
				t.Fatal(*calls)
			}
			for _, name := range []string{"python", "python3"} {
				if !slices.Contains(*calls, symlinkCall{"python3.12", filepath.Join(installedBin, name)}) {
					t.Fatal(*calls)
				}
				if got := readFile(t, filepath.Join(installedBin, name)); got != "python3.12" {
					t.Fatal(got)
				}
			}
		})
	}
}

func TestRejectsAnInvalidAliasBeforeCopyingThePayload(t *testing.T) {
	for _, kind := range []string{"absolute", "escaping", "chained", "dangling", "directory"} {
		t.Run(kind, func(t *testing.T) {
			ops := mockFS(t)
			f := newCopyFixture(t, "linux")
			target := f.executable
			switch kind {
			case "absolute":
				target = filepath.Join(f.bin, f.executable)
			case "escaping":
				target = "../outside"
			case "chained":
				target = "python3"
			}
			calls := aliases(t, ops, f.bin, target)
			if kind == "dangling" || kind == "directory" {
				if err := os.Remove(filepath.Join(f.bin, f.executable)); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "directory" {
				if err := os.Mkdir(filepath.Join(f.bin, f.executable), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			err := CopyPrimaryRuntime(f.source, f.destination, f.manifest)
			if kind == "dangling" {
				if !errors.Is(err, fs.ErrNotExist) {
					t.Fatal(err)
				}
			} else {
				expectErrorContains(t, err, "invalid Python alias")
			}
			expectMissing(t, f.destination)
			if len(*calls) != 0 {
				t.Fatal(*calls)
			}
		})
	}
}

func TestCopiesLegacyRegularPythonCommandsWithoutRequiringAnOptionalAlias(t *testing.T) {
	ops := mockFS(t)
	calls := recordSymlinks(ops)
	f := newCopyFixture(t, "linux")
	writeFile(t, filepath.Join(f.bin, "python3"), "legacy interpreter")
	if err := CopyPrimaryRuntime(f.source, f.destination, f.manifest); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(f.destination, "dependencies/python/bin/python3")); got != "legacy interpreter" {
		t.Fatal(got)
	}
	expectMissing(t, filepath.Join(f.destination, "dependencies/python/bin/python"))
	if len(*calls) != 0 {
		t.Fatal(*calls)
	}
}

// ---- tool-workspace-dependencies.spec.ts ----

func TestReturnsPlatformInterpreterAndPackagePaths(t *testing.T) {
	for _, platform := range []string{"win32", "darwin", "linux"} {
		manifest := PrimaryRuntimeManifest{DesktopVersion: "1", Platform: platform, Arch: "x64", Python: "3.12.14", Node: "24.21.0", Pnpm: "11.7.0", PythonPackages: Distributions{}}
		paths := WorkspaceDependencyPaths("/runtime", manifest)
		if distributions, _ := json.Marshal(paths.PythonDistributions); string(distributions) != "{}" {
			t.Fatal(string(distributions))
		}
		python := filepath.Join("/runtime", "dependencies", "python", "bin", "python3")
		packages := filepath.Join("/runtime", "dependencies", "python", "lib", "python3.12", "site-packages")
		if platform == "win32" {
			python = filepath.Join("/runtime", "dependencies", "python", "python.exe")
			packages = filepath.Join("/runtime", "dependencies", "python", "Lib", "site-packages")
		}
		if paths.Python != python || paths.PythonPackages != packages {
			t.Fatal(platform, paths)
		}
	}
}

func TestInstallsOfflineReusesTheSameReleaseAndLeavesEnvironmentAndUserPackagesUnchanged(t *testing.T) {
	f := fixture(t)
	env := environment()
	installed := mustInstall(t, f.source, f.root)
	writeFile(t, filepath.Join(installed.PythonPackages, "user-package.py"), "user content")
	if again := mustInstall(t, f.source, f.root); !reflect.DeepEqual(again, installed) {
		t.Fatal(again, installed)
	}
	if !reflect.DeepEqual(installed.PythonDistributions, f.manifest.PythonPackages) {
		t.Fatal(installed.PythonDistributions)
	}
	if got := readFile(t, filepath.Join(installed.PythonPackages, "user-package.py")); got != "user content" {
		t.Fatal(got)
	}
	if !slices.Equal(environment(), env) {
		t.Fatal("environment changed")
	}
}

func skipOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows installations use python.exe; this case needs the native POSIX alias layout")
	}
}

func TestUpgradesExpandedPythonCommandsToRelocatableAliasesAndReusesTheInstalledPayload(t *testing.T) {
	skipOnWindows(t)
	f := fixture(t)
	mustInstall(t, f.source, f.root)
	bin := filepath.Dir(WorkspaceDependencyPaths(f.source, f.manifest).Python)
	if err := os.Rename(filepath.Join(bin, "python3"), filepath.Join(bin, "python3.12")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"python", "python3"} {
		if err := os.Symlink("python3.12", filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	upgraded := f.manifest
	upgraded.PayloadDigest = strings.Repeat("a", 64)
	writeManifest(t, f.source, upgraded)
	installed := mustInstall(t, f.source, f.root)
	writeFile(t, filepath.Join(installed.PythonPackages, "user.py"), "user package")
	if again := mustInstall(t, f.source, f.root); !reflect.DeepEqual(again, installed) {
		t.Fatal(again)
	}
	if got := readFile(t, filepath.Join(installed.PythonPackages, "user.py")); got != "user package" {
		t.Fatal(got)
	}
	moved := filepath.Join(f.directory, "moved runtime with spaces")
	if err := os.Rename(f.root, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(f.source); err != nil {
		t.Fatal(err)
	}
	resolved, err := ResolvePrimaryRuntime(moved)
	if err != nil {
		t.Fatal(err)
	}
	relocatedBin := filepath.Dir(resolved.Python)
	if info, err := os.Lstat(filepath.Join(relocatedBin, "python3.12")); err != nil || !info.Mode().IsRegular() {
		t.Fatal(info, err)
	}
	for _, name := range []string{"python", "python3"} {
		if target, err := os.Readlink(filepath.Join(relocatedBin, name)); err != nil || target != "python3.12" {
			t.Fatal(target, err)
		}
		if got := readFile(t, filepath.Join(relocatedBin, name)); got != "interpreter" {
			t.Fatal(got)
		}
	}
}

func TestRejectsEscapingPythonAliasesDuringPreparation(t *testing.T) {
	skipOnWindows(t)
	for _, mode := range []string{"copy", "reuse", "in-place"} {
		t.Run(mode, func(t *testing.T) {
			f := fixture(t)
			payload := f.source
			if mode == "reuse" {
				mustInstall(t, f.source, f.root)
				payload = f.root
			}
			python := WorkspaceDependencyPaths(payload, f.manifest).Python
			if err := os.Rename(python, filepath.Join(filepath.Dir(filepath.Dir(python)), "outside-python")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../outside-python", python); err != nil {
				t.Fatal(err)
			}
			var err error
			if mode == "in-place" {
				_, err = ResolvePrimaryRuntime(f.source)
			} else {
				_, err = InstallPrimaryRuntime(f.source, f.root)
			}
			expectErrorContains(t, err, "invalid Python alias")
			expectCode(t, err, WORKSPACE_DEPENDENCY_INVALID_PAYLOAD)
		})
	}
}

func TestCopiesWindowsPayloadsWithoutCreatingInterpreterAliases(t *testing.T) {
	f := fixture(t)
	windows := f.manifest
	windows.Platform = "win32"
	writeFile(t, WorkspaceDependencyPaths(f.source, windows).Python, "Windows interpreter")
	if err := CopyPrimaryRuntime(f.source, f.root, windows); err != nil {
		t.Fatal(err)
	}
	python := WorkspaceDependencyPaths(f.root, windows).Python
	if got := readFile(t, python); got != "Windows interpreter" {
		t.Fatal(got)
	}
	if info, err := os.Lstat(python); err != nil || !info.Mode().IsRegular() {
		t.Fatal(info, err)
	}
}

func TestPropagatesAnUnreadableAliasWithoutCreatingAPartialPayload(t *testing.T) {
	ops := mockFS(t)
	f := fixture(t)
	actual := ops.lstat
	first := true
	ops.lstat = func(path string) (fs.FileInfo, error) {
		if first {
			first = false
			return nil, pathError("lstat", path, syscall.EACCES)
		}
		return actual(path)
	}
	linux := f.manifest
	linux.Platform = "linux"
	err := CopyPrimaryRuntime(f.source, f.root, linux)
	if !errors.Is(err, syscall.EACCES) {
		t.Fatal(err)
	}
	expectMissing(t, filepath.Join(f.root, "runtime.json"))
}

func TestReplacesReleaseComponentsAndRecoversAnInterruptedDirectorySwap(t *testing.T) {
	f := fixture(t)
	mustInstall(t, f.source, f.root)
	if err := os.Rename(f.root, f.root+".previous"); err != nil {
		t.Fatal(err)
	}
	writeManifest(t, f.source, merge(t, f.manifest, map[string]any{"desktopVersion": "2.0.0"}))
	mustInstall(t, f.source, f.root)
	if got := mustRead(t, f.root).DesktopVersion; got != "2.0.0" {
		t.Fatal(got)
	}
}

func TestReplacesDependenciesWhenTheLockedPayloadChangesWithoutADesktopVersionChange(t *testing.T) {
	f := fixture(t)
	first := f.manifest
	first.PayloadDigest = strings.Repeat("a", 64)
	first.PythonPackages = Distributions{{"python-docx", "1.1.2"}}
	writeManifest(t, f.source, first)
	installed := mustInstall(t, f.source, f.root)
	writeFile(t, filepath.Join(installed.PythonPackages, "old-package.py"), "old dependency")
	next := first
	next.PayloadDigest = strings.Repeat("b", 64)
	next.PythonPackages = Distributions{{"python-docx", "1.2.0"}}
	writeManifest(t, f.source, next)
	writeFile(t, filepath.Join(WorkspaceDependencyPaths(f.source, next).PythonPackages, "new-package.py"), "new dependency")
	mustInstall(t, f.source, f.root)
	if got := mustRead(t, f.root); !reflect.DeepEqual(got, next) {
		t.Fatal(got)
	}
	if got := readFile(t, filepath.Join(installed.PythonPackages, "new-package.py")); got != "new dependency" {
		t.Fatal(got)
	}
	expectMissing(t, filepath.Join(installed.PythonPackages, "old-package.py"))
}

func TestUpgradesAReleaseManifestWithoutAPayloadDigest(t *testing.T) {
	f := fixture(t)
	mustInstall(t, f.source, f.root)
	writeManifest(t, f.source, merge(t, f.manifest, map[string]any{"payloadDigest": strings.Repeat("a", 64), "pythonPackages": map[string]any{"python-docx": "1.2.0"}}))
	mustInstall(t, f.source, f.root)
	if got := mustRead(t, f.root).PayloadDigest; got != strings.Repeat("a", 64) {
		t.Fatal(got)
	}
}

func TestReplacesChangedPayloadBytesWhenOnlyTheDigestChanges(t *testing.T) {
	f := fixture(t)
	first := f.manifest
	first.PayloadDigest = strings.Repeat("a", 64)
	first.PythonPackages = Distributions{{"python-docx", "1.2.0"}}
	sourceFile := filepath.Join(WorkspaceDependencyPaths(f.source, first).PythonPackages, "library.py")
	writeManifest(t, f.source, first)
	writeFile(t, sourceFile, "first wheel bytes")
	installed := mustInstall(t, f.source, f.root)
	second := first
	second.PayloadDigest = strings.Repeat("b", 64)
	writeManifest(t, f.source, second)
	writeFile(t, sourceFile, "repacked wheel bytes")
	mustInstall(t, f.source, f.root)
	if got := readFile(t, filepath.Join(installed.PythonPackages, "library.py")); got != "repacked wheel bytes" {
		t.Fatal(got)
	}
	if got := mustRead(t, f.root).PythonPackages; !reflect.DeepEqual(got, first.PythonPackages) {
		t.Fatal(got)
	}
}

func TestKeepsTheInstalledReleaseWhenTheReplacementPayloadIsIncomplete(t *testing.T) {
	f := fixture(t)
	mustInstall(t, f.source, f.root)
	writeManifest(t, f.source, merge(t, f.manifest, map[string]any{"desktopVersion": "2.0.0"}))
	if err := os.Remove(WorkspaceDependencyPaths(f.source, f.manifest).Python); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallPrimaryRuntime(f.source, f.root); err == nil {
		t.Fatal("expected failure")
	}
	if got := mustRead(t, f.root).DesktopVersion; got != "1.0.0" {
		t.Fatal(got)
	}
}

func TestRefusesLinkedInstallationDirectoriesWithoutModifyingTheirTargets(t *testing.T) {
	skipOnWindows(t)
	f := fixture(t)
	outside := filepath.Join(f.directory, "outside")
	writeFile(t, filepath.Join(outside, "keep"), "untouched")
	if err := os.MkdirAll(filepath.Dir(f.root), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, f.root); err != nil {
		t.Fatal(err)
	}
	_, err := InstallPrimaryRuntime(f.source, f.root)
	expectErrorContains(t, err, "filesystem link")
	if got := readFile(t, filepath.Join(outside, "keep")); got != "untouched" {
		t.Fatal(got)
	}
}

func TestRejectsWrongPayloadEntryTypesDuringPreparation(t *testing.T) {
	for _, mode := range []string{"in-place", "copy", "reuse"} {
		for _, field := range []string{"python", "node", "pnpm", "pythonPackages", "nodePackages"} {
			t.Run(mode+"/"+field, func(t *testing.T) {
				f := fixture(t)
				payload := f.source
				if mode == "reuse" {
					mustInstall(t, f.source, f.root)
					payload = f.root
				}
				paths := WorkspaceDependencyPaths(payload, f.manifest)
				path := map[string]string{"python": paths.Python, "node": paths.Node, "pnpm": paths.Pnpm, "pythonPackages": paths.PythonPackages, "nodePackages": paths.NodePackages}[field]
				directory := strings.HasSuffix(field, "Packages")
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
				if directory {
					writeFile(t, path, "not a library directory")
				} else if err := os.Mkdir(path, 0o755); err != nil {
					t.Fatal(err)
				}
				var err error
				if mode == "in-place" {
					_, err = ResolvePrimaryRuntime(f.source)
				} else {
					_, err = InstallPrimaryRuntime(f.source, f.root)
				}
				kind := "file"
				if directory {
					kind = "directory"
				}
				expectErrorContains(t, err, "expected "+kind+" at")
				expectCode(t, err, WORKSPACE_DEPENDENCY_INVALID_PAYLOAD)
				if mode == "copy" {
					expectMissing(t, filepath.Join(f.root, "runtime.json"))
				}
			})
		}
	}
}

func otherArch() string {
	if processArch() == "x64" {
		return "arm64"
	}
	return "x64"
}

func otherPlatform() string {
	if processPlatform() == "linux" {
		return "darwin"
	}
	return "linux"
}

func TestRejectsMalformedMetadataAndIncompatibleTargets(t *testing.T) {
	f := fixture(t)
	writeManifest(t, f.source, merge(t, f.manifest, map[string]any{"arch": otherArch()}))
	_, err := InstallPrimaryRuntime(f.source, f.root)
	expectErrorContains(t, err, "incompatible")
	expectCode(t, err, WORKSPACE_DEPENDENCY_UNSUPPORTED_PLATFORM)
	writeManifest(t, f.source, merge(t, f.manifest, map[string]any{"python": "../escape"}))
	_, err = ReadPrimaryRuntime(f.source)
	expectErrorContains(t, err, "invalid metadata")
	expectCode(t, err, WORKSPACE_DEPENDENCY_INVALID_PAYLOAD)
	writeFile(t, filepath.Join(f.source, "runtime.json"), "{")
	_, err = ReadPrimaryRuntime(f.source)
	typed := expectCode(t, err, WORKSPACE_DEPENDENCY_INVALID_PAYLOAD)
	var syntax *json.SyntaxError
	if !errors.As(typed.Cause, &syntax) || !strings.HasPrefix(typed.Message, "primary runtime: runtime.json is not valid JSON: ") {
		t.Fatalf("%v (%T)", typed, typed.Cause)
	}
	if err := os.Remove(filepath.Join(f.source, "runtime.json")); err != nil {
		t.Fatal(err)
	}
	_, err = ReadPrimaryRuntime(f.source)
	typed = expectCode(t, err, WORKSPACE_DEPENDENCY_INVALID_PAYLOAD)
	if !errors.Is(typed.Cause, fs.ErrNotExist) {
		t.Fatal(typed.Cause)
	}
}

func TestPropagatesUnreadableMetadataAndPayloadEntriesUnchanged(t *testing.T) {
	ops := mockFS(t)
	f := fixture(t)
	denied := pathError("open", "runtime.json", syscall.EACCES)
	actualRead := ops.readFile
	ops.readFile = func(string) ([]byte, error) { ops.readFile = actualRead; return nil, denied }
	if _, err := ReadPrimaryRuntime(f.source); err != denied {
		t.Fatal(err)
	}
	actualStat := ops.stat
	ops.stat = func(path string) (fs.FileInfo, error) {
		ops.stat = actualStat
		return nil, errors.New("entry denied")
	}
	_, err := ResolvePrimaryRuntime(f.source)
	expectErrorContains(t, err, "entry denied")
}

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	return fiber, err
}

type toolBench struct {
	root  cordis.Context
	fiber *cordis.Fiber
	tools *tools.ToolsService
}

// tool builds the real scoped tool registry for lifecycle and failure-path assertions.
func tool(t *testing.T, config map[string]any) *toolBench {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, plugin := range []cordis.Plugin{session.Plugin{}, sessionprojection.Plugin{}, &coreagent.Plugin{}} {
		if _, err := mount(t, root, plugin, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := mount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false}); err != nil {
		t.Fatal(err)
	}
	for _, plugin := range []cordis.Plugin{&tools.Plugin{}, toolregistrynative.Plugin{}} {
		if _, err := mount(t, root, plugin, nil); err != nil {
			t.Fatal(err)
		}
	}
	factory, ok := registry.Lookup(PackageName)
	if !ok {
		t.Fatal("loader row missing")
	}
	fiber, err := mount(t, root, factory(), config)
	if err != nil {
		t.Fatal(err)
	}
	svc, _ := cordis.Get(root, tools.Key)
	return &toolBench{root: root, fiber: fiber, tools: svc}
}

func (b *toolBench) execute(t *testing.T, id string) tools.ToolExecutionResult {
	t.Helper()
	batch, err := b.tools.Execute(tools.ToolBatchInput{Signal: context.Background(), Calls: []llm.ContentBlock{{Type: "tool-call", ID: llm.ToolCallID(id), Name: ToolName, Arguments: "{}"}}})
	if err != nil {
		t.Fatal(err)
	}
	return batch.Results[0].Result
}

func (b *toolBench) registered() bool {
	all, _ := b.tools.GetAll(nil)
	for _, def := range all {
		if def.Name == ToolName {
			return true
		}
	}
	return false
}

func TestReportsPreparationFailuresWithStructuredToolErrors(t *testing.T) {
	ops := mockFS(t)
	f := fixture(t)
	b := tool(t, map[string]any{"source": f.source, "root": f.root})
	failure := func(id string) tools.ToolFailure {
		result := b.execute(t, id)
		if !result.IsError || result.Error == nil || result.Error.Info == nil {
			t.Fatalf("%+v", result)
		}
		return *result.Error
	}
	writeManifest(t, f.source, merge(t, f.manifest, map[string]any{"platform": otherPlatform()}))
	if got := failure("platform"); got.Message != "primary runtime: incompatible platform or architecture" ||
		*got.Info != (tools.ToolErrorInfo{Name: "WorkspaceDependencyError", Code: WORKSPACE_DEPENDENCY_UNSUPPORTED_PLATFORM}) {
		t.Fatalf("%+v %+v", got, got.Info)
	}
	writeManifest(t, f.source, f.manifest)
	if runtime.GOOS != "windows" {
		if err := os.MkdirAll(filepath.Dir(f.root), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(f.directory, "outside"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(f.directory, "outside"), f.root); err != nil {
			t.Fatal(err)
		}
	}
	actualRead := ops.readFile
	ops.readFile = func(string) ([]byte, error) {
		ops.readFile = actualRead
		return nil, errors.New("metadata denied")
	}
	if got := failure("unreadable"); got.Message != "primary runtime: preparation failed: metadata denied" ||
		*got.Info != (tools.ToolErrorInfo{Name: "WorkspaceDependencyError", Code: WORKSPACE_DEPENDENCY_PREPARATION_FAILED}) {
		t.Fatalf("%+v %+v", got, got.Info)
	}
	if runtime.GOOS == "windows" {
		return
	}
	linked := failure("linked")
	if !strings.Contains(linked.Message, "preparation failed: primary runtime: installation path is a filesystem link") ||
		*linked.Info != (tools.ToolErrorInfo{Name: "WorkspaceDependencyError", Code: WORKSPACE_DEPENDENCY_PREPARATION_FAILED}) {
		t.Fatalf("%+v %+v", linked, linked.Info)
	}
}

// legacyManifest is a previous Desktop file carrying interpreter and selected
// library versions under components.
func legacyManifest(t *testing.T, manifest PrimaryRuntimeManifest) map[string]any {
	t.Helper()
	legacy := merge(t, manifest, map[string]any{"python": nil, "node": nil, "pnpm": nil})
	legacy["components"] = map[string]any{"python": manifest.Python, "node": manifest.Node, "pnpm": manifest.Pnpm, "numpy": "2.3.5", "pandas": "3.0.1"}
	return legacy
}

func TestRejectsConflictingVersionsInALegacyManifest(t *testing.T) {
	for _, c := range [][2]string{{"numpy", "numpy"}, {"pandas", "pandas"}, {"Numpy", "numpy"}, {"PANDAS", "pandas"}} {
		distribution, name := c[0], c[1]
		t.Run(distribution, func(t *testing.T) {
			f := fixture(t)
			legacy := legacyManifest(t, f.manifest)
			legacy["pythonPackages"] = map[string]any{distribution: "0.0.1"}
			writeManifest(t, f.source, legacy)
			_, err := ReadPrimaryRuntime(f.source)
			expectErrorContains(t, err, "conflicting "+name+" distribution version")
			legacy["pythonPackages"] = map[string]any{distribution: legacy["components"].(map[string]any)[name]}
			writeManifest(t, f.source, legacy)
			want := f.manifest
			want.PythonPackages = Distributions{{distribution, legacy["components"].(map[string]any)[name].(string)}}
			if got := mustRead(t, f.source); !reflect.DeepEqual(got, want) {
				t.Fatal(got)
			}
		})
	}
}

func TestRejectsInvalidLockedPayloadMetadata(t *testing.T) {
	for _, raw := range []string{
		`{"payloadDigest":"invalid"}`,
		`{"pythonPackages":["python-docx"]}`,
		`{"pythonPackages":{"python-docx":"../escape"}}`,
		`{"pythonPackages":{"../escape":"1.2.0"}}`,
		`{"pythonPackages":{"numpy":"2.3.5","Numpy":"2.3.5"}}`,
		`{"pythonPackages":{"Pillow":"12.3.0","pillow":"12.3.0"}}`,
		`{"pythonPackages":{"typing_extensions":"4.16.0","typing.extensions":"4.16.0"}}`,
	} {
		t.Run(raw, func(t *testing.T) {
			f := fixture(t)
			var invalid map[string]any
			_ = json.Unmarshal([]byte(raw), &invalid)
			writeManifest(t, f.source, merge(t, f.manifest, invalid))
			_, err := ReadPrimaryRuntime(f.source)
			expectErrorContains(t, err, "invalid metadata")
		})
	}
}

func TestLoadsTheRealToolExposesPayloadPathsInPlaceAndUnregistersOnDisposal(t *testing.T) {
	f := fixture(t)
	b := tool(t, map[string]any{"source": f.source})
	env := environment()
	results := make([]tools.ToolExecutionResult, 2)
	var wg sync.WaitGroup
	for index, id := range []string{"first", "second"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			batch, err := b.tools.Execute(tools.ToolBatchInput{Signal: context.Background(), Calls: []llm.ContentBlock{{Type: "tool-call", ID: llm.ToolCallID(id), Name: ToolName, Arguments: "{}"}}})
			if err == nil {
				results[index] = batch.Results[0].Result
			}
		}()
	}
	wg.Wait()
	want := stringifyIndent(WorkspaceDependencyPaths(f.source, f.manifest))
	for _, result := range results {
		if result.IsError || len(result.Content) != 1 || result.Content[0].Type != llm.BlockText || result.Content[0].Text != want {
			t.Fatalf("%+v", result)
		}
	}
	if !strings.HasPrefix(want, "{\n  \"python\": ") || !strings.Contains(want, "\"pythonDistributions\": {\n    \"python-docx\": \"1.2.0\",\n    \"python-pptx\": \"1.0.2\",\n    \"openpyxl\": \"3.1.5\"\n  }\n}") {
		t.Fatal(want)
	}
	if !slices.Equal(environment(), env) {
		t.Fatal("environment changed")
	}
	if err := b.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if b.registered() {
		t.Fatal("tool still registered")
	}
}

func TestUsesAPayloadInPlaceWithoutCopyingAndToleratesAPayloadWithoutNodeOrPnpm(t *testing.T) {
	f := fixture(t)
	manifest := PrimaryRuntimeManifest{DesktopVersion: "1.0.0", Platform: processPlatform(), Arch: processArch(), Python: "3.12.14", PythonPackages: Distributions{{"python-docx", "1.2.0"}}}
	writeManifest(t, f.source, manifest)
	paths, err := ResolvePrimaryRuntime(f.source)
	if err != nil {
		t.Fatal(err)
	}
	python := filepath.Join(f.source, "dependencies", "python", "bin", "python3")
	packages := filepath.Join(f.source, "dependencies", "python", "lib", "python3.12", "site-packages")
	if runtime.GOOS == "windows" {
		python = filepath.Join(f.source, "dependencies", "python", "python.exe")
		packages = filepath.Join(f.source, "dependencies", "python", "Lib", "site-packages")
	}
	if want := (WorkspaceDependencies{Python: python, PythonPackages: packages, PythonDistributions: Distributions{{"python-docx", "1.2.0"}}}); !reflect.DeepEqual(paths, want) {
		t.Fatal(paths)
	}
	expectMissing(t, filepath.Join(f.directory, "home", "dsh-runtimes", "dsh-primary-runtime", "runtime.json"))
	if err := os.Remove(paths.Python); err != nil {
		t.Fatal(err)
	}
	_, err = ResolvePrimaryRuntime(f.source)
	if typed := expectCode(t, err, WORKSPACE_DEPENDENCY_INVALID_PAYLOAD); !errors.Is(typed.Cause, fs.ErrNotExist) {
		t.Fatal(typed.Cause)
	}
}

func TestRejectsAPayloadWhoseNodeVersionIsMalformed(t *testing.T) {
	f := fixture(t)
	writeManifest(t, f.source, merge(t, f.manifest, map[string]any{"node": "latest"}))
	_, err := ReadPrimaryRuntime(f.source)
	expectErrorContains(t, err, "invalid metadata")
}

func TestRejectsMalformedManifestFields(t *testing.T) {
	for _, raw := range []string{
		`null`, `[]`, `{"desktopVersion":""}`, `{"platform":"unsupported"}`, `{"arch":"ia32"}`,
		`{"python":"<undefined>"}`, `{"python":3}`, `{"node":24}`, `{"pnpm":"latest"}`, `{"payloadDigest":1}`,
		`{"pythonPackages":"<undefined>"}`, `{"pythonPackages":null}`, `{"pythonPackages":3}`, `{"pythonPackages":{"numpy":3}}`,
		`{"desktopVersion":1}`, `{"platform":["linux"]}`, `{"arch":["x64"]}`,
	} {
		t.Run(raw, func(t *testing.T) {
			f := fixture(t)
			var value any
			_ = json.Unmarshal([]byte(raw), &value)
			if fields, ok := value.(map[string]any); ok {
				merged := merge(t, f.manifest, nil)
				for key, field := range fields {
					if field == "<undefined>" {
						delete(merged, key)
					} else {
						merged[key] = field
					}
				}
				value = merged
			}
			data, _ := json.Marshal(value)
			writeFile(t, filepath.Join(f.source, "runtime.json"), string(data))
			_, err := ReadPrimaryRuntime(f.source)
			expectErrorContains(t, err, "invalid metadata")
		})
	}
}

func TestReadsLegacyMetadataWithoutADistributionMapAndRejectsIncompatiblePlatforms(t *testing.T) {
	f := fixture(t)
	legacy := legacyManifest(t, f.manifest)
	delete(legacy, "pythonPackages")
	writeManifest(t, f.source, legacy)
	paths, err := ResolvePrimaryRuntime(f.source)
	if err != nil {
		t.Fatal(err)
	}
	if distributions, _ := json.Marshal(paths.PythonDistributions); string(distributions) != "{}" {
		t.Fatal(string(distributions))
	}
	writeManifest(t, f.source, merge(t, f.manifest, map[string]any{"platform": otherPlatform()}))
	_, err = ResolvePrimaryRuntime(f.source)
	expectErrorContains(t, err, "incompatible")
}

func TestPropagatesFilesystemAccessFailuresWithoutTouchingTheInstallation(t *testing.T) {
	ops := mockFS(t)
	f := fixture(t)
	actual := ops.lstat
	ops.lstat = func(string) (fs.FileInfo, error) {
		ops.lstat = actual
		return nil, errors.New("denied")
	}
	_, err := InstallPrimaryRuntime(f.source, f.root)
	expectErrorContains(t, err, "denied")
	expectMissing(t, filepath.Join(f.root, "runtime.json"))
}

func TestPreservesThePreviousInstallationIfPublicationFails(t *testing.T) {
	for _, previous := range []bool{false, true} {
		t.Run(map[bool]string{false: "fresh", true: "previous"}[previous], func(t *testing.T) {
			ops := mockFS(t)
			f := fixture(t)
			if previous {
				mustInstall(t, f.source, f.root)
				writeManifest(t, f.source, merge(t, f.manifest, map[string]any{"desktopVersion": "2.0.0"}))
			}
			actual := ops.rename
			calls := 0
			ops.rename = func(from, to string) error {
				calls++
				// Fresh: the first rename (publication) fails. Previous: the
				// first rename (moving the old tree aside) succeeds and the
				// second (publication) fails.
				if (!previous && calls == 1) || (previous && calls == 2) {
					return errors.New("publication failed")
				}
				return actual(from, to)
			}
			_, err := InstallPrimaryRuntime(f.source, f.root)
			expectErrorContains(t, err, "publication failed")
			if previous {
				if got := mustRead(t, f.root).DesktopVersion; got != "1.0.0" {
					t.Fatal(got)
				}
			} else {
				expectMissing(t, filepath.Join(f.root, "runtime.json"))
			}
			entries, err := os.ReadDir(filepath.Dir(f.root))
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), ".primary-runtime-") {
					t.Fatal(entry.Name())
				}
			}
		})
	}
}

func TestRetriesAFailedToolPreparationAndRendersItsCallPresentation(t *testing.T) {
	f := fixture(t)
	metadata := readFile(t, filepath.Join(f.source, "runtime.json"))
	if err := os.Remove(filepath.Join(f.source, "runtime.json")); err != nil {
		t.Fatal(err)
	}
	b := tool(t, map[string]any{"source": f.source, "root": f.root})
	if result := b.execute(t, "dependencies"); !result.IsError {
		t.Fatalf("%+v", result)
	}
	writeFile(t, filepath.Join(f.source, "runtime.json"), metadata)
	if result := b.execute(t, "dependencies"); result.IsError {
		t.Fatalf("%+v", result.Error)
	}
	if got := readFile(t, filepath.Join(f.root, "runtime.json")); got != metadata {
		t.Fatal(got)
	}
	def, _ := b.tools.Get(ToolName, nil)
	view, _ := json.Marshal(def.PresentCall(json.RawMessage(`{}`)))
	if string(view) != `{"card":"generic","title":"Load workspace dependencies","kind":"read"}` {
		t.Fatal(string(view))
	}
}

func TestDisposalWaitsForPendingFilesystemPreparation(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[failure], func(t *testing.T) {
			ops := mockFS(t)
			f := fixture(t)
			entered := make(chan struct{})
			release := make(chan struct{})
			actual := ops.cp
			ops.cp = func(source, destination string, filter func(string) bool) error {
				ops.cp = actual
				close(entered)
				<-release
				if failure {
					return errors.New("copy failed")
				}
				return actual(source, destination, filter)
			}
			b := tool(t, map[string]any{"source": f.source, "root": f.root})
			pending := make(chan tools.ToolExecutionResult, 1)
			go func() {
				batch, _ := b.tools.Execute(tools.ToolBatchInput{Signal: context.Background(), Calls: []llm.ContentBlock{{Type: "tool-call", ID: "dependencies", Name: ToolName, Arguments: "{}"}}})
				pending <- batch.Results[0].Result
			}()
			<-entered
			disposed := make(chan struct{})
			go func() {
				_ = b.fiber.Dispose()
				close(disposed)
			}()
			select {
			case <-disposed:
				t.Fatal("disposal did not wait for preparation")
			case <-time.After(50 * time.Millisecond):
			}
			close(release)
			<-disposed
			if result := <-pending; result.IsError != failure {
				t.Fatalf("%+v", result)
			}
			if b.registered() {
				t.Fatal("tool still registered")
			}
		})
	}
}

func TestRejectsRelativeSourceAndRoot(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := Apply(root, Config{Source: "relative"}); err == nil || err.Error() != "workspace dependencies: source and root must be absolute paths" {
		t.Fatal(err)
	}
}

func TestDistributionsFollowJavaScriptPropertyOrder(t *testing.T) {
	var d Distributions
	if err := json.Unmarshal([]byte(`{"b":"1","10":"2","a":"3","2":"4","b":"5","01":"6"}`), &d); err != nil {
		t.Fatal(err)
	}
	if encoded, _ := json.Marshal(d); string(encoded) != `{"2":"4","10":"2","b":"5","a":"3","01":"6"}` {
		t.Fatal(string(encoded))
	}
}
