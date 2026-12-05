// Port of DSH packages/ssh/ssh/src/helper-entry.ts.
//
// Private OpenSSH process entry; the helper module owns request and cleanup
// behavior. A Go deployment builds a dedicated executable whose main calls
// HelperMain (the client launches it with no arguments as kind `executable`).

package ssh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
)

// HelperMain serves one helper request over stdin/stdout; every failure is
// reported on stderr with exit code 127. args excludes the program name.
func HelperMain(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// DSH launches the unconfined helper with `--disable-sigusr1`, so a confined
	// same-user process (inspector-signal.spec.ts) cannot switch on Node's
	// inspector and cannot kill the helper with that signal either. A Go helper
	// has no inspector, but SIGUSR1 must still be consumed: `signal.Ignore` would
	// leak SIG_IGN into every managed child over exec, while registering a
	// discarded channel keeps this process alive and leaves children at the
	// default disposition DSH's remote processes have.
	discarded := make(chan os.Signal, 1)
	ignoreHelperInspectorSignal(discarded)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	defer stop()
	err := func() error {
		if len(args) != 0 {
			return errors.New("SSH helper accepts no command arguments")
		}
		entry, err := os.Executable()
		if err != nil {
			return err
		}
		return RunSshHelper(HelperTransport{Input: stdin, Output: stdout, EntryPath: entry, Kind: "executable", Signal: ctx})
	}()
	if err != nil {
		fmt.Fprintf(stderr, "dsh-ssh-sandbox: %s\n", err.Error())
		return 127
	}
	return 0
}
