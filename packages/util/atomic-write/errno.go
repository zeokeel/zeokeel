// Node-style error codes for the protocol decisions DSH makes on
// `NodeJS.ErrnoException.code` (EEXIST, EPERM, EACCES, EBUSY, ESRCH).

package atomicwrite

import "errors"

// codeError is an error carrying a Node-style code without an errno; tests
// use it to inject failures (DSH's spec does the same through vi.mock).
type codeError struct {
	code    string
	message string
}

func (e *codeError) Error() string { return e.message }

// errCode returns the Node-style code of err, or "" when it carries none.
func errCode(err error) string {
	if err == nil {
		return ""
	}
	var coded *codeError
	if errors.As(err, &coded) {
		return coded.code
	}
	return platformErrCode(err)
}
