// Port of DSH packages/lsp/tool-lsp/src/render.ts (`renderUri`), with the
// Node pieces it relies on: the WHATWG `file:` URL parse, `fileURLToPath`
// for both execution worlds, and `path.posix` / `path.win32` `relative`.

package toollsp

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var drivePath = regexp.MustCompile(`(?i)^/[a-z](?::|%3A)`)

// RenderURI resolves a location URI without applying the harness host's
// path rules. A valid `file:` URI becomes workspace-relative when it is under
// the provider's canonical workspace URI, or a URI-derived absolute path
// otherwise; malformed and non-`file:` URIs remain verbatim.
func RenderURI(uri, workspaceURI string) string {
	if !strings.HasPrefix(uri, "file:") {
		return uri
	}
	target, err := parseURL(uri)
	if err != nil {
		return uri
	}
	workspace, err := parseURL(workspaceURI)
	if err != nil {
		return uri
	}
	if workspace.protocol != "file:" {
		return uri
	}
	// A `file:` URI does not carry its world's OS, so a leading `/X:` segment
	// is read as a Windows drive. A POSIX workspace literally rooted at
	// `/c:/...` would mis-render (display only).
	windowsWorld := workspace.hostname != "" || drivePath.MatchString(workspace.pathname)
	targetWindowsWorld := windowsWorld && (target.hostname != "" || drivePath.MatchString(target.pathname))
	workspacePath, ok := filePath(workspace, windowsWorld)
	if !ok {
		return uri
	}
	targetPath, ok := filePath(target, targetWindowsWorld)
	if !ok {
		return uri
	}
	if windowsWorld != targetWindowsWorld {
		return targetPath
	}
	var relative, sep string
	var isAbsolute func(string) bool
	if windowsWorld {
		relative, sep, isAbsolute = win32Relative(workspacePath, targetPath), `\`, win32IsAbsolute
	} else {
		relative, sep, isAbsolute = posixRelative(workspacePath, targetPath), "/", func(p string) bool { return strings.HasPrefix(p, "/") }
	}
	outside := relative == ".." || strings.HasPrefix(relative, ".."+sep) || isAbsolute(relative)
	rendered := relative
	if relative == "" {
		rendered = "."
	} else if outside {
		rendered = targetPath
	}
	if windowsWorld {
		return strings.ReplaceAll(rendered, `\`, "/")
	}
	return rendered
}

// filePath decodes a file URL for its execution world while containing
// malformed URL failures (`fileURLToPath`, plus the NUL check).
func filePath(u *fileURL, windows bool) (string, bool) {
	path, err := fileURLToPath(u, windows)
	if err != nil || strings.Contains(path, "\x00") {
		return "", false
	}
	return path, true
}

// --- WHATWG URL (the parts a `file:` URL and a scheme check need) ----------

type fileURL struct {
	protocol string
	hostname string
	pathname string
}

var errInvalidURL = errors.New("Invalid URL")

var schemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.\-]*:`)

func parseURL(input string) (*fileURL, error) {
	input = strings.TrimFunc(input, func(r rune) bool { return r <= 0x20 })
	input = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(input)
	scheme := schemePattern.FindString(input)
	if scheme == "" {
		return nil, errInvalidURL
	}
	protocol := strings.ToLower(scheme)
	rest := input[len(scheme):]
	if protocol != "file:" {
		// Only the scheme matters for a non-file workspace URI.
		return &fileURL{protocol: protocol}, nil
	}
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	rest = strings.ReplaceAll(rest, `\`, "/")
	host := ""
	path := rest
	if strings.HasPrefix(rest, "//") {
		rest = rest[2:]
		end := strings.IndexByte(rest, '/')
		if end < 0 {
			end = len(rest)
		}
		host, path = rest[:end], rest[end:]
		if isWindowsDriveLetter(host) {
			// `file://C:/x` keeps the drive in the path.
			path = "/" + host + path
			host = ""
		} else {
			parsed, err := parseHost(host)
			if err != nil {
				return nil, err
			}
			host = parsed
		}
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return &fileURL{protocol: protocol, hostname: host, pathname: normalizePath(path)}, nil
}

func isWindowsDriveLetter(s string) bool {
	return len(s) == 2 && isASCIIAlpha(s[0]) && (s[1] == ':' || s[1] == '|')
}

func isASCIIAlpha(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

// parseHost is the WHATWG host parse for a special-scheme authority.
func parseHost(host string) (string, error) {
	if host == "" {
		return "", nil
	}
	if strings.HasPrefix(host, "[") {
		if !strings.HasSuffix(host, "]") || len(host) < 3 {
			return "", errInvalidURL
		}
		for _, c := range host[1 : len(host)-1] {
			if !(c == ':' || c == '.' || (c >= '0' && c <= '9') || (c|0x20 >= 'a' && c|0x20 <= 'f')) {
				return "", errInvalidURL
			}
		}
		return strings.ToLower(host), nil
	}
	decoded, err := percentDecode(host)
	if err != nil {
		return "", errInvalidURL
	}
	for _, c := range decoded {
		if c <= 0x20 || c == 0x7f || strings.ContainsRune("#%/:<>?@[\\]^|", c) {
			return "", errInvalidURL
		}
	}
	lowered := strings.ToLower(decoded)
	if lowered == "localhost" {
		return "", nil
	}
	return lowered, nil
}

// normalizePath percent-encodes the path percent-encode set and removes dot
// segments, as the WHATWG path state does for a `file:` URL.
func normalizePath(path string) string {
	var encoded strings.Builder
	for i := 0; i < len(path); i++ {
		c := path[i]
		if c < 0x21 || c > 0x7e || strings.IndexByte("\"#<>?`{}", c) >= 0 {
			encoded.WriteString("%" + strings.ToUpper(hex2(c)))
			continue
		}
		encoded.WriteByte(c)
	}
	segments := strings.Split(encoded.String()[1:], "/")
	out := []string{}
	for i, segment := range segments {
		last := i == len(segments)-1
		switch strings.ToLower(segment) {
		case "..", ".%2e", "%2e.", "%2e%2e":
			if len(out) > 0 && !(len(out) == 1 && isNormalizedDrive(out[0])) {
				out = out[:len(out)-1]
			}
			if last {
				out = append(out, "")
			}
		case ".", "%2e":
			if last {
				out = append(out, "")
			}
		default:
			if len(out) == 0 && isWindowsDriveLetter(segment) {
				segment = segment[:1] + ":"
			}
			out = append(out, segment)
		}
	}
	return "/" + strings.Join(out, "/")
}

func isNormalizedDrive(s string) bool { return len(s) == 2 && isASCIIAlpha(s[0]) && s[1] == ':' }

func hex2(c byte) string {
	const digits = "0123456789ABCDEF"
	return string([]byte{digits[c>>4], digits[c&15]})
}

// percentDecode is `decodeURIComponent`: malformed escapes and invalid UTF-8
// fail.
func percentDecode(s string) (string, error) {
	if !strings.Contains(s, "%") {
		return s, nil
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			out = append(out, s[i])
			continue
		}
		if i+2 >= len(s) || !isHex(s[i+1]) || !isHex(s[i+2]) {
			return "", errors.New("URI malformed")
		}
		out = append(out, unhex(s[i+1])<<4|unhex(s[i+2]))
		i += 2
	}
	if !utf8.Valid(out) {
		return "", errors.New("URI malformed")
	}
	return string(out), nil
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c|0x20 >= 'a' && c|0x20 <= 'f')
}

func unhex(c byte) byte {
	if c <= '9' {
		return c - '0'
	}
	return c | 0x20 - 'a' + 10
}

var encodedSlash = regexp.MustCompile(`(?i)%2f`)
var encodedSeparator = regexp.MustCompile(`(?i)%2f|%5c`)

// fileURLToPath is Node's `fileURLToPath(url, { windows })`.
func fileURLToPath(u *fileURL, windows bool) (string, error) {
	if u.protocol != "file:" {
		return "", errors.New("The URL must be of scheme file")
	}
	pathname := u.pathname
	if windows {
		if encodedSeparator.MatchString(pathname) {
			return "", errors.New("File URL path must not include encoded \\ or / characters")
		}
		pathname = strings.ReplaceAll(pathname, "/", `\`)
		decoded, err := percentDecode(pathname)
		if err != nil {
			return "", err
		}
		if u.hostname != "" {
			return `\\` + u.hostname + decoded, nil
		}
		if len(decoded) < 3 || !isASCIIAlpha(decoded[1]) || decoded[2] != ':' {
			return "", errors.New("File URL path must be absolute")
		}
		return decoded[1:], nil
	}
	if u.hostname != "" {
		return "", errors.New(`File URL host must be "localhost" or empty on linux`)
	}
	if encodedSlash.MatchString(pathname) {
		return "", errors.New("File URL path must not include encoded / characters")
	}
	return percentDecode(pathname)
}

// --- Node path ---------------------------------------------------------------

// normalizeString is Node's internal `normalizeString`.
func normalizeString(path string, allowAboveRoot bool, separator byte, isSep func(byte) bool) string {
	res := ""
	lastSegmentLength := 0
	lastSlash := -1
	dots := 0
	var code byte
	for i := 0; i <= len(path); i++ {
		if i < len(path) {
			code = path[i]
		} else if isSep(code) {
			break
		} else {
			code = '/'
		}
		if isSep(code) {
			if lastSlash == i-1 || dots == 1 {
				// NOOP
			} else if dots == 2 {
				if len(res) < 2 || lastSegmentLength != 2 || res[len(res)-1] != '.' || res[len(res)-2] != '.' {
					if len(res) > 2 {
						lastSlashIndex := strings.LastIndexByte(res, separator)
						if lastSlashIndex == -1 {
							res = ""
							lastSegmentLength = 0
						} else {
							res = res[:lastSlashIndex]
							lastSegmentLength = len(res) - 1 - strings.LastIndexByte(res, separator)
						}
						lastSlash = i
						dots = 0
						continue
					} else if len(res) != 0 {
						res = ""
						lastSegmentLength = 0
						lastSlash = i
						dots = 0
						continue
					}
				}
				if allowAboveRoot {
					if len(res) > 0 {
						res += string(separator) + ".."
					} else {
						res = ".."
					}
					lastSegmentLength = 2
				}
			} else {
				if len(res) > 0 {
					res += string(separator) + path[lastSlash+1:i]
				} else {
					res = path[lastSlash+1 : i]
				}
				lastSegmentLength = i - lastSlash - 1
			}
			lastSlash = i
			dots = 0
		} else if code == '.' && dots != -1 {
			dots++
		} else {
			dots = -1
		}
	}
	return res
}

func isPosixSep(c byte) bool { return c == '/' }
func isWinSep(c byte) bool   { return c == '/' || c == '\\' }

// posixResolve is `path.posix.resolve(p)` for an absolute p.
func posixResolve(p string) string {
	return "/" + normalizeString(p, false, '/', isPosixSep)
}

// posixRelative is `path.posix.relative(from, to)` for absolute paths.
func posixRelative(from, to string) string {
	if from == to {
		return ""
	}
	from, to = posixResolve(from), posixResolve(to)
	if from == to {
		return ""
	}
	fromStart, fromEnd := 1, len(from)
	fromLen := fromEnd - fromStart
	toStart := 1
	toLen := len(to) - toStart
	length := min(fromLen, toLen)
	lastCommonSep := -1
	i := 0
	for ; i < length; i++ {
		fromCode := from[fromStart+i]
		if fromCode != to[toStart+i] {
			break
		} else if fromCode == '/' {
			lastCommonSep = i
		}
	}
	if i == length {
		if toLen > length {
			if to[toStart+i] == '/' {
				return to[toStart+i+1:]
			}
			if i == 0 {
				return to[toStart+i:]
			}
		} else if fromLen > length {
			if from[fromStart+i] == '/' {
				lastCommonSep = i
			} else if i == 0 {
				lastCommonSep = 0
			}
		}
	}
	out := ""
	for i = fromStart + lastCommonSep + 1; i <= fromEnd; i++ {
		if i == fromEnd || from[i] == '/' {
			if out == "" {
				out = ".."
			} else {
				out += "/.."
			}
		}
	}
	return out + to[toStart+lastCommonSep:]
}

// lowerSameWidth is `toLowerCase` restricted to mappings that keep the
// UTF-8 width, so byte offsets stay aligned with the original string.
func lowerSameWidth(s string) string {
	return strings.Map(func(r rune) rune {
		lower := unicode.ToLower(r)
		if utf8.RuneLen(lower) != utf8.RuneLen(r) {
			return r
		}
		return lower
	}, s)
}

// win32IsAbsolute is `path.win32.isAbsolute`.
func win32IsAbsolute(p string) bool {
	if p == "" {
		return false
	}
	return isWinSep(p[0]) || (len(p) > 2 && isASCIIAlpha(p[0]) && p[1] == ':' && isWinSep(p[2]))
}

// win32Resolve is `path.win32.resolve(p)` for an absolute p.
func win32Resolve(p string) string {
	device := ""
	rootEnd := 0
	absolute := false
	n := len(p)
	if n == 1 {
		if isWinSep(p[0]) {
			rootEnd, absolute = 1, true
		}
	} else if n > 1 && isWinSep(p[0]) {
		absolute = true
		if isWinSep(p[1]) {
			j := 2
			last := j
			for j < n && !isWinSep(p[j]) {
				j++
			}
			if j < n && j != last {
				first := p[last:j]
				last = j
				for j < n && isWinSep(p[j]) {
					j++
				}
				if j < n && j != last {
					last = j
					for j < n && !isWinSep(p[j]) {
						j++
					}
					if j == n {
						device = `\\` + first + `\` + p[last:]
						rootEnd = j
					} else if j != last {
						device = `\\` + first + `\` + p[last:j]
						rootEnd = j
					}
				}
			}
		} else {
			rootEnd = 1
		}
		if rootEnd == 0 {
			rootEnd = 1
		}
	} else if n > 1 && isASCIIAlpha(p[0]) && p[1] == ':' {
		device = p[:2]
		rootEnd = 2
		if n > 2 && isWinSep(p[2]) {
			absolute = true
			rootEnd = 3
		}
	}
	tail := normalizeString(p[rootEnd:], !absolute, '\\', isWinSep)
	if absolute {
		return device + `\` + tail
	}
	if device+tail == "" {
		return "."
	}
	return device + tail
}

// win32Relative is `path.win32.relative(from, to)` for absolute paths.
func win32Relative(from, to string) string {
	if from == to {
		return ""
	}
	fromOrig, toOrig := win32Resolve(from), win32Resolve(to)
	if fromOrig == toOrig {
		return ""
	}
	from, to = lowerSameWidth(fromOrig), lowerSameWidth(toOrig)
	if from == to {
		return ""
	}
	fromStart := 0
	for fromStart < len(from) && from[fromStart] == '\\' {
		fromStart++
	}
	fromEnd := len(from)
	for fromEnd-1 > fromStart && from[fromEnd-1] == '\\' {
		fromEnd--
	}
	fromLen := fromEnd - fromStart
	toStart := 0
	for toStart < len(to) && to[toStart] == '\\' {
		toStart++
	}
	toEnd := len(to)
	for toEnd-1 > toStart && to[toEnd-1] == '\\' {
		toEnd--
	}
	toLen := toEnd - toStart
	length := min(fromLen, toLen)
	lastCommonSep := -1
	i := 0
	for ; i < length; i++ {
		fromCode := from[fromStart+i]
		if fromCode != to[toStart+i] {
			break
		} else if fromCode == '\\' {
			lastCommonSep = i
		}
	}
	if i != length {
		if lastCommonSep == -1 {
			return toOrig
		}
	} else {
		if toLen > length {
			if to[toStart+i] == '\\' {
				return toOrig[toStart+i+1:]
			}
			if i == 2 {
				return toOrig[toStart+i:]
			}
		}
		if fromLen > length {
			if from[fromStart+i] == '\\' {
				lastCommonSep = i
			} else if i == 2 {
				lastCommonSep = 3
			}
		}
		if lastCommonSep == -1 {
			lastCommonSep = 0
		}
	}
	out := ""
	for i = fromStart + lastCommonSep + 1; i <= fromEnd; i++ {
		if i == fromEnd || from[i] == '\\' {
			if out == "" {
				out = ".."
			} else {
				out += `\..`
			}
		}
	}
	toStart += lastCommonSep
	if out != "" {
		return out + toOrig[toStart:toEnd]
	}
	if toStart < len(toOrig) && toOrig[toStart] == '\\' {
		toStart++
	}
	return toOrig[toStart:toEnd]
}
