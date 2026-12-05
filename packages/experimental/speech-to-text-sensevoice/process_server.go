// Port of DSH packages/experimental/speech-to-text-sensevoice/src/process-server.ts.
//
// Authenticated loopback transport for one serial native recognizer.

package speechtotextsensevoice

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

// Transcriber is synchronous inference owned by the recognition process.
type Transcriber func(audio []byte, language string) (speechtotext.Transcript, error)

// failure is the worker's error body; `code` marks input rejections.
type failure struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// RecognitionServer is the listening recognition server.
type RecognitionServer struct {
	Server   *http.Server
	Listener net.Listener
	Port     int
}

// Close closes the listener and every connection.
func (s *RecognitionServer) Close() error { return s.Server.Close() }

// StartRecognitionServer binds an ephemeral loopback listener; model loading
// completes before readiness is published. token is the private per-process
// authentication secret and maxAudioBytes the maximum retained request bytes.
func StartRecognitionServer(token string, maxAudioBytes float64, transcribe Transcriber) (*RecognitionServer, error) {
	expected := []byte("Bearer " + token)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(status int, value any) {
			data, _ := json.Marshal(value)
			w.Header().Set("content-type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(data)
		}
		authorization := []byte(r.Header.Get("authorization"))
		if len(authorization) != len(expected) || subtle.ConstantTimeCompare(authorization, expected) != 1 {
			_, _ = io.Copy(io.Discard, r.Body)
			reply(401, failure{Error: "Unauthorized"})
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/transcribe" {
			_, _ = io.Copy(io.Discard, r.Body)
			reply(404, failure{Error: "Unknown endpoint"})
			return
		}
		length, err := strconv.ParseInt(r.Header.Get("content-length"), 10, 64)
		if err != nil || length < 46 || float64(length) > maxAudioBytes {
			_, _ = io.Copy(io.Discard, r.Body)
			reply(413, failure{Error: "Invalid speech audio size", Code: "invalid-input"})
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			reply(500, failure{Error: err.Error()})
			return
		}
		language := "auto"
		if values, ok := r.URL.Query()["language"]; ok && len(values) > 0 {
			language = values[0]
		}
		transcript, err := transcribe(body, language)
		if err != nil {
			var input *SpeechInputError
			if errors.As(err, &input) {
				reply(400, failure{Error: err.Error(), Code: "invalid-input"})
			} else {
				reply(500, failure{Error: err.Error()})
			}
			return
		}
		reply(200, transcript)
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	server := &http.Server{Handler: handler}
	go func() { _ = server.Serve(listener) }()
	return &RecognitionServer{Server: server, Listener: listener, Port: listener.Addr().(*net.TCPAddr).Port}, nil
}
