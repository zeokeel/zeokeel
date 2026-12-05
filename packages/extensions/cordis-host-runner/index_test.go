// Tests for the Remote face of the dynamic Cordis runner: the row's Config
// schema and inject, the two wire methods, and their answers through the real
// Api Gateway.

package cordishostrunner

import (
	"encoding/json"
	"strconv"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	compiled "github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// toolsKey stands in for `packages/core/tools`, the one service DSH's row
// injects.
var toolsKey = cordis.NewServiceKey[struct{ tools bool }]("tools")

type toolsPlugin struct{}

func (toolsPlugin) Name() string { return "tools" }

func (toolsPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(toolsKey, struct{ tools bool }{tools: true})
	return err
}

type composition struct {
	root    cordis.Context
	service *DynamicCordisRunnerService
	gateway *gateway.TypertGatewayService
	peer    connection.PeerScope
}

func compose(t *testing.T, config cordis.Value) *composition {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{toolsPlugin{}, nil},
		{gateway.Plugin{}, nil},
		{&Plugin{}, config},
	} {
		fiber, err := root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	service, err := cordis.Require(root, Key)
	if err != nil {
		t.Fatal(err)
	}
	dispatcher, err := cordis.Require(root, gateway.Key)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := connection.NewPeer(root, connection.PeerOptions{Principal: connection.Principal{Kind: "owner"}})
	if err != nil {
		t.Fatal(err)
	}
	return &composition{root: root, service: service, gateway: dispatcher, peer: peer}
}

func (c *composition) invoke(t *testing.T, method string, args map[string]any) (any, error) {
	t.Helper()
	wire := make(map[string]json.RawMessage, len(args))
	for key, value := range args {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		wire[key] = raw
	}
	return c.gateway.Invoke(gateway.InvokeRemoteRequest{
		Namespace: Namespace, Method: method, Args: wire, Peer: c.peer,
	})
}

func TestRowRegistersWithTheDSHSchemaAndInject(t *testing.T) {
	factory, ok := compiled.Lookup(PackageName)
	if !ok {
		t.Fatalf("%s is not registered", PackageName)
	}
	plugin := factory()
	if plugin.Name() != "DynamicCordisRunner" {
		t.Fatalf("plugin name = %q", plugin.Name())
	}
	injector, ok := plugin.(interface{ Inject() []string })
	if !ok || len(injector.Inject()) != 1 || injector.Inject()[0] != "tools" {
		t.Fatalf("inject = %v", injector)
	}
	schemaful, ok := plugin.(interface{ ConfigSchema() cordis.ConfigSchema })
	if !ok {
		t.Fatal("the row declares no Config schema")
	}
	schema, ok := schemaful.ConfigSchema().(*schemastery.Schema)
	if !ok {
		t.Fatalf("Config = %T", schemaful.ConfigSchema())
	}
	encoded, err := json.Marshal(schema)
	if err != nil {
		t.Fatal(err)
	}
	// Schema uids are process-global counters, so the assertion resolves the
	// envelope: the root names a ref, and that ref is the object whose two
	// fields are the bounded numbers DSH declares with DSH's defaults.
	var document struct {
		UID  float64                    `json:"uid"`
		Refs map[string]json.RawMessage `json:"refs"`
	}
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatal(err)
	}
	root := document.Refs[formatUID(document.UID)]
	if root == nil {
		t.Fatalf("no root ref in %s", encoded)
	}
	var object struct {
		Type string             `json:"type"`
		Dict map[string]float64 `json:"dict"`
	}
	if err := json.Unmarshal(root, &object); err != nil {
		t.Fatal(err)
	}
	if object.Type != "object" || len(object.Dict) != 2 {
		t.Fatalf("root schema = %s", root)
	}
	type numberMeta struct {
		Type string `json:"type"`
		Meta struct {
			Min     *float64 `json:"min"`
			Max     *float64 `json:"max"`
			Step    *float64 `json:"step"`
			Default *float64 `json:"default"`
		} `json:"meta"`
	}
	fields := map[string]func(numberMeta) bool{
		"vmTimeoutMs": func(field numberMeta) bool {
			return field.Type == "number" && field.Meta.Min != nil && *field.Meta.Min == 1 &&
				field.Meta.Step == nil && field.Meta.Max == nil && field.Meta.Default != nil && *field.Meta.Default == 5000
		},
		"clientInspectTimeoutMs": func(field numberMeta) bool {
			return field.Type == "number" && field.Meta.Min != nil && *field.Meta.Min == 1 &&
				field.Meta.Step != nil && *field.Meta.Step == 1 &&
				field.Meta.Max != nil && *field.Meta.Max == 2_147_483_647 &&
				field.Meta.Default != nil && *field.Meta.Default == 10_000
		},
	}
	for name, acceptable := range fields {
		uid, ok := object.Dict[name]
		if !ok {
			t.Fatalf("%s is not declared: %s", name, root)
		}
		raw, ok := document.Refs[formatUID(uid)]
		if !ok {
			t.Fatalf("%s ref %v is missing: %s", name, uid, encoded)
		}
		var field numberMeta
		if err := json.Unmarshal(raw, &field); err != nil {
			t.Fatal(err)
		}
		if !acceptable(field) {
			t.Fatalf("%s = %s", name, raw)
		}
	}
}

// formatUID renders a schema ref id the way the envelope keys them.
func formatUID(uid float64) string {
	return strconv.FormatInt(int64(uid), 10)
}

func TestConfigDefaultsResolve(t *testing.T) {
	c := compose(t, nil)
	if got := c.service.Options(); got != (Options{VMTimeoutMs: DefaultVMTimeoutMs, ClientInspectTimeoutMs: DefaultClientInspectTimeout}) {
		t.Fatalf("options = %+v", got)
	}
	c = compose(t, map[string]any{"vmTimeoutMs": 1_000})
	if got := c.service.Options(); got != (Options{VMTimeoutMs: 1_000, ClientInspectTimeoutMs: DefaultClientInspectTimeout}) {
		t.Fatalf("options = %+v", got)
	}
}

func TestRemoteMethodsPublishTheDSHShape(t *testing.T) {
	c := compose(t, nil)
	var published []string
	for _, descriptor := range registry.Of(c.root).Local().List() {
		if descriptor.Namespace != Namespace {
			continue
		}
		published = append(published, descriptor.Method+"@"+descriptor.Service)
		switch descriptor.Method {
		case "syncInspectManifest":
			if len(descriptor.Parameters) != 1 || descriptor.Parameters[0].Name != "providers" || descriptor.Parameters[0].Wire != "providers" {
				t.Fatalf("syncInspectManifest parameters = %+v", descriptor.Parameters)
			}
		case "resolveInspectQuery":
			// DSH declares (agentId, requestId, resolution) as plain JSON
			// parameters and scopes the call to the `session` resource.
			want := []string{"agentId", "requestId", "resolution"}
			if len(descriptor.Parameters) != len(want) {
				t.Fatalf("resolveInspectQuery parameters = %+v", descriptor.Parameters)
			}
			for index, name := range want {
				parameter := descriptor.Parameters[index]
				if parameter.Name != name || parameter.Wire != name || parameter.Source != protocol.SourceJSON {
					t.Fatalf("resolveInspectQuery parameter %d = %+v", index, parameter)
				}
			}
		default:
			if len(descriptor.Parameters) != 0 {
				t.Fatalf("%s parameters = %+v", descriptor.Method, descriptor.Parameters)
			}
		}
	}
	const want = "inventory@dynamicCordisRunner syncInspectManifest@dynamicCordisRunner resolveInspectQuery@dynamicCordisRunner"
	if got := joinSpace(published); got != want {
		t.Fatalf("methods = %q, want %q", got, want)
	}
}

func TestInventoryAnswersAnEmptyListAndSyncInspectManifestAnswersNull(t *testing.T) {
	c := compose(t, nil)
	result, err := c.invoke(t, "inventory", nil)
	if err != nil {
		t.Fatal(err)
	}
	if encoded, _ := json.Marshal(result); string(encoded) != "[]" {
		t.Fatalf("inventory = %s", encoded)
	}
	provider := map[string]any{
		"id":          "ui-cordis",
		"description": "Cordis inspect",
		"methods": []any{map[string]any{
			"name": "services", "description": "List services",
			"inputSchema":  map[string]any{"type": "object"},
			"outputSchema": map[string]any{"type": "object"},
		}},
	}
	result, err = c.invoke(t, "syncInspectManifest", map[string]any{"providers": []any{provider}})
	if err != nil {
		t.Fatal(err)
	}
	if encoded, _ := json.Marshal(result); string(encoded) != "null" {
		t.Fatalf("syncInspectManifest = %s", encoded)
	}
	// The carrier envelope must carry an explicit null, not an absent value:
	// DSH's result type is `null` and the generated codec validates it.
	envelope, err := json.Marshal(connection.Success(result))
	if err != nil {
		t.Fatal(err)
	}
	if string(envelope) != `{"ok":true,"value":null}` {
		t.Fatalf("envelope = %s", envelope)
	}
	accepted := c.service.InspectProviders()
	if len(accepted) != 1 || accepted[0].ID != "ui-cordis" || len(accepted[0].Methods) != 1 || accepted[0].Methods[0].Name != "services" {
		t.Fatalf("accepted manifest = %+v", accepted)
	}
}

// joinSpace joins with single spaces (strings.Join without the import noise).
func joinSpace(values []string) string {
	joined := ""
	for i, value := range values {
		if i > 0 {
			joined += " "
		}
		joined += value
	}
	return joined
}
