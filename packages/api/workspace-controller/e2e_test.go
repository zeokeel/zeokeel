// End-to-end test (Go-only): the real Host transport plus storage, the JSON
// domain backend, JSONL session persistence, the session store,
// remote-access, the workspace registry and this controller, driven over
// real HTTP and the /api/remote.mux WebSocket. The empty-home responses are
// those of testdata/dsh/boot-empty-home.ndjson (seq 31 and 49).

package workspacecontroller

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

func compose(t *testing.T, config cordis.Value) *gatewaytest.Host {
	t.Helper()
	home := t.TempDir()
	return gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: remoteaccess.Plugin{}},
		gatewaytest.Step{Plugin: storage.Plugin{}},
		gatewaytest.Step{Plugin: storagejson.Plugin{}, Config: map[string]any{"root": filepath.Join(home, "storage")}},
		gatewaytest.Step{Plugin: storagedomain.Plugin{}, Config: map[string]any{"backend": storagejson.BackendName}},
		gatewaytest.Step{Plugin: sessionpersistencejsonl.Plugin{}, Config: map[string]any{"root": filepath.Join(home, "sessions")}},
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: workspace.Plugin{}},
		gatewaytest.Step{Plugin: &Plugin{Internals: DocumentsDirectoryInternals{Platform: "linux"}}, Config: config},
	)
}

const emptyBaseline = `{"type":"item","streamId":"s1","value":{"type":"baseline","value":{"items":[],"archivedSessionIds":[],"pinnedSessionIds":[]}}}`

func TestEmptyHomeMatchesTheDSHTrace(t *testing.T) {
	// No xdg-user-dir on PATH, as on the recorded host.
	t.Setenv("PATH", t.TempDir())
	h := compose(t, nil)
	mux := h.Dial(t)
	mux.Open("s1", "workspace/follow", `{}`)
	if got := mux.Read(); got != emptyBaseline {
		t.Fatalf("follow baseline: %s", got)
	}
	status, body := h.Call(t, "workspace/initializeDefault", `{}`)
	want := `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":false,"error":{"code":"gateway/internal","message":"spawn xdg-user-dir ENOENT","details":{}}}}`
	if status != 200 || body != want {
		t.Fatalf("initializeDefault: %d %s", status, body)
	}
	status, body = h.Call(t, "workspace/create", `{"request":{"path":"relative"}}`)
	want = `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":false,"error":{"code":"workspace/invalid-path","message":"cannot create a Workspace at \"relative\": Workspace path is not fully qualified: 'relative'","details":{"path":"relative"}}}}`
	if body != want {
		t.Fatalf("create: %d %s", status, body)
	}
	_, body = h.Call(t, "workspace/delete", `{"request":{"workspaceId":"nope"}}`)
	if !strings.Contains(body, `"code":"workspace/not-found","message":"Workspace \"nope\" not found","details":{"workspaceId":"nope"}`) {
		t.Fatalf("delete: %s", body)
	}
	_, body = h.Call(t, "workspace/pinSession", `{"request":{"sessionId":"ghost"}}`)
	if !strings.Contains(body, `"code":"session/not-found"`) {
		t.Fatalf("pin: %s", body)
	}
	// No directory picker backend is composed: the namespace stays unregistered.
	_, body = h.Call(t, "directoryPicker/pick", `{}`)
	if strings.Contains(body, `"ok":true`) {
		t.Fatalf("pick: %s", body)
	}
}

var uuidPattern = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}`)
var instantPattern = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z`)

func normalize(text string) string {
	return instantPattern.ReplaceAllString(uuidPattern.ReplaceAllString(text, "<id>"), "<at>")
}

func TestInitializeDefaultAndFollowIncrements(t *testing.T) {
	documents := t.TempDir()
	h := compose(t, map[string]any{"documentsDirectory": documents})
	mux := h.Dial(t)
	mux.Open("s1", "workspace/follow", `{}`)
	if got := mux.Read(); got != emptyBaseline {
		t.Fatalf("baseline: %s", got)
	}
	_, body := h.Call(t, "workspace/initializeDefault", `{}`)
	path := filepath.Join(documents, "deepseek-harness", "default-workspace")
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	view := `{"workspaceId":"<id>","path":` + quote(real) + `,"title":"default-workspace","sessionIds":[],"createdAt":"<at>","updatedAt":"<at>"}`
	if got := normalize(body); got != gatewaytest.Value(`{"workspace":`+view+`}`) {
		t.Fatalf("initializeDefault: %s", body)
	}
	for _, want := range []string{
		`{"type":"item","streamId":"s1","value":{"type":"upsert","workspace":` + view + `}}`,
		`{"type":"item","streamId":"s1","value":{"type":"order","workspaceIds":["<id>"]}}`,
	} {
		if got := normalize(mux.Read()); got != want {
			t.Fatalf("frame: %s\nwant %s", got, want)
		}
	}
	// Reuse.
	_, again := h.Call(t, "workspace/initializeDefault", `{}`)
	if again != body {
		t.Fatalf("reuse: %s", again)
	}
	var value struct {
		Result struct {
			Value WorkspaceValue `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &value); err != nil {
		t.Fatal(err)
	}
	id := string(value.Result.Value.Workspace.WorkspaceID)
	_, body = h.Call(t, "workspace/rename", `{"request":{"workspaceId":"`+id+`","title":"  Mine "}}`)
	if !strings.Contains(body, `"title":"Mine"`) {
		t.Fatalf("rename: %s", body)
	}
	if got := mux.Read(); !strings.Contains(got, `"type":"upsert"`) || !strings.Contains(got, `"title":"Mine"`) {
		t.Fatalf("rename frame: %s", got)
	}
	_, body = h.Call(t, "workspace/rename", `{"request":{"workspaceId":"`+id+`","title":"  "}}`)
	if !strings.Contains(body, `"code":"gateway/bad-request","message":"Workspace rename requires a non-blank title"`) {
		t.Fatalf("blank rename: %s", body)
	}
	other := t.TempDir()
	_, body = h.Call(t, "workspace/create", `{"request":{"path":`+quote(other)+`}}`)
	if !strings.Contains(body, `"created":true`) {
		t.Fatalf("create: %s", body)
	}
	_, body = h.Call(t, "workspace/create", `{"request":{"path":`+quote(other)+`}}`)
	if !strings.Contains(body, `"created":false`) {
		t.Fatalf("create again: %s", body)
	}
	_, body = h.Call(t, "workspace/delete", `{"request":{"workspaceId":"`+id+`"}}`)
	if body != gatewaytest.Value(`{"deleted":true}`) {
		t.Fatalf("delete: %s", body)
	}
	if _, err := os.Stat(real); err != nil {
		t.Fatal("directory removed")
	}
	// upsert(other), order, order(after delete), remove.
	var frames []string
	for range 4 {
		frames = append(frames, normalize(mux.Read()))
	}
	joined := strings.Join(frames, "\n")
	if !strings.Contains(joined, `"type":"remove","workspaceId":"<id>"`) {
		t.Fatalf("frames:\n%s", joined)
	}
	// The deleted default is never recreated.
	_, body = h.Call(t, "workspace/initializeDefault", `{}`)
	if body != `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":true}}` {
		t.Fatalf("after delete: %s", body)
	}
}

func quote(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}
