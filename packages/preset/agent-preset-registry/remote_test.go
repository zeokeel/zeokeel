// Go-only end-to-end test: the `agentPresets/*` Remote methods through the
// real Gateway.

package agentpresetregistry

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func TestRemoteMethodsEndToEnd(t *testing.T) {
	host := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: loader.NewPlugin(loader.Options{})},
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: sessionprojection.Plugin{}},
		gatewaytest.Step{Plugin: &coreagent.Plugin{}},
		gatewaytest.Step{Plugin: &Plugin{}, Config: map[string]any{"default": "standard"}},
	)
	presets, _ := host.Root.Get(Key)
	one, two := 1.0, 2.0
	must(presets.Register(host.Root, PresetDefinition{ID: "standard", Order: &one, Plugins: []any{}}))
	must(presets.Register(host.Root, PresetDefinition{ID: "minimal", Order: &two, Name: strp("Minimal"),
		Plugins: []any{map[string]any{"id": "off", "name": "missing", "disabled": loader.JsExpr{Expr: "true"}}}}))

	status, body := host.Call(t, "agentPresets/list", `{}`)
	want := gatewaytest.Value(`{"presets":[{"id":"standard","order":1,"isDefault":true},{"id":"minimal","name":"Minimal","order":2,"isDefault":false}]}`)
	if status != 200 || body != want {
		t.Fatalf("%d %s", status, body)
	}
	status, body = host.Call(t, "agentPresets/read", `{"agentPreset":"minimal"}`)
	want = gatewaytest.Value(`{"agentPreset":"minimal","content":"- id: off\n  name: missing\n  disabled: !!js true\n","name":"Minimal"}`)
	if status != 200 || body != want {
		t.Fatalf("%d %s", status, body)
	}
	_, body = host.Call(t, "agentPresets/read", `{"agentPreset":"absent"}`)
	if !strings.Contains(body, `"agent-preset/not-found"`) || !strings.Contains(body, "Unknown agent preset: absent") {
		t.Fatal(body)
	}

	sessions, _ := host.Root.Get(session.Key)
	agents, _ := host.Root.Get(coreagent.Key)
	s := must(scope.CreateScope(host.Root, new(int), nil))
	must(presets.Mount(s.Ctx, ""))
	created := must(sessions.Create(host.Root, "remote-select", nil))
	must(agents.Register(host.Root, agenttest.WithSession(s.Ctx, created)))
	status, body = host.Call(t, "agentPresets/select", `{"agentId":"remote-select","agentPreset":"minimal"}`)
	if status != 200 || body != gatewaytest.Value(`"minimal"`) {
		t.Fatalf("%d %s", status, body)
	}
	must(created.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil))
	_, body = host.Call(t, "agentPresets/select", `{"agentId":"remote-select","agentPreset":"standard"}`)
	if !strings.Contains(body, `"agent-preset/locked"`) || !strings.Contains(body, `"sessionId":"remote-select"`) {
		t.Fatal(body)
	}
}
