// Go-only tests for the shared MCP resource tools: scoped registration,
// prompt catalog, the three tools, and the binary payload projection.

package mcpresources

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// harness mounts the services the resource runtime needs.
type harness struct {
	t      *testing.T
	root   cordis.Context
	tools  *tools.ToolsService
	prompt *systemprompt.SystemPrompt
	svc    *McpResourceRuntime
	fiber  *cordis.Fiber
}

func boot(t *testing.T) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sessionprojection.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mount(t, root, &tools.Plugin{}, nil)
	mount(t, root, toolregistrynative.Plugin{}, nil)
	fiber := mount(t, root, Plugin{}, nil)
	service, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("mcpResources is not provided")
	}
	out := &harness{t: t, root: root, fiber: fiber, svc: service}
	out.tools, _ = cordis.Get(root, tools.Key)
	out.prompt, _ = cordis.Get(root, systemprompt.Key)
	return out
}

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s did not activate: %v (%v)", plugin.Name(), fiber.Error(), fiber.State())
	}
	return fiber
}

// fakeProvider answers the three operations from a fixed table.
func fakeProvider(calls *[]McpResourceRequest) McpResourceProvider {
	return McpResourceProvider{Request: func(request McpResourceRequest, _ *tools.ToolExecution) (json.RawMessage, error) {
		*calls = append(*calls, request)
		switch request.Method {
		case MethodList:
			return json.RawMessage(`{"resources":[{"uri":"fake://hello","name":"hello"}]}`), nil
		case MethodTemplatesList:
			return json.RawMessage(`{"resourceTemplates":[]}`), nil
		case MethodRead:
			return json.RawMessage(`{"contents":[{"uri":"` + request.URI + `","blob":"QUJD"}]}`), nil
		}
		return json.RawMessage(`{}`), nil
	}}
}

// names lists the registered tool names.
func (h *harness) names() []string {
	definitions, err := h.tools.GetAll(nil)
	if err != nil {
		h.t.Fatalf("GetAll: %v", err)
	}
	out := make([]string, 0, len(definitions))
	for _, definition := range definitions {
		out = append(out, definition.Name)
	}
	return out
}

// call runs one tool through the registry.
func (h *harness) call(name string, arguments map[string]any) (string, bool) {
	h.t.Helper()
	encoded, err := json.Marshal(arguments)
	if err != nil {
		h.t.Fatal(err)
	}
	result, err := h.tools.Execute(tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{llm.ToolCallBlock("c1", name, string(encoded))},
		Signal: context.Background(),
	})
	if err != nil {
		h.t.Fatalf("execute: %v", err)
	}
	if len(result.Results) != 1 {
		h.t.Fatalf("results = %d", len(result.Results))
	}
	outcome := result.Results[0].Result
	text := strings.Builder{}
	for _, block := range outcome.Content {
		if block.Type == llm.BlockText {
			text.WriteString(block.Text)
		}
	}
	return text.String(), outcome.IsError
}

// TestRegisterUnregister asserts the tools exist only while a provider does.
func TestRegisterUnregister(t *testing.T) {
	h := boot(t)
	if got := h.names(); len(got) != 0 {
		t.Fatalf("tools without providers: %v", got)
	}
	var calls []McpResourceRequest
	dispose, err := h.svc.Register("alpha", fakeProvider(&calls))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"list_mcp_resources", "list_mcp_resource_templates", "read_mcp_resource"}
	names := h.names()
	for _, name := range want {
		found := false
		for _, candidate := range names {
			if candidate == name {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing %q in %v", name, names)
		}
	}
	text, failed := h.call("list_mcp_resources", map[string]any{"server": "alpha"})
	if failed || !strings.Contains(text, "fake://hello") || !strings.Contains(text, "MCP server: alpha") {
		t.Fatalf("list = %q failed=%v", text, failed)
	}
	text, failed = h.call("read_mcp_resource", map[string]any{"server": "alpha", "uri": "fake://hello"})
	if failed || !strings.Contains(text, "binary resource: 4 base64 characters") || strings.Contains(text, "QUJD") {
		t.Fatalf("read = %q failed=%v", text, failed)
	}
	if len(calls) != 2 || calls[1].Method != MethodRead || calls[1].URI != "fake://hello" {
		t.Fatalf("calls = %+v", calls)
	}
	dispose()
	if got := h.names(); len(got) != 0 {
		t.Fatalf("tools survived disposal: %v", got)
	}
}

// TestDuplicateServer asserts the duplicate-registration diagnostic.
func TestDuplicateServer(t *testing.T) {
	h := boot(t)
	var calls []McpResourceRequest
	if _, err := h.svc.Register("dup", fakeProvider(&calls)); err != nil {
		t.Fatal(err)
	}
	_, err := h.svc.Register("dup", fakeProvider(&calls))
	if err == nil || !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("duplicate = %v", err)
	}
}

// TestUnknownServerIsArgsError asserts an unavailable server fails the call as
// an argument error before any provider is touched.
func TestUnknownServerIsArgsError(t *testing.T) {
	h := boot(t)
	var calls []McpResourceRequest
	if _, err := h.svc.Register("alpha", fakeProvider(&calls)); err != nil {
		t.Fatal(err)
	}
	text, failed := h.call("list_mcp_resources", map[string]any{"server": "beta"})
	if !failed || !strings.Contains(text, "unavailable in this agent's scope") {
		t.Fatalf("unknown server = %q failed=%v", text, failed)
	}
	if len(calls) != 0 {
		t.Fatalf("provider ran: %+v", calls)
	}
}

// TestPromptSection asserts the catalog section lists the registered servers.
func TestPromptSection(t *testing.T) {
	h := boot(t)
	var calls []McpResourceRequest
	if _, err := h.svc.Register("alpha", fakeProvider(&calls)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Register("beta", fakeProvider(&calls)); err != nil {
		t.Fatal(err)
	}
	assembly, err := h.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{})
	if err != nil {
		t.Fatal(err)
	}
	text := ""
	for _, section := range assembly.Sections {
		if section.Name == "mcp-resource-servers" {
			text = section.Text
		}
	}
	if !strings.Contains(text, "## MCP resource servers") || !strings.Contains(text, `["alpha","beta"]`) {
		t.Fatalf("section = %q", text)
	}
}
