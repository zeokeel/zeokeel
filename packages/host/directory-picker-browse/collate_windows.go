//go:build windows

// Go-only helper for DSH packages/host/directory-picker-browse/src/index.ts.

package directorypickerbrowse

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/text/language"
)

var procGetUserDefaultLocaleName = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetUserDefaultLocaleName")

// defaultLocale is ICU's default locale on Windows: the user default locale
// name (GetUserDefaultLocaleName).
func defaultLocale() language.Tag {
	var buf [85]uint16 // LOCALE_NAME_MAX_LENGTH
	n, _, _ := procGetUserDefaultLocaleName.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return defaultLocaleFromEnv()
	}
	tag, err := language.Parse(syscall.UTF16ToString(buf[:]))
	if err != nil {
		return language.Und
	}
	return tag
}
