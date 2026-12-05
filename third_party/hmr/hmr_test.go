package hmr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
	"github.com/zeokeel/zeokeel/third_party/timer"
)

func mount(t *testing.T, config cordis.Value) (cordis.Context, *Hmr, string) {
	t.Helper()
	dir := t.TempDir()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l := loader.New(root, loader.Options{BaseDir: dir})
	if _, err := root.Provide(loader.ServiceKey, l); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{{timer.Plugin{}, nil}, {&Plugin{}, config}} {
		fiber, err := root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	service, ok := root.Get(Key)
	if !ok {
		t.Fatal("hmr not provided")
	}
	return root, service, dir
}

func TestConfigDefaults(t *testing.T) {
	value, err := Config.Validate(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	var options Options
	if err := schemastery.Decode(value, &options); err != nil {
		t.Fatal(err)
	}
	if strings.Join(options.Root, ",") != "." || options.Debounce != 100 ||
		strings.Join(options.Ignored, ",") != "**/node_modules,**/.*,cache,data" {
		t.Fatalf("%+v", options)
	}
}

// DSH `Hmr.Config` is the same schema: a non-array `root`/`ignored`, a
// fractional `debounce` and a non-string `base` are rejected by the Loader, so
// a row that cannot be watched the DSH way never activates.
func TestConfigRejectsValuesDSHRejects(t *testing.T) {
	for _, invalid := range []map[string]any{
		{"root": "src"},
		{"ignored": "**/node_modules"},
		{"debounce": 0.5},
		{"debounce": -1},
		{"base": 7},
	} {
		if _, err := Config.Validate(invalid); err == nil {
			t.Fatalf("%v: accepted", invalid)
		}
	}
}

func TestServiceSurface(t *testing.T) {
	_, service, dir := mount(t, map[string]any{"base": "sub", "root": []any{}, "ignored": []any{}, "debounce": 0})
	if service.BaseDir != filepath.Join(dir, "sub") {
		t.Fatalf("baseDir %s", service.BaseDir)
	}
	if len(service.GetLinked("file:///x.js")) != 0 || len(service.GetOuterStack()) != 0 {
		t.Fatal("expected empty module graph")
	}
}

func TestHandleErrorForwardsUnrecognizedFailures(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, value := range []any{nil, "failure", map[string]any{}, map[string]any{"errors": nil}, map[string]any{"errors": []any{nil}}, map[string]any{"errors": []any{7.0}}, map[string]any{"errors": []any{map[string]any{}}}} {
		root.LoggerService().ClearBuffer()
		HandleError(root, value)
		records := root.LoggerService().Records()
		if len(records) != 1 || records[0].Message != Describe(value) {
			t.Fatalf("%v: %+v", value, records)
		}
	}
}

func TestHandleErrorFormatsLocations(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "broken.ts")
	if err := os.WriteFile(file, []byte("const broken = ;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	HandleError(root, map[string]any{"errors": []any{
		map[string]any{"text": "without location"},
		map[string]any{"text": "unexpected token", "location": map[string]any{"file": file, "line": 1.0, "column": 15.0}},
		map[string]any{"text": "source disappeared", "location": map[string]any{"file": filepath.Join(dir, "missing.ts"), "line": 1.0, "column": 1.0}},
	}})
	records := root.LoggerService().Records()
	if len(records) != 3 || records[0].Message != "without location" {
		t.Fatalf("%+v", records)
	}
	want := "File: " + file + ":1:15\n> 1 | const broken = ;\n    |               ^ unexpected token\n  2 |"
	if records[1].Message != want {
		t.Fatalf("frame\n%q\nwant\n%q", records[1].Message, want)
	}
	if !strings.Contains(records[2].Message, "no such file") {
		t.Fatalf("missing: %s", records[2].Message)
	}
}
