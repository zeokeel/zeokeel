// End-to-end test (Go-only, no DSH counterpart): `pluginInventory/list` over
// the real gateway — webserver, credentials-local, client-connection,
// authentication-token, the typert registry, api-gateway, a Loader with two
// rows, and this plugin — driven over real HTTP.

package hostplugininventory

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// bootstrap starts the Loader and mounts the two rows the assertion reads.
type bootstrap struct{}

func (*bootstrap) Name() string { return "bootstrap" }

func (*bootstrap) Activate(ctx cordis.Context, _ cordis.Value) error {
	l, _, err := loader.Start(ctx, loader.Options{
		Lookup: func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{
			"active": func() cordis.Plugin { return &quietPlugin{name: "active"} },
		},
	})
	if err != nil {
		return err
	}
	if _, err := l.Root.Create(map[string]any{"id": "active", "name": "cordis:active"}); err != nil {
		return err
	}
	_, err = l.Root.Create(map[string]any{"id": "disabled", "name": "cordis:active", "disabled": true})
	return err
}

// TestListOverTheRealGateway drives `pluginInventory/list` the way the DSH
// client does and compares the whole response envelope byte for byte.
func TestListOverTheRealGateway(t *testing.T) {
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: &bootstrap{}},
		gatewaytest.Step{Plugin: &Plugin{}},
	)
	status, body := h.Call(t, "pluginInventory/list", "{}")
	if status != 200 {
		t.Fatalf("status %d: %s", status, body)
	}
	want := `{"entries":[` +
		`{"entryId":"active","moduleName":"cordis:active","enabled":true,"fiberPhase":"active"},` +
		`{"entryId":"disabled","moduleName":"cordis:active","enabled":false,"fiberPhase":null}` +
		`]}`
	if body != gatewaytest.Value(want) {
		t.Fatalf("list\n got %s\nwant %s", body, gatewaytest.Value(want))
	}
	// A call with arguments DSH declares no parameters for is rejected at the
	// wire boundary, as any DSH Host rejects an unexpected field.
	status, body = h.Call(t, "pluginInventory/list", `{"unexpected":1}`)
	if status != 200 {
		t.Fatalf("unexpected-argument status %d: %s", status, body)
	}
	if !strings.Contains(body, `"code":"gateway/arguments-invalid"`) {
		t.Fatalf("unexpected argument accepted: %s", body)
	}
}
