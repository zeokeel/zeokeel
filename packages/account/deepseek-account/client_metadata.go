// Port of DSH packages/account/deepseek-account/src/client-metadata.ts.
//
// Platform client identity headers and deployment cookies.

package deepseekaccount

import (
	"regexp"
	"strconv"
	"strings"
)

// MergePlatformCookies merges Cookie header pairs by case-sensitive name,
// retaining unrelated cookies: one Cookie header with at most one pair per
// name, override values taking precedence, first-seen order kept.
func MergePlatformCookies(base, override string) string {
	var names []string
	cookies := map[string]string{}
	for _, header := range []string{base, override} {
		for _, pair := range strings.Split(header, ";") {
			separator := strings.Index(pair, "=")
			if separator < 1 {
				continue
			}
			name := jsTrim(pair[:separator])
			if _, seen := cookies[name]; !seen {
				names = append(names, name)
			}
			cookies[name] = jsTrim(pair[separator+1:])
		}
	}
	pairs := make([]string, 0, len(names))
	for _, name := range names {
		pairs = append(pairs, name+"="+cookies[name])
	}
	return strings.Join(pairs, "; ")
}

func jsTrim(value string) string {
	return strings.TrimFunc(value, func(r rune) bool {
		switch r {
		case 0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x20, 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
			return true
		}
		return r >= 0x2000 && r <= 0x200A
	})
}

// DesktopClientHeaders identifies native desktop API requests; "" (DSH null)
// leaves non-desktop requests unchanged.
func DesktopClientHeaders(platform string) map[string]string {
	if platform == "" {
		return map[string]string{}
	}
	value := "desktop-mac"
	if platform == "win32" {
		value = "desktop-win"
	}
	return map[string]string{"x-client-platform": value}
}

// PlatformClientHeaders builds the five Platform client identity headers for
// one call; the bundle ID is intentionally empty. platform "" identifies the
// client as web.
func PlatformClientHeaders(platform string, client AccountClientMetadata) map[string]string {
	headers := map[string]string{"x-client-bundle-id": "", "x-client-platform": "web"}
	for name, value := range DesktopClientHeaders(platform) {
		headers[name] = value
	}
	headers["x-client-version"] = client.Version
	headers["x-client-locale"] = PlatformWireLocale(client.Locale)
	headers["x-client-timezone-offset"] = jsNumberString(client.TimezoneOffsetSeconds)
	return headers
}

var localeSeparator = regexp.MustCompile(`[-_]`)

// PlatformWireLocale reduces a caller's UI language to the region-tagged
// Platform locale (`zh_CN` or `en_US`).
func PlatformWireLocale(locale string) string {
	if localeSeparator.Split(strings.ToLower(locale), 2)[0] == "zh" {
		return "zh_CN"
	}
	return "en_US"
}

// jsNumberString is `String(number)` for the values a timezone offset takes.
func jsNumberString(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}
