// Interop verification (Go-only, no DSH counterpart): the typed bindings
// reach the real Session services, and the `sessionStatus/follow` stream's
// opening frame is the one the DSH reference trajectory records for an empty
// home (testdata/dsh/boot-empty-home.ndjson, record 30).

package uisessionstatus

import (
	"path/filepath"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
)

func TestFollowOverRealSessionServices(t *testing.T) {
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: remoteaccess.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: sessionpersistencejsonl.Plugin{}, Config: map[string]any{
			"root": filepath.Join(t.TempDir(), "sessions"),
		}},
		gatewaytest.Step{Plugin: Plugin{}, Config: nil},
	)
	mux := h.Dial(t)
	mux.Open("status", "sessionStatus/follow", `{}`)
	if got, want := mux.Read(), `{"type":"item","streamId":"status","value":{"type":"baseline","items":[]}}`; got != want {
		t.Fatalf("baseline frame = %s, want %s", got, want)
	}

	sessions, ok := cordis.Get(h.Root, session.Key)
	if !ok {
		t.Fatal("the sessions service is not available")
	}
	created, err := sessions.Create(h.Root, "real-session", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Cwd: "/workspace"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := created.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := created.Append("turn/end", map[string]any{
		"turn": 1, "reason": map[string]any{"kind": "completed"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	want := `{"type":"item","streamId":"status","value":{"type":"changed","state":{"sessionId":"real-session","completedTurn":1,"failed":false,"readTurn":0,"manualUnread":false}}}`
	if got := mux.Read(); got != want {
		t.Fatalf("changed frame = %s, want %s", got, want)
	}
}
