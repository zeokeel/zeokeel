// Port of DSH packages/lsp/lsp/tests/lsp.spec.ts.

package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

type fakeProvider struct {
	id          string
	mapping     map[string]string
	result      LspQueryResult
	seen        []LspProviderQuery
	seenSignals []context.Context
}

func (p *fakeProvider) ID() LspProviderId                      { return LspProviderId(p.id) }
func (p *fakeProvider) ExtensionToLanguage() map[string]string { return p.mapping }
func (p *fakeProvider) Query(signal context.Context, request LspProviderQuery) (LspQueryResult, error) {
	p.seen = append(p.seen, request)
	p.seenSignals = append(p.seenSignals, signal)
	return p.result, nil
}

var emptyLocations = LocationsResult(nil, "file:///ws")

func makeProvider(id string, mapping map[string]string, result ...LspQueryResult) *fakeProvider {
	r := emptyLocations
	if len(result) > 0 {
		r = result[0]
	}
	return &fakeProvider{id: id, mapping: mapping, result: r}
}

func mountLsp(t *testing.T) (cordis.Context, *Lsp) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	l, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("lsp not provided")
	}
	return root, l
}

func query(filePath string, operation ...LspOperation) LspQueryRequest {
	op := GoToDefinition
	if len(operation) > 0 {
		op = operation[0]
	}
	return LspQueryRequest{Operation: op, FilePath: filePath, WorkspaceRoot: "/ws"}
}

func code(err error) string {
	var e *LspError
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func mustCode(t *testing.T, err error, want string) {
	t.Helper()
	if got := code(err); got != want {
		t.Fatalf("code %q (%v), want %q", got, err, want)
	}
}

func mustRegister(t *testing.T, ctx cordis.Context, l *Lsp, p LspProvider) func() {
	t.Helper()
	dispose, err := l.RegisterProvider(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	return dispose
}

func TestFinalExtension(t *testing.T) {
	for in, want := range map[string]string{
		"src/Foo.TS": ".ts", "a/b/foo.d.ts": ".ts", `C:\proj\Main.CS`: ".cs",
		"Makefile": "", ".bashrc": "", "dir.d/file": "",
	} {
		if got := FinalExtension(in); got != want {
			t.Errorf("%s: %q want %q", in, got, want)
		}
	}
}

func TestRegistersAProviderAndRoutesAQueryThenReleasesOnDispose(t *testing.T) {
	ctx, l := mountLsp(t)
	p := makeProvider("ts", map[string]string{".ts": "typescript"})
	dispose := mustRegister(t, ctx, l, p)
	got, err := l.Query(nil, query("a.ts"))
	if err != nil || !reflect.DeepEqual(got, emptyLocations) {
		t.Fatal(got, err)
	}
	if p.seen[0].FilePath != "a.ts" || p.seen[0].LanguageId != "typescript" {
		t.Fatal(p.seen[0])
	}
	dispose()
	_, err = l.Query(nil, query("a.ts"))
	mustCode(t, err, "LSP_UNAVAILABLE")
}

func TestNormalizesExtensionKeys(t *testing.T) {
	ctx, l := mountLsp(t)
	p := makeProvider("ts", map[string]string{"TS": "typescript"})
	mustRegister(t, ctx, l, p)
	if _, err := l.Query(nil, query("a.ts")); err != nil {
		t.Fatal(err)
	}
	if p.seen[0].LanguageId != "typescript" {
		t.Fatal(p.seen[0])
	}
}

func TestRejectsInvalidProviders(t *testing.T) {
	for name, p := range map[string]*fakeProvider{
		"empty id":       makeProvider("  ", map[string]string{".ts": "typescript"}),
		"no extensions":  makeProvider("ts", map[string]string{}),
		"invalid ext":    makeProvider("ts", map[string]string{".tar.gz": "archive"}),
		"empty language": makeProvider("ts", map[string]string{".ts": "  "}),
		"mapped twice":   makeProvider("ts", map[string]string{".ts": "typescript", "TS": "ts2"}),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, l := mountLsp(t)
			_, err := l.RegisterProvider(ctx, p)
			mustCode(t, err, "LSP_INVALID_PROVIDER")
		})
	}
}

func TestRejectsConflicts(t *testing.T) {
	ctx, l := mountLsp(t)
	mustRegister(t, ctx, l, makeProvider("ts", map[string]string{".ts": "typescript"}))
	_, err := l.RegisterProvider(ctx, makeProvider("ts", map[string]string{".tsx": "typescriptreact"}))
	mustCode(t, err, "LSP_CONFLICT")
	_, err = l.RegisterProvider(ctx, makeProvider("other", map[string]string{".ts": "other-lang"}))
	mustCode(t, err, "LSP_CONFLICT")
	// Atomic reservation: `.py` is free but `.ts` conflicts.
	_, err = l.RegisterProvider(ctx, makeProvider("py-ts", map[string]string{".py": "python", ".ts": "x"}))
	mustCode(t, err, "LSP_CONFLICT")
	_, err = l.Query(nil, query("a.py"))
	mustCode(t, err, "LSP_UNAVAILABLE")
}

func TestReleasesEveryExtensionAndTheIdTogether(t *testing.T) {
	ctx, l := mountLsp(t)
	dispose := mustRegister(t, ctx, l, makeProvider("multi", map[string]string{".ts": "typescript", ".tsx": "typescriptreact"}))
	dispose()
	for _, f := range []string{"a.ts", "a.tsx"} {
		_, err := l.Query(nil, query(f))
		mustCode(t, err, "LSP_UNAVAILABLE")
	}
	mustRegister(t, ctx, l, makeProvider("multi", map[string]string{".ts": "typescript"}))
}

func TestSelectionIsOrderIndependentAndForwardsTheSignal(t *testing.T) {
	ctx, l := mountLsp(t)
	hover := HoverResult(&LspHover{Contents: "x"})
	ts := makeProvider("ts", map[string]string{".ts": "typescript"}, hover)
	mustRegister(t, ctx, l, ts)
	mustRegister(t, ctx, l, makeProvider("py", map[string]string{".py": "python"}))
	if got, _ := l.Query(nil, query("a.py")); !reflect.DeepEqual(got, emptyLocations) {
		t.Fatal(got)
	}
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	if got, _ := l.Query(signal, query("a.ts", Hover)); !reflect.DeepEqual(got, hover) {
		t.Fatal(got)
	}
	if ts.seenSignals[0] != signal {
		t.Fatal("signal not forwarded")
	}
}

type contributor struct{}

func (contributor) Name() string     { return "contributor" }
func (contributor) Inject() []string { return []string{ServiceName} }
func (contributor) Activate(ctx cordis.Context, _ cordis.Value) error {
	l, _ := cordis.Get(ctx, Key)
	_, err := l.RegisterProvider(ctx, makeProvider("ts", map[string]string{".ts": "typescript"}))
	return err
}

func TestDisposesProviderRegistrationsWithTheContributingFiber(t *testing.T) {
	ctx, l := mountLsp(t)
	fiber, err := ctx.Plugin(contributor{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Query(nil, query("a.ts")); err != nil {
		t.Fatal(err)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	_, err = l.Query(nil, query("a.ts"))
	mustCode(t, err, "LSP_UNAVAILABLE")
}

func TestLspErrorAndResultShapes(t *testing.T) {
	if NewLspError("m", "LSP_UNAVAILABLE", nil).Code != "LSP_UNAVAILABLE" {
		t.Fatal("code")
	}
	if NewLspProviderId("ts") != "ts" {
		t.Fatal("brand")
	}
	for value, want := range map[*LspQueryResult]string{
		&emptyLocations: `{"kind":"locations","locations":[],"resolvedWorkspaceUri":"file:///ws"}`,
		{Kind: "hover"}: `{"kind":"hover","hover":null}`,
	} {
		data, _ := json.Marshal(*value)
		if string(data) != want {
			t.Fatal(string(data))
		}
	}
}
