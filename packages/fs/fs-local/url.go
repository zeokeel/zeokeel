// Go-only (no DSH file): Node's `url.pathToFileURL(path).href`, which
// index.ts uses for FileSystem.fileUrl.

package fslocal

import (
	"path/filepath"
	"runtime"
	"strings"
)

// PathToFileURL is `pathToFileURL(path).href`: the absolute path (trailing
// separator kept) percent-encoded with the WHATWG path percent-encode set
// plus `%`, `\` (POSIX), newline, carriage return and tab.
func PathToFileURL(path string) string {
	trailing := strings.HasSuffix(path, "/") || (runtime.GOOS == "windows" && strings.HasSuffix(path, `\`))
	resolved := resolvePath(processCwd(), path)
	host := ""
	if runtime.GOOS == "windows" {
		resolved = filepath.ToSlash(resolved)
		if strings.HasPrefix(resolved, "//") {
			rest := resolved[2:]
			slash := strings.IndexByte(rest, '/')
			if slash < 0 {
				host, resolved = rest, "/"
			} else {
				host, resolved = rest[:slash], rest[slash:]
			}
		} else {
			resolved = "/" + resolved
		}
	}
	if trailing && !strings.HasSuffix(resolved, "/") {
		resolved += "/"
	}
	var out strings.Builder
	out.WriteString("file://")
	out.WriteString(strings.ToLower(host))
	const hex = "0123456789ABCDEF"
	for i := 0; i < len(resolved); i++ {
		c := resolved[i]
		encode := c <= 0x20 || c >= 0x7F
		switch c {
		case '"', '#', '%', '<', '>', '?', '`', '{', '}':
			encode = true
		case '\\':
			encode = runtime.GOOS != "windows"
		}
		if encode {
			out.WriteByte('%')
			out.WriteByte(hex[c>>4])
			out.WriteByte(hex[c&0x0F])
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}
