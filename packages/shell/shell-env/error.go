// Port of DSH packages/shell/shell-env/src/error.ts.
//
// Machine-routable shell environment failures.

package shellenv

import (
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// ShellEnvErrorCode is one code from SHELL_ENV_ERROR_CODES.
type ShellEnvErrorCode = string

// SHELL_ENV_CONTRIBUTION_INVALID: a registered contributor returned an
// undeclared key; the shell command does not run, and the contributing plugin
// must be fixed.
const SHELL_ENV_CONTRIBUTION_INVALID ShellEnvErrorCode = "SHELL_ENV_CONTRIBUTION_INVALID"

// SHELL_ENV_ERROR_CODES is every ShellEnvError code.
var SHELL_ENV_ERROR_CODES = []ShellEnvErrorCode{SHELL_ENV_CONTRIBUTION_INVALID}

// ShellEnvError is a shell environment failure carrying a stable code.
type ShellEnvError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *ShellEnvError) Unwrap() error { return e.HarnessError }

// NewShellEnvError builds a ShellEnvError; message names the contributor and
// the offending key.
func NewShellEnvError(message string, code ShellEnvErrorCode) *ShellEnvError {
	return &ShellEnvError{dsherror.Named("ShellEnvError", message, code, nil)}
}
