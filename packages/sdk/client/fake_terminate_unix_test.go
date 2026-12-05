//go:build !windows

package sdkclient

import (
	"os"
	"os/signal"
	"syscall"
)

// installTerminationTrap records a SIGTERM and, unless the scenario scripts an
// uncatchable runtime, exits cooperatively (DSH's FAKE_SIGTERM_FILE /
// FAKE_TRAP_SIGTERM).
func installTerminationTrap() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM)
	go func() {
		<-signals
		if file, ok := env("FAKE_SIGTERM_FILE"); ok {
			_ = os.WriteFile(file, []byte("sigterm\n"), 0o644)
		}
		if _, trapped := env("FAKE_TRAP_SIGTERM"); !trapped {
			os.Exit(0)
		}
		// Survive SIGTERM too: only SIGKILL fells this process now.
		select {}
	}()
}
