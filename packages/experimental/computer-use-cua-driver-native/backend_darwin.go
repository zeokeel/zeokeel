// Go-only: the macOS desktop backend.
//
// Zero cgo (HANDOFF §7 D24) leaves golang.org/x/sys/unix, which cannot post
// CoreGraphics events (CGEventPost), read the window list
// (CGWindowListCreateImage) or attach accessibility snapshots — those are
// Objective-C/CoreFoundation calls whose trampolines require cgo. DSH's native
// provider works here because `@trycua/cua-driver` ships a Rust/FFI binary; the
// Go replacement therefore refuses activation with actionable guidance instead
// of publishing tools that cannot work.

//go:build darwin

package computerusecuadrivernative

// newPlatformBackend reports that this build cannot drive a macOS desktop.
func newPlatformBackend() (Backend, error) {
	return nil, &UnavailableError{
		Platform: "darwin",
		Reason:   "AppKit/CoreGraphics desktop control is not reachable without cgo, and this build is cgo-free",
		Hint:     "Mount the installed Cua Driver MCP provider (@deepseek-ai/dsh-experimental-computer-use-cua-driver-mcp) or Cua's own macOS provider (@deepseek-ai/dsh-cua-macos) instead.",
	}
}
