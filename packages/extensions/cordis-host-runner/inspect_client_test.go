// Port of DSH packages/extensions/cordis-host-runner/tests/inspect-registry.spec.ts
// ("Client inspect completion" and the refusal classification): the cross-page
// query path that D5 does NOT remove — a routed query, the deadline, retained
// diagnostics, cancellation, and disposal.

package cordishostrunner

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
)

// clientProvider is the mirrored Client provider the tests query.
var clientProvider = InspectProviderManifest{
	ID:          "Service",
	Description: "Test Service provider.",
	Methods: []InspectMethodManifest{{
		Name:         "listService",
		Description:  "Inspect one service.",
		InputSchema:  json.RawMessage(`{"type":"object","properties":{"service":{"type":"string"}},"additionalProperties":false}`),
		OutputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"]}`),
	}},
}

// inspectFixture is one registry plus the events it emitted.
type inspectFixture struct {
	t        *testing.T
	root     cordis.Context
	registry *CordisInspectRegistry
	agent    agent.Agent

	mu       sync.Mutex
	requests []CordisInspectQueryRequest
	resolved []string
}

// composeInspect mounts the row alone (no Gateway) so a Client query is
// dispatched instead of failing fast.
func composeInspect(t *testing.T, config cordis.Value) *inspectFixture {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{toolsPlugin{}, nil},
		{&Plugin{}, config},
	} {
		fiber, err := root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	registry, err := cordis.Require(root, InspectKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.SyncClientManifest([]InspectProviderManifest{clientProvider}); err != nil {
		t.Fatal(err)
	}
	fixture := &inspectFixture{t: t, root: root, registry: registry, agent: agenttest.New(root, "agent-a", "")}
	if _, err := root.On(EventInspectQuery, func(args []cordis.Value) cordis.EventResult {
		request, ok := args[0].(CordisInspectQueryRequest)
		if !ok {
			t.Errorf("inspect query argument type = %T", args[0])
			return cordis.Continue()
		}
		fixture.mu.Lock()
		fixture.requests = append(fixture.requests, request)
		fixture.mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := root.On(EventInspectQueryResolved, func(args []cordis.Value) cordis.EventResult {
		resolved, ok := args[0].(CordisInspectQueryResolved)
		if !ok {
			t.Errorf("inspect resolved argument type = %T", args[0])
			return cordis.Continue()
		}
		fixture.mu.Lock()
		fixture.resolved = append(fixture.resolved, resolved.RequestID)
		fixture.mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	return fixture
}

// dispatched returns the queries the registry broadcast so far.
func (f *inspectFixture) dispatched() []CordisInspectQueryRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]CordisInspectQueryRequest(nil), f.requests...)
}

// settledRequests returns the queries announced as no longer answerable.
func (f *inspectFixture) settledRequests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.resolved...)
}

// queryResult is what one routed query produced.
type queryResult struct {
	value any
	err   error
}

// start runs one Client query and waits until it was dispatched.
func (f *inspectFixture) start(signal context.Context) (CordisInspectQueryRequest, <-chan queryResult) {
	f.t.Helper()
	results := make(chan queryResult, 1)
	before := len(f.dispatched())
	go func() {
		value, err := f.registry.Query(InspectPlatformClient, "Service", "listService",
			json.RawMessage(`{"service":"theme"}`), f.agent, signal)
		results <- queryResult{value: value, err: err}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for len(f.dispatched()) == before {
		if time.Now().After(deadline) {
			f.t.Fatal("the query was never dispatched")
		}
		time.Sleep(time.Millisecond)
	}
	requests := f.dispatched()
	return requests[len(requests)-1], results
}

// answer settles one dispatched query the way a page does.
func (f *inspectFixture) answer(request CordisInspectQueryRequest, resolution CordisInspectQueryResolution) CordisInspectResolveAck {
	f.t.Helper()
	return f.registry.ResolveClientQuery(request.AgentID, request.RequestID, resolution)
}

// await waits for one routed query's outcome.
func await(t *testing.T, results <-chan queryResult) queryResult {
	t.Helper()
	select {
	case result := <-results:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("the query never settled")
		return queryResult{}
	}
}

// inspectCode returns the InspectError code of a failure, or "".
func inspectCode(err error) string {
	var inspectFailure *InspectError
	if errors.As(err, &inspectFailure) {
		return inspectFailure.Code
	}
	return ""
}

// TestClientQueryRoutesToAConnectedPage covers DSH "returns a result when the
// Gateway has a connected Client" without a Gateway: the dispatch itself is the
// observable.
func TestClientQueryRoutesToAConnectedPage(t *testing.T) {
	f := composeInspect(t, map[string]any{"clientInspectTimeoutMs": 2_000})
	request, results := f.start(context.Background())
	if request.Provider != "Service" || request.Method != "listService" || request.AgentID != "agent-a" {
		t.Fatalf("request = %+v", request)
	}
	if string(request.Input) != `{"service":"theme"}` {
		t.Fatalf("request input = %s", request.Input)
	}
	if ack := f.answer(request, CordisInspectQueryResolution{OK: true, Data: json.RawMessage(`{"name":"theme"}`)}); !ack.Accepted {
		t.Fatal("a valid answer must be accepted")
	}
	result := await(t, results)
	if result.err != nil {
		t.Fatal(result.err)
	}
	encoded, err := json.Marshal(result.value)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"name":"theme"}` {
		t.Fatalf("value = %s", encoded)
	}
	if settled := f.settledRequests(); len(settled) != 1 || settled[0] != request.RequestID {
		t.Fatalf("resolved = %v", settled)
	}
}

// TestClientQueryFailsFastWithoutALiveClient covers DSH "does not dispatch a
// query when the Gateway has no connected Client".
func TestClientQueryFailsFastWithoutALiveClient(t *testing.T) {
	f := composeInspect(t, map[string]any{"clientInspectTimeoutMs": 2_000})
	fiber, err := f.root.Plugin(gateway.Plugin{}, nil)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	_, queryErr := f.registry.Query(InspectPlatformClient, "Service", "listService",
		json.RawMessage(`{"service":"theme"}`), f.agent, context.Background())
	if queryErr == nil {
		t.Fatal("a Client query without a page must fail")
	}
	if code := inspectCode(queryErr); code != InspectClientUnavailable {
		t.Fatalf("code = %q (%v)", code, queryErr)
	}
	if message := queryErr.Error(); !strings.Contains(message, "has no connected Harness page") {
		t.Fatalf("message = %q", message)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("the refusal waited %v; it must fail fast", elapsed)
	}
	if dispatched := f.dispatched(); len(dispatched) != 0 {
		t.Fatalf("dispatched = %+v", dispatched)
	}
	if settled := f.settledRequests(); len(settled) != 0 {
		t.Fatalf("resolved = %v", settled)
	}
}

// TestClientQueryKeepsTheDeadlineAndItsDiagnostic covers DSH "keeps the
// response deadline when the Client disconnects after dispatch" and "returns the
// Client catalog failure at the deadline instead of losing it".
func TestClientQueryKeepsTheDeadlineAndItsDiagnostic(t *testing.T) {
	f := composeInspect(t, map[string]any{"clientInspectTimeoutMs": 60})
	request, results := f.start(context.Background())
	if ack := f.answer(request, CordisInspectQueryResolution{
		Reason: InspectResolutionProviderError, Message: `no catalogued Service named "remote"`,
	}); ack.Accepted {
		t.Fatal("a refusal must not settle the query")
	}
	result := await(t, results)
	if result.err == nil {
		t.Fatal("an unanswered query must fail at its deadline")
	}
	if code := inspectCode(result.err); code != InspectTimeout {
		t.Fatalf("code = %q (%v)", code, result.err)
	}
	want := `Service.listService: Client inspect query Service.listService timed out after 60ms. ` +
		`Client failure: provider-error: no catalogued Service named "remote"`
	if message := result.err.Error(); message != want {
		t.Fatalf("message = %q, want %q", message, want)
	}
	if settled := f.settledRequests(); len(settled) != 1 {
		t.Fatalf("resolved = %v", settled)
	}
	if ack := f.answer(request, CordisInspectQueryResolution{OK: true, Data: json.RawMessage(`{"name":"theme"}`)}); ack.Accepted {
		t.Fatal("a late answer must not be accepted")
	}
}

// TestClientQueryLetsTheFirstValidAnswerWin covers DSH "allows a later
// successful page to win after another page fails" and "keeps the first failure
// when several pages fail".
func TestClientQueryLetsTheFirstValidAnswerWin(t *testing.T) {
	f := composeInspect(t, map[string]any{"clientInspectTimeoutMs": 2_000})
	request, results := f.start(context.Background())
	f.answer(request, CordisInspectQueryResolution{Reason: InspectResolutionProviderError, Message: "page failed"})
	f.answer(request, CordisInspectQueryResolution{Reason: InspectResolutionProviderError, Message: "second failure"})
	if ack := f.answer(request, CordisInspectQueryResolution{OK: true, Data: json.RawMessage(`{"name":"theme"}`)}); !ack.Accepted {
		t.Fatal("a later valid answer must win")
	}
	result := await(t, results)
	if result.err != nil {
		t.Fatal(result.err)
	}
	encoded, _ := json.Marshal(result.value)
	if string(encoded) != `{"name":"theme"}` {
		t.Fatalf("value = %s", encoded)
	}
}

// TestClientQueryRetainsOutputValidationErrors covers DSH "retains output
// validation errors for timeout diagnostics" and "accepts valid output after an
// invalid response".
func TestClientQueryRetainsOutputValidationErrors(t *testing.T) {
	f := composeInspect(t, map[string]any{"clientInspectTimeoutMs": 60})
	request, results := f.start(context.Background())
	if ack := f.answer(request, CordisInspectQueryResolution{OK: true, Data: json.RawMessage(`{}`)}); ack.Accepted {
		t.Fatal("an answer outside the output schema must not settle the query")
	}
	result := await(t, results)
	if code := inspectCode(result.err); code != InspectTimeout {
		t.Fatalf("code = %q (%v)", code, result.err)
	}
	if message := result.err.Error(); !strings.Contains(message, "Client Cordis inspect Service.listService returned invalid output") {
		t.Fatalf("message = %q", message)
	}
}

// TestClientQueryIgnoresAnotherAgent covers DSH "ignores responses from another
// Agent without retaining their error".
func TestClientQueryIgnoresAnotherAgent(t *testing.T) {
	f := composeInspect(t, map[string]any{"clientInspectTimeoutMs": 60})
	request, results := f.start(context.Background())
	if ack := (f.registry.ResolveClientQuery("agent-b", request.RequestID,
		CordisInspectQueryResolution{Reason: InspectResolutionProviderError, Message: "page failed"})).Accepted; ack {
		t.Fatal("another Agent's answer must not be accepted")
	}
	result := await(t, results)
	// Its diagnostic is not retained, so the deadline reports the generic text.
	if message := result.err.Error(); !strings.HasSuffix(message, "60ms. Open or reconnect the Harness page, then retry.") {
		t.Fatalf("message = %q", message)
	}
}

// TestClientQueryCancelsBeforeTheDeadline covers DSH "cancels before the
// deadline" and "does not dispatch or start a timer for an already cancelled
// query".
func TestClientQueryCancelsBeforeTheDeadline(t *testing.T) {
	f := composeInspect(t, map[string]any{"clientInspectTimeoutMs": 2_000})
	ctx, cancel := context.WithCancel(context.Background())
	request, results := f.start(ctx)
	cancel()
	result := await(t, results)
	if !errors.Is(result.err, context.Canceled) {
		t.Fatalf("cancellation = %v", result.err)
	}
	if settled := f.settledRequests(); len(settled) != 1 || settled[0] != request.RequestID {
		t.Fatalf("resolved = %v", settled)
	}
	if ack := f.answer(request, CordisInspectQueryResolution{OK: true, Data: json.RawMessage(`{"name":"theme"}`)}); ack.Accepted {
		t.Fatal("a cancelled query must not accept an answer")
	}

	aborted, abort := context.WithCancel(context.Background())
	abort()
	before := len(f.dispatched())
	if _, err := f.registry.Query(InspectPlatformClient, "Service", "listService",
		json.RawMessage(`{"service":"theme"}`), f.agent, aborted); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-cancelled query = %v", err)
	}
	if len(f.dispatched()) != before {
		t.Fatal("a pre-cancelled query must not be dispatched")
	}
}

// TestClientQuerySettlesOnDisposal covers DSH "settles all pending requests
// when the registry is disposed".
func TestClientQuerySettlesOnDisposal(t *testing.T) {
	f := composeInspect(t, map[string]any{"clientInspectTimeoutMs": 2_000})
	first, firstResults := f.start(context.Background())
	second, secondResults := f.start(context.Background())
	if err := f.root.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	for _, results := range []<-chan queryResult{firstResults, secondResults} {
		result := await(t, results)
		if code := inspectCode(result.err); code != InspectClientUnavailable {
			t.Fatalf("code = %q (%v)", code, result.err)
		}
		if message := result.err.Error(); !strings.HasSuffix(message, ": Client inspect registry was disposed") {
			t.Fatalf("message = %q", message)
		}
	}
	if first.RequestID == second.RequestID {
		t.Fatal("request identities must be distinct")
	}
}

// TestClientQueryLeavesHostQueriesAlone covers DSH "leaves local Host queries
// outside the Client response deadline".
func TestClientQueryLeavesHostQueriesAlone(t *testing.T) {
	f := composeInspect(t, map[string]any{"clientInspectTimeoutMs": 2_000})
	dispose, err := f.registry.Register(HostInspectProviderRegistration{
		Manifest: clientProvider,
		Query: func(string, json.RawMessage, HostInspectQueryContext) (any, error) {
			return map[string]any{"name": "local"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer dispose()
	value, err := f.registry.Query(InspectPlatformHost, "Service", "listService",
		json.RawMessage(`{}`), f.agent, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(value)
	if string(encoded) != `{"name":"local"}` {
		t.Fatalf("value = %s", encoded)
	}
	if dispatched := f.dispatched(); len(dispatched) != 0 {
		t.Fatalf("dispatched = %+v", dispatched)
	}
}

// TestClientQueryRefusals covers the pre-routing refusals of a Client query.
func TestClientQueryRefusals(t *testing.T) {
	f := composeInspect(t, map[string]any{"clientInspectTimeoutMs": 2_000})
	_, err := f.registry.Query(InspectPlatformClient, "Missing", "listService",
		json.RawMessage(`{}`), f.agent, context.Background())
	if code := inspectCode(err); code != InspectProviderNotFound {
		t.Fatalf("unknown provider = %q (%v)", code, err)
	}
	_, err = f.registry.Query(InspectPlatformClient, "Service", "missing",
		json.RawMessage(`{}`), f.agent, context.Background())
	if code := inspectCode(err); code != InspectMethodNotFound {
		t.Fatalf("unknown method = %q (%v)", code, err)
	}
	_, err = f.registry.Query(InspectPlatformClient, "Service", "listService",
		json.RawMessage(`{"extra":true}`), f.agent, context.Background())
	if code := inspectCode(err); code != InspectInvalidInput {
		t.Fatalf("invalid input = %q (%v)", code, err)
	}
	if dispatched := f.dispatched(); len(dispatched) != 0 {
		t.Fatalf("a refused query must not be dispatched: %+v", dispatched)
	}
}

// TestResolveInspectQueryWire drives the Remote method through the Gateway.
func TestResolveInspectQueryWire(t *testing.T) {
	c := compose(t, map[string]any{"clientInspectTimeoutMs": 2_000})
	// An identity no query ever minted is acknowledged as not accepted; a
	// refusal and an unknown request must never fail the call.
	ack, err := c.invoke(t, "resolveInspectQuery", map[string]any{
		"agentId": "agent-a", "requestId": "inspect-404",
		"resolution": map[string]any{"ok": false, "reason": "provider-missing", "message": "gone"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if encoded, _ := json.Marshal(ack); string(encoded) != `{"accepted":false}` {
		t.Fatalf("unknown request = %s", encoded)
	}
	ack, err = c.invoke(t, "resolveInspectQuery", map[string]any{
		"agentId": "agent-a", "requestId": "inspect-404",
		"resolution": map[string]any{"ok": true, "data": map[string]any{"name": "theme"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if encoded, _ := json.Marshal(ack); string(encoded) != `{"accepted":false}` {
		t.Fatalf("no pending query = %s", encoded)
	}
	// DSH's strict `resolution` union refuses a reason outside its five values
	// at the wire boundary, before any query state is consulted.
	_, err = c.invoke(t, "resolveInspectQuery", map[string]any{
		"agentId": "agent-a", "requestId": "inspect-404",
		"resolution": map[string]any{"ok": false, "reason": "made-up", "message": "x"},
	})
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != gateway.CodeInputInvalid {
		t.Fatalf("unknown reason = %v", err)
	}
	if remote.Message != `typert gateway: dynamicCordisRunner/resolveInspectQuery: wire field "resolution" failed boundary validation` {
		t.Fatalf("message = %q", remote.Message)
	}
	if field, _ := remote.Details["field"].(string); field != "resolution" {
		t.Fatalf("field = %v", remote.Details)
	}
	// A refusal with no reason is refused the same way.
	_, err = c.invoke(t, "resolveInspectQuery", map[string]any{
		"agentId": "agent-a", "requestId": "inspect-404",
		"resolution": map[string]any{"ok": false, "message": "x"},
	})
	if remote := gateway.RemoteErrorOf(err); remote == nil || remote.Code != gateway.CodeInputInvalid {
		t.Fatalf("missing reason = %v", err)
	}
	// Both arms are strict about their members: a refusal needs its message, a
	// result needs its data, and neither arm admits an undeclared member.
	for name, resolution := range map[string]map[string]any{
		"missing message": {"ok": false, "reason": "cancelled"},
		"missing data":    {"ok": true},
		"extra success":   {"ok": true, "data": map[string]any{}, "reason": "cancelled"},
		"extra refusal":   {"ok": false, "reason": "cancelled", "message": "x", "data": map[string]any{}},
		"missing ok":      {"reason": "cancelled", "message": "x"},
	} {
		_, err := c.invoke(t, "resolveInspectQuery", map[string]any{
			"agentId": "agent-a", "requestId": "inspect-404",
			"resolution": resolution,
		})
		remote := gateway.RemoteErrorOf(err)
		if remote == nil || remote.Code != gateway.CodeInputInvalid {
			t.Fatalf("%s = %v", name, err)
		}
		if remote.Message != `typert gateway: dynamicCordisRunner/resolveInspectQuery: wire field "resolution" failed boundary validation` {
			t.Fatalf("%s: message = %q", name, remote.Message)
		}
	}
}
