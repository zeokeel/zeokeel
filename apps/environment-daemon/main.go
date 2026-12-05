// Go-only deployment entry for the execution-environment daemon: the
// counterpart of DSH's packaged daemon program
// (packages/experimental/environment/src/daemon-entry.ts, which DSH starts as
// `node daemon.js serve --stdio`). A provider starts this binary over its
// transport with the same argv, and the port serves the execution protocol on
// standard input/output (see packages/experimental/environment/PARITY.md).
package main

import (
	"context"
	"os"

	"github.com/zeokeel/zeokeel/packages/experimental/environment"
)

func main() {
	os.Exit(environment.DaemonEntryMain(context.Background(), os.Stderr))
}
