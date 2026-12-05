// Spec cases of DSH packages/typert/registry/tests/typert.spec.ts not covered
// by registry_test.go: contribution/schema identity, atomic batches, scope
// validation, provider stores and the invocation validation matrix.

package registry

import (
	"context"
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

func schemaContribution(name string, create func() protocol.Schema) Contribution {
	return Contribution{
		Package: "@x/tools",
		Face:    FaceHost,
		Schemas: []SchemaFactory{{Name: name, Create: create}},
		Model: PackageModel{Services: []ServiceModel{{
			Key: "tools", ExportName: "ToolRuntime", Summary: "Tool registry and execution pipeline.",
			Members: []MemberModel{{Kind: "method", Name: "register", Signature: "register(definition): () => void"}},
		}}},
	}
}

func stringSchema(value any) (any, error) { return value, nil }

func TestSchemasAndPackages(t *testing.T) {
	root, typert := setup(t)
	creates := 0
	create := func() protocol.Schema {
		creates++
		return protocol.SchemaFunc(stringSchema)
	}
	dispose, err := typert.Register(root, schemaContribution("ToolInput", create))
	if err != nil {
		t.Fatal(err)
	}
	if creates != 0 {
		t.Fatal("schemas materialize lazily")
	}
	if TypertKey("@x/tools", "ToolInput") != "@x/tools#ToolInput" || TypertPackageKey("@x/tools", FaceHost) != "@x/tools#host" {
		t.Fatal("keys")
	}
	record, ok := typert.Get("@x/tools#ToolInput")
	if !ok || record.Name != "ToolInput" || record.Package != "@x/tools" || record.Face != FaceHost || record.Key != "@x/tools#ToolInput" || creates != 1 {
		t.Fatalf("%+v %v", record, creates)
	}
	if _, again := typert.Get("@x/tools#ToolInput"); again != ok || creates != 1 {
		t.Fatal("one materialization")
	}
	if pkg, ok := typert.GetPackage("@x/tools", FaceHost); !ok || pkg.Key != "@x/tools#host" || len(pkg.Model.Services) != 1 || pkg.Model.Services[0].Key != "tools" {
		t.Fatalf("%+v", pkg)
	}
	if len(typert.List(Filter{})) != 1 || len(typert.ListPackages(Filter{Face: FaceHost})) != 1 ||
		len(typert.List(Filter{Package: "@x/absent"})) != 0 || len(typert.List(Filter{Face: FaceClient})) != 0 {
		t.Fatal("filters")
	}
	dispose()
	if _, ok := typert.Get("@x/tools#ToolInput"); ok {
		t.Fatal("withdrawn")
	}
	if _, ok := typert.GetPackage("@x/tools", FaceHost); ok || len(typert.ListPackages(Filter{})) != 0 {
		t.Fatal("package withdrawn")
	}
}

func TestContributionRejections(t *testing.T) {
	root, typert := setup(t)
	if _, err := typert.Register(root, schemaContribution("ToolInput", func() protocol.Schema { return protocol.SchemaFunc(stringSchema) })); err != nil {
		t.Fatal(err)
	}
	// A duplicate package face rejects before any schema commits.
	if _, err := typert.Register(root, schemaContribution("ToolInput", func() protocol.Schema { return protocol.SchemaFunc(stringSchema) })); err == nil || !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("got %v", err)
	}
	if record, ok := typert.Get("@x/tools#ToolInput"); !ok || record.Schema == nil {
		t.Fatal("the first contribution survives")
	}
	// A duplicate schema inside one batch rejects the whole batch.
	duplicate := Contribution{Package: "@x/duplicate", Face: FaceHost, Schemas: []SchemaFactory{
		{Name: "Same", Create: func() protocol.Schema { return protocol.SchemaFunc(stringSchema) }},
		{Name: "Same", Create: func() protocol.Schema { return protocol.SchemaFunc(stringSchema) }},
	}}
	if _, err := typert.Register(root, duplicate); err == nil || err.Error() != `typert: schema "@x/duplicate#Same" is already registered` {
		t.Fatalf("got %v", err)
	}
	if _, ok := typert.GetPackage("@x/duplicate", FaceHost); ok {
		t.Fatal("partial commit")
	}
	// Malformed identities are refused.
	for want, contribution := range map[string]Contribution{
		`typert: invalid package name "" — must be nonempty and must not contain "#"`:            {},
		`typert: invalid package name "bad#package" — must be nonempty and must not contain "#"`: {Package: "bad#package", Face: FaceHost},
		`typert: invalid face "worker" — expected "host" or "client"`:                            {Package: "@x/face", Face: "worker"},
	} {
		contribution := contribution
		if _, err := typert.Register(root, contribution); err == nil || err.Error() != want {
			t.Errorf("want %s, got %v", want, err)
		}
	}
	badSchema := Contribution{Package: "@x/schema-name", Face: FaceHost, Schemas: []SchemaFactory{{Name: "bad#name", Create: func() protocol.Schema { return protocol.SchemaFunc(stringSchema) }}}}
	if _, err := typert.Register(root, badSchema); err == nil || err.Error() != `typert: invalid schema name "bad#name" — must be nonempty and must not contain "#"` {
		t.Fatalf("got %v", err)
	}
	noFactory := Contribution{Package: "@x/no-factory", Face: FaceHost, Schemas: []SchemaFactory{{Name: "Value"}}}
	if _, err := typert.Register(root, noFactory); err == nil || err.Error() != `typert: schema "Value" has no create() factory` {
		t.Fatalf("got %v", err)
	}
}

func TestResolveAndJSONSchema(t *testing.T) {
	root, typert := setup(t)
	projector := schemaProjector{document: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}}}
	if _, err := typert.Register(root, schemaContribution("ToolInput", func() protocol.Schema { return &projector })); err != nil {
		t.Fatal(err)
	}
	if record, err := typert.Resolve("@x/tools#ToolInput"); err != nil || record.Name != "ToolInput" {
		t.Fatalf("%+v %v", record, err)
	}
	if _, err := typert.Resolve("@x/tools#Missing"); err == nil || err.Error() != `typert: cannot resolve "@x/tools#Missing" — package "@x/tools" is registered but contributes no schema named "Missing"` {
		t.Fatalf("got %v", err)
	}
	if _, err := typert.Resolve("@x/absent#Value"); err == nil || err.Error() != `typert: cannot resolve "@x/absent#Value" — package "@x/absent" has no registered contribution` {
		t.Fatalf("got %v", err)
	}
	if _, err := typert.Resolve("invalid"); err == nil || err.Error() != `typert: invalid schema key "invalid" — expected "<package>#<name>"` {
		t.Fatalf("got %v", err)
	}
	first, err := typert.ToJSONSchema("@x/tools#ToolInput")
	if err != nil || projector.projections != 1 {
		t.Fatalf("%v %v", first, err)
	}
	second, err := typert.ToJSONSchema("@x/tools#ToolInput")
	if err != nil || projector.projections != 2 {
		t.Fatal("projection is computed per call (DSH: no cache)")
	}
	second["type"] = "changed"
	if first["type"] != "object" {
		t.Fatal("fresh documents")
	}
	if _, err := typert.ToJSONSchema("@x/tools#Missing"); !errors.Is(err, ErrNoJSONSchema) && err == nil {
		t.Fatal("missing schema")
	}
	plain := Contribution{Package: "@x/plain", Face: FaceHost, Schemas: []SchemaFactory{{Name: "Value", Create: func() protocol.Schema { return protocol.SchemaFunc(stringSchema) }}}}
	if _, err := typert.Register(root, plain); err != nil {
		t.Fatal(err)
	}
	if _, err := typert.ToJSONSchema("@x/plain#Value"); !errors.Is(err, ErrNoJSONSchema) {
		t.Fatalf("got %v", err)
	}
}

type schemaProjector struct {
	document    map[string]any
	projections int
}

func (p *schemaProjector) Parse(value any) (any, error) { return value, nil }

func (p *schemaProjector) JSONSchema() (map[string]any, error) {
	p.projections++
	return map[string]any{"type": p.document["type"], "properties": p.document["properties"]}, nil
}

func TestLocalInvocationsWithReflection(t *testing.T) {
	root, typert := setup(t)
	contribution := schemaContribution("ToolInput", func() protocol.Schema { return protocol.SchemaFunc(stringSchema) })
	contribution.Invocations = []*protocol.InvocationDescriptor{descriptor("o#goals/create", "goals", "create")}
	var seen recorder
	if _, err := typert.Local().Subscribe(root, seen.listen); err != nil {
		t.Fatal(err)
	}
	if typert.Local().HasSeen("goals/create") {
		t.Fatal("not seen yet")
	}
	dispose, err := typert.Register(root, contribution)
	if err != nil {
		t.Fatal(err)
	}
	if typert.Local().Get("goals/create") == nil || !typert.Local().HasSeen("goals/create") || len(typert.Local().List()) != 1 {
		t.Fatal("registered atomically with reflection")
	}
	if len(seen.changes) != 1 || seen.changes[0] != (protocol.RegistryChange{Kind: "local", Key: "goals/create"}) {
		t.Fatalf("%v", seen.changes)
	}
	dispose()
	if len(typert.Local().List()) != 0 || !typert.Local().HasSeen("goals/create") {
		t.Fatal("withdrawn but still seen")
	}
	if _, ok := typert.GetPackage("@x/tools", FaceHost); ok {
		t.Fatal("package withdrawn")
	}
	if len(seen.changes) != 2 {
		t.Fatalf("%v", seen.changes)
	}
}

func TestDuplicateInvocationsAcrossStores(t *testing.T) {
	root, typert := setup(t)
	if _, err := typert.RegisterLocal(root, descriptor("@x/local#goals/create", "goals", "create")); err != nil {
		t.Fatal(err)
	}
	duplicateEndpoint := protocol.RemoteContribution{Package: "@x/batch", Descriptors: []*protocol.InvocationDescriptor{
		descriptor("@x/remote#first", "goals", "create"), descriptor("@x/remote#second", "goals", "create"),
	}}
	if _, err := typert.Remotes().Register(root, duplicateEndpoint); err == nil || err.Error() != `typert: remote endpoint "goals/create" is already registered` {
		t.Fatalf("got %v", err)
	}
	duplicateID := protocol.RemoteContribution{Package: "@x/ids", Descriptors: []*protocol.InvocationDescriptor{
		descriptor("@x/remote#same", "goals", "one"), descriptor("@x/remote#same", "goals", "two"),
	}}
	if _, err := typert.Remotes().Register(root, duplicateID); err == nil || err.Error() != `typert: remote invocation id "@x/remote#same" is already registered` {
		t.Fatalf("got %v", err)
	}
	if len(typert.Remotes().List()) != 0 {
		t.Fatal("failed batches commit nothing")
	}
}

func TestScopeValidation(t *testing.T) {
	root, typert := setup(t)
	scoped := protocol.InvocationDescriptor{
		ID: "@x/scoped#goals/create", Service: "goals", Namespace: "goals", Method: "create",
		Invocation: protocol.InvocationReceiver{Kind: protocol.ReceiverDirect},
		Scope:      &protocol.InvocationScope{Context: "agent", Wire: "agentId"},
		Parameters: []protocol.InvocationParameterDescriptor{
			{Name: "agent", Wire: "agentId", Source: protocol.SourceLookup, Lookup: "agent", Codec: srcJSON},
			{Name: "request", Wire: "request", Source: protocol.SourceJSON, Codec: srcJSON},
		},
		Result: srcJSON,
	}
	dispose, err := typert.Remotes().Register(root, protocol.RemoteContribution{Package: "@x/scoped", Descriptors: []*protocol.InvocationDescriptor{&scoped}})
	if err != nil {
		t.Fatal(err)
	}
	dispose()

	contextReceiver := scoped
	contextReceiver.Invocation = protocol.InvocationReceiver{Kind: protocol.ReceiverContext, Context: "agent", Wire: "scopeId", Codec: srcJSON}
	wrongWire := scoped
	wrongWire.Scope = &protocol.InvocationScope{Context: "agent", Wire: "missingId"}
	twoLookups := scoped
	twoLookups.Parameters = append(append([]protocol.InvocationParameterDescriptor(nil), scoped.Parameters...),
		protocol.InvocationParameterDescriptor{Name: "other", Wire: "otherId", Source: protocol.SourceLookup, Lookup: "agent", Codec: srcJSON})
	wrongContext := scoped
	wrongContext.Scope = &protocol.InvocationScope{Context: "other", Wire: "agentId"}
	for index, candidate := range []*protocol.InvocationDescriptor{&contextReceiver, &wrongWire, &twoLookups, &wrongContext} {
		if _, err := typert.Remotes().Register(root, protocol.RemoteContribution{
			Package: "@x/rejected-" + string(rune('0'+index)), Descriptors: []*protocol.InvocationDescriptor{candidate},
		}); err == nil {
			t.Fatalf("case %d accepted", index)
		}
	}
	if len(typert.Remotes().List()) != 0 {
		t.Fatal("rejected registrations commit nothing")
	}
}

func TestLookupProviderDefinitionsAndResolvers(t *testing.T) {
	root, typert := setup(t)
	lookups := typert.Lookups()
	configured := "configured"
	disposeResolver, err := lookups.Configure(root, "agent", func(_ context.Context, id any) (any, error) {
		if id == configured {
			return "configured-host", nil
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := lookups.Get("agent"); ok {
		t.Fatal("a resolver alone is no provider")
	}
	provider := protocol.LookupProvider{Parameter: "agent", Wire: "agentId", Resource: "agent",
		HostTypeSymbol: "@x/agent#Agent", WireTypeSymbol: "@x/session#SessionId",
		Resolve: func(context.Context, any) (any, error) { return "fallback-host", nil }}
	disposeProvider, err := lookups.Register(root, "agent", provider)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := lookups.Get("agent")
	if !ok || got.Resource != "agent" || got.Wire != "agentId" {
		t.Fatalf("%+v", got)
	}
	if value, _ := got.Resolve(context.Background(), configured); value != "configured-host" {
		t.Fatalf("configured resolver wins: %v", value)
	}
	if _, err := lookups.Configure(root, "agent", func(context.Context, any) (any, error) { return nil, nil }); err == nil || err.Error() != `typert: lookup "agent" resolver is already configured` {
		t.Fatalf("got %v", err)
	}
	definitions := lookups.Definitions()
	if len(definitions) != 1 || definitions[0] != (protocol.LookupDefinition{Key: "agent", Parameter: "agent", Wire: "agentId",
		HostTypeSymbol: "@x/agent#Agent", WireTypeSymbol: "@x/session#SessionId"}) {
		t.Fatalf("%+v", definitions)
	}
	disposeProvider()
	if _, ok := lookups.Get("agent"); ok || len(lookups.Keys()) != 0 || len(lookups.Definitions()) != 1 {
		t.Fatal("definitions outlive providers")
	}
	// A reloaded provider keeps using the configured resolver.
	disposeReloaded, err := lookups.Register(root, "agent", provider)
	if err != nil {
		t.Fatal(err)
	}
	disposeResolver()
	if got, _ := lookups.Get("agent"); func() any {
		value, _ := got.Resolve(context.Background(), configured)
		return value
	}() != "fallback-host" {
		t.Fatal("provider resolver returns after the configured one is withdrawn")
	}
	disposeReloaded()
	// A different wire declaration for the same key is refused for this lifetime.
	changed := provider
	changed.Wire = "agentKey"
	if _, err := lookups.Register(root, "agent", changed); err == nil || err.Error() != `typert: lookup "agent" changed its wire declaration during this registry lifetime` {
		t.Fatalf("got %v", err)
	}
	for index, mutate := range []func(*protocol.LookupProvider){
		func(p *protocol.LookupProvider) { p.Parameter = "session" },
		func(p *protocol.LookupProvider) { p.HostTypeSymbol = "@x/session#Session" },
		func(p *protocol.LookupProvider) { p.WireTypeSymbol = "@x/session#SessionId2" },
	} {
		candidate := provider
		mutate(&candidate)
		if _, err := lookups.Register(root, "agent", candidate); err == nil || !strings.Contains(err.Error(), "changed its wire declaration") {
			t.Fatalf("case %d: %v", index, err)
		}
	}
}

func TestContextProvidersAndNotifications(t *testing.T) {
	root, typert := setup(t)
	contexts := typert.Contexts()
	scoped := root.Extend()
	adapter := protocol.HostContextAdapter{Wire: "agentId", WireTypeSymbol: "@x/session#SessionId", Resource: "agent",
		Resolve: func(context.Context, any) (cordis.Context, bool, error) { return cordis.Context{}, false, nil }}
	disposeHost, err := contexts.RegisterHost(root, "agent", adapter)
	if err != nil {
		t.Fatal(err)
	}
	client := "client-adapter"
	if _, err := contexts.RegisterClient(root, "agent", client); err != nil {
		t.Fatal(err)
	}
	if _, ok := contexts.GetClient("agent"); !ok {
		t.Fatal("client adapter")
	}
	disposeResolver, err := contexts.ConfigureHost(root, "agent", func(context.Context, any) (cordis.Context, bool, error) { return scoped, true, nil })
	if err != nil {
		t.Fatal(err)
	}
	resolved, ok := contexts.GetHost("agent")
	if !ok || resolved.Wire != "agentId" || resolved.Resource != "agent" {
		t.Fatalf("%+v", resolved)
	}
	if got, found, _ := resolved.Resolve(context.Background(), "agent-1"); !found || got.Registry() != scoped.Registry() {
		t.Fatal("configured Host resolver wins")
	}
	// A resolver configured before its provider still applies.
	other := root.Extend()
	if _, err := contexts.RegisterHost(root, "workspace", protocol.HostContextAdapter{Wire: "workspaceId", WireTypeSymbol: "string"}); err != nil {
		t.Fatal(err)
	}
	if _, err := contexts.ConfigureHost(root, "workspace", func(context.Context, any) (cordis.Context, bool, error) { return other, true, nil }); err != nil {
		t.Fatal(err)
	}
	if got, found := contexts.GetHost("workspace"); !found || got.Resolve == nil {
		t.Fatal("late resolver")
	}
	disposeHost()
	disposeResolver()
	if _, ok := contexts.GetHost("agent"); ok {
		t.Fatal("host adapter withdrawn")
	}
}

func TestResourceDeclarations(t *testing.T) {
	root, typert := setup(t)
	resources := typert.Resources()
	var changes []protocol.RegistryChange
	if _, err := resources.Subscribe(root, func(change protocol.RegistryChange) { changes = append(changes, change) }); err != nil {
		t.Fatal(err)
	}
	resolve := func(protocol.ResourceResolveInput) (any, error) { return "fixture-id", nil }
	dispose, err := resources.Register(root, "fixture", protocol.ResourceDeclaration{Resolve: resolve})
	if err != nil {
		t.Fatal(err)
	}
	declaration, ok := resources.Get("fixture")
	if !ok || declaration.Resolve == nil || declaration.Field != "" {
		t.Fatalf("%+v", declaration)
	}
	if value, _ := declaration.Resolve(protocol.ResourceResolveInput{}); value != "fixture-id" {
		t.Fatal("resolve retained in get")
	}
	if entries := resources.Entries(); len(entries) != 1 || entries[0].Kind != "fixture" || entries[0].Resolve == nil {
		t.Fatalf("%+v", entries)
	}
	if _, err := resources.Register(root, "fixture", protocol.ResourceDeclaration{Resolve: resolve}); err == nil || err.Error() != `typert: resource kind "fixture" is already registered` {
		t.Fatalf("got %v", err)
	}
	if len(changes) != 1 || changes[0] != (protocol.RegistryChange{Kind: "resource", Key: "fixture"}) {
		t.Fatalf("%v", changes)
	}
	dispose()
	if _, ok := resources.Get("fixture"); ok || len(resources.Entries()) != 0 {
		t.Fatal("withdrawn")
	}
	if len(changes) != 2 {
		t.Fatalf("%v", changes)
	}
	// The reserved global kind is refused before any change is emitted.
	if _, err := resources.Register(root, "global", protocol.ResourceDeclaration{Field: "globalId"}); err == nil || err.Error() != `typert: resource kind "global" is reserved for the built-in global resource` {
		t.Fatalf("got %v", err)
	}
	if len(changes) != 2 {
		t.Fatal("no change for a refused kind")
	}
	if _, err := resources.Register(root, "bad#kind", protocol.ResourceDeclaration{Field: "id"}); err == nil {
		t.Fatal("invalid kind")
	}
	if _, err := resources.Register(root, "field", protocol.ResourceDeclaration{Field: "bad/name"}); err == nil || err.Error() != `typert: invalid resource field "bad/name" — must contain only RPC endpoint segment characters` {
		t.Fatalf("got %v", err)
	}
}

func TestInvocationBoundaryMatrix(t *testing.T) {
	root, typert := setup(t)
	codec := strict("Value")
	valid := protocol.InvocationDescriptor{
		ID: "@x/strict#r/m", Service: "r", Namespace: "r", Method: "m", Implementation: "realExport",
		Invocation:   protocol.InvocationReceiver{Kind: protocol.ReceiverDirect},
		Parameters:   []protocol.InvocationParameterDescriptor{{Name: "request", Wire: "request", Source: protocol.SourceJSON, Codec: codec}},
		Cancellation: &protocol.InvocationCancellation{Parameter: "signal"},
		Result:       codec,
	}
	dispose, err := typert.Remotes().Register(root, protocol.RemoteContribution{Package: "@x/strict", Descriptors: []*protocol.InvocationDescriptor{&valid}})
	if err != nil {
		t.Fatal(err)
	}
	dispose()
	stream := valid
	stream.ID, stream.Method, stream.Mode = "@x/stream#attach", "attach", protocol.ModeStream
	stream.Uplink = &protocol.InvocationUplink{Codec: codec}
	if dispose, err := typert.Remotes().Register(root, protocol.RemoteContribution{Package: "@x/stream", Descriptors: []*protocol.InvocationDescriptor{&stream}}); err != nil {
		t.Fatal(err)
	} else {
		dispose()
	}

	cases := map[string]*protocol.InvocationDescriptor{}
	with := func(mutate func(*protocol.InvocationDescriptor)) *protocol.InvocationDescriptor {
		candidate := valid
		candidate.Parameters = append([]protocol.InvocationParameterDescriptor(nil), valid.Parameters...)
		mutate(&candidate)
		return &candidate
	}
	cases[`typert: invalid invocation id — must be nonempty`] = with(func(d *protocol.InvocationDescriptor) { d.ID = "" })
	cases[`typert: invocation "@x/strict#r/m" mode must be "stream"`] = with(func(d *protocol.InvocationDescriptor) { d.Mode = "duplex" })
	cases[`typert: invalid @x/strict#r/m uplink type symbol — must be nonempty`] = with(func(d *protocol.InvocationDescriptor) {
		d.Mode = protocol.ModeStream
		d.Uplink = &protocol.InvocationUplink{Codec: protocol.Codec{Mode: protocol.CodecStrict, Create: codec.Create}}
	})
	cases[`typert: invalid invocation namespace "bad/name" — must contain only RPC endpoint segment characters`] = with(func(d *protocol.InvocationDescriptor) { d.Namespace = "bad/name" })
	cases[`typert: invalid invocation implementation method "bad/name" — must contain only RPC endpoint segment characters`] = with(func(d *protocol.InvocationDescriptor) { d.Implementation = "bad/name" })
	cases[`typert: invocation "@x/strict#r/m" cancellation parameter must be "signal"`] = with(func(d *protocol.InvocationDescriptor) {
		d.Cancellation = &protocol.InvocationCancellation{Parameter: "abort"}
	})
	cases[`typert: invocation "@x/strict#r/m" repeats wire field "request"`] = with(func(d *protocol.InvocationDescriptor) {
		d.Parameters = append(d.Parameters, protocol.InvocationParameterDescriptor{Name: "other", Wire: "request", Source: protocol.SourceJSON, Codec: srcJSON})
	})
	cases[`typert: invocation "@x/strict#r/m" lookup parameter "agent" has no lookup key`] = with(func(d *protocol.InvocationDescriptor) {
		d.Parameters = []protocol.InvocationParameterDescriptor{{Name: "agent", Wire: "agentId", Source: protocol.SourceLookup, Codec: srcJSON}}
	})
	cases[`typert: invocation "@x/strict#r/m" lookup parameter "agent" cannot accept undefined`] = with(func(d *protocol.InvocationDescriptor) {
		d.Parameters = []protocol.InvocationParameterDescriptor{{Name: "agent", Wire: "agentId", Source: protocol.SourceLookup, Lookup: "agent", AcceptsUndefined: true, Codec: srcJSON}}
	})
	cases[`typert: invocation "@x/strict#r/m" JSON parameter "request" declares a lookup key`] = with(func(d *protocol.InvocationDescriptor) {
		d.Parameters[0].Lookup = "agent"
	})
	contextRepeat := with(func(d *protocol.InvocationDescriptor) {
		d.Invocation = protocol.InvocationReceiver{Kind: protocol.ReceiverContext, Context: "agent", Wire: "request", Codec: srcJSON}
	})
	cases[`typert: invalid @x/strict#r/m result type symbol — must be nonempty`] = with(func(d *protocol.InvocationDescriptor) {
		d.Result = protocol.Codec{Mode: protocol.CodecStrict, Create: codec.Create}
	})
	cases[`typert: @x/strict#r/m result strict codec has no create() factory`] = with(func(d *protocol.InvocationDescriptor) {
		d.Result = protocol.Codec{Mode: protocol.CodecStrict, TypeSymbol: "Broken"}
	})
	for want, candidate := range cases {
		if _, err := typert.Remotes().Register(root, protocol.RemoteContribution{Package: "@x/malformed", Descriptors: []*protocol.InvocationDescriptor{candidate}}); err == nil || err.Error() != want {
			t.Errorf("want %s, got %v", want, err)
		}
	}
	// A Context receiver repeats the wire field of a business parameter.
	if _, err := typert.Remotes().Register(root, protocol.RemoteContribution{Package: "@x/malformed-context", Descriptors: []*protocol.InvocationDescriptor{contextRepeat}}); err == nil || err.Error() != `typert: invocation "@x/strict#r/m" repeats wire field "request"` {
		t.Errorf("context repeat: %v", err)
	}
	if len(typert.Remotes().List()) != 0 {
		t.Fatal("rejected registrations commit nothing")
	}

	// Provider boundaries.
	lookups := typert.Lookups()
	for want, attempt := range map[string]func() error{
		`typert: invalid lookup key "bad#key" — must be nonempty and must not contain "#"`: func() error {
			_, err := lookups.Register(root, "bad#key", protocol.LookupProvider{Parameter: "agent", Wire: "agentId"})
			return err
		},
		`typert: invalid lookup wire field "agent/id" — must contain only RPC endpoint segment characters`: func() error {
			_, err := lookups.Register(root, "fixture", protocol.LookupProvider{Parameter: "agent", Wire: "agent/id", HostTypeSymbol: "A", WireTypeSymbol: "B"})
			return err
		},
	} {
		if err := attempt(); err == nil || err.Error() != want {
			t.Errorf("want %s, got %v", want, err)
		}
	}
}
