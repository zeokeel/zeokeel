// The static-descriptor contract of DSH packages/api/gateway + this package,
// recorded in docs/INTEROP.md §7.1: a `session-controller` stuck in pending
// (its injected `workspaceRegistry` never arrives, e.g. a workspace root that
// refuses to open) is still a *known endpoint* — DSH's descriptors enter
// `ctx.typert.local` with the module graph, not on activation — so the Gateway
// fails while resolving the receiver and answers `gateway/service-unavailable`.
//
// The asserted envelope is the exact one the recorded DSH host returned for the
// same request (tools/e2e/interop.sh, KNOWN DEVIATION before this port).

package sessioncontroller

import (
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
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// serviceUnavailableList is DSH's answer to `session/list` while the controller
// is pending, byte for byte (interop request envelope included).
const serviceUnavailableList = `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":false,"error":{"code":"gateway/service-unavailable","message":"typert gateway: session/list: active Service \"sessionController\" is unavailable","details":{"endpoint":"session/list"}}}}`

// composePendingSessionHost composes the standard fixture *without* the
// workspace registry and mounts the controller through its Loader row — the
// shape DSH has: the row mounts (so its descriptors are in `typert.local`), but
// the injected `workspaceRegistry` never arrives, so the fiber stays Pending.
func composePendingSessionHost(t *testing.T) (*gatewaytest.Host, *cordis.Fiber) {
	t.Helper()
	attachments := &testAttachmentStore{limits: testImageLimits}
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: sp.Plugin{}},
		gatewaytest.Step{Plugin: &agent.Plugin{}},
		gatewaytest.Step{Plugin: llm.Plugin{}},
		gatewaytest.Step{Plugin: &commands.Plugin{}},
		gatewaytest.Step{Plugin: fslocal.Plugin{}},
		gatewaytest.Step{Plugin: remoteaccess.Plugin{}},
		gatewaytest.Step{Plugin: &agentdefaultmodel.Plugin{}, Config: map[string]any{
			"provider": defaultSelection.Provider, "model": defaultSelection.Model,
		}},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-attachments", provide: func(ctx cordis.Context) error {
			_, err := ctx.Provide(attachment.Key, attachment.AttachmentStore(attachments))
			return err
		}}},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-session-query", provide: func(ctx cordis.Context) error {
			engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, stubSearchBackend{})
			if err != nil {
				return err
			}
			return engine.Provide()
		}}},
		gatewaytest.Step{Plugin: fileupload.Plugin{}},
		// No workspacetest.Plugin: the controller's `workspaceRegistry` inject
		// never arrives, so its row's fiber waits.
		gatewaytest.Step{Plugin: seamPlugin{name: "test-loader", provide: func(ctx cordis.Context) error {
			l, _, err := loader.Start(ctx, loader.Options{})
			if err != nil {
				return err
			}
			return l.Mount([]loader.EntryOptions{{"name": PackageName}})
		}}},
	)
	return h, pendingFiber(t, h)
}

// pendingFiber returns the Pending session-controller fiber of a composed root.
func pendingFiber(t *testing.T, h *gatewaytest.Host) *cordis.Fiber {
	t.Helper()
	for _, fiber := range h.Root.Registry().Fibers() {
		if fiber.State() != cordis.Pending {
			continue
		}
		if name := fiber.Name(); name == (&Plugin{}).Name() {
			return fiber
		}
	}
	t.Fatal("no pending session-controller fiber")
	return nil
}

// TestE2ESessionListAnswersServiceUnavailableWhilePending is the core evidence
// of the static descriptor table: the endpoint is known while the controller is
// pending, so the answer is DSH's `gateway/service-unavailable` envelope — not
// the transport's `not found` — with the same code, message and HTTP status.
func TestE2ESessionListAnswersServiceUnavailableWhilePending(t *testing.T) {
	h, fiber := composePendingSessionHost(t)
	if state := fiber.State(); state != cordis.Pending {
		t.Fatalf("session-controller is %v, want Pending", state)
	}
	status, body := h.Call(t, "session/list", `{"_request":{}}`)
	if status != 200 {
		t.Fatalf("status = %d, want 200 (a known endpoint answers a Remote failure)", status)
	}
	if body != serviceUnavailableList {
		t.Fatalf("session/list while pending:\n got %s\nwant %s", body, serviceUnavailableList)
	}
}

// TestE2ESessionListIsUnchangedWhenActive pins the other half: the same
// endpoint, in a root where the controller does activate, answers the business
// result — the static declaration does not shadow the live handler.
func TestE2ESessionListIsUnchangedWhenActive(t *testing.T) {
	attachments := &testAttachmentStore{limits: testImageLimits}
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: sp.Plugin{}},
		gatewaytest.Step{Plugin: &agent.Plugin{}},
		gatewaytest.Step{Plugin: llm.Plugin{}},
		gatewaytest.Step{Plugin: &commands.Plugin{}},
		gatewaytest.Step{Plugin: fslocal.Plugin{}},
		gatewaytest.Step{Plugin: remoteaccess.Plugin{}},
		gatewaytest.Step{Plugin: &agentdefaultmodel.Plugin{}, Config: map[string]any{
			"provider": defaultSelection.Provider, "model": defaultSelection.Model,
		}},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-attachments", provide: func(ctx cordis.Context) error {
			_, err := ctx.Provide(attachment.Key, attachment.AttachmentStore(attachments))
			return err
		}}},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-session-query", provide: func(ctx cordis.Context) error {
			engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, stubSearchBackend{})
			if err != nil {
				return err
			}
			return engine.Provide()
		}}},
		gatewaytest.Step{Plugin: fileupload.Plugin{}},
		gatewaytest.Step{Plugin: workspacetest.Plugin{}},
		gatewaytest.Step{Plugin: &Plugin{}},
	)
	status, body := h.Call(t, "session/list", `{"_request":{}}`)
	if status != 200 {
		t.Fatalf("status = %d body = %s", status, body)
	}
	if want := gatewaytest.Value(`{"items":[]}`); body != want {
		t.Fatalf("session/list = %s, want %s", body, want)
	}
}
