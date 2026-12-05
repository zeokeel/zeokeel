// Go-only stand-in for the WHATWG URLSearchParams operations index.ts uses
// (`get`, `getAll().length`, `set`, and serialization), which keep pair order
// where net/url's Values would sort them.

package deepseekaccount

import (
	"fmt"
	"net/url"
	"strings"
)

type searchPair struct{ name, value string }

type searchParams []searchPair

// formDecode is the application/x-www-form-urlencoded byte decoding: `+` is
// a space, then lenient percent-decoding.
func formDecode(value string) string {
	value = strings.ReplaceAll(value, "+", " ")
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] == '%' && i+2 < len(value) && isHex(value[i+1]) && isHex(value[i+2]) {
			decoded, _ := url.PathUnescape(value[i : i+3])
			b.WriteString(decoded)
			i += 2
			continue
		}
		b.WriteByte(value[i])
	}
	return strings.ToValidUTF8(b.String(), "�")
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func parseSearchParams(query string) searchParams {
	var out searchParams
	for _, sequence := range strings.Split(query, "&") {
		if sequence == "" {
			continue
		}
		name, value, _ := strings.Cut(sequence, "=")
		out = append(out, searchPair{formDecode(name), formDecode(value)})
	}
	return out
}

func (p searchParams) get(name string) (string, bool) {
	for _, pair := range p {
		if pair.name == name {
			return pair.value, true
		}
	}
	return "", false
}

func (p searchParams) count(name string) int {
	n := 0
	for _, pair := range p {
		if pair.name == name {
			n++
		}
	}
	return n
}

// set replaces the first pair named name and removes the others, or appends.
func (p *searchParams) set(name, value string) {
	out := (*p)[:0:0]
	found := false
	for _, pair := range *p {
		if pair.name != name {
			out = append(out, pair)
		} else if !found {
			found = true
			out = append(out, searchPair{name, value})
		}
	}
	if !found {
		out = append(out, searchPair{name, value})
	}
	*p = out
}

// formEncode is the application/x-www-form-urlencoded serializer.
func formEncode(value string) string {
	var b strings.Builder
	for _, c := range []byte(value) {
		switch {
		case c == ' ':
			b.WriteByte('+')
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.IndexByte("*-._", c) >= 0:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func (p searchParams) encode() string {
	parts := make([]string, 0, len(p))
	for _, pair := range p {
		parts = append(parts, formEncode(pair.name)+"="+formEncode(pair.value))
	}
	return strings.Join(parts, "&")
}
