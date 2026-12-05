package loader

import (
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	internal "github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
	cordisloader "github.com/zeokeel/zeokeel/third_party/loader"
)

type noop struct{ name string }

func (n noop) Name() string                              { return n.name }
func (noop) Activate(cordis.Context, cordis.Value) error { return nil }

func manifest(pkg string) ManifestFactory {
	return func() (registry.Contribution, error) {
		return registry.Contribution{
			Package: pkg, Face: registry.FaceHost,
			Model: registry.PackageModel{Services: []registry.ServiceModel{{Key: "svc", ExportName: "Svc"}}},
			Invocations: []*protocol.InvocationDescriptor{{
				ID: pkg + "#" + "ns/m", Service: "svc", Namespace: strings.ReplaceAll(pkg[1:], "/", "-"), Method: "m",
				Invocation: protocol.InvocationReceiver{Kind: protocol.ReceiverDirect},
				Result: protocol.Codec{Mode: protocol.CodecStrict, TypeSymbol: "void", Create: func() protocol.Schema {
					return protocol.SchemaFunc(func(v any) (any, error) { return v, nil })
				}},
			}},
		}, nil
	}
}

func init() {
	Contribute("@tl/feature", manifest("@tl/feature"))
	Contribute("@tl/late", manifest("@tl/late"))
	Contribute("@tl/broken", func() (registry.Contribution, error) {
		return registry.Contribution{Package: "@tl/other", Face: registry.FaceHost}, nil
	})
}

func start(t *testing.T, entries ...cordisloader.EntryOptions) (cordis.Context, *cordisloader.Loader, *registry.TypertRegistry) {
	t.Helper()
	plugins := map[string]internal.Factory{
		registry.PackageName: func() cordis.Plugin { return registry.Plugin{} },
		PackageName:          func() cordis.Plugin { return &Plugin{} },
		"@tl/feature":        func() cordis.Plugin { return noop{"feature"} },
		"@tl/late":           func() cordis.Plugin { return noop{"late"} },
		"@tl/plain":          func() cordis.Plugin { return noop{"plain"} },
		"@tl/broken":         func() cordis.Plugin { return noop{"broken"} },
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := cordisloader.Start(root, cordisloader.Options{Lookup: func(name string) (internal.Factory, bool) {
		f, ok := plugins[name]
		return f, ok
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Mount(entries); err != nil {
		t.Fatal(err)
	}
	return root, l, registry.Of(root)
}

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func loaderEntry(l *cordisloader.Loader) *cordisloader.Entry {
	for _, entry := range l.Entries() {
		if entry.Name() == PackageName {
			return entry
		}
	}
	return nil
}

func TestRegistersMountedEntriesAndFollowsChanges(t *testing.T) {
	_, l, typert := start(t,
		cordisloader.EntryOptions{"name": registry.PackageName},
		cordisloader.EntryOptions{"id": "feature", "name": "@tl/feature"},
		cordisloader.EntryOptions{"name": "@tl/plain"},
		cordisloader.EntryOptions{"name": PackageName},
	)
	entry := loaderEntry(l)
	if entry == nil || !entry.Active() {
		t.Fatalf("typert-loader not active: %v", entry.Fiber().Error())
	}
	eventually(t, "feature registered", func() bool { _, ok := typert.GetPackage("@tl/feature", ""); return ok })
	if _, ok := typert.GetPackage("@tl/plain", ""); ok {
		t.Fatal("a package without ./typert is skipped")
	}
	if _, err := l.Create(cordisloader.EntryOptions{"id": "late", "name": "@tl/late"}, "", -1); err != nil {
		t.Fatal(err)
	}
	eventually(t, "late registered", func() bool { _, ok := typert.GetPackage("@tl/late", ""); return ok })
	if err := l.Remove("feature"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "feature withdrawn", func() bool { _, ok := typert.GetPackage("@tl/feature", ""); return !ok })
	if !typert.Local().HasSeen("tl-feature/m") || typert.Local().Get("tl-late/m") == nil {
		t.Fatal("descriptors follow their package")
	}
}

func TestActivationAggregatesBrokenContributors(t *testing.T) {
	_, l, _ := start(t,
		cordisloader.EntryOptions{"name": registry.PackageName},
		cordisloader.EntryOptions{"name": "@tl/broken"},
		cordisloader.EntryOptions{"name": "@tl/plain"},
		cordisloader.EntryOptions{"name": PackageName, "config": map[string]any{"packages": []any{"@tl/plain", "@tl/missing"}}},
	)
	entry := loaderEntry(l)
	if entry.Fiber().Error() == nil {
		t.Fatal("activation fails")
	}
	err := entry.Fiber().ErrorDetail()
	want := "typert-loader: 3 typert contributor(s) failed to register:\n" +
		"  - typert-loader: configured package \"@tl/plain\" does not export \"./typert\"\n" +
		"  - typert-loader: configured package \"@tl/missing\" cannot be resolved from the config tree — add it to the composition package dependencies or remove it from packages\n" +
		"  - typert-loader: @tl/broken TYPERT manifest names package \"@tl/other\" — the manifest must be owned by the package that exports it"
	if err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Fatalf("got\n%v", err)
	}
}

func TestConfigSchema(t *testing.T) {
	value, err := Config.Validate(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := value.(map[string]any)["packages"].([]any); !ok || len(got) != 0 {
		t.Fatalf("%#v", value)
	}
	if _, err := Config.Validate(map[string]any{"packages": []any{""}}); err == nil {
		t.Fatal("empty package name")
	}
}

func TestValidateTypertManifest(t *testing.T) {
	contribution, _ := manifest("@tl/x")()
	contribution.Face = registry.FaceClient
	if _, err := ValidateTypertManifest("@tl/x", &contribution); err == nil || err.Error() != `typert-loader: @tl/x exports "./typert" but TYPERT.face is not "host"` {
		t.Fatalf("got %v", err)
	}
	contribution, _ = manifest("@tl/x")()
	contribution.Invocations[0].Result = protocol.Codec{Mode: protocol.CodecSrcJSON}
	if _, err := ValidateTypertManifest("@tl/x", &contribution); err == nil || err.Error() != `typert-loader: @tl/x invocation "@tl/x#ns/m" result codec must use a strict codec` {
		t.Fatalf("got %v", err)
	}
	contribution, _ = manifest("@tl/x")()
	contribution.Model.Services[0].Members = []registry.MemberModel{{Kind: "field", Name: "a", Signature: "a: string"}}
	if _, err := ValidateTypertManifest("@tl/x", &contribution); err == nil || err.Error() != `typert-loader: @tl/x service "svc" member "a" has invalid kind` {
		t.Fatalf("got %v", err)
	}
}
