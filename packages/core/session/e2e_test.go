// Go-only: the `session` typert lookup through the real gateway transport.

package session_test

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

type lookupArgs struct {
	Session *session.Session `remote:"session,lookup"`
}

type probePlugin struct{}

func (probePlugin) Name() string { return "session-lookup-probe" }
func (probePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := gateway.Register(ctx, gateway.Unary("sessionProbe", "seq", func(_ *gateway.Invocation, a lookupArgs) (int, error) {
		return int(a.Session.Seq()), nil
	}))
	return err
}

func TestSessionLookupResolvesSessionIdOverGateway(t *testing.T) {
	host := gatewaytest.Compose(t, gatewaytest.Step{Plugin: session.Plugin{}}, gatewaytest.Step{Plugin: probePlugin{}})
	store, ok := host.Root.Get(session.Key)
	if !ok {
		t.Fatal("sessions missing")
	}
	s, err := store.Create(host.Root, "s-e2e", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
		t.Fatal(err)
	}
	status, body := host.Call(t, "sessionProbe/seq", `{"sessionId":"s-e2e"}`)
	if status != 200 || body != gatewaytest.Value("1") {
		t.Fatalf("%d %s", status, body)
	}
	status, body = host.Call(t, "sessionProbe/seq", `{"sessionId":"missing"}`)
	if status == 200 && !strings.Contains(body, "lookup") {
		t.Fatalf("%d %s", status, body)
	}
}
