// Go-only: every `connectors` Remote method through the real gateway (HTTP and
// /api/remote.mux), with the wire names, parameter order, and result shapes of
// the published descriptor
// (`@deepseek-ai/dsh-client-ui-connectors/lib/typert.remote-client.js`).

package clientuiconnectors

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
)

// doublesPlugin provides the editor, plugin manager, and MCP manager doubles;
// credentials are the real credentials-local the transport mounts.
type doublesPlugin struct{ b *bench }

func (doublesPlugin) Name() string { return "connectors-doubles" }

func (p doublesPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	if _, err := ctx.Provide(cordis.NewServiceKey[Editor]("configEditor"), Editor(fakeEditor{p.b})); err != nil {
		return err
	}
	if _, err := ctx.Provide(cordis.NewServiceKey[PluginSwitch]("pluginManager"), PluginSwitch(fakePlugins{p.b})); err != nil {
		return err
	}
	_, err := ctx.Provide(cordis.NewServiceKey[ServerManager]("mcpManager"), ServerManager(fakeManager{p.b}))
	return err
}

func TestRemoteMethodsThroughTheGateway(t *testing.T) {
	b := &bench{t: t, rows: map[string]*fakeRow{}, once: map[string][]func(args ...any) error{}, counts: map[string]int{}}
	b.put("docs", &seed{config: docs()})
	h := gatewaytest.Compose(t, gatewaytest.Step{Plugin: doublesPlugin{b}}, gatewaytest.Step{Plugin: &Plugin{}})
	service, ok := h.Root.Get(Key)
	if !ok {
		t.Fatal("the connectors service did not start")
	}
	b.service = service

	mux := h.Dial(t)
	mux.Open("servers", "connectors/watchServers", `{}`)
	first := mux.Read()
	revision := b.revision()
	want := `{"type":"item","streamId":"servers","value":{"available":true,"revision":"` + revision + `","servers":[` +
		`{"id":"mcp-server-docs","name":"docs","state":"on","raw":{"headers":{"X-Old":"${credential:MCP_DOCS_HEADER_X_OLD}"},"serverName":"docs","transport":"streamable-http","url":"https://docs.example/mcp"},"inherited":false}]}}`
	if first != want {
		t.Fatalf("got  %s\nwant %s", first, want)
	}

	// saveServer(draft, revision, id?): a new server, id omitted.
	draft := `{"name":"wiki","transport":"streamable-http","url":"https://wiki.example/mcp","headers":[],"command":"","args":[],"env":[],"cwd":"",` +
		`"auth":"token","token":"t0ken","clientId":"","scope":""}`
	if status, body := h.Call(t, "connectors/saveServer", `{"draft":`+draft+`,"revision":"`+revision+`"}`); status != 200 || body != gatewaytest.Value(`null`) && !strings.Contains(body, `"ok":true`) {
		t.Fatalf("saveServer: %d %s", status, body)
	}
	if got := mux.Read(); !strings.Contains(got, `"name":"wiki","state":"on"`) {
		t.Fatalf("after save: %s", got)
	}
	expectCalls(t, b, "insert mcp-server-wiki")

	// A stale revision is a conflict naming the server as the change did.
	status, body := h.Call(t, "connectors/removeServer", `{"id":"mcp-server-wiki","revision":"older"}`)
	if !strings.Contains(body, `"code":"connectors/conflict"`) || !strings.Contains(body, `"message":"the server rows changed; read the servers again"`) ||
		!strings.Contains(body, `"details":{"server":"mcp-server-wiki"}`) {
		t.Fatalf("removeServer conflict: %d %s", status, body)
	}
	// Every settled change wakes the streams, refused ones included.
	if got := mux.Read(); !strings.Contains(got, `"name":"wiki","state":"on"`) {
		t.Fatalf("after the conflict: %s", got)
	}

	// setServerEnabled(id, enabled, revision).
	if status, body := h.Call(t, "connectors/setServerEnabled", `{"id":"mcp-server-docs","enabled":false,"revision":"`+b.revision()+`"}`); !strings.Contains(body, `"ok":true`) {
		t.Fatalf("setServerEnabled: %d %s", status, body)
	}
	if got := mux.Read(); !strings.Contains(got, `"name":"docs","state":"off"`) {
		t.Fatalf("after switch: %s", got)
	}

	// removeServer(id, revision) through the real credentials store.
	if status, body := h.Call(t, "connectors/removeServer", `{"id":"mcp-server-wiki","revision":"`+b.revision()+`"}`); !strings.Contains(body, `"ok":true`) {
		t.Fatalf("removeServer: %d %s", status, body)
	}
	expectCalls(t, b, "insert mcp-server-wiki", "switch include:mcp-server-docs off", "remove mcp-server-wiki")

	// A draft missing a required field fails the codec before the service runs.
	status, body = h.Call(t, "connectors/saveServer", `{"draft":{"name":"x"},"revision":"`+b.revision()+`"}`)
	if !strings.Contains(body, `"code":"gateway/input-invalid"`) || !strings.Contains(body, `"field":"draft"`) {
		t.Fatalf("an incomplete draft was accepted: %d %s", status, body)
	}
}
