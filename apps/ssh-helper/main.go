// Go-only deployment entry for the remote SSH helper: the counterpart of DSH's
// packaged helper executable (packages/ssh/ssh-helper-runtime, which DSH builds
// from packages/ssh/ssh/src/helper-entry.ts into a Node SEA). The `executable`
// helper kind launches this binary on the remote host with no arguments, and
// the private runtime dispatcher decides between the helper and a managed
// worker from the environment, exactly as DSH's SEA carrier does.
package main

import (
	"os"

	"github.com/zeokeel/zeokeel/packages/ssh/ssh-helper-runtime"
)

func main() {
	os.Exit(sshhelperruntime.RunSshHelperRuntime(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
