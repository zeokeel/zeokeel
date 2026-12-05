// Port of DSH packages/document/office-kit/tests/editor.spec.ts: runtime
// discovery and interactive editor opening through the provider's Kit
// installation, over a scripted Kit.

package officekit

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
)

// editorKit is a scripted Kit that records discovery and editor opens.
type editorKit struct {
	mu            sync.Mutex
	discoveries   int
	createConvert int
	editors       []OfficeEditorRequest
	editorOptions []ConverterOptions
	info          RuntimeInfo
	discoverErr   error
	editorErr     error
	documents     []EditorDocument
	lookups       int
}

func (k *editorKit) CreateConverter(ConverterOptions) (Converter, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.createConvert++
	return nil, errors.New("unexpected createConverter call")
}

func (k *editorKit) DiscoverRuntime(ConverterOptions) (RuntimeInfo, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.discoveries++
	if k.discoverErr != nil {
		return RuntimeInfo{}, k.discoverErr
	}
	return k.info, nil
}

func (k *editorKit) OpenDocument(request OfficeEditorRequest, options ConverterOptions) (EditorDocument, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.editors = append(k.editors, request)
	k.editorOptions = append(k.editorOptions, options)
	if k.editorErr != nil {
		return nil, k.editorErr
	}
	if len(k.documents) == 0 {
		return nil, errors.New("no scripted document")
	}
	document := k.documents[0]
	k.documents = k.documents[1:]
	return document, nil
}

func (k *editorKit) lookup() KitLookup {
	return func() (LoadedKit, error) {
		k.mu.Lock()
		k.lookups++
		k.mu.Unlock()
		return LoadedKit{Module: k, ResolveEnginePackage: func(name string) (string, error) { return "/kit/" + name, nil }}, nil
	}
}

type stubEditorDocument struct{ closed int }

func (d *stubEditorDocument) Close() error { d.closed++; return nil }

var runtimeInfo = RuntimeInfo{"version": "0.2.4", "backend": "native"}

func TestDiscoversRuntimeAndReusesTheLoadedKit(t *testing.T) {
	kit := &editorKit{info: runtimeInfo}
	f := mountProvider(t, kit.lookup(), nil, nil)
	for range 2 {
		info, err := f.kit.DiscoverRuntime()
		if err != nil || !reflect.DeepEqual(info, runtimeInfo) {
			t.Fatalf("%+v %v", info, err)
		}
	}
	if kit.discoveries != 2 || kit.lookups != 1 || kit.createConvert != 0 {
		t.Fatalf("discoveries=%d lookups=%d converters=%d", kit.discoveries, kit.lookups, kit.createConvert)
	}
}

// A Kit reporting its engine unavailable is `unavailable` and logged once per
// distinct failure; every other discovery failure propagates.
func TestReportsRuntimeDiscoveryUnavailableOncePerFailure(t *testing.T) {
	kit := &editorKit{discoverErr: &kitCodeError{code: "unavailable", message: "missing native engine"}}
	f := mountProvider(t, kit.lookup(), nil, nil)
	for range 2 {
		if info, err := f.kit.DiscoverRuntime(); info != nil || err != nil {
			t.Fatalf("%+v %v", info, err)
		}
	}
	other := &editorKit{discoverErr: errors.New("broken discovery")}
	f2 := mountProvider(t, other.lookup(), nil, nil)
	if _, err := f2.kit.DiscoverRuntime(); err == nil || err.Error() != "broken discovery" {
		t.Fatalf("err = %v", err)
	}
	if info, err := f2.kit.DiscoverRuntime(); err == nil && info == nil {
		t.Fatal("an unexpected failure was reported as unavailable")
	}
}

// After disposal discovery reports undefined.
func TestDiscoveryReportsUndefinedAfterDisposal(t *testing.T) {
	kit := &editorKit{info: runtimeInfo}
	f := mountProvider(t, kit.lookup(), nil, nil)
	if _, err := f.kit.DiscoverRuntime(); err != nil {
		t.Fatal(err)
	}
	if err := f.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if info, err := f.kit.DiscoverRuntime(); info != nil || err != nil {
		t.Fatalf("%+v %v", info, err)
	}
}

// openDocument opens lazily with the provider's font/archive settings, the
// caller's overrides, and the anchored engine resolver.
func TestOpensAnInteractiveDocumentWithProviderAndCallerOptions(t *testing.T) {
	kit := &editorKit{info: runtimeInfo}
	fontDirectories := []string{"/fonts"}
	fontFallbacks := [][]string{{"sans-serif", "Arial"}}
	f := mountProvider(t, kit.lookup(), nil, map[string]any{
		"fontDirectories": []any{"/fonts"}, "fontFallbacks": []any{[]any{"sans-serif", "Arial"}},
		"maxArchiveEntries": 64, "maxUncompressedBytes": 8192, "maxFontFiles": 16, "maxFontFileBytes": 4096,
		"maxLoadedFontBytes": 8192, "maxInputBytes": 1024, "maxOutputBytes": 2048, "timeoutMs": 5000,
	})
	first, second := &stubEditorDocument{}, &stubEditorDocument{}
	kit.documents = []EditorDocument{first, second}
	options := &ConverterOptions{MaxInputBytes: 4096, MaxOutputBytes: 16384, TimeoutMs: 9000}
	document, err := f.kit.OpenDocument(OfficeEditorRequest{Data: []byte{1, 2, 3}, Format: "docx", Options: options})
	if err != nil || document != first {
		t.Fatal(document, err)
	}
	want := ConverterOptions{
		FontDirectories: fontDirectories, FontFallbacks: fontFallbacks, MaxArchiveEntries: 64, MaxUncompressedBytes: 8192,
		MaxFontFiles: 16, MaxFontFileBytes: 4096, MaxLoadedFontBytes: 8192, MaxImageResolution: 192,
		MaxInputBytes: 4096, MaxOutputBytes: 16384, TimeoutMs: 9000,
		ResolveEnginePackage: func(string) (string, error) { return "", nil },
	}
	got := kit.editorOptions[0]
	if got.MaxInputBytes != want.MaxInputBytes || got.MaxOutputBytes != want.MaxOutputBytes || got.TimeoutMs != want.TimeoutMs ||
		!reflect.DeepEqual(got.FontDirectories, want.FontDirectories) || !reflect.DeepEqual(got.FontFallbacks, want.FontFallbacks) ||
		got.MaxArchiveEntries != want.MaxArchiveEntries || got.MaxUncompressedBytes != want.MaxUncompressedBytes ||
		got.MaxFontFiles != want.MaxFontFiles || got.MaxFontFileBytes != want.MaxFontFileBytes ||
		got.MaxLoadedFontBytes != want.MaxLoadedFontBytes || got.MaxImageResolution != want.MaxImageResolution ||
		got.ResolveEnginePackage == nil {
		t.Fatalf("%+v", got)
	}
	if resolved, err := got.ResolveEnginePackage("@deepseek-ai/libreoffice-kit-wasm"); err != nil || resolved != "/kit/@deepseek-ai/libreoffice-kit-wasm" {
		t.Fatalf("%s %v", resolved, err)
	}
	if _, err := f.kit.OpenDocument(OfficeEditorRequest{Data: []byte{4}, Format: "xlsx"}); err != nil {
		t.Fatal(err)
	}
	if kit.lookups != 1 || kit.createConvert != 0 || len(kit.editors) != 2 {
		t.Fatalf("lookups=%d converters=%d editors=%d", kit.lookups, kit.createConvert, len(kit.editors))
	}
}

// A missing Kit rejects opening as unavailable and retries on the next call.
func TestOpenDocumentReportsAMissingKitAsUnavailable(t *testing.T) {
	f := mountProvider(t, nil, nil, nil)
	_, err := f.kit.OpenDocument(OfficeEditorRequest{Data: []byte{1}, Format: "docx"})
	if codeOf(err) != CodeUnavailable {
		t.Fatalf("err = %v", err)
	}
}

// Cancellation and provider disposal reject before the native engine starts.
func TestOpenDocumentRejectsOnCancellationAndDisposal(t *testing.T) {
	kit := &editorKit{info: runtimeInfo}
	f := mountProvider(t, kit.lookup(), nil, nil)
	aborted, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.kit.OpenDocument(OfficeEditorRequest{Data: []byte{1}, Format: "pptx", Signal: aborted}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if kit.lookups != 0 || len(kit.editors) != 0 {
		t.Fatal("the engine started for a cancelled open")
	}
	if err := f.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.kit.OpenDocument(OfficeEditorRequest{Data: []byte{1}, Format: "pptx"}); codeOf(err) != CodeUnavailable {
		t.Fatalf("err = %v", err)
	}
	if len(kit.editors) != 0 {
		t.Fatal("the engine started after disposal")
	}
}
