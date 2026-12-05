// Port of DSH packages/llm/llm-deepseek/tests/adapter.spec.ts ("direct
// Messages HTTP"), against an httptest loopback endpoint.

package llmdeepseek

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ext "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

type conn = *DeepSeekConnectionOptions

func testOptions(overrides ...func(*llm.GenerateOptions)) *llm.GenerateOptions {
	options := &llm.GenerateOptions{Provider: "deepseek-official", Model: testModel,
		Messages: []llm.Message{llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("hello")}, llm.MessageSource{Kind: llm.SourceUser})}}
	for _, override := range overrides {
		override(options)
	}
	return options
}

func emptyExtensions(ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtensions, error) {
	return &ext.PreparedDeepSeekLlmApiExtensions{Fields: map[string]any{}}, nil
}

func testAdapter(t *testing.T, config Options, mutate ...func(*DeepSeekAdapterOptions[conn])) *DeepSeekAdapter[conn] {
	t.Helper()
	files := NewDeepSeekFileStore(FileStoreOptions{Index: NewDeepSeekUploadIndex(t.TempDir() + "/files.json")})
	deps := DeepSeekAdapterOptions[conn]{
		Options: func() (conn, error) { return ResolveAdapterOptions(config, nil) },
		ResolveAuth: func(context.Context, conn, string) (*DeepSeekRequestAuth, error) {
			return &DeepSeekRequestAuth{Headers: map[string]string{"x-api-key": "test-key"}}, nil
		},
		ResolveUserID:     func() string { return "test-user" },
		ResolveFiles:      func() *DeepSeekFileStore { return files },
		PrepareExtensions: emptyExtensions,
	}
	for _, m := range mutate {
		m(&deps)
	}
	return NewDeepSeekAdapter(deps)
}

func TestMessagesEndpointAuthAttributionAndUsage(t *testing.T) {
	server := newLoopback(t, nil, nil)
	adapter := testAdapter(t, Options{"baseURL": server.URL()})
	result := assembleStream(t, adapter.Stream(testOptions(func(o *llm.GenerateOptions) {
		o.Model, o.SessionID, o.Purpose = "deepseek-flash", "session-test", "compaction"
	})))
	if len(result.blocks) != 1 || result.blocks[0].Text != "Hello 世界" {
		t.Fatalf("%+v", result.blocks)
	}
	if result.replay == nil || !strings.Contains(string(result.replay.Response), `"model":"deepseek-flash"`) {
		t.Fatalf("%+v", result.replay)
	}
	requests := server.Requests()
	request := requests[0]
	if request.Path != "/anthropic/v1/messages" {
		t.Fatal(request.Path)
	}
	for key, want := range map[string]string{"x-api-key": "test-key", "anthropic-version": "2023-06-01",
		"x-deepseek-harness-user-id": "test-user", "x-deepseek-harness-session-id": "session-test", "x-deepseek-harness-compact": "1"} {
		if got := request.Headers.Get(key); got != want {
			t.Fatalf("%s = %q", key, got)
		}
	}
	if !strings.Contains(request.Headers.Get("user-agent"), "deepseek-harness/") {
		t.Fatal(request.Headers.Get("user-agent"))
	}
	// The exact body DSH sends, field order included.
	want := `{"model":"deepseek-flash","stream":true,"messages":[{"role":"user","content":[{"type":"text","text":"hello"}]}],"max_tokens":256000,"thinking":{"type":"enabled"},"output_config":{"effort":"high"}}`
	if string(request.Body) != want {
		t.Fatalf("body\n got %s\nwant %s", request.Body, want)
	}
	if info := adapter.ProviderInfo("deepseek-official"); info.ID != "deepseek-official" || info.Name != "DeepSeek" {
		t.Fatalf("%+v", info)
	}
	if models, err := adapter.ListModels("deepseek-official"); err != nil || len(models) != 0 {
		t.Fatal(models, err)
	}
	resolved, err := adapter.ResolveModel(context.Background(), "deepseek-official", "deepseek-flash")
	if err != nil || resolved.SystemPromptUpdate != "in-history" || len(resolved.InputModalities) != 2 {
		t.Fatalf("%+v %v", resolved, err)
	}
	if resolved, err := adapter.ResolveModel(context.Background(), "deepseek-official", testModel); err != nil || resolved.ID != testModel {
		t.Fatalf("%+v %v", resolved, err)
	}
}

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

func sseResponse(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestMessagesEndpointResolution(t *testing.T) {
	cases := [][2]string{
		{"https://provider.example", "https://provider.example/v1/messages"},
		{"https://provider.example/v1/", "https://provider.example/v1/messages"},
		{"https://provider.example/v1beta", "https://provider.example/v1beta/v1/messages"},
		{"https://provider.example/v2", "https://provider.example/v2/v1/messages"},
		{"https://provider.example/anthropic", "https://provider.example/anthropic/v1/messages"},
		{"https://v1.provider.example", "https://v1.provider.example/v1/messages"},
	}
	for _, c := range cases {
		var got string
		adapter := testAdapter(t, Options{"baseURL": c[0]}, func(d *DeepSeekAdapterOptions[conn]) {
			d.HTTPClient = doerFunc(func(r *http.Request) (*http.Response, error) {
				got = r.URL.String()
				return sseResponse(sseText(textEvents())), nil
			})
		})
		if _, err := collect(adapter.Stream(testOptions())); err != nil {
			t.Fatal(err)
		}
		if got != c[1] {
			t.Fatalf("%s: got %s want %s", c[0], got, c[1])
		}
	}
}

func TestMapsNon2xxResponses(t *testing.T) {
	for _, body := range []string{`{"error":{"type":"rate_limit_error","message":"slow down"}}`, "<html>busy</html>"} {
		server := newLoopback(t, func(w http.ResponseWriter, _ int) {
			w.Header().Set("retry-after", "3")
			w.WriteHeader(429)
			_, _ = io.WriteString(w, body)
		}, nil)
		_, err := collect(testAdapter(t, Options{"baseURL": server.URL()}).Stream(testOptions()))
		wantCode(t, err, "RATE_LIMIT")
		var carrier llm.LlmFailureCarrier
		errors.As(err, &carrier)
		failure := carrier.LlmFailure()
		if failure.Status == nil || *failure.Status != 429 || failure.ProviderRetryAfterMs == nil || *failure.ProviderRetryAfterMs != 3000 {
			t.Fatalf("%+v", failure)
		}
	}
}

func TestRefusesRedirects(t *testing.T) {
	destination := newLoopback(t, nil, nil)
	source := newLoopback(t, func(w http.ResponseWriter, _ int) {
		w.Header().Set("location", destination.URL()+"/v1/messages")
		w.WriteHeader(307)
	}, nil)
	var prepared atomic.Int32
	adapter := testAdapter(t, Options{"baseURL": source.URL()}, func(d *DeepSeekAdapterOptions[conn]) {
		d.PrepareExtensions = func(ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtensions, error) {
			prepared.Add(1)
			return &ext.PreparedDeepSeekLlmApiExtensions{Fields: map[string]any{}}, nil
		}
	})
	_, err := collect(adapter.Stream(testOptions()))
	wantCode(t, err, "TRANSPORT")
	if len(source.Requests()) != 1 || source.Requests()[0].Headers.Get("x-api-key") != "test-key" || len(destination.Requests()) != 0 {
		t.Fatal("redirect followed")
	}
	if prepared.Load() != 1 {
		t.Fatal(prepared.Load())
	}
}

func TestPreparedCallFreezesSettings(t *testing.T) {
	first, second := newLoopback(t, nil, nil), newLoopback(t, nil, nil)
	var config atomic.Pointer[DeepSeekConnectionOptions]
	initial, err := ResolveAdapterOptions(Options{"baseURL": first.URL(), "maxTokens": 10.0,
		"models": []any{map[string]any{"id": testModel, "systemPromptUpdate": "in-history"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	config.Store(initial)
	adapter := testAdapter(t, nil, func(d *DeepSeekAdapterOptions[conn]) {
		d.Options = func() (conn, error) { return config.Load(), nil }
		d.ResolveAuth = func(_ context.Context, snapshot conn, _ string) (*DeepSeekRequestAuth, error) {
			key := "second"
			if snapshot.MaxTokens == 10 {
				key = "first"
			}
			return &DeepSeekRequestAuth{Headers: map[string]string{"x-api-key": key}}, nil
		}
	})
	prepared, err := adapter.PrepareCall(context.Background(), "deepseek-official", testModel)
	if err != nil {
		t.Fatal(err)
	}
	next, err := ResolveAdapterOptions(Options{"baseURL": second.URL(), "maxTokens": 20.0}, nil)
	if err != nil {
		t.Fatal(err)
	}
	config.Store(next)
	if prepared.Model.SystemPromptUpdate != "in-history" {
		t.Fatal(prepared.Model.SystemPromptUpdate)
	}
	if resolved, _ := adapter.ResolveModel(context.Background(), "deepseek-official", testModel); resolved.SystemPromptUpdate != "" {
		t.Fatal(resolved.SystemPromptUpdate)
	}
	if _, err := collect(prepared.Stream(testOptions())); err != nil {
		t.Fatal(err)
	}
	if _, err := collect(adapter.Stream(testOptions())); err != nil {
		t.Fatal(err)
	}
	if r := first.Requests()[0]; r.Headers.Get("x-api-key") != "first" || !strings.Contains(string(r.Body), `"max_tokens":10,`) {
		t.Fatalf("%s %s", r.Headers, r.Body)
	}
	if r := second.Requests()[0]; r.Headers.Get("x-api-key") != "second" || !strings.Contains(string(r.Body), `"max_tokens":20,`) {
		t.Fatalf("%s %s", r.Headers, r.Body)
	}
}

// holdOpen writes events then holds the response open until the client
// goes away; closed reports the disconnect.
func holdOpen(events []ev, closed chan struct{}) func(http.ResponseWriter, int) {
	return func(w http.ResponseWriter, _ int) {
		r := w.(*requestWriter).request
		_, _ = io.WriteString(w, sseText(events))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(closed)
	}
}

func waitClosed(t *testing.T, closed chan struct{}) {
	t.Helper()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("provider response not closed")
	}
}

func TestConsumerStopAbortsResponse(t *testing.T) {
	closed := make(chan struct{})
	server := newLoopback(t, holdOpen(textEvents()[:3], closed), nil)
	for chunk, err := range testAdapter(t, Options{"baseURL": server.URL()}).Stream(testOptions()) {
		if err != nil || chunk.Type != llm.ChunkBlockStart {
			t.Fatal(chunk, err)
		}
		break
	}
	waitClosed(t, closed)
}

func TestWithdrawnCredentialEndsResponse(t *testing.T) {
	closed := make(chan struct{})
	server := newLoopback(t, holdOpen(textEvents()[:3], closed), nil)
	withdrawn, withdraw := context.WithCancelCause(context.Background())
	defer withdraw(nil)
	reason := errors.New("signed out")
	var calls atomic.Int32
	var seen error
	adapter := testAdapter(t, Options{"baseURL": server.URL()}, func(d *DeepSeekAdapterOptions[conn]) {
		d.ResolveAuth = func(context.Context, conn, string) (*DeepSeekRequestAuth, error) {
			return &DeepSeekRequestAuth{Headers: map[string]string{"x-api-key": "test-key"}, Revoked: withdrawn,
				OnRequestError: func(err error) (error, error) {
					calls.Add(1)
					seen = err
					return llm.NewLlmError("credential withdrawn", "ACCOUNT_SIGN_IN_REQUIRED", &llm.LlmErrorOptions{Cause: err}), nil
				}}, nil
		}
	})
	count := 0
	var failure error
	for chunk, err := range adapter.Stream(testOptions()) {
		if err != nil {
			failure = err
			break
		}
		count++
		if chunk.Type == llm.ChunkTextDelta {
			withdraw(reason)
		}
	}
	wantCode(t, failure, "ACCOUNT_SIGN_IN_REQUIRED")
	if failure.Error() != "credential withdrawn" && !strings.Contains(failure.Error(), "credential withdrawn") {
		t.Fatal(failure)
	}
	waitClosed(t, closed)
	if calls.Load() != 1 || !errors.Is(seen, reason) && seen != reason {
		t.Fatalf("calls=%d seen=%v", calls.Load(), seen)
	}
}

func TestPreWithdrawnCredentialIsTransportFailure(t *testing.T) {
	server := newLoopback(t, nil, nil)
	revoked, cancel := context.WithCancel(context.Background())
	cancel()
	adapter := testAdapter(t, Options{"baseURL": server.URL()}, func(d *DeepSeekAdapterOptions[conn]) {
		d.ResolveAuth = func(context.Context, conn, string) (*DeepSeekRequestAuth, error) {
			return &DeepSeekRequestAuth{Headers: map[string]string{"x-api-key": "test-key"}, Revoked: revoked}, nil
		}
	})
	_, err := collect(adapter.Stream(testOptions()))
	wantCode(t, err, "TRANSPORT")
	if len(server.Requests()) != 0 {
		t.Fatal("provider contacted")
	}
}

func TestIdleResponseTimesOut(t *testing.T) {
	closed := make(chan struct{})
	server := newLoopback(t, holdOpen(textEvents()[:2], closed), nil)
	_, err := collect(testAdapter(t, Options{"baseURL": server.URL(), "streamIdleTimeoutMs": 30.0}).Stream(testOptions()))
	wantCode(t, err, "TIMEOUT")
	waitClosed(t, closed)
}

func TestCancelledRequestIsAborted(t *testing.T) {
	server := newLoopback(t, nil, nil)
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := collect(testAdapter(t, Options{"baseURL": server.URL()}).Stream(testOptions(func(o *llm.GenerateOptions) { o.Signal = signal })))
	wantCode(t, err, "ABORTED")
	if len(server.Requests()) != 0 {
		t.Fatal("provider contacted")
	}
}

func TestTransportFailures(t *testing.T) {
	down := testAdapter(t, Options{}, func(d *DeepSeekAdapterOptions[conn]) {
		d.HTTPClient = doerFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("network down") })
	})
	_, err := collect(down.Stream(testOptions()))
	wantCode(t, err, "TRANSPORT")

	unauthorized := testAdapter(t, Options{}, func(d *DeepSeekAdapterOptions[conn]) {
		d.HTTPClient = doerFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 401, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("Unauthorized"))}, nil
		})
		d.ResolveAuth = func(context.Context, conn, string) (*DeepSeekRequestAuth, error) {
			return &DeepSeekRequestAuth{Headers: map[string]string{"x-api-key": "fixture-key"},
				OnRequestError: func(error) (error, error) { return nil, errors.New("credential storage unavailable") }}, nil
		}
	})
	_, err = collect(unauthorized.Stream(testOptions()))
	wantCode(t, err, "AUTH")

	empty := testAdapter(t, Options{}, func(d *DeepSeekAdapterOptions[conn]) {
		d.HTTPClient = doerFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: http.NoBody}, nil
		})
	})
	_, err = collect(empty.Stream(testOptions()))
	wantCode(t, err, "EMPTY_RESPONSE")
}
