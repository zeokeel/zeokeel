// Port of DSH packages/extensions/cordis-host-runner/tests/inspect-providers.spec.ts
// for the providers this build answers: the directory the row registers, the
// Config and Runtime queries, and the Tool listing. DSH's Service and Event
// providers are not ported (see inspect_providers.go and PARITY.md).

package cordishostrunner

import (
	"context"
	"encoding/json"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/frontend"
	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/buildinfo"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// probeArgs and probeValue are the minimal tool declaration the Tool provider
// lists below.
type probeArgs struct{}

// probeValue is the probe tool's canonical output value.
type probeValue struct {
	OK bool `json:"ok"`
}

// hostTools mounts the tools stack the Tool provider reads.
func hostTools(t *testing.T, root cordis.Context) {
	t.Helper()
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{sessionprojection.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{"personaPrefix": ""}},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
	} {
		fiber, err := root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
}

// providerIDs lists the Host provider directory in registration order.
func providerIDs(registry *CordisInspectRegistry) []string {
	ids := []string{}
	for _, provider := range registry.List() {
		if provider.Platform == InspectPlatformHost {
			ids = append(ids, provider.ID)
		}
	}
	return ids
}

// TestRowsProvidersRegisterAndWithdraw mirrors DSH "registers with the runner
// and withdraws on disposal" for the providers this build answers.
func TestRowsProvidersRegisterAndWithdraw(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	hostTools(t, root)
	fiber, err := root.Plugin(&Plugin{}, nil)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	registry, err := cordis.Require(root, InspectKey)
	if err != nil {
		t.Fatal(err)
	}
	if got := providerIDs(registry); len(got) != 3 || got[0] != "Config" || got[1] != "Runtime" || got[2] != "Tool" {
		t.Fatalf("Host directory = %v", got)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := providerIDs(registry); len(got) != 0 {
		t.Fatalf("after disposal = %v", got)
	}
}

// TestRuntimeAnswersTheVersionQuery mirrors DSH "answers the Runtime version
// query with the running DSH version".
func TestRuntimeAnswersTheVersionQuery(t *testing.T) {
	f := composeInspect(t, nil)
	value, err := f.registry.Query(InspectPlatformHost, "Runtime", "getVersion",
		nil, f.agent, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := buildinfo.FromFrontend(frontend.FS, buildinfo.FrontendDir).Version
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"version":"`+want+`"}` {
		t.Fatalf("value = %s", encoded)
	}
}

// TestToolListsTheAgentTools mirrors DSH "lists the tools an Agent can call
// directly from its root".
func TestToolListsTheAgentTools(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	hostTools(t, root)
	fiber, err := root.Plugin(&Plugin{}, nil)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	registry, err := cordis.Require(root, InspectKey)
	if err != nil {
		t.Fatal(err)
	}
	service, err := cordis.Require(root, tools.Key)
	if err != nil {
		t.Fatal(err)
	}
	definition, err := tools.DefineTool(tools.DefineToolOptions[probeArgs, probeValue]{
		Name:        "read",
		Description: "read",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Description: "path"}),
		},
		Output: tools.DefineToolOutput[probeArgs, probeValue]{
			Schema: tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Bool(false)},
			Render: func(probeArgs, probeValue) []llm.ContentBlock { return nil },
		},
		Execute: func(probeArgs, *tools.ToolExecution) (probeValue, error) { return probeValue{OK: true}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Register(root, definition); err != nil {
		t.Fatal(err)
	}
	stub := agenttest.New(root, "agent-a", "")
	who := stub
	value, err := registry.Query(InspectPlatformHost, "Tool", "listTools",
		nil, who, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Tools []struct {
			Name       string          `json:"name"`
			Parameters json.RawMessage `json:"parameters"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(encoded, &listed); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range listed.Tools {
		if entry.Name != "read" {
			continue
		}
		var parameters struct {
			Type       string `json:"type"`
			Properties map[string]struct {
				Type string `json:"type"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(entry.Parameters, &parameters); err != nil {
			t.Fatal(err)
		}
		found = parameters.Type == "object" && parameters.Properties["path"].Type == "string"
	}
	if !found {
		t.Fatalf("tools = %s", encoded)
	}
}

// TestProvidersRefuseAnUndeclaredMethod mirrors DSH "reports an undeclared
// provider method with an error code".
func TestProvidersRefuseAnUndeclaredMethod(t *testing.T) {
	f := composeInspect(t, nil)
	// The provider's own guard (DSH's spec calls the provider directly).
	providers := hostInspectProviders(f.root)
	for _, provider := range providers {
		_, err := provider.Query("undeclared", nil, HostInspectQueryContext{Signal: context.Background(), Agent: f.agent})
		if code := inspectCode(err); code != InspectMethodNotFound {
			t.Fatalf("%s: code = %q (%v)", provider.Manifest.ID, code, err)
		}
		if message := err.Error(); message != `unknown `+provider.Manifest.ID+` inspect method "undeclared"` {
			t.Fatalf("%s: message = %q", provider.Manifest.ID, message)
		}
	}
	// The registry refuses the undeclared method before the provider runs.
	for _, provider := range []string{"Config", "Runtime", "Tool"} {
		_, err := f.registry.Query(InspectPlatformHost, provider, "undeclared",
			nil, f.agent, context.Background())
		if code := inspectCode(err); code != InspectMethodNotFound {
			t.Fatalf("%s: code = %q (%v)", provider, code, err)
		}
		if message := err.Error(); message != `Cordis inspect provider "`+provider+`" has no method "undeclared"` {
			t.Fatalf("%s: message = %q", provider, message)
		}
	}
	// The D5 providers stay absent: the directory serves no Service or Event
	// catalog, so a model asking for one is told the provider does not exist.
	for _, provider := range []string{"Service", "Event"} {
		_, err := f.registry.Query(InspectPlatformHost, provider, "undeclared",
			nil, f.agent, context.Background())
		if code := inspectCode(err); code != InspectProviderNotFound {
			t.Fatalf("%s: code = %q (%v)", provider, code, err)
		}
	}
}
