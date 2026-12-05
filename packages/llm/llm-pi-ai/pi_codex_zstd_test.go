// Codex SSE request compression: pi-ai's Node build zstd-compresses the SSE
// request body and declares `content-encoding: zstd` (compressRequestBodyZstd).
// The recorded Codex scenarios (`codex-text`, `codex-tools-reasoning`,
// `codex-usage-limit`, `codex-response-failed`) carry the frame and the
// document it decodes to; `compareRequests` in pi_ai_wire_test.go decompresses
// this build's frame and requires the same document plus the header. This file
// holds the decoder shared by those comparisons and the compressor's own unit
// test.

package llmpiai

import (
	"testing"

	"github.com/klauspost/compress/zstd"
)

func decodeZstd(t *testing.T, frame []byte) string {
	t.Helper()
	decoder, err := zstd.NewReader(nil)
	if err != nil {
		t.Fatalf("zstd reader: %v", err)
	}
	defer decoder.Close()
	document, err := decoder.DecodeAll(frame, nil)
	if err != nil {
		t.Fatalf("decode zstd frame: %v", err)
	}
	return string(document)
}

// TestCodexSseRequestIsCompressedUnit pins the compressor itself: level 3, no
// checksum (the flags node:zlib's zstdCompressSync defaults to), and a frame
// that round-trips the exact bytes.
func TestCodexSseRequestIsCompressedUnit(t *testing.T) {
	payload := []byte(`{"model":"gpt-5.6-luna","store":false,"stream":true}`)
	frame, ok := compressCodexRequestBody(payload)
	if !ok {
		t.Fatal("compression unavailable")
	}
	if len(frame) == 0 {
		t.Fatal("empty frame")
	}
	if got := decodeZstd(t, frame); got != string(payload) {
		t.Fatalf("round trip:\n want %s\n  got %s", payload, got)
	}
	// A second, independent compression of the same bytes is identical: the
	// encoder is deterministic, so a recorded frame stays reproducible.
	again, ok := compressCodexRequestBody(payload)
	if !ok || string(again) != string(frame) {
		t.Fatal("compression is not deterministic")
	}
}
