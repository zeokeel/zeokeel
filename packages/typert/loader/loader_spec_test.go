// Spec cases of DSH packages/typert/loader/tests/loader.spec.ts that remain
// meaningful for the compile-time contribution table: explicit packages,
// subpath rows, import failures, steady-state containment and the manifest
// validation matrix.

package loader

import (
	"errors"
	"strings"
	"testing"
	"time"

	internal "github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
	cordisloader "github.com/zeokeel/zeokeel/third_party/loader"
)

func init() {
	Contribute("@tl/panics", func() (registry.Contribution, error) { panic("manifest factory exploded") })
	Contribute("@tl/import-fails", func() (registry.Contribution, error) {
		return registry.Contribution{}, errors.New("boom")
	})
}

func TestExplicitPackageRegistersWithoutAnEntryAndWithdrawsWithTheLoader(t *testing.T) {
	_, l, typert := start(t,
		cordisloader.EntryOptions{"name": registry.PackageName},
		cordisloader.EntryOptions{"id": "typert-loader", "name": PackageName, "config": map[string]any{"packages": []any{"@tl/feature"}}},
	)
	eventually(t, "explicit package registered", func() bool { _, ok := typert.GetPackage("@tl/feature", ""); return ok })
	if typert.Local().Get("tl-feature/m") == nil {
		t.Fatal("its invocations register too")
	}
	// Removing the typert-loader row withdraws everything it registered.
	if err := l.Remove("typert-loader"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "explicit package withdrawn", func() bool { _, ok := typert.GetPackage("@tl/feature", ""); return !ok })
	if typert.Local().Get("tl-feature/m") != nil {
		t.Fatal("invocations withdrawn")
	}
}

func TestSubpathEntriesAreNeverContributors(t *testing.T) {
	_, _, typert := start(t,
		cordisloader.EntryOptions{"name": registry.PackageName},
		cordisloader.EntryOptions{"id": "subpath", "name": "@tl/feature/sub"},
		cordisloader.EntryOptions{"name": PackageName},
	)
	time.Sleep(50 * time.Millisecond)
	if _, ok := typert.GetPackage("@tl/feature", ""); ok {
		t.Fatal("a subpath row does not register its package")
	}
	// A configured subpath cannot resolve from the config tree and fails loudly.
	_, l2, _ := start(t,
		cordisloader.EntryOptions{"name": registry.PackageName},
		cordisloader.EntryOptions{"name": PackageName, "config": map[string]any{"packages": []any{"@tl/feature/sub"}}},
	)
	for _, candidate := range l2.Entries() {
		if candidate.Name() != PackageName {
			continue
		}
		if candidate.Fiber().Error() == nil {
			t.Fatal("configured subpath fails activation")
		}
		if text := candidate.Fiber().ErrorDetail().Error(); !strings.Contains(text, `configured package "@tl/feature/sub" cannot be resolved from the config tree`) {
			t.Fatalf("got %v", text)
		}
	}
}

func TestImportFailuresNameThePackage(t *testing.T) {
	_, l, _ := start(t,
		cordisloader.EntryOptions{"name": registry.PackageName},
		cordisloader.EntryOptions{"name": PackageName, "config": map[string]any{"packages": []any{"@tl/import-fails"}}},
	)
	for _, candidate := range l.Entries() {
		if candidate.Name() != PackageName {
			continue
		}
		if candidate.Fiber().Error() == nil {
			t.Fatal("activation fails")
		}
		want := `typert-loader: @tl/import-fails exports "./typert" but importing it failed: boom`
		if text := candidate.Fiber().ErrorDetail().Error(); !strings.HasSuffix(text, want) {
			t.Fatalf("got\n%v", text)
		}
	}
}

func TestSteadyStateFailuresAreContainedAndNormalized(t *testing.T) {
	_, l, typert := start(t,
		cordisloader.EntryOptions{"name": registry.PackageName},
		cordisloader.EntryOptions{"name": "@tl/plain"},
		cordisloader.EntryOptions{"name": PackageName},
	)
	// A panic from a manifest factory becomes an error, not a crash; the
	// failure is logged per package and later entries still register.
	if _, err := l.Create(cordisloader.EntryOptions{"id": "panics", "name": "@tl/panics"}, "", -1); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Create(cordisloader.EntryOptions{"id": "late", "name": "@tl/late"}, "", -1); err != nil {
		t.Fatal(err)
	}
	eventually(t, "later contributor registers", func() bool { _, ok := typert.GetPackage("@tl/late", ""); return ok })
	if _, ok := typert.GetPackage("@tl/panics", ""); ok {
		t.Fatal("a broken contributor registers nothing")
	}
}

func TestManifestValidationMatrix(t *testing.T) {
	base := func() registry.Contribution {
		contribution, _ := manifest("@tl/x")()
		return contribution
	}
	strict := func(symbol string) protocol.Codec {
		return protocol.Codec{Mode: protocol.CodecStrict, TypeSymbol: symbol, Create: func() protocol.Schema {
			return protocol.SchemaFunc(func(value any) (any, error) { return value, nil })
		}}
	}
	cases := map[string]struct {
		mutate func(*registry.Contribution)
		want   string
	}{
		"empty id":       {func(c *registry.Contribution) { c.Invocations[0].ID = "" }, `typert-loader: @tl/x invocation has a missing or empty id`},
		"empty service":  {func(c *registry.Contribution) { c.Invocations[0].Service = "" }, `typert-loader: @tl/x invocation has a missing or empty service`},
		"bogus mode":     {func(c *registry.Contribution) { c.Invocations[0].Mode = "duplex" }, `typert-loader: @tl/x invocation "@tl/x#ns/m" mode must be "stream" when present`},
		"bogus receiver": {func(c *registry.Contribution) { c.Invocations[0].Invocation.Kind = "scoped" }, `typert-loader: @tl/x invocation "@tl/x#ns/m" receiver kind must be "direct" or "context"`},
		"context receiver wire": {func(c *registry.Contribution) {
			c.Invocations[0].Invocation = protocol.InvocationReceiver{Kind: protocol.ReceiverContext, Wire: "agentId", Codec: strict("void")}
		}, `typert-loader: @tl/x invocation "@tl/x#ns/m" Context receiver has a missing or empty context`},
		"repeated wire": {func(c *registry.Contribution) {
			c.Invocations[0].Parameters = []protocol.InvocationParameterDescriptor{{Name: "a", Wire: "w", Source: protocol.SourceJSON, Codec: strict("t")}, {Name: "b", Wire: "w", Source: protocol.SourceJSON, Codec: strict("t")}}
		}, `typert-loader: @tl/x invocation "@tl/x#ns/m" repeats wire field "w"`},
		"lookup without key": {func(c *registry.Contribution) {
			c.Invocations[0].Parameters = []protocol.InvocationParameterDescriptor{{Name: "a", Wire: "w", Source: protocol.SourceLookup, Codec: strict("t")}}
		}, `typert-loader: @tl/x invocation "@tl/x#ns/m" lookup parameter has a missing or empty lookup`},
		"json with lookup": {func(c *registry.Contribution) {
			c.Invocations[0].Parameters = []protocol.InvocationParameterDescriptor{{Name: "a", Wire: "w", Source: protocol.SourceJSON, Lookup: "l", Codec: strict("t")}}
		}, `typert-loader: @tl/x invocation "@tl/x#ns/m" JSON parameter declares a lookup`},
		"bogus source": {func(c *registry.Contribution) {
			c.Invocations[0].Parameters = []protocol.InvocationParameterDescriptor{{Name: "a", Wire: "w", Source: "body", Codec: strict("t")}}
		}, `typert-loader: @tl/x invocation "@tl/x#ns/m" parameter source must be "json" or "lookup"`},
		"weak parameter codec": {func(c *registry.Contribution) {
			c.Invocations[0].Parameters = []protocol.InvocationParameterDescriptor{{Name: "a", Wire: "w", Source: protocol.SourceJSON, Codec: protocol.Codec{Mode: protocol.CodecSrcJSON}}}
		}, `typert-loader: @tl/x invocation "@tl/x#ns/m" parameter codec must use a strict codec`},
		"codec without symbol": {func(c *registry.Contribution) {
			c.Invocations[0].Result = protocol.Codec{Mode: protocol.CodecStrict, Create: strict("t").Create}
		}, `typert-loader: @tl/x invocation "@tl/x#ns/m" result codec has a missing or empty typeSymbol`},
		"codec without factory": {func(c *registry.Contribution) {
			c.Invocations[0].Result = protocol.Codec{Mode: protocol.CodecStrict, TypeSymbol: "t"}
		}, `typert-loader: @tl/x invocation "@tl/x#ns/m" result codec has no create() factory`},
		"bogus cancellation": {func(c *registry.Contribution) {
			c.Invocations[0].Cancellation = &protocol.InvocationCancellation{Parameter: "abort"}
		}, `typert-loader: @tl/x invocation "@tl/x#ns/m" cancellation parameter must be "signal"`},
		"scope without lookup": {func(c *registry.Contribution) {
			c.Invocations[0].Scope = &protocol.InvocationScope{Context: "agent", Wire: "agentId"}
		}, `typert-loader: @tl/x invocation "@tl/x#ns/m" scope wire "agentId" must select its only lookup parameter`},
		"negated source location": {func(c *registry.Contribution) {
			c.Invocations[0].SourceLocation = &protocol.InvocationSourceLocation{File: "x.ts", Line: 0, Column: 1}
		}, `typert-loader: @tl/x invocation "@tl/x#ns/m" sourceLocation.line must be a positive integer`},
		"missing location file": {func(c *registry.Contribution) {
			c.Invocations[0].SourceLocation = &protocol.InvocationSourceLocation{Line: 1, Column: 1}
		}, `typert-loader: @tl/x invocation "@tl/x#ns/m" sourceLocation has a missing or empty file`},
		"empty schema name":       {func(c *registry.Contribution) { c.Schemas = []registry.SchemaFactory{{}} }, `typert-loader: @tl/x schema has a missing or empty name`},
		"schema without factory":  {func(c *registry.Contribution) { c.Schemas = []registry.SchemaFactory{{Name: "S"}} }, `typert-loader: @tl/x TYPERT schema "S" has no create() factory`},
		"service without key":     {func(c *registry.Contribution) { c.Model.Services[0].Key = "" }, `typert-loader: @tl/x service has a missing or empty key`},
		"event without signature": {func(c *registry.Contribution) { c.Model.Events = []registry.EventModel{{Name: "e"}} }, `typert-loader: @tl/x event "e" has a missing or empty signature`},
		"object without type": {func(c *registry.Contribution) {
			c.Model.Objects = []registry.ObjectModel{{Name: "o", ExportName: "O", Types: []registry.TypeModel{{Name: "T"}}}}
		}, `typert-loader: @tl/x object "o" type has a missing or empty declaration`},
	}
	for name, testCase := range cases {
		contribution := base()
		testCase.mutate(&contribution)
		_, err := ValidateTypertManifest("@tl/x", &contribution)
		if err == nil || err.Error() != testCase.want {
			t.Errorf("%s: want %q, got %v", name, testCase.want, err)
		}
	}
	// A well-formed manifest passes with a scoped Context receiver.
	scoped := base()
	scoped.Invocations[0].Scope = nil
	scoped.Invocations[0].Invocation = protocol.InvocationReceiver{Kind: protocol.ReceiverContext, Context: "agent", Wire: "agentId", Codec: strict("void")}
	if _, err := ValidateTypertManifest("@tl/x", &scoped); err != nil {
		t.Fatalf("scoped receiver: %v", err)
	}
	// The manifest is owned by the package that exports it.
	owned := base()
	owned.Package = "@tl/other"
	if _, err := ValidateTypertManifest("@tl/x", &owned); err == nil || !strings.Contains(err.Error(), "must be owned by the package that exports it") {
		t.Fatalf("ownership: %v", err)
	}
	if _, err := ValidateTypertManifest("@tl/x", nil); err == nil || err.Error() != `typert-loader: @tl/x exports "./typert" but its module has no TYPERT manifest object` {
		t.Fatalf("nil manifest: %v", err)
	}
}

func TestContributeRejectsDuplicates(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("a second contribution panics")
		}
	}()
	Contribute("@tl/feature", manifest("@tl/feature"))
}

var _ = internal.Lookup
