// Port of DSH packages/experimental/cua-bundle/tests/platform.spec.ts.
//
// DSH loads the exported patch directly into a Loader whose module importer is
// mocked (the macOS provider is absent from non-darwin installations) and
// asserts which rows were imported on each platform. Go mounts the same parsed
// rows through the real third_party/loader with a recording Lookup and the
// `process.platform` of each case, so the rows' `!!js` disabled expressions are
// evaluated by the production evaluator.

package cuabundle

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	computeruse "github.com/zeokeel/zeokeel/packages/computer-use/computer-use"
	"github.com/zeokeel/zeokeel/third_party/include"
	cordisloader "github.com/zeokeel/zeokeel/third_party/loader"

	// The bundle's rows resolve from the compiled-in registry.
	_ "github.com/zeokeel/zeokeel/packages/experimental/cua"
	_ "github.com/zeokeel/zeokeel/packages/experimental/cua-macos"
	_ "github.com/zeokeel/zeokeel/packages/experimental/cua-windows"
)

type stubPlugin struct{ name string }

func (p stubPlugin) Name() string                              { return p.name }
func (stubPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

// insertRows parses the embedded patch's single insert list.
func insertRows(t *testing.T) []cordisloader.EntryOptions {
	t.Helper()
	parsed, err := include.ParseEntryYAML(Patch)
	if err != nil {
		t.Fatal(err)
	}
	list, ok := parsed.([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("patch = %#v", parsed)
	}
	layer, _ := cordisloader.AsMap(list[0])
	inserts, ok := cordisloader.AsSlice(layer["insert"])
	if !ok {
		t.Fatalf("patch layer = %#v", layer)
	}
	rows := make([]cordisloader.EntryOptions, 0, len(inserts))
	for _, insert := range inserts {
		row, ok := cordisloader.AsMap(insert)
		if !ok {
			t.Fatalf("row = %#v", insert)
		}
		rows = append(rows, cordisloader.EntryOptions(row))
	}
	return rows
}

func TestLoadsTheExportedPatchDirectlyAndSelectsItsNativeProvider(t *testing.T) {
	for _, platform := range []string{"darwin", "win32", "linux"} {
		t.Run(platform, func(t *testing.T) {
			rows := insertRows(t)
			for _, id := range []string{"cua-macos", "cua-windows"} {
				index := slices.IndexFunc(rows, func(row cordisloader.EntryOptions) bool { return row["id"] == id })
				if index < 0 || rows[index]["name"] != "@deepseek-ai/dsh-"+id {
					t.Fatalf("row %s missing or misnamed: %v", id, rows)
				}
			}
			var mu sync.Mutex
			var imports []string
			ctx := cordis.Root()
			t.Cleanup(func() { _ = ctx.DisposeAll() })
			env := cordisloader.DefaultEnv()
			env.Platform = platform
			loader, _, err := cordisloader.Start(ctx, cordisloader.Options{Env: &env, Lookup: func(name string) (registry.Factory, bool) {
				mu.Lock()
				imports = append(imports, name)
				mu.Unlock()
				// The native provider is absent from this installation.
				if platform != "darwin" && name == "@deepseek-ai/dsh-cua-macos" {
					return nil, false
				}
				return func() cordis.Plugin { return stubPlugin{name: name} }, true
			}})
			if err != nil {
				t.Fatal(err)
			}
			if err := loader.Mount(rows); err != nil {
				t.Fatal(err)
			}
			ctx.WhenIdle()
			mu.Lock()
			defer mu.Unlock()
			for _, name := range []string{"@deepseek-ai/dsh-cua", "@deepseek-ai/dsh-computer-use"} {
				if !slices.Contains(imports, name) {
					t.Fatalf("%s was not imported: %v", name, imports)
				}
			}
			if got := slices.Contains(imports, "@deepseek-ai/dsh-cua-macos"); got != (platform == "darwin") {
				t.Fatalf("cua-macos imported = %v on %s: %v", got, platform, imports)
			}
			if got := slices.Contains(imports, "@deepseek-ai/dsh-cua-windows"); got != (platform == "win32") {
				t.Fatalf("cua-windows imported = %v on %s: %v", got, platform, imports)
			}
		})
	}
}

func TestRowsMatchThePatch(t *testing.T) {
	rows := insertRows(t)
	if len(rows) != len(Rows) {
		t.Fatalf("patch has %d rows, Go table has %d", len(rows), len(Rows))
	}
	for index, row := range rows {
		if Rows[index].ID != row["id"] || Rows[index].Name != row["name"] {
			t.Fatalf("row %d = %+v, patch %v", index, Rows[index], row)
		}
		env := cordisloader.DefaultEnv()
		for _, platform := range []string{"darwin", "win32", "linux"} {
			env.Platform = platform
			disabled := false
			if expr, ok := row["disabled"]; ok {
				value, err := cordisloader.Interpolate(&env, expr)
				if err != nil {
					t.Fatal(err)
				}
				disabled = value == true
			}
			want := Rows[index].Platform != "" && Rows[index].Platform != platform
			if disabled != want {
				t.Fatalf("row %s disabled=%v on %s", Rows[index].ID, disabled, platform)
			}
		}
	}
}

// TestPatchMatchesThePublishedPackage pins the embedded patch to the npm
// package when the published DSH packages are installed.
func TestPatchMatchesThePublishedPackage(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	path := filepath.Join(filepath.Dir(file), "..", "..", "..", "frontend", "node_modules", "@deepseek-ai",
		"dsh-cua-bundle", "cordis.patch.yml")
	published, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("published DSH packages are not installed at %s", path)
	}
	if string(published) != Patch {
		t.Fatal("embedded cordis.patch.yml differs from the published package")
	}
}

// TestEnabledRowsMountFromTheGoRegistry mounts the rows the patch enables on
// Linux through the production Loader and the compiled-in registry, and pins
// that every platform provider row (including the two disabled here) resolves
// to a Go implementation.
func TestEnabledRowsMountFromTheGoRegistry(t *testing.T) {
	rows := insertRows(t)
	env := cordisloader.DefaultEnv()
	env.Platform = "linux"
	enabled := []cordisloader.EntryOptions{}
	for _, row := range rows {
		name, _ := row["name"].(string)
		if _, ok := registry.Lookup(name); !ok {
			t.Fatalf("%s has no Go implementation", name)
		}
		disabled := false
		if expr, ok := row["disabled"]; ok {
			value, err := cordisloader.Interpolate(&env, expr)
			if err != nil {
				t.Fatal(err)
			}
			disabled = value == true
		}
		if !disabled {
			enabled = append(enabled, row)
		}
	}
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	loader, _, err := cordisloader.Start(ctx, cordisloader.Options{Env: &env})
	if err != nil {
		t.Fatal(err)
	}
	if err := loader.Mount(enabled); err != nil {
		t.Fatal(err)
	}
	ctx.WhenIdle()
	if _, ok := cordis.Get(ctx, computeruse.Key); !ok {
		t.Fatal("the computer-use provider registry did not activate")
	}
	if len(enabled) != 2 {
		t.Fatalf("enabled rows = %v", enabled)
	}
}
