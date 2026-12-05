// Go-only helpers shared by the provider-specific protocol ports
// (pi-azure-openai-responses, pi-google-vertex, pi-mistral-conversations,
// pi-openai-codex-responses, pi-bedrock-converse-stream, pi-pimessages):
// environment lookup with a per-request override (pi-ai
// utils/provider-env.js), JS-shaped optional payload members, provider error
// text, usage decoding and streamed tool-call arguments.

package llmpiai

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// providerEnv is utils/provider-env.js getProviderEnvValue: the per-request
// env (a resolved credential's env, then the caller's) first, then the
// process environment.
func providerEnv(name string, env map[string]string) string {
	if env != nil {
		if value, ok := env[name]; ok && value != "" {
			return value
		}
	}
	return envValue(name)
}

// jsOptionalString / optionalInt / optionalFloat are JS payload members that
// JSON.stringify omits when undefined.
func jsOptionalString(value string) any {
	if value == "" {
		return undefinedValue{}
	}
	return value
}

func optionalInt(value *int) any {
	if value == nil {
		return undefinedValue{}
	}
	return float64(*value)
}

func optionalFloat(value *float64) any {
	if value == nil {
		return undefinedValue{}
	}
	return *value
}

// nilIfEmpty is a JS optional string (`undefined` when empty).
func nilIfEmpty(value string) *string {
	if value == "" {
		return nil
	}
	return strPtr(value)
}

// statusReasonOf is Fetch response.statusText for a Go response.
func statusReasonOf(response *http.Response) string {
	if response == nil {
		return ""
	}
	status := response.Status
	if status == "" {
		return ""
	}
	if _, rest, ok := strings.Cut(status, " "); ok {
		return rest
	}
	return ""
}

// readAllString drains a response body as text.
func readAllString(body io.Reader) string {
	if body == nil {
		return ""
	}
	text, _ := io.ReadAll(io.LimitReader(body, 16<<20))
	return string(text)
}

// asHTTPFailure reports the *httpFailure behind err.
func asHTTPFailure(err error, target **httpFailure) bool {
	return errors.As(err, target)
}

// providerString is a bare string field.
func providerString(obj *jsObject, key string) string {
	value, _ := strField(obj, key)
	return value
}

// decodeWireUsage maps a pi-ai Usage record from the wire.
func decodeWireUsage(usage *jsObject) piUsage {
	if usage == nil {
		return piUsage{}
	}
	out := piUsage{
		Input:       int(numOr(usage, "input")),
		Output:      int(numOr(usage, "output")),
		CacheRead:   int(numOr(usage, "cacheRead")),
		CacheWrite:  int(numOr(usage, "cacheWrite")),
		TotalTokens: int(numOr(usage, "totalTokens")),
	}
	if cost := objField(usage, "cost"); cost != nil {
		out.Cost.Input = numOr(cost, "input")
		out.Cost.Output = numOr(cost, "output")
		out.Cost.CacheRead = numOr(cost, "cacheRead")
		out.Cost.CacheWrite = numOr(cost, "cacheWrite")
		out.Cost.Total = numOr(cost, "total")
	}
	return out
}

// toolCallArgumentText is the running raw text of one streamed tool call.
type toolCallArgumentText struct {
	text string
}

// append adds a delta and returns the partial arguments pi-ai's
// ToolCallArgumentsStream reports for that text (an object, or {} while the
// text is not yet an object).
func (t *toolCallArgumentText) append(delta string) *jsObject {
	t.text += delta
	parsed, err := parseJSONWithRepair(t.text)
	if err == nil {
		if obj, ok := parsed.(*jsObject); ok {
			return obj
		}
	}
	return newJSObject()
}

// finish is ToolCallArgumentsStream.finish.
func (t *toolCallArgumentText) finish() (*jsObject, *string) {
	return parseToolCallArguments(t.text)
}

// base64ToBytes is atob for provider image payloads.
func base64ToBytes(data string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(data)
}

// bytesToBase64 is btoa.
func bytesToBase64(data []byte) string {
	return base64.StdEncoding.EncodeToString(data)
}

// sanitizeSurrogates is utils/sanitize-unicode.js sanitizeSurrogates: lone
// surrogate halves (unrepresentable in UTF-8) become U+FFFD.
func sanitizeSurrogates(text string) string {
	if utf8.ValidString(text) && !strings.ContainsRune(text, '\uFFFD') {
		return text
	}
	var b strings.Builder
	units := utf16Units(text)
	for i := 0; i < len(units); i++ {
		unit := units[i]
		if unit >= 0xD800 && unit <= 0xDBFF {
			if i+1 < len(units) && units[i+1] >= 0xDC00 && units[i+1] <= 0xDFFF {
				b.WriteRune(rune(0x10000 + (uint32(unit)-0xD800)<<10 + (uint32(units[i+1]) - 0xDC00)))
				i++
				continue
			}
			b.WriteRune('\uFFFD')
			continue
		}
		if unit >= 0xDC00 && unit <= 0xDFFF {
			b.WriteRune('\uFFFD')
			continue
		}
		b.WriteRune(rune(unit))
	}
	return b.String()
}

// contextOrBackground maps a nil signal onto context.Background.
func contextOrBackground(signal context.Context) context.Context {
	if signal == nil {
		return context.Background()
	}
	return signal
}

// urlPathUnescape decodes the percent escapes of a path.
func urlPathUnescape(text string) (string, error) { return url.PathUnescape(text) }

// urlPathEscape is encodeURIComponent for a path segment.
func urlPathEscape(text string) string {
	return url.PathEscape(text)
}

// getInitialSystemMessage is utils/transcript.js getInitialSystemMessage.
func getInitialSystemMessage(messages []*piMessage) *piMessage {
	if len(messages) > 0 && messages[0].Role == roleSystem {
		return messages[0]
	}
	return nil
}
