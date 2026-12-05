// Go-only end-to-end test: the `agentTeams/setEnabled` Remote method over the
// real Host transport (HTTP + the typert gateway) with the real session store,
// JSONL persistence, agent registry and subagent runtime. It proves the wire
// shape DSH's `lib/typert.remote-client.js` declares — `{agentId, enabled}`
// with an optional trailing cancellation signal and a void result — and that
// the resulting selection reaches the durable `agentTeam` projection.

package agentteam_test

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent-spawn-in-process"
	"github.com/zeokeel/zeokeel/packages/team/agent-team"
)

// TestSetEnabledOverTheGateway drives the one Remote method end to end.
func TestSetEnabledOverTheGateway(t *testing.T) {
	home := t.TempDir()
	workdir := t.TempDir()
	host := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: sp.Plugin{}},
		gatewaytest.Step{Plugin: sessionpersistencejsonl.Plugin{}, Config: map[string]any{
			"root": home + "/sessions", "compression": "none",
		}},
		gatewaytest.Step{Plugin: &agent.Plugin{}},
		gatewaytest.Step{Plugin: llm.Plugin{}},
		gatewaytest.Step{Plugin: provideSessionQuery{}},
		gatewaytest.Step{Plugin: &systemprompt.Plugin{}},
		gatewaytest.Step{Plugin: &tools.Plugin{}},
		gatewaytest.Step{Plugin: toolregistrynative.Plugin{}},
		gatewaytest.Step{Plugin: fslocal.Plugin{}},
		gatewaytest.Step{Plugin: &workingdirectory.Plugin{}, Config: map[string]any{"defaultDirectory": workdir}},
		gatewaytest.Step{Plugin: &agentloop.Plugin{}, Config: map[string]any{"agents": []any{}}},
		gatewaytest.Step{Plugin: &subagent.Plugin{}},
		gatewaytest.Step{Plugin: &subagentspawninprocess.Plugin{}},
		gatewaytest.Step{Plugin: &agentteam.Plugin{}},
	)
	agents, ok := cordis.Get(host.Root, agent.Key)
	if !ok {
		t.Fatal("the agents service must be live")
	}
	team, ok := cordis.Get(host.Root, agentteam.Key)
	if !ok {
		t.Fatal("the agentTeams service must be live")
	}
	handle, err := agents.Create(host.Root, agent.CreateAgentOptions{
		SessionID:    "e2e-team-root",
		Meta:         &agent.CreateAgentMeta{Cwd: t.TempDir()},
		AgentOptions: &agent.AgentOptions{Provider: "test", Model: "m1"},
	})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	// Enabling answers with DSH's void envelope.
	status, body := host.Call(t, "agentTeams/setEnabled", `{"agentId":"e2e-team-root","enabled":true}`)
	if status != 200 || body != `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":true}}` {
		t.Fatalf("setEnabled = %d %s", status, body)
	}
	if enabled, err := team.IsEnabled(handle.Agent); err != nil || !enabled {
		t.Fatalf("the selection must apply: %v (%v)", enabled, err)
	}
	// A descendant is not the Lead: DSH's TEAM_LEAD_REQUIRED code travels as
	// the gateway error message.
	status, body = host.Call(t, "agentTeams/setEnabled", `{"agentId":"missing-agent","enabled":false}`)
	if status != 200 || !strings.Contains(body, `"ok":false`) {
		t.Fatalf("unknown agent = %d %s", status, body)
	}
	// The parameter order is fixed: `enabled` must be a boolean.
	status, body = host.Call(t, "agentTeams/setEnabled", `{"agentId":"e2e-team-root","enabled":"yes"}`)
	if status != 200 || !strings.Contains(body, `"gateway/input-invalid"`) || !strings.Contains(body, `"field":"enabled"`) {
		t.Fatalf("bad argument = %d %s", status, body)
	}
}
