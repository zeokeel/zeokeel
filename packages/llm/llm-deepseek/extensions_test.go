// Port of DSH packages/llm/llm-deepseek/tests/extensions.spec.ts (subset):
// plugin-contributed top-level fields follow the base body.

package llmdeepseek

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	ext "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

func TestExtensionFieldsFollowBaseBody(t *testing.T) {
	server := newLoopback(t, nil, nil)
	var seen ext.DeepSeekLlmApiExtensionRequest
	adapter := testAdapter(t, Options{"baseURL": server.URL()}, func(d *DeepSeekAdapterOptions[conn]) {
		d.PrepareExtensions = func(request ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtensions, error) {
			seen = request
			return &ext.PreparedDeepSeekLlmApiExtensions{Fields: map[string]any{"x_trace": map[string]any{"id": "</t>"}}, FieldNames: []string{"x_trace"}}, nil
		}
		d.ResolveHeaders = func(ext.DeepSeekLlmApiHeaderRequest) map[string]string {
			return map[string]string{"x-deepseek-harness-feature": "on"}
		}
	})
	if _, err := collect(adapter.Stream(testOptions())); err != nil {
		t.Fatal(err)
	}
	request := server.Requests()[0]
	if !strings.HasSuffix(string(request.Body), `"output_config":{"effort":"high"},"x_trace":{"id":"</t>"}}`) {
		t.Fatal(string(request.Body))
	}
	if request.Headers.Get("x-deepseek-harness-feature") != "on" || seen.Body["model"] != testModel {
		t.Fatalf("%v %v", request.Headers, seen.Body)
	}
}

func TestExtensionCollisionAndFailure(t *testing.T) {
	server := newLoopback(t, nil, nil)
	collide := testAdapter(t, Options{"baseURL": server.URL()}, func(d *DeepSeekAdapterOptions[conn]) {
		d.PrepareExtensions = func(ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtensions, error) {
			return &ext.PreparedDeepSeekLlmApiExtensions{Fields: map[string]any{"model": "other"}, FieldNames: []string{"model"}}, nil
		}
	})
	_, err := collect(collide.Stream(testOptions()))
	wantCode(t, err, "REQUEST_EXTENSION")
	if len(server.Requests()) != 0 {
		t.Fatal("provider contacted")
	}
}

// Go-only: an ordered extension value reaches the request bytes in its own
// nested key order (JSON.stringify of DSH's insertion-ordered object).
func TestExtensionFieldKeepsNestedKeyOrder(t *testing.T) {
	server := newLoopback(t, nil, nil)
	adapter := testAdapter(t, Options{"baseURL": server.URL()}, func(d *DeepSeekAdapterOptions[conn]) {
		d.PrepareExtensions = func(ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtensions, error) {
			return &ext.PreparedDeepSeekLlmApiExtensions{Fields: map[string]any{"x_trace": json.RawMessage(`{"z":{"b":"</t>","a":1},"y":2}`)}, FieldNames: []string{"x_trace"}}, nil
		}
	})
	if _, err := collect(adapter.Stream(testOptions())); err != nil {
		t.Fatal(err)
	}
	if body := string(server.Requests()[0].Body); !strings.HasSuffix(body, `,"x_trace":{"z":{"b":"</t>","a":1},"y":2}}`) {
		t.Fatal(body)
	}
}

// testRegistry mounts the real extension registry and returns it with its
// owning context, the composition DSH's plugin tests use.
func testRegistry(t *testing.T) (*ext.DeepSeekLlmApiExtensionRegistry, cordis.Context) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(&ext.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	registry, ok := cordis.Get(root, ext.Key)
	if !ok || registry == nil {
		t.Fatal("no deepseekLlmApiExtensions service")
	}
	return registry, root
}

// TestExtensionAcceptanceCommitsOnlyAfterHTTPSuccess mirrors DSH's "records
// acceptance only for HTTP success despite a later %s failure": acceptance
// happens after a 2xx response and before any chunk, and never after an HTTP
// or transport failure.
func TestExtensionAcceptanceCommitsOnlyAfterHTTPSuccess(t *testing.T) {
	for _, failure := range []string{"none", "http", "transport", "stream"} {
		loopback := newLoopback(t, func(w http.ResponseWriter, _ int) {
			switch failure {
			case "http":
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":{"message":"rejected"}}`))
			case "transport":
				panic(http.ErrAbortHandler)
			case "stream":
				w.Header().Set("content-type", "text/event-stream")
				_, _ = w.Write([]byte(sseText([]ev{startEvent()})))
			default:
				_, _ = w.Write([]byte(sseText(textEvents())))
			}
		}, nil)
		accepted := 0
		unaccepted := 0
		var acceptedBeforeFirstChunk bool
		sawChunk := false
		registry, ctx := testRegistry(t)
		if _, err := registry.Register(ctx, "dsh_messages_test", ext.ExtensionProviderFunc(
			func(ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtension, error) {
				return &ext.PreparedDeepSeekLlmApiExtension{Value: map[string]any{"value": "log"}, Accept: func() error {
					accepted++
					if !sawChunk {
						acceptedBeforeFirstChunk = true
					}
					return nil
				}}, nil
			})); err != nil {
			t.Fatal(err)
		}
		adapter := testAdapter(t, Options{"baseURL": loopback.URL()}, func(d *DeepSeekAdapterOptions[conn]) {
			d.PrepareExtensions = registry.Prepare
			d.OnExtensionsUnaccepted = func(ExtensionsUnaccepted) { unaccepted++ }
		})
		stream := adapter.Stream(testOptions())
		for chunk, err := range stream {
			if err != nil {
				if failure == "none" {
					t.Fatalf("%s: %v", failure, err)
				}
				break
			}
			sawChunk = true
			_ = chunk
			if failure == "stream" {
				// A stream failure arrives as an error after the accepted 2xx.
				continue
			}
		}
		wantAccepted := 0
		if failure == "none" || failure == "stream" {
			wantAccepted = 1
		}
		if accepted != wantAccepted {
			t.Fatalf("%s: accepted %d want %d", failure, accepted, wantAccepted)
		}
		if accepted > 0 && !acceptedBeforeFirstChunk {
			t.Fatalf("%s: acceptance ran after content", failure)
		}
		if unaccepted != 0 {
			t.Fatalf("%s: unaccepted %d", failure, unaccepted)
		}
	}
}

// TestExtensionAcceptanceFailureIsReportedWithoutFailingTheRequest mirrors DSH's
// "logs an acceptance failure once per route and still streams the response".
func TestExtensionAcceptanceFailureIsReportedWithoutFailingTheRequest(t *testing.T) {
	loopback := newLoopback(t, nil, nil)
	failure := errors.New("watermark storage failed")
	unaccepted := []error{}
	registry, ctx := testRegistry(t)
	if _, err := registry.Register(ctx, "dsh_messages_test", ext.ExtensionProviderFunc(
		func(ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtension, error) {
			return &ext.PreparedDeepSeekLlmApiExtension{Value: map[string]any{"value": "log"},
				Accept: func() error { return failure }}, nil
		})); err != nil {
		t.Fatal(err)
	}
	adapter := testAdapter(t, Options{"baseURL": loopback.URL()}, func(d *DeepSeekAdapterOptions[conn]) {
		d.PrepareExtensions = registry.Prepare
		d.OnExtensionsUnaccepted = func(detail ExtensionsUnaccepted) { unaccepted = append(unaccepted, detail.Error) }
	})
	for request := 0; request < 2; request++ {
		result := assembleStream(t, adapter.Stream(testOptions()))
		if len(result.blocks) != 1 || result.blocks[0].Text != "Hello 世界" {
			t.Fatalf("request %d blocks = %+v", request, result.blocks)
		}
	}
	if len(unaccepted) != 2 || unaccepted[0] != failure || unaccepted[1] != failure {
		t.Fatalf("unaccepted = %v", unaccepted)
	}
	if len(loopback.Requests()) != 2 {
		t.Fatalf("requests = %d", len(loopback.Requests()))
	}
}

// TestExtensionPreparationCarriesCancellationAndFailsBeforeFetch mirrors DSH's
// "passes cancellation into extension preparation and aborts before fetch": the
// preparation seam receives the request signal and its abort ends the request
// as ABORTED with no HTTP attempt.
func TestExtensionPreparationCarriesCancellationAndFailsBeforeFetch(t *testing.T) {
	server := newLoopback(t, nil, nil)
	started := make(chan struct{})
	adapter := testAdapter(t, Options{"baseURL": server.URL()}, func(d *DeepSeekAdapterOptions[conn]) {
		d.PrepareExtensions = func(request ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtensions, error) {
			if request.Signal == nil {
				t.Error("extension preparation received no signal")
			}
			close(started)
			<-request.Signal.Done()
			return nil, context.Cause(request.Signal)
		}
	})
	signal, cancel := context.WithCancel(context.Background())
	pending := make(chan error, 1)
	go func() {
		_, err := collect(adapter.Stream(testOptions(func(o *llm.GenerateOptions) { o.Signal = signal })))
		pending <- err
	}()
	<-started
	cancel()
	wantCode(t, <-pending, "ABORTED")
	if len(server.Requests()) != 0 {
		t.Fatal("provider contacted")
	}
}

// TestExtensionPreparationSeesTheBaseBodyAndRequestIdentity mirrors DSH's
// "prepares the native body and accepts its contribution before yielding
// content".
func TestExtensionPreparationSeesTheBaseBodyAndRequestIdentity(t *testing.T) {
	loopback := newLoopback(t, nil, nil)
	var seen ext.DeepSeekLlmApiExtensionRequest
	adapter := testAdapter(t, Options{"baseURL": loopback.URL()}, func(d *DeepSeekAdapterOptions[conn]) {
		d.PrepareExtensions = func(request ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtensions, error) {
			seen = request
			return &ext.PreparedDeepSeekLlmApiExtensions{Fields: map[string]any{"dsh_messages_test": map[string]any{"value": "inventory"}}}, nil
		}
	})
	options := testOptions(func(o *llm.GenerateOptions) { o.SessionID, o.Purpose = "session-parity", "compaction" })
	if _, err := collect(adapter.Stream(options)); err != nil {
		t.Fatal(err)
	}
	if seen.SessionID != "session-parity" || seen.Purpose != "compaction" {
		t.Fatalf("identity = %+v", seen)
	}
	if _, leaked := seen.Body["dsh_messages_test"]; leaked {
		t.Fatalf("the base body already carries the extension: %v", seen.Body)
	}
	if seen.Body["thinking"] == nil || seen.Body["messages"] == nil {
		t.Fatalf("base body = %v", seen.Body)
	}
	body := string(loopback.Requests()[0].Body)
	if !strings.Contains(body, `"dsh_messages_test":{"value":"inventory"}`) {
		t.Fatal(body)
	}
}
