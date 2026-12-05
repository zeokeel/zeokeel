// Port of DSH packages/boot/plugin-market/src/parse.ts.
//
// Decoding, JSON parsing, and format validation of a fetched index body.

package pluginmarket

import (
	"bytes"
	"errors"
	"unicode/utf8"

	pmi "github.com/zeokeel/zeokeel/packages/util/plugin-market-index"
)

// IndexParseResult is a validated index (OK), or the JSON path, rule, and
// diagnostic of the first violation; `$` covers UTF-8 and JSON errors.
type IndexParseResult struct {
	OK      bool
	Index   *pmi.MarketIndex
	Path    string
	Reason  string
	Message string
}

// utf8BOM is the byte order mark a UTF-8 TextDecoder drops.
var utf8BOM = []byte{0xef, 0xbb, 0xbf}

// ParseIndexBody decodes a body as strict UTF-8, parses it as JSON, and
// validates it as format 1. url is the index URL relative icon references
// resolve against.
func ParseIndexBody(body []byte, url string) IndexParseResult {
	if !utf8.Valid(body) {
		// A fatal TextDecoder throws only for malformed UTF-8.
		return IndexParseResult{Path: "$", Reason: "must be UTF-8", Message: "must be UTF-8"}
	}
	value, err := pmi.DecodeJSON(bytes.TrimPrefix(body, utf8BOM))
	if err != nil {
		reason := "must be JSON: " + err.Error()
		return IndexParseResult{Path: "$", Reason: reason, Message: reason}
	}
	index, err := pmi.ParseMarketIndex(value, url)
	if err != nil {
		var failure *pmi.MarketIndexError
		if !errors.As(err, &failure) {
			// ParseMarketIndex fails with nothing but its own validation failure.
			return IndexParseResult{Path: "$", Reason: err.Error(), Message: err.Error()}
		}
		return IndexParseResult{Path: failure.Path, Reason: failure.Reason, Message: failure.Error()}
	}
	return IndexParseResult{OK: true, Index: index}
}
