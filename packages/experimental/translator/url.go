// Go-only helper (no DSH file): the WHATWG URL and URLSearchParams behaviour
// provider.ts and index.ts rely on (`new URL(value).href`,
// `searchParams.delete/set`). Go's net/url sorts query keys and does not
// re-serialize with the application/x-www-form-urlencoded serializer, and the
// stored recipe hashes the exact href, so the query list is kept ordered here.

package translator

import (
	"errors"
	"net"
	"net/url"
	"strings"
	"unicode/utf8"
)

// errEndpoint is the DSH config validation message.
var errEndpoint = errors.New("Translation endpoint must be an HTTP(S) URL without credentials or a fragment")

// queryPair is one URLSearchParams entry.
type queryPair struct{ name, value string }

// endpointURL is a parsed absolute HTTP(S) URL with an ordered query list.
type endpointURL struct {
	// base is the href without query and fragment.
	base string
	// query is the parsed list; nil with hasQuery false when the URL has no query.
	query    []queryPair
	rawQuery string
	hasQuery bool
	// mutated records a URLSearchParams update (the query is re-serialized).
	mutated bool
	// fragment is the raw fragment including '#', or "".
	fragment string
	// credentials records a username or password.
	credentials bool
}

// parseEndpoint parses an absolute http(s) URL, normalizing the scheme and
// host the way WHATWG `href` does for these special schemes.
func parseEndpoint(value string) (*endpointURL, error) {
	trimmed := strings.TrimFunc(value, func(r rune) bool { return r <= 0x20 })
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Opaque != "" {
		return nil, errors.New("Invalid URL")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		if scheme == "" {
			return nil, errors.New("Invalid URL")
		}
		return &endpointURL{base: trimmed}, errEndpoint
	}
	if parsed.Host == "" {
		return nil, errors.New("Invalid URL")
	}
	host := strings.ToLower(parsed.Hostname())
	port := parsed.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	authority := host
	if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	}
	if port != "" {
		authority = net.JoinHostPort(host, port)
	}
	userinfo := ""
	if parsed.User != nil {
		userinfo = parsed.User.String() + "@"
	}
	path := parsed.EscapedPath()
	if path == "" {
		path = "/"
	}
	out := &endpointURL{base: scheme + "://" + userinfo + authority + path, credentials: parsed.User != nil}
	if strings.Contains(trimmed, "?") {
		out.hasQuery = true
		out.rawQuery = parsed.RawQuery
		out.query = parseQuery(parsed.RawQuery)
	}
	if index := strings.Index(trimmed, "#"); index >= 0 {
		out.fragment = trimmed[index:]
	}
	return out, nil
}

// href serializes the URL (WHATWG `href`).
func (u *endpointURL) href() string {
	out := u.base
	if u.mutated {
		if serialized := serializeQuery(u.query); serialized != "" {
			out += "?" + serialized
		}
	} else if u.hasQuery {
		out += "?" + u.rawQuery
	}
	return out + u.fragment
}

// delete is URLSearchParams.delete(name).
func (u *endpointURL) delete(name string) {
	kept := u.query[:0:0]
	for _, pair := range u.query {
		if pair.name != name {
			kept = append(kept, pair)
		}
	}
	u.query = kept
	u.mutated = true
}

// set is URLSearchParams.set(name, value).
func (u *endpointURL) set(name, value string) {
	out := make([]queryPair, 0, len(u.query)+1)
	found := false
	for _, pair := range u.query {
		if pair.name != name {
			out = append(out, pair)
			continue
		}
		if !found {
			out = append(out, queryPair{name, value})
			found = true
		}
	}
	if !found {
		out = append(out, queryPair{name, value})
	}
	u.query = out
	u.mutated = true
}

// parseQuery is the application/x-www-form-urlencoded parser.
func parseQuery(raw string) []queryPair {
	out := []queryPair{}
	for _, sequence := range strings.Split(raw, "&") {
		if sequence == "" {
			continue
		}
		name, value, _ := strings.Cut(sequence, "=")
		out = append(out, queryPair{decodeComponent(name), decodeComponent(value)})
	}
	return out
}

func decodeComponent(text string) string {
	bytes := []byte(strings.ReplaceAll(text, "+", " "))
	out := make([]byte, 0, len(bytes))
	for i := 0; i < len(bytes); i++ {
		if bytes[i] == '%' && i+2 < len(bytes) && isHex(bytes[i+1]) && isHex(bytes[i+2]) {
			out = append(out, unhex(bytes[i+1])<<4|unhex(bytes[i+2]))
			i += 2
			continue
		}
		out = append(out, bytes[i])
	}
	if utf8.Valid(out) {
		return string(out)
	}
	return strings.ToValidUTF8(string(out), "�")
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func unhex(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}

// serializeQuery is the application/x-www-form-urlencoded serializer.
func serializeQuery(pairs []queryPair) string {
	parts := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		parts = append(parts, encodeComponent(pair.name)+"="+encodeComponent(pair.value))
	}
	return strings.Join(parts, "&")
}

func encodeComponent(text string) string {
	const upper = "0123456789ABCDEF"
	var out strings.Builder
	for _, c := range []byte(strings.ToValidUTF8(text, "�")) {
		switch {
		case c == ' ':
			out.WriteByte('+')
		case c == '*' || c == '-' || c == '.' || c == '_' ||
			(c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z'):
			out.WriteByte(c)
		default:
			out.WriteByte('%')
			out.WriteByte(upper[c>>4])
			out.WriteByte(upper[c&15])
		}
	}
	return out.String()
}

// validateEndpoint is DSH `endpoint(value)`: an HTTP(S) URL without
// credentials or a fragment, normalized to its href.
func validateEndpoint(value string) (string, error) {
	parsed, err := parseEndpoint(value)
	if err != nil {
		return "", err
	}
	// WHATWG `hash` is "" for a lone '#'.
	if parsed.credentials || len(parsed.fragment) > 1 {
		return "", errEndpoint
	}
	return parsed.href(), nil
}
