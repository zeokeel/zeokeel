// End-to-end wire coverage: the `forgePanel` namespace over the real HTTP
// Remote transport (DSH's Host Remote face).

package clientuiforge

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
	forgesession "github.com/zeokeel/zeokeel/packages/experimental/forge-session"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

// agentsPlugin mounts the Agent registry the panel injects.
type agentsPlugin struct{}

func (agentsPlugin) Name() string { return "agents" }

func (agentsPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := agenttest.Mount(ctx)
	return err
}

func TestRemoteHostReadinessOverHTTP(t *testing.T) {
	root := t.TempDir()
	host := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: sessionprojection.Plugin{}},
		gatewaytest.Step{Plugin: agentsPlugin{}},
		gatewaytest.Step{Plugin: &systemprompt.Plugin{}},
		gatewaytest.Step{Plugin: fsPlugin{cwd: root}},
		gatewaytest.Step{Plugin: runtimePlugin{}},
		gatewaytest.Step{Plugin: sandboxPlugin{}},
		gatewaytest.Step{Plugin: &sandboxpolicy.Plugin{}, Config: map[string]any{"mode": "danger-full-access", "workspaceRoot": root}},
		gatewaytest.Step{Plugin: &workingdirectory.Plugin{}},
		gatewaytest.Step{Plugin: &forge.Plugin{}},
		gatewaytest.Step{Plugin: &forgesession.Plugin{}},
		gatewaytest.Step{Plugin: &Plugin{}},
	)
	status, body := host.Call(t, "forgePanel/hostReadiness", `{"forge":"github","host":"GitHub.com"}`)
	if status != 200 {
		t.Fatalf("status = %d, body = %s", status, body)
	}
	if !strings.Contains(body, `"state":"unavailable"`) || !strings.Contains(body, `"signIn":null`) {
		t.Fatalf("body = %s", body)
	}
	// A stream method refuses the unary carrier with typert's signature error.
	_, body = host.Call(t, "forgePanel/extensions", `{}`)
	if !strings.Contains(body, "stream Remote methods must be opened through the stream carrier") {
		t.Fatalf("body = %s", body)
	}
}
