//go:build windows

package sandboxwindowsacl

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// run is runner.ts main() after argument validation and the platform-neutral
// seam contract (`planned`).
func (r runnerIO) run(parsed *parsedArgs, plan runnerPlan) (exitCode uint32, err error) {
	// Ignore this process's own CTRL+C: the confined child (same console)
	// keeps handling its own; the runner must survive to revoke grants and
	// mirror the child's exit code.
	if err := setConsoleCtrlHandlerIgnore(); err != nil {
		return 0, r.fail(fmt.Sprintf("SetConsoleCtrlHandler failed (Win32 %d)", lastError(err)))
	}

	var sandbox *AclSandbox
	initialized := false
	defer func() {
		// Cleanup failures must not mask the child's exit code: report and keep going.
		if initialized {
			if cleanupErr := sandbox.Dispose(); cleanupErr != nil {
				fmt.Fprintf(r.stderr, "%s: cleanup: %s\n", RunnerSignature, errorText(cleanupErr))
			}
		}
		if plan.OwnedTempDir != "" {
			if cleanupErr := os.RemoveAll(plan.OwnedTempDir); cleanupErr != nil {
				fmt.Fprintf(r.stderr, "%s: cleanup: %s\n", RunnerSignature, errorText(cleanupErr))
			}
		}
	}()

	if plan.OwnedTempRoot != "" {
		if err := r.ownPrivateTempDir(&plan); err != nil {
			return 0, err
		}
	}
	tempDir := NoTempDir()
	if plan.PrivateTempDir != "" {
		tempDir = PrivateTempDir(plan.PrivateTempDir)
	}
	writableDirs := []string{}
	if parsed.mode == ModeWorkspaceWrite {
		writableDirs = []string{parsed.workspace}
	}
	manageDacls := plan.ManageDacls
	sandbox, err = NewAclSandbox(AclSandboxOptions{
		WritableDirs: writableDirs,
		TempDir:      tempDir,
		Mode:         parsed.mode,
		WriteSid:     plan.WriteSid,
		TempWriteSid: plan.TempWriteSid,
		ManageDacls:  &manageDacls,
	})
	if err != nil {
		return 0, err
	}
	if err := sandbox.Init(); err != nil {
		return 0, err
	}
	initialized = true

	if plan.PrivateTempDir != "" {
		for _, name := range []string{"TMP", "TEMP"} {
			if err := setEnvironmentVariable(name, plan.PrivateTempDir); err != nil {
				return 0, r.fail(fmt.Sprintf("SetEnvironmentVariableW %s failed (Win32 %d)", name, lastError(err)))
			}
		}
	}

	control := os.Getenv(subprocess.SubprocessControlEnv) == "pipe"
	spawn := AclSandboxSpawnOptions{Command: parsed.command, Args: parsed.args, Stdio: "inherit"}
	if control {
		spawn.ControlFileDescriptor = subprocess.SubprocessControlFD
	}
	child, err := sandbox.Spawn(spawn)
	if err != nil {
		return 0, err
	}
	if control {
		// closeSync(SUBPROCESS_CONTROL_FD): the runner keeps no copy of the
		// control pipe once the child holds it.
		if handle, err := inheritedDescriptorHandle(subprocess.SubprocessControlFD, "control"); err == nil {
			_ = windows.CloseHandle(handle)
		}
	}
	result, err := child.Wait()
	if err != nil {
		return 0, err
	}
	return result.ExitCode, nil
}

func setEnvironmentVariable(name, value string) error {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	valuePtr, err := windows.UTF16PtrFromString(value)
	if err != nil {
		return err
	}
	return windows.SetEnvironmentVariable(namePtr, valuePtr)
}
