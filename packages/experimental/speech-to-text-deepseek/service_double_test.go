// Port of DSH packages/experimental/speech-to-text-deepseek/tests/service-double.ts:
// loopback double of the DeepSeek speech recognition API and canonical WAV
// recordings for provider specs.

package speechtotextdeepseek

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// recordedRequest is one request as the service received it.
type recordedRequest struct {
	path    string
	headers http.Header
	// file is the bytes of the multipart `file` field, or of the whole body
	// for another content type.
	file     []byte
	filename string
	fileType string
}

// reply is the response behavior for one request; the last reply repeats
// for later requests.
type reply func(request recordedRequest, w http.ResponseWriter, r *http.Request)

type double struct {
	baseURL  string
	endpoint string
	mu       sync.Mutex
	requests []recordedRequest
}

func (d *double) recorded() []recordedRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]recordedRequest(nil), d.requests...)
}

// serviceDouble starts a listener owned by the current test; it is closed at
// teardown, so its port is never released mid-test.
func serviceDouble(t *testing.T, replies ...reply) *double {
	t.Helper()
	d := &double{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		recorded := recordedRequest{path: r.URL.Path, headers: r.Header.Clone(), file: body}
		if mediaType, params, err := mime.ParseMediaType(r.Header.Get("content-type")); err == nil && mediaType == "multipart/form-data" {
			reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
			for {
				part, err := reader.NextPart()
				if err != nil {
					break
				}
				if part.FormName() == "file" {
					recorded.file, _ = io.ReadAll(part)
					recorded.filename = part.FileName()
					recorded.fileType = part.Header.Get("Content-Type")
				}
			}
		}
		d.mu.Lock()
		d.requests = append(d.requests, recorded)
		index := min(len(d.requests), len(replies)) - 1
		d.mu.Unlock()
		replies[index](recorded, w, r)
	}))
	t.Cleanup(server.Close)
	// Cleanups run last-first: drop open connections, so a silent reply
	// ends, before Close waits for outstanding requests.
	t.Cleanup(server.CloseClientConnections)
	d.baseURL = server.URL
	d.endpoint = server.URL + asrPath
	return d
}

func jsonReply(status int, body any) reply {
	return func(_ recordedRequest, w http.ResponseWriter, _ *http.Request) {
		data, _ := json.Marshal(body)
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(data)
	}
}

func recognized(text string, durationMs ...float64) reply {
	body := map[string]any{"request_id": "req-1", "text": text}
	if len(durationMs) > 0 {
		body["duration_ms"] = durationMs[0]
	}
	return jsonReply(200, body)
}

func failed(status int, message string) reply {
	return jsonReply(status, map[string]any{"error": map[string]any{"message": message, "type": "invalid_request_error", "param": nil, "code": "invalid_request_error"}})
}

func raw(status int, text string) reply {
	return func(_ recordedRequest, w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, text)
	}
}

// dropped closes the connection without answering.
var dropped reply = func(_ recordedRequest, w http.ResponseWriter, _ *http.Request) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		_ = conn.Close()
	}
}

// silent never answers; the client's cancellation or the teardown ends it.
var silent reply = func(_ recordedRequest, _ http.ResponseWriter, r *http.Request) {
	<-r.Context().Done()
}

// wave builds a canonical 16 kHz mono PCM16 WAV recording whose samples are
// a repeating ramp.
func wave(pcmBytes int) []byte {
	data := make([]byte, 44+pcmBytes)
	copy(data, "RIFF")
	binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-8))
	copy(data[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(data[16:], 16)
	binary.LittleEndian.PutUint16(data[20:], 1)
	binary.LittleEndian.PutUint16(data[22:], 1)
	binary.LittleEndian.PutUint32(data[24:], 16000)
	binary.LittleEndian.PutUint32(data[28:], 32000)
	binary.LittleEndian.PutUint16(data[32:], 2)
	binary.LittleEndian.PutUint16(data[34:], 16)
	copy(data[36:], "data")
	binary.LittleEndian.PutUint32(data[40:], uint32(pcmBytes))
	for index := 0; index < pcmBytes; index++ {
		data[44+index] = byte(index % 251)
	}
	return data
}
