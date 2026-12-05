// End-to-end test (Go-only): `commands/list` and `commands/execute` over the
// real Gateway, with the canonical `agent` lookup resolved by the real
// `agents` registry over stub Agents.

package commands

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func TestE2ECommandsOverTheGateway(t *testing.T) {
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: sessionprojection.Plugin{}},
		gatewaytest.Step{Plugin: &coreagent.Plugin{}},
		gatewaytest.Step{Plugin: remoteaccess.Plugin{}},
		gatewaytest.Step{Plugin: &Plugin{}},
	)
	runtime, _ := cordis.Get(h.Root, Key)
	agents, _ := cordis.Get(h.Root, coreagent.Key)
	store, _ := cordis.Get(h.Root, session.Key)
	s, err := store.Create(h.Root, "cmd-agent", nil)
	if err != nil {
		t.Fatal(err)
	}
	agent := agenttest.WithSession(h.Root, s)
	if _, err := agents.Register(h.Root, agent); err != nil {
		t.Fatal(err)
	}
	echo := CommandDefinition{DefinitionID: "example/echo", Name: "echo", Description: "Echo input", Input: &CommandInputDescriptor{Hint: "<text>"},
		Handler: func(inv CommandInvocation) (CommandResult, error) { return Success("echo:" + inv.RawInput), nil }}
	if _, err := runtime.Register(h.Root, echo); err != nil {
		t.Fatal(err)
	}

	status, body := h.Call(t, "commands/list", `{"agentId":"cmd-agent"}`)
	if status != 200 || body != gatewaytest.Value(`[{"definitionId":"example/echo","name":"echo","description":"Echo input","input":{"hint":"<text>"}}]`) {
		t.Fatalf("%d %s", status, body)
	}
	status, body = h.Call(t, "commands/execute", `{"agentId":"cmd-agent","line":"/echo hi","submittedAttachments":[]}`)
	if status != 200 || !strings.Contains(body, `"result":{"kind":"success","text":"echo: hi"}`) || !strings.Contains(body, `"commandId":"cmd-`) {
		t.Fatalf("%d %s", status, body)
	}
	// An admission miss is `undefined`: the envelope carries no value.
	status, body = h.Call(t, "commands/execute", `{"agentId":"cmd-agent","line":"/missing","submittedAttachments":[]}`)
	if status != 200 || strings.Contains(body, `"value"`) {
		t.Fatalf("%d %s", status, body)
	}
	status, body = h.Call(t, "commands/execute", `{"agentId":"cmd-agent","line":"/echo","submittedAttachments":[{"type":"image","mediaType":"image/png","data":"AAAA"}]}`)
	if status != 200 || !strings.Contains(body, `{"kind":"error","text":"/echo does not accept attachments"}`) {
		t.Fatalf("%d %s", status, body)
	}
	status, body = h.Call(t, "commands/execute", `{"agentId":"cmd-agent","line":"/echo","submittedAttachments":[{"type":"video"}]}`)
	if !strings.Contains(body, `gateway/input-invalid`) {
		t.Fatalf("%d %s", status, body)
	}
}
