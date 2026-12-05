// Port of DSH packages/client/connection/tests/http-bridge.host.spec.ts.

package connection

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"
)

// bridgeHandler is an inline ConnectionFetchHandler.
type bridgeHandler struct {
	mode  ConnectionRequestBodyMode
	fetch func(*http.Request) (*Response, error)
}

func (h bridgeHandler) RequestBodyMode(string, *url.URL) ConnectionRequestBodyMode { return h.mode }
func (h bridgeHandler) Fetch(r *http.Request, _ PeerScope) (*Response, error)      { return h.fetch(r) }

func bridgePeer(t *testing.T) PeerScope {
	return ok[*Peer](t)(NewPeer(newRoot(t), PeerOptions{Principal: OwnerPrincipal()}))
}

// recordingWriter is a ResponseWriter whose writes can be observed.
type recordingWriter struct {
	mu      sync.Mutex
	header  http.Header
	status  int
	body    bytes.Buffer
	writes  int
	onWrite func(n int)
}

func (w *recordingWriter) Header() http.Header {
	if w.header == nil {
		w.header = http.Header{}
	}
	return w.header
}
func (w *recordingWriter) WriteHeader(status int) { w.status = status }
func (w *recordingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.writes++
	n := w.writes
	w.body.Write(p)
	w.mu.Unlock()
	if w.onWrite != nil {
		w.onWrite(n)
	}
	return len(p), nil
}

func TestBridgeRefusesDeclaredOversizeRequest(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/api/session.prompt", bytes.NewReader(nil))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Content-Length", "999999")
	response := &recordingWriter{}
	err := Bridge(response, request, bridgeHandler{mode: BodyBuffered, fetch: func(*http.Request) (*Response, error) {
		return nil, errors.New("a rejected request must never reach the handler")
	}}, bridgePeer(t), 1000)
	if err != nil || response.status != 413 || response.header.Get("Connection") != "close" {
		t.Fatalf("status %d header %v err %v", response.status, response.header, err)
	}
}

func TestBridgeAbortsPendingRequestOnDisconnect(t *testing.T) {
	body := `{"type":"client-request","rpcId":"picker-1","method":"directoryPicker/pick","payload":{"args":{}}}`
	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodPost, "/api/directoryPicker/pick", bytes.NewReader([]byte(body))).WithContext(ctx)
	request.Header.Set("Content-Type", "application/json")
	started := make(chan struct{})
	var carrier context.Context
	done := make(chan error, 1)
	go func() {
		done <- Bridge(&recordingWriter{}, request, bridgeHandler{mode: BodyBuffered, fetch: func(r *http.Request) (*Response, error) {
			carrier = r.Context()
			close(started)
			<-carrier.Done()
			return jsonResponse(map[string]any{"aborted": carrier.Err() != nil})
		}}, bridgePeer(t), 1<<53)
	}()
	<-started
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if carrier.Err() == nil {
		t.Fatal("carrier signal not aborted")
	}
}

func TestBridgeStopsWritingMultipartAfterClientClose(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodGet, "/api/workspaceFiles/readBytes", nil).WithContext(ctx)
	payload := bytes.NewReader(make([]byte, 16*1024*1024))
	response := &recordingWriter{onWrite: func(n int) {
		if n == 1 {
			cancel()
		}
	}}
	err := Bridge(response, request, bridgeHandler{mode: BodyBuffered, fetch: func(*http.Request) (*Response, error) {
		return &Response{Status: 200, Header: http.Header{"Content-Type": {"multipart/form-data; boundary=x"}}, Body: payload}, nil
	}}, bridgePeer(t), 0)
	if err != nil || response.writes != 1 {
		t.Fatalf("writes %d err %v", response.writes, err)
	}
	if payload.Len() != 0 {
		t.Fatalf("body not drained: %d left", payload.Len())
	}
}

func TestBridgeDiscardsBytesAfterDisconnect(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodGet, "/api/workspaceFiles/readBytes", nil).WithContext(ctx)
	reader, writer := io.Pipe()
	response := &recordingWriter{onWrite: func(int) { t.Error("a disconnected response must not receive bytes") }}
	done := make(chan error, 1)
	go func() {
		done <- Bridge(response, request, bridgeHandler{mode: BodyBuffered, fetch: func(*http.Request) (*Response, error) {
			return &Response{Status: 200, Body: reader}, nil
		}}, bridgePeer(t), 0)
	}()
	cancel()
	time.Sleep(10 * time.Millisecond)
	_, _ = writer.Write([]byte{1})
	_ = writer.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestBridgeStreamsLargeRequestBeforeBodyEnds(t *testing.T) {
	reader, writer := io.Pipe()
	request := httptest.NewRequest(http.MethodPost, "/api/session/uploadFileBinary?sessionId=s1", reader)
	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set("Content-Length", strconv.FormatInt(int64(math.Ceil(2.19*float64(1<<30))), 10))
	started := make(chan struct{})
	var received []byte
	response := &recordingWriter{}
	done := make(chan error, 1)
	go func() {
		done <- Bridge(response, request, bridgeHandler{mode: BodyStreaming, fetch: func(r *http.Request) (*Response, error) {
			if r.Body == nil {
				return nil, errors.New("streaming request lost its body")
			}
			close(started)
			data, err := io.ReadAll(r.Body)
			received = data
			if err != nil {
				return nil, err
			}
			return textResponse(200, "stored"), nil
		}}, bridgePeer(t), 1)
	}()
	<-started
	if len(received) != 0 {
		t.Fatal("body consumed before it was sent")
	}
	_, _ = writer.Write([]byte{1, 2})
	_, _ = writer.Write([]byte{3, 4})
	_ = writer.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if response.status != 200 || !bytes.Equal(received, []byte{1, 2, 3, 4}) || response.body.String() != "stored" {
		t.Fatalf("status %d received %v body %q", response.status, received, response.body.String())
	}
}

func TestBridgeClosesUnreadStreamingRequestAfterEarlyResponse(t *testing.T) {
	reader, _ := io.Pipe()
	request := httptest.NewRequest(http.MethodPost, "/api/session/uploadFileBinary", reader)
	request.Header.Set("Content-Type", "application/json")
	response := &recordingWriter{}
	err := Bridge(response, request, bridgeHandler{mode: BodyStreaming, fetch: func(*http.Request) (*Response, error) {
		return &Response{Status: 415}, nil
	}}, bridgePeer(t), 1)
	if err != nil || response.status != 415 || response.header.Get("Connection") != "close" {
		t.Fatalf("status %d header %v err %v", response.status, response.header, err)
	}
}
