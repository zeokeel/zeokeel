// Port of DSH packages/experimental/cua-macos/tests/large-image-ptc.spec.ts:
// a valid PNG larger than 4 MiB travels from the helper through disk
// attachments and a real Node PTC program into the next model image request.
//
// DSH composes the rows through Loader with an external fixture helper; Go
// mounts the same rows directly and answers the helper protocol in process
// (the fixture channel of provider_test.go). The next request is serialized
// with the DeepSeek adapter's real request-image target and Messages
// serializer, without contacting an endpoint.

package cuamacos

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	llmdeepseek "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek"
	_ "golang.org/x/image/webp"
)

const (
	largeWidth  = 2048
	largeHeight = 1024
	largeModel  = "large-image-vision-fixture"
)

// visionModel is DSH `VisionModel`.
type visionModel struct {
	t          *testing.T
	ctx        cordis.Context
	store      attachment.AttachmentStore
	connection *llmdeepseek.ResolvedDeepSeekOptions

	mu            sync.Mutex
	requests      []*llm.GenerateOptions
	requestImages [][]byte
	failure       error
}

func (m *visionModel) catalogEntry() llmdeepseek.DeepSeekCatalogModel {
	for _, model := range m.connection.Models {
		if model.ID == largeModel {
			return model
		}
	}
	m.t.Fatal("Missing image fixture route")
	return llmdeepseek.DeepSeekCatalogModel{}
}

func (m *visionModel) ImageRequestTarget(_, _ string, image llm.ImageAttachmentRef) (llm.ImageRequestTarget, error) {
	return llmdeepseek.ResolveRequestImageTarget(m.catalogEntry(), image.Width, image.Height), nil
}

func (m *visionModel) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{Provider: provider, ID: model, Name: model, InputModalities: []llm.ModelModality{llm.ModalityText, llm.ModalityImage}}, nil
}

// access is DSH `resolveImageAttachmentAccess(context.attachments,
// context.fs.processPathFromHostPath, ref)`.
func (m *visionModel) access(ref llm.ImageAttachmentRef) *llm.ImageAttachmentAccess {
	files, ok := cordis.Get(m.ctx, fs.Key)
	if !ok {
		return nil
	}
	access, err := llm.ResolveImageAttachmentAccess(m.store, files.ProcessPathFromHostPath, ref)
	if err != nil {
		return nil
	}
	return access
}

func (m *visionModel) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		m.mu.Lock()
		m.requests = append(m.requests, options)
		first := len(m.requests) == 1
		m.mu.Unlock()
		if first {
			code := `const app = await tools.cua({ method: "getApp", params: { selector: "9" } }); ` +
				`const result = await tools.cua({ method: "screenshot", params: { appHandle: app.appHandle, windowId: "7" } }); ` +
				`inspect({ path: result.path, width: result.width, height: result.height }, result);`
			arguments, _ := json.Marshal(map[string]any{"code": code, "description": "Inspect the generated large screenshot"})
			_ = yield(llm.BlockStartChunk(0, llm.BlockToolCall), nil) &&
				yield(llm.BlockEndChunk(0, llm.ToolCallBlock("large-image-ptc", "run_code", string(arguments))), nil) &&
				yield(llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil), nil)
			return
		}
		if err := m.serialize(options); err != nil {
			m.mu.Lock()
			m.failure = err
			m.mu.Unlock()
		}
		_ = yield(llm.BlockStartChunk(0, llm.BlockText), nil) &&
			yield(llm.BlockEndChunk(0, llm.TextBlock("Received the screenshot through PTC.")), nil) &&
			yield(llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil), nil)
	}
}

// serialize is DSH `prepareImages` + `inlineImages` + `serialize`: each
// retained image is read at the route's request target and the request body
// carries its inline bytes.
func (m *visionModel) serialize(options *llm.GenerateOptions) error {
	signal := options.Signal
	if signal == nil {
		signal = context.Background()
	}
	messages := llm.ProjectOffloadedImages(options.Messages, func(ref llm.ImageAttachmentRef) string {
		return llm.OffloadedImageText(ref, m.access(ref))
	})
	entry := m.catalogEntry()
	images := map[llm.AttachmentID]llm.RequestImageAttachment{}
	for _, ref := range llm.UniqueRequestImageRefs(messages) {
		version, err := m.store.ReadImageRequest(signal, ref, llmdeepseek.ResolveRequestImageTarget(entry, ref.Width, ref.Height))
		if err != nil {
			return err
		}
		images[ref.AttachmentID] = version
	}
	body, err := llmdeepseek.Serialize(options, m.connection, messages, images, m.access, nil, nil)
	if err != nil {
		return err
	}
	for _, message := range body.Messages {
		for _, block := range message.Content {
			blocks := []llmdeepseek.WireBlock{block}
			if block.Type == "tool_result" {
				blocks = block.Content
			}
			for _, block := range blocks {
				if block.Type != "image" {
					continue
				}
				if block.Source == nil || block.Source.Type != "base64" {
					return errors.New("Expected inline request image bytes")
				}
				data, err := base64.StdEncoding.DecodeString(block.Source.Data)
				if err != nil {
					return err
				}
				m.mu.Lock()
				m.requestImages = append(m.requestImages, data)
				m.mu.Unlock()
			}
		}
	}
	return nil
}

// largeScreenshot is DSH's uncompressed 2048x1024 #4488cc PNG.
func largeScreenshot(t *testing.T) []byte {
	t.Helper()
	raster := image.NewRGBA(image.Rect(0, 0, largeWidth, largeHeight))
	fill := color.RGBA{R: 0x44, G: 0x88, B: 0xcc, A: 0xff}
	for y := 0; y < largeHeight; y++ {
		for x := 0; x < largeWidth; x++ {
			raster.SetRGBA(x, y, fill)
		}
	}
	var out bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	mustDo(t, encoder.Encode(&out, raster))
	return out.Bytes()
}

// dominantColor is the mean colour of a uniform raster (sharp `stats().dominant`).
func dominantColor(raster image.Image) [3]int {
	bounds := raster.Bounds()
	var sums [3]int
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, _ := raster.At(x, y).RGBA()
			sums[0] += int(r >> 8)
			sums[1] += int(g >> 8)
			sums[2] += int(b >> 8)
		}
	}
	count := bounds.Dx() * bounds.Dy()
	return [3]int{sums[0] / count, sums[1] / count, sums[2] / count}
}

func asJSON(t *testing.T, value any) any {
	t.Helper()
	raw, err := json.Marshal(value)
	mustDo(t, err)
	var out any
	mustDo(t, json.Unmarshal(raw, &out))
	return out
}

func TestDeliversAValidPNGLargerThan4MiBThroughDiskStorageAndNodePTCIntoTheNextModelImageRequest(t *testing.T) {
	source := largeScreenshot(t)
	if len(source) <= 4*1024*1024 {
		t.Fatalf("source PNG is only %d bytes", len(source))
	}
	decoded, err := png.Decode(bytes.NewReader(source))
	mustDo(t, err)
	if r, g, b, _ := decoded.At(0, 0).RGBA(); decoded.Bounds().Dx() != largeWidth || decoded.Bounds().Dy() != largeHeight ||
		r>>8 != 0x44 || g>>8 != 0x88 || b>>8 != 0xcc {
		t.Fatalf("source raster %v", decoded.Bounds())
	}
	encoded := base64.StdEncoding.EncodeToString(source)

	route := &coreagent.AgentOptions{Provider: "large-image-fixture", Model: largeModel}
	f := setupWith(t, setupOptions{route: route, ptc: map[string]any{"executionMode": "per-call"}, overrides: map[string]any{
		"maxRequestBytes": 1024.0 * 1024, "maxResponseBytes": 32.0 * 1024 * 1024, "timeoutMs": 60000.0, "screenshotTimeoutMs": 60000.0,
	}})
	store := mountAttachments(t, f.ctx)
	f.answerQuestions(func(context.Context) (userAnswer, error) { return accessAnswer("Allow for this session"), nil })
	f.native.setFallback(func(method string, _ map[string]any) (any, error) {
		switch method {
		case "getApp":
			return map[string]any{"appHandle": "app-one", "name": "Fixture", "running": true, "authorization": pendingAuthorization}, nil
		case "screenshot":
			return map[string]any{"windowId": "7", "coordinateSpace": "window-points", "pixelWidth": largeWidth, "pixelHeight": largeHeight,
				"bounds": map[string]any{"x": 0, "y": 0, "width": 1024, "height": 512}, "mimeType": "image/png", "data": encoded}, nil
		}
		return nil, errors.New("unexpected fixture method " + method)
	})

	connection, err := llmdeepseek.ResolveAdapterOptions(llmdeepseek.Options{
		"models": []any{map[string]any{"id": largeModel, "inputModalities": []any{"text", "image"}}},
	}, nil)
	mustDo(t, err)
	model := &visionModel{t: t, ctx: f.ctx, store: store, connection: connection}
	runtime, _ := cordis.Get(f.ctx, llm.Key)
	_, err = runtime.RegisterAdapter(f.ctx, []string{"large-image-fixture"}, model)
	mustDo(t, err)

	handle := f.createAgent("large-image-ptc", route, f.t.TempDir())
	agent := handle.Agent
	mustDo(t, agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Inspect the generated screenshot.")}, llm.MessageSource{Kind: "user"})))
	deadline := time.Now().Add(60 * time.Second)
	for {
		waitCtx, cancel := context.WithTimeout(context.Background(), time.Until(deadline))
		mustDo(t, agent.WhenIdle(waitCtx))
		cancel()
		model.mu.Lock()
		done := len(model.requests) >= 2
		model.mu.Unlock()
		if done || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	model.mu.Lock()
	requests, requestImages, failure := model.requests, model.requestImages, model.failure
	model.mu.Unlock()
	mustDo(t, failure)
	if got := store.saveCount(); got != 1 {
		t.Fatalf("saveImages calls: %d", got)
	}
	if len(requests) != 2 {
		t.Fatalf("model requests: %d", len(requests))
	}
	names := []string{}
	for _, tool := range requests[0].Tools {
		names = append(names, tool.Name)
	}
	if !reflect.DeepEqual(names, []string{"run_code"}) {
		t.Fatalf("first request tools: %v", names)
	}
	messages, err := agent.Session().DeriveMessages()
	mustDo(t, err)
	var result *llm.Message
	for i := range messages {
		if messages[i].Role == llm.RoleTool && messages[i].ToolCallID == "large-image-ptc" {
			result = &messages[i]
		}
	}
	if result == nil {
		t.Fatal("The PTC result was not recorded")
	}
	if result.IsError != nil && *result.IsError {
		t.Fatalf("PTC result: %v", asJSON(t, result.Content))
	}
	var nextImages []llm.ImageAttachmentRef
	for _, message := range requests[1].Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockImage {
				nextImages = append(nextImages, *block.Image)
			}
		}
	}
	if len(nextImages) != 1 {
		t.Fatalf("next request images: %d", len(nextImages))
	}
	ref := nextImages[0]
	if ref.Width <= 0 || ref.Width >= largeWidth {
		t.Fatalf("stored width %d", ref.Width)
	}
	texts := []string{}
	hasImage := false
	for _, block := range result.Content {
		if block.Type == llm.BlockText {
			texts = append(texts, block.Text)
		}
		if block.Type == llm.BlockImage && reflect.DeepEqual(*block.Image, ref) {
			hasImage = true
		}
	}
	if !strings.Contains(strings.Join(texts, "\n"), "width: "+jsonNumber(ref.Width)) || !hasImage {
		t.Fatalf("PTC result content: %v", asJSON(t, result.Content))
	}
	stored, err := store.ReadImage(context.Background(), ref)
	mustDo(t, err)
	path, ok, err := store.ImageHostPath(ref)
	mustDo(t, err)
	if !ok {
		t.Fatal("The real local attachment has no disk path")
	}
	onDisk, err := os.ReadFile(path)
	mustDo(t, err)
	if !bytes.Equal(onDisk, stored.Data) || len(stored.Data) != ref.Bytes {
		t.Fatalf("stored %d bytes, disk %d, ref %d", len(stored.Data), len(onDisk), ref.Bytes)
	}
	storedRaster, _, err := image.Decode(bytes.NewReader(stored.Data))
	mustDo(t, err)
	if storedRaster.Bounds().Dx() != ref.Width || storedRaster.Bounds().Dy() != ref.Height {
		t.Fatalf("stored raster %v, ref %dx%d", storedRaster.Bounds(), ref.Width, ref.Height)
	}

	var dispatches []map[string]any
	for _, event := range agent.Session().SnapshotEvents(0, -1) {
		if event.Type == "tool/ptc-dispatch" {
			data, _ := asJSON(t, event.Data).(map[string]any)
			dispatches = append(dispatches, data)
		}
	}
	if len(dispatches) != 2 {
		t.Fatalf("ptc dispatches: %d", len(dispatches))
	}
	for _, dispatch := range dispatches {
		if dispatch["name"] != "cua" || dispatch["isError"] == true {
			t.Fatalf("dispatch: %v", dispatch)
		}
	}
	var dispatched any
	content, _ := dispatches[1]["content"].([]any)
	for _, block := range content {
		if block, _ := block.(map[string]any); block["type"] == "image" {
			dispatched = block["attachment"]
			break
		}
	}
	if want := asJSON(t, ref); !reflect.DeepEqual(dispatched, want) {
		t.Fatalf("dispatched image %v, want %v", dispatched, want)
	}
	if raw, _ := json.Marshal(requests[1].Messages); strings.Contains(string(raw), encoded) {
		t.Fatal("the next request carries the source PNG bytes")
	}

	if len(requestImages) != 1 {
		t.Fatalf("serialized request images: %d", len(requestImages))
	}
	requestRaster, _, err := image.Decode(bytes.NewReader(requestImages[0]))
	mustDo(t, err)
	if requestRaster.Bounds().Dx() <= 0 || requestRaster.Bounds().Dy() <= 0 {
		t.Fatalf("request raster %v", requestRaster.Bounds())
	}
	dominant := dominantColor(requestRaster)
	for i, expected := range []int{0x44, 0x88, 0xcc} {
		if diff := dominant[i] - expected; diff > 4 || diff < -4 {
			t.Fatalf("request image colour %v", dominant)
		}
	}
}

func jsonNumber(value int) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}
