// Port of the projection cases of DSH
// packages/client/modules/tests/synced-config.client.spec.ts
// (src/config-projection.ts). The publication half needs Loader volatile
// config, which the Go Loader does not have yet (PARITY.md).

package modules

import (
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

func TestSyncedValuesProjectVolatileFieldsWithoutSecrets(t *testing.T) {
	secret := schemastery.String().Role("secret")
	volatileObj := schemastery.Object(schemastery.Field("token", secret), schemastery.Field("name", schemastery.String())).Volatile()
	list := schemastery.Array(secret).Volatile()
	schema := schemastery.Object(
		schemastery.Field("shown", volatileObj),
		schemastery.Field("hidden", schemastery.String()),
		schemastery.Field("tokens", list),
	)
	plain := schemastery.Object(schemastery.Field("x", schemastery.String()))
	if !HasSyncedFields(schema) || HasSyncedFields(plain) {
		t.Fatal("HasSyncedFields")
	}
	shown, err := cosmokit.CreateVolatile(map[string]any{"token": "s3cret", "name": "n", "extra": 1.0})
	if err != nil {
		t.Fatal(err)
	}
	values, err := SyncedValues(schema, map[string]any{
		"shown":  shown,
		"hidden": "h",
		"tokens": []any{"a", "b"},
	}, "@fixture/p")
	if err != nil {
		t.Fatal(err)
	}
	// Top-level members in schema order; inside a volatile object the keys the
	// branch does not declare come first (DSH spreads them before the schema's
	// dict), then the declared ones in dict order.
	want := SyncedConfigValues{{"shown", jsObject{{"extra", float64(1)}, {"name", "n"}}}, {"tokens", []any{}}}
	if !reflect.DeepEqual(values, want) {
		t.Fatalf("%#v", values)
	}
	if v, _ := SyncedValues(plain, nil, "p"); v != nil {
		t.Fatal("no volatile fields")
	}
	bad := schemastery.Object(schemastery.Field("f", schemastery.Any().Volatile()))
	if _, err := SyncedValues(bad, map[string]any{"f": func() {}}, "@fixture/p"); err == nil ||
		!strings.Contains(err.Error(), "client-modules: @fixture/p Config field f is not lossless JSON and cannot be synced to the browser") {
		t.Fatalf("err %v", err)
	}
}

func TestPublisherServesDefaultsToNonOwners(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	schema := schemastery.Object(schemastery.Field("theme", schemastery.String().Volatile()))
	p := NewSyncedConfigPublisher(root.Logger(), func(name string) (SyncedConfig, bool) {
		return SyncedConfig{Schema: schema, Effective: map[string]any{"theme": "dark"}, Resolve: func(any) (any, error) {
			return map[string]any{"theme": "light"}, nil
		}}, true
	}, nil)
	rows := p.Apply([]WebBootEntry{{ID: "a"}}, map[string]string{"a": "a"})
	if !configHas(rows[0].Config, "theme", "dark") {
		t.Fatalf("owner %+v", rows)
	}
	graph := WebBootGraph{Entries: rows}
	guest := webserver.Principal{Kind: "guest"}
	if got := p.GraphFor(graph, &guest); !configHas(got.Entries[0].Config, "theme", "light") {
		t.Fatalf("guest %+v", got.Entries)
	}
	owner := webserver.OwnerPrincipal()
	if got := p.GraphFor(graph, &owner); !configHas(got.Entries[0].Config, "theme", "dark") {
		t.Fatal("owner graph")
	}
}

// configHas reports whether a row's synced config carries key=value.
func configHas(config SyncedConfigValues, key string, want any) bool {
	for _, field := range config {
		if field.Key == key {
			return field.Value == want
		}
	}
	return false
}
