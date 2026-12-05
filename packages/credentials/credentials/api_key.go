// Port of DSH packages/credentials/credentials/src/api-key.ts.
//
// The one definition of a well-formed API key, shared by every consumer that
// puts a resolved key in an HTTP header. A consumer words its own diagnostic
// for a key that is not.

package credentials

import (
	"regexp"
	"strings"
)

// legalAPIKey is the set of characters an HTTP header value carries verbatim
// and every known provider key uses: printable ASCII, space excluded. A key
// outside this set cannot reach any provider, so this is a transport invariant
// rather than one provider's policy. Latin-1 is excluded deliberately.
var legalAPIKey = regexp.MustCompile(`^[\x21-\x7E]+$`)

// ApiKeyRejection says why a supplied API key cannot be used.
type ApiKeyRejection string

// API key rejection reasons.
const (
	ApiKeyEmpty             ApiKeyRejection = "empty"
	ApiKeyIllegalCharacters ApiKeyRejection = "illegalCharacters"
)

// ApiKeyCheck is the verdict on one supplied API key (DSH's
// `{ ok: true, value } | { ok: false, reason }` union).
type ApiKeyCheck struct {
	// OK reports whether the key is usable; Value is then the trimmed key.
	OK    bool   `json:"ok"`
	Value string `json:"value,omitempty"`
	// Reason is set when OK is false.
	Reason ApiKeyRejection `json:"reason,omitempty"`
}

// NormalizeApiKey judges one supplied API key, trimming surrounding
// whitespace first (JavaScript String.prototype.trim semantics).
//
// Trimming is silent because a padded key has one unambiguous reading; every
// other defect is reported. Absence is a configuration state this function
// never sees, so callers decide whether a value was supplied before asking.
func NormalizeApiKey(raw string) ApiKeyCheck {
	value := strings.TrimFunc(raw, isJSWhitespace)
	if value == "" {
		return ApiKeyCheck{OK: false, Reason: ApiKeyEmpty}
	}
	if !legalAPIKey.MatchString(value) {
		return ApiKeyCheck{OK: false, Reason: ApiKeyIllegalCharacters}
	}
	return ApiKeyCheck{OK: true, Value: value}
}

// isJSWhitespace is ECMAScript WhiteSpace plus LineTerminator, the set
// String.prototype.trim removes.
func isJSWhitespace(r rune) bool {
	switch r {
	case 0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x20, 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}
