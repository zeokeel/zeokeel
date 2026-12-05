// Go-only end-to-end test: the subagent Remote face over the real Gateway
// (HTTP). It proves the three methods are reachable with DSH's wire argument
// shape (`{"request": {...}}` for `prompt`/`selectModelByUser`, a flat
// `{"childSessionId": ...}` for `interruptByUser`), that their `session`
// resources are declared, and that their failures keep the `subagent/*` codes.

package subagent_test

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
)

func TestRemoteFaceOverTheGateway(t *testing.T) {
	host := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: sp.Plugin{}},
		gatewaytest.Step{Plugin: sessionpersistencejsonl.Plugin{}, Config: map[string]any{
			"root": t.TempDir(), "compression": "none",
		}},
		gatewaytest.Step{Plugin: &agent.Plugin{}},
		gatewaytest.Step{Plugin: llm.Plugin{}},
		gatewaytest.Step{Plugin: &systemprompt.Plugin{}},
		gatewaytest.Step{Plugin: &tools.Plugin{}},
		gatewaytest.Step{Plugin: toolregistrynative.Plugin{}},
		gatewaytest.Step{Plugin: fslocal.Plugin{}},
		gatewaytest.Step{Plugin: &workingdirectory.Plugin{}, Config: map[string]any{"defaultDirectory": t.TempDir()}},
		gatewaytest.Step{Plugin: provideSessionQuery{}},
		gatewaytest.Step{Plugin: &agentloop.Plugin{}, Config: map[string]any{"agents": []any{}}},
		gatewaytest.Step{Plugin: &subagent.Plugin{}},
		gatewaytest.Step{Plugin: &subagentspawninprocess.Plugin{}},
	)
	if _, ok := cordis.Get(host.Root, subagent.Key); !ok {
		t.Fatal("the subagents service must be live")
	}
	// An unknown child is not resumable: the method reports its own code, which
	// also proves the ResourceReader ran (the payload reached the handler).
	_, body := host.Call(t, "subagents/prompt", `{"request":{"requestId":"rpc-1","childSessionId":"missing-child","delivery":"queue","content":[{"type":"text","text":"hi"}]}}`)
	if !strings.Contains(body, `"subagent/not-resumable"`) {
		t.Fatalf("prompt refusal = %s", body)
	}
	// An empty child id is a bad request (payload validation precedes delivery).
	_, body = host.Call(t, "subagents/prompt", `{"request":{"requestId":"rpc-2","childSessionId":"","delivery":"queue","content":[]}}`)
	if !strings.Contains(body, `"gateway/bad-request"`) {
		t.Fatalf("empty id refusal = %s", body)
	}
	// An invalid browser zone keeps its own code.
	_, body = host.Call(t, "subagents/prompt", `{"request":{"requestId":"rpc-3","childSessionId":"missing-child","delivery":"queue","content":[],"clientTimeZone":"Not/AZone"}}`)
	if !strings.Contains(body, `"subagent/invalid-time-zone"`) {
		t.Fatalf("zone refusal = %s", body)
	}
	// Interrupting an absent child is an accepted no-op.
	status, body := host.Call(t, "subagents/interruptByUser", `{"childSessionId":"missing-child"}`)
	if status != 200 || !strings.Contains(body, `{"accepted":true}`) {
		t.Fatalf("interrupt = %d %s", status, body)
	}
	// A model choice for an absent child is not resumable either.
	_, body = host.Call(t, "subagents/selectModelByUser", `{"request":{"childSessionId":"missing-child","provider":"test","model":"m1"}}`)
	if !strings.Contains(body, "subagent/") {
		t.Fatalf("selectModel refusal = %s", body)
	}
}
