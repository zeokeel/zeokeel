// Port of DSH packages/experimental/environment/src/daemon-entry.ts.
//
// Serve the execution protocol on one provider-owned standard input/output
// connection. DSH ships this as a Node program (`daemon.js`) that a provider
// starts over its transport; the Go port is the same program shape, started by
// the CLI's hidden daemon subcommand (PARITY.md).

package environment

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
)

// DaemonEntryUsage is DSH's usage line for a wrong invocation.
const DaemonEntryUsage = "usage: daemon.js serve --stdio [--auth-timeout-ms <n>]"

// DaemonEntryReport writes one diagnostic so it survives the following process
// exit (DSH writes to fd 2 synchronously).
func DaemonEntryReport(writer io.Writer, message string) {
	fmt.Fprintf(writer, "execution environment daemon: %s\n", message)
}

// RunDaemonEntry serves one stdio connection and returns the process exit code:
// 0 when the provider closed stdin, 1 for any other end reason.
//
// args are the program arguments after the executable, exactly as DSH parses
// them: `serve --stdio [--auth-timeout-ms <n>]`.
func RunDaemonEntry(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer, stderr io.Writer) int {
	authTimeoutMs := 10_000
	mode := ""
	stdio := false
	rest := args
	if len(rest) > 0 {
		mode = rest[0]
		rest = rest[1:]
	}
	for index := 0; index < len(rest); index++ {
		argument := rest[index]
		switch {
		case argument == "--stdio":
			stdio = true
		case argument == "--auth-timeout-ms":
			if index+1 >= len(rest) {
				DaemonEntryReport(stderr, DaemonEntryUsage)
				return 1
			}
			index++
			parsed, err := strconv.Atoi(rest[index])
			if err != nil || parsed <= 0 {
				DaemonEntryReport(stderr, "requires a positive integer --auth-timeout-ms")
				return 1
			}
			authTimeoutMs = parsed
		case len(argument) > len("--auth-timeout-ms=") && argument[:len("--auth-timeout-ms=")] == "--auth-timeout-ms=":
			parsed, err := strconv.Atoi(argument[len("--auth-timeout-ms="):])
			if err != nil || parsed <= 0 {
				DaemonEntryReport(stderr, "requires a positive integer --auth-timeout-ms")
				return 1
			}
			authTimeoutMs = parsed
		default:
			DaemonEntryReport(stderr, DaemonEntryUsage)
			return 1
		}
	}
	if mode != "serve" || !stdio {
		DaemonEntryReport(stderr, DaemonEntryUsage)
		return 1
	}
	closed := ServeConnection(ConnectionOptions{
		Input: stdin, Output: stdout, Mechanisms: []string{"transport"},
		AuthTimeoutMs: authTimeoutMs, Signal: ctx,
	})
	// The provider closes stdin to stop the daemon; any other reason is a
	// protocol failure.
	var disconnected *RpcDisconnectedError
	if closed != nil && !errors.As(closed, &disconnected) {
		DaemonEntryReport(stderr, closed.Error())
		return 1
	}
	return 0
}

// DaemonEntryMain runs the entry on the process's own standard streams.
func DaemonEntryMain(ctx context.Context, stderr io.Writer) int {
	return RunDaemonEntry(ctx, os.Args[1:], os.Stdin, os.Stdout, stderr)
}
