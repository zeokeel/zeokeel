// Port of DSH packages/host/directory-picker-auto/src/resolve.ts.
//
// Boot-time backend resolution for the adaptive directory-picker
// composition: one pure decision from sampled host facts to a concrete
// backend kind.

package directorypickerauto

import (
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// DirectoryPickerBackendKind is the concrete interaction backend the
// resolver chooses between.
type DirectoryPickerBackendKind string

// Backend kinds.
const (
	BackendNative DirectoryPickerBackendKind = "native"
	BackendBrowse DirectoryPickerBackendKind = "browse"
)

// DirectoryPickerEnv is the environment subset the resolution reads
// (DISPLAY, WAYLAND_DISPLAY).
type DirectoryPickerEnv map[string]string

// DirectoryPickerHostFacts are the host facts the backend choice is a pure
// function of, sampled once at boot.
type DirectoryPickerHostFacts struct {
	// BindHost is the effective webserver bind address.
	BindHost string
	// AllowsRemoteAuthorities reports whether the Connection trust policy
	// admits a non-loopback authority.
	AllowsRemoteAuthorities bool
	// Platform is the host platform (Node `process.platform` names).
	Platform string
	// SSH is the SSH launch fact from the inherited process layer.
	SSH bool
	// Env is the environment sample; DISPLAY/WAYLAND_DISPLAY marks a Linux
	// display.
	Env DirectoryPickerEnv
	// LinuxChooser reports whether zenity/kdialog is on PATH; consulted only
	// on linux.
	LinuxChooser bool
}

// ResolveDirectoryPickerBackend resolves which backend serves this boot.
// `native` requires every signal that the operator can see the host display
// and the native backend can serve it; anything ambiguous resolves to
// `browse`, which works everywhere.
func ResolveDirectoryPickerBackend(facts DirectoryPickerHostFacts) DirectoryPickerBackendKind {
	if facts.AllowsRemoteAuthorities || !webserver.IsLoopbackHost(facts.BindHost) {
		return BackendBrowse
	}
	if facts.SSH {
		return BackendBrowse
	}
	if facts.Platform == "darwin" || facts.Platform == "win32" {
		return BackendNative
	}
	if facts.Platform != "linux" || !facts.LinuxChooser {
		return BackendBrowse
	}
	// An env value counts only when set and non-blank.
	if facts.Env["DISPLAY"] != "" || facts.Env["WAYLAND_DISPLAY"] != "" {
		return BackendNative
	}
	return BackendBrowse
}
