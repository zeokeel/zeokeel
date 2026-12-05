// Port of DSH packages/document/office-kit/tests/provider.spec.ts,
// operations.spec.ts and poppler.spec.ts (selected cases) over a scripted
// Kit and a scripted subprocess runtime.

package officekit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

type runtimePlugin struct{ runtime subprocess.Runtime }

func (runtimePlugin) Name() string { return "fake-subprocess" }
func (p runtimePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(subprocess.Key, p.runtime)
	return err
}

type providerFixture struct {
	root   cordis.Context
	fiber  *cordis.Fiber
	kit    *OfficeKit
	outDir string
}

func mountProvider(t *testing.T, kit KitLookup, runtime subprocess.Runtime, overrides map[string]any) *providerFixture {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if runtime != nil {
		if _, err := root.Plugin(runtimePlugin{runtime}, nil); err != nil {
			t.Fatal(err)
		}
	}
	outDir := t.TempDir()
	config := map[string]any{"outputDirectory": outDir}
	for k, v := range overrides {
		config[k] = v
	}
	fiber, err := root.Plugin(&Plugin{Kit: kit}, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	service, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("officeKit not provided")
	}
	return &providerFixture{root: root, fiber: fiber, kit: service, outDir: outDir}
}

func docxRequest(key string) OfficeKitRequest {
	return OfficeKitRequest{Extension: "docx", Priority: PriorityForeground, Source: OfficeKitSource{Key: OfficeSourceKey(key), Version: "v1",
		Read: func(context.Context, int64) (SourceRead, error) {
			return SourceRead{Bytes: []byte("PK\x03\x04" + key), Version: "v1"}, nil
		}}}
}

func pdfSource(key string) OfficeKitSource {
	return OfficeKitSource{Key: OfficeSourceKey(key), Version: "v1",
		Read: func(context.Context, int64) (SourceRead, error) {
			return SourceRead{Bytes: []byte("%PDF-" + key), Version: "v1"}, nil
		}}
}

func TestConvertsWithTheKitReusesTheConverterAndRemovesScratchFiles(t *testing.T) {
	kit := &fakeKit{}
	f := mountProvider(t, kit.lookup(), nil, map[string]any{"timeoutMs": 1234, "maxConcurrentConversions": 1})
	for _, key := range []string{"a", "b"} {
		result, err := f.kit.Convert(context.Background(), docxRequest(key))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(result.PDF), "%PDF") || result.MissingFonts[0] != "Missing Serif" || result.Generation != f.kit.Generation {
			t.Fatal(result)
		}
	}
	if kit.converters != 1 || kit.renders != 2 || kit.options[0].TimeoutMs != 1234 || kit.options[0].ResolveEnginePackage == nil {
		t.Fatal(kit.converters, kit.renders, kit.options)
	}
	if kit.options[0].FontDirectories != nil {
		t.Fatal("font defaults not preserved")
	}
	if entries, _ := os.ReadDir(os.Getenv("TMPDIR")); len(entries) != 0 {
		t.Fatal("scratch left behind", entries)
	}
}

func TestClassifiesKitFailures(t *testing.T) {
	kit := &fakeKit{}
	f := mountProvider(t, kit.lookup(), nil, nil)
	for i, c := range []struct {
		fail error
		want OfficeKitErrorCode
	}{
		{&kitCodeError{"timeout", "engine timed out"}, CodeTimeout},
		{&InvalidRequestError{"bad sheet"}, CodeInvalidRequest},
		{errors.New("boom"), CodeFailed},
	} {
		kit.fail = c.fail
		_, err := f.kit.Convert(context.Background(), docxRequest(string(rune('a'+i))))
		if codeOf(err) != c.want {
			t.Fatalf("%v: %v", c.fail, err)
		}
	}
}

func TestReportsAMissingKitAsUnavailable(t *testing.T) {
	f := mountProvider(t, nil, nil, nil)
	_, err := f.kit.Convert(context.Background(), docxRequest("a"))
	if codeOf(err) != CodeUnavailable || !strings.Contains(err.Error(), "LibreOffice Kit is not installed. "+kitInstallHint) {
		t.Fatal(err)
	}
	if info, err := f.kit.DiscoverRuntime(); info != nil || err != nil {
		t.Fatal(info, err)
	}
}

func TestRejectsInvalidProviderConfiguration(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, c := range []struct {
		config map[string]any
		want   string
	}{
		{map[string]any{"outputDirectory": "relative"}, "outputDirectory must be an absolute path."},
		{map[string]any{"outputDirectory": "/tmp/x", "fontDirectories": []any{"fonts"}}, "fontDirectories must contain absolute paths."},
		{map[string]any{"outputDirectory": "/tmp/x", "maxSourceBytes": 1, "maxInputBytes": 2}, "maxSourceBytes must be at least maxInputBytes."},
		{map[string]any{"outputDirectory": "/tmp/x", "renderers": map[string]any{"office": []any{"poppler"}}}, "renderers.office must not include poppler"},
		{map[string]any{"outputDirectory": "/tmp/x", "renderers": map[string]any{"pdf": []any{"poppler", "poppler"}}}, "renderers.pdf must not repeat a renderer."},
	} {
		fiber, err := root.Plugin(&Plugin{}, c.config)
		if err == nil {
			err = fiber.Error()
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%v: %v", c.config, err)
		}
	}
}

func TestConvertsAndRecalculatesIntoTheOutputStore(t *testing.T) {
	kit := &fakeKit{}
	f := mountProvider(t, kit.lookup(), nil, nil)
	source := docxRequest("a").Source
	converted, err := f.kit.ConvertTo(context.Background(), OfficeConversionRequest{Extension: "docx", Format: "odt", Source: source, Output: OfficeOutputTarget{Owner: "s1", Name: "report.odt"}})
	if err != nil || converted.Bytes != int64(len("converted")) || !strings.HasPrefix(converted.Path, f.outDir) {
		t.Fatal(converted, err)
	}
	recalculated, err := f.kit.Recalculate(context.Background(), OfficeRecalculationRequest{Extension: "xlsx", Format: "xlsx", Source: source, Output: OfficeOutputTarget{Owner: "s1", Name: "book.xlsx"}})
	if err != nil || recalculated.Bytes != int64(len("recalculated")) {
		t.Fatal(recalculated, err)
	}
	if err := f.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if exists(converted.Path) || exists(recalculated.Path) {
		t.Fatal("outputs kept after unload")
	}
}

func imagesRequest(extension string, source OfficeKitSource) OfficeImagesRequest {
	return OfficeImagesRequest{Extension: extension, Source: source, MaxImages: 10, MaxPixels: 1 << 20, MaxDimension: 1000, MaxBytes: 1 << 20}
}

func TestRendersPdfWithPopplerByDefaultInConsecutiveRuns(t *testing.T) {
	poppler := &fakePoppler{pages: 5, width: 100}
	kit := &fakeKit{}
	f := mountProvider(t, kit.lookup(), poppler, nil)
	request := imagesRequest("pdf", pdfSource("a"))
	request.Pages = []int{4, 1, 2}
	request.DPI = 72
	result, err := f.kit.RenderImages(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Renderer != RendererPoppler || result.PageCount != 5 || result.DPI != 72 || kit.converters != 0 {
		t.Fatal(result.Renderer, result.PageCount, result.DPI, kit.converters)
	}
	var pages, widths []int
	for _, image := range result.Images {
		pages = append(pages, image.Page)
		widths = append(widths, image.Width)
	}
	if !reflect.DeepEqual(pages, []int{1, 2, 4}) || !reflect.DeepEqual(widths, []int{101, 102, 104}) {
		t.Fatal(pages, widths)
	}
	want := [][]string{
		{"/usr/bin/pdfinfo", "-"},
		{"/usr/bin/pdftoppm", "-png", "-cropbox", "-r", "72", "-f", "1", "-l", "2", "-"},
		{"/usr/bin/pdftoppm", "-png", "-cropbox", "-r", "72", "-f", "4", "-l", "4", "-"},
	}
	if !reflect.DeepEqual(poppler.argv, want) {
		t.Fatal(poppler.argv)
	}
}

func TestPopplerSelectionAndLimits(t *testing.T) {
	poppler := &fakePoppler{pages: 2, width: 100, info: "Title: x\nPages: 9\nCreator: y\nPages:          2\n"}
	f := mountProvider(t, (&fakeKit{}).lookup(), poppler, nil)
	all, err := f.kit.RenderImages(context.Background(), imagesRequest("pdf", pdfSource("forged")))
	if err != nil || all.PageCount != 2 || len(all.Images) != 2 {
		t.Fatal(all, err)
	}
	outside := imagesRequest("pdf", pdfSource("outside"))
	outside.Pages = []int{3}
	if _, err := f.kit.RenderImages(context.Background(), outside); codeOf(err) != CodeInvalidRequest {
		t.Fatal(err)
	}
	wide := imagesRequest("pdf", pdfSource("wide"))
	wide.MaxDimension = 50
	if _, err := f.kit.RenderImages(context.Background(), wide); codeOf(err) != CodeOutputTooLarge {
		t.Fatal(err)
	}
	office := imagesRequest("docx", pdfSource("office"))
	office.Renderer = RendererPoppler
	if _, err := f.kit.RenderImages(context.Background(), office); codeOf(err) != CodeUnsupportedFormat {
		t.Fatal(err)
	}
}

func TestBackendSelectionSkipsAnUnavailableKit(t *testing.T) {
	poppler := &fakePoppler{pages: 1, width: 10}
	f := mountProvider(t, nil, poppler, map[string]any{"renderers": map[string]any{"pdf": []any{"libreoffice", "poppler"}}})
	result, err := f.kit.RenderImages(context.Background(), imagesRequest("pdf", pdfSource("a")))
	if err != nil || result.Renderer != RendererPoppler {
		t.Fatal(result, err)
	}
	explicit := imagesRequest("pdf", pdfSource("b"))
	explicit.Renderer = RendererLibreOffice
	if _, err := f.kit.RenderImages(context.Background(), explicit); codeOf(err) != CodeUnavailable {
		t.Fatal(err)
	}
}

func TestReportsAMissingPopplerExecutableAsUnavailable(t *testing.T) {
	poppler := &fakePoppler{pages: 1, missing: "pdfinfo"}
	f := mountProvider(t, nil, poppler, nil)
	request := imagesRequest("pdf", pdfSource("a"))
	request.Renderer = RendererPoppler
	_, err := f.kit.RenderImages(context.Background(), request)
	if codeOf(err) != CodeUnavailable || !strings.Contains(err.Error(), "Poppler was not found: Executable not found: pdfinfo. Install Poppler or configure poppler executable paths.") {
		t.Fatal(err)
	}
}

func TestTerminatesAPopplerProcessPastTheDeadline(t *testing.T) {
	poppler := &fakePoppler{pages: 1, hang: true}
	f := mountProvider(t, nil, poppler, map[string]any{"timeoutMs": 30})
	_, err := f.kit.RenderImages(context.Background(), imagesRequest("pdf", pdfSource("a")))
	if codeOf(err) != CodeTimeout || err.Error() != "Poppler rendering exceeded 30 ms." {
		t.Fatal(err)
	}
}

// Independent Kit installations keep their own engine resolution paths
// (DSH tests/anchors.spec.ts): two installations under one root resolve the
// same engine package name to their own manifests, and resolution is stable
// across calls.
func TestResolvesEnginePackagesIndependentlyPerKitAnchor(t *testing.T) {
	root := t.TempDir()
	name := "@deepseek-ai/libreoffice-kit-linux-x64-glibc-" + filepath.Base(root)
	install := func(installation string) (entry, manifest string) {
		kitDirectory := filepath.Join(root, installation, "node_modules", "@deepseek-ai", "libreoffice-kit")
		entry = filepath.Join(kitDirectory, "lib", "index.js")
		manifest = filepath.Join(kitDirectory, "node_modules", filepath.FromSlash(name), "package.json")
		for _, path := range []string{entry, manifest} {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(kitDirectory, "package.json"), []byte(`{"main":"lib/index.js"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(entry, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifest, []byte(`{"name":"`+name+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		return entry, manifest
	}
	firstEntry, firstManifest := install("first")
	secondEntry, secondManifest := install("second")
	resolveFirst := CreateEnginePackageResolver(firstEntry)
	resolveSecond := CreateEnginePackageResolver(secondEntry)
	for _, c := range []struct {
		resolve EnginePackageResolver
		want    string
	}{{resolveFirst, firstManifest}, {resolveSecond, secondManifest}, {resolveFirst, firstManifest}} {
		got, err := c.resolve(name)
		if err != nil || got != c.want {
			t.Fatalf("%s: %v", got, err)
		}
	}
}

// A provider configured with its own output directory never sweeps the
// deployment's default one (DSH tests/default-outputs.ts): an expired
// leftover in the store's own naming format survives every operation.
func TestLeavesAnExpiredLeftoverInTheDefaultOutputDirectoryUntouched(t *testing.T) {
	home := t.TempDir()
	leftover := filepath.Join(home, "office-kit", "outputs", "session-"+strings.Repeat("0", 24), "00000000-0000-4000-8000-000000000000")
	if err := os.MkdirAll(leftover, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(leftover, "sentinel.pdf")
	if err := os.WriteFile(sentinel, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	expired := time.Now().Add(-7 * 24 * time.Hour)
	if err := os.Chtimes(leftover, expired, expired); err != nil {
		t.Fatal(err)
	}
	kit := &fakeKit{}
	f := mountProvider(t, kit.lookup(), nil, nil)
	if _, err := f.kit.ConvertTo(context.Background(), OfficeConversionRequest{Extension: "docx", Format: "odt",
		Source: docxRequest("a").Source, Output: OfficeOutputTarget{Owner: "s1", Name: "r.odt"}}); err != nil {
		t.Fatal(err)
	}
	if !exists(sentinel) {
		t.Fatal("the default output directory was swept")
	}
}
