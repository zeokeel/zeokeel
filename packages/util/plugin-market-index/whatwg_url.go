// Go-only glue (no DSH counterpart): the WHATWG URL Standard
// (https://url.spec.whatwg.org/) parser, serializer, `origin`, the `pathname`
// and `search` setters, and `URLSearchParams`, as DSH's `new URL(...)`,
// `URL.canParse` and `url.searchParams` behave in Node. Go's net/url differs
// in host case folding, default ports, dot segments, percent-encoding and
// special-scheme slashes, all of which reach validated and canonical output
// here. IDNA uses golang.org/x/net/idna with the URL Standard's UTS #46 flags.

package pluginmarketindex

import (
	"fmt"
	"math/big"
	"net/netip"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/idna"
	"golang.org/x/text/unicode/bidi"
)

// whatwgURL is a parsed URL record.
type whatwgURL struct {
	scheme     string
	username   string
	password   string
	host       *string // serialized host; nil is null
	port       int     // -1 is null
	path       []string
	opaque     bool   // the path is an opaque path
	opaquePath string // when opaque
	query      *string
	fragment   *string
}

var specialSchemes = map[string]int{"ftp": 21, "file": -1, "http": 80, "https": 443, "ws": 80, "wss": 443}

func (u *whatwgURL) special() bool {
	_, ok := specialSchemes[u.scheme]
	return ok
}

func (u *whatwgURL) clone() *whatwgURL {
	c := *u
	c.path = append([]string(nil), u.path...)
	return &c
}

// canParseURL is `URL.canParse(input, base)`; base may be "".
func canParseURL(input, base string) bool {
	_, ok := newURL(input, base)
	return ok
}

// newURL is `new URL(input, base)`; base "" means none. ok=false is a
// TypeError.
func newURL(input, base string) (*whatwgURL, bool) {
	var baseURL *whatwgURL
	if base != "" {
		parsed, ok := parseBasicURL(base, nil, nil, stateNone)
		if !ok {
			return nil, false
		}
		baseURL = parsed
	}
	return parseBasicURL(input, baseURL, nil, stateNone)
}

type parseState int

const (
	stateNone parseState = iota
	stateSchemeStart
	stateScheme
	stateNoScheme
	stateSpecialRelativeOrAuthority
	statePathOrAuthority
	stateRelative
	stateRelativeSlash
	stateSpecialAuthoritySlashes
	stateSpecialAuthorityIgnoreSlashes
	stateAuthority
	stateHost
	statePort
	stateFile
	stateFileSlash
	stateFileHost
	statePathStart
	statePath
	stateOpaquePath
	stateQuery
	stateFragment
)

const eof = rune(-1)

func isASCIIAlpha(c rune) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
func isASCIIDigit(c rune) bool { return c >= '0' && c <= '9' }
func isASCIIHex(c rune) bool {
	return isASCIIDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func asciiLower(c rune) rune {
	if c >= 'A' && c <= 'Z' {
		return c + 32
	}
	return c
}

// Percent-encode sets.
func inC0ControlSet(c rune) bool { return c < 0x20 || c > 0x7e }
func inFragmentSet(c rune) bool {
	return inC0ControlSet(c) || c == ' ' || c == '"' || c == '<' || c == '>' || c == '`'
}
func inQuerySet(c rune) bool {
	return inC0ControlSet(c) || c == ' ' || c == '"' || c == '#' || c == '<' || c == '>'
}
func inSpecialQuerySet(c rune) bool { return inQuerySet(c) || c == '\'' }
func inPathSet(c rune) bool {
	return inQuerySet(c) || c == '?' || c == '^' || c == '`' || c == '{' || c == '}'
}
func inUserinfoSet(c rune) bool {
	return inPathSet(c) || c == '/' || c == ':' || c == ';' || c == '=' || c == '@' || (c >= '[' && c <= ']') || c == '|'
}

func percentEncode(c rune, set func(rune) bool) string {
	if !set(c) {
		return string(c)
	}
	var buf [4]byte
	n := utf8.EncodeRune(buf[:], c)
	var b strings.Builder
	for _, x := range buf[:n] {
		fmt.Fprintf(&b, "%%%02X", x)
	}
	return b.String()
}

func percentEncodeString(s string, set func(rune) bool) string {
	var b strings.Builder
	for _, c := range s {
		b.WriteString(percentEncode(c, set))
	}
	return b.String()
}

// percentDecode is the lenient byte-level percent-decoder.
func percentDecode(s string) []byte {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && isASCIIHex(rune(s[i+1])) && isASCIIHex(rune(s[i+2])) {
			v, _ := strconv.ParseUint(s[i+1:i+3], 16, 8)
			out = append(out, byte(v))
			i += 2
			continue
		}
		out = append(out, s[i])
	}
	return out
}

// utf8DecodeWithoutBOM decodes UTF-8 replacing invalid bytes with U+FFFD.
func utf8DecodeWithoutBOM(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		sb.WriteRune(r)
		b = b[size:]
	}
	return sb.String()
}

func isWindowsDriveLetter(s []rune, normalizedOnly bool) bool {
	if len(s) != 2 || !isASCIIAlpha(s[0]) {
		return false
	}
	return s[1] == ':' || (!normalizedOnly && s[1] == '|')
}

func startsWithWindowsDriveLetter(rest []rune) bool {
	if len(rest) < 2 || !isWindowsDriveLetter(rest[:2], false) {
		return false
	}
	if len(rest) == 2 {
		return true
	}
	switch rest[2] {
	case '/', '\\', '?', '#':
		return true
	}
	return false
}

func (u *whatwgURL) shortenPath() {
	if u.scheme == "file" && len(u.path) == 1 && isWindowsDriveLetter([]rune(u.path[0]), true) {
		return
	}
	if len(u.path) > 0 {
		u.path = u.path[:len(u.path)-1]
	}
}

func isSingleDot(s string) bool { return s == "." || strings.EqualFold(s, "%2e") }
func isDoubleDot(s string) bool {
	switch strings.ToLower(s) {
	case "..", ".%2e", "%2e.", "%2e%2e":
		return true
	}
	return false
}

// parseBasicURL is the basic URL parser. With a state override it updates url
// in place (only statePathStart is used, by the pathname setter).
func parseBasicURL(input string, base, url *whatwgURL, override parseState) (*whatwgURL, bool) {
	if url == nil {
		url = &whatwgURL{port: -1}
		input = strings.TrimFunc(input, func(r rune) bool { return r <= 0x20 })
	}
	input = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, input)
	runes := []rune(input)
	state := stateSchemeStart
	if override != stateNone {
		state = override
	}
	var buffer []rune
	atSignSeen, insideBrackets, passwordTokenSeen := false, false, false
	remainingStartsWith := func(pointer int, s string) bool {
		rest := runes[min(pointer+1, len(runes)):]
		return strings.HasPrefix(string(rest), s)
	}
	for pointer := 0; ; pointer++ {
		c := eof
		if pointer < len(runes) {
			c = runes[pointer]
		}
		switch state {
		case stateSchemeStart:
			if isASCIIAlpha(c) {
				buffer = append(buffer, asciiLower(c))
				state = stateScheme
			} else {
				state = stateNoScheme
				pointer--
			}
		case stateScheme:
			if isASCIIAlpha(c) || isASCIIDigit(c) || c == '+' || c == '-' || c == '.' {
				buffer = append(buffer, asciiLower(c))
			} else if c == ':' {
				url.scheme = string(buffer)
				buffer = nil
				switch {
				case url.scheme == "file":
					state = stateFile
				case url.special() && base != nil && base.scheme == url.scheme:
					state = stateSpecialRelativeOrAuthority
				case url.special():
					state = stateSpecialAuthoritySlashes
				case remainingStartsWith(pointer, "/"):
					state = statePathOrAuthority
					pointer++
				default:
					url.opaque = true
					url.opaquePath = ""
					state = stateOpaquePath
				}
			} else {
				buffer = nil
				state = stateNoScheme
				pointer = -1
			}
		case stateNoScheme:
			if base == nil || (base.opaque && c != '#') {
				return nil, false
			}
			if base.opaque && c == '#' {
				url.scheme = base.scheme
				url.opaque, url.opaquePath = true, base.opaquePath
				url.query = base.query
				empty := ""
				url.fragment = &empty
				state = stateFragment
			} else if base.scheme != "file" {
				state = stateRelative
				pointer--
			} else {
				state = stateFile
				pointer--
			}
		case stateSpecialRelativeOrAuthority:
			if c == '/' && remainingStartsWith(pointer, "/") {
				state = stateSpecialAuthorityIgnoreSlashes
				pointer++
			} else {
				state = stateRelative
				pointer--
			}
		case statePathOrAuthority:
			if c == '/' {
				state = stateAuthority
			} else {
				state = statePath
				pointer--
			}
		case stateRelative:
			url.scheme = base.scheme
			if c == '/' || (url.special() && c == '\\') {
				state = stateRelativeSlash
			} else {
				url.username, url.password, url.host, url.port = base.username, base.password, base.host, base.port
				url.path = append([]string(nil), base.path...)
				url.query = base.query
				if c == '?' {
					empty := ""
					url.query = &empty
					state = stateQuery
				} else if c == '#' {
					empty := ""
					url.fragment = &empty
					state = stateFragment
				} else if c != eof {
					url.query = nil
					url.shortenPath()
					state = statePath
					pointer--
				}
			}
		case stateRelativeSlash:
			if url.special() && (c == '/' || c == '\\') {
				state = stateSpecialAuthorityIgnoreSlashes
			} else if c == '/' {
				state = stateAuthority
			} else {
				url.username, url.password, url.host, url.port = base.username, base.password, base.host, base.port
				state = statePath
				pointer--
			}
		case stateSpecialAuthoritySlashes:
			if c == '/' && remainingStartsWith(pointer, "/") {
				state = stateSpecialAuthorityIgnoreSlashes
				pointer++
			} else {
				state = stateSpecialAuthorityIgnoreSlashes
				pointer--
			}
		case stateSpecialAuthorityIgnoreSlashes:
			if c != '/' && c != '\\' {
				state = stateAuthority
				pointer--
			}
		case stateAuthority:
			if c == '@' {
				if atSignSeen {
					buffer = append([]rune("%40"), buffer...)
				}
				atSignSeen = true
				for _, cp := range buffer {
					if cp == ':' && !passwordTokenSeen {
						passwordTokenSeen = true
						continue
					}
					encoded := percentEncode(cp, inUserinfoSet)
					if passwordTokenSeen {
						url.password += encoded
					} else {
						url.username += encoded
					}
				}
				buffer = nil
			} else if c == eof || c == '/' || c == '?' || c == '#' || (url.special() && c == '\\') {
				if atSignSeen && len(buffer) == 0 {
					return nil, false
				}
				pointer -= len(buffer) + 1
				buffer = nil
				state = stateHost
			} else {
				buffer = append(buffer, c)
			}
		case stateHost:
			if c == ':' && !insideBrackets {
				if len(buffer) == 0 {
					return nil, false
				}
				host, ok := parseHost(string(buffer), !url.special())
				if !ok {
					return nil, false
				}
				url.host = &host
				buffer = nil
				state = statePort
			} else if c == eof || c == '/' || c == '?' || c == '#' || (url.special() && c == '\\') {
				pointer--
				if url.special() && len(buffer) == 0 {
					return nil, false
				}
				host, ok := parseHost(string(buffer), !url.special())
				if !ok {
					return nil, false
				}
				url.host = &host
				buffer = nil
				state = statePathStart
			} else {
				if c == '[' {
					insideBrackets = true
				}
				if c == ']' {
					insideBrackets = false
				}
				buffer = append(buffer, c)
			}
		case statePort:
			if isASCIIDigit(c) {
				buffer = append(buffer, c)
			} else if c == eof || c == '/' || c == '?' || c == '#' || (url.special() && c == '\\') {
				if len(buffer) != 0 {
					port := 0
					for _, d := range buffer {
						port = port*10 + int(d-'0')
						if port > 65535 {
							return nil, false
						}
					}
					if def, ok := specialSchemes[url.scheme]; ok && def == port {
						url.port = -1
					} else {
						url.port = port
					}
					buffer = nil
				}
				state = statePathStart
				pointer--
			} else {
				return nil, false
			}
		case stateFile:
			url.scheme = "file"
			empty := ""
			url.host = &empty
			if c == '/' || c == '\\' {
				state = stateFileSlash
			} else if base != nil && base.scheme == "file" {
				url.host = base.host
				url.path = append([]string(nil), base.path...)
				url.query = base.query
				if c == '?' {
					q := ""
					url.query = &q
					state = stateQuery
				} else if c == '#' {
					f := ""
					url.fragment = &f
					state = stateFragment
				} else if c != eof {
					url.query = nil
					if !startsWithWindowsDriveLetter(runes[pointer:]) {
						url.shortenPath()
					} else {
						url.path = nil
					}
					state = statePath
					pointer--
				}
			} else {
				state = statePath
				pointer--
			}
		case stateFileSlash:
			if c == '/' || c == '\\' {
				state = stateFileHost
			} else {
				if base != nil && base.scheme == "file" {
					url.host = base.host
					if !startsWithWindowsDriveLetter(runes[min(pointer, len(runes)):]) && len(base.path) > 0 &&
						isWindowsDriveLetter([]rune(base.path[0]), true) {
						url.path = append(url.path, base.path[0])
					}
				}
				state = statePath
				pointer--
			}
		case stateFileHost:
			if c == eof || c == '/' || c == '\\' || c == '?' || c == '#' {
				pointer--
				if isWindowsDriveLetter(buffer, false) {
					state = statePath
				} else if len(buffer) == 0 {
					empty := ""
					url.host = &empty
					state = statePathStart
				} else {
					host, ok := parseHost(string(buffer), !url.special())
					if !ok {
						return nil, false
					}
					if host == "localhost" {
						host = ""
					}
					url.host = &host
					buffer = nil
					state = statePathStart
				}
			} else {
				buffer = append(buffer, c)
			}
		case statePathStart:
			if url.special() {
				state = statePath
				if c != '/' && c != '\\' {
					pointer--
				}
			} else if override == stateNone && c == '?' {
				q := ""
				url.query = &q
				state = stateQuery
			} else if override == stateNone && c == '#' {
				f := ""
				url.fragment = &f
				state = stateFragment
			} else if c != eof {
				state = statePath
				if c != '/' {
					pointer--
				}
			} else if override != stateNone && url.host == nil {
				url.path = append(url.path, "")
			}
		case statePath:
			slash := c == '/' || (url.special() && c == '\\')
			if c == eof || slash || (override == stateNone && (c == '?' || c == '#')) {
				segment := string(buffer)
				if isDoubleDot(segment) {
					url.shortenPath()
					if !slash {
						url.path = append(url.path, "")
					}
				} else if isSingleDot(segment) && !slash {
					url.path = append(url.path, "")
				} else if !isSingleDot(segment) {
					if url.scheme == "file" && len(url.path) == 0 && isWindowsDriveLetter(buffer, false) {
						buffer[1] = ':'
						segment = string(buffer)
					}
					url.path = append(url.path, segment)
				}
				buffer = nil
				if c == '?' {
					q := ""
					url.query = &q
					state = stateQuery
				}
				if c == '#' {
					f := ""
					url.fragment = &f
					state = stateFragment
				}
			} else {
				buffer = append(buffer, []rune(percentEncode(c, inPathSet))...)
			}
		case stateOpaquePath:
			if c == '?' {
				q := ""
				url.query = &q
				state = stateQuery
			} else if c == '#' {
				f := ""
				url.fragment = &f
				state = stateFragment
			} else if c != eof {
				url.opaquePath += percentEncode(c, inC0ControlSet)
			}
		case stateQuery:
			if (override == stateNone && c == '#') || c == eof {
				set := inQuerySet
				if url.special() {
					set = inSpecialQuerySet
				}
				q := ""
				if url.query != nil {
					q = *url.query
				}
				q += percentEncodeString(string(buffer), set)
				url.query = &q
				buffer = nil
				if c == '#' {
					f := ""
					url.fragment = &f
					state = stateFragment
				}
			} else {
				buffer = append(buffer, c)
			}
		case stateFragment:
			if c != eof {
				f := *url.fragment + percentEncode(c, inFragmentSet)
				url.fragment = &f
			}
		}
		// The run ends once pointer points at EOF.
		if pointer >= len(runes) {
			break
		}
	}
	return url, true
}

// href is the URL serializer.
func (u *whatwgURL) href() string {
	return u.serialize(false)
}

func (u *whatwgURL) serialize(excludeFragment bool) string {
	var b strings.Builder
	b.WriteString(u.scheme)
	b.WriteByte(':')
	if u.host != nil {
		b.WriteString("//")
		if u.username != "" || u.password != "" {
			b.WriteString(u.username)
			if u.password != "" {
				b.WriteByte(':')
				b.WriteString(u.password)
			}
			b.WriteByte('@')
		}
		b.WriteString(*u.host)
		if u.port != -1 {
			b.WriteByte(':')
			b.WriteString(strconv.Itoa(u.port))
		}
	} else if !u.opaque && len(u.path) > 1 && u.path[0] == "" {
		b.WriteString("/.")
	}
	b.WriteString(u.pathname())
	if u.query != nil {
		b.WriteByte('?')
		b.WriteString(*u.query)
	}
	if !excludeFragment && u.fragment != nil {
		b.WriteByte('#')
		b.WriteString(*u.fragment)
	}
	return b.String()
}

// pathname is the `pathname` getter (the path serializer).
func (u *whatwgURL) pathname() string {
	if u.opaque {
		return u.opaquePath
	}
	var b strings.Builder
	for _, segment := range u.path {
		b.WriteByte('/')
		b.WriteString(segment)
	}
	return b.String()
}

func (u *whatwgURL) protocol() string { return u.scheme + ":" }

// URLProtocol is `new URL(input).protocol` for an input `URL.canParse`
// accepts; ok is false when it does not.
func URLProtocol(input string) (protocol string, ok bool) {
	url, ok := newURL(input, "")
	if !ok {
		return "", false
	}
	return url.protocol(), true
}

func (u *whatwgURL) hostname() string {
	if u.host == nil {
		return ""
	}
	return *u.host
}

// hostWithPort is the `host` getter.
func (u *whatwgURL) hostWithPort() string {
	if u.host == nil {
		return ""
	}
	if u.port == -1 {
		return *u.host
	}
	return *u.host + ":" + strconv.Itoa(u.port)
}

// origin is the `origin` getter: scheme://host[:port] for http(s), ws(s)
// and ftp, "null" for every other URL (file URLs have an opaque origin).
func (u *whatwgURL) origin() string {
	switch u.scheme {
	case "blob":
		if inner, ok := newURL(u.pathname(), ""); ok && (inner.scheme == "http" || inner.scheme == "https") {
			return inner.origin()
		}
		return "null"
	case "ftp", "http", "https", "ws", "wss":
		return u.scheme + "://" + u.hostWithPort()
	}
	return "null"
}

// setPathname is the `pathname` setter.
func (u *whatwgURL) setPathname(value string) {
	if u.opaque {
		return
	}
	u.path = nil
	parseBasicURL(value, nil, u, statePathStart)
}

// setSearch is the `search` setter.
func (u *whatwgURL) setSearch(value string) {
	if value == "" {
		u.query = nil
		return
	}
	value = strings.TrimPrefix(value, "?")
	q := ""
	u.query = &q
	parseBasicURL(value, nil, u, stateQuery)
}

// searchParam is one URLSearchParams entry.
type searchParam struct{ name, value string }

// searchParams is `url.searchParams` read from the current query.
func (u *whatwgURL) searchParams() []searchParam {
	if u.query == nil {
		return nil
	}
	var list []searchParam
	for _, sequence := range strings.Split(*u.query, "&") {
		if sequence == "" {
			continue
		}
		name, value, _ := strings.Cut(sequence, "=")
		name = strings.ReplaceAll(name, "+", " ")
		value = strings.ReplaceAll(value, "+", " ")
		list = append(list, searchParam{
			name:  utf8DecodeWithoutBOM(percentDecode(name)),
			value: utf8DecodeWithoutBOM(percentDecode(value)),
		})
	}
	return list
}

// searchGet is `searchParams.get(name)`.
func (u *whatwgURL) searchGet(name string) (string, bool) {
	for _, entry := range u.searchParams() {
		if entry.name == name {
			return entry.value, true
		}
	}
	return "", false
}

// searchGetAll is `searchParams.getAll(name)`.
func (u *whatwgURL) searchGetAll(name string) []string {
	var values []string
	for _, entry := range u.searchParams() {
		if entry.name == name {
			values = append(values, entry.value)
		}
	}
	return values
}

// searchSet is `searchParams.set(name, value)`, which re-serializes the query.
func (u *whatwgURL) searchSet(name, value string) {
	list := u.searchParams()
	found := false
	out := list[:0]
	for _, entry := range list {
		if entry.name == name {
			if found {
				continue
			}
			found = true
			entry.value = value
		}
		out = append(out, entry)
	}
	if !found {
		out = append(out, searchParam{name: name, value: value})
	}
	serialized := serializeForm(out)
	if serialized == "" {
		u.query = nil
	} else {
		u.query = &serialized
	}
}

// serializeForm is the application/x-www-form-urlencoded serializer.
func serializeForm(list []searchParam) string {
	encode := func(s string) string {
		var b strings.Builder
		for i := 0; i < len(s); i++ {
			c := s[i]
			switch {
			case c == ' ':
				b.WriteByte('+')
			case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '*' || c == '-' || c == '.' || c == '_':
				b.WriteByte(c)
			default:
				fmt.Fprintf(&b, "%%%02X", c)
			}
		}
		return b.String()
	}
	parts := make([]string, len(list))
	for i, entry := range list {
		parts[i] = encode(entry.name) + "=" + encode(entry.value)
	}
	return strings.Join(parts, "&")
}

const forbiddenHostCodePoints = "\x00\t\n\r #/:<>?@[\\]^|"

// parseHost is the host parser.
func parseHost(input string, isOpaque bool) (string, bool) {
	if strings.HasPrefix(input, "[") {
		if !strings.HasSuffix(input, "]") {
			return "", false
		}
		return parseIPv6(input[1 : len(input)-1])
	}
	if isOpaque {
		if strings.ContainsAny(input, forbiddenHostCodePoints) {
			return "", false
		}
		return percentEncodeString(input, inC0ControlSet), true
	}
	domain := utf8DecodeWithoutBOM(percentDecode(input))
	ascii, ok := domainToASCII(domain)
	if !ok {
		return "", false
	}
	for i := 0; i < len(ascii); i++ {
		c := ascii[i]
		if c < 0x20 || c == 0x7f || c == '%' || strings.IndexByte(forbiddenHostCodePoints, c) != -1 {
			return "", false
		}
	}
	if endsInNumber(ascii) {
		return parseIPv4(ascii)
	}
	return ascii, true
}

// whatwgIDNA is UTS #46 ToASCII with the URL Standard's flags:
// CheckHyphens=false, CheckJoiners=true, UseSTD3ASCIIRules=false,
// Transitional_Processing=false, VerifyDnsLength=false. CheckBidi is
// adaBidiValid, matching Node's URL (ada) rather than x/net's RFC 5893 rule.
var whatwgIDNA = idna.New(
	idna.MapForLookup(),
	idna.Transitional(false),
	idna.StrictDomainName(false),
	idna.CheckHyphens(false),
	idna.CheckJoiners(true),
	idna.VerifyDNSLength(false),
)

// domainToASCII is the URL Standard's "domain to ASCII" with beStrict false:
// an ASCII domain without "xn--" labels is only lowercased; anything else
// goes through UTS #46, and an error or empty result is a failure.
func domainToASCII(domain string) (string, bool) {
	fast := true
	for i := 0; i < len(domain); i++ {
		if domain[i] >= 0x80 {
			fast = false
			break
		}
	}
	if fast {
		for _, label := range strings.Split(domain, ".") {
			if len(label) >= 4 && strings.EqualFold(label[:4], "xn--") {
				fast = false
				break
			}
		}
	}
	if fast {
		ascii := strings.ToLower(domain)
		return ascii, ascii != ""
	}
	ascii, err := whatwgIDNA.ToASCII(domain)
	if err != nil || ascii == "" {
		return "", false
	}
	if strings.Contains("."+ascii+".", "..") && hasEmptyPunycodeLabel(domain) {
		return "", false
	}
	if !adaBidiValid(ascii) {
		return "", false
	}
	return ascii, true
}

// adaBidiValid is the Bidi check Node's URL (ada) applies, verified against
// Node: a label whose first code point is R or AL must satisfy RFC 5893
// rules 2–4 (allowed classes, R/AL/EN/AN at the end before trailing NSM, not
// both EN and AN); other labels are not checked.
func adaBidiValid(ascii string) bool {
	for _, label := range strings.Split(ascii, ".") {
		if !strings.HasPrefix(label, "xn--") {
			continue // ASCII labels are L/EN/ES/… only and never RTL
		}
		u, err := idna.Punycode.ToUnicode(label)
		if err != nil || u == "" {
			return false
		}
		runes := []rune(u)
		if first := bidiClass(runes[0]); first != bidi.R && first != bidi.AL {
			continue
		}
		hasEN, hasAN := false, false
		last := bidi.NSM
		for _, r := range runes {
			switch c := bidiClass(r); c {
			case bidi.R, bidi.AL, bidi.AN, bidi.EN, bidi.ES, bidi.CS, bidi.ET, bidi.ON, bidi.BN, bidi.NSM:
				hasEN = hasEN || c == bidi.EN
				hasAN = hasAN || c == bidi.AN
				if c != bidi.NSM {
					last = c
				}
			default:
				return false
			}
		}
		if hasEN && hasAN {
			return false
		}
		if last != bidi.R && last != bidi.AL && last != bidi.EN && last != bidi.AN {
			return false
		}
	}
	return true
}

func bidiClass(r rune) bidi.Class {
	p, _ := bidi.LookupRune(r)
	return p.Class()
}

// idnaMapOnly is the UTS #46 mapping step without validation.
var idnaMapOnly = idna.New(
	idna.MapForLookup(),
	idna.Transitional(false),
	idna.StrictDomainName(false),
	idna.ValidateLabels(false),
)

// hasEmptyPunycodeLabel reports a label that maps to exactly "xn--". UTS #46
// records an error for an empty decoded A-label, which x/net/idna accepts.
// Each label is mapped behind a fixed "a" so that the mapping does not decode
// it as Punycode.
func hasEmptyPunycodeLabel(domain string) bool {
	labels := strings.FieldsFunc(domain, func(r rune) bool {
		return r == '.' || r == '\u3002' || r == '\uff0e' || r == '\uff61'
	})
	for _, label := range labels {
		if mapped, _ := idnaMapOnly.ToUnicode("a" + label); mapped == "axn--" {
			return true
		}
	}
	return false
}

func endsInNumber(domain string) bool {
	parts := strings.Split(domain, ".")
	if parts[len(parts)-1] == "" {
		if len(parts) == 1 {
			return false
		}
		parts = parts[:len(parts)-1]
	}
	last := parts[len(parts)-1]
	if last != "" && strings.Trim(last, "0123456789") == "" {
		return true
	}
	if len(last) >= 2 && (last[:2] == "0x" || last[:2] == "0X") {
		return strings.Trim(strings.ToLower(last[2:]), "0123456789abcdef") == ""
	}
	return false
}

func parseIPv4(domain string) (string, bool) {
	parts := strings.Split(domain, ".")
	if parts[len(parts)-1] == "" && len(parts) > 1 {
		parts = parts[:len(parts)-1]
	}
	if len(parts) > 4 {
		return "", false
	}
	numbers := make([]*big.Int, len(parts))
	for i, part := range parts {
		if part == "" {
			return "", false
		}
		radix := 10
		if len(part) >= 2 && (part[:2] == "0x" || part[:2] == "0X") {
			radix, part = 16, part[2:]
		} else if len(part) >= 2 && part[0] == '0' {
			radix, part = 8, part[1:]
		}
		n := new(big.Int)
		if part != "" {
			if _, ok := n.SetString(part, radix); !ok {
				return "", false
			}
		}
		numbers[i] = n
	}
	limit := big.NewInt(255)
	for _, n := range numbers[:len(numbers)-1] {
		if n.Cmp(limit) > 0 {
			return "", false
		}
	}
	last := numbers[len(numbers)-1]
	max := new(big.Int).Exp(big.NewInt(256), big.NewInt(int64(5-len(numbers))), nil)
	if last.Cmp(max) >= 0 {
		return "", false
	}
	ipv4 := new(big.Int).Set(last)
	for i, n := range numbers[:len(numbers)-1] {
		ipv4.Add(ipv4, new(big.Int).Lsh(n, uint(8*(3-i))))
	}
	value := ipv4.Uint64()
	return fmt.Sprintf("%d.%d.%d.%d", value>>24&0xff, value>>16&0xff, value>>8&0xff, value&0xff), true
}

func parseIPv6(input string) (string, bool) {
	if input == "" || strings.ContainsAny(input, "%[]") {
		return "", false
	}
	addr, err := netip.ParseAddr(input)
	if err != nil || !addr.Is6() {
		return "", false
	}
	bytes := addr.As16()
	var pieces [8]uint16
	for i := range pieces {
		pieces[i] = uint16(bytes[2*i])<<8 | uint16(bytes[2*i+1])
	}
	// Compress the first longest run of two or more zero pieces.
	bestStart, bestLen := -1, 1
	for i := 0; i < 8; {
		if pieces[i] != 0 {
			i++
			continue
		}
		j := i
		for j < 8 && pieces[j] == 0 {
			j++
		}
		if j-i > bestLen {
			bestStart, bestLen = i, j-i
		}
		i = j
	}
	var b strings.Builder
	b.WriteByte('[')
	for i := 0; i < 8; i++ {
		if i == bestStart {
			if i == 0 {
				b.WriteString("::")
			} else {
				b.WriteByte(':')
			}
			i += bestLen - 1
			continue
		}
		b.WriteString(strconv.FormatUint(uint64(pieces[i]), 16))
		if i != 7 {
			b.WriteByte(':')
		}
	}
	b.WriteByte(']')
	return b.String(), true
}
