// Ports of the screenshot and image admission cases of DSH
// packages/experimental/cua-macos/tests/provider-lifecycle.spec.ts. DSH
// spies on `attachments.saveImages` / `readImageRequest` and
// `llm.resolveModelInfo`; Go wraps the real local attachment store and
// observes model admission through the fixture adapter's ResolveModel.

package cuamacos

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	attachmentlocal "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

const imageData = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAACXBIWXMAAAPoAAAD6AG1e1JrAAAADElEQVQImWNgZGIGAAAOAAeCcsnOAAAAAElFTkSuQmCC"

func imageMetadata() map[string]any {
	return map[string]any{"pixelWidth": 1, "pixelHeight": 1, "bounds": map[string]any{"x": 2, "y": 3, "width": 1, "height": 1},
		"coordinateSpace": "window-points", "windowId": "7"}
}

// merged copies maps left to right.
func merged(maps ...map[string]any) map[string]any {
	out := map[string]any{}
	for _, m := range maps {
		for key, value := range m {
			out[key] = value
		}
	}
	return out
}

// imageAdapter is DSH `ImageAdapter`: an image-capable route that never
// generates.
type imageAdapter struct {
	mu         sync.Mutex
	resolves   int
	modalities []llm.ModelModality
	resolve    func(signal context.Context) error
	target     func(image llm.ImageAttachmentRef) (llm.ImageRequestTarget, error)
}

func (a *imageAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		yield(llm.StreamChunk{}, errors.New("This direct tool test does not request model generation"))
	}
}

func (a *imageAdapter) ResolveModel(signal context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	a.mu.Lock()
	a.resolves++
	hook, modalities := a.resolve, a.modalities
	a.mu.Unlock()
	if hook != nil {
		if err := hook(signal); err != nil {
			return llm.LlmResolvedModelInfo{}, err
		}
	}
	if modalities == nil {
		modalities = []llm.ModelModality{llm.ModalityText, llm.ModalityImage}
	}
	return llm.LlmResolvedModelInfo{Provider: provider, ID: model, Name: model, InputModalities: modalities}, nil
}

func (a *imageAdapter) ImageRequestTarget(provider, model string, image llm.ImageAttachmentRef) (llm.ImageRequestTarget, error) {
	if a.target != nil {
		return a.target(image)
	}
	return llm.ImageRequestTarget{Width: image.Width, Height: image.Height, MaxImageBytes: image.Bytes, ImageTargetBytes: image.Bytes}, nil
}

func (a *imageAdapter) resolveCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.resolves
}

// observedStore is the real local store with DSH's spies.
type observedStore struct {
	attachment.AttachmentStore
	mu          sync.Mutex
	saves       int
	saveHook    func() error
	requestHook func() error
}

func (s *observedStore) SaveImages(inputs []attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	s.mu.Lock()
	s.saves++
	hook := s.saveHook
	s.mu.Unlock()
	if hook != nil {
		if err := hook(); err != nil {
			return nil, err
		}
	}
	return s.AttachmentStore.SaveImages(inputs)
}

func (s *observedStore) ReadImageRequest(ctx context.Context, ref attachment.ImageAttachmentRef, target attachment.ImageRequestTarget) (attachment.RequestImageAttachment, error) {
	s.mu.Lock()
	hook := s.requestHook
	s.mu.Unlock()
	if hook != nil {
		if err := hook(); err != nil {
			return attachment.RequestImageAttachment{}, err
		}
	}
	return s.AttachmentStore.ReadImageRequest(ctx, ref, target)
}

func (s *observedStore) saveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saves
}

// mountAttachments is DSH `ctx.plugin(LocalAttachmentStore, { dshHome })`.
func mountAttachments(t *testing.T, ctx cordis.Context) *observedStore {
	t.Helper()
	config, err := schemastery.Parse[attachmentlocal.Config](attachmentlocal.ConfigSchema, map[string]any{"dshHome": t.TempDir()})
	mustDo(t, err)
	local, err := attachmentlocal.NewLocalAttachmentStore(config)
	mustDo(t, err)
	store := &observedStore{AttachmentStore: local}
	_, err = cordis.Provide[attachment.AttachmentStore](ctx, attachment.Key, store)
	mustDo(t, err)
	return store
}

var imageRoute = &coreagent.AgentOptions{Provider: "image-fixture", Model: "vision"}

// imageFixture is DSH `setup({ provider: 'image-fixture', model: 'vision' })`
// plus `selectApplication` and the adapter.
func imageFixture(t *testing.T, adapter *imageAdapter, overrides map[string]any) *providerFixture {
	t.Helper()
	f := setupWith(t, setupOptions{route: imageRoute, overrides: overrides})
	f.selectApplication()
	if adapter != nil {
		runtime, _ := cordis.Get(f.ctx, llm.Key)
		_, err := runtime.RegisterAdapter(f.ctx, []string{"image-fixture"}, adapter)
		mustDo(t, err)
	}
	return f
}

func textOf(result tools.ToolExecutionResult) string {
	for _, block := range result.Content {
		if block.Type == llm.BlockText {
			return block.Text
		}
	}
	return ""
}

func imageOf(result tools.ToolExecutionResult) *llm.ImageAttachmentRef {
	for _, block := range result.Content {
		if block.Type == llm.BlockImage {
			return block.Image
		}
	}
	return nil
}

func encodePNG(t *testing.T, picture image.Image) string {
	t.Helper()
	var buffer bytes.Buffer
	mustDo(t, png.Encode(&buffer, picture))
	return base64.StdEncoding.EncodeToString(buffer.Bytes())
}

func TestPreservesScreenshotAttachmentsAndInvalidatesPixelCoordinatesWhenWindowListingsObserveAResize(t *testing.T) {
	f := imageFixture(t, &imageAdapter{}, nil)
	store := mountAttachments(t, f.ctx)
	f.native.setFallback(func(string, map[string]any) (any, error) {
		return merged(imageMetadata(), map[string]any{"mimeType": "image/png", "data": imageData}), nil
	})
	result := f.execute("screenshot", map[string]any{"appHandle": "app-one", "windowId": "7"})
	if result.IsError {
		t.Fatalf("screenshot: %s", contentText(result))
	}
	var coordinates any
	mustDo(t, jsonUnmarshal(textOf(result), &coordinates))
	if !jsonSame(coordinates, merged(imageMetadata(), map[string]any{"coordinateSpace": "screenshot-pixels"})) {
		t.Fatalf("coordinates: %s", textOf(result))
	}
	ref := imageOf(result)
	if ref == nil {
		t.Fatal("the screenshot attachment was not admitted")
	}
	stored, err := store.ReadImage(context.Background(), *ref)
	mustDo(t, err)
	if base64.StdEncoding.EncodeToString(stored.Data) != imageData {
		t.Fatal("the stored screenshot differs from the helper bytes")
	}
	value := valueOf(t, result).(map[string]any)
	for key, want := range merged(imageMetadata(), map[string]any{"coordinateSpace": "screenshot-pixels", "mimeType": "image/png", "data": imageData}) {
		if !jsonSame(value[key], want) {
			t.Fatalf("value %s = %v", key, value[key])
		}
	}
	window := map[string]any{"windowId": "7", "appName": "Fixture", "title": "Window", "bounds": imageMetadata()["bounds"], "isOnScreen": false, "onCurrentSpace": true}
	hiddenPanel := merged(window, map[string]any{"cacheOnly": true})
	minimizedDocument := merged(window, map[string]any{"windowId": "8", "title": "Document"})
	f.native.resolve([]any{hiddenPanel, minimizedDocument})
	discovery := f.execute("listWindows", map[string]any{"appHandle": "app-one"})
	if !jsonSame(valueOf(t, discovery), []any{minimizedDocument}) {
		t.Fatalf("discovery: %s", discovery.Value)
	}
	if len(discovery.Content) != 1 || !jsonSame(jsonValue(t, textOf(discovery)), []any{minimizedDocument}) {
		t.Fatalf("discovery content: %s", contentText(discovery))
	}
	for _, windowID := range []any{nil, "7"} {
		f.native.resolve(map[string]any{"appHandle": "app-one", "windowId": windowID, "snapshotId": "snapshot", "tree": "",
			"windows": []any{hiddenPanel, minimizedDocument}, "truncated": false})
		params := map[string]any{"appHandle": "app-one"}
		want := []any{minimizedDocument}
		if windowID != nil {
			params["windowId"] = windowID
			want = []any{window, minimizedDocument}
		}
		state := f.execute("getState", params)
		if !jsonSame(valueOf(t, state).(map[string]any)["windows"], want) {
			t.Fatalf("state windows for %v: %s", windowID, state.Value)
		}
	}
	f.native.resolve([]any{merged(window, map[string]any{"isOnScreen": true}), minimizedDocument})
	f.execute("listWindows", map[string]any{"appHandle": "app-one"})
	f.native.resolve(map[string]any{"dispatched": true})
	if click := f.execute("click", map[string]any{"appHandle": "app-one", "windowId": "7", "x": 0, "y": 0}); click.IsError {
		t.Fatalf("click: %s", contentText(click))
	}
	resized := merged(imageMetadata()["bounds"].(map[string]any), map[string]any{"width": 2})
	f.native.resolve([]any{merged(hiddenPanel, map[string]any{"bounds": resized})})
	if listed := f.execute("listWindows", map[string]any{"appHandle": "app-one"}); !jsonSame(valueOf(t, listed), []any{}) {
		t.Fatalf("hidden resize listing: %s", listed.Value)
	}
	f.native.resolve([]any{merged(window, map[string]any{"bounds": resized, "isOnScreen": true})})
	f.execute("listWindows", map[string]any{"appHandle": "app-one"})
	f.native.clear()
	click := f.execute("click", map[string]any{"appHandle": "app-one", "windowId": "7", "x": 0, "y": 0})
	if info := errorInfo(click); !click.IsError || info.Name != "NativeError" || info.Code != "SCREENSHOT_REQUIRED" || !strings.Contains(contentText(click), "SCREENSHOT_REQUIRED") {
		t.Fatalf("click after resize: %+v %s", info, contentText(click))
	}
	if got := len(f.native.recorded()); got != 0 {
		t.Fatalf("native calls: %d", got)
	}
}

func jsonValue(t *testing.T, text string) any {
	t.Helper()
	var value any
	mustDo(t, jsonUnmarshal(text, &value))
	return value
}

// noisyImage is DSH's xorshift-filled 40x20 RGB screenshot.
func noisyImage() image.Image {
	picture := image.NewNRGBA(image.Rect(0, 0, 40, 20))
	state := int32(0x2545f491)
	next := func() uint8 {
		state ^= state << 13
		state ^= int32(uint32(state) >> 17)
		state ^= state << 5
		return uint8(state & 255)
	}
	for y := 0; y < 20; y++ {
		for x := 0; x < 40; x++ {
			picture.SetNRGBA(x, y, color.NRGBA{R: next(), G: next(), B: next(), A: 255})
		}
	}
	return picture
}

func decodedSize(t *testing.T, encoded string) (int, int, int) {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(encoded)
	mustDo(t, err)
	config, _, err := image.DecodeConfig(bytes.NewReader(raw))
	mustDo(t, err)
	return config.Width, config.Height, len(raw)
}

// hardLimitBytes stands in for DSH's 300-byte limit. sharp writes JPEG with
// optimised Huffman tables, so its 1x1 output fits 300 bytes; Go's
// image/jpeg always writes the standard tables (about 600 bytes before any
// pixel data). The limit still forces the request image below the 20-pixel
// target width, which is what the case checks.
const hardLimitBytes = 700

func TestMapsFinalRequestImagePixelsToNativePointsUnderAHardLimit(t *testing.T) {
	for _, maxImageBytes := range []int{100000, hardLimitBytes} {
		t.Run(fmt.Sprint(maxImageBytes), func(t *testing.T) {
			adapter := &imageAdapter{target: func(llm.ImageAttachmentRef) (llm.ImageRequestTarget, error) {
				return llm.ImageRequestTarget{Width: 20, Height: 10, MaxImageBytes: maxImageBytes, ImageTargetBytes: maxImageBytes}, nil
			}}
			f := imageFixture(t, adapter, nil)
			store := mountAttachments(t, f.ctx)
			data := encodePNG(t, noisyImage())
			f.native.setFallback(func(string, map[string]any) (any, error) {
				return merged(imageMetadata(), map[string]any{"bounds": map[string]any{"x": 10, "y": 20, "width": 400, "height": 200},
					"pixelWidth": 40, "pixelHeight": 20, "mimeType": "image/png", "data": data}), nil
			})
			result := f.execute("screenshot", map[string]any{"appHandle": "app-one", "windowId": "7"})
			if result.IsError {
				t.Fatalf("screenshot: %s", contentText(result))
			}
			value := valueOf(t, result).(map[string]any)
			if value["coordinateSpace"] != "screenshot-pixels" {
				t.Fatalf("value: %v", value)
			}
			width, height, size := decodedSize(t, value["data"].(string))
			if size > maxImageBytes || float64(width) != value["pixelWidth"] || float64(height) != value["pixelHeight"] {
				t.Fatalf("encoded %dx%d %d bytes, value %v", width, height, size, value)
			}
			if maxImageBytes == hardLimitBytes {
				if width >= 20 {
					t.Fatalf("width %d under a %d-byte limit", width, hardLimitBytes)
				}
			} else if width != 20 || height != 10 {
				t.Fatalf("request image %dx%d", width, height)
			}
			if got := store.saveCount(); got != 1 {
				t.Fatalf("saveImages calls: %d", got)
			}
			f.native.setFallback(dispatched())
			if click := f.execute("click", map[string]any{"appHandle": "app-one", "windowId": "7", "x": float64(width) / 2, "y": float64(height) / 2}); click.IsError {
				t.Fatalf("click: %s", contentText(click))
			}
			expectLast(t, f.native, "click", map[string]any{"appHandle": "app-one", "windowId": "7", "x": 200, "y": 100})
			if click := f.execute("click", map[string]any{"appHandle": "app-one", "windowId": "7", "x": 999, "y": 999, "relative": true}); click.IsError {
				t.Fatalf("relative click: %s", contentText(click))
			}
			expectLast(t, f.native, "click", map[string]any{"appHandle": "app-one", "windowId": "7", "x": 399, "y": 199})
		})
	}
}

func TestRejectsAScreenshotFromAnotherWindowBeforeAttachmentAdmission(t *testing.T) {
	f := imageFixture(t, &imageAdapter{}, nil)
	store := mountAttachments(t, f.ctx)
	f.native.resolve(merged(imageMetadata(), map[string]any{"windowId": "8", "mimeType": "image/png", "data": imageData}))
	result := f.execute("screenshot", map[string]any{"appHandle": "app-one", "windowId": "7"})
	if !result.IsError || !strings.Contains(contentText(result), "NATIVE_PROTOCOL") {
		t.Fatalf("result: %s", contentText(result))
	}
	if got := store.saveCount(); got != 0 {
		t.Fatalf("saveImages calls: %d", got)
	}
}

func TestRejectsNativeScreenshotDimensionsThatDisagreeWithDecodedBytes(t *testing.T) {
	for _, invalid := range []map[string]any{{"pixelWidth": 2}, {"pixelHeight": 2}} {
		t.Run(fmt.Sprint(invalid), func(t *testing.T) {
			f := imageFixture(t, &imageAdapter{}, nil)
			mountAttachments(t, f.ctx)
			f.native.setFallback(func(string, map[string]any) (any, error) {
				return merged(imageMetadata(), invalid, map[string]any{"mimeType": "image/png", "data": imageData}), nil
			})
			result := f.execute("screenshot", map[string]any{"appHandle": "app-one", "windowId": "7"})
			if info := errorInfo(result); !result.IsError || info.Name != "NativeError" || info.Code != "NATIVE_PROTOCOL" {
				t.Fatalf("result: %+v %s", info, contentText(result))
			}
			if !strings.Contains(contentText(result), "dimensions disagree") || imageOf(result) != nil {
				t.Fatalf("content: %s", contentText(result))
			}
		})
	}
}

func TestRefusesScreenshotCaptureWhenNoAttachmentStoreIsMounted(t *testing.T) {
	f := imageFixture(t, nil, nil)
	f.native.clear()
	result := f.execute("screenshot", map[string]any{"appHandle": "app-one", "windowId": "7"})
	if info := errorInfo(result); !result.IsError || info.Name != "ToolContextUnavailableError" || info.Code != "TOOL_CONTEXT_UNAVAILABLE" {
		t.Fatalf("result: %+v %s", info, contentText(result))
	}
	if !strings.Contains(contentText(result), "require an attachment store") {
		t.Fatalf("content: %s", contentText(result))
	}
	if got := len(f.native.recorded()); got != 0 {
		t.Fatalf("native calls: %d", got)
	}
}

func TestCapturesScreenshotsThroughAConfiguredTargetWithoutResolvingAModelRoute(t *testing.T) {
	f := setupProvider(t, map[string]any{"screenshotTarget": map[string]any{"longEdge": 10.0, "maxBytes": 100000.0}})
	f.selectApplication()
	mountAttachments(t, f.ctx)
	adapter := &imageAdapter{}
	runtime, _ := cordis.Get(f.ctx, llm.Key)
	_, err := runtime.RegisterAdapter(f.ctx, []string{"image-fixture"}, adapter)
	mustDo(t, err)
	picture := image.NewNRGBA(image.Rect(0, 0, 40, 20))
	for y := 0; y < 20; y++ {
		for x := 0; x < 40; x++ {
			picture.SetNRGBA(x, y, color.NRGBA{R: 0x44, G: 0x88, B: 0xcc, A: 255})
		}
	}
	data := encodePNG(t, picture)
	f.native.setFallback(func(string, map[string]any) (any, error) {
		return merged(imageMetadata(), map[string]any{"bounds": map[string]any{"x": 10, "y": 20, "width": 400, "height": 200},
			"pixelWidth": 40, "pixelHeight": 20, "mimeType": "image/png", "data": data}), nil
	})
	result := f.execute("screenshot", map[string]any{"appHandle": "app-one", "windowId": "7"})
	if result.IsError {
		t.Fatalf("screenshot: %s", contentText(result))
	}
	if got := adapter.resolveCount(); got != 0 {
		t.Fatalf("model resolutions: %d", got)
	}
	value := valueOf(t, result).(map[string]any)
	if value["pixelWidth"] != 10.0 || value["pixelHeight"] != 5.0 || value["coordinateSpace"] != "screenshot-pixels" {
		t.Fatalf("value: %v", value)
	}
	images := 0
	for _, block := range result.Content {
		if block.Type == llm.BlockImage {
			images++
		}
	}
	if images != 1 {
		t.Fatalf("image blocks: %d", images)
	}
	f.native.setFallback(dispatched())
	if click := f.execute("click", map[string]any{"appHandle": "app-one", "windowId": "7", "x": 5, "y": 2.5}); click.IsError {
		t.Fatalf("click: %s", contentText(click))
	}
	expectLast(t, f.native, "click", map[string]any{"appHandle": "app-one", "windowId": "7", "x": 200, "y": 100})
}

func TestRefusesScreenshotCaptureAndStorageForAnInadmissibleModelRoute(t *testing.T) {
	for _, route := range []string{"unresolved", "unknown", "text-only", "provider-error"} {
		t.Run(route, func(t *testing.T) {
			adapter := &imageAdapter{}
			switch route {
			case "unknown":
				adapter.modalities = []llm.ModelModality{}
			case "text-only":
				adapter.modalities = []llm.ModelModality{llm.ModalityText}
			case "provider-error":
				adapter.resolve = func(context.Context) error { return llm.NewLlmError("model lookup failed", "UNKNOWN_MODEL", nil) }
			}
			var f *providerFixture
			if route == "unresolved" {
				f = setupProvider(t, nil)
				f.selectApplication()
			} else {
				f = imageFixture(t, adapter, nil)
			}
			store := mountAttachments(t, f.ctx)
			f.native.clear()
			result := f.execute("screenshot", map[string]any{"appHandle": "app-one", "windowId": "7"})
			want := map[string]string{
				"unresolved": "model route could not be resolved", "provider-error": "model lookup failed",
				"unknown": "MODEL_DOES_NOT_SUPPORT_IMAGES: CUA screenshots require model", "text-only": "MODEL_DOES_NOT_SUPPORT_IMAGES: CUA screenshots require model",
			}[route]
			if !result.IsError || !strings.Contains(contentText(result), want) {
				t.Fatalf("result: %s", contentText(result))
			}
			info := errorInfo(result)
			wantInfo := map[string]tools.ToolErrorInfo{
				"unresolved":     {Name: "ToolContextUnavailableError", Code: "TOOL_CONTEXT_UNAVAILABLE"},
				"provider-error": {Name: "LlmError", Code: "UNKNOWN_MODEL"},
			}[route]
			if wantInfo.Name == "" {
				wantInfo = tools.ToolErrorInfo{Name: "NativeError", Code: "MODEL_DOES_NOT_SUPPORT_IMAGES"}
			}
			if info.Name != wantInfo.Name || info.Code != wantInfo.Code {
				t.Fatalf("info: %+v", info)
			}
			if got := len(f.native.recorded()); got != 0 {
				t.Fatalf("native calls: %d", got)
			}
			if got := store.saveCount(); got != 0 {
				t.Fatalf("saveImages calls: %d", got)
			}
		})
	}
}

func TestReportsAnUnclassifiedModelImagePreparationFailure(t *testing.T) {
	f := imageFixture(t, &imageAdapter{}, nil)
	store := mountAttachments(t, f.ctx)
	store.requestHook = func() error { return errors.New("image target unavailable") }
	f.native.setFallback(func(string, map[string]any) (any, error) {
		return merged(imageMetadata(), map[string]any{"mimeType": "image/png", "data": imageData}), nil
	})
	result := f.execute("screenshot", map[string]any{"appHandle": "app-one", "windowId": "7"})
	content := contentText(result)
	if !result.IsError || !strings.Contains(content, "SCREENSHOT_IMAGE_FAILED: Screenshot model image preparation failed for window 7") ||
		!strings.Contains(content, "image target unavailable") || strings.Contains(content, imageData) {
		t.Fatalf("result: %s", content)
	}
}

func TestReturnsAnImageAdmissionFailureWithoutEmittingASuccessfulScreenshot(t *testing.T) {
	f := imageFixture(t, &imageAdapter{}, nil)
	mountAttachments(t, f.ctx)
	f.native.setFallback(func(string, map[string]any) (any, error) {
		return merged(imageMetadata(), map[string]any{"mimeType": "image/png", "data": "AQ=="}), nil
	})
	result := f.execute("screenshot", map[string]any{"appHandle": "app-one", "windowId": "7"})
	if !result.IsError || imageOf(result) != nil || !strings.Contains(contentText(result), "INVALID_IMAGE: Screenshot image admission failed for window 7") {
		t.Fatalf("result: %s", contentText(result))
	}
}

func TestWaitsForScreenshotWorkAndCancelsItsResultDuringDisposal(t *testing.T) {
	for _, owner := range []string{"provider", "agent", "revocation"} {
		for _, stage := range []string{"admission", "storage"} {
			t.Run(owner+"/"+stage, func(t *testing.T) {
				entered, release := newGate(), newGate()
				t.Cleanup(release.open)
				var mu sync.Mutex
				var admissionSignal context.Context
				adapter := &imageAdapter{resolve: func(signal context.Context) error {
					mu.Lock()
					admissionSignal = signal
					mu.Unlock()
					if stage == "admission" {
						entered.open()
						release.wait()
					}
					return nil
				}}
				f := imageFixture(t, adapter, nil)
				store := mountAttachments(t, f.ctx)
				store.saveHook = func() error {
					if stage == "storage" {
						entered.open()
						release.wait()
					}
					return nil
				}
				f.native.setFallback(func(string, map[string]any) (any, error) {
					return merged(imageMetadata(), map[string]any{"mimeType": "image/png", "data": imageData}), nil
				})
				var result tools.ToolExecutionResult
				pending := async(func() { result = f.execute("screenshot", map[string]any{"appHandle": "app-one", "windowId": "7"}) })
				select {
				case <-entered.ch:
				case <-pending:
					t.Fatalf("the screenshot settled before its %s: %s", stage, contentText(result))
				}
				closing := async(func() {
					switch owner {
					case "provider":
						_ = f.provider.Dispose()
					case "agent":
						_ = f.handle.Dispose()
					default:
						access, _ := cordis.Get(f.ctx, cua.CuaAccessKey)
						_ = access.Revoke(cua.CuaApplicationId(strings.Repeat("a", 64)))
					}
				})
				settle()
				mu.Lock()
				signal := admissionSignal
				mu.Unlock()
				if signal == nil || signal.Err() == nil {
					t.Fatal("model admission was not cancelled")
				}
				if isDone(closing) {
					t.Fatal("disposal finished before the screenshot work settled")
				}
				release.open()
				<-pending
				if !result.IsError {
					t.Fatal("a cancelled screenshot succeeded")
				}
				<-closing
				want := 0
				if stage == "storage" {
					want = 1
				}
				if got := store.saveCount(); got != want {
					t.Fatalf("saveImages calls: %d", got)
				}
			})
		}
	}
}

func TestSendsNativeDiagnosticsToTheHostLoggerWithoutChangingTheToolResult(t *testing.T) {
	f := imageFixture(t, &imageAdapter{}, nil)
	mountAttachments(t, f.ctx)
	logs := captureLogs(t, f.ctx)
	// DSH spies on `ctx.logger.debug` directly; the Go Host logger drops
	// debug records below the service level before any exporter sees them.
	service := f.ctx.LoggerService()
	previous := service.Level()
	service.SetLevel(cordis.LogDebug)
	t.Cleanup(func() { service.SetLevel(previous) })
	f.native.setFallback(func(string, map[string]any) (any, error) {
		return merged(imageMetadata(), map[string]any{"mimeType": "image/png", "data": imageData}), nil
	})
	result := f.execute("screenshot", map[string]any{"appHandle": "app-one", "windowId": "7"})
	if result.IsError {
		t.Fatalf("screenshot: %s", contentText(result))
	}
	diagnostics := []string{}
	for _, message := range logs.at(cordis.LogDebug) {
		if strings.Contains(message, `"stage":"host.dispatch"`) {
			diagnostics = append(diagnostics, message)
		}
	}
	if len(diagnostics) != 1 {
		t.Fatalf("debug diagnostics: %v", logs.at(cordis.LogDebug))
	}
	if raw := contentText(result) + string(result.Value); strings.Contains(raw, "host.dispatch") {
		t.Fatalf("the diagnostic reached the tool result: %s", raw)
	}
}
