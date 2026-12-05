//go:build !windows

// Go-only helper for DSH packages/host/directory-picker-browse/src/index.ts.

package directorypickerbrowse

import "golang.org/x/text/language"

// defaultLocale is ICU's default locale, which Node derives from the POSIX
// locale environment on Linux and macOS.
func defaultLocale() language.Tag { return defaultLocaleFromEnv() }
