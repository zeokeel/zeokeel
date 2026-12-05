// Port of DSH packages/storage/storage/tests/registry.spec.ts, plus coverage
// of the Go-only JS JSON value model.

package storage

import (
	"encoding/json"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

type fakeBackend struct{ id int }

func (*fakeBackend) KV() KvFacet  { return nil }
func (*fakeBackend) Close() error { return nil }

func TestBackendRegistry(t *testing.T) {
	registry := NewBackendRegistry()
	backend := &fakeBackend{}
	dispose, err := registry.Register("json", backend)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := registry.Get("json"); got != backend {
		t.Fatal("get")
	}
	if names := registry.Names(); len(names) != 1 || names[0] != "json" {
		t.Fatal(names)
	}
	if _, err := registry.Register("json", &fakeBackend{}); !IsCode(err, CodeDuplicateBackend) {
		t.Fatal(err)
	}
	dispose()
	if len(registry.Names()) != 0 {
		t.Fatal("names after dispose")
	}
	_, err = registry.Get("json")
	if !IsCode(err, CodeBackendNotFound) || err.Error() != "storage backend 'json' is not registered (registered: none)" {
		t.Fatal(err)
	}
}

func TestServiceKeys(t *testing.T) {
	if StorageBackendServiceKey("json") != "storage.backend.json" || StorageBackendServiceKey("tenant-a") != "storage.backend.tenant-a" {
		t.Fatal("keys")
	}
}

func TestStorageServiceMounts(t *testing.T) {
	ctx := cordis.Root()
	defer func() { _ = ctx.DisposeAll() }()
	if _, err := ctx.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	hub, ok := ctx.Get(Key)
	if !ok {
		t.Fatal("storage not provided")
	}
	facility := &struct{ marker bool }{true}
	dispose, err := hub.Mount("domain", facility)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := hub.Form("domain"); got != facility {
		t.Fatal("form")
	}
	if _, err := hub.Mount("domain", facility); !IsCode(err, CodeDuplicateMount) {
		t.Fatal(err)
	}
	dispose()
	if _, err := hub.Form("domain"); !IsCode(err, CodeFormNotMounted) {
		t.Fatal(err)
	}

	second := &struct{ marker bool }{false}
	hub.Mount("domain", second)
	dispose()
	if got, _ := hub.Form("domain"); got != second {
		t.Fatal("stale mount disposer removed successor")
	}
	backendA, backendB := &fakeBackend{1}, &fakeBackend{2}
	stale, _ := hub.Backend.Register("json", backendA)
	stale()
	hub.Backend.Register("json", backendB)
	stale()
	if got, _ := hub.Backend.Get("json"); got != backendB {
		t.Fatal("stale register disposer removed successor")
	}
}

func TestJSValueModel(t *testing.T) {
	cases := map[string]string{
		`{"b":1,"a":2,"10":3,"2":4,"b":5}`:     `{"2":4,"10":3,"b":5,"a":2}`,
		`[1.0,-0,1e21,1e-7,0.000001," <&>\/"]`: `[1,0,1e+21,1e-7,0.000001,"` + " " + `<&>/"]`,
		`{"x":"\u0001\u001f"}`:                 `{"x":"\u0001\u001f"}`,
	}
	for in, want := range cases {
		got, err := Normalize(json.RawMessage(in))
		if err != nil || string(got) != want {
			t.Fatalf("%s: got %s (%v), want %s", in, got, err, want)
		}
	}
	if got := Stringify(mustParse(t, `{"a":[],"b":{},"c":[1,{"d":null}]}`), "  "); got != "{\n  \"a\": [],\n  \"b\": {},\n  \"c\": [\n    1,\n    {\n      \"d\": null\n    }\n  ]\n}" {
		t.Fatalf("%q", got)
	}
}

func mustParse(t *testing.T, text string) any {
	v, err := ParseJSON([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return v
}
