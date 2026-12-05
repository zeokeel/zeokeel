// Go-only: musl's strerror text for the launcher's fatal lines (DSH's
// launcher is statically linked against musl).

package sandboxlocal

import (
	"errors"
	"syscall"
	"unicode"
	"unicode/utf8"
)

// muslMessages are musl's strerror strings where they differ from Go's
// lowercase table by more than the initial capital.
var muslMessages = map[syscall.Errno]string{
	syscall.ELOOP:        "Symbolic link loop",
	syscall.ENAMETOOLONG: "Filename too long",
	syscall.ENOMEM:       "Out of memory",
	syscall.EMFILE:       "No file descriptors available",
	syscall.EIO:          "I/O error",
	syscall.EBUSY:        "Resource busy",
	syscall.ENOSYS:       "Function not implemented",
}

// strerror renders err as musl's strerror(errno), else its Go text with an
// initial capital.
func strerror(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		if message, ok := muslMessages[errno]; ok {
			return message
		}
		return capitalize(errno.Error())
	}
	return capitalize(err.Error())
}

func capitalize(text string) string {
	r, size := utf8.DecodeRuneInString(text)
	if size == 0 {
		return text
	}
	return string(unicode.ToUpper(r)) + text[size:]
}
