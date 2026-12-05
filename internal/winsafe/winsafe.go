// Package winsafe escapes committed test-fixture path segments that Windows
// cannot hold, so the repository checks out on every OS while the fixtures
// keep the exact names the published DSH writes on POSIX.
//
// DSH golden trees (session-persistence-jsonl/sqlite, storage-json) contain
// names such as `golden~0020~007Eid~002F~00E9.` (trailing dot) and `nul.json`
// (reserved device name). Git for Windows refuses to populate an index that
// holds such paths, which broke `actions/checkout` on windows-latest. The
// committed tree therefore stores those segments with `%XX` escapes and the
// tests decode them while copying the fixture into a temp root (on Windows
// the decoded names still cannot be created, which is exactly what DSH would
// hit there too; those cases do not run in the Windows workflow).
//
// Encoding (only what is needed, so ordinary names stay readable):
//   - `%` → `%25` (keeps decoding unambiguous);
//   - a trailing `.` or ` ` → `%2E` / `%20`;
//   - characters invalid on Windows (`<>:"|?*` and control bytes) → `%XX`;
//   - a reserved device base name (CON, PRN, AUX, NUL, COM1–9, LPT1–9, any
//     case, with or without extension) → its first byte escaped (`nul.json` →
//     `%6Eul.json`).
package winsafe

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

// EncodeName escapes one path segment for a Windows-safe checkout.
func EncodeName(name string) string {
	var b strings.Builder
	for i := 0; i < len(name); i++ {
		c := name[i]
		last := i == len(name)-1
		switch {
		case c == '%', c < 0x20, strings.IndexByte(`<>:"|?*`, c) >= 0, last && (c == '.' || c == ' '):
			fmt.Fprintf(&b, "%%%02X", c)
		default:
			b.WriteByte(c)
		}
	}
	out := b.String()
	if reserved(out) {
		out = fmt.Sprintf("%%%02X", out[0]) + out[1:]
	}
	return out
}

// DecodeName undoes EncodeName. Malformed escapes are kept verbatim.
func DecodeName(name string) string {
	if !strings.Contains(name, "%") {
		return name
	}
	var b strings.Builder
	for i := 0; i < len(name); i++ {
		if name[i] == '%' && i+2 < len(name) {
			if v, err := strconv.ParseUint(name[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		b.WriteByte(name[i])
	}
	return b.String()
}

// DecodeRel decodes every segment of a slash- or OS-separated relative path
// and returns it with forward slashes.
func DecodeRel(rel string) string {
	parts := strings.Split(strings.ReplaceAll(rel, `\`, "/"), "/")
	for i, part := range parts {
		parts[i] = DecodeName(part)
	}
	return path.Join(parts...)
}

func reserved(name string) bool {
	base := strings.ToUpper(name)
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	return len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9'
}
