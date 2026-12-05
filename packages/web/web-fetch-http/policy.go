// Port of DSH packages/web/web-fetch-http/src/policy.ts.
//
// URL validation, content-type classification, and charset resolution for the
// local HTTP(S) fetch provider — the pure, network-free half. The provider's
// Fetch composes these with transport (redirect following, byte caps,
// decoding).

package webfetchhttp

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf16"

	"github.com/zeokeel/zeokeel/packages/web/web"
)

// WebFetchMaxURLLength is the maximum accepted request URL length enforced by
// the fetch provider.
const WebFetchMaxURLLength = 2048

// FetchableKind is the body kind this provider decodes: "html" | "text".
type FetchableKind = string

// ParseFetchURL parses a request URL and enforces network-independent
// transport restrictions: HTTP(S) only and no embedded credentials.
func ParseFetchURL(input string) (*url.URL, error) {
	u, err := url.Parse(input)
	if err == nil && (u.Scheme == "" || u.Opaque != "" && (u.Scheme == "http" || u.Scheme == "https")) {
		err = fmt.Errorf("not an absolute URL")
	}
	if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() == "" {
		err = fmt.Errorf("missing host")
	}
	if err != nil {
		return nil, webError("invalid URL: "+input, "WEB_INVALID_URL", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, webError(fmt.Sprintf("unsupported URL scheme %q (only http and https are allowed)", u.Scheme+":"), "WEB_INVALID_URL", nil)
	}
	if u.User != nil {
		password, _ := u.User.Password()
		if u.User.Username() != "" || password != "" {
			return nil, webError("credentials in URLs are not allowed", "WEB_BLOCKED_URL", nil)
		}
		u.User = nil
	}
	normalizeURL(u)
	return u, nil
}

// normalizeURL applies the WHATWG serialization the DSH `URL` performs:
// lower-cased host, default port elided, `/` for an empty path.
func normalizeURL(u *url.URL) {
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		u.Host = net.JoinHostPort(strings.Trim(host, "[]"), port)
	} else {
		u.Host = host
	}
	if u.Path == "" && u.RawPath == "" {
		u.Path = "/"
	}
}

// ValidateFetchURL validates a request URL against the provider's complete
// pre-network policy: bounded length plus the restrictions enforced by
// ParseFetchURL.
func ValidateFetchURL(input string) (*url.URL, error) {
	if utf16Length(input) > WebFetchMaxURLLength {
		return nil, webError(fmt.Sprintf("URL exceeds the maximum length of %d", WebFetchMaxURLLength), "WEB_INVALID_URL", nil)
	}
	return ParseFetchURL(input)
}

// IsSameOrigin: two URLs are same-origin when scheme, hostname, and port
// match. A redirect that crosses origins is refused so each new origin
// requires a fresh tool call.
func IsSameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	port := u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		return ""
	}
	return port
}

// origin is the serialized origin of u (DSH `url.origin`).
func origin(u *url.URL) string { return u.Scheme + "://" + u.Host }

var paramsPattern = regexp.MustCompile(`(?s);.*$`)

// ClassifyContentType classifies a response `Content-Type` into a decodable
// body kind, or "" for an unsupported (e.g. binary or absent) type.
func ClassifyContentType(contentType string) FetchableKind {
	mime := strings.ToLower(strings.TrimSpace(paramsPattern.ReplaceAllString(contentType, "")))
	if mime == "text/html" || mime == "application/xhtml+xml" {
		return "html"
	}
	if strings.HasPrefix(mime, "text/") {
		return "text"
	}
	if mime == "application/json" || mime == "application/xml" || strings.HasSuffix(mime, "+json") || strings.HasSuffix(mime, "+xml") {
		return "text"
	}
	return ""
}

var charsetPattern = regexp.MustCompile(`(?i);\s*charset\s*=\s*"?([^";]+)"?`)

// ParseCharset extracts the lower-cased `charset` parameter from a response
// `Content-Type`; ok is false when none is declared.
func ParseCharset(contentType string) (string, bool) {
	match := charsetPattern.FindStringSubmatch(contentType)
	if match == nil {
		return "", false
	}
	return strings.ToLower(strings.TrimSpace(match[1])), true
}

var labelSeparators = regexp.MustCompile(`[\s,]+`)

// DecoderForCharset resolves the declared charset, defaulting to UTF-8 when
// absent. A malformed comma- or whitespace-joined declaration containing a
// UTF-8 label uses a fatal UTF-8 decoder; other unsupported declarations fail
// with WEB_UNSUPPORTED_CONTENT_TYPE.
func DecoderForCharset(charset string, declared bool) (*TextDecoder, error) {
	if !declared {
		charset = "utf-8"
	}
	decoder, err := NewTextDecoder(charset, false)
	if err == nil {
		return decoder, nil
	}
	for _, label := range labelSeparators.Split(charset, -1) {
		if isUTF8Label(label) {
			return NewTextDecoder("utf-8", true)
		}
	}
	return nil, webError(fmt.Sprintf("unsupported charset %q", charset), "WEB_UNSUPPORTED_CONTENT_TYPE", err)
}

// isUTF8Label reports whether a label names UTF-8, including its standard
// aliases. An unsupported label does not authorize UTF-8 recovery.
func isUTF8Label(label string) bool {
	decoder, err := NewTextDecoder(label, false)
	return err == nil && decoder.Encoding == "utf-8"
}

func utf16Length(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func webError(message, code string, cause error) *web.WebError {
	err := web.NewWebError(message, code)
	err.Cause = cause
	return err
}
