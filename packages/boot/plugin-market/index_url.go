// Port of DSH packages/boot/plugin-market/src/index-url.ts.
//
// Index source URL validation shared by `setIndexes` and the per-use check of
// configured sources.

package pluginmarket

import (
	"strings"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	pmi "github.com/zeokeel/zeokeel/packages/util/plugin-market-index"
)

// isJSWhitespace is a character JavaScript's String.prototype.trim removes:
// WhiteSpace and LineTerminator.
func isJSWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// jsTrim is String.prototype.trim.
func jsTrim(s string) string { return strings.TrimFunc(s, isJSWhitespace) }

// jsTrimStart is String.prototype.trimStart.
func jsTrimStart(s string) string { return strings.TrimLeftFunc(s, isJSWhitespace) }

// invalidURLMessage is the message of the TypeError `new URL` throws, which
// ParseGitMarketIndexSource reports for an unparseable remote.
const invalidURLMessage = "Invalid URL"

// NormalizeIndexURL validates and normalizes one index source URL: it returns
// the URL's serialization, or a `plugin-market/invalid-index-url`
// RemoteError for an invalid HTTP(S) or Git index address.
func NormalizeIndexURL(text string) (string, error) {
	if strings.HasPrefix(jsTrimStart(text), "git+") {
		source, err := pmi.ParseGitMarketIndexSource(jsTrim(text))
		if err != nil {
			message := err.Error()
			if message == invalidURLMessage {
				// A parser message would echo the raw address, which may hold
				// credentials.
				message = "Use a valid Git repository address"
			}
			return "", gateway.NewRemoteError(CodeInvalidIndexURL, message, map[string]any{"url": "", "reason": "git-source"})
		}
		return source.URL, nil
	}
	url, ok := pmi.ParseWHATWGURL(jsTrim(text))
	if !ok {
		// Unparseable text: report the rule instead of the parser message.
		return "", gateway.NewRemoteError(CodeInvalidIndexURL, "Not an absolute URL: "+text,
			map[string]any{"url": text, "reason": "not-absolute"})
	}
	if url.Protocol() != "https:" && url.Protocol() != "http:" {
		return "", gateway.NewRemoteError(CodeInvalidIndexURL, "Index URLs use http or https: "+text,
			map[string]any{"url": text, "reason": "scheme"})
	}
	if url.Username() != "" || url.Password() != "" || strings.Contains(url.Href(), "#") {
		return "", gateway.NewRemoteError(CodeInvalidIndexURL, "Index URLs carry no credentials or fragment: "+text,
			map[string]any{"url": text, "reason": "credentials-or-fragment"})
	}
	return url.Href(), nil
}
