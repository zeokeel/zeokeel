// Port of DSH packages/extensions/tool-cordis/tests/tool.spec.ts: directory
// discovery, exact queries, the Agent requirement, the concurrency
// classification, and the malformed-query refusals.

package toolcordis

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	cordishostrunner "github.com/zeokeel/zeokeel/packages/extensions/cordis-host-runner"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// harness is one composed host with the inspect registry and this row.
type harness struct {
	t       *testing.T
	root    cordis.Context
	service *tools.ToolsService
	inspect *cordishostrunner.CordisInspectRegistry
	fiber   *cordis.Fiber
	agent   agent.Agent
	scope   *scope.Scope
}

// mustPlugin mounts a plugin and fails unless it activates.
func mustPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = errors.New("the fiber did not activate (state " + fiber.State().String() + ")")
		}
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

// fixture mounts session projections, system prompt, tools, the native root,
// the inspect registry and this row.
func fixture(t *testing.T) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mustPlugin(t, root, sessionprojection.Plugin{}, nil)
	mustPlugin(t, root, &systemprompt.Plugin{}, map[string]any{"personaPrefix": ""})
	mustPlugin(t, root, &tools.Plugin{}, nil)
	mustPlugin(t, root, toolregistrynative.Plugin{}, nil)
	// A short Client inspect deadline keeps the routing timeout test fast.
	mustPlugin(t, root, &cordishostrunner.Plugin{}, map[string]any{"clientInspectTimeoutMs": 30})
	fiber := mustPlugin(t, root, &Plugin{}, nil)
	service, ok := root.Get(tools.Key)
	if !ok {
		t.Fatal("no tools service")
	}
	inspect, ok := root.Get(cordishostrunner.InspectKey)
	if !ok {
		t.Fatal("no cordisInspect service")
	}
	return &harness{t: t, root: root, service: service, inspect: inspect, fiber: fiber}
}

// tool resolves the registered definition.
func (h *harness) tool() *tools.ToolDefinition {
	h.t.Helper()
	definition, err := h.service.Get(toolName, nil)
	if err != nil || definition == nil {
		h.t.Fatalf("%s: %v", toolName, err)
	}
	return definition
}

// withAgent gives the harness an Agent-backed Session in its own scope.
func (h *harness) withAgent() agent.Agent {
	h.t.Helper()
	stub := agenttest.New(h.root, "cordis-agent", "")
	created, err := scope.CreateScope(h.root, stub, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	h.agent = stub
	h.scope = created
	return stub
}

// execute runs one call.
func (h *harness) execute(args map[string]any, exec *tools.ToolExecution) (any, error) {
	h.t.Helper()
	encoded, err := json.Marshal(args)
	if err != nil {
		h.t.Fatal(err)
	}
	if exec == nil {
		exec = &tools.ToolExecution{Name: toolName, Signal: context.Background()}
	}
	return h.tool().Execute(encoded, exec)
}

// TestListsProvidersWithoutQuery mirrors DSH "lists providers without query and
// withdraws its single registration on disposal".
func TestListsProvidersWithoutQuery(t *testing.T) {
	h := fixture(t)
	definitions, err := h.service.GetAll(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(definitions) != 1 || definitions[0].Name != toolName {
		t.Fatalf("tools: %+v", definitions)
	}
	value, err := h.execute(map[string]any{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	// The directory holds the Host providers the runner row registers; DSH's
	// Service and Event providers are not ported (decision D5, see that
	// package).
	var directory struct {
		Providers []struct {
			Platform string `json:"platform"`
			ID       string `json:"id"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(encoded, &directory); err != nil {
		t.Fatal(err)
	}
	if len(directory.Providers) != 3 || directory.Providers[0].ID != "Config" ||
		directory.Providers[1].ID != "Runtime" || directory.Providers[2].ID != "Tool" {
		t.Fatalf("value = %s", encoded)
	}
	for _, provider := range directory.Providers {
		if provider.Platform != "host" {
			t.Fatalf("value = %s", encoded)
		}
	}
	// The rendered content is DSH's `JSON.stringify(value, null, 2)`.
	content, err := h.tool().Output.Render(nil, encoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(content) != 1 || !strings.HasPrefix(content[0].Text, "{\n  \"providers\": [\n") ||
		!strings.Contains(content[0].Text, `"id": "Runtime"`) {
		t.Fatalf("render: %+v", content)
	}
	presented := h.tool().PresentCall([]byte(`{}`))
	encodedView, err := json.Marshal(presented)
	if err != nil {
		t.Fatal(err)
	}
	if string(encodedView) != `{"card":"generic","title":"List Cordis Inspect Providers","kind":"read"}` {
		t.Fatalf("presentCall = %s", encodedView)
	}
	// The single registration leaves with the row's fiber.
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if remaining, err := h.service.GetAll(nil); err != nil || len(remaining) != 0 {
		t.Fatalf("tools after disposal: %+v (%v)", remaining, err)
	}
}

// TestRequiresAnAgentForAQueryButNotForDiscovery mirrors DSH "requires an Agent
// for a query but not for discovery".
func TestRequiresAnAgentForAQueryButNotForDiscovery(t *testing.T) {
	h := fixture(t)
	if _, err := h.execute(map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	_, err := h.execute(map[string]any{"query": map[string]any{
		"platform": "host", "provider": "Service", "method": "listService",
	}}, nil)
	if err == nil {
		t.Fatal("a query without an Agent was accepted")
	}
	if err.Error() != "Cordis inspection requires an Agent-backed session" {
		t.Fatalf("message = %q", err.Error())
	}
	var unavailable *tools.ToolContextUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("error type: %T", err)
	}
}

// TestQueriesOneHostProviderThroughTheRegistry mirrors the forwarded query: a
// Host provider answers, and the result carries DSH's member order.
func TestQueriesOneHostProviderThroughTheRegistry(t *testing.T) {
	h := fixture(t)
	who := h.withAgent()
	if _, err := h.inspect.Register(cordishostrunner.HostInspectProviderRegistration{
		Manifest: cordishostrunner.InspectProviderManifest{
			ID: "host-services", Description: "Host runtime services",
			Methods: []cordishostrunner.InspectMethodManifest{{
				Name: "list", Description: "List services",
				InputSchema:  json.RawMessage(`{"type":"object","properties":{"service":{"type":"string"}},"additionalProperties":false}`),
				OutputSchema: json.RawMessage(`{"type":"object","properties":{"answer":{"type":"integer"}},"required":["answer"],"additionalProperties":false}`),
			}},
		},
		Query: func(method string, input json.RawMessage, queryContext cordishostrunner.HostInspectQueryContext) (any, error) {
			if method != "list" || queryContext.Agent != who {
				t.Fatalf("query %q agent %v", method, queryContext.Agent)
			}
			var fields map[string]any
			if err := json.Unmarshal(input, &fields); err != nil {
				t.Fatal(err)
			}
			if fields["service"] != "tools" {
				t.Fatalf("input = %s", input)
			}
			return map[string]any{"answer": 42}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Discovery lists the provider with its methods.
	value, err := h.execute(map[string]any{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(value)
	if !strings.Contains(string(encoded), `"platform":"host"`) || !strings.Contains(string(encoded), `"id":"host-services"`) {
		t.Fatalf("directory = %s", encoded)
	}
	exec := &tools.ToolExecution{Name: toolName, Signal: context.Background(), Agent: who}
	answer, err := h.execute(map[string]any{"query": map[string]any{
		"platform": "host", "provider": "host-services", "method": "list",
		"input": map[string]any{"service": "tools"},
	}}, exec)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ = json.Marshal(answer)
	if string(encoded) != `{"platform":"host","provider":"host-services","method":"list","data":{"answer":42}}` {
		t.Fatalf("answer = %s", encoded)
	}
	query := &InspectQuery{Platform: "host", Provider: "host-services", Method: "list"}
	view, _ := json.Marshal(PresentInspectCall(InspectArgs{Query: query}))
	if string(view) != `{"card":"generic","title":"Query Cordis host host-services.list","kind":"read"}` {
		t.Fatalf("presentCall = %s", view)
	}
}

// TestReportsTheInspectRefusals mirrors the registry's error codes through the
// tool: an unknown provider, an unknown method and a Client query.
func TestReportsTheInspectRefusals(t *testing.T) {
	h := fixture(t)
	who := h.withAgent()
	exec := &tools.ToolExecution{Name: toolName, Signal: context.Background(), Agent: who}
	_, err := h.execute(map[string]any{"query": map[string]any{
		"platform": "host", "provider": "missing", "method": "list",
	}}, exec)
	if err == nil || !strings.Contains(err.Error(), `Host Cordis inspect provider "missing" is not registered`) {
		t.Fatalf("unknown provider: %v", err)
	}
	// A mirrored Client provider is dispatched to the pages; with none
	// connected the query ends at its deadline (DSH's Client response
	// deadline) instead of failing before dispatch.
	if err := h.inspect.SyncClientManifest([]cordishostrunner.InspectProviderManifest{{
		ID: "ui-cordis", Description: "Client inspect",
		Methods: []cordishostrunner.InspectMethodManifest{{
			Name: "services", Description: "List services",
			InputSchema:  json.RawMessage(`{"type":"object"}`),
			OutputSchema: json.RawMessage(`{"type":"object"}`),
		}},
	}}); err != nil {
		t.Fatal(err)
	}
	_, err = h.execute(map[string]any{"query": map[string]any{
		"platform": "client", "provider": "ui-cordis", "method": "services",
	}}, exec)
	if err == nil || !strings.Contains(err.Error(), "timed out after 30ms. Open or reconnect the Harness page, then retry.") {
		t.Fatalf("client query: %v", err)
	}
	_, err = h.execute(map[string]any{"query": map[string]any{
		"platform": "client", "provider": "ui-cordis", "method": "missing",
	}}, exec)
	if err == nil || !strings.Contains(err.Error(), `has no method "missing"`) {
		t.Fatalf("unknown method: %v", err)
	}
}

// TestClassifiesConcurrencyAndRejectsMalformedQueries mirrors DSH "declares
// discovery and valid queries parallel-safe" and the malformed-query refusals.
func TestClassifiesConcurrencyAndRejectsMalformedQueries(t *testing.T) {
	h := fixture(t)
	definition := h.tool()
	if !definition.IsConcurrencySafe([]byte(`{}`)) {
		t.Fatal("discovery must be parallel safe")
	}
	for _, platform := range []string{"host", "client"} {
		args, _ := json.Marshal(map[string]any{"query": map[string]any{
			"platform": platform, "provider": "Service", "method": "listService",
		}})
		if !definition.IsConcurrencySafe(args) {
			t.Fatalf("%s query must be parallel safe", platform)
		}
	}
	if definition.IsConcurrencySafe([]byte(`{"query":{}}`)) {
		t.Fatal("a malformed query must not be parallel safe")
	}
	for _, malformed := range []string{`{"query":null}`, `{"query":{}}`, `{"query":{"platform":"host","provider":"Service"}}`,
		`{"query":{"platform":"other","provider":"Service","method":"listService"}}`} {
		if _, err := definition.Execute([]byte(malformed), &tools.ToolExecution{Name: toolName, Signal: context.Background()}); err == nil {
			t.Fatalf("malformed query accepted: %s", malformed)
		}
	}
}
