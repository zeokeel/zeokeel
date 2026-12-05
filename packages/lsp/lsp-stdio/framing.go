// Port of DSH packages/lsp/lsp-stdio/src/framing.ts.
//
// LSP base-protocol framing: `Content-Length`-delimited JSON-RPC over a byte
// stream. The encoder produces one framed buffer; the decoder buffers incoming
// bytes and yields complete message bodies, bounding the header and total
// message size so a hostile or broken server cannot exhaust memory.

package lspstdio

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/packages/lsp/lsp"
)

// headerSeparator is the header/body separator in the LSP base protocol.
const headerSeparator = "\r\n\r\n"

// maxHeaderBytes caps the header section so a server that never sends the
// separator cannot grow the buffer forever.
const maxHeaderBytes = 1 << 16

// marshalJSON is JSON.stringify: no HTML escaping, no trailing newline.
func marshalJSON(value any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// EncodeMessage encodes one JSON-RPC message as a framed LSP buffer
// (`Content-Length: N\r\n\r\n<utf-8 json>`).
func EncodeMessage(message any) ([]byte, error) {
	body, err := marshalJSON(message)
	if err != nil {
		return nil, err
	}
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body))
	return append([]byte(header), body...), nil
}

// undefinedValue marks a JSON member that was absent (JS `undefined`), as
// distinct from an explicit `null` (Go nil).
type undefinedValue struct{}

// undefined is the absent-member sentinel.
var undefined = undefinedValue{}

// MessageDecoder is a streaming decoder for `Content-Length`-framed JSON-RPC.
// Feed it stdout chunks; it returns any whole message bodies that completed.
// It parses only the `Content-Length` header and ignores other headers.
type MessageDecoder struct {
	buffer          []byte
	maxMessageBytes int
}

// NewMessageDecoder rejects any single framed body larger than maxMessageBytes.
func NewMessageDecoder(maxMessageBytes int) *MessageDecoder {
	return &MessageDecoder{maxMessageBytes: maxMessageBytes}
}

// Push appends a chunk and returns every message body that is now complete
// (decoded JSON values, in arrival order). It fails with LspError
// `LSP_PROTOCOL_ERROR` when a header or body is malformed, or
// `LSP_MESSAGE_TOO_LARGE` when a body exceeds maxMessageBytes.
func (d *MessageDecoder) Push(chunk []byte) ([]any, error) {
	d.buffer = append(d.buffer, chunk...)
	messages := []any{}
	for {
		message, ready, err := d.next()
		if err != nil {
			return messages, err
		}
		if !ready {
			break
		}
		messages = append(messages, message)
	}
	return messages, nil
}

func (d *MessageDecoder) next() (any, bool, error) {
	separator := bytes.Index(d.buffer, []byte(headerSeparator))
	if separator < 0 {
		if len(d.buffer) > maxHeaderBytes {
			return nil, false, protocolError(fmt.Sprintf("LSP header exceeded %d bytes without a terminator", maxHeaderBytes), nil)
		}
		return nil, false, nil
	}
	if separator > maxHeaderBytes {
		return nil, false, protocolError(fmt.Sprintf("LSP header exceeded %d bytes", maxHeaderBytes), nil)
	}
	headerText := asciiDecode(d.buffer[:separator])
	contentLength, err := parseContentLength(headerText)
	if err != nil {
		return nil, false, err
	}
	if contentLength > d.maxMessageBytes {
		return nil, false, lsp.NewLspError(
			fmt.Sprintf("LSP message length %d exceeds the %d-byte limit", contentLength, d.maxMessageBytes),
			"LSP_MESSAGE_TOO_LARGE", nil)
	}
	bodyStart := separator + len(headerSeparator)
	bodyEnd := bodyStart + contentLength
	if len(d.buffer) < bodyEnd {
		return nil, false, nil
	}
	body := d.buffer[bodyStart:bodyEnd]
	d.buffer = append([]byte(nil), d.buffer[bodyEnd:]...)
	var message any
	if err := json.Unmarshal(body, &message); err != nil {
		return nil, false, protocolError("LSP message body was not valid JSON: "+err.Error(), err)
	}
	return message, true, nil
}

// asciiDecode is Buffer#toString('ascii'): each byte (masked to 7 bits) as one code unit.
func asciiDecode(b []byte) string {
	var sb strings.Builder
	for _, c := range b {
		sb.WriteRune(rune(c & 0x7f))
	}
	return sb.String()
}

// parseContentLength reads the `Content-Length` header value
// (case-insensitive), rejecting a missing or non-numeric one.
func parseContentLength(headerText string) (int, error) {
	for _, line := range strings.Split(headerText, "\r\n") {
		colon := strings.Index(line, ":")
		if colon < 0 {
			continue
		}
		if strings.ToLower(strings.TrimSpace(line[:colon])) != "content-length" {
			continue
		}
		value, ok := jsNumber(strings.TrimSpace(line[colon+1:]))
		if !ok || value != math.Trunc(value) || value < 0 || math.IsInf(value, 0) {
			return 0, protocolError("invalid Content-Length header: "+jsonQuote(line), nil)
		}
		return int(value), nil
	}
	return 0, protocolError("LSP header block missing Content-Length: "+jsonQuote(headerText), nil)
}

// jsNumber approximates JS Number(text) for a trimmed header value.
func jsNumber(text string) (float64, bool) {
	if text == "" {
		return 0, true
	}
	if text == "Infinity" || text == "+Infinity" || text == "-Infinity" {
		return math.Inf(1), true
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "inf") || strings.Contains(lower, "nan") || strings.Contains(text, "_") {
		return 0, false
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

// jsonQuote is JSON.stringify for a string.
func jsonQuote(text string) string {
	out, _ := marshalJSON(text)
	return string(out)
}

// protocolError is a framing failure: the server's byte stream no longer
// follows the LSP base protocol.
func protocolError(message string, cause error) *lsp.LspError {
	return lsp.NewLspError(message, "LSP_PROTOCOL_ERROR", cause)
}
