// Port of DSH packages/lsp/lsp-stdio/tests/framing.spec.ts.

package lspstdio

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func frame(body string) []byte {
	return []byte(fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body))
}

func TestEncodeMessagePrefixesUTF8ByteLength(t *testing.T) {
	buffer, err := EncodeMessage(map[string]any{"jsonrpc": "2.0", "method": "x", "params": map[string]any{"s": "é"}})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"jsonrpc":"2.0","method":"x","params":{"s":"é"}}`
	if want := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body); string(buffer) != want {
		t.Fatalf("%q", buffer)
	}
}

func mustPush(t *testing.T, d *MessageDecoder, chunk []byte) []any {
	t.Helper()
	out, err := d.Push(chunk)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDecoderFrames(t *testing.T) {
	d := NewMessageDecoder(1000)
	if got := mustPush(t, d, frame(`{"id":1,"result":42}`)); !reflect.DeepEqual(got, []any{map[string]any{"id": 1.0, "result": 42.0}}) {
		t.Fatal(got)
	}
	d = NewMessageDecoder(1000)
	if got := mustPush(t, d, append(frame(`{"a":1}`), frame(`{"b":2}`)...)); len(got) != 2 {
		t.Fatal(got)
	}
	d = NewMessageDecoder(1000)
	full := frame(`{"hello":"world"}`)
	if got := mustPush(t, d, full[:10]); len(got) != 0 {
		t.Fatal(got)
	}
	if got := mustPush(t, d, full[10:]); !reflect.DeepEqual(got, []any{map[string]any{"hello": "world"}}) {
		t.Fatal(got)
	}
	d = NewMessageDecoder(1000)
	if got := mustPush(t, d, []byte("Content-Length: 7\r\n\r\n")); len(got) != 0 {
		t.Fatal(got)
	}
	if got := mustPush(t, d, []byte(`{"x":1}`)); len(got) != 1 {
		t.Fatal(got)
	}
	d = NewMessageDecoder(1000)
	if got := mustPush(t, d, []byte("content-length: 11\r\nContent-Type: x\r\n\r\n{\"ok\":true}")); !reflect.DeepEqual(got, []any{map[string]any{"ok": true}}) {
		t.Fatal(got)
	}
}

func TestDecoderRejections(t *testing.T) {
	cases := []struct {
		max   int
		chunk []byte
		code  string
		match string
	}{
		{4, frame(`{"big":true}`), "LSP_MESSAGE_TOO_LARGE", `exceeds the 4-byte limit`},
		{1000, []byte("X: 1\r\n\r\n{}"), "LSP_PROTOCOL_ERROR", `missing Content-Length`},
		{1000, []byte("Content-Length: abc\r\n\r\n{}"), "LSP_PROTOCOL_ERROR", `invalid Content-Length`},
		{1000, []byte(strings.Repeat("A", (1<<16)+1)), "LSP_PROTOCOL_ERROR", `exceeded .* bytes without a terminator`},
		{1000, []byte("Content-Length: 2\r\nX-Fill: " + strings.Repeat("a", 70_000) + "\r\n\r\n{}"), "LSP_PROTOCOL_ERROR", `header exceeded .* bytes`},
		{1000, frame("not json"), "LSP_PROTOCOL_ERROR", `not valid JSON`},
	}
	for _, c := range cases {
		_, err := NewMessageDecoder(c.max).Push(c.chunk)
		if err == nil || nameOf(err) != "LspError" || codeOf(err) != c.code || !regexp.MustCompile(c.match).MatchString(err.Error()) {
			t.Fatalf("%s: %v", c.match, err)
		}
	}
}
