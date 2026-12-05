// Port of DSH packages/experimental/deepseek-chat-import/tests/upload.host.spec.ts.

package deepseekchatimport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

var uploadWorkspace = DeepseekChatImportWorkspace{ID: "w1", Path: "/work", AttachSession: func(session.SessionID) error { return nil }}

var uploadResult = DeepseekChatImportResult{
	WorkspaceID: "w1", WorkspacePath: "/work", SessionIDs: []string{"s1"}, ConversationCount: 1, OmittedByLimit: 0, Skipped: []DeepseekChatImportSkip{},
}

const successLineJSON = `{"type":"outcome","outcome":{"ok":true,"value":{"workspaceId":"w1","workspacePath":"/work","sessionIds":["s1"],"conversationCount":1,"omittedByLimit":0,"skipped":[]}}}`

// uploadRoute is a route over a stand-in for the service's single import slot.
type uploadRoute struct {
	fetch    func(*http.Request) (*connection.Response, error)
	mu       sync.Mutex
	imported [][]byte
	failures []error
	held     context.CancelCauseFunc
}

func newUploadRoute(override func(*UploadRouteHandler, *uploadRoute)) *uploadRoute {
	route := &uploadRoute{}
	handler := UploadRouteHandler{
		MaxUploadBytes: 64,
		Claim: func() *ImportClaim {
			route.mu.Lock()
			defer route.mu.Unlock()
			if route.held != nil {
				return nil
			}
			ctx, cancel := context.WithCancelCause(context.Background())
			route.held = cancel
			return &ImportClaim{Context: ctx, Release: func() {
				route.mu.Lock()
				route.held = nil
				route.mu.Unlock()
			}}
		},
		Workspace: func(id string) (DeepseekChatImportWorkspace, bool) {
			if id == "w1" {
				return uploadWorkspace, true
			}
			return DeepseekChatImportWorkspace{}, false
		},
		Import: func(_ context.Context, archive []byte, _ DeepseekChatImportWorkspace, onProgress func(done, total int)) (*DeepseekChatImportResult, error) {
			route.mu.Lock()
			route.imported = append(route.imported, archive)
			route.mu.Unlock()
			onProgress(0, 1)
			onProgress(1, 1)
			result := uploadResult
			return &result, nil
		},
		Failed: func(err error) {
			route.mu.Lock()
			route.failures = append(route.failures, err)
			route.mu.Unlock()
		},
	}
	if override != nil {
		override(&handler, route)
	}
	route.fetch = CreateUploadRoute(handler)
	return route
}

func (r *uploadRoute) unload() {
	r.mu.Lock()
	held := r.held
	r.mu.Unlock()
	if held != nil {
		held(errors.New("unloaded"))
	}
}

func (r *uploadRoute) busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.held != nil
}

func (r *uploadRoute) importedTexts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []string{}
	for _, data := range r.imported {
		out = append(out, string(data))
	}
	return out
}

type uploadOptions struct {
	workspaceID *string
	contentType string
	headers     map[string]string
	ctx         context.Context
}

func workspaceQuery(id string) uploadOptions { return uploadOptions{workspaceID: &id} }

func uploadRequest(body io.Reader, options uploadOptions) *http.Request {
	query := ""
	if options.workspaceID != nil {
		query = "?workspaceId=" + *options.workspaceID
	}
	if body == nil {
		body = http.NoBody
	}
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+UploadPath+query, body)
	// A Fetch Request built from a string body carries no content-length header.
	request.ContentLength = -1
	contentType := options.contentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	request.Header.Set("content-type", contentType)
	for key, value := range options.headers {
		request.Header.Set(key, value)
	}
	if options.ctx != nil {
		request = request.WithContext(options.ctx)
	}
	return request
}

// chunkStream is a body that streams chunks; it ends unless open is set, and
// then blocks until it is closed. closeErr is what Close reports.
type chunkStream struct {
	mu       sync.Mutex
	chunks   [][]byte
	open     bool
	closed   chan struct{}
	once     sync.Once
	closeErr error
}

func newStream(open bool, chunks ...string) *chunkStream {
	stream := &chunkStream{open: open, closed: make(chan struct{})}
	for _, chunk := range chunks {
		stream.chunks = append(stream.chunks, []byte(chunk))
	}
	return stream
}

func (s *chunkStream) Read(p []byte) (int, error) {
	s.mu.Lock()
	if len(s.chunks) > 0 {
		n := copy(p, s.chunks[0])
		if n == len(s.chunks[0]) {
			s.chunks = s.chunks[1:]
		} else {
			s.chunks[0] = s.chunks[0][n:]
		}
		s.mu.Unlock()
		return n, nil
	}
	s.mu.Unlock()
	if !s.open {
		return 0, io.EOF
	}
	<-s.closed
	return 0, errors.New("http: invalid Read on closed Body")
}

func (s *chunkStream) Close() error {
	s.once.Do(func() { close(s.closed) })
	return s.closeErr
}

func readLines(t *testing.T, response *connection.Response) []any {
	t.Helper()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("body: %v", err)
	}
	out := []any{}
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" {
			continue
		}
		var value any
		if err := json.Unmarshal([]byte(line), &value); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		out = append(out, value)
	}
	return out
}

func mustFetch(t *testing.T, route *uploadRoute, request *http.Request) *connection.Response {
	t.Helper()
	response, err := route.fetch(request)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	return response
}

func failureLines(reason, message string) string {
	encoded, _ := json.Marshal([]any{map[string]any{"type": "outcome", "outcome": map[string]any{"ok": false, "error": map[string]any{"reason": reason, "message": message}}}})
	return string(encoded)
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestCreateUploadRoute(t *testing.T) {
	t.Run("imports the buffered body and streams progress lines before the outcome", func(t *testing.T) {
		route := newUploadRoute(nil)
		response := mustFetch(t, route, uploadRequest(newStream(false, "abc", "def"), workspaceQuery("w1")))
		if response.Header.Get("content-type") != "application/x-ndjson; charset=utf-8" || response.Header.Get("cache-control") != "no-store, no-transform" {
			t.Fatalf("headers = %v", response.Header)
		}
		expectJSON(t, readLines(t, response), `[{"type":"progress","done":0,"total":1},{"type":"progress","done":1,"total":1},`+successLineJSON+`]`)
		readLines(t, mustFetch(t, route, uploadRequest(nil, workspaceQuery("w1"))))
		if texts := route.importedTexts(); len(texts) != 2 || texts[0] != "abcdef" || texts[1] != "" {
			t.Fatalf("imported = %q", texts)
		}
	})

	t.Run("validates the request before reading the body", func(t *testing.T) {
		route := newUploadRoute(nil)
		plain := workspaceQuery("w1")
		plain.contentType = "text/plain"
		if status := mustFetch(t, route, uploadRequest(strings.NewReader("x"), plain)).Status; status != 415 {
			t.Fatalf("status = %d", status)
		}
		if status := mustFetch(t, route, uploadRequest(strings.NewReader("x"), uploadOptions{})).Status; status != 400 {
			t.Fatalf("status = %d", status)
		}
		if status := mustFetch(t, route, uploadRequest(strings.NewReader("x"), workspaceQuery(""))).Status; status != 400 {
			t.Fatalf("status = %d", status)
		}
		expectJSON(t, readLines(t, mustFetch(t, route, uploadRequest(strings.NewReader("x"), workspaceQuery("missing")))),
			failureLines("workspace-not-found", "workspace missing does not exist"))
		if route.busy() {
			t.Fatal("the slot is still held")
		}
	})

	t.Run("rejects archives above the limit by declared length or by streamed bytes", func(t *testing.T) {
		route := newUploadRoute(func(handler *UploadRouteHandler, _ *uploadRoute) { handler.MaxUploadBytes = 4 })
		tooLarge := failureLines("too-large", "the archive exceeds 4 bytes")
		declared := workspaceQuery("w1")
		declared.headers = map[string]string{"content-length": "5"}
		expectJSON(t, readLines(t, mustFetch(t, route, uploadRequest(strings.NewReader("12345"), declared))), tooLarge)
		expectJSON(t, readLines(t, mustFetch(t, route, uploadRequest(strings.NewReader("12345"), workspaceQuery("w1")))), tooLarge)
		expectJSON(t, readLines(t, mustFetch(t, route, uploadRequest(newStream(false, "123", "45"), workspaceQuery("w1")))), tooLarge)
		last := readLines(t, mustFetch(t, route, uploadRequest(newStream(false, "1234"), workspaceQuery("w1"))))
		expectJSON(t, last[len(last)-1], successLineJSON)
		if len(route.importedTexts()) != 1 {
			t.Fatalf("imported = %q", route.importedTexts())
		}
	})

	t.Run("fills one buffer sized from the declared length and grows it when the body is longer", func(t *testing.T) {
		route := newUploadRoute(nil)
		for _, item := range []struct {
			declared string
			chunks   []string
		}{{"2", []string{"abc", "defgh"}}, {"20", []string{"abc"}}, {"6", []string{"abc", "def"}}, {"bogus", []string{"xy"}}} {
			options := workspaceQuery("w1")
			options.headers = map[string]string{"content-length": item.declared}
			readLines(t, mustFetch(t, route, uploadRequest(newStream(false, item.chunks...), options)))
		}
		expectJSON(t, route.importedTexts(), `["abcdefgh","abc","abcdef","xy"]`)
	})

	t.Run("runs one import at a time", func(t *testing.T) {
		pending := make(chan struct{})
		route := newUploadRoute(func(handler *UploadRouteHandler, _ *uploadRoute) {
			handler.Import = func(context.Context, []byte, DeepseekChatImportWorkspace, func(int, int)) (*DeepseekChatImportResult, error) {
				<-pending
				result := uploadResult
				return &result, nil
			}
		})
		first := mustFetch(t, route, uploadRequest(strings.NewReader("a"), workspaceQuery("w1")))
		expectJSON(t, readLines(t, mustFetch(t, route, uploadRequest(strings.NewReader("b"), workspaceQuery("w1")))), failureLines("busy", "another import is running"))
		close(pending)
		expectJSON(t, readLines(t, first), `[`+successLineJSON+`]`)
		waitFor(t, func() bool { return !route.busy() })
		expectJSON(t, readLines(t, mustFetch(t, route, uploadRequest(strings.NewReader("c"), workspaceQuery("w1")))), `[`+successLineJSON+`]`)
	})

	t.Run("answers archive failures with their reason and ends the body with any other error", func(t *testing.T) {
		failing := newUploadRoute(func(handler *UploadRouteHandler, _ *uploadRoute) {
			handler.Import = func(context.Context, []byte, DeepseekChatImportWorkspace, func(int, int)) (*DeepseekChatImportResult, error) {
				return nil, &ExportSourceError{Reason: ReasonMissingManifest, Message: "the archive has no manifest.json"}
			}
		})
		expectJSON(t, readLines(t, mustFetch(t, failing, uploadRequest(strings.NewReader("x"), workspaceQuery("w1")))),
			failureLines("missing-manifest", "the archive has no manifest.json"))
		gone := errors.New("disk gone")
		broken := newUploadRoute(func(handler *UploadRouteHandler, _ *uploadRoute) {
			handler.Import = func(context.Context, []byte, DeepseekChatImportWorkspace, func(int, int)) (*DeepseekChatImportResult, error) {
				return nil, gone
			}
		})
		response := mustFetch(t, broken, uploadRequest(strings.NewReader("x"), workspaceQuery("w1")))
		if _, err := io.ReadAll(response.Body); !errors.Is(err, gone) {
			t.Fatalf("body error = %v", err)
		}
		broken.mu.Lock()
		failures := append([]error{}, broken.failures...)
		broken.mu.Unlock()
		if len(failures) != 1 || failures[0] != gone {
			t.Fatalf("failures = %v", failures)
		}
		waitFor(t, func() bool { return !broken.busy() })
	})

	t.Run("aborts the import when the answer is cancelled, the request ends, or the service unloads", func(t *testing.T) {
		var mu sync.Mutex
		seen := []bool{}
		stopped := make(chan struct{}, 3)
		var late func()
		route := newUploadRoute(func(handler *UploadRouteHandler, _ *uploadRoute) {
			handler.Import = func(ctx context.Context, _ []byte, _ DeepseekChatImportWorkspace, onProgress func(int, int)) (*DeepseekChatImportResult, error) {
				mu.Lock()
				index := len(seen)
				seen = append(seen, false)
				late = func() { onProgress(1, 1) }
				mu.Unlock()
				<-ctx.Done()
				mu.Lock()
				seen[index] = ctx.Err() != nil
				mu.Unlock()
				stopped <- struct{}{}
				if index == 1 {
					return nil, &ExportSourceError{Reason: ReasonBusy, Message: "late reason"}
				}
				return nil, context.Cause(ctx)
			}
		})
		cancelled := mustFetch(t, route, uploadRequest(strings.NewReader("a"), workspaceQuery("w1")))
		if err := cancelled.Body.(io.Closer).Close(); err != nil {
			t.Fatal(err)
		}
		<-stopped
		// Progress reported after cancellation is dropped.
		mu.Lock()
		report := late
		mu.Unlock()
		report()
		if data, err := io.ReadAll(cancelled.Body); err != nil || len(data) != 0 {
			t.Fatalf("cancelled body = %q %v", data, err)
		}
		waitFor(t, func() bool { return !route.busy() })
		unloaded := mustFetch(t, route, uploadRequest(strings.NewReader("b"), workspaceQuery("w1")))
		route.unload()
		expectJSON(t, readLines(t, unloaded), `[]`)
		waitFor(t, func() bool { return !route.busy() })
		ctx, abort := context.WithCancel(context.Background())
		options := workspaceQuery("w1")
		options.ctx = ctx
		ended := mustFetch(t, route, uploadRequest(strings.NewReader("c"), options))
		abort()
		if data, err := io.ReadAll(ended.Body); err != nil || len(data) != 0 {
			t.Fatalf("ended body = %q %v", data, err)
		}
		mu.Lock()
		defer mu.Unlock()
		expectJSON(t, seen, `[true,true,true]`)
	})

	t.Run("stops reading the body when the service unloads", func(t *testing.T) {
		refusing := newStream(true, "ab")
		refusing.closeErr = errors.New("the source cannot cancel")
		for _, body := range []*chunkStream{newStream(true, "ab"), refusing} {
			route := newUploadRoute(nil)
			type outcome struct {
				response *connection.Response
				err      error
			}
			pending := make(chan outcome, 1)
			go func() {
				response, err := route.fetch(uploadRequest(body, workspaceQuery("w1")))
				pending <- outcome{response, err}
			}()
			waitFor(t, route.busy)
			route.unload()
			result := <-pending
			if result.err == nil || result.err.Error() != "unloaded" {
				t.Fatalf("fetch = %+v", result)
			}
			if route.busy() || len(route.importedTexts()) != 0 {
				t.Fatalf("busy %v imported %q", route.busy(), route.importedTexts())
			}
		}
	})
}
