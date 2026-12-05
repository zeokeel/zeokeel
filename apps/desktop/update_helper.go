// The two platform installers that cannot simply rename a file into place:
// an AppImage replacing itself, and a disk image replacing an application
// bundle. Both are staged work a *helper* performs after the shell exits, so the
// running image is never the thing being overwritten and the next start is
// already the new version.
//
// The helpers are shell scripts, not Go programs: a staged script runs after the
// app has quit, so it must not need the app's runtime (and on macOS the running
// bundle is the one being replaced). Every helper waits for the old process to
// exit, does its work, and on failure restores what it moved aside.

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// appImageHelperScript replaces the running AppImage path with a verified
// download. `$1` is the PID to wait for, `$2` the download, `$3` the AppImage.
const appImageHelperScript = `#!/bin/sh
# ZeoKeel update: replace an AppImage in place (generated, do not edit).
set -eu
wait_pid="$1"; source_file="$2"; target="$3"
while kill -0 "$wait_pid" 2>/dev/null; do sleep 1; done
staged="$target.new.$$"
cp -f "$source_file" "$staged"
chmod 0755 "$staged"
# Rename is atomic on the same filesystem; the old image keeps running until the
# kernel releases it, which is why the replacement happens after exit.
if ! mv -f "$staged" "$target"; then
  rm -f "$staged"
  echo "ZeoKeel update: could not replace $target" >&2
  exit 1
fi
rm -f "$source_file"
`

// macBundleHelperScript replaces an application bundle with the one inside a
// verified disk image. `$1` is the PID to wait for, `$2` the download, `$3` the
// bundle being replaced.
//
// `ditto` copies the signed bundle verbatim: the signature inside the image was
// made over exactly these bytes, so copying (rather than rewriting) keeps it
// valid. The previous bundle is kept beside the new one until the copy
// succeeded, so a failure leaves the user with a working app.
const macBundleHelperScript = `#!/bin/sh
# ZeoKeel update: replace a .app with the one in a disk image (generated).
set -eu
wait_pid="$1"; image="$2"; target="$3"
while kill -0 "$wait_pid" 2>/dev/null; do sleep 1; done
mount_point="$(mktemp -d "${TMPDIR:-/tmp}/zeokeel-update.XXXXXX")"
cleanup() { hdiutil detach "$mount_point" -quiet >/dev/null 2>&1 || true; rm -rf "$mount_point"; }
trap cleanup EXIT INT TERM
hdiutil attach "$image" -mountpoint "$mount_point" -nobrowse -quiet
source_app=""
for candidate in "$mount_point"/*.app; do [ -d "$candidate" ] && source_app="$candidate" && break; done
[ -n "$source_app" ] || { echo "ZeoKeel update: the disk image holds no application" >&2; exit 1; }
previous="$target.previous"
rm -rf "$previous"
[ -d "$target" ] && mv "$target" "$previous"
if ! ditto "$source_app" "$target"; then
  rm -rf "$target"
  [ -d "$previous" ] && mv "$previous" "$target"
  echo "ZeoKeel update: could not install the new application" >&2
  exit 1
fi
rm -rf "$previous"
# The image is consumed: leaving it in the cache would grow without bound.
rm -f "$image"
`

// windowsHelperScript runs a verified NSIS installer silently once the shell has
// exited. `$1` is the PID to wait for, `$2` the installer download.
//
// NSIS in silent mode waits for the process it updates and returns after the
// files are in place, so the next launch is the new version with no wizard.
const windowsHelperScript = `@echo off
rem ZeoKeel update: run the installer silently after the app exits (generated).
setlocal
:wait
tasklist /FI "PID eq %1" 2>nul | find "%1" >nul
if not errorlevel 1 (
  timeout /t 1 /nobreak >nul
  goto wait
)
start "" /wait "%~2" /S
del /q "%~2" >nul 2>&1
`

// UpdateHelperPlan is one staged helper: what to run once this process exits.
type UpdateHelperPlan struct {
	// Stage names the platform workflow.
	Stage UpdateHelperStage
	// Script is the helper's body (see the constants above).
	Script string
	// Target is the executable or bundle being replaced.
	Target string
}

// UpdateHelperStage names a platform helper workflow.
type UpdateHelperStage string

// The helper workflows.
const (
	HelperAppImage         UpdateHelperStage = "appimage"
	HelperMacBundle        UpdateHelperStage = "mac-bundle"
	HelperWindowsInstaller UpdateHelperStage = "windows-installer"
	helperScriptName                         = "zeokeel-update"
)

// PlanUpdateHelper decides whether this download needs a helper, and builds the
// script for it. A download the plan can replace by rename returns an empty
// Stage and the caller installs it in-process.
func PlanUpdateHelper(goos, assetName, assetPath, target string) (UpdateHelperPlan, error) {
	lower := strings.ToLower(assetName)
	switch {
	case goos == "linux" && strings.HasSuffix(lower, ".appimage"):
		if !strings.HasSuffix(strings.ToLower(target), ".appimage") {
			// Running from a package (deb/rpm) is upgraded by the package
			// manager, not by replacing the binary under it.
			return UpdateHelperPlan{}, ErrHelperNotApplicable
		}
		return UpdateHelperPlan{
			Stage: HelperAppImage, Script: appImageHelperScript, Target: target,
		}, nil
	case goos == "darwin" && (strings.HasSuffix(lower, ".dmg") || strings.HasSuffix(lower, ".zip")):
		bundle := strings.TrimSuffix(target, string(filepath.Separator))
		if index := strings.LastIndex(bundle, ".app"); index >= 0 {
			bundle = bundle[:index+len(".app")]
		} else {
			return UpdateHelperPlan{}, ErrHelperNotApplicable
		}
		return UpdateHelperPlan{
			Stage: HelperMacBundle, Script: macBundleHelperScript, Target: bundle,
		}, nil
	case goos == "windows" && strings.HasSuffix(lower, "-setup.exe"):
		return UpdateHelperPlan{
			Stage: HelperWindowsInstaller, Script: windowsHelperScript, Target: target,
		}, nil
	}
	return UpdateHelperPlan{}, ErrHelperNotApplicable
}

// ErrHelperNotApplicable reports a download the in-process installer handles.
var ErrHelperNotApplicable = fmt.Errorf("desktop update: no helper needed")

// RunUpdateHelper stages plan so it installs once this process exits.
//
// The helper is written next to the download, detached from this process (so the
// shell can quit now), and waits for our PID: the replacement starts the moment
// the image is no longer running, which is the only point where an AppImage or a
// bundle can be overwritten safely.
func RunUpdateHelper(plan UpdateHelperPlan, assetPath, dir string) error {
	if plan.Script == "" {
		return errors.New("desktop update: the helper plan carries no script")
	}
	if dir == "" {
		dir = filepath.Dir(assetPath)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	name := "zeokeel-update"
	args := []string{strconv.Itoa(os.Getpid()), assetPath, plan.Target}
	if runtime.GOOS == "windows" {
		name += ".cmd"
	}
	helperPath := filepath.Join(dir, name)
	if err := os.WriteFile(helperPath, []byte(plan.Script), 0o755); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		// cmd.exe cannot be launched from a batch file's own directory reliably;
		// pass the arguments through a sibling file the script reads.
		return runDetachedWindows(helperPath, args)
	}
	return runDetached(helperPath, args)
}

// runDetached starts a helper that outlives this process.
func runDetached(path string, args []string) error {
	cmd := exec.Command(path, args...)
	// A new session detaches the helper from the terminal and from this
	// process group: the shell exits, the helper keeps running.
	cmd.SysProcAttr = detachedAttributes()
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("desktop update: start the installer: %w", err)
	}
	// Do not wait: the whole point is that we can quit first.
	return cmd.Process.Release()
}

// runDetachedWindows starts the batch helper through cmd.exe.
func runDetachedWindows(path string, args []string) error {
	command := []string{"/C", path}
	command = append(command, args...)
	cmd := exec.Command("cmd.exe", command...)
	cmd.SysProcAttr = detachedAttributes()
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("desktop update: start the installer: %w", err)
	}
	return cmd.Process.Release()
}
