package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An AppImage replaces itself through the helper, but only when the running
// executable is an AppImage: a packaged install is the package manager's job.
func TestPlanUpdateHelperForAnAppImage(t *testing.T) {
	plan, err := PlanUpdateHelper("linux", "ZeoKeel-0.8.0-linux-amd64.AppImage",
		"/cache/ZeoKeel-0.8.0.AppImage", "/home/u/Apps/ZeoKeel.AppImage")
	if err != nil {
		t.Fatalf("PlanUpdateHelper: %v", err)
	}
	if plan.Stage != HelperAppImage || plan.Target != "/home/u/Apps/ZeoKeel.AppImage" {
		t.Fatalf("plan = %+v", plan)
	}
	for _, must := range []string{"while kill -0", "cp -f", "chmod 0755", "mv -f", "rm -f \"$source_file\""} {
		if !strings.Contains(plan.Script, must) {
			t.Errorf("helper script lacks %q", must)
		}
	}
	// A deb/rpm installation must not be overwritten under the package manager.
	if _, err := PlanUpdateHelper("linux", "ZeoKeel.AppImage", "/cache/x", "/usr/bin/zeokeel-desktop"); err != ErrHelperNotApplicable {
		t.Fatalf("packaged target: err = %v, want not-applicable", err)
	}
}

// A dmg replaces the bundle it was started from, and keeps the old one until
// the copy succeeded.
func TestPlanUpdateHelperForAMacBundle(t *testing.T) {
	plan, err := PlanUpdateHelper("darwin", "ZeoKeel-0.8.0-mac-arm64.dmg",
		"/cache/ZeoKeel.dmg", "/Applications/ZeoKeel.app/Contents/MacOS/ZeoKeel")
	if err != nil {
		t.Fatalf("PlanUpdateHelper: %v", err)
	}
	if plan.Stage != HelperMacBundle || plan.Target != "/Applications/ZeoKeel.app" {
		t.Fatalf("plan = %+v", plan)
	}
	for _, must := range []string{"hdiutil attach", "ditto", "previous", "trap cleanup"} {
		if !strings.Contains(plan.Script, must) {
			t.Errorf("helper script lacks %q", must)
		}
	}
}

// The Windows installer runs silently and removes itself.
func TestPlanUpdateHelperForTheWindowsInstaller(t *testing.T) {
	plan, err := PlanUpdateHelper("windows", "ZeoKeel-0.8.0-win-x64-setup.exe",
		`C:\cache\setup.exe`, `C:\Users\u\AppData\Local\Programs\ZeoKeel\ZeoKeel.exe`)
	if err != nil {
		t.Fatalf("PlanUpdateHelper: %v", err)
	}
	if plan.Stage != HelperWindowsInstaller || !strings.Contains(plan.Script, "/S") {
		t.Fatalf("plan = %+v", plan)
	}
}

// A portable exe or a tarball is not a helper case: the in-process installer
// (rename) or the manual note handles it.
func TestPlanUpdateHelperLeavesTheOtherDownloadsAlone(t *testing.T) {
	for _, testCase := range []struct{ goos, name string }{
		{"windows", "ZeoKeel-0.8.0-win-x64.exe"},
		{"linux", "zeokeel-0.8.0-linux-amd64.tar.gz"},
		{"darwin", "zeokeel-0.8.0-linux-amd64.deb"},
	} {
		if _, err := PlanUpdateHelper(testCase.goos, testCase.name, "/cache/x", "/opt/app"); err != ErrHelperNotApplicable {
			t.Errorf("%s/%s: err = %v, want not-applicable", testCase.goos, testCase.name, err)
		}
	}
}

// The helper is staged executable, next to the download, detached from the
// shell: it must survive the shell's exit to do its work.
func TestRunUpdateHelperStagesOnDisk(t *testing.T) {
	plan, err := PlanUpdateHelper("linux", "x.AppImage", "/cache/x", "/apps/x.AppImage")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	asset := filepath.Join(dir, "x.AppImage")
	if err := os.WriteFile(asset, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RunUpdateHelper(plan, asset, dir); err != nil {
		// Starting a detached helper is fine in a test; it waits for our PID and
		// then replaces the target, so point it at a throwaway file.
		t.Fatalf("RunUpdateHelper: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, "zeokeel-update"))
	if err != nil {
		t.Fatalf("helper not written: %v", err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("helper is not executable: %v", info.Mode())
	}
	data, err := os.ReadFile(filepath.Join(dir, "zeokeel-update"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "while kill -0") {
		t.Fatal("helper does not wait for the shell to exit")
	}
}

func TestPlanUpdateHelperForThePortableExe(t *testing.T) {
	if _, err := PlanUpdateHelper("windows", "ZeoKeel-0.8.0-win-x64.exe", "/cache/x", "/opt/ZeoKeel.exe"); err != ErrHelperNotApplicable {
		t.Fatalf("err = %v, want not-applicable", err)
	}
}
