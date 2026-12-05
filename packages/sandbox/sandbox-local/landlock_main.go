// Port of DSH native/system/packages/entry/src/main.c — the argv grammar and
// report lines of the `landlock-run` launcher (platform-neutral half; the
// Landlock syscalls live in landlock_run_linux.go).
//
//	landlock-run [--ro <path>]... [--rw <path>]... -- <argv>...
//	landlock-run --probe

package sandboxlocal

import (
	"fmt"
	"io"
)

// notEnforcedMessage is the fatal line for a kernel without enforceable Landlock.
const notEnforcedMessage = "landlock is not enforced by this kernel (ABI unsupported or disabled)"

// launcherCli is the parsed CLI: either a probe, or grants plus the command
// argv after `--`.
type launcherCli struct {
	probe   bool
	ro, rw  []string
	command []string
	hasCmd  bool
}

type launcherIO struct{ stdout, stderr io.Writer }

// fail prints one fatal `landlock-run: ...` line; returns the fatal exit code.
func (l launcherIO) fail(prefix string, detail *string) int {
	if detail == nil {
		fmt.Fprintf(l.stderr, "landlock-run: %s\n", prefix)
	} else {
		fmt.Fprintf(l.stderr, "landlock-run: %s: %s\n", prefix, *detail)
	}
	return LAUNCHER_FAILURE_EXIT
}

func (l launcherIO) failUsage(message, detail string) int {
	fmt.Fprintf(l.stderr, "landlock-run: usage error: %s%s\n", message, detail)
	return LAUNCHER_FAILURE_EXIT
}

// parse is main.c parse(); args excludes the program name (C argv[1:]).
// It returns 0 on success, else the exit code (message already printed).
func (l launcherIO) parse(args []string, cli *launcherCli) int {
	argc := len(args) + 1
	index := 0
	for index < len(args) {
		arg := args[index]
		switch {
		case arg == "--probe":
			if argc != 2 {
				return l.failUsage("--probe takes no other arguments", "")
			}
			cli.probe = true
			index++
		case arg == "--ro" || arg == "--rw":
			if index+1 >= len(args) {
				return l.failUsage(arg, " requires a path")
			}
			if arg == "--ro" {
				cli.ro = append(cli.ro, args[index+1])
			} else {
				cli.rw = append(cli.rw, args[index+1])
			}
			index += 2
		case arg == "--":
			cli.command = args[index+1:]
			cli.hasCmd = true
			index = len(args)
		default:
			return l.failUsage("unknown argument: ", arg)
		}
	}
	if !cli.probe && (!cli.hasCmd || len(cli.command) == 0) {
		return l.failUsage("missing `-- <argv>...` command", "")
	}
	return 0
}

// LandlockRunMain runs the launcher over args (the arguments after the
// launcher name / LauncherSubcommand) and returns the exit code. On a
// successful confined run it does not return: the process image is replaced
// by the wrapped command.
func LandlockRunMain(args []string, stdout, stderr io.Writer) int {
	l := launcherIO{stdout: stdout, stderr: stderr}
	var cli launcherCli
	if code := l.parse(args, &cli); code != 0 {
		return code
	}
	if cli.probe {
		// The functional probe: build and enforce a maximal ruleset in THIS
		// short-lived process (it exits right after).
		partial, code := l.restrictSelf(launcherCli{ro: []string{"/"}})
		if code != 0 {
			return code
		}
		if partial {
			fmt.Fprintln(stdout, "landlock: partially enforced (older ABI)")
		} else {
			fmt.Fprintln(stdout, "landlock: fully enforced")
		}
		return 0
	}
	partial, code := l.restrictSelf(cli)
	if code != 0 {
		return code
	}
	if partial {
		fmt.Fprintln(stderr, "landlock-run: partial enforcement (older Landlock ABI)")
	}
	err := execvp(cli.command[0], cli.command)
	detail := strerror(err)
	return l.fail("exec failed", &detail)
}
