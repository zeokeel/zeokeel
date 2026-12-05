// Error helpers: DSH's Win32Error comes from @deepseek-ai/dsh-win32-process
// (win32process.NewWin32Error); AggregateError is the JS built-in.

package sandboxwindowsacl

import (
	"errors"
	"fmt"
	"syscall"

	win32process "github.com/zeokeel/zeokeel/packages/subprocess/win32-process"
)

type errString string

func (e errString) Error() string { return string(e) }

// AggregateError mirrors JS AggregateError: a message plus every collected
// failure (errors.Is/As see each one).
type AggregateError struct {
	Message string
	Errors  []error
}

func (e *AggregateError) Error() string { return e.Message }

// Unwrap exposes every collected failure.
func (e *AggregateError) Unwrap() []error { return e.Errors }

// newWin32Error builds the exact-API failure (DSH throwWin32).
func newWin32Error(api string, code uint32, detail string) error {
	return win32process.NewWin32Error(api, code, detail)
}

// win32Code extracts a Win32 error code from a syscall error (0 if none).
func win32Code(err error) uint32 {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return uint32(errno)
	}
	return 0
}

// errorText renders a failure for the runner's stderr line (JS
// `error.message`).
func errorText(err error) string { return fmt.Sprint(err) }
