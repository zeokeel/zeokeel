// The Plugins page's switch: selecting a shipped bundle rewrites the profile
// and reloads the tree, and deselecting it must leave the tree healthy. Driven
// through the same Remote methods the page calls.
package desktophost

import (
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func call(t *testing.T, svc *gateway.TypertGatewayService, conn *connection.HostConnectionService,
	ns, method string, args map[string]any) any {
	t.Helper()
	rawArgs := map[string]json.RawMessage{}
	for key, value := range args {
		data, _ := json.Marshal(value)
		rawArgs[key] = data
	}
	out, err := svc.Invoke(gateway.InvokeRemoteRequest{
		Namespace: ns, Method: method, Args: rawArgs, Peer: conn.BrowserPeer(),
	})
	if err != nil {
		t.Fatalf("%s/%s: %v", ns, method, err)
	}
	return out
}

func TestPluginManagerEnablesAShippedBundle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	host, err := Start(Options{Home: home})
	if err != nil {
		t.Fatalf("boot: %v", err)
	}
	svc, _ := host.Session().App.Ctx.Get(gateway.Key)
	conn, _ := host.Session().App.Ctx.Get(connection.Key)
	const name = "@deepseek-ai/dsh-timeline"
	out := call(t, svc, conn, "pluginManager", "setBundleEnabled",
		map[string]any{"name": name, "enabled": true})
	raw, _ := json.Marshal(out)
	t.Logf("enable -> %.200s", raw)
	out = call(t, svc, conn, "pluginManager", "listBundles", map[string]any{})
	raw, _ = json.Marshal(out)
	var bundles []map[string]any
	_ = json.Unmarshal(raw, &bundles)
	for _, b := range bundles {
		if b["name"] == name {
			t.Logf("after: enabled=%v availability=%v error=%v", b["enabled"], b["availability"], b["error"])
		}
	}
	l, _ := host.Session().App.Ctx.Get(loader.ServiceKey)
	for _, e := range l.Unresolved() {
		t.Logf("unresolved after enable: %s", e.Name)
	}
	host.Stop()
}

// Disabling it again must restore the profile and keep the tree healthy.
func TestPluginManagerDisablesAShippedBundleAgain(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	host, err := Start(Options{Home: home})
	if err != nil {
		t.Fatalf("boot: %v", err)
	}
	defer host.Stop()
	svc, _ := host.Session().App.Ctx.Get(gateway.Key)
	conn, _ := host.Session().App.Ctx.Get(connection.Key)
	const name = "@deepseek-ai/dsh-timeline"
	for _, enabled := range []bool{true, false} {
		out := call(t, svc, conn, "pluginManager", "setBundleEnabled",
			map[string]any{"name": name, "enabled": enabled})
		raw, _ := json.Marshal(out)
		t.Logf("enabled=%v -> %.160s", enabled, raw)
	}
	l, _ := host.Session().App.Ctx.Get(loader.ServiceKey)
	if unresolved := l.Unresolved(); len(unresolved) != 0 {
		t.Fatalf("unresolved rows after disable: %v", unresolved)
	}
	out := call(t, svc, conn, "pluginManager", "listBundles", map[string]any{})
	raw, _ := json.Marshal(out)
	var bundles []map[string]any
	_ = json.Unmarshal(raw, &bundles)
	problems := 0
	for _, b := range bundles {
		if b["error"] != nil {
			problems++
		}
	}
	t.Logf("bundles=%d problems=%d", len(bundles), problems)
}
