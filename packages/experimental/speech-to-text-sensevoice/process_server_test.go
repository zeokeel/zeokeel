// Port of DSH packages/experimental/speech-to-text-sensevoice/tests/process-server.spec.ts:
// the private recognizer admits only authenticated bounded audio requests.

package speechtotextsensevoice

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"testing"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

func TestServesTranscriptsOnAnEphemeralLoopbackPortAndRejectsUnauthorizedOrInvalidRequests(t *testing.T) {
	var mu sync.Mutex
	var calls [][2]any
	var fail []error
	transcribe := func(audio []byte, language string) (speechtotext.Transcript, error) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, [2]any{append([]byte(nil), audio...), language})
		if len(fail) > 0 {
			err := fail[0]
			fail = fail[1:]
			return speechtotext.Transcript{}, err
		}
		return speechtotext.Transcript{Text: "hello", AudioSeconds: 1, InferenceSeconds: 0.1}, nil
	}
	server, err := StartRecognitionServer("private-token", 100, transcribe)
	must(t, err)
	t.Cleanup(func() { _ = server.Close() })
	base := "http://127.0.0.1:" + strconv.Itoa(server.Port)
	send := func(method, path, token string, body []byte) (int, string) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		request, _ := http.NewRequest(method, base+path, reader)
		if token != "" {
			request.Header.Set("authorization", token)
		}
		response, err := http.DefaultClient.Do(request)
		must(t, err)
		defer response.Body.Close()
		data, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(data)
	}
	valid, body := "Bearer private-token", make([]byte, 46)
	for _, row := range []struct {
		method, path, token string
		body                []byte
		status              int
	}{
		{"GET", "/", "", nil, 401}, {"GET", "/", "Bearer another-token", nil, 401}, {"GET", "/missing", valid, nil, 404},
		{"POST", "/transcribe", valid, make([]byte, 101), 413}, {"POST", "/transcribe", valid, make([]byte, 1), 413},
	} {
		if status, _ := send(row.method, row.path, row.token, row.body); status != row.status {
			t.Fatalf("%s %s: %d", row.method, row.path, status)
		}
	}
	status, text := send("POST", "/transcribe?language=zh", valid, body)
	if status != 200 || text != `{"text":"hello","audioSeconds":1,"inferenceSeconds":0.1}` {
		t.Fatalf("good %d %s", status, text)
	}
	last := func() [2]any { mu.Lock(); defer mu.Unlock(); return calls[len(calls)-1] }
	if call := last(); !bytes.Equal(call[0].([]byte), body) || call[1] != "zh" {
		t.Fatalf("call %v", call)
	}
	mu.Lock()
	fail = []error{&SpeechInputError{Message: "bad audio"}, errors.New("native failure"), errors.New("native decode failed")}
	mu.Unlock()
	status, text = send("POST", "/transcribe", valid, body)
	if status != 400 || text != `{"error":"bad audio","code":"invalid-input"}` {
		t.Fatalf("bad %d %s", status, text)
	}
	if call := last(); call[1] != "auto" {
		t.Fatalf("language %v", call[1])
	}
	for _, message := range []string{"native failure", "native decode failed"} {
		status, text = send("POST", "/transcribe", valid, body)
		if status != 500 || text != `{"error":"`+message+`"}` {
			t.Fatalf("failure %d %s", status, text)
		}
	}
}
