// Go-only helper: Node-style errno names for syscall.Errno values.

package subprocess

import (
	"encoding/json"
	"syscall"
)

// errnoName maps the errno values a spawn can report to their Node names.
func errnoName(errno syscall.Errno) string {
	switch errno {
	case syscall.ENOENT:
		return "ENOENT"
	case syscall.EACCES:
		return "EACCES"
	case syscall.EPERM:
		return "EPERM"
	case syscall.ENOTDIR:
		return "ENOTDIR"
	case syscall.E2BIG:
		return "E2BIG"
	case syscall.ENOEXEC:
		return "ENOEXEC"
	case syscall.ENOMEM:
		return "ENOMEM"
	case syscall.EAGAIN:
		return "EAGAIN"
	case syscall.EMFILE:
		return "EMFILE"
	case syscall.EISDIR:
		return "EISDIR"
	case syscall.EINVAL:
		return "EINVAL"
	}
	return ""
}

// jsonQuote is JSON.stringify for one string.
func jsonQuote(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
