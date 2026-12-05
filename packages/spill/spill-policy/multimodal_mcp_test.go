// Port of the MCP-admission half and the logger-warning assertions of DSH
// packages/spill/spill-policy/tests/multimodal.spec.ts.
//
// DSH mounts `@deepseek-ai/dsh-mcp-client` with an in-process `inspect` tool
// definition (`createMcpToolDefinition`). The Go port mounts the real
// `mcp-client` row against a Streamable HTTP MCP server (httptest), so the
// whole admission path is the shipped one: `PrepareImageProjection` admits the
// ordered image batch, `ProjectContent` installs the projected content, and
// `tools/post-execute` then applies token retention. The same file also covers
// the `vi.spyOn(ctx.logger, 'warn')` assertions: the Go peer is the kernel
// logger exporter (see ptc_e2e_test.go's warnCapture).

package spillpolicy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	mcpclient "github.com/zeokeel/zeokeel/packages/mcp/mcp-client"
	"github.com/zeokeel/zeokeel/packages/spill/spill"
)

// pngBase64 is the 1×1 PNG of DSH's multimodal fixture.
const pngBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAACXBIWXMAAAPoAAAD6AG1e1JrAAAADElEQVQImWNgZGIGAAAOAAeCcsnOAAAAAElFTkSuQmCC"

// inspectContent is the MCP server's `inspect` answer.
func inspectContent() []any {
	return []any{
		map[string]any{"type": "text", "text": "A"},
		map[string]any{"type": "image", "data": pngBase64, "mimeType": "image/png"},
		map[string]any{"type": "text", "text": strings.Repeat("B", 20000)},
		map[string]any{"type": "image", "data": pngBase64, "mimeType": "image/png"},
		map[string]any{"type": "text", "text": "C"},
	}
}

// mcpServer is a minimal Streamable HTTP MCP server exposing one `inspect`
// tool that returns DSH's mixed content.
type mcpServer struct {
	content []any
	calls   int
}

func (s *mcpServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(message.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch message.Method {
		case "initialize":
			w.Header().Set("mcp-session-id", "sess-spill")
			result = map[string]any{
				"protocolVersion": mcpclient.LatestProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "spill-fake", "version": "1.0.0"},
			}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{
				"name": "inspect", "description": "Return text and screenshots",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			}}}
		case "tools/call":
			s.calls++
			content := s.content
			if content == nil {
				content = inspectContent()
			}
			result = map[string]any{"content": content}
		default:
			result = map[string]any{}
		}
		body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(message.ID), "result": result})
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write(body)
	})
}

// visionAdapter resolves an image-capable route and prices images through
// pricing (nil stands in for DSH's `imageRequestPricing` spy returning
// undefined).
type visionAdapter struct {
	pricing func([]llm.ContentBlock) []llm.LlmImageRequestPrice
}

func (visionAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	return func(func(llm.StreamChunk, error) bool) {}
}

func (visionAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{
		Provider: provider, ID: model, Name: model,
		InputModalities: []llm.ModelModality{llm.ModalityText, llm.ModalityImage},
	}}, nil
}

func (a visionAdapter) ImageRequestPricing(string, string) llm.LlmImageRequestPricing {
	if a.pricing == nil {
		return nil
	}
	return fixedPricing(a.pricing)
}

// fixedPricing adapts a pricing function to the runtime interface.
type fixedPricing func([]llm.ContentBlock) []llm.LlmImageRequestPrice

func (f fixedPricing) PriceImages(images []llm.ContentBlock) []llm.LlmImageRequestPrice {
	return f(images)
}

// durableImages is the attachment backend: every admitted image lands under
// /host so the fs double can map it into the sandbox.
type durableImages struct {
	attachment.Unsupported
	next int
}

func (d *durableImages) ImageLimits() attachment.ImageAttachmentLimits {
	return attachment.ImageAttachmentLimits{
		MaxImageBytes: 1024, MaxImagesPerMessage: 10, MaxMessageImageBytes: 10240,
		MaxImagePixels: 1024, MaxImageDimension: 1024,
		MediaTypes: []attachment.ImageMediaType{attachment.MediaPNG},
	}
}

func (d *durableImages) ValidateImage(attachment.SaveImageAttachment) error { return nil }

func (d *durableImages) SaveImages(inputs []attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	return attachment.SaveImagesDefault(d, inputs)
}

func (d *durableImages) SaveImage(input attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	d.next++
	id := strings.Repeat("0", 64)
	suffix := string(rune('0' + d.next))
	return attachment.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + id[:63] + suffix),
		MediaType:    input.MediaType, Bytes: len(input.Data), Width: 1, Height: 1,
	}, nil
}

func (d *durableImages) ReadImage(context.Context, attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	return attachment.StoredImageAttachment{}, nil
}

func (d *durableImages) ImageHostPath(ref attachment.ImageAttachmentRef) (string, bool, error) {
	return "/host/" + string(ref.AttachmentID) + ".png", true, nil
}

// objectAsMap decodes one JSON value into a generic map.
func objectAsMap(t *testing.T, value any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

// mcpWorld mounts the spine, the durable attachment backend, the vision route,
// a Streamable HTTP MCP server and the policy, mirroring DSH's `setup`.
type mcpWorld struct {
	*world
	logs   *warnCapture
	server *mcpServer
	client *cordis.Fiber
}

// mcpSetup mounts DSH's multimodal composition and returns the tool name.
func mcpSetup(t *testing.T, cap int, pricing func([]llm.ContentBlock) []llm.LlmImageRequestPrice) *mcpWorld {
	t.Helper()
	w, err := setup(t, map[string]any{"maxInlineTokens": float64(cap)}, true)
	if err != nil {
		t.Fatal(err)
	}
	store := &durableImages{}
	if _, err := w.root.Provide(attachment.Key, attachment.AttachmentStore(store)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.root.Provide(testFSKey, llm.ProcessPathMapper(routeProcessPaths{})); err != nil {
		t.Fatal(err)
	}
	runtime := llm.NewLlmRuntime(w.root)
	if _, err := w.root.Provide(llm.Key, runtime); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.RegisterAdapter(w.root, []string{"vision"}, visionAdapter{pricing: pricing}); err != nil {
		t.Fatal(err)
	}
	server := &mcpServer{}
	httpServer := httptest.NewServer(server.handler())
	t.Cleanup(httpServer.Close)
	client, err := mount(t, w.root, mcpclient.Plugin{}, map[string]any{
		"transport": "streamable-http", "serverName": "remote", "url": httpServer.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	logs := &warnCapture{}
	w.root.LoggerService().Exporter(logs)
	return &mcpWorld{world: w, logs: logs, server: server, client: client}
}

// awaitTool waits until the agent-visible tool list holds the MCP tool (the
// row registers it asynchronously, after the connection handshake).
func (m *mcpWorld) awaitTool(t *testing.T, agent *agenttest.Stub, name string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		all, err := m.tools.GetAll(agent)
		if err == nil {
			for _, tool := range all {
				if tool.Name == name {
					return
				}
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s was never registered", name)
}

// callMCP dispatches the MCP tool through the real batch pipeline (the tool is
// registered on the MCP row's own fiber, so the batch entry point is what the
// model-facing path uses).
func (m *mcpWorld) callMCP(t *testing.T, agent *agenttest.Stub) tools.ToolExecutionResult {
	t.Helper()
	batch, err := m.tools.Execute(tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{llm.ToolCallBlock("mixed-call", "mcp__remote__inspect", "{}")},
		Signal: context.Background(), Agent: agent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.Results) != 1 {
		t.Fatalf("results = %d", len(batch.Results))
	}
	return batch.Results[0].Result
}

// agentWithRoute builds one stub agent on the vision route.
func (m *mcpWorld) agentWithRoute(t *testing.T) *agenttest.Stub {
	t.Helper()
	agent := m.agent(t, "mixed-spill")
	agent.Options().Provider = "vision"
	agent.Options().Model = "vision"
	return agent
}

// TestMCPAdmissionRetainsOrderedEndImagesAndSavesReadableAddresses is DSH's
// `retains ordered end images and saves readable image addresses among the
// complete text`.
func TestMCPAdmissionRetainsOrderedEndImagesAndSavesReadableAddresses(t *testing.T) {
	m := mcpSetup(t, 1000, func(images []llm.ContentBlock) []llm.LlmImageRequestPrice {
		prices := make([]llm.LlmImageRequestPrice, len(images))
		for index := range images {
			prices[index] = llm.LlmImageRequestPrice{VisualTokens: 1, Text: ""}
		}
		return prices
	})
	agent := m.agentWithRoute(t)
	m.awaitTool(t, agent, "mcp__remote__inspect")
	result := m.callMCP(t, agent)
	if result.IsError {
		t.Fatalf("%+v (warnings: %v)", result.Error, m.logs.messages)
	}
	types := []string{}
	for _, block := range result.Content {
		types = append(types, block.Type)
	}
	eq(t, types, []string{"text", "image", "text", "image", "text"})

	// The admitted program value keeps the canonical block order with durable
	// attachment references in place of the raw base64 payloads.
	value := objectAsMap(t, result.Value)
	blocks, _ := value["content"].([]any)
	if len(blocks) != 5 {
		t.Fatalf("admitted value = %v", value["content"])
	}
	for _, index := range []int{1, 3} {
		member, _ := blocks[index].(map[string]any)
		ref, _ := member["attachment"].(map[string]any)
		if !strings.HasPrefix(member["type"].(string), "image") || ref["attachmentId"] == "" {
			t.Fatalf("block %d = %v", index, member)
		}
	}

	// The spilled full text carries an execution-readable address for every
	// image and never the base64 payload.
	if len(m.spill.saves) != 1 {
		t.Fatalf("saves = %d", len(m.spill.saves))
	}
	full := m.spill.saves[0].Content
	if !strings.Contains(full, strings.Repeat("B", 20000)) {
		t.Fatal("the complete text is missing from the saved artifact")
	}
	if strings.Contains(full, pngBase64) {
		t.Fatal("the saved artifact kept the raw base64 image data")
	}
	if got := strings.Count(full, `[Image: "/sandbox/`); got != 2 {
		t.Fatalf("image addresses = %d in %q", got, full)
	}
	if !strings.Contains(textOf(result.Content), "Full formatted result stored at: /spill/mcp__remote__inspect.txt") {
		t.Fatalf("locator missing: %s", textOf(result.Content))
	}
}

// TestMCPAdmissionOmitsAMiddleImageAsAWhole is DSH's `omits a middle image as
// a whole and leaves its address in the complete result`.
func TestMCPAdmissionOmitsAMiddleImageAsAWhole(t *testing.T) {
	m := mcpSetup(t, 200, func(images []llm.ContentBlock) []llm.LlmImageRequestPrice {
		prices := make([]llm.LlmImageRequestPrice, len(images))
		for index := range images {
			prices[index] = llm.LlmImageRequestPrice{VisualTokens: 100, Text: ""}
		}
		return prices
	})
	m.server.content = []any{
		map[string]any{"type": "text", "text": strings.Repeat("A", 4000)},
		map[string]any{"type": "image", "data": pngBase64, "mimeType": "image/png"},
		map[string]any{"type": "text", "text": strings.Repeat("C", 4000)},
	}
	agent := m.agentWithRoute(t)
	m.awaitTool(t, agent, "mcp__remote__inspect")
	result := m.callMCP(t, agent)
	if result.IsError {
		t.Fatalf("%+v (warnings: %v)", result.Error, m.logs.messages)
	}
	for _, block := range result.Content {
		if block.Type != llm.BlockText {
			t.Fatalf("an image survived with cap 200: %v", result.Content)
		}
	}
	if !strings.Contains(textOf(result.Content), "Omitted 1 images.") {
		t.Fatalf("omission notice missing: %s", textOf(result.Content))
	}
	if len(m.spill.saves) != 1 || !strings.Contains(m.spill.saves[0].Content, "[Image: ") {
		t.Fatalf("the saved artifact lost the omitted image's address: %+v", m.spill.saves)
	}
}

// TestKeepsOriginalImagesWhenTheirRecoveryPathsCannotBeResolved is DSH's
// `keeps original images when their recovery paths cannot be resolved` and
// `preserves images after the execution filesystem is unmounted`: without the
// fs mapping there is no sandbox address, so the image stays inline and the
// reason reaches the logger.
func TestKeepsOriginalImagesWhenTheirRecoveryPathsCannotBeResolved(t *testing.T) {
	cases := map[string]llm.ProcessPathMapper{
		// DSH's unmounted-filesystem variant: no fs service at all.
		"unmounted filesystem": nil,
		// DSH's `processPathFromHostPath` returning undefined.
		"unresolvable path": missingPaths{},
	}
	for name, mapper := range cases {
		t.Run(name, func(t *testing.T) {
			w, err := setup(t, map[string]any{"maxInlineTokens": 200}, true)
			if err != nil {
				t.Fatal(err)
			}
			imageSpine(t, w, mapper)
			logs := &warnCapture{}
			w.root.LoggerService().Exporter(logs)
			w.register(t, "inspect", []llm.ContentBlock{
				llm.TextBlock(strings.Repeat("A", 4000)), multimodalImage("sha256:" + strings.Repeat("7", 64)),
			})
			result := w.execute(t, agentOnRoute(t, w, "vision"), "inspect")
			eq(t, result.IsError, false)
			if !containsBlockType(result.Content, llm.BlockImage) {
				t.Fatalf("the image was dropped: %v", result.Content)
			}
			if !logs.contains("no readable attachment path") {
				t.Fatalf("warnings = %v", logs.messages)
			}
		})
	}
}

// TestKeepsOriginalImagesWithoutAVisualTokenCalculator is DSH's `keeps
// original images when the route has no visual token calculator`.
func TestKeepsOriginalImagesWithoutAVisualTokenCalculator(t *testing.T) {
	w, err := setup(t, map[string]any{"maxInlineTokens": 200}, true)
	if err != nil {
		t.Fatal(err)
	}
	routeSpine(t, w)
	// A route that resolves but declares no image pricing (DSH's spy returns
	// undefined for every model).
	runtime, _ := w.root.Get(llm.Key)
	if _, err := runtime.RegisterAdapter(w.root, []string{"text-only"}, noPricingAdapter{}); err != nil {
		t.Fatal(err)
	}
	logs := &warnCapture{}
	w.root.LoggerService().Exporter(logs)
	w.register(t, "inspect", []llm.ContentBlock{
		llm.TextBlock(strings.Repeat("A", 4000)), multimodalImage("sha256:" + strings.Repeat("8", 64)),
	})
	result := w.execute(t, agentOnRoute(t, w, "text-only"), "inspect")
	if !containsBlockType(result.Content, llm.BlockImage) {
		t.Fatalf("the image was dropped: %v", result.Content)
	}
	if !logs.contains("no image token calculator") {
		t.Fatalf("warnings = %v", logs.messages)
	}
}

// TestPreservesContentWhenTheImageCalculatorLosesAnOccurrence is DSH's
// `preserves content when the image calculator loses an occurrence`.
func TestPreservesContentWhenTheImageCalculatorLosesAnOccurrence(t *testing.T) {
	w, err := setup(t, map[string]any{"maxInlineTokens": 200}, true)
	if err != nil {
		t.Fatal(err)
	}
	routeSpine(t, w)
	runtime, _ := w.root.Get(llm.Key)
	if _, err := runtime.RegisterAdapter(w.root, []string{"lossy"}, lossyPricingAdapter{}); err != nil {
		t.Fatal(err)
	}
	logs := &warnCapture{}
	w.root.LoggerService().Exporter(logs)
	w.register(t, "inspect", []llm.ContentBlock{
		llm.TextBlock(strings.Repeat("A", 4000)), multimodalImage("sha256:" + strings.Repeat("9", 64)),
	})
	result := w.execute(t, agentOnRoute(t, w, "lossy"), "inspect")
	if !containsBlockType(result.Content, llm.BlockImage) {
		t.Fatalf("the image was dropped: %v", result.Content)
	}
	if !logs.contains("inconsistent occurrence count") {
		t.Fatalf("warnings = %v", logs.messages)
	}
}

// TestPreservesDirectImageResultsWithoutAnActiveModelRoute is DSH's
// `preserves direct programmatic image results without an active model route`.
func TestPreservesDirectImageResultsWithoutAnActiveModelRoute(t *testing.T) {
	w, err := setup(t, map[string]any{"maxInlineTokens": 200}, true)
	if err != nil {
		t.Fatal(err)
	}
	logs := &warnCapture{}
	w.root.LoggerService().Exporter(logs)
	image := multimodalImage("sha256:" + strings.Repeat("a", 64))
	w.register(t, "offline_image", []llm.ContentBlock{image})
	result := w.execute(t, nil, "offline_image")
	eq(t, result.IsError, false)
	eq(t, len(result.Content), 1)
	eq(t, result.Content[0].Type, llm.BlockImage)
	if !logs.contains("no image token calculator") {
		t.Fatalf("warnings = %v", logs.messages)
	}
}

// containsBlockType reports whether content holds one block of the given type.
func containsBlockType(content []llm.ContentBlock, blockType string) bool {
	for _, block := range content {
		if block.Type == blockType {
			return true
		}
	}
	return false
}

// missingPaths is the fs double of a service whose mapping refuses every path.
type missingPaths struct{}

func (missingPaths) ProcessPathFromHostPath(string) (string, bool) { return "", false }

// noPricingAdapter resolves a route without a visual token calculator.
type noPricingAdapter struct{}

func (noPricingAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	return func(func(llm.StreamChunk, error) bool) {}
}

// lossyPricingAdapter prices no occurrence at all (DSH's `priceImages: () => []`).
type lossyPricingAdapter struct{}

func (lossyPricingAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	return func(func(llm.StreamChunk, error) bool) {}
}

func (lossyPricingAdapter) ImageRequestPricing(string, string) llm.LlmImageRequestPricing {
	return fixedPricing(func([]llm.ContentBlock) []llm.LlmImageRequestPrice { return nil })
}

// spillBackend asserts the multimodal cases drive the same stub backend.
var _ spill.SpillStore = (*stubStore)(nil)

// imageSpine mounts the attachment host paths, the vision route with per-
// occurrence pricing, and (when mapper is non-nil) the fs mapping the full
// text projection needs.
func imageSpine(t *testing.T, w *world, mapper llm.ProcessPathMapper) {
	t.Helper()
	if _, err := w.root.Provide(testAttachmentsKey, llm.AttachmentHostPaths(routeAttachmentPaths{})); err != nil {
		t.Fatal(err)
	}
	if mapper != nil {
		if _, err := w.root.Provide(testFSKey, mapper); err != nil {
			t.Fatal(err)
		}
	}
	runtime := llm.NewLlmRuntime(w.root)
	if _, err := w.root.Provide(llm.Key, runtime); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.RegisterAdapter(w.root, []string{"vision"}, imagePricingAdapter{}); err != nil {
		t.Fatal(err)
	}
}

// agentOnRoute builds one stub agent on the given provider/model route.
func agentOnRoute(t *testing.T, w *world, provider string) *agenttest.Stub {
	t.Helper()
	agent := w.agent(t, "s1")
	agent.Options().Provider = provider
	agent.Options().Model = provider
	return agent
}
