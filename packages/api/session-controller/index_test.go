// End-to-end tests over the real Host transport (internal/gatewaytest): the
// `session` namespace's unary and stream methods answer with the exact wire
// bytes the DSH reference trajectory records
// (testdata/dsh/boot-empty-home.ndjson, records 13/39/41).

package sessioncontroller

import (
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/internal/workspacetest"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/file-upload"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/core/session"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// seamPlugin provides one service the controller injects.
type seamPlugin struct {
	name    string
	provide func(ctx cordis.Context) error
}

func (p seamPlugin) Name() string { return p.name }

func (p seamPlugin) Activate(ctx cordis.Context, _ cordis.Value) error { return p.provide(ctx) }

// composeSessionHost mounts the controller with its real Host dependencies
// and the two seam services the tests do not need real.
func composeSessionHost(t *testing.T) *gatewaytest.Host {
	t.Helper()
	attachments := &testAttachmentStore{limits: testImageLimits}
	return gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: sp.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &agent.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: llm.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &commands.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: fslocal.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: remoteaccess.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &agentdefaultmodel.Plugin{}, Config: map[string]any{
			"provider": defaultSelection.Provider, "model": defaultSelection.Model,
		}},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-attachments", provide: func(ctx cordis.Context) error {
			_, err := ctx.Provide(attachment.Key, attachment.AttachmentStore(attachments))
			return err
		}}, Config: nil},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-session-query", provide: func(ctx cordis.Context) error {
			engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, stubSearchBackend{})
			if err != nil {
				return err
			}
			return engine.Provide()
		}}, Config: nil},
		gatewaytest.Step{Plugin: fileupload.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: workspacetest.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &Plugin{}, Config: nil},
	)
}

// TestE2ESessionListEmptyHome asserts the empty-home list answer byte for byte
// against the DSH trajectory.
func TestE2ESessionListEmptyHome(t *testing.T) {
	h := composeSessionHost(t)
	status, body := h.Call(t, "session/list", `{"_request":{}}`)
	if status != 200 {
		t.Fatalf("status = %d body = %s", status, body)
	}
	if want := gatewaytest.Value(`{"items":[]}`); body != want {
		t.Fatalf("body = %s, want %s", body, want)
	}
}

// TestE2ESessionModelCatalogEmptyHome asserts the empty-home catalog answer
// byte for byte against the DSH trajectory (record 13).
func TestE2ESessionModelCatalogEmptyHome(t *testing.T) {
	h := composeSessionHost(t)
	status, body := h.Call(t, "session/modelCatalog", `{}`)
	if status != 200 {
		t.Fatalf("status = %d body = %s", status, body)
	}
	want := gatewaytest.Value(`{"default":{"provider":"deepseek-official","model":"deepseek-flash"},"routableProviders":[],"groups":[],"failures":[]}`)
	if body != want {
		t.Fatalf("body = %s, want %s", body, want)
	}
}

// TestE2ESessionControlEmptyBaseline asserts the empty-home control opening
// frame byte for byte against the DSH trajectory (record 41).
func TestE2ESessionControlEmptyBaseline(t *testing.T) {
	h := composeSessionHost(t)
	mux := h.Dial(t)
	mux.Open("control", "session/control", `{}`)
	if got, want := mux.Read(), `{"type":"item","streamId":"control","value":{"type":"baseline","value":{"projections":{}}}}`; got != want {
		t.Fatalf("frame = %s, want %s", got, want)
	}
}

// TestE2ESessionListLiveRow asserts one attached Session's row shape,
// including the projection hints block.
func TestE2ESessionListLiveRow(t *testing.T) {
	h := composeSessionHost(t)
	store, ok := cordis.Get(h.Root, session.Key)
	if !ok {
		t.Fatal("the sessions service is not available")
	}
	created, err := store.Create(h.Root, "live-row", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{CreatedAt: ptrInt64(100), Cwd: "/workspace"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := created.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	status, body := h.Call(t, "session/list", `{"_request":{}}`)
	if status != 200 {
		t.Fatalf("status = %d body = %s", status, body)
	}
	want := gatewaytest.Value(`{"items":[{"sessionId":"live-row","updatedAt":100,"agentAvailable":false,"formatStatus":"current","running":false,"blank":false,"cwd":"/workspace","projections":{"kind":"sequenced","asOfSeq":0,"values":{"sessionListMetadata":{"blank":false,"lastPromptAt":null},"conversationContinuation":null}}}]}`)
	if body != want {
		t.Fatalf("body = %s, want %s", body, want)
	}
}

// TestE2ESessionControlProjectionFrame asserts one live replacement frame and
// its ordering.
func TestE2ESessionControlProjectionFrame(t *testing.T) {
	h := composeSessionHost(t)
	store, ok := cordis.Get(h.Root, session.Key)
	if !ok {
		t.Fatal("the sessions service is not available")
	}
	created, err := store.Create(h.Root, "streamed", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{CreatedAt: ptrInt64(1), Cwd: "/workspace"},
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := h.Dial(t)
	mux.Open("control", "session/control", `{}`)
	if got := mux.Read(); got != `{"type":"item","streamId":"control","value":{"type":"baseline","value":{"projections":{"streamed":{"asOfSeq":-1,"values":{"sessionListMetadata":{"blank":true,"lastPromptAt":null},"conversationContinuation":null,"imageLimits":{"maxImageBytes":4194304,"maxImagesPerMessage":10,"maxMessageImageBytes":16777216,"maxImagePixels":16777216,"maxImageDimension":4096,"mediaTypes":["image/png"]}}}}}}}` {
		t.Fatalf("baseline = %s", got)
	}
	if _, err := created.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if got := mux.Read(); got != `{"type":"item","streamId":"control","value":{"type":"projection","sessionId":"streamed","seq":0,"changes":[{"key":"sessionListMetadata","val":{"blank":false,"lastPromptAt":null}}]}}` {
		t.Fatalf("projection = %s", got)
	}
}

// TestE2ESessionModelCatalogRequiresNoSessionParams asserts the unary takes no
// business parameters: an args object with an unknown key is still accepted
// because the descriptor declares none.
func TestE2ESessionDesktopMethodsAreRegistered(t *testing.T) {
	h := composeSessionHost(t)
	// The capability probe answers a plain boolean (`{"type":"boolean"}`).
	status, body := h.Call(t, "session/canOpenWorkspacePath", `{}`)
	if status != 200 {
		t.Fatalf("session/canOpenWorkspacePath = %d %s", status, body)
	}
	if !strings.Contains(body, `"value":true`) && !strings.Contains(body, `"value":false`) {
		t.Fatalf("session/canOpenWorkspacePath must answer a boolean: %s", body)
	}
	// A registered method reaches its handler; only a method this build does
	// not implement stays unclaimed and answers `definition-unavailable`.
	// The handlers themselves are covered by desktop_test.go (the native
	// handoffs need a desktop, so here the Host path verification decides).
	for _, endpoint := range []string{"session/openWorkspacePath", "session/workspacePathApplications"} {
		_, body := h.Call(t, endpoint, `{"request":{"path":"/tmp/zeokeel-wire-audit"}}`)
		if strings.Contains(body, "gateway/definition-unavailable") {
			t.Fatalf("%s is not registered: %s", endpoint, body)
		}
	}
}

var _ = errors.New
