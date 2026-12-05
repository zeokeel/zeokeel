// Port of DSH packages/subprocess/win32-process/src/errors.ts.

package win32process

import (
	"fmt"
	"strings"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// WIN32_ERROR is the code of every Win32Error; the failing API and its numeric
// code stay in API, Win32Code, and the message.
const WIN32_ERROR = "WIN32_ERROR"

// Win32Error is a Win32 call failure with the exact API name and error code.
type Win32Error struct {
	*dsherror.HarnessError
	// API is the Win32 function whose checked result failed.
	API string
	// Win32Code is the exact GetLastError value or direct API error code.
	Win32Code uint32
}

// NewWin32Error builds a Win32Error; detail optionally names the subject.
func NewWin32Error(api string, win32Code uint32, detail string) *Win32Error {
	message := fmt.Sprintf("%s failed (Win32 %d)", api, win32Code)
	if detail != "" {
		message += ": " + detail
	}
	return &Win32Error{HarnessError: dsherror.Named("Win32Error", message, WIN32_ERROR, nil), API: api, Win32Code: win32Code}
}

// Unwrap exposes the HarnessError.
func (e *Win32Error) Unwrap() error { return e.HarnessError }

// jsWhitespace is ECMAScript WhiteSpace ∪ LineTerminator: what DSH's
// `.trim()` strips from a FormatMessageW result (it includes U+FEFF and
// excludes U+0085, so it is not Go's unicode.IsSpace set).
func jsWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0x00a0, 0x1680, 0x2028, 0x2029,
		0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// TrimSystemMessage trims a FormatMessageW result like DSH's errorText.
func TrimSystemMessage(message string) string {
	return strings.TrimFunc(message, jsWhitespace)
}
