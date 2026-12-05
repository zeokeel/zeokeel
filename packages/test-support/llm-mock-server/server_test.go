// Port of DSH packages/test-support/llm-mock-server/tests/server.spec.ts.

package llmmockserver_test

import (
	"context"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	llmmockserver "github.com/zeokeel/zeokeel/packages/test-support/llm-mock-server"
)

// running tracks servers to close after every test (DSH's afterEach).
var (
	runningMu sync.Mutex
	running   []*llmmockserver.Server
)

func track(t *testing.T, server *llmmockserver.Server) *llmmockserver.Server {
	t.Helper()
	runningMu.Lock()
	running = append(running, server)
	runningMu.Unlock()
	return server
}

func closeAll(t *testing.T) {
	if t != nil {
		t.Helper()
	}
	runningMu.Lock()
	servers := running
	running = nil
	runningMu.Unlock()
	for _, server := range servers {
		_ = server.Close()
	}
}

// start launches a server with the given sequence and options.
func start(t *testing.T, sequence []string, options llmmockserver.Options) *llmmockserver.Server {
	t.Helper()
	options.Sequence = sequence
	server, err := llmmockserver.Start(options)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return track(t, server)
}

// messages posts one Messages request and drains it.
func messages(t *testing.T, server *llmmockserver.Server, path, key, body string, signal context.Context) (*http.Response, string, error) {
	t.Helper()
	if path == "" {
		path = "/v1/messages"
	}
	if body == "" {
		body = `{"model":"mock","messages":[],"stream":true}`
	}
	var reader io.Reader = strings.NewReader(body)
	request, err := http.NewRequestWithContext(contextOrBackground(signal), http.MethodPost, server.BaseURL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("content-type", "application/json")
	if key != "" {
		request.Header.Set("x-api-key", key)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = response.Body.Close() }()
	raw, readErr := io.ReadAll(response.Body)
	return response, string(raw), readErr
}

// contextOrBackground defaults a nil signal to the background context.
func contextOrBackground(signal context.Context) context.Context {
	if signal == nil {
		return context.Background()
	}
	return signal
}

func TestStreamsACompleteTextResponseAndCapturesTheRequest(t *testing.T) {
	var eventsMu sync.Mutex
	var events []llmmockserver.ServerEvent
	server := start(t, []string{"success"}, llmmockserver.Options{
		APIKey:      "mock-key",
		SuccessText: "recovered",
		ChunkSize:   3,
		OnEvent: func(event llmmockserver.ServerEvent) {
			eventsMu.Lock()
			events = append(events, event)
			eventsMu.Unlock()
		},
	})
	response, body, err := messages(t, server, "", "mock-key", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 {
		t.Fatalf("status = %d", response.StatusCode)
	}
	if contentType := response.Header.Get("content-type"); !strings.Contains(contentType, "text/event-stream") {
		t.Fatalf("content-type = %q", contentType)
	}
	for _, marker := range []string{
		`"text":"rec"`, `"text":"ove"`, `"text":"red"`, `"stop_reason":"end_turn"`,
		"event: message_start\ndata:", "event: content_block_delta\ndata:",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}",
	} {
		if !strings.Contains(body, marker) {
			t.Fatalf("body misses %q:\n%s", marker, body)
		}
	}
	records := server.Requests()
	if len(records) != 1 {
		t.Fatalf("records = %d", len(records))
	}
	record := records[0]
	if record.Attempt != 1 || record.Behavior != "success" || record.Path != "/v1/messages" ||
		record.ChunksSent != 8 || record.Outcome != "completed" {
		t.Fatalf("record = %+v", record)
	}
	want := map[string]any{"model": "mock", "messages": []any{}, "stream": true}
	if !reflect.DeepEqual(record.Body, want) {
		t.Fatalf("body = %#v, want %#v", record.Body, want)
	}
	wantEvents := []llmmockserver.ServerEvent{
		{Type: "request", Attempt: 1, ScriptBehavior: "success", Behavior: "success", Path: "/v1/messages"},
		{Type: "result", Attempt: 1, ScriptBehavior: "success", Behavior: "success", Outcome: "completed", ChunksSent: 8},
	}
	if !reflect.DeepEqual(events, wantEvents) {
		t.Fatalf("events = %+v", events)
	}
}

func TestSupportsGatewayPrefixesAndIgnoresTelemetryObserverFailures(t *testing.T) {
	server := start(t, []string{"empty"}, llmmockserver.Options{
		OnEvent: func(llmmockserver.ServerEvent) { panic("observer failed") },
	})
	response, body, err := messages(t, server, "/anthropic/v1/messages", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 || !strings.Contains(body, `"type":"message_stop"`) {
		t.Fatalf("status = %d body = %s", response.StatusCode, body)
	}
	record := server.Requests()[0]
	if record.Path != "/anthropic/v1/messages" || record.Outcome != "completed" {
		t.Fatalf("record = %+v", record)
	}
}

func TestServesIncompleteStreamsWithoutInventingATerminalCompletion(t *testing.T) {
	cases := []struct {
		behavior string
		chunks   int
		marker   string
	}{
		{"empty_body", 0, ""},
		{"stream_eof", 1, `"role":"assistant"`},
		{"partial_eof", 3, "discarded partial response"},
		{"malformed_json", 2, "data: {not-json"},
		{"malformed_event", 2, `"content_block":null`},
	}
	for _, testCase := range cases {
		t.Run(testCase.behavior, func(t *testing.T) {
			server := start(t, []string{testCase.behavior}, llmmockserver.Options{ChunkSize: 100})
			response, body, err := messages(t, server, "", "", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != 200 {
				t.Fatalf("status = %d", response.StatusCode)
			}
			if !strings.Contains(body, testCase.marker) {
				t.Fatalf("body misses %q:\n%s", testCase.marker, body)
			}
			if testCase.behavior != "malformed_json" && testCase.behavior != "malformed_event" {
				if strings.Contains(body, "message_stop") {
					t.Fatalf("body invents a terminal completion:\n%s", body)
				}
			}
			record := server.Requests()[0]
			if record.Behavior != testCase.behavior || record.ChunksSent != testCase.chunks || record.Outcome != "completed" {
				t.Fatalf("record = %+v", record)
			}
		})
	}
}

func TestForcesTransportBoundaries(t *testing.T) {
	cases := []struct {
		behavior        string
		receivesHeaders bool
	}{
		{"connection_reset", false},
		{"stream_disconnect", true},
		{"partial_disconnect", true},
	}
	for _, testCase := range cases {
		t.Run(testCase.behavior, func(t *testing.T) {
			server := start(t, []string{testCase.behavior}, llmmockserver.Options{
				DisconnectDelayMs: 20, DisconnectDelaySet: true, PartialText: "half",
			})
			request, err := http.NewRequest(http.MethodPost, server.BaseURL+"/v1/messages", strings.NewReader(`{}`))
			if err != nil {
				t.Fatal(err)
			}
			response, headersErr := http.DefaultClient.Do(request)
			headersReceived := headersErr == nil
			if headersReceived {
				if _, readErr := io.ReadAll(response.Body); readErr == nil {
					t.Fatal("disconnected body read succeeded")
				}
				response.Body.Close()
			}
			if headersReceived != testCase.receivesHeaders {
				t.Fatalf("headersReceived = %v, want %v (err %v)", headersReceived, testCase.receivesHeaders, headersErr)
			}
			chunks := 0
			if testCase.behavior == "partial_disconnect" {
				chunks = 3
			}
			record := server.Requests()[0]
			if record.Behavior != testCase.behavior || record.ChunksSent != chunks || record.Outcome != "reset" {
				t.Fatalf("record = %+v", record)
			}
		})
	}
}

func TestHoldsAStalledStreamUntilTheClientAbortsAndCloseIsIdempotent(t *testing.T) {
	server := start(t, []string{"stall"}, llmmockserver.Options{})
	ctx, cancel := context.WithCancel(context.Background())
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.BaseURL+"/v1/messages", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 {
		t.Fatalf("status = %d", response.StatusCode)
	}
	// The handler marks the request stalled once it has written the headers and
	// parked the body; the response above only proves the headers arrived, so
	// wait for that record instead of racing it.
	deadline := time.Now().Add(5 * time.Second)
	for {
		record := server.Requests()[0]
		if record.Behavior == "stall" && record.Outcome == "stalled" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("record = %+v", record)
		}
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	if _, err := io.ReadAll(response.Body); err == nil {
		t.Fatal("aborted stall body read succeeded")
	}
	response.Body.Close()
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRecordsAClientThatClosesMidStream(t *testing.T) {
	cases := []struct {
		behavior string
		delayMs  int
	}{
		{"slow_success", 100},
		{"stream_disconnect", 100},
		{"partial_disconnect", 100},
	}
	for _, testCase := range cases {
		t.Run(testCase.behavior, func(t *testing.T) {
			result := make(chan llmmockserver.ServerEvent, 8)
			server := start(t, []string{testCase.behavior}, llmmockserver.Options{
				ChunkDelayMs: testCase.delayMs, ChunkDelaySet: true,
				DisconnectDelayMs: testCase.delayMs, DisconnectDelaySet: true,
				ChunkSize: 1,
				OnEvent: func(event llmmockserver.ServerEvent) {
					if event.Type == "result" {
						select {
						case result <- event:
						default:
						}
					}
				},
			})
			ctx, cancel := context.WithCancel(context.Background())
			request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.BaseURL+"/v1/messages", strings.NewReader(`{}`))
			if err != nil {
				t.Fatal(err)
			}
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			cancel()
			if _, err := io.ReadAll(response.Body); err == nil {
				t.Fatal("aborted body read succeeded")
			}
			response.Body.Close()
			select {
			case event := <-result:
				if event.Behavior != testCase.behavior || event.Outcome != "client_closed" {
					t.Fatalf("event = %+v", event)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("no result event")
			}
			if record := server.Requests()[0]; record.Outcome != "client_closed" {
				t.Fatalf("record = %+v", record)
			}
		})
	}
}

// chunkedReader yields one byte per read, so UTF-8 code points arrive split
// across transport chunks.
type chunkedReader struct{ data []byte }

func (r *chunkedReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	p[0] = r.data[0]
	r.data = r.data[1:]
	return 1, nil
}

func TestPreservesUTF8CodePointsSplitAcrossRequestChunks(t *testing.T) {
	server := start(t, []string{"success"}, llmmockserver.Options{})
	payload := `{"messages":[{"role":"user","content":"你好"}]}`
	request, err := http.NewRequest(http.MethodPost, server.BaseURL+"/v1/messages", &chunkedReader{data: []byte(payload)})
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("content-type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	want := map[string]any{"messages": []any{map[string]any{"role": "user", "content": "你好"}}}
	if got := server.Requests()[0].Body; !reflect.DeepEqual(got, want) {
		t.Fatalf("body = %#v, want %#v", got, want)
	}
}

func TestFormatsAnIPv6ListenerAsAValidBaseURL(t *testing.T) {
	server, err := llmmockserver.Start(llmmockserver.Options{Host: "::1", Sequence: []string{"success"}})
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	track(t, server)
	if !strings.HasPrefix(server.BaseURL, "http://[::1]:") {
		t.Fatalf("baseURL = %q", server.BaseURL)
	}
	response, _, err := messages(t, server, "", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 {
		t.Fatalf("status = %d", response.StatusCode)
	}
}

func TestEmitsReasoningToolCallsMaxTokenFinishesSlowChunksAndAWrongContentType(t *testing.T) {
	server := start(t, []string{
		"reasoning_success", "tool_call_success", "max_tokens", "slow_success", "wrong_content_type",
	}, llmmockserver.Options{
		SuccessText: "answer", ReasoningText: "think", ToolName: "lookup",
		ToolArguments: `{"id":7}`, ChunkDelayMs: 1, ChunkDelaySet: true, ChunkSize: 2,
	})
	bodies := make([]string, 0, 5)
	contentTypes := make([]string, 0, 5)
	for index := 0; index < 5; index++ {
		response, body, err := messages(t, server, "", "", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		contentTypes = append(contentTypes, response.Header.Get("content-type"))
		bodies = append(bodies, body)
	}
	for _, expectation := range []struct {
		index  int
		marker string
	}{
		{0, `"thinking":"th"`},
		{1, `"name":"lookup"`},
		{1, `"partial_json":"{\"id"`},
		{1, `"stop_reason":"tool_use"`},
		{2, `"stop_reason":"max_tokens"`},
		{3, `"stop_reason":"end_turn"`},
	} {
		if !strings.Contains(bodies[expectation.index], expectation.marker) {
			t.Fatalf("body %d misses %q:\n%s", expectation.index, expectation.marker, bodies[expectation.index])
		}
	}
	if contentTypes[4] != "application/json" {
		t.Fatalf("contentTypes[4] = %q", contentTypes[4])
	}
	records := server.Requests()
	if len(records) != 5 {
		t.Fatalf("records = %d", len(records))
	}
	for _, record := range records {
		if record.Outcome != "completed" {
			t.Fatalf("record = %+v", record)
		}
	}
}

func TestServesStructuredHTTPErrors(t *testing.T) {
	cases := []struct {
		behavior string
		status   int
		marker   string
	}{
		{"rate_limit", 429, "mock rate limit"},
		{"server_error", 500, "mock server error"},
		{"service_unavailable", 503, "mock service unavailable"},
		{"auth_error", 401, "mock authentication failed"},
		{"invalid_request", 400, "mock invalid request"},
		{"context_overflow", 400, "context_length_exceeded"},
		{"quota_exceeded", 429, "insufficient_quota"},
	}
	for _, testCase := range cases {
		t.Run(testCase.behavior, func(t *testing.T) {
			server := start(t, []string{testCase.behavior}, llmmockserver.Options{
				RetryAfterMs: 1001, RetryAfterSet: true, RequestID: "mock-request-1",
			})
			response, body, err := messages(t, server, "", "", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != testCase.status {
				t.Fatalf("status = %d, want %d", response.StatusCode, testCase.status)
			}
			if !strings.Contains(body, testCase.marker) {
				t.Fatalf("body = %s", body)
			}
			if got := response.Header.Get("x-request-id"); got != "mock-request-1" {
				t.Fatalf("x-request-id = %q", got)
			}
			retryAfter := response.Header.Get("retry-after")
			if testCase.behavior == "rate_limit" {
				if retryAfter != "2" {
					t.Fatalf("retry-after = %q", retryAfter)
				}
			} else if retryAfter != "" {
				t.Fatalf("retry-after = %q", retryAfter)
			}
			if record := server.Requests()[0]; record.Outcome != "completed" {
				t.Fatalf("record = %+v", record)
			}
		})
	}
}

func TestFailsLoudOnScriptExhaustionAndRepeatsTheFinalBehaviorOnRequest(t *testing.T) {
	exhausted := start(t, []string{"success"}, llmmockserver.Options{SuccessText: "once"})
	_, _, err := messages(t, exhausted, "", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, body, err := messages(t, exhausted, "", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 500 || !strings.Contains(body, "mock script exhausted") {
		t.Fatalf("status = %d body = %s", response.StatusCode, body)
	}
	var behaviors []string
	for _, record := range exhausted.Requests() {
		behaviors = append(behaviors, record.Behavior)
	}
	if strings.Join(behaviors, ",") != "success,script_exhausted" {
		t.Fatalf("behaviors = %v", behaviors)
	}

	repeating := start(t, []string{"empty"}, llmmockserver.Options{RepeatLast: true})
	for index := 0; index < 2; index++ {
		if _, _, err := messages(t, repeating, "", "", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	behaviors = behaviors[:0]
	for _, record := range repeating.Requests() {
		behaviors = append(behaviors, record.Behavior)
	}
	if strings.Join(behaviors, ",") != "empty,empty" {
		t.Fatalf("behaviors = %v", behaviors)
	}
}

func TestSelectsWeightedRandomBehaviorsReproducibly(t *testing.T) {
	seed := uint32(42)
	options := llmmockserver.Options{
		Sequence:      []string{"random"},
		RepeatLast:    true,
		RandomSeed:    &seed,
		RandomWeights: llmmockserver.RandomWeights{{Behavior: "success", Weight: 1}, {Behavior: "empty", Weight: 1}},
		SuccessText:   "random success",
	}
	first, err := llmmockserver.Start(options)
	if err != nil {
		t.Fatal(err)
	}
	track(t, first)
	second, err := llmmockserver.Start(options)
	if err != nil {
		t.Fatal(err)
	}
	track(t, second)
	for attempt := 0; attempt < 12; attempt++ {
		if _, _, err := messages(t, first, "", "", "", nil); err != nil {
			t.Fatal(err)
		}
		if _, _, err := messages(t, second, "", "", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	if first.RandomSeed != 42 || second.RandomSeed != 42 {
		t.Fatalf("seeds = %d %d", first.RandomSeed, second.RandomSeed)
	}
	chosen := map[string]bool{}
	for index, record := range first.Requests() {
		if record.ScriptBehavior != "random" {
			t.Fatalf("record %d scriptBehavior = %q", index, record.ScriptBehavior)
		}
		if record.Behavior != second.Requests()[index].Behavior {
			t.Fatalf("record %d: %q != %q", index, record.Behavior, second.Requests()[index].Behavior)
		}
		chosen[record.Behavior] = true
	}
	if !chosen["success"] || !chosen["empty"] || len(chosen) != 2 {
		t.Fatalf("chosen = %v", chosen)
	}
}

func TestRejectsInvalidMethodRouteKeyAndJSONWithoutConsumingTheScript(t *testing.T) {
	server := start(t, []string{"success"}, llmmockserver.Options{APIKey: "expected"})
	methodRequest, err := http.NewRequest(http.MethodGet, server.BaseURL+"/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	method, err := http.DefaultClient.Do(methodRequest)
	if err != nil {
		t.Fatal(err)
	}
	method.Body.Close()
	routeResponse, err := http.Post(server.BaseURL+"/chat/completions", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	routeResponse.Body.Close()
	authResponse, _, err := messages(t, server, "", "wrong", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	jsonResponse, _, err := messages(t, server, "", "expected", "{", nil)
	if err != nil {
		t.Fatal(err)
	}
	if method.StatusCode != 405 || method.Header.Get("allow") != "POST" {
		t.Fatalf("method status = %d allow = %q", method.StatusCode, method.Header.Get("allow"))
	}
	if routeResponse.StatusCode != 404 {
		t.Fatalf("route status = %d", routeResponse.StatusCode)
	}
	if authResponse.StatusCode != 401 {
		t.Fatalf("auth status = %d", authResponse.StatusCode)
	}
	if jsonResponse.StatusCode != 400 {
		t.Fatalf("json status = %d", jsonResponse.StatusCode)
	}
	if records := server.Requests(); len(records) != 0 {
		t.Fatalf("records = %+v", records)
	}

	emptyRequest, err := http.NewRequest(http.MethodPost, server.BaseURL+"/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	emptyRequest.Header.Set("x-api-key", "expected")
	emptyResponse, err := http.DefaultClient.Do(emptyRequest)
	if err != nil {
		t.Fatal(err)
	}
	emptyResponse.Body.Close()
	if emptyResponse.StatusCode != 200 {
		t.Fatalf("empty status = %d", emptyResponse.StatusCode)
	}
	record := server.Requests()[0]
	if record.Behavior != "success" || record.HasBody {
		t.Fatalf("record = %+v", record)
	}
}

func TestRejectsInvalidOptions(t *testing.T) {
	cases := []struct {
		name    string
		options llmmockserver.Options
		want    string
	}{
		{"sequence", llmmockserver.Options{Sequence: []string{}}, "sequence"},
		{"port negative", llmmockserver.Options{Sequence: []string{"success"}, Port: -1}, "port"},
		{"port too large", llmmockserver.Options{Sequence: []string{"success"}, Port: 65_536}, "port"},
		{"unknown behavior", llmmockserver.Options{Sequence: []string{"nope"}}, "unknown behavior"},
		{"chunk size", llmmockserver.Options{Sequence: []string{"success"}, ChunkSize: -1}, "chunkSize"},
		{"chunk delay", llmmockserver.Options{Sequence: []string{"success"}, ChunkDelayMs: -1, ChunkDelaySet: true}, "chunkDelayMs"},
		{"disconnect delay", llmmockserver.Options{Sequence: []string{"success"}, DisconnectDelayMs: 1, DisconnectDelaySet: true, ChunkDelayMs: 2_147_483_648, ChunkDelaySet: true}, "chunkDelayMs"},
		{"retry after", llmmockserver.Options{Sequence: []string{"success"}, RetryAfterMs: 0, RetryAfterSet: true}, "retryAfterMs"},
		{"tool arguments", llmmockserver.Options{Sequence: []string{"success"}, ToolArguments: "{"}, "toolArguments"},
		{"unknown weight", llmmockserver.Options{Sequence: []string{"random"}, RandomWeights: llmmockserver.RandomWeights{{Behavior: "random", Weight: 1}}}, "unknown concrete behavior"},
		{"negative weight", llmmockserver.Options{Sequence: []string{"random"}, RandomWeights: llmmockserver.RandomWeights{{Behavior: "success", Weight: -1}}}, "non-negative"},
		{"zero weight", llmmockserver.Options{Sequence: []string{"random"}, RandomWeights: llmmockserver.RandomWeights{{Behavior: "success", Weight: 0}}}, "positive weight"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := llmmockserver.Start(testCase.options)
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("err = %v, want %q", err, testCase.want)
			}
		})
	}
}

// TestMain closes every tracked server after the suite (DSH's afterEach).
func TestMain(m *testing.M) {
	code := m.Run()
	closeAll(nil)
	os.Exit(code)
}
