// Command envdaemon wraps the built execution-environment daemon payload into
// the self-extracting artifact the SSH provider installs on a remote host
// (packages/experimental/environment-ssh/artifact.go). DSH ships that program as
// a JavaScript file that `node` runs, so its metadata banner can be a `//`
// comment; Go emits a native executable, so the artifact is a POSIX shell stub
// that carries the same banner on line 2 and execs the embedded payload.
package main

import (
	"flag"
	"fmt"
	"os"

	environmentssh "github.com/zeokeel/zeokeel/packages/experimental/environment-ssh"
)

func main() {
	input := flag.String("in", "", "payload executable produced from ./apps/environment-daemon")
	output := flag.String("out", "", "artifact path to write")
	version := flag.String("version", "", "banner version (default: the package's ArtifactVersion)")
	flag.Parse()
	if *input == "" || *output == "" {
		fmt.Fprintln(os.Stderr, "environment-daemon: -in and -out are required")
		os.Exit(2)
	}
	if err := environmentssh.BuildArtifactFromFile(*input, *output, environmentssh.StubOptions{Version: *version}); err != nil {
		fmt.Fprintf(os.Stderr, "environment-daemon: %v\n", err)
		os.Exit(1)
	}
}
