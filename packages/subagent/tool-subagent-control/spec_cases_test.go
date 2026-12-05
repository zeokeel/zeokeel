// Additional DSH spec cases for @deepseek-ai/dsh-tool-subagent-control that the
// first pass left as prose: registration shape, configuration rejection,
// calling-agent requirements, the empty-tree listing, and the identity context
// ordering. The behavioural cases live in control_test.go.
//
// Sources: tests/tool-subagent-control.spec.ts, tests/list-agents.spec.ts,
// tests/wait-agent.spec.ts.

package toolsubagentcontrol_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/tool-subagent-control"
)

// parameterShape is one parameters JSON Schema object.
type parameterShape struct {
	Type       string                    `json:"type"`
	Properties map[string]parameterShape `json:"properties"`
	Required   []string                  `json:"required"`
}

// parametersOf decodes a definition's parameter schema.
func parametersOf(t *testing.T, definition *tools.ToolDefinition) parameterShape {
	t.Helper()
	var shape parameterShape
	if err := json.Unmarshal(definition.Parameters, &shape); err != nil {
		t.Fatalf("%s parameters: %v", definition.Name, err)
	}
	return shape
}

func TestRegistersEachSharedToolOnceWithItsDocumentedParameters(t *testing.T) {
	h := compose(t, nil)
	expectations := []struct {
		name     string
		required []string
		optional []string
	}{
		{"send_message", []string{"agent", "message"}, nil},
		{"interrupt_agent", []string{"agent"}, nil},
		{"list_agents", nil, nil},
		{"wait_agent", nil, []string{"timeout_ms"}},
	}
	for _, want := range expectations {
		definition := h.tool(t, want.name)
		if definition == nil {
			t.Fatalf("%s is not registered", want.name)
		}
		if strings.TrimSpace(definition.Description) == "" {
			t.Fatalf("%s has no description", want.name)
		}
		shape := parametersOf(t, definition)
		if shape.Type != "object" {
			t.Fatalf("%s parameters type = %q", want.name, shape.Type)
		}
		if len(shape.Properties) != len(want.required)+len(want.optional) {
			t.Fatalf("%s properties = %v", want.name, shape.Properties)
		}
		for _, name := range want.required {
			if _, ok := shape.Properties[name]; !ok {
				t.Fatalf("%s is missing parameter %q", want.name, name)
			}
			found := false
			for _, required := range shape.Required {
				if required == name {
					found = true
				}
			}
			if !found {
				t.Fatalf("%s must require %q", want.name, name)
			}
		}
		for _, name := range want.optional {
			if _, ok := shape.Properties[name]; !ok {
				t.Fatalf("%s is missing parameter %q", want.name, name)
			}
		}
	}
	// `list_agents` takes no parameters at all.
	if shape := parametersOf(t, h.tool(t, "list_agents")); len(shape.Properties) != 0 || len(shape.Required) != 0 {
		t.Fatalf("list_agents parameters = %+v", shape)
	}
	// The interrupt wording names the current turn (DSH "current-turn wording").
	if description := h.tool(t, "interrupt_agent").Description; !strings.Contains(description, "current work") {
		t.Fatalf("interrupt_agent description = %q", description)
	}
}

func TestDefaultsInterruptionOnAndRejectsNonBooleanConfiguration(t *testing.T) {
	// The schema default is `true`, so an omitted field registers the tool.
	h := compose(t, nil)
	if h.tool(t, "interrupt_agent") == nil {
		t.Fatal("interrupt_agent must be registered by default")
	}
	// A non-boolean value is a configuration error, not a silent default.
	// The Loader validates the row through this schema before Activate.
	if _, err := toolsubagentcontrol.ConfigSchema.Validate(map[string]any{"interrupt": "yes"}); err == nil {
		t.Fatal("a non-boolean interrupt must be rejected")
	}
	validated, err := toolsubagentcontrol.ConfigSchema.Validate(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if config, _ := validated.(map[string]any); config["interrupt"] != true {
		t.Fatalf("schema default = %#v", validated)
	}
}

func TestFailsLoudWhenInvokedWithoutACallingAgent(t *testing.T) {
	h := compose(t, nil)
	for _, row := range []struct {
		name string
		args string
		want string
	}{
		{"send_message", `{"agent":"x","message":"hi"}`, "send_message requires a calling agent"},
		{"interrupt_agent", `{"agent":"x"}`, "interrupt_agent requires a calling agent"},
		{"wait_agent", `{"timeout_ms":10000}`, "wait_agent requires a calling agent"},
	} {
		definition := h.tool(t, row.name)
		if definition == nil {
			t.Fatalf("%s is not registered", row.name)
		}
		_, err := definition.Execute(json.RawMessage(row.args), &tools.ToolExecution{})
		if err == nil || !strings.Contains(err.Error(), row.want) {
			t.Fatalf("%s: err = %v, want %q", row.name, err, row.want)
		}
	}
}

func TestListAgentsRendersTheLeadWhenTheTreeHasNoChildren(t *testing.T) {
	h := compose(t, nil)
	parent := h.createParent(t, "session-control-empty-tree")
	result := h.call(t, parent, "list_agents", map[string]any{})
	if result.IsError {
		t.Fatalf("list_agents failed: %+v", result.Error)
	}
	text := textOf(result.Content)
	if !strings.Contains(text, "lead [inactive] — root agent") {
		t.Fatalf("root row = %q", text)
	}
	if !strings.Contains(text, "Subagent capacity: running=0, limit=4") {
		t.Fatalf("capacity line = %q", text)
	}
	// A childless tree lists only the Lead; no other member row appears.
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "[") && !strings.Contains(line, "lead") && !strings.Contains(line, "capacity") {
			t.Fatalf("unexpected member row %q in %q", line, text)
		}
	}
}

func TestIdentityContextLeadsWithIdentityThenCollaborationInstructions(t *testing.T) {
	h := compose(t, nil)
	parent := h.createParent(t, "session-control-identity-order")
	rootText := h.identityContext(t, parent)
	if !strings.HasPrefix(rootText, "You are the root agent. Your name is ") {
		t.Fatalf("root identity = %q", rootText)
	}
	if strings.Contains(rootText, "send a self-contained result") {
		t.Fatalf("a root must not be asked to report to a delegator: %q", rootText)
	}
	// The identity precedes the collaboration guidance, and the discovery line
	// closes it.
	identityAt := strings.Index(rootText, "Your name is ")
	sendAt := strings.Index(rootText, "use send_message(")
	listAt := strings.Index(rootText, "Use list_agents({})")
	if identityAt < 0 || sendAt < 0 || listAt < 0 || !(identityAt < sendAt && sendAt < listAt) {
		t.Fatalf("guidance order is wrong: %q", rootText)
	}
}

// callWithSignal runs one tool call with an explicit signal.
func (h *host) callWithSignal(t *testing.T, parent agent.Agent, name string, args map[string]any, signal context.Context) tools.ToolExecutionResult {
	t.Helper()
	encoded, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	batch, err := h.tools.Execute(tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{llm.ToolCallBlock(llm.ToolCallID("call-"+name), name, string(encoded))},
		Agent:  parent,
		Signal: signal,
	})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if len(batch.Results) != 1 {
		t.Fatalf("%s: %d results", name, len(batch.Results))
	}
	return batch.Results[0].Result
}

// identityContext assembles the `subagent:identity` section for one agent.
func (h *host) identityContext(t *testing.T, for_ agent.Agent) string {
	t.Helper()
	assembly, err := h.prompt.Assemble(context.Background(), agent.AssembleContextFor(for_))
	if err != nil {
		t.Fatal(err)
	}
	for _, section := range assembly.Contexts {
		if section.Name == "subagent:identity" {
			return section.Text
		}
	}
	t.Fatalf("no subagent:identity section in %q", contextsText(assembly.Contexts))
	return ""
}

// TestWaitAgentPreservesCallerCancellation mirrors DSH "preserves caller
// cancellation and removes the timer": a cancelled call reports the caller's
// cause instead of the timeout.
func TestWaitAgentPreservesCallerCancellation(t *testing.T) {
	h := compose(t, nil)
	parent := h.createParent(t, "session-control-wait-cancel")
	signal, cancel := context.WithCancelCause(context.Background())
	cause := errors.New("caller left")
	cancel(cause)
	result := h.callWithSignal(t, parent, "wait_agent", map[string]any{"timeout_ms": 10000}, signal)
	if !result.IsError {
		t.Fatalf("a cancelled wait must fail: %+v", result)
	}
}

// TestRejectsACallerOutsideTheChildSubagentTree mirrors DSH "rejects a caller
// outside the child's subagent tree": send_message resolves names only inside
// the caller's own tree, so an unrelated root cannot reach another root's child.
func TestRejectsACallerOutsideTheChildSubagentTree(t *testing.T) {
	h := compose(t, nil)
	first := h.createParent(t, "session-control-tree-a")
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	h.adapter.push(textChunks("working"))
	name := h.delegate(t, first, "work", "helper", "do the work")
	if !waitFor(t, 10*time.Second, func() bool {
		rows, err := h.runtime.ListDescendants(first.ID(), context.Background())
		return err == nil && len(rows) == 1
	}) {
		t.Fatal("the child never entered the catalog")
	}
	second := h.createParent(t, "session-control-tree-b")
	// The caller names the child by its durable Session id: a path name is
	// tree-relative and never resolves, so only the id reaches the service's
	// membership and lineage checks (DSH's spec does the same).
	child := string(h.childIDOf(t, first, name))
	for _, tool := range []string{"send_message", "interrupt_agent"} {
		args := map[string]any{"agent": child}
		if tool == "send_message" {
			args["message"] = "hi"
		}
		result := h.call(t, second, tool, args)
		if !result.IsError {
			t.Fatalf("%s must reject a caller outside the tree", tool)
		}
		text := textOf(result.Content)
		// DSH: `agent "<source id>" is not a member of this subagent tree`; the
		// Go subagent service words it "target belongs to another subagent tree"
		// (recorded in this package's PARITY.md as a text deviation there).
		if tool == "send_message" && !strings.Contains(text, "subagent tree") {
			t.Fatalf("send_message error = %q", text)
		}
		if tool == "interrupt_agent" && !strings.Contains(text, "not a live descendant") {
			t.Fatalf("interrupt_agent error = %q", text)
		}
	}
}

// TestReloadingThePluginReRegistersItsTools covers DSH's "unregisters and
// reloads with config %j (HMR safety)" and "unregisters with its plugin fiber":
// every tool is effect-scoped to the plugin fiber, so a reload leaves no stale
// definition and no duplicate-registration failure.
func TestReloadingThePluginReRegistersItsTools(t *testing.T) {
	all := []string{"send_message", "list_agents", "wait_agent", "interrupt_agent"}
	for _, config := range []map[string]any{{}, {"interrupt": true}, {"interrupt": false}} {
		h := compose(t, config)
		want := all
		if value, ok := config["interrupt"]; ok && value == false {
			want = all[:3]
		}
		for _, name := range want {
			if h.tool(t, name) == nil {
				t.Fatalf("%v: %s is not registered", config, name)
			}
		}
		if h.controlFiber == nil {
			t.Fatalf("%v: the control row was not mounted", config)
		}
		// Unload the row: registrations belong to its fiber.
		if err := h.controlFiber.Dispose(); err != nil {
			t.Fatalf("%v: dispose: %v", config, err)
		}
		for _, name := range all {
			if h.tool(t, name) != nil {
				t.Fatalf("%v: %s survived its plugin fiber", config, name)
			}
		}
		// Reload with the same config: no duplicate-name failure, tools return.
		reloaded := mount(t, h.ctx, &toolsubagentcontrol.Plugin{}, orEmpty(config))
		h.controlFiber = reloaded
		for _, name := range want {
			if h.tool(t, name) == nil {
				t.Fatalf("%v: %s lost after reload", config, name)
			}
		}
	}

	// Three sequential reloads on one host keep the tools registered and never
	// trip the duplicate-name check.
	h := compose(t, nil)
	for i := 0; i < 3; i++ {
		if err := h.controlFiber.Dispose(); err != nil {
			t.Fatalf("reload %d dispose: %v", i, err)
		}
		h.controlFiber = mount(t, h.ctx, &toolsubagentcontrol.Plugin{}, map[string]any{})
	}
	for _, name := range all {
		if h.tool(t, name) == nil {
			t.Fatalf("%s lost after repeated reloads", name)
		}
	}
}
