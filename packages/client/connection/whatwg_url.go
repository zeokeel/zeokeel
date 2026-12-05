// Go-only glue for api_request_trust.go: the subset of the WHATWG URL parser
// (https://url.spec.whatwg.org/) that DSH's `new URL(...)` exercises on
// http(s) authorities — input trimming, tab/newline stripping, special
// authority slashes, userinfo, port normalization, host parsing (IPv6
// serialization, IPv4 number forms, percent-decoding, forbidden domain code
// points, ASCII lowercasing). IDNA (non-ASCII domains) is not implemented and
// fails the parse; see PARITY.md.

package connection

import (
	"encoding/json"
	"fmt"
	"math/big"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// parsedURL holds the WHATWG URL fields this package reads.
type parsedURL struct {
	protocol string // "http:" — scheme plus colon, lowercase
	hostname string // serialized host (IPv6 bracketed)
	port     string // "" when absent or the scheme default
}

// host is WHATWG `url.host`: hostname plus `:port` when a port is present.
func (u parsedURL) host() string {
	if u.port == "" {
		return u.hostname
	}
	return u.hostname + ":" + u.port
}

var defaultPorts = map[string]string{"http:": "80", "https:": "443", "ws:": "80", "wss:": "443", "ftp:": "21"}

// parseAuthority is `new URL(`${scheme}//${authority}`)`.
func parseAuthority(authority, scheme string) (parsedURL, bool) {
	return parseURL(scheme + "//" + authority)
}

// parseURL parses an absolute URL; hosts are parsed only for http(s).
func parseURL(input string) (parsedURL, bool) {
	input = strings.TrimFunc(input, func(r rune) bool { return r <= 0x20 })
	input = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, input)
	colon := strings.IndexByte(input, ':')
	if colon < 1 || !isSchemeStart(input[0]) {
		return parsedURL{}, false
	}
	for i := 1; i < colon; i++ {
		c := input[i]
		if !isSchemeStart(c) && !(c >= '0' && c <= '9') && c != '+' && c != '-' && c != '.' {
			return parsedURL{}, false
		}
	}
	protocol := strings.ToLower(input[:colon+1])
	result := parsedURL{protocol: protocol}
	if protocol != "http:" && protocol != "https:" {
		return result, true
	}
	rest := strings.TrimLeft(input[colon+1:], "/\\")
	if end := strings.IndexAny(rest, "/\\?#"); end != -1 {
		rest = rest[:end]
	}
	if at := strings.LastIndexByte(rest, '@'); at != -1 {
		rest = rest[at+1:]
	}
	hostText, portText, hasPort := rest, "", false
	inBrackets := false
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '[':
			inBrackets = true
		case ']':
			inBrackets = false
		case ':':
			if !inBrackets {
				hostText, portText, hasPort = rest[:i], rest[i+1:], true
				i = len(rest)
			}
		}
	}
	if hostText == "" {
		return parsedURL{}, false
	}
	hostname, ok := parseHost(hostText)
	if !ok {
		return parsedURL{}, false
	}
	result.hostname = hostname
	if hasPort && portText != "" {
		for i := 0; i < len(portText); i++ {
			if portText[i] < '0' || portText[i] > '9' {
				return parsedURL{}, false
			}
		}
		trimmed := strings.TrimLeft(portText, "0")
		if len(trimmed) > 5 {
			return parsedURL{}, false
		}
		value := 0
		if trimmed != "" {
			value, _ = strconv.Atoi(trimmed)
		}
		if value > 65535 {
			return parsedURL{}, false
		}
		port := strconv.Itoa(value)
		if port != defaultPorts[protocol] {
			result.port = port
		}
	}
	return result, true
}

func isSchemeStart(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

// parseHost is the WHATWG host parser for a special (non-opaque) host.
func parseHost(input string) (string, bool) {
	if strings.HasPrefix(input, "[") {
		if !strings.HasSuffix(input, "]") {
			return "", false
		}
		return parseIPv6(input[1 : len(input)-1])
	}
	decoded, err := url.PathUnescape(strings.ReplaceAll(input, "+", "%2B"))
	if err != nil {
		// Invalid percent-escapes stay verbatim and then fail the
		// forbidden-code-point check on '%'.
		decoded = input
	}
	for i := 0; i < len(decoded); i++ {
		if decoded[i] >= 0x80 {
			return "", false // IDNA not implemented
		}
	}
	domain := strings.ToLower(decoded)
	if domain == "" {
		return "", false
	}
	for i := 0; i < len(domain); i++ {
		c := domain[i]
		if c <= 0x20 || c == 0x7f || strings.IndexByte("#%/:<>?@[\\]^|", c) != -1 {
			return "", false
		}
	}
	if endsInNumber(domain) {
		return parseIPv4(domain)
	}
	return domain, true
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
		shifted := new(big.Int).Lsh(n, uint(8*(3-i)))
		ipv4.Add(ipv4, shifted)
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

// jsonString is JSON.stringify for one string.
func jsonString(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
