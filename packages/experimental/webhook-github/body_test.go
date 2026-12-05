// Port of DSH packages/experimental/webhook-github/tests/body.spec.ts.

package webhookgithub_test

import (
	"errors"
	"io"
	"math"
	"strings"
	"testing"

	webhookgithub "github.com/zeokeel/zeokeel/packages/experimental/webhook-github"
)

// chunkedReader is a minimal body source for byte-level branches a real client
// cannot construct: it yields the given chunks, then the given terminal error.
type chunkedReader struct {
	chunks []string
	err    error
	read   bool
}

func (r *chunkedReader) Read(target []byte) (int, error) {
	if len(r.chunks) > 0 {
		chunk := r.chunks[0]
		r.chunks = r.chunks[1:]
		return copy(target, chunk), nil
	}
	if !r.read {
		r.read = true
		if r.err != nil {
			return 0, r.err
		}
	}
	return 0, io.EOF
}

// countDrained reports how many bytes drain() consumed, proving the body was
// resumed rather than left unread.
type countingReader struct {
	inner   io.Reader
	drained int
}

func (r *countingReader) Read(target []byte) (int, error) {
	read, err := r.inner.Read(target)
	r.drained += read
	return read, err
}

func TestAcceptsAnAbsentLengthAndBothStringChunks(t *testing.T) {
	body, err := webhookgithub.ReadBoundedUTF8Body(&chunkedReader{chunks: []string{"{", "}"}}, "", 2)
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if body != "{}" {
		t.Fatalf("body = %q", body)
	}
}

func TestRejectsMalformedUnsafeAndOversizedDeclaredLengths(t *testing.T) {
	if _, err := webhookgithub.ReadBoundedUTF8Body(&chunkedReader{}, "01", 10); err == nil || err.Status != 400 {
		t.Fatalf("malformed length error = %v", err)
	}
	if _, err := webhookgithub.ReadBoundedUTF8Body(&chunkedReader{}, "999999999999999999999", int(math.MaxInt32)); err == nil || err.Status != 413 {
		t.Fatalf("unsafe length error = %v", err)
	}
	drained := &countingReader{inner: &chunkedReader{chunks: []string{"abc"}}}
	if _, err := webhookgithub.ReadBoundedUTF8Body(drained, "3", 2); err == nil || err.Status != 413 {
		t.Fatalf("oversized error = %v", err)
	}
	if drained.drained != 3 {
		t.Fatalf("drained %d bytes", drained.drained)
	}
}

func TestRejectsAChunkedBodyAtTheFirstByteBeyondTheCap(t *testing.T) {
	drained := &countingReader{inner: &chunkedReader{chunks: []string{"ab", "c"}}}
	if _, err := webhookgithub.ReadBoundedUTF8Body(drained, "", 2); err == nil || err.Status != 413 {
		t.Fatalf("error = %v", err)
	}
	// The over-cap stream is consumed to EOF (Node's request.resume()), so the
	// connection is not reset: all three bytes were read.
	if drained.drained != 3 {
		t.Fatalf("consumed %d bytes", drained.drained)
	}
}

func TestNormalizesStreamFailureAndIncompleteEOFAsAnAbortedBody(t *testing.T) {
	for name, reader := range map[string]io.Reader{
		"stream failure": &chunkedReader{err: errors.New("socket")},
		"truncated":      &chunkedReader{err: io.ErrUnexpectedEOF},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := webhookgithub.ReadBoundedUTF8Body(reader, "", 10)
			if err == nil || err.Status != 400 || err.Message != "request body was aborted" {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestRejectsInvalidUTF8AfterACompleteBoundedRead(t *testing.T) {
	_, err := webhookgithub.ReadBoundedUTF8Body(strings.NewReader(string([]byte{0xff})), "", 1)
	if err == nil || err.Status != 400 || err.Message != "request body is not valid UTF-8" {
		t.Fatalf("error = %v", err)
	}
}
