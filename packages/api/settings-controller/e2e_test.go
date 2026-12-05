// End-to-end Remote calls for this package: the real Api Gateway dispatching
// the `settings` and `credentials` namespaces over a real profile Loader,
// ConfigEditor and Settings service, with a memory credential provider.

package settingscontroller

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
)

// gatewayFixture is a booted profile with the Gateway and this package mounted.
type gatewayFixture struct {
	*fixture
	gateway *gateway.TypertGatewayService
	peer    connection.PeerScope
	opened  []string
}

func bootGateway(t *testing.T, provider *memoryCredentials) *gatewayFixture {
	t.Helper()
	f := newFixture(t)
	if _, err := f.root.Plugin(gateway.Plugin{}, nil); err != nil {
		t.Fatalf("gateway: %v", err)
	}
	if provider != nil {
		if _, err := f.root.Plugin(credentialsPlugin{store: provider}, nil); err != nil {
			t.Fatalf("credentials provider: %v", err)
		}
	}
	g := &gatewayFixture{fixture: f}
	if _, err := f.root.Plugin(&Plugin{Internals: Internals{OpenTextFile: func(_ context.Context, path string) error {
		g.opened = append(g.opened, path)
		return nil
	}}}, nil); err != nil {
		t.Fatalf("settings-controller: %v", err)
	}
	service, err := cordis.Require(f.root, gateway.Key)
	if err != nil {
		t.Fatal(err)
	}
	g.gateway = service
	peer, err := connection.NewPeer(f.root, connection.PeerOptions{Principal: connection.Principal{Kind: "owner"}})
	if err != nil {
		t.Fatal(err)
	}
	g.peer = peer
	return g
}

// call invokes one Remote endpoint with the given wire arguments.
func (g *gatewayFixture) call(t *testing.T, namespace, method string, args map[string]any) (any, error) {
	t.Helper()
	encoded := make(map[string]json.RawMessage, len(args))
	for key, value := range args {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		encoded[key] = raw
	}
	return g.gateway.Invoke(gateway.InvokeRemoteRequest{
		Namespace: namespace, Method: method, Args: encoded, Peer: g.peer,
	})
}

// valueOf decodes a result as JSON and returns it as a generic object.
func valueOf(t *testing.T, result any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestGatewaySettingsAndCredentialsEndToEnd(t *testing.T) {
	provider := newMemoryCredentials(map[string]string{"SEEDED_KEY": "sk-seeded"})
	g := bootGateway(t, provider)

	// describe: the form surface, redacted.
	result, err := g.call(t, "settings", "describe", nil)
	if err != nil {
		t.Fatal(err)
	}
	described := valueOf(t, result)
	if described["writable"] != true || described["hasDocument"] != true {
		t.Fatalf("describe = %v", described)
	}
	encoded, _ := json.Marshal(result)
	if strings.Contains(string(encoded), "private") {
		t.Fatalf("describe leaked a secret: %s", encoded)
	}
	var revision float64
	var first map[string]any
	for _, row := range described["namespaces"].([]any) {
		namespace := row.(map[string]any)
		if namespace["ns"] == "first" {
			first = namespace
			revision = namespace["revision"].(float64)
		}
	}
	if first == nil {
		t.Fatalf("no first namespace in %s", encoded)
	}
	if _, present := first["user"]; !present {
		t.Fatalf("a described namespace dropped its user section: %v", first)
	}

	// mutate: a path-addressed write, answered with the new redacted view.
	result, err = g.call(t, "settings", "mutate", map[string]any{
		"ns":               "first",
		"ops":              []any{map[string]any{"op": "set", "path": []string{"count"}, "value": 9}},
		"expectedRevision": revision,
	})
	if err != nil {
		t.Fatal(err)
	}
	mutated := valueOf(t, result)
	if mutated["value"].(map[string]any)["count"] != 9.0 {
		t.Fatalf("mutate = %v", mutated)
	}

	// A stale write is its own outcome, with the revision pair in details.
	_, err = g.call(t, "settings", "update", map[string]any{
		"ns": "first", "patch": map[string]any{"count": 3}, "expectedRevision": revision,
	})
	conflict := gateway.RemoteErrorOf(err)
	if conflict == nil || conflict.Code != CodeSettingsConflict {
		t.Fatalf("stale write = %v", err)
	}
	if conflict.Details["ns"] != "first" || conflict.Details["expected"] != int(revision) || conflict.Details["actual"] == int(revision) {
		t.Fatalf("conflict details = %v", conflict.Details)
	}

	// An empty namespace is a malformed request, not a seam refusal.
	_, err = g.call(t, "settings", "update", map[string]any{"ns": "", "patch": map[string]any{}})
	malformed := gateway.RemoteErrorOf(err)
	if malformed == nil || malformed.Code != "gateway/bad-request" {
		t.Fatalf("empty namespace = %v", err)
	}
	if issues, ok := malformed.Details["issues"].([]map[string]any); !ok || len(issues) != 1 || issues[0]["code"] != "too_small" {
		t.Fatalf("issues = %v", malformed.Details["issues"])
	}

	// openSettingsDocument hands the profile patch to the Host editor.
	result, err = g.call(t, "settings", "openSettingsDocument", nil)
	if err != nil {
		t.Fatal(err)
	}
	if opened := valueOf(t, result); opened["opened"] != true {
		t.Fatalf("openSettingsDocument = %v", opened)
	}
	if len(g.opened) != 1 || g.opened[0] != g.profile.PatchPath {
		t.Fatalf("opened %v, want %q", g.opened, g.profile.PatchPath)
	}

	// credentials/describe: one map, values excluded.
	result, err = g.call(t, "credentials", "describe", map[string]any{"refs": []string{"SEEDED_KEY", "MISSING_KEY"}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ = json.Marshal(result)
	const want = `{"MISSING_KEY":{"configured":false,"writable":true},"SEEDED_KEY":{"configured":true,"source":"memory","writable":true}}`
	if string(encoded) != want {
		t.Fatalf("credentials/describe = %s, want %s", encoded, want)
	}

	// credentials/set is a void write; the stored value never rides back.
	result, err = g.call(t, "credentials", "set", map[string]any{"ref": "NEW_KEY", "value": "sk-new"})
	if err != nil {
		t.Fatal(err)
	}
	if encoded, _ := json.Marshal(result); string(encoded) != "null" {
		t.Fatalf("credentials/set = %s", encoded)
	}
	result, err = g.call(t, "credentials", "describe", map[string]any{"refs": []string{"NEW_KEY"}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ = json.Marshal(result)
	if string(encoded) != `{"NEW_KEY":{"configured":true,"source":"memory","writable":true}}` {
		t.Fatalf("after set = %s", encoded)
	}

	// A refused batch is the owner's bad-request with the reference grammar.
	_, err = g.call(t, "credentials", "describe", map[string]any{"refs": []string{"not a var"}})
	if failure := gateway.RemoteErrorOf(err); failure == nil || failure.Code != "gateway/bad-request" {
		t.Fatalf("invalid reference = %v", err)
	}
}
