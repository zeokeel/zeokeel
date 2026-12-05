// Go-only: platforms without a desktop backend.
//
// Only Linux/X11 and Windows have a Go desktop implementation; every other GOOS
// (js/wasm, freebsd, …) refuses activation with the same actionable guidance as
// macOS.

//go:build !linux && !windows && !darwin

package computerusecuadrivernative

import "runtime"

// newPlatformBackend reports that this build has no desktop backend.
func newPlatformBackend() (Backend, error) {
	return nil, &UnavailableError{
		Platform: runtime.GOOS,
		Reason:   "this platform has no Go desktop backend",
		Hint:     "Mount the installed Cua Driver MCP provider (@deepseek-ai/dsh-experimental-computer-use-cua-driver-mcp) when a Cua Driver executable is installed.",
	}
}
