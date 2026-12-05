// Port of DSH packages/experimental/text-to-speech-deepseek/tests/service-double.ts:
// a loopback double of the DeepSeek speech synthesis API (httptest; no real
// DeepSeek endpoint is contacted).

package texttospeechdeepseek

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// recordedRequest is one request as the service received it.
type recordedRequest struct {
	path    string
	headers http.Header
	body    map[string]any

	mu     sync.Mutex
	closed bool
}

func (r *recordedRequest) isClosed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

// reply is the response behavior for one request; the last reply repeats.
type reply func(recorded *recordedRequest, w http.ResponseWriter, r *http.Request)

type double struct {
	baseURL  string
	endpoint string

	mu       sync.Mutex
	requests []*recordedRequest
}

func (d *double) all() []*recordedRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]*recordedRequest(nil), d.requests...)
}

// serviceDouble starts a listener owned by the current test.
func serviceDouble(t *testing.T, replies ...reply) *double {
	t.Helper()
	d := &double{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		recorded := &recordedRequest{path: r.URL.Path, headers: r.Header.Clone()}
		_ = json.Unmarshal(data, &recorded.body)
		d.mu.Lock()
		d.requests = append(d.requests, recorded)
		index := min(len(d.requests), len(replies)) - 1
		d.mu.Unlock()
		replies[index](recorded, w, r)
	}))
	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})
	d.baseURL = server.URL
	d.endpoint = server.URL + "/v1/tools/tts"
	return d
}

// hold keeps the reply open until the client closes the connection.
func hold(recorded *recordedRequest, r *http.Request) {
	<-r.Context().Done()
	recorded.mu.Lock()
	recorded.closed = true
	recorded.mu.Unlock()
}

// audio is a successful reply streaming the chunks as raw PCM.
func audio(chunks ...[]byte) reply {
	return func(_ *recordedRequest, w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "audio/pcm")
		w.WriteHeader(200)
		for _, chunk := range chunks {
			_, _ = w.Write(chunk)
			w.(http.Flusher).Flush()
		}
	}
}

// jsonReply sends a JSON body.
func jsonReply(status int, body any) reply {
	return func(_ *recordedRequest, w http.ResponseWriter, _ *http.Request) {
		data, _ := json.Marshal(body)
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(data)
	}
}

// failed is an error reply in the service's error format.
func failed(status int, message string) reply {
	return jsonReply(status, map[string]any{"error": map[string]any{
		"message": message, "type": "invalid_request_error", "param": nil, "code": "invalid_request_error",
	}})
}

// raw sends the body as is, without a content type.
func raw(status int, text string) reply {
	return func(_ *recordedRequest, w http.ResponseWriter, _ *http.Request) {
		w.Header()["Content-Type"] = nil
		w.WriteHeader(status)
		_, _ = io.WriteString(w, text)
	}
}

// destroy breaks the connection before any reply.
func destroy(_ *recordedRequest, w http.ResponseWriter, _ *http.Request) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		_ = conn.Close()
	}
}

// cut starts the audio and then destroys the socket, as the service does when
// synthesis fails midway.
func cut(chunk []byte) reply {
	return func(_ *recordedRequest, w http.ResponseWriter, _ *http.Request) {
		conn, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		_, _ = buffered.WriteString("HTTP/1.1 200 OK\r\ncontent-type: audio/pcm\r\ntransfer-encoding: chunked\r\n\r\n")
		_, _ = buffered.WriteString(chunkHeader(len(chunk)))
		_, _ = buffered.Write(chunk)
		_, _ = buffered.WriteString("\r\n")
		_ = buffered.Flush()
		if tcp, ok := conn.(*net.TCPConn); ok {
			_ = tcp.SetLinger(0)
		}
		_ = conn.Close()
	}
}

func chunkHeader(n int) string {
	const digits = "0123456789abcdef"
	if n == 0 {
		return "0\r\n"
	}
	var out []byte
	for ; n > 0; n /= 16 {
		out = append([]byte{digits[n%16]}, out...)
	}
	return string(out) + "\r\n"
}

// stalled starts the audio and never finishes it.
func stalled(chunk []byte) reply {
	return func(recorded *recordedRequest, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "audio/pcm")
		w.WriteHeader(200)
		_, _ = w.Write(chunk)
		w.(http.Flusher).Flush()
		hold(recorded, r)
	}
}

// silent never answers; the listener closes the socket at teardown.
func silent(recorded *recordedRequest, _ http.ResponseWriter, r *http.Request) { hold(recorded, r) }
