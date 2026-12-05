// Port of DSH packages/llm/deepseek-llm-api-extensions/tests/registry.spec.ts.

package deepseekllmapiextensions

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

type logSink struct {
	mu       sync.Mutex
	warnings []string
}

func (s *logSink) Export(record cordis.LogRecord) {
	if record.Level != cordis.LogWarn {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.warnings = append(s.warnings, record.Message)
}

func (s *logSink) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.warnings...)
}

type pluginFunc func(ctx cordis.Context) error

func (pluginFunc) Name() string                                        { return "test-owner" }
func (f pluginFunc) Activate(ctx cordis.Context, _ cordis.Value) error { return f(ctx) }

func harness(t *testing.T) (cordis.Context, *DeepSeekLlmApiExtensionRegistry, *logSink) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	logs := &logSink{}
	if _, err := root.LogExporter(logs); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	registry, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("service not live")
	}
	return root, registry, logs
}

// owner returns a child fiber context; disposing the fiber releases what it
// registered (DSH ctx.extend()).
func owner(t *testing.T, root cordis.Context) (cordis.Context, *cordis.Fiber) {
	t.Helper()
	var child cordis.Context
	fiber, err := root.Plugin(pluginFunc(func(ctx cordis.Context) error { child = ctx; return nil }), nil)
	if err != nil {
		t.Fatal(err)
	}
	return child, fiber
}

func must[T any](t *testing.T) func(T, error) T {
	return func(value T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
}

func request(signal context.Context) DeepSeekLlmApiExtensionRequest {
	return DeepSeekLlmApiExtensionRequest{Body: map[string]any{}, Signal: signal}
}

func TestPreparesDetachedFieldsAndAcceptsEveryProviderOnce(t *testing.T) {
	root, registry, _ := harness(t)
	var first, second atomic.Int32
	mutable := map[string]any{"value": "original"}
	must[func()](t)(registry.Register(root, "test_alpha", ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		return &PreparedDeepSeekLlmApiExtension{Value: mutable, Accept: func() error { first.Add(1); return nil }}, nil
	})))
	must[func()](t)(registry.Register(root, "test_beta", ExtensionProviderFunc(func(request DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		count := 0.0
		if _, ok := request.Body["messages"]; ok {
			count = 1
		}
		return &PreparedDeepSeekLlmApiExtension{Value: []any{count}, Accept: func() error { second.Add(1); return nil }}, nil
	})))
	prepared := must[*PreparedDeepSeekLlmApiExtensions](t)(registry.Prepare(DeepSeekLlmApiExtensionRequest{
		Body: map[string]any{"messages": []any{}}, Signal: context.Background(), DeepSeekLlmApiHeaderRequest: DeepSeekLlmApiHeaderRequest{SessionID: "s"},
	}))
	mutable["value"] = "changed"
	if len(prepared.Fields) != 2 ||
		fieldJSON(t, prepared.Fields["test_alpha"]) != `{"value":"original"}` ||
		fieldJSON(t, prepared.Fields["test_beta"]) != `[1]` ||
		!reflect.DeepEqual(prepared.FieldNames, []string{"test_alpha", "test_beta"}) {
		t.Fatalf("%v %v", prepared.Fields, prepared.FieldNames)
	}
	var wait sync.WaitGroup
	for range 2 {
		wait.Go(func() {
			if err := prepared.Accept(); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	if first.Load() != 1 || second.Load() != 1 {
		t.Fatalf("%d %d", first.Load(), second.Load())
	}
}

func TestRejectsDuplicateFieldsAndReleasesWithTheOwningFiber(t *testing.T) {
	root, registry, _ := harness(t)
	child, fiber := owner(t, root)
	value := func(text string) DeepSeekLlmApiExtensionProvider {
		return ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
			return &PreparedDeepSeekLlmApiExtension{Value: map[string]any{"value": text}}, nil
		})
	}
	must[func()](t)(registry.Register(child, "test_alpha", value("one")))
	if _, err := registry.Register(root, "test_alpha", value("two")); err == nil || err.Error() != `deepseek-llm-api-extensions: field "test_alpha" is already registered` {
		t.Fatalf("%v", err)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	dispose := must[func()](t)(registry.Register(root, "test_alpha", value("replacement")))
	prepared := must[*PreparedDeepSeekLlmApiExtensions](t)(registry.Prepare(request(context.Background())))
	if len(prepared.Fields) != 1 || fieldJSON(t, prepared.Fields["test_alpha"]) != `{"value":"replacement"}` {
		t.Fatalf("%v", prepared.Fields)
	}
	dispose()
	if prepared := must[*PreparedDeepSeekLlmApiExtensions](t)(registry.Prepare(request(nil))); len(prepared.Fields) != 0 {
		t.Fatalf("%v", prepared.Fields)
	}
}

func TestSettlesEveryAcceptanceBeforeReportingFailures(t *testing.T) {
	root, registry, _ := harness(t)
	var later atomic.Int32
	alpha, beta := errors.New("alpha failed"), errors.New("beta failed")
	must[func()](t)(registry.Register(root, "test_alpha", ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		return &PreparedDeepSeekLlmApiExtension{Value: map[string]any{"value": "x"}, Accept: func() error { return alpha }}, nil
	})))
	must[func()](t)(registry.Register(root, "test_beta", ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		return &PreparedDeepSeekLlmApiExtension{Value: []any{2.0}, Accept: func() error { later.Add(1); panic(beta) }}, nil
	})))
	prepared := must[*PreparedDeepSeekLlmApiExtensions](t)(registry.Prepare(request(nil)))
	var aggregate *AggregateError
	if err := prepared.Accept(); !errors.As(err, &aggregate) || err.Error() != AcceptanceFailedMessage || !reflect.DeepEqual(aggregate.Errors, []error{alpha, beta}) {
		t.Fatalf("%v", err)
	}
	if later.Load() != 1 {
		t.Fatal("later")
	}
}

func TestSingleAcceptanceFailureVerbatimAndUndefinedOmitted(t *testing.T) {
	root, registry, _ := harness(t)
	failure := errors.New("single failure")
	must[func()](t)(registry.Register(root, "test_alpha", ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		return &PreparedDeepSeekLlmApiExtension{Value: map[string]any{"value": "x"}, Accept: func() error { return failure }}, nil
	})))
	must[func()](t)(registry.Register(root, "test_beta", ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		return nil, nil
	})))
	prepared := must[*PreparedDeepSeekLlmApiExtensions](t)(registry.Prepare(request(nil)))
	if len(prepared.Fields) != 1 || fieldJSON(t, prepared.Fields["test_alpha"]) != `{"value":"x"}` {
		t.Fatalf("%v", prepared.Fields)
	}
	if err := prepared.Accept(); err != failure {
		t.Fatalf("%v", err)
	}
}

func TestRejectsInvalidFieldNamesAndOmitsFailingFieldWarningOnce(t *testing.T) {
	root, registry, logs := harness(t)
	for _, name := range []string{"", " test_alpha"} {
		if _, err := registry.Register(root, name, ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
			return nil, nil
		})); err == nil || err.Error() != "deepseek-llm-api-extensions: field must be a non-blank trimmed string" {
			t.Fatalf("%q: %v", name, err)
		}
	}
	var accepted atomic.Int32
	must[func()](t)(registry.Register(root, "test_alpha", ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		return nil, errors.New("prepare failed")
	})))
	must[func()](t)(registry.Register(root, "test_beta", ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		return &PreparedDeepSeekLlmApiExtension{Value: []any{1.0}, Accept: func() error { accepted.Add(1); return nil }}, nil
	})))
	must[func()](t)(registry.Register(root, "test_gamma", ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		return &PreparedDeepSeekLlmApiExtension{Value: func() {}}, nil
	})))
	for range 2 {
		prepared := must[*PreparedDeepSeekLlmApiExtensions](t)(registry.Prepare(request(nil)))
		if len(prepared.Fields) != 1 || fieldJSON(t, prepared.Fields["test_beta"]) != `[1]` {
			t.Fatalf("%v", prepared.Fields)
		}
		if err := prepared.Accept(); err != nil {
			t.Fatal(err)
		}
	}
	if accepted.Load() != 2 {
		t.Fatal("accepted")
	}
	warnings := logs.snapshot()
	if len(warnings) != 2 || !contains(warnings, `deepseek-llm-api-extensions: omitting field "test_alpha" from this request because its preparation failed: prepare failed`) {
		t.Fatalf("%q", warnings)
	}
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func TestStopsWaitingForProviderIgnoringCancellation(t *testing.T) {
	root, registry, _ := harness(t)
	started, hold := make(chan struct{}), make(chan struct{})
	defer close(hold)
	must[func()](t)(registry.Register(root, "test_alpha", ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		close(started)
		<-hold
		return nil, nil
	})))
	signal, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("cancelled during extension preparation")
	go func() { <-started; cancel(reason) }()
	finished := make(chan error, 1)
	go func() { _, err := registry.Prepare(request(signal)); finished <- err }()
	select {
	case err := <-finished:
		if err != reason {
			t.Fatalf("%v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("prepare kept waiting")
	}
}

func TestDoesNotLogFailureCausedByCancellation(t *testing.T) {
	root, registry, logs := harness(t)
	signal, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("cancelled")
	must[func()](t)(registry.Register(root, "test_alpha", ExtensionProviderFunc(func(request DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		cancel(reason)
		return nil, context.Cause(request.Signal)
	})))
	if _, err := registry.Prepare(request(signal)); err != reason {
		t.Fatalf("%v", err)
	}
	if warnings := logs.snapshot(); len(warnings) != 0 {
		t.Fatalf("%q", warnings)
	}
}

func headerOf(value func(DeepSeekLlmApiHeaderRequest) (string, bool, error)) DeepSeekLlmApiHeaderProvider {
	return HeaderProviderFunc(value)
}

func TestComputesHeadersAndReleasesWithTheOwningFiber(t *testing.T) {
	root, registry, _ := harness(t)
	child, fiber := owner(t, root)
	must[func()](t)(registry.RegisterHeader(child, "x-deepseek-harness-test-alpha", headerOf(func(request DeepSeekLlmApiHeaderRequest) (string, bool, error) {
		return request.SessionID, request.SessionID != "", nil
	})))
	must[func()](t)(registry.RegisterHeader(root, "x-deepseek-harness-test-beta", headerOf(func(request DeepSeekLlmApiHeaderRequest) (string, bool, error) {
		return "beta", request.Purpose == "compaction", nil
	})))
	if _, err := registry.RegisterHeader(root, "x-deepseek-harness-test-alpha", headerOf(func(DeepSeekLlmApiHeaderRequest) (string, bool, error) { return "two", true, nil })); err == nil ||
		err.Error() != `deepseek-llm-api-extensions: header "x-deepseek-harness-test-alpha" is already registered` {
		t.Fatalf("%v", err)
	}
	if headers := registry.Headers(DeepSeekLlmApiHeaderRequest{SessionID: "session 1", Purpose: "compaction"}); !reflect.DeepEqual(headers, map[string]string{"x-deepseek-harness-test-alpha": "session 1", "x-deepseek-harness-test-beta": "beta"}) {
		t.Fatalf("%v", headers)
	}
	if headers := registry.Headers(DeepSeekLlmApiHeaderRequest{}); len(headers) != 0 {
		t.Fatalf("%v", headers)
	}
	_ = fiber.Dispose()
	must[func()](t)(registry.RegisterHeader(root, "x-deepseek-harness-test-alpha", headerOf(func(DeepSeekLlmApiHeaderRequest) (string, bool, error) { return "replacement", true, nil })))
	if headers := registry.Headers(DeepSeekLlmApiHeaderRequest{SessionID: "session 1"}); !reflect.DeepEqual(headers, map[string]string{"x-deepseek-harness-test-alpha": "replacement"}) {
		t.Fatalf("%v", headers)
	}
}

func TestRejectsMalformedAndReservedHeaderNames(t *testing.T) {
	root, registry, _ := harness(t)
	provider := headerOf(func(DeepSeekLlmApiHeaderRequest) (string, bool, error) { return "x", true, nil })
	for _, name := range []string{"x-dsh-session-type", "x-dsh-auth-token", "x-deepseek-harness-", "X-Deepseek-Harness-Test",
		"x-deepseek-harness-test-", "x-deepseek-harness-test--alpha", "x-deepseek-harness-test_alpha"} {
		if _, err := registry.RegisterHeader(root, name, provider); err == nil ||
			err.Error() != `deepseek-llm-api-extensions: header "`+name+`" must be a lowercase x-deepseek-harness- name of hyphen-separated ASCII letters and digits` {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"x-deepseek-harness-user-id", "x-deepseek-harness-session-id", "x-deepseek-harness-compact"} {
		if _, err := registry.RegisterHeader(root, name, provider); err == nil || err.Error() != `deepseek-llm-api-extensions: header "`+name+`" is reserved by the adapter` {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestOmitsFailingOrUnsendableHeadersWarningOnce(t *testing.T) {
	root, registry, logs := harness(t)
	must[func()](t)(registry.RegisterHeader(root, "x-deepseek-harness-test-alpha", headerOf(func(DeepSeekLlmApiHeaderRequest) (string, bool, error) {
		return "", false, errors.New("header failed")
	})))
	must[func()](t)(registry.RegisterHeader(root, "x-deepseek-harness-test-beta", headerOf(func(DeepSeekLlmApiHeaderRequest) (string, bool, error) { return "beta", true, nil })))
	must[func()](t)(registry.RegisterHeader(root, "x-deepseek-harness-test-gamma", headerOf(func(request DeepSeekLlmApiHeaderRequest) (string, bool, error) {
		return request.SessionID, true, nil
	})))
	for _, session := range []string{"", " leading", "trailing\t", "a\r\nb", "nul\x00", "父", "é"} {
		if headers := registry.Headers(DeepSeekLlmApiHeaderRequest{SessionID: session}); !reflect.DeepEqual(headers, map[string]string{"x-deepseek-harness-test-beta": "beta"}) {
			t.Fatalf("%q: %v", session, headers)
		}
	}
	if headers := registry.Headers(DeepSeekLlmApiHeaderRequest{SessionID: "inner space\tand tab"}); headers["x-deepseek-harness-test-gamma"] != "inner space\tand tab" || len(headers) != 2 {
		t.Fatalf("%v", headers)
	}
	want := []string{
		`deepseek-llm-api-extensions: omitting header "x-deepseek-harness-test-alpha" from this request because its provider failed: header failed`,
		`deepseek-llm-api-extensions: omitting header "x-deepseek-harness-test-gamma" from this request because its value cannot be sent verbatim as an HTTP field value`,
	}
	if warnings := logs.snapshot(); !reflect.DeepEqual(warnings, want) {
		t.Fatalf("%q", warnings)
	}
}

// orderedValue is a json.Marshaler with a fixed (non-alphabetical) key order,
// like an ordered JS object literal.
type orderedValue struct{}

func (orderedValue) MarshalJSON() ([]byte, error) {
	return []byte(`{"zeta":1, "alpha":{"y":"<b>","x":[2,1]}}`), nil
}

// Go-only: nested key order survives the clone, so the request bytes match
// JSON.stringify of DSH's insertion-ordered value.
func TestOrderedFieldValuesKeepNestedKeyOrder(t *testing.T) {
	root, registry, _ := harness(t)
	raw := json.RawMessage(`{"b":1,"a":{"d":true,"c":null}}`)
	must[func()](t)(registry.Register(root, "test_alpha", ExtensionProviderFunc(func(DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
		return &PreparedDeepSeekLlmApiExtension{Value: []any{orderedValue{}, map[string]any{"k": raw}}}, nil
	})))
	prepared := must[*PreparedDeepSeekLlmApiExtensions](t)(registry.Prepare(DeepSeekLlmApiExtensionRequest{Signal: context.Background()}))
	raw[2] = 'X' // the prepared value is detached from the provider's bytes
	var encoded strings.Builder
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(prepared.Fields["test_alpha"]); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(encoded.String()); got != `[{"zeta":1,"alpha":{"y":"<b>","x":[2,1]}},{"k":{"b":1,"a":{"d":true,"c":null}}}]` {
		t.Fatal(got)
	}
}

// fieldJSON renders one prepared field the way the adapter writes it into the
// request body (JSON.stringify bytes), so the assertions below are byte-exact.
func fieldJSON(t *testing.T, value DeepSeekLlmApiJson) string {
	t.Helper()
	var encoded strings.Builder
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(encoded.String(), "\n")
}
