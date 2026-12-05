// Port of DSH packages/client/remote-connection/src/anonymous/index.ts.
//
// Generate the public classic script without an independently built browser
// artifact.

package anonymous

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Recovery are the public, Host-configured bounds for anonymous recovery
// (DSH `PairingRecovery`). The field order is the configuration order because
// the script embeds `JSON.stringify` of this value.
type Recovery struct {
	RequestTTLMs      int64 `json:"requestTtlMs"`
	MaxRequests       int   `json:"maxRequests"`
	RequestIntervalMs int64 `json:"requestIntervalMs"`
	PollIntervalMs    int64 `json:"pollIntervalMs"`
	RequestTimeoutMs  int64 `json:"requestTimeoutMs"`
	MaxRetries        int   `json:"maxRetries"`
	RetryMaxDelayMs   int64 `json:"retryMaxDelayMs"`
}

// scriptJSON is DSH's `.replaceAll('<', '\\u003c')` applied to JSON.stringify:
// only `<` is escaped, so the encoder must not HTML-escape `>` or `&`.
func scriptJSON(value any) (string, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "", err
	}
	return strings.ReplaceAll(strings.TrimSuffix(buffer.String(), "\n"), "<", `\u003c`), nil
}

// RenderPairingScript serializes the self-contained browser entry and its
// public dictionaries and styles: executable classic JavaScript with no
// authenticated Client dependencies.
func RenderPairingScript(recovery Recovery) (string, error) {
	data := make([]string, 0, 4)
	for _, value := range []any{PairingLocales, PairingMethodLabels, PairingStyles, recovery} {
		encoded, err := scriptJSON(value)
		if err != nil {
			return "", err
		}
		data = append(data, encoded)
	}
	return "(" + DefinePairingElementScript + ")(" + MountPairingScript + "," + strings.Join(data, ",") + ");", nil
}
