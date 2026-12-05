// Port of DSH native/system/packages/entry/src/index.ts
// (@deepseek-ai/node-addon-system/landlock-run): the API over the
// `landlock-run` launcher — resolve the launcher for this host, build its
// grant argv, and run its functional probe. The launcher itself (DSH
// native/system/packages/entry/src/main.c, a static C binary shipped in the
// per-platform npm package) is ported to Go in landlock_run_linux.go and runs
// as a hidden subcommand of the zeokeel binary (LauncherSubcommand).

package sandboxlocal

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// LAUNCHER_BIN is the launcher's name (DSH: the binary's file name); every
// fatal launcher diagnostic is prefixed `landlock-run: `.
const LAUNCHER_BIN = "landlock-run"

// LAUNCHER_FAILURE_EXIT is the exit code for every launcher-level failure.
// After a successful exec the wrapped command may also return 125, so
// consumers also require a matching launcher-owned fatal diagnostic.
const LAUNCHER_FAILURE_EXIT = 125

// LauncherSubcommand is the reserved argv[1] under which the zeokeel binary
// acts as the `landlock-run` launcher (Go-only: DSH ships a separate binary).
const LauncherSubcommand = "__dsh-landlock-run"

// WindowsAclRunnerSubcommand is the reserved argv[1] under which the zeokeel
// binary acts as the windows-acl runner (DSH: `node lib/runner.js`).
const WindowsAclRunnerSubcommand = "__dsh-windows-acl-run"

// LandlockEnforcement is the probe's verdict: `full`, `partial`, or `unusable`.
type LandlockEnforcement = string

// LauncherGrants are the filesystem grants for one confined run. Everything
// not granted is denied — Landlock rulesets are allow-lists.
type LauncherGrants struct {
	// ReadOnly roots are granted read + execute beneath (the launcher's `--ro`).
	ReadOnly []string
	// ReadWrite roots are granted full filesystem access beneath (`--rw`).
	ReadWrite []string
}

// LauncherPath is the launcher invocation prefix for this host: this
// executable plus LauncherSubcommand (DSH: the platform package's
// `bin/landlock-run`). When the executable cannot be resolved the prefix
// names a path that never exists, so the probe reads `unusable`.
func LauncherPath() []string {
	exe, err := os.Executable()
	if err != nil {
		return []string{"/nonexistent/zeokeel/" + LAUNCHER_BIN}
	}
	return []string{exe, LauncherSubcommand}
}

// WindowsAclRunnerInvocation is the windows-acl runner argv prefix: this
// executable plus WindowsAclRunnerSubcommand (DSH: `[node, lib/runner.js]`).
func WindowsAclRunnerInvocation() []string {
	exe, err := os.Executable()
	if err != nil {
		return []string{"/nonexistent/zeokeel/windows-acl-run"}
	}
	return []string{exe, WindowsAclRunnerSubcommand}
}

// GrantArgs returns the `--ro <path>` / `--rw <path>` argument list,
// read-only roots first, in the caller's order.
func GrantArgs(grants LauncherGrants) []string {
	args := []string{}
	for _, root := range grants.ReadOnly {
		args = append(args, "--ro", root)
	}
	for _, root := range grants.ReadWrite {
		args = append(args, "--rw", root)
	}
	return args
}

// Probe runs `<launcher> --probe` (bounded by timeoutMs) and maps its exit
// and report line to the enforcement verdict: a non-zero exit or failed
// spawn is `unusable`; `partially enforced` reads `partial`, otherwise `full`.
func Probe(launcher []string, timeoutMs float64) LandlockEnforcement {
	if len(launcher) == 0 {
		return "unusable"
	}
	ok, stdout := spawnSync(append(append([]string{}, launcher...), "--probe"), timeoutMs, true)
	if !ok {
		return "unusable"
	}
	if strings.Contains(stdout, "partially enforced") {
		return "partial"
	}
	return "full"
}

// spawnSync is Node's spawnSync for the functional probes: stdin ignored,
// stdout piped when captureStdout (else ignored), stderr ignored, SIGTERM at
// the timeout. It reports whether the child exited 0, and its stdout.
func spawnSync(argv []string, timeoutMs float64, captureStdout bool) (bool, string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs*float64(time.Millisecond)))
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Cancel = func() error {
		if runtime.GOOS == "windows" {
			return cmd.Process.Kill()
		}
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = time.Second
	var stdout bytes.Buffer
	if captureStdout {
		cmd.Stdout = &stdout
	}
	if err := cmd.Run(); err != nil {
		return false, stdout.String()
	}
	return ctx.Err() == nil, stdout.String()
}
