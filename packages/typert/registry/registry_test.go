package registry

import (
	"context"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

var srcJSON = protocol.Codec{Mode: protocol.CodecSrcJSON}

func strict(symbol string) protocol.Codec {
	return protocol.Codec{Mode: protocol.CodecStrict, TypeSymbol: symbol, Create: func() protocol.Schema {
		return protocol.SchemaFunc(func(v any) (any, error) { return v, nil })
	}}
}

func descriptor(id, namespace, method string) *protocol.InvocationDescriptor {
	return &protocol.InvocationDescriptor{
		ID: id, Service: namespace, Namespace: namespace, Method: method,
		Invocation: protocol.InvocationReceiver{Kind: protocol.ReceiverDirect}, Result: srcJSON,
	}
}

func setup(t *testing.T) (cordis.Context, *TypertRegistry) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	typert, err := cordis.Require(root, Key)
	if err != nil {
		t.Fatal(err)
	}
	if typert != Of(root) {
		t.Fatal("the service is the kernel root's registry")
	}
	return root, typert
}

type recorder struct {
	mu      sync.Mutex
	changes []protocol.RegistryChange
}

func (r *recorder) listen(change protocol.RegistryChange) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.changes = append(r.changes, change)
}

func TestContributionLifecycle(t *testing.T) {
	root, typert := setup(t)
	var seen recorder
	if _, err := typert.Local().Subscribe(root, seen.listen); err != nil {
		t.Fatal(err)
	}
	created := 0
	contribution := Contribution{
		Package: "@x/pkg", Face: FaceHost,
		Schemas: []SchemaFactory{{Name: "Input", Create: func() protocol.Schema {
			created++
			return protocol.SchemaFunc(func(v any) (any, error) { return v, nil })
		}}},
		Model:       PackageModel{Services: []ServiceModel{{Key: "x", ExportName: "X"}}},
		Invocations: []*protocol.InvocationDescriptor{descriptor("@x/pkg#x/run", "x", "run")},
	}
	dispose, err := typert.Register(root, contribution)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := typert.Register(root, contribution); err == nil || err.Error() != `typert: package face "@x/pkg#host" is already registered` {
		t.Fatalf("got %v", err)
	}
	record, err := typert.Resolve("@x/pkg#Input")
	if err != nil || record.Key != "@x/pkg#Input" || record.Face != FaceHost {
		t.Fatalf("%+v %v", record, err)
	}
	typert.Get("@x/pkg#Input")
	if created != 1 {
		t.Fatalf("schema materialised %d times", created)
	}
	if _, err := typert.Resolve("@x/pkg#Other"); err == nil || err.Error() != `typert: cannot resolve "@x/pkg#Other" — package "@x/pkg" is registered but contributes no schema named "Other"` {
		t.Fatalf("got %v", err)
	}
	if _, err := typert.Resolve("@y/pkg#A"); err == nil || err.Error() != `typert: cannot resolve "@y/pkg#A" — package "@y/pkg" has no registered contribution` {
		t.Fatalf("got %v", err)
	}
	if _, err := typert.Resolve("bad"); err == nil || err.Error() != `typert: invalid schema key "bad" — expected "<package>#<name>"` {
		t.Fatalf("got %v", err)
	}
	if record, ok := typert.GetPackage("@x/pkg", ""); !ok || record.Key != "@x/pkg#host" || len(typert.ListPackages(Filter{Face: FaceClient})) != 0 {
		t.Fatal("package record")
	}
	if typert.Local().Get("x/run") == nil || len(typert.List(Filter{Package: "@x/pkg"})) != 1 {
		t.Fatal("local descriptor")
	}
	dispose()
	if typert.Local().Get("x/run") != nil || !typert.Local().HasSeen("x/run") {
		t.Fatal("withdrawn endpoint stays seen")
	}
	if _, ok := typert.Get("@x/pkg#Input"); ok {
		t.Fatal("schema withdrawn")
	}
	want := []protocol.RegistryChange{{Kind: "local", Key: "x/run"}, {Kind: "local", Key: "x/run"}}
	if len(seen.changes) != 2 || seen.changes[0] != want[0] || seen.changes[1] != want[1] {
		t.Fatalf("%v", seen.changes)
	}
}

func TestDescriptorValidation(t *testing.T) {
	root, typert := setup(t)
	if _, err := typert.RegisterLocal(root, descriptor("a#x/m", "x", "m")); err != nil {
		t.Fatal(err)
	}
	cases := map[string]*protocol.InvocationDescriptor{
		`typert: local endpoint "x/m" is already registered`:                                             descriptor("b#x/m", "x", "m"),
		`typert: local invocation id "a#x/m" is already registered`:                                      descriptor("a#x/m", "x", "n"),
		`typert: invalid invocation id — must be nonempty`:                                               descriptor("", "x", "o"),
		`typert: invalid invocation namespace "a/b" — must contain only RPC endpoint segment characters`: descriptor("c", "a/b", "o"),
	}
	strictMissing := descriptor("d", "x", "p")
	strictMissing.Result = protocol.Codec{Mode: protocol.CodecStrict, TypeSymbol: "R"}
	cases[`typert: d result strict codec has no create() factory`] = strictMissing
	lookup := descriptor("e", "x", "q")
	lookup.Parameters = []protocol.InvocationParameterDescriptor{{Name: "agent", Wire: "agentId", Source: protocol.SourceLookup, Codec: srcJSON}}
	cases[`typert: invocation "e" lookup parameter "agent" has no lookup key`] = lookup
	scope := descriptor("f", "x", "r")
	scope.Scope = &protocol.InvocationScope{Context: "agent", Wire: "agentId"}
	cases[`typert: invocation "f" scope wire "agentId" must select its only lookup parameter`] = scope
	mode := descriptor("g", "x", "s")
	mode.Mode = "bidi"
	cases[`typert: invocation "g" mode must be "stream"`] = mode
	for want, d := range cases {
		if _, err := typert.RegisterLocal(root, d); err == nil || err.Error() != want {
			t.Errorf("want %s, got %v", want, err)
		}
	}
	if len(typert.Local().List()) != 1 {
		t.Fatal("failed batches commit nothing")
	}
	// A batch with an internal duplicate rejects the whole batch.
	if _, err := typert.RegisterLocal(root, descriptor("h", "y", "a"), descriptor("i", "y", "a")); err == nil {
		t.Fatal("duplicate within batch")
	}
	if typert.Local().Get("y/a") != nil {
		t.Fatal("partial commit")
	}
}

func TestRemotes(t *testing.T) {
	root, typert := setup(t)
	contribution := protocol.RemoteContribution{Package: "@x/remote", Descriptors: []*protocol.InvocationDescriptor{descriptor("@x/remote#r/m", "r", "m")}}
	dispose, err := typert.Remotes().Register(root, contribution)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := typert.Remotes().Register(root, contribution); err == nil || err.Error() != `typert: Remote package "@x/remote" is already registered` {
		t.Fatalf("got %v", err)
	}
	if typert.Remotes().Get("r/m") == nil || typert.Local().Get("r/m") != nil {
		t.Fatal("remote store is separate")
	}
	dispose()
	if typert.Remotes().Get("r/m") != nil {
		t.Fatal("withdrawn")
	}
	if _, err := typert.Remotes().Register(root, contribution); err != nil {
		t.Fatal("package re-registers after withdrawal", err)
	}
}

func TestLookupsContextsResources(t *testing.T) {
	root, typert := setup(t)
	lookups := typert.Lookups()
	provider := protocol.LookupProvider{Parameter: "agent", Wire: "agentId", Resource: "agent", HostTypeSymbol: "Agent", WireTypeSymbol: "string",
		Resolve: func(_ context.Context, id any) (any, error) { return "host:" + id.(string), nil }}
	dispose, err := lookups.Register(root, "agent", provider)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lookups.Register(root, "agent", provider); err == nil || err.Error() != `typert: lookup "agent" is already registered` {
		t.Fatalf("got %v", err)
	}
	if _, err := lookups.Configure(root, "agent", func(_ context.Context, id any) (any, error) { return "configured", nil }); err != nil {
		t.Fatal(err)
	}
	got, ok := lookups.Get("agent")
	value, _ := got.Resolve(context.Background(), "a")
	if !ok || value != "configured" || got.Resource != "agent" {
		t.Fatalf("%v %v", ok, value)
	}
	dispose()
	if _, ok := lookups.Get("agent"); ok || len(lookups.Definitions()) != 1 || len(lookups.Keys()) != 0 {
		t.Fatal("definition retained after unload")
	}
	changed := provider
	changed.Wire = "agentKey"
	if _, err := lookups.Register(root, "agent", changed); err == nil || err.Error() != `typert: lookup "agent" changed its wire declaration during this registry lifetime` {
		t.Fatalf("got %v", err)
	}
	if _, err := lookups.Register(root, "x", protocol.LookupProvider{Parameter: "x", Wire: "x"}); err == nil || err.Error() != `typert: invalid lookup Host type symbol — must be nonempty` {
		t.Fatalf("got %v", err)
	}

	contexts := typert.Contexts()
	adapter := protocol.HostContextAdapter{Wire: "workspaceId", WireTypeSymbol: "string", Resolve: func(context.Context, any) (cordis.Context, bool, error) { return root, true, nil }}
	if _, err := contexts.RegisterHost(root, "workspace", adapter); err != nil {
		t.Fatal(err)
	}
	if _, err := contexts.RegisterHost(root, "workspace", adapter); err == nil || err.Error() != `typert: host-context provider "workspace" is already registered` {
		t.Fatalf("got %v", err)
	}
	if _, ok := contexts.GetHost("workspace"); !ok {
		t.Fatal("GetHost")
	}

	resources := typert.Resources()
	if _, err := resources.Register(root, "global", protocol.ResourceDeclaration{Field: "x"}); err == nil || err.Error() != `typert: resource kind "global" is reserved for the built-in global resource` {
		t.Fatalf("got %v", err)
	}
	if _, err := resources.Register(root, "session", protocol.ResourceDeclaration{}); err == nil || err.Error() != `typert: resource kind "session" declares neither a field nor a resolve function` {
		t.Fatalf("got %v", err)
	}
	if _, err := resources.Register(root, "session", protocol.ResourceDeclaration{Field: "sessionId"}); err != nil {
		t.Fatal(err)
	}
	if entries := resources.Entries(); len(entries) != 1 || entries[0].Kind != "session" || entries[0].Field != "sessionId" {
		t.Fatalf("%+v", entries)
	}
}

func TestObserverPanicIsContained(t *testing.T) {
	root, typert := setup(t)
	var seen recorder
	if _, err := typert.Resources().Subscribe(root, func(protocol.RegistryChange) { panic("boom") }); err != nil {
		t.Fatal(err)
	}
	if _, err := typert.Resources().Subscribe(root, seen.listen); err != nil {
		t.Fatal(err)
	}
	if _, err := typert.Resources().Register(root, "k", protocol.ResourceDeclaration{Field: "k"}); err != nil {
		t.Fatal(err)
	}
	if len(seen.changes) != 1 {
		t.Fatal("later observers still run")
	}
}

func TestUnloadWithdraws(t *testing.T) {
	root, typert := setup(t)
	fiber, err := root.Plugin(ownerPlugin{typert}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if typert.Local().Get("z/m") == nil {
		t.Fatal("registered")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if typert.Local().Get("z/m") != nil {
		t.Fatal("withdrawn on unload")
	}
}

func TestDeclarations(t *testing.T) {
	if err := DeclareLookup(protocol.LookupDefinition{Key: "decl-test", Wire: "declId"}); err != nil {
		t.Fatal(err)
	}
	if definition, ok := LookupDeclaration("decl-test"); !ok || definition.Parameter != "decl-test" {
		t.Fatal("parameter defaults to key")
	}
	if err := DeclareLookup(protocol.LookupDefinition{Key: "decl-test", Wire: "other"}); err == nil {
		t.Fatal("changed declaration")
	}
	if err := DeclareContext(ContextDefinition{Key: "decl-ctx", Wire: "bad-wire"}); err == nil {
		t.Fatal("invalid wire")
	}
}

type ownerPlugin struct{ typert *TypertRegistry }

func (ownerPlugin) Name() string { return "owner" }

func (p ownerPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := p.typert.RegisterLocal(ctx, descriptor("o#z/m", "z", "m"))
	return err
}
