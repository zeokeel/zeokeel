//go:build unix

package ssh

import (
	"os"
	"os/signal"
	"syscall"
)

// ignoreHelperInspectorSignal consumes SIGUSR1 on the POSIX platforms the
// helper runs on: DSH starts the helper with `--disable-sigusr1`, so a confined
// same-user process cannot switch on an inspector (or kill the helper) with
// that signal. A Go helper has no inspector, but the signal must still be
// consumed rather than ignored: `signal.Ignore` would leak SIG_IGN into every
// managed child over exec, while a discarded channel leaves children at the
// default disposition.
func ignoreHelperInspectorSignal(discarded chan os.Signal) {
	signal.Notify(discarded, syscall.SIGUSR1)
}
