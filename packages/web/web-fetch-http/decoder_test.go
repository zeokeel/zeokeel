package webfetchhttp

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// TestTextDecoderMatchesNode checks label resolution (every WHATWG label,
// including the throwing "replacement" labels) and decoding against Node's
// TextDecoder (testdata/textdecoder_node.json): all 256 bytes of every
// single-byte encoding, and real text in the multi-byte encodings.
func TestTextDecoderMatchesNode(t *testing.T) {
	raw, err := os.ReadFile("testdata/textdecoder_node.json")
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Labels     map[string]*string   `json:"labels"`
		SingleByte map[string]string    `json:"singleByte"`
		MultiByte  map[string][2]string `json:"multiByte"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	for label, want := range data.Labels {
		d, err := NewTextDecoder(label, false)
		switch {
		case want == nil && err == nil:
			t.Errorf("label %q resolved to %s, want RangeError", label, d.Encoding)
		case want != nil && (err != nil || d.Encoding != *want):
			t.Errorf("label %q = %v %v, want %s", label, d, err, *want)
		}
	}
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	for encoding, want := range data.SingleByte {
		d, err := NewTextDecoder(encoding, false)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := d.Decode(all, false); got != want {
			t.Errorf("%s: decoded %q, want %q", encoding, got, want)
		}
	}
	for name, c := range data.MultiByte {
		d, err := NewTextDecoder(strings.TrimSuffix(name, "-spec"), false)
		if err != nil {
			t.Fatal(err)
		}
		input, _ := base64.StdEncoding.DecodeString(c[0])
		if got, _ := d.Decode(input, false); got != c[1] {
			t.Errorf("%s: decoded %q, want %q", name, got, c[1])
		}
	}
}

func TestUTF16PendingLeadSurrogateAndOddByte(t *testing.T) {
	d, _ := NewTextDecoder("utf-16be", false)
	if got, _ := d.Decode([]byte{0xDA, 0x30, 0x41}, false); got != "�" {
		t.Fatalf("%q", got)
	}
}
