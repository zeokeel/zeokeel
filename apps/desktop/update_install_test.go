// Install planning and execution (update_install.go): the strategies are data,
// the seams are injected, and the executable swap is exercised on the real file
// system as well as through a failing fake.

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeInfo is an os.FileInfo for the fake file system.
type fakeInfo struct {
	name string
	size int64
}

func (i fakeInfo) Name() string       { return i.name }
func (i fakeInfo) Size() int64        { return i.size }
func (i fakeInfo) Mode() os.FileMode  { return 0o644 }
func (i fakeInfo) ModTime() time.Time { return time.Unix(0, 0) }
func (i fakeInfo) IsDir() bool        { return false }
func (i fakeInfo) Sys() any           { return nil }

// fakeUpdateFS records every operation so ordering and rollback are visible.
type fakeUpdateFS struct {
	files map[string][]byte
	ops   []string
	// failRename fails the matching operation once.
	failRename func(oldPath, newPath string) error
	// failWrite fails every whole-file write.
	failWrite func(path string, data []byte, perm os.FileMode) error
}

func newFakeUpdateFS() *fakeUpdateFS {
	return &fakeUpdateFS{files: map[string][]byte{}}
}

func (f *fakeUpdateFS) MkdirAll(path string, _ os.FileMode) error {
	f.ops = append(f.ops, "mkdir "+path)
	return nil
}

// fakeWriter buffers one file until Close.
type fakeWriter struct {
	fs   *fakeUpdateFS
	path string
	data []byte
}

func (w *fakeWriter) Write(data []byte) (int, error) {
	w.data = append(w.data, data...)
	return len(data), nil
}

func (w *fakeWriter) Close() error {
	w.fs.files[w.path] = w.data
	return nil
}

func (f *fakeUpdateFS) Create(path string) (io.WriteCloser, error) {
	f.ops = append(f.ops, "create "+path)
	return &fakeWriter{fs: f}, nil
}

func (f *fakeUpdateFS) ReadFile(path string) ([]byte, error) {
	data, ok := f.files[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return data, nil
}

func (f *fakeUpdateFS) WriteFile(path string, data []byte, perm os.FileMode) error {
	f.ops = append(f.ops, "write "+path)
	if f.failWrite != nil {
		return f.failWrite(path, data, perm)
	}
	f.files[path] = data
	return nil
}

func (f *fakeUpdateFS) Rename(oldPath, newPath string) error {
	f.ops = append(f.ops, "rename "+oldPath+" -> "+newPath)
	if f.failRename != nil {
		if err := f.failRename(oldPath, newPath); err != nil {
			return err
		}
	}
	data, ok := f.files[oldPath]
	if !ok {
		return os.ErrNotExist
	}
	f.files[newPath] = data
	delete(f.files, oldPath)
	return nil
}

func (f *fakeUpdateFS) Remove(path string) error {
	f.ops = append(f.ops, "remove "+path)
	delete(f.files, path)
	return nil
}

func (f *fakeUpdateFS) Stat(path string) (os.FileInfo, error) {
	data, ok := f.files[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return fakeInfo{name: filepath.Base(path), size: int64(len(data))}, nil
}

// yes and no are the root/lookPath stubs.
func yes() bool { return true }
func no() bool  { return false }

func found(name string) (string, bool) { return "/usr/bin/" + name, true }
func missing(string) (string, bool)    { return "", false }

func TestPlanInstallChoosesThePlatformStrategy(t *testing.T) {
	assetPath := filepath.Join(t.TempDir(), "asset")
	cases := []struct {
		name     string
		options  InstallOptions
		wantKind InstallKind
		wantCmd  string
		wantArgs []string
		wantOpen string
	}{
		{
			name: "deb as root",
			options: InstallOptions{
				GOOS: "linux", AssetName: "ZeoKeel-linux-amd64.deb", AssetPath: assetPath,
				IsRoot: yes, LookPath: found,
			},
			wantKind: InstallPackageCommand,
			wantCmd:  "dpkg",
			wantArgs: []string{"-i", assetPath},
		},
		{
			name: "deb escalated through pkexec",
			options: InstallOptions{
				GOOS: "linux", AssetName: "ZeoKeel-linux-amd64.deb", AssetPath: assetPath,
				IsRoot: no, LookPath: found,
			},
			wantKind: InstallPackageCommand,
			wantCmd:  "pkexec",
			wantArgs: []string{"dpkg", "-i", assetPath},
		},
		{
			name: "deb without an escalation tool",
			options: InstallOptions{
				GOOS: "linux", AssetName: "ZeoKeel-linux-amd64.deb", AssetPath: assetPath,
				IsRoot: no, LookPath: missing,
			},
			wantKind: InstallManual,
			wantOpen: filepath.Dir(assetPath),
		},
		{
			name: "windows executable",
			options: InstallOptions{
				GOOS: "windows", AssetName: "ZeoKeel-win-x64.exe", AssetPath: assetPath,
				ExePath: `C:\Apps\ZeoKeel.exe`,
			},
			wantKind: InstallReplaceExecutable,
		},
		{
			name: "dmg",
			options: InstallOptions{
				GOOS: "darwin", AssetName: "ZeoKeel-mac-arm64.dmg", AssetPath: assetPath,
			},
			wantKind: InstallManual,
			wantOpen: assetPath,
		},
		{
			name: "tarball",
			options: InstallOptions{
				GOOS: "linux", AssetName: "zeokeel-0.2.0-linux-amd64.tar.gz", AssetPath: assetPath,
			},
			wantKind: InstallManual,
			wantOpen: filepath.Dir(assetPath),
		},
		{
			// The silent-upgrade asset is an NSIS installer, not the shell
			// itself: it must be *run* with /S, never copied over ZeoKeel.exe.
			// Its name also ends in ".exe", so the -setup.exe suffix has to be
			// matched first.
			name: "windows NSIS installer",
			options: InstallOptions{
				GOOS:      "windows",
				AssetName: "ZeoKeel-0.8.0-win-x64-setup.exe", AssetPath: assetPath,
				ExePath: `C:\Apps\ZeoKeel.exe`,
			},
			wantKind: InstallPackageCommand,
			wantCmd:  assetPath,
			wantArgs: []string{"/S"},
		},
		{
			// The same installer verified on another platform stays a download
			// the user carries over, and must not be mistaken for the shell.
			name: "windows NSIS installer on a non-windows host",
			options: InstallOptions{
				GOOS:      "linux",
				AssetName: "ZeoKeel-0.8.0-win-x64-setup.exe", AssetPath: assetPath,
				ExePath: `C:\Apps\ZeoKeel.exe`,
			},
			wantKind: InstallManual,
			wantOpen: filepath.Dir(assetPath),
		},
		{
			name: "msix",
			options: InstallOptions{
				GOOS: "windows", AssetName: "ZeoKeel-win-x64.msix", AssetPath: assetPath,
			},
			wantKind: InstallManual,
			wantOpen: assetPath,
		},
		{
			name: "unknown asset",
			options: InstallOptions{
				GOOS: "linux", AssetName: "ZeoKeel-0.2.0.zip", AssetPath: assetPath,
			},
			wantKind: InstallUnsupported,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			step, err := PlanInstall(testCase.options)
			if err != nil {
				t.Fatal(err)
			}
			if step.Kind != testCase.wantKind {
				t.Fatalf("kind = %q; want %q (step %+v)", step.Kind, testCase.wantKind, step)
			}
			if step.Command != testCase.wantCmd || strings.Join(step.Args, " ") != strings.Join(testCase.wantArgs, " ") {
				t.Fatalf("command = %q %v; want %q %v", step.Command, step.Args, testCase.wantCmd, testCase.wantArgs)
			}
			if testCase.wantOpen != "" && step.OpenPath != testCase.wantOpen {
				t.Fatalf("open path = %q; want %q", step.OpenPath, testCase.wantOpen)
			}
			if step.Detail == "" {
				t.Fatalf("%s has no explanation", testCase.name)
			}
		})
	}
}

func TestPlanInstallRefusesAnUnknownWindowsExecutable(t *testing.T) {
	_, err := PlanInstall(InstallOptions{
		GOOS: "windows", AssetName: "ZeoKeel-win-x64.exe", AssetPath: "/tmp/x.exe",
	})
	if !errors.Is(err, errNoInstallTarget) {
		t.Fatalf("error = %v; want errNoInstallTarget", err)
	}
}

func TestPlanInstallMarksEscalationAndRestart(t *testing.T) {
	step, err := PlanInstall(InstallOptions{
		GOOS: "linux", AssetName: "ZeoKeel-linux-amd64.deb", AssetPath: "/tmp/Zeokeel.deb",
		IsRoot: no, LookPath: found,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !step.Elevated || !step.RestartRequired {
		t.Fatalf("step = %+v; want an escalated installer that needs a restart", step)
	}
	root, err := PlanInstall(InstallOptions{
		GOOS: "linux", AssetName: "ZeoKeel-linux-amd64.deb", AssetPath: "/tmp/Zeokeel.deb",
		IsRoot: yes, LookPath: found,
	})
	if err != nil {
		t.Fatal(err)
	}
	if root.Elevated {
		t.Fatalf("a root install must not be marked escalated: %+v", root)
	}
}

func TestExecuteInstallReplacesTheExecutable(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ZeoKeel.exe")
	staged := filepath.Join(dir, "ZeoKeel-win-x64.exe")
	if err := os.WriteFile(target, []byte("old image"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("new image"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A stale backup from an earlier update must not stop this one.
	if err := os.WriteFile(target+".old", []byte("stale"), 0o755); err != nil {
		t.Fatal(err)
	}
	step := InstallStep{
		Kind:       InstallReplaceExecutable,
		AssetName:  "ZeoKeel-win-x64.exe",
		AssetPath:  staged,
		TargetPath: target,
		BackupPath: target + ".old",
	}
	if err := ExecuteInstall(context.Background(), step, InstallExecution{}); err != nil {
		t.Fatal(err)
	}
	installed, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(installed) != "new image" {
		t.Fatalf("target content = %q; want the downloaded image", installed)
	}
	backup, err := os.ReadFile(target + ".old")
	if err != nil {
		t.Fatal(err)
	}
	if string(backup) != "old image" {
		t.Fatalf("backup content = %q; want the replaced image", backup)
	}
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the staged file survived the swap")
	}
}

func TestExecuteInstallRestoresTheExecutableOnFailure(t *testing.T) {
	fs := newFakeUpdateFS()
	target := "/apps/ZeoKeel.exe"
	asset := "/cache/ZeoKeel-win-x64.exe"
	backup := target + ".old"
	fs.files[target] = []byte("old image")
	fs.files[asset] = []byte("new image")
	fs.failRename = func(oldPath, newPath string) error {
		if oldPath == asset && newPath == target {
			return errors.New("file is locked")
		}
		return nil
	}
	step := InstallStep{
		Kind:       InstallReplaceExecutable,
		AssetName:  "ZeoKeel-win-x64.exe",
		AssetPath:  asset,
		TargetPath: target,
		BackupPath: backup,
	}
	err := ExecuteInstall(context.Background(), step, InstallExecution{FS: fs})
	if err == nil {
		t.Fatal("a failed swap must report an error")
	}
	if got := string(fs.files[target]); got != "old image" {
		t.Fatalf("target content = %q; the old image must be restored", got)
	}
	if _, ok := fs.files[backup]; ok {
		t.Fatal("the backup must be moved back, not left behind")
	}
	wantOps := []string{"remove " + backup, "rename " + target + " -> " + backup, "rename " + asset + " -> " + target, "rename " + backup + " -> " + target}
	if strings.Join(fs.ops, "\n") != strings.Join(wantOps, "\n") {
		t.Fatalf("operations = %v; want %v", fs.ops, wantOps)
	}
}

func TestExecuteInstallRunsThePackageManager(t *testing.T) {
	var got []string
	step := InstallStep{
		Kind:      InstallPackageCommand,
		AssetName: "ZeoKeel-linux-amd64.deb",
		AssetPath: "/cache/Zeokeel.deb",
		Command:   "dpkg",
		Args:      []string{"-i", "/cache/Zeokeel.deb"},
	}
	err := ExecuteInstall(context.Background(), step, InstallExecution{
		Run: func(_ context.Context, name string, args ...string) error {
			got = append([]string{name}, args...)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, " ") != "dpkg -i /cache/Zeokeel.deb" {
		t.Fatalf("command = %v; want dpkg -i with the verified file", got)
	}

	failure := errors.New("dpkg failed")
	err = ExecuteInstall(context.Background(), step, InstallExecution{
		Run: func(context.Context, string, ...string) error { return failure },
	})
	if !errors.Is(err, failure) {
		t.Fatalf("error = %v; want the package manager failure", err)
	}
}

func TestExecuteInstallOpensAManualAsset(t *testing.T) {
	var opened []string
	step := InstallStep{Kind: InstallManual, AssetName: "ZeoKeel-mac-arm64.dmg", AssetPath: "/cache/ZeoKeel.dmg", OpenPath: "/cache/ZeoKeel.dmg"}
	if err := ExecuteInstall(context.Background(), step, InstallExecution{
		Open: func(path string) error { opened = append(opened, path); return nil },
	}); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || opened[0] != "/cache/ZeoKeel.dmg" {
		t.Fatalf("opened = %v; want the downloaded dmg", opened)
	}
	if err := ExecuteInstall(context.Background(), step, InstallExecution{}); err == nil {
		t.Fatal("a manual step without an opener must fail")
	}
}

func TestExecuteInstallRefusesUnsupportedAssets(t *testing.T) {
	step := InstallStep{Kind: InstallUnsupported, AssetName: "ZeoKeel.zip", Detail: "No installer is available for ZeoKeel.zip."}
	err := ExecuteInstall(context.Background(), step, InstallExecution{})
	if err == nil || !strings.Contains(err.Error(), "No installer") {
		t.Fatalf("error = %v; want the unsupported explanation", err)
	}
}
