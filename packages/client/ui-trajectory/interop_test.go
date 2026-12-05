// Interop verification (Go-only, no DSH counterpart): the typed bindings
// reach the real Session store, and the `toolResults/watch` stream answers
// over the real transport.

package uitrajectory

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

func TestWatchOverRealSessionServices(t *testing.T) {
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &Plugin{}, Config: nil},
	)
	mux := h.Dial(t)
	mux.Open("watch", "toolResults/watch", `{"request":{"sessionId":"missing","seq":0}}`)
	if got, want := mux.Read(), `{"type":"item","streamId":"watch","value":{"available":false}}`; got != want {
		t.Fatalf("frame = %s, want %s", got, want)
	}
}
