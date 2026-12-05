// End-to-end test (Go-only): `actionCards/act` over the real Gateway (HTTP
// and the /api/remote.mux WebSocket), with the canonical `agent` lookup
// resolved by the real `agents` registry.

package actioncards

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func TestE2EActOverTheGateway(t *testing.T) {
	var cards *ActionCards
	w := &world{t: t}
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: sessionprojection.Plugin{}},
		gatewaytest.Step{Plugin: &coreagent.Plugin{}},
		gatewaytest.Step{Plugin: remoteaccess.Plugin{}},
		gatewaytest.Step{Plugin: &Plugin{}},
		gatewaytest.Step{Plugin: kindPlugin{service: &cards, kind: defaultKind(w)}},
	)
	w.root, w.cards = h.Root, cards
	w.agents, _ = cordis.Get(h.Root, coreagent.Key)
	w.agent = w.newAgent("cards-root", "")
	cardID := w.offer(nil, nil, 1)

	status, body := h.Call(t, "actionCards/act", `{"agentId":"cards-root","cardId":"`+string(cardID)+`","verb":"start"}`)
	if status != 200 || !strings.Contains(body, `{"status":"settled","decision":{"cardId":"`+string(cardID)+`","action":"test_action","phase":"start"}}`) {
		t.Fatalf("%d %s", status, body)
	}
	status, body = h.Call(t, "actionCards/act", `{"agentId":"cards-root","cardId":"`+string(cardID)+`","verb":"dismiss","payload":{"choice":"later"}}`)
	if status != 200 || !strings.Contains(body, `"phase":"dismissed"`) {
		t.Fatalf("%d %s", status, body)
	}
	status, body = h.Call(t, "actionCards/act", `{"agentId":"cards-root","cardId":"missing","verb":"start"}`)
	if status != 200 || !strings.Contains(body, `{"status":"refused","reason":"unknown"}`) {
		t.Fatalf("%d %s", status, body)
	}
}
