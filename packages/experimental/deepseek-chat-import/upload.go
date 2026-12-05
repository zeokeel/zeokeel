// Port of DSH packages/experimental/deepseek-chat-import/src/upload.ts.
//
// Upload route: one authenticated POST carries the complete export archive,
// which is buffered in memory, imported, and released when the import ends.
// The answer streams `application/x-ndjson` progress lines and one outcome
// line. Nothing from the upload is written to disk.

package deepseekchatimport

import (
	"context"
	"errors"
	"io"
	"math"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/client/connection"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ImportClaim is the single import slot of the owning service.
type ImportClaim struct {
	// Context is cancelled when the owning service unloads.
	Context context.Context
	// Release frees the slot; called exactly once when the request settles.
	Release func()
}

// UploadRouteHandler is what the route needs from the owning service.
type UploadRouteHandler struct {
	// MaxUploadBytes is the largest accepted body, in bytes.
	MaxUploadBytes int64
	// Claim takes the service's single import slot; nil while another import
	// holds it.
	Claim func() *ImportClaim
	// Workspace resolves the target Workspace; false when unknown.
	Workspace func(workspaceID string) (DeepseekChatImportWorkspace, bool)
	// Import imports one buffered archive; ctx is the request lifetime joined
	// with the claim.
	Import func(ctx context.Context, archive []byte, workspace DeepseekChatImportWorkspace, onProgress func(done, total int)) (*DeepseekChatImportResult, error)
	// Failed reports an import failure that is neither an archive failure nor
	// a cancellation; the response then ends without an outcome line.
	Failed func(err error)
}

func ndjsonHeaders() http.Header {
	header := http.Header{}
	header.Set("content-type", "application/x-ndjson; charset=utf-8")
	// Compression middleware honors no-transform, so progress lines are not held back.
	header.Set("cache-control", "no-store, no-transform")
	header.Set("x-content-type-options", "nosniff")
	return header
}

func plainResponse(status int, body string) *connection.Response {
	header := http.Header{}
	header.Set("content-type", "text/plain;charset=UTF-8")
	return &connection.Response{Status: status, Header: header, Body: strings.NewReader(body)}
}

// CreateUploadRoute serves uploads one at a time through the owning
// service's import slot; it returns the Fetch handler registered on the
// Connection route.
func CreateUploadRoute(handler UploadRouteHandler) func(request *http.Request) (*connection.Response, error) {
	return func(request *http.Request) (*connection.Response, error) {
		// Headers.get joins repeated values with ", ".
		mediaType := strings.ToLower(strings.TrimSpace(strings.SplitN(strings.Join(request.Header.Values("content-type"), ", "), ";", 2)[0]))
		if mediaType != "application/octet-stream" {
			return plainResponse(http.StatusUnsupportedMediaType, "content type must be application/octet-stream"), nil
		}
		workspaceID := request.URL.Query().Get("workspaceId")
		if workspaceID == "" {
			return plainResponse(http.StatusBadRequest, "workspaceId is required"), nil
		}
		claim := handler.Claim()
		if claim == nil {
			cancelBody(request)
			return failure(ReasonBusy, "another import is running"), nil
		}
		streaming := false
		defer func() {
			if !streaming {
				claim.Release()
			}
		}()
		workspace, ok := handler.Workspace(workspaceID)
		if !ok {
			cancelBody(request)
			return failure(ReasonWorkspaceNotFound, "workspace "+workspaceID+" does not exist"), nil
		}
		signal, cancel := context.WithCancelCause(request.Context())
		stopClaim := context.AfterFunc(claim.Context, func() { cancel(context.Cause(claim.Context)) })
		archive, err := readBounded(request, handler.MaxUploadBytes, signal)
		if err != nil || archive == nil {
			stopClaim()
			cancel(context.Canceled)
			if err != nil {
				return nil, err
			}
			return failure(ReasonTooLarge, "the archive exceeds "+strconv.FormatInt(handler.MaxUploadBytes, 10)+" bytes"), nil
		}
		streaming = true
		body := importStream(handler, archive, workspace, claim, signal, cancel, stopClaim)
		return &connection.Response{Status: http.StatusOK, Header: ndjsonHeaders(), Body: body}, nil
	}
}

func cancelBody(request *http.Request) {
	if request.Body != nil {
		_ = request.Body.Close()
	}
}

// importStream runs one import behind the response body: progress lines,
// then one outcome line. Closing the body aborts the import; the claim is
// released when the import settles.
func importStream(
	handler UploadRouteHandler, archive []byte, workspace DeepseekChatImportWorkspace, claim *ImportClaim,
	signal context.Context, cancel context.CancelCauseFunc, stopClaim func() bool,
) io.ReadCloser {
	stream := newLineStream(func() { cancel(errors.New("the response body was cancelled")) })
	go func() {
		value, err := handler.Import(signal, archive, workspace, func(done, total int) { stream.enqueue(progressLine(done, total)) })
		var failure error
		switch {
		case err == nil:
			stream.enqueue(successLine(*value))
		case signal.Err() != nil:
		default:
			if source, ok := err.(*ExportSourceError); ok {
				stream.enqueue(outcomeLine(source.Reason, source.Message))
			} else {
				// Not cancelled, so the body is still open.
				handler.Failed(err)
				failure = err
			}
		}
		// DSH releases the claim in the settle callbacks' `finally`, a
		// microtask that runs before the reader observes the stream's end, so
		// a client that has read the outcome can start the next import.
		stopClaim()
		claim.Release()
		stream.end(failure)
		cancel(context.Canceled)
	}()
	return stream
}

// lineStream is the response body: an unbounded queue of encoded lines, like
// a ReadableStream whose source never waits for the reader.
type lineStream struct {
	mu       sync.Mutex
	ready    *sync.Cond
	buffer   []byte
	open     bool
	closed   bool
	err      error
	onCancel func()
}

func newLineStream(onCancel func()) *lineStream {
	stream := &lineStream{open: true, onCancel: onCancel}
	stream.ready = sync.NewCond(&stream.mu)
	return stream
}

func (s *lineStream) enqueue(line DeepseekChatImportLine) {
	encoded := encodeLine(line)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.open {
		return
	}
	s.buffer = append(s.buffer, encoded...)
	s.ready.Broadcast()
}

// end closes the stream after its queued lines, or errors it when err is
// set; a cancelled stream stays as it is.
func (s *lineStream) end(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.open {
		return
	}
	s.open = false
	s.closed = true
	if err != nil {
		// An errored ReadableStream discards its queue.
		s.buffer = nil
		s.err = err
	}
	s.ready.Broadcast()
}

// Read implements io.Reader.
func (s *lineStream) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.buffer) == 0 && s.open {
		s.ready.Wait()
	}
	if len(s.buffer) > 0 {
		n := copy(p, s.buffer)
		s.buffer = s.buffer[n:]
		return n, nil
	}
	if s.err != nil {
		return 0, s.err
	}
	return 0, io.EOF
}

// Close cancels the stream: queued lines are dropped and a running import is
// aborted. Closing a stream that already ended does nothing.
func (s *lineStream) Close() error {
	s.mu.Lock()
	if !s.open {
		s.buffer = nil
		s.mu.Unlock()
		return nil
	}
	s.open = false
	s.buffer = nil
	s.ready.Broadcast()
	s.mu.Unlock()
	s.onCancel()
	return nil
}

// readBounded reads the whole body into one buffer; nil as soon as it would
// exceed limit bytes. A valid `content-length` above the limit refuses the
// body before it is read.
func readBounded(request *http.Request, limit int64, signal context.Context) ([]byte, error) {
	declared := math.NaN()
	if values := request.Header.Values("content-length"); len(values) > 0 {
		declared = jsNumber(strings.Join(values, ", "))
	} else if request.ContentLength > 0 {
		declared = float64(request.ContentLength)
	}
	if declared > float64(limit) {
		cancelBody(request)
		return nil, nil
	}
	initial := 0
	if declared >= 0 && declared <= float64(limit) && declared == math.Trunc(declared) {
		initial = int(declared)
	}
	buffer := make([]byte, 0, initial)
	if request.Body != nil {
		// Cancelling closes the body and ends the pending read.
		stop := context.AfterFunc(signal, func() { _ = request.Body.Close() })
		defer stop()
		chunk := make([]byte, 64*1024)
		for {
			n, err := request.Body.Read(chunk)
			if n > 0 {
				if int64(len(buffer))+int64(n) > limit {
					cancelBody(request)
					return nil, nil
				}
				buffer = append(buffer, chunk[:n]...)
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				if aborted := cancelled(signal); aborted != nil {
					return nil, aborted
				}
				return nil, err
			}
		}
	}
	if err := cancelled(signal); err != nil {
		return nil, err
	}
	return buffer, nil
}

var (
	jsDecimalLiteral = regexp.MustCompile(`^[+-]?(?:Infinity|(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?)$`)
	jsRadixLiteral   = regexp.MustCompile(`^0(?:[xX]([0-9a-fA-F]+)|[oO]([0-7]+)|[bB]([01]+))$`)
)

// jsNumber is JavaScript `Number(string)`: NaN for text that is not a
// numeric literal, 0 for blank text.
func jsNumber(text string) float64 {
	text = jsTrim(text)
	if text == "" {
		return 0
	}
	if match := jsRadixLiteral.FindStringSubmatch(text); match != nil {
		digits, base := match[1], 16
		if match[2] != "" {
			digits, base = match[2], 8
		} else if match[3] != "" {
			digits, base = match[3], 2
		}
		value, _ := new(big.Int).SetString(digits, base)
		number, _ := new(big.Float).SetInt(value).Float64()
		return number
	}
	if !jsDecimalLiteral.MatchString(text) {
		return math.NaN()
	}
	switch strings.TrimLeft(text, "+-") {
	case "Infinity":
		if strings.HasPrefix(text, "-") {
			return math.Inf(-1)
		}
		return math.Inf(1)
	}
	number, err := strconv.ParseFloat(text, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return math.NaN()
	}
	return number
}

// encodeLine is `JSON.stringify(line)` followed by a newline.
func encodeLine(line DeepseekChatImportLine) []byte {
	return []byte(sf.Stringify(jsonValue(line)) + "\n")
}

func failure(reason DeepseekChatImportFailureReason, message string) *connection.Response {
	return &connection.Response{Status: http.StatusOK, Header: ndjsonHeaders(), Body: strings.NewReader(string(encodeLine(outcomeLine(reason, message))))}
}
