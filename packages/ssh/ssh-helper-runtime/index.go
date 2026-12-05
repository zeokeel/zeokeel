// Port of DSH packages/ssh/ssh-helper-runtime/src/index.ts.
//
// Private dispatcher for the SSH helper and its managed process workers.
// DSH runs it from a Node SEA bootstrap that first wires the co-shipped
// native addon; a Go executable is self-contained, so only the worker
// selection remains.

package sshhelperruntime

import (
	"fmt"
	"io"
	"os"

	"github.com/zeokeel/zeokeel/packages/ssh/ssh"
)

// Environment selections consumed (and removed) before dispatch.
const (
	// SubprocessRunnerEnv selects a private subprocess-local runner.
	SubprocessRunnerEnv = "DSH_SUBPROCESS_RUNNER"
	// PtcRuntimeNodeEnv selects the embedded PTC worker when "1".
	PtcRuntimeNodeEnv = "DSH_PTC_RUNTIME_NODE"
)

// helperMain is the helper entry (test seam).
var helperMain = ssh.HelperMain

// RunSshHelperRuntime dispatches the co-shipped helper or worker once and
// returns the process exit code. Both selection variables are removed from
// the environment before any entry runs, as DSH does.
//
// The Go build carries neither a Node runtime for the PTC worker nor a
// separate subprocess-local runner (subprocess-local creates its process
// containment in-process), so those selections fail on stderr with exit
// code 127 — the helper's own failure convention.
func RunSshHelperRuntime(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	selection, selected := os.LookupEnv(SubprocessRunnerEnv)
	_ = os.Unsetenv(SubprocessRunnerEnv)
	if os.Getenv(PtcRuntimeNodeEnv) == "1" {
		_ = os.Unsetenv(PtcRuntimeNodeEnv)
		fmt.Fprintln(stderr, "dsh-ssh-helper-runtime: the embedded PTC worker requires a Node runtime, which this helper build does not include; configure the SSH connection with launch.kind=node-script and a Node executable on the remote host")
		return 127
	}
	if selected {
		fmt.Fprintf(stderr, "dsh-ssh-helper-runtime: subprocess runner %q is not part of this helper build; process containment is built in, so unset %s\n", selection, SubprocessRunnerEnv)
		return 127
	}
	return helperMain(args, stdin, stdout, stderr)
}
