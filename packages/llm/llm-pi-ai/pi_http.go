// Go-only (no DSH file): the transport pieces pi-ai's protocol clients get
// from vendor SDKs and pi-ai utils — the streaming POST, the SSE decoder
// (utils/sse.js), and tool-argument parsing (utils/json-parse.js
// parseToolCallArguments / repairJson).

package llmpiai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

func parseURL(raw string) (*url.URL, error) { return url.Parse(raw) }

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// httpFailure is a non-2xx answer: status, headers and body text.
type httpFailure struct {
	status int
	// statusText is the reason phrase of the response status line (Fetch
	// response.statusText; "" when the transport supplies none).
	statusText string
	header     http.Header
	body       string
}

func (f *httpFailure) Error() string { return fmt.Sprintf("%d", f.status) }

// connectionError is the SDK APIConnectionError family.
type connectionError struct {
	message string
	cause   error
}

func (e *connectionError) Error() string { return e.message }
func (e *connectionError) Unwrap() error { return e.cause }

// encodedBody is a request body that is already encoded (JSON text or a
// compressed frame), sent verbatim instead of being marshalled.
type encodedBody []byte

// postStream sends one JSON POST and returns the 2xx response. Non-2xx
// answers return *httpFailure; transport failures *connectionError (the
// vendor SDK texts "Connection error." / "Request timed out." / "Request
// was aborted.").
func postStream(client *http.Client, signal context.Context, timeoutMs *float64, endpoint string, headers *headerList, body any) (*http.Response, error) {
	var payload []byte
	var err error
	if encoded, ok := body.(encodedBody); ok {
		payload = encoded
	} else {
		payload, err = json.Marshal(body)
		if raw, ok := body.(json.RawMessage); ok {
			payload, err = raw, nil
		}
		if obj, ok := body.(*jsObject); ok {
			payload, err = []byte(jsStringify(obj)), nil
		}
		if err != nil {
			return nil, err
		}
	}
	if signal == nil {
		signal = context.Background()
	}
	requestCtx, cancel := context.WithCancelCause(signal)
	var timer *time.Timer
	if timeoutMs != nil && *timeoutMs > 0 {
		timer = time.AfterFunc(time.Duration(*timeoutMs*float64(time.Millisecond)), func() {
			cancel(&connectionError{message: "Request timed out."})
		})
	}
	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		cancel(nil)
		return nil, &connectionError{message: "Connection error.", cause: err}
	}
	headers.apply(request.Header)
	response, err := client.Do(request)
	if timer != nil {
		timer.Stop()
	}
	if err != nil {
		cause := context.Cause(requestCtx)
		cancel(nil)
		var timeout *connectionError
		if errors.As(cause, &timeout) {
			return nil, timeout
		}
		if signal.Err() != nil {
			return nil, &connectionError{message: "Request was aborted.", cause: context.Cause(signal)}
		}
		return nil, &connectionError{message: "Connection error.", cause: err}
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		text, _ := io.ReadAll(io.LimitReader(response.Body, 16<<20))
		response.Body.Close()
		cancel(nil)
		return nil, &httpFailure{status: response.StatusCode, statusText: statusReasonOf(response), header: response.Header, body: string(text)}
	}
	response.Body = &cancelOnClose{ReadCloser: response.Body, cancel: func() { cancel(nil) }}
	return response, nil
}

type cancelOnClose struct {
	io.ReadCloser
	cancel func()
}

func (c *cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

// sseEvent is one decoded server-sent event.
type sseEvent struct {
	event   string
	hasName bool
	data    string
}

// readSSE yields the events of an SSE body (utils/sse.js SseDecoder
// semantics: CR, LF and CRLF line ends; comment lines; one optional space
// after the colon). It returns the read error, if any, when the body ends.
func readSSE(body io.Reader, yield func(sseEvent) bool) error {
	reader := bufio.NewReaderSize(body, 64<<10)
	var name string
	hasName := false
	var data []string
	flush := func() bool {
		if !hasName && len(data) == 0 {
			return true
		}
		ev := sseEvent{event: name, hasName: hasName, data: strings.Join(data, "\n")}
		name, hasName, data = "", false, nil
		return yield(ev)
	}
	var line []byte
	skipLF := false
	for {
		b, err := reader.ReadByte()
		if err != nil {
			if len(line) > 0 {
				if !decodeSSELine(string(line), &name, &hasName, &data, flush) {
					return nil
				}
			}
			flush()
			if err == io.EOF {
				return nil
			}
			return err
		}
		if skipLF {
			skipLF = false
			if b == '\n' {
				continue
			}
		}
		if b == '\r' || b == '\n' {
			if !decodeSSELine(string(line), &name, &hasName, &data, flush) {
				return nil
			}
			line = line[:0]
			skipLF = b == '\r'
			continue
		}
		line = append(line, b)
	}
}

func decodeSSELine(line string, name *string, hasName *bool, data *[]string, flush func() bool) bool {
	if line == "" {
		return flush()
	}
	if strings.HasPrefix(line, ":") {
		return true
	}
	field, value, found := strings.Cut(line, ":")
	if !found {
		value = ""
	}
	value = strings.TrimPrefix(value, " ")
	switch field {
	case "event":
		*name, *hasName = value, value != ""
	case "data":
		*data = append(*data, value)
	}
	return true
}

var unicodeEscapeDigits = regexp.MustCompile(`^[0-9a-fA-F]{4}$`)

// repairJSON is utils/json-parse.js repairJson.
func repairJSON(text string) string {
	var b strings.Builder
	inString := false
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		if !inString {
			b.WriteRune(c)
			if c == '"' {
				inString = true
			}
			continue
		}
		if c == '"' {
			b.WriteRune(c)
			inString = false
			continue
		}
		if c == '\\' {
			if i+1 >= len(runes) {
				b.WriteString(`\\`)
				continue
			}
			next := runes[i+1]
			if next == 'u' && i+6 <= len(runes) && unicodeEscapeDigits.MatchString(string(runes[i+2:i+6])) {
				b.WriteString(`\u` + string(runes[i+2:i+6]))
				i += 5
				continue
			}
			if strings.ContainsRune(`"\/bfnrt`, next) {
				b.WriteRune('\\')
				b.WriteRune(next)
				i++
				continue
			}
			b.WriteString(`\\`)
			continue
		}
		if c < 0x20 {
			switch c {
			case '\b':
				b.WriteString(`\b`)
			case '\f':
				b.WriteString(`\f`)
			case '\n':
				b.WriteString(`\n`)
			case '\r':
				b.WriteString(`\r`)
			case '\t':
				b.WriteString(`\t`)
			default:
				fmt.Fprintf(&b, `\u%04x`, c)
			}
			continue
		}
		b.WriteRune(c)
	}
	return b.String()
}

// jsonParseError approximates V8's JSON.parse SyntaxError message.
func jsonParseError(text string, err error) error {
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		trimmed := strings.TrimSpace(text)
		if trimmed == "" || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || (syntax != nil && int(syntax.Offset) >= len(text)) {
			return errors.New("Unexpected end of JSON input")
		}
		offset := 0
		if syntax != nil && syntax.Offset > 0 {
			offset = int(syntax.Offset) - 1
		}
		if offset >= len(text) {
			offset = len(text) - 1
		}
		token := []rune(text[offset:])[0]
		return fmt.Errorf("Unexpected token '%c', %q is not valid JSON", token, truncateJSONSnippet(text))
	}
	return err
}

func truncateJSONSnippet(text string) string {
	runes := []rune(text)
	if len(runes) <= 30 {
		return text
	}
	return string(runes[:10]) + "\"... \"" + string(runes[len(runes)-10:])
}

// jsonParse is JSON.parse (errors approximate V8's messages).
func jsonParse(text string) (any, error) {
	value, err := jsParse([]byte(text))
	if err != nil {
		return nil, jsonParseError(text, err)
	}
	return value, nil
}

// parseJSONWithRepair is utils/json-parse.js parseJsonWithRepair.
func parseJSONWithRepair(text string) (any, error) {
	value, err := jsonParse(text)
	if err == nil {
		return value, nil
	}
	if repaired := repairJSON(text); repaired != text {
		return jsonParse(repaired)
	}
	return nil, err
}

// parseToolCallArguments is utils/json-parse.js parseToolCallArguments.
func parseToolCallArguments(text string) (*jsObject, *string) {
	if strings.TrimSpace(text) == "" {
		return newJSObject(), nil
	}
	parsed, err := parseJSONWithRepair(text)
	if err == nil {
		if obj, ok := parsed.(*jsObject); ok {
			return obj, nil
		}
		err = errors.New("Tool arguments must be a JSON object")
	}
	message := err.Error() + "\n\nReceived arguments:\n" + text
	return newJSObject(), &message
}
