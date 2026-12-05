// Port of DSH packages/experimental/environment-ssh/src/errors.ts.
//
// Structured failures owned by the SSH execution-environment provider.

package environmentssh

import (
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// Stable failure categories for SSH prerequisites and daemon installation, as
// DSH spells them.
const (
	// CodeNodeNotFound: the configured Node executable is absent on the
	// destination. Unreachable here (PARITY.md): the daemon artifact is a
	// native executable.
	CodeNodeNotFound = "ENVIRONMENT_SSH_NODE_NOT_FOUND"
	// CodeDependencyMissing: a required local executable (ssh, ssh-keygen) is
	// unavailable.
	CodeDependencyMissing = "ENVIRONMENT_SSH_DEPENDENCY_MISSING"
	// CodeNodeUnsupported: the destination's Node version is outside the
	// supported range. Unreachable here (PARITY.md).
	CodeNodeUnsupported = "ENVIRONMENT_SSH_NODE_UNSUPPORTED"
	// CodeDaemonIncompatible: the installed daemon does not match the expected
	// version and digest.
	CodeDaemonIncompatible = "ENVIRONMENT_SSH_DAEMON_INCOMPATIBLE"
	// CodeBootstrapFailed: the daemon could not be read, uploaded or verified.
	CodeBootstrapFailed = "ENVIRONMENT_SSH_BOOTSTRAP_FAILED"
	// CodeHostKeyUntrusted: no trusted host key was available and no person
	// confirmed one.
	CodeHostKeyUntrusted = "ENVIRONMENT_SSH_HOST_KEY_UNTRUSTED"
)

// SshEnvironmentError is a destination or local prerequisite failure with a
// machine-readable category (DSH `SshEnvironmentError`).
type SshEnvironmentError struct {
	*dsherror.HarnessError
}

// NewSshEnvironmentError builds a categorized failure.
func NewSshEnvironmentError(code, message string, cause error) *SshEnvironmentError {
	return &SshEnvironmentError{HarnessError: dsherror.Named("SshEnvironmentError", message, code, cause)}
}

// SshHostKeyUntrustedError reports that no trusted host key was available and
// nobody confirmed one (DSH `SshHostKeyUntrustedError`).
func SshHostKeyUntrustedError(message string) *SshEnvironmentError {
	return &SshEnvironmentError{HarnessError: dsherror.Named("SshHostKeyUntrustedError", message, CodeHostKeyUntrusted, nil)}
}
