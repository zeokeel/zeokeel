//go:build !unix

package ssh

import "os"

// ignoreHelperInspectorSignal is a no-op where the platform has no SIGUSR1
// (Windows). The helper binary itself is a POSIX-side artifact, but this
// package is linked into every build of the shell, and the cross-build/release
// path (HANDOFF D24: Windows/macOS verify by cross-compiling on Linux) must
// compile for those targets too.
func ignoreHelperInspectorSignal(discarded chan os.Signal) {}
