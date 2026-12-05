// Command daemon is the execution-environment daemon the SSH transport installs
// on a destination: the Go spelling of DSH's `daemon.js` stdio entry
// (packages/experimental/environment/src/daemon-entry.ts).
//
// The published artifact wraps this executable in a self-extracting shell stub
// (see artifact.go). It lives under testdata/ so a normal `go build ./...`
// ignores it; the SSH transport's end-to-end test builds it on demand.
//
// A daemon serves definitions by source label, so the implementation this
// journey runs is registered here (DSH ships the function source instead).
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	environment "github.com/zeokeel/zeokeel/packages/experimental/environment"
)

// e2eSource is the definition the end-to-end test runs.
const e2eSource = "environment-ssh-e2e:echo"

func main() {
	environment.RegisterFunction(e2eSource, e2eFunction{})
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer cancel()
	os.Exit(environment.DaemonEntryMain(ctx, os.Stderr))
}

// e2eFunction echoes one line through a real child process on the daemon side.
type e2eFunction struct{}

// Source implements environment.Function.
func (e2eFunction) Source() string { return e2eSource }

// Run implements environment.Function.
func (e2eFunction) Run(args environment.Value, env *environment.RunContext) (environment.Value, error) {
	result, err := env.Exec([]string{"echo", "hello from the daemon"}, nil)
	if err != nil {
		return nil, err
	}
	return result.Stdout, nil
}
