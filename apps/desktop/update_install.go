// Port of the install half of DSH apps/desktop/src/updates/electron-updater/*
// (electron-updater stages the download and switches the running application
// over on restart).
//
// electron-updater delegates the switch to the platform: Squirrel/NSIS on
// Windows, a mounted dmg + copy on macOS, and dpkg/AppImage on Linux. The Go
// shell has no such library, so this file models the three strategies
// explicitly as data (InstallStep) and executes them through seams:
//
//   - replace-executable: rename the running executable aside and move the
//     verified download into place (Windows portable exe). Windows allows
//     renaming a running image, and the next start uses the new file.
//   - package-command: run the system package manager on the verified file
//     (Linux deb, escalated through pkexec when the shell is not root).
//   - manual: hand the verified file to the user (macOS dmg, Linux tarball,
//     MSIX/MSI), because only the user's desktop can complete those installs.
//
// A step never invents an installer for an asset it does not understand: an
// unknown asset yields InstallUnsupported so the shell keeps the download and
// says where it is instead of pretending to install.

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// InstallKind names how one verified asset is installed.
type InstallKind string

// Install strategies.
const (
	// InstallReplaceExecutable swaps the running executable for the download.
	InstallReplaceExecutable InstallKind = "replace-executable"
	// InstallPackageCommand runs the platform package manager.
	InstallPackageCommand InstallKind = "package-command"
	// InstallManual hands the download to the user's desktop.
	InstallManual InstallKind = "manual"
	// InstallUnsupported means the shell has no installer for this asset.
	InstallUnsupported InstallKind = "unsupported"
)

// InstallStep is the planned installation of one verified download.
type InstallStep struct {
	// Kind is the strategy.
	Kind InstallKind
	// AssetName and AssetPath name the verified download.
	AssetName string
	AssetPath string
	// Command and Args are the package-manager invocation
	// (InstallPackageCommand).
	Command string
	Args    []string
	// OpenPath is the file or directory the desktop should open
	// (InstallManual).
	OpenPath string
	// TargetPath is the executable being replaced and BackupPath the sidecar
	// the old image is renamed to (InstallReplaceExecutable).
	TargetPath string
	BackupPath string
	// Elevated reports that the command needs administrator rights.
	Elevated bool
	// RestartRequired reports that the new version starts on the next launch.
	RestartRequired bool
	// Detail explains the step in the user's language.
	Detail string
}

// InstallOptions are the facts that decide one install step.
type InstallOptions struct {
	// GOOS selects the platform strategy; empty means the runtime.
	GOOS string
	// ExePath is the running executable (replace strategy).
	ExePath string
	// AssetName and AssetPath name the verified download.
	AssetName string
	AssetPath string
	// IsRoot reports an elevated process; nil means "is this user root" on
	// Unix and false on Windows.
	IsRoot func() bool
	// LookPath finds an executable on PATH; nil uses exec.LookPath.
	LookPath func(string) (string, bool)
}

// errNoInstallTarget reports a replace step without a running executable.
var errNoInstallTarget = errors.New("desktop update: the running executable is unknown")

// PlanInstall chooses the install strategy for one verified download.
func PlanInstall(options InstallOptions) (InstallStep, error) {
	if strings.TrimSpace(options.AssetPath) == "" {
		return InstallStep{}, ErrNoUpdateAsset
	}
	goos := options.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	name := strings.TrimSpace(options.AssetName)
	if name == "" {
		name = filepath.Base(options.AssetPath)
	}
	step := InstallStep{AssetName: name, AssetPath: options.AssetPath}
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".deb"):
		step.Detail = "Installs the downloaded package with dpkg."
		step.RestartRequired = true
		root := isElevated(options.IsRoot)
		if root {
			step.Kind = InstallPackageCommand
			step.Command = "dpkg"
			step.Args = []string{"-i", options.AssetPath}
			return step, nil
		}
		if hasExecutable(options.LookPath, "pkexec") {
			step.Kind = InstallPackageCommand
			step.Command = "pkexec"
			step.Args = []string{"dpkg", "-i", options.AssetPath}
			step.Elevated = true
			return step, nil
		}
		// No way to escalate from the shell: keep the file and explain the
		// exact command instead of failing silently in a detached process.
		step.Kind = InstallManual
		step.OpenPath = filepath.Dir(options.AssetPath)
		step.Detail = fmt.Sprintf("Install the downloaded package with: sudo dpkg -i %s", options.AssetPath)
		return step, nil
	case strings.HasSuffix(lower, "-setup.exe"):
		// The NSIS installer is what a silent upgrade runs: it stops the running
		// shell, replaces the files and returns. The helper does that after exit,
		// so the plan only says where the installer is.
		//
		// This case must precede the bare ".exe" one: an installer's name also
		// ends in ".exe", and matching it as the shell would plan a rename of the
		// installer over ZeoKeel.exe instead of ever running it.
		if goos != "windows" {
			// A Windows installer verified on another platform is still a
			// usable download; the user moves it to the Windows machine.
			step.Kind = InstallManual
			step.OpenPath = filepath.Dir(options.AssetPath)
			step.Detail = "Copy the downloaded Windows installer to the Windows machine and run it."
			return step, nil
		}
		step.Kind = InstallPackageCommand
		step.Command = options.AssetPath
		step.Args = []string{"/S"}
		step.RestartRequired = true
		step.Detail = "Runs the downloaded installer silently; the new version starts on the next launch."
		return step, nil
	case strings.HasSuffix(lower, ".exe"):
		if goos != "windows" {
			// A Windows executable verified on another platform is still a
			// usable download; the user moves it to the Windows machine.
			step.Kind = InstallManual
			step.OpenPath = filepath.Dir(options.AssetPath)
			step.Detail = "Copy the downloaded Windows executable over the installed one."
			return step, nil
		}
		if strings.TrimSpace(options.ExePath) == "" || !strings.HasSuffix(strings.ToLower(options.ExePath), ".exe") {
			return InstallStep{}, errNoInstallTarget
		}
		step.Kind = InstallReplaceExecutable
		step.TargetPath = options.ExePath
		step.BackupPath = options.ExePath + ".old"
		step.RestartRequired = true
		step.Detail = "Replaces the running executable; the new version starts on the next launch."
		return step, nil
	case strings.HasSuffix(lower, ".dmg"):
		step.Kind = InstallManual
		step.OpenPath = options.AssetPath
		step.RestartRequired = true
		step.Detail = "Open the disk image and drag ZeoKeel to Applications."
		return step, nil
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		step.Kind = InstallManual
		step.OpenPath = filepath.Dir(options.AssetPath)
		step.RestartRequired = true
		step.Detail = "Extract the archive and run its install.sh (optionally with --prefix)."
		return step, nil
	case strings.HasSuffix(lower, ".msix"), strings.HasSuffix(lower, ".msi"):
		step.Kind = InstallManual
		step.OpenPath = options.AssetPath
		step.RestartRequired = true
		step.Detail = "Open the package to install it, then start ZeoKeel again."
		return step, nil
	case strings.HasSuffix(lower, ".appimage"):
		step.Kind = InstallManual
		step.OpenPath = options.AssetPath
		step.RestartRequired = true
		step.Detail = "Make the AppImage executable and start it."
		return step, nil
	}
	step.Kind = InstallUnsupported
	step.Detail = fmt.Sprintf("No installer is available for %s.", name)
	return step, nil
}

// isElevated reports administrator rights.
func isElevated(isRoot func() bool) bool {
	if isRoot != nil {
		return isRoot()
	}
	return os.Geteuid() == 0
}

// hasExecutable reports one program on PATH.
func hasExecutable(lookPath func(string) (string, bool), name string) bool {
	if lookPath != nil {
		_, ok := lookPath(name)
		return ok
	}
	_, err := exec.LookPath(name)
	return err == nil
}

// CommandRunner runs one installer command. It is a seam so tests never start
// a package manager; the shell's implementation inherits the process streams so
// an escalated installer can show its own progress.
type CommandRunner func(ctx context.Context, name string, args ...string) error

// RunExternalCommand is the real CommandRunner.
func RunExternalCommand(ctx context.Context, name string, args ...string) error {
	command := exec.CommandContext(ctx, name, args...)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	return command.Run()
}

// InstallExecution are the collaborators one install step runs against.
type InstallExecution struct {
	// FS performs the executable swap; nil uses the real file system.
	FS ShellFileSystem
	// Run runs a package manager; nil uses RunExternalCommand.
	Run CommandRunner
	// Open hands a path to the desktop (the shell's ExternalOpener).
	Open func(path string) error
}

// ExecuteInstall performs one planned step.
//
// The replace strategy is crash-safe in the order that matters: the stale
// backup is removed, the running image is renamed aside, and only then does the
// download move into place. If the second rename fails the old image is put
// back, so a failed update leaves the installed shell runnable.
func ExecuteInstall(ctx context.Context, step InstallStep, execution InstallExecution) error {
	fs := execution.FS
	if fs == nil {
		fs = OSShellFileSystem{}
	}
	switch step.Kind {
	case InstallReplaceExecutable:
		if step.TargetPath == "" || step.AssetPath == "" {
			return errNoInstallTarget
		}
		if step.BackupPath != "" {
			if err := fs.Remove(step.BackupPath); err != nil {
				return fmt.Errorf("desktop update: remove stale backup: %w", err)
			}
		}
		hadTarget := false
		if _, err := fs.Stat(step.TargetPath); err == nil {
			if err := fs.Rename(step.TargetPath, step.BackupPath); err != nil {
				return fmt.Errorf("desktop update: move the running executable aside: %w", err)
			}
			hadTarget = true
		}
		if err := fs.Rename(step.AssetPath, step.TargetPath); err != nil {
			if hadTarget {
				_ = fs.Rename(step.BackupPath, step.TargetPath)
			}
			return fmt.Errorf("desktop update: install the new executable: %w", err)
		}
		return nil
	case InstallPackageCommand:
		if step.Command == "" {
			return errors.New("desktop update: no installer command was planned")
		}
		run := execution.Run
		if run == nil {
			run = RunExternalCommand
		}
		if err := run(ctx, step.Command, step.Args...); err != nil {
			return fmt.Errorf("desktop update: %s %s: %w", step.Command, strings.Join(step.Args, " "), err)
		}
		return nil
	case InstallManual:
		if step.OpenPath == "" {
			return errors.New("desktop update: the installer needs a path to open")
		}
		if execution.Open == nil {
			return errors.New("desktop update: no way to open the downloaded file")
		}
		if err := execution.Open(step.OpenPath); err != nil {
			return fmt.Errorf("desktop update: open %s: %w", step.OpenPath, err)
		}
		return nil
	}
	return fmt.Errorf("desktop update: %s: %s", step.AssetName, step.Detail)
}
