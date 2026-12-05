// End-to-end test (Go-only): the canonical `agent` lookup resolved by the
// real registry over the real Gateway (HTTP), for a Remote method that
// declares an `agent` parameter on the wire as `agentId`.

package agent_test

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

type whoArgs struct {
	Agent agent.Agent `remote:"agent,lookup"`
}

type whoResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type probePlugin struct{}

func (probePlugin) Name() string { return "agent-probe" }
func (probePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := gateway.Register(ctx, gateway.Unary("agentProbe", "who", func(_ *gateway.Invocation, a whoArgs) (whoResult, error) {
		return whoResult{ID: string(a.Agent.ID()), Status: string(a.Agent.Status())}, nil
	}))
	return err
}

func TestE2EAgentLookupOverTheGateway(t *testing.T) {
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: sessionprojection.Plugin{}},
		gatewaytest.Step{Plugin: &agent.Plugin{}},
		gatewaytest.Step{Plugin: probePlugin{}},
	)
	registry, _ := cordis.Get(h.Root, agent.Key)
	live := agenttest.New(h.Root, "e2e-agent", "")
	live.SetStatus(agent.StatusRunning)
	dispose, err := registry.Register(h.Root, live)
	if err != nil {
		t.Fatal(err)
	}
	status, body := h.Call(t, "agentProbe/who", `{"agentId":"e2e-agent"}`)
	if status != 200 || body != gatewaytest.Value(`{"id":"e2e-agent","status":"running"}`) {
		t.Fatalf("%d %s", status, body)
	}
	status, body = h.Call(t, "agentProbe/who", `{"agentId":"missing"}`)
	if !strings.Contains(body, `"gateway/lookup-not-found"`) {
		t.Fatalf("%d %s", status, body)
	}
	dispose()
	_, body = h.Call(t, "agentProbe/who", `{"agentId":"e2e-agent"}`)
	if !strings.Contains(body, `"gateway/lookup-not-found"`) {
		t.Fatalf("after dispose: %s", body)
	}
}
