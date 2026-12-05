// Replays the recorded Codex WebSocket scenarios (testdata/pi-ai-wire.json,
// `via: "codex-websocket"`) against a local WebSocket server built from the
// same scripted frames the recorder fed pi-ai's fake socket.
//
// The only substitution is the endpoint: the golden records pi-ai dialing
// wss://chatgpt.com/..., and the replay dials the test server and compares the
// request path instead of the host.

package llmpiai

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type wireWSScenario struct {
	API      string          `json:"api"`
	Name     string          `json:"name"`
	Provider string          `json:"provider"`
	Via      string          `json:"via"`
	Model    json.RawMessage `json:"model"`
	Options  struct {
		APIKey    *string `json:"apiKey"`
		SessionID *string `json:"sessionId"`
		Transport *string `json:"transport"`
	} `json:"options"`
	Connects []struct {
		Fail bool `json:"fail"`
	} `json:"connects"`
	Sends []struct {
		Frames []json.RawMessage `json:"frames"`
		Close  *struct {
			Code   int    `json:"code"`
			Reason string `json:"reason"`
		} `json:"close"`
	} `json:"sends"`
	Sockets []struct {
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
		Sent    []json.RawMessage `json:"sent"`
	} `json:"sockets"`
	Turns []struct {
		Context json.RawMessage `json:"context"`
		Events  []wireEvent     `json:"events"`
		Final   json.RawMessage `json:"final"`
	} `json:"turns"`
	Requests []wireRequest `json:"requests"`
}

// websocketGoldensFrom decodes the WebSocket-transport scenarios out of the
// wire golden file.
func websocketGoldensFrom(t *testing.T) []wireWSScenario {
	t.Helper()
	raw, err := os.ReadFile(wireGoldenPath)
	if err != nil {
		t.Fatalf("read %s: %v", wireGoldenPath, err)
	}
	var golden struct {
		Scenarios []wireWSScenario `json:"scenarios"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("decode golden: %v", err)
	}
	out := make([]wireWSScenario, 0, len(golden.Scenarios))
	for _, scenario := range golden.Scenarios {
		if scenario.Via == "codex-websocket" {
			out = append(out, scenario)
		}
	}
	return out
}

// wsScriptServer is the recorded transport as a real WebSocket endpoint: a
// connection pops the next connect outcome, and each received frame answers
// with the next scripted frame set.
// wsConnRecord is one WebSocket connection attempt.
type wsConnRecord struct {
	path     string
	headers  http.Header
	accepted bool
}

type wsScriptServer struct {
	t        *testing.T
	ssBody   string
	mu       sync.Mutex
	connects []bool
	sends    []struct {
		frames []json.RawMessage
		close  *struct {
			code   int
			reason string
		}
	}
	requests []wireRequest
	// received holds each connection's request frames in order.
	received []json.RawMessage
	// conns holds every connection attempt in order (a failed handshake has
	// the request but no accepted socket).
	conns []wsConnRecord
}

func (s *wsScriptServer) nextConnect() (bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.connects) == 0 {
		return false, false
	}
	outcome := s.connects[0]
	s.connects = s.connects[1:]
	return outcome, true
}

func (s *wsScriptServer) nextSend() ([]json.RawMessage, func(*websocket.Conn), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sends) == 0 {
		return nil, nil, false
	}
	entry := s.sends[0]
	s.sends = s.sends[1:]
	var onClose func(*websocket.Conn)
	if entry.close != nil {
		code, reason := entry.close.code, entry.close.reason
		onClose = func(conn *websocket.Conn) {
			_ = conn.Close(websocket.StatusCode(code), reason)
		}
	}
	return entry.frames, onClose, true
}

func (s *wsScriptServer) recordRequest(request wireRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, request)
}

func (s *wsScriptServer) handle(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Upgrade") == "" {
		// The SSE fallback request.
		body, _ := io.ReadAll(r.Body)
		headers := map[string]string{}
		for name, values := range r.Header {
			headers[strings.ToLower(name)] = values[0]
		}
		s.recordRequest(wireRequest{URL: r.URL.String(), Method: r.Method, Headers: headers, Body: strPtr(string(body))})
		response := s.sseResponse(r)
		w.Header().Set("content-type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, response)
		return
	}
	fail, known := s.nextConnect()
	s.mu.Lock()
	record := wsConnRecord{path: r.URL.Path, headers: r.Header.Clone()}
	s.conns = append(s.conns, record)
	s.mu.Unlock()
	if !known || fail {
		http.Error(w, "scripted connection failure", http.StatusBadGateway)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")
	s.mu.Lock()
	s.conns[len(s.conns)-1].accepted = true
	s.mu.Unlock()
	ctx := r.Context()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var frame json.RawMessage = append(json.RawMessage(nil), data...)
		s.mu.Lock()
		s.received = append(s.received, frame)
		s.mu.Unlock()
		frames, onClose, ok := s.nextSend()
		if !ok {
			return
		}
		for _, frame := range frames {
			if err := conn.Write(ctx, websocket.MessageText, frame); err != nil {
				return
			}
		}
		if onClose != nil {
			onClose(conn)
			return
		}
	}
}

// sseResponse is the canned SSE body for a fallback request (the recorder's
// `sseRespond` output is the same Responses text stream the SSE scenarios use).
func (s *wsScriptServer) sseResponse(r *http.Request) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ssBody
}

func TestCodexWebSocketMatchesPiAiFrames(t *testing.T) {
	scenarios := websocketGoldensFrom(t)
	if len(scenarios) == 0 {
		t.Fatal("no WebSocket scenario in the golden")
	}
	for _, scenario := range scenarios {
		scenario := scenario
		t.Run(scenario.Name, func(t *testing.T) {
			resetCodexWebSocketState()
			t.Cleanup(resetCodexWebSocketState)
			server := &wsScriptServer{t: t, ssBody: sseTextForCodexGolden()}
			for _, connect := range scenario.Connects {
				server.connects = append(server.connects, connect.Fail)
			}
			for _, send := range scenario.Sends {
				entry := struct {
					frames []json.RawMessage
					close  *struct {
						code   int
						reason string
					}
				}{frames: send.Frames}
				if send.Close != nil {
					entry.close = &struct {
						code   int
						reason string
					}{code: send.Close.Code, reason: send.Close.Reason}
				}
				server.sends = append(server.sends, entry)
			}
			httpServer := httptest.NewServer(http.HandlerFunc(server.handle))
			defer httpServer.Close()

			var modelEntry piModelJSON
			if err := json.Unmarshal(scenario.Model, &modelEntry); err != nil {
				t.Fatalf("decode model: %v", err)
			}
			model, err := modelEntry.model()
			if err != nil {
				t.Fatalf("model: %v", err)
			}
			// The recorded endpoint is chatgpt.com; the replay dials the test
			// server and compares the path (see the file comment).
			model.BaseURL = httpServer.URL + "/backend-api"
			options := piStreamOptions{APIKey: scenario.Options.APIKey}
			if scenario.Options.SessionID != nil {
				options.SessionID = *scenario.Options.SessionID
			}
			if scenario.Options.Transport != nil {
				options.Transport = *scenario.Options.Transport
			}
			var allEvents []piEvent
			for turnIndex, turn := range scenario.Turns {
				context := decodeWireContext(t, turn.Context)
				events := []piEvent{}
				for event := range streamOpenAICodexResponses(&http.Client{Timeout: 10 * time.Second}, model, normalizeContext(context), options) {
					events = append(events, event)
				}
				compareEvents(t, turn.Events, events)
				compareFinal(t, turn.Final, events)
				allEvents = append(allEvents, events...)
				if len(events) == 0 {
					t.Fatalf("turn %d produced no event", turnIndex)
				}
			}

			// The frames the implementation sent are the recorded ones.
			expectedFrames := make([]json.RawMessage, 0)
			for _, socket := range scenario.Sockets {
				expectedFrames = append(expectedFrames, socket.Sent...)
			}
			if len(expectedFrames) != len(server.received) {
				t.Fatalf("sent frame count: want %d, got %d", len(expectedFrames), len(server.received))
			}
			for index := range expectedFrames {
				want := canonicalJSON(t, expectedFrames[index])
				got := canonicalJSON(t, server.received[index])
				if want != got {
					t.Errorf("frame %d differs:\n want %s\n  got %s", index, want, got)
				}
			}
			// Handshake headers and path.
			if len(server.conns) != len(scenario.Sockets) {
				t.Fatalf("connection count: want %d, got %d", len(scenario.Sockets), len(server.conns))
			}
			for index, socket := range scenario.Sockets {
				wantPath := socketURLPath(t, socket.URL)
				if got := server.conns[index].path; got != wantPath {
					t.Errorf("connection %d path: want %s, got %s", index, wantPath, got)
				}
				headers := server.conns[index].headers
				for name, want := range socket.Headers {
					if name == "user-agent" {
						// pi-ai reports its Node runtime; this build reports Go
						// (documented deviation, same header).
						continue
					}
					if got := headers.Get(name); !strings.EqualFold(got, want) {
						t.Errorf("connection %d header %s: want %q, got %q", index, name, want, got)
					}
				}
			}
			// The SSE fallback request, when the script produced one.
			if len(scenario.Requests) != len(server.requests) {
				t.Fatalf("fallback request count: want %d, got %d", len(scenario.Requests), len(server.requests))
			}
			for index, want := range scenario.Requests {
				got := server.requests[index]
				if !strings.HasSuffix(got.URL, pathOfURL(t, want.URL)) {
					t.Errorf("fallback request %d url: want %s, got %s", index, want.URL, got.URL)
				}
				if want.Body != nil && got.Body != nil && *want.Body != *got.Body {
					t.Errorf("fallback request %d body differs:\n want %s\n  got %s", index, *want.Body, *got.Body)
				}
			}
		})
	}
}

// sseTextForCodexGolden is the Responses text stream the fallback scenario's
// canned reply carries (responsesTextBody in tools/dshgolden/pi-ai-wire.mjs).
func sseTextForCodexGolden() string {
	frames := []string{
		`{"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","content":[]}}`,
		`{"type":"response.output_text.delta","output_index":0,"item_id":"msg_1","delta":"Hello"}`,
		`{"type":"response.output_text.delta","output_index":0,"item_id":"msg_1","delta":" there"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Hello there"}]}}`,
		`{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[],"usage":{"input_tokens":20,"output_tokens":6,"input_tokens_details":{"cached_tokens":4},"output_tokens_details":{"reasoning_tokens":0},"total_tokens":26}}}`,
	}
	var b strings.Builder
	for _, frame := range frames {
		b.WriteString("data: " + frame + "\n\n")
	}
	return b.String()
}

func canonicalJSON(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	parsed, err := jsParse(raw)
	if err != nil {
		t.Fatalf("parse json %s: %v", raw, err)
	}
	return jsStringify(parsed)
}

func socketURLPath(t *testing.T, raw string) string {
	t.Helper()
	parsed, err := parseURL(raw)
	if err != nil {
		t.Fatalf("parse socket url %q: %v", raw, err)
	}
	return parsed.Path
}

func pathOfURL(t *testing.T, raw string) string {
	t.Helper()
	return socketURLPath(t, raw)
}
