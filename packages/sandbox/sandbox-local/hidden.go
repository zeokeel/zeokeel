// Go-only: the reserved-argv dispatch through which the zeokeel binary acts
// as the sandbox runners DSH ships as separate executables.

package sandboxlocal

import (
	"io"

	sandboxwindowsacl "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-windows-acl"
)

// HiddenCommand runs args when args[0] is a reserved sandbox-runner
// subcommand and reports the exit code; handled is false for any other
// argv. args excludes the program name (os.Args[1:]).
//
//   - LauncherSubcommand (`__dsh-landlock-run`): DSH's `landlock-run`
//     launcher; a successful confined run replaces the process image.
//   - WindowsAclRunnerSubcommand (`__dsh-windows-acl-run`): DSH's
//     windows-acl `runner.js` (sandbox-windows-acl RunnerMain).
func HiddenCommand(args []string, stdout, stderr io.Writer) (code int, handled bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case LauncherSubcommand:
		return LandlockRunMain(args[1:], stdout, stderr), true
	case WindowsAclRunnerSubcommand:
		return sandboxwindowsacl.RunnerMain(args[1:], stderr), true
	}
	return 0, false
}
