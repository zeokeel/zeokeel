// Port of DSH packages/llm/llm-deepseek/tests/files.spec.ts.
//
// Messages Files requests: concurrent uploads and wire order, bounded recovery
// from stale file ids, request-wide inline fallback, and the budgets that
// decide it. DSH stubs `fetch` and the file store's methods; Go drives the real
// store through an HTTPDoer that routes Messages and Files requests.

package llmdeepseek

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	ext "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// scriptedTransport routes Messages and Files requests to per-test handlers and
// counts them.
type scriptedTransport struct {
	handle func(request *http.Request, body []byte) (*http.Response, error)

	mu        sync.Mutex
	counts    map[string]int
	byMethod  map[string]int
	messages  *http.Request
	body      []byte
	lastFiles *http.Request
}

func (s *scriptedTransport) Do(request *http.Request) (*http.Response, error) {
	body := []byte{}
	if request.Body != nil {
		var err error
		if body, err = io.ReadAll(request.Body); err != nil {
			return nil, err
		}
	}
	key := request.Method + " " + routeOf(request)
	s.mu.Lock()
	if s.counts == nil {
		s.counts = map[string]int{}
	}
	if s.byMethod == nil {
		s.byMethod = map[string]int{}
	}
	s.counts[key]++
	s.byMethod[request.Method]++
	if isFilesRoute(request, body) {
		s.lastFiles = request
	} else {
		s.messages, s.body = request, body
	}
	s.mu.Unlock()
	return s.handle(request, body)
}

// methodCount counts every request with method.
func (s *scriptedTransport) methodCount(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.byMethod[method]
}

// uploads counts every Files upload request.
func (s *scriptedTransport) uploads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts[http.MethodPost+" files"]
}

// lastMessages is the most recent Messages request and its body.
func (s *scriptedTransport) lastMessages() (*http.Request, []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.messages, append([]byte{}, s.body...)
}

// lastUpload is the most recent Files request.
func (s *scriptedTransport) lastUpload() *http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastFiles
}

func (s *scriptedTransport) count(method, route string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts[method+" "+route]
}

// routeOf classifies one request as "messages", "files", or "files/<id>".
func routeOf(request *http.Request) string {
	path := request.URL.Path
	if index := strings.Index(path, "/files"); index >= 0 {
		return path[index+1:]
	}
	if index := strings.Index(path, "/messages"); index >= 0 {
		return path[index+1:]
	}
	return path
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Status: http.StatusText(status),
		Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func successResponse() *http.Response {
	return &http.Response{StatusCode: 200, Status: "200 OK",
		Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sseText(textEvents())))}
}

// uploadResponse is the provider's accepted upload for one attachment digit.
func uploadResponse(digit string, bytes int) *http.Response {
	payload, _ := json.Marshal(map[string]any{
		"id": "file-" + digit, "type": "file", "size_bytes": bytes,
		"created_at": "2023-11-14T22:13:20.000Z", "filename": "dsh-" + digit + ".png", "mime_type": "image/png",
	})
	return jsonResponse(200, string(payload))
}

// harnessNow is the spec's fixed NOW: 2023-11-14T22:13:20Z in Unix
// milliseconds, matching the created_at the fake uploads report.
const harnessNow = 1_700_000_000_000

// uploadedDigit reads the attachment digest prefix from the multipart upload.
var uploadName = regexp.MustCompile(`filename="dsh-([0-9a-z])`)

func uploadedDigit(body []byte) string {
	match := uploadName.FindSubmatch(body)
	if match == nil {
		return ""
	}
	return string(match[1])
}

func isFilesRoute(request *http.Request, body []byte) bool {
	return uploadedDigit(body) != "" || strings.Contains(request.URL.Path, "/files")
}

// filesHarness is the spec's `harness()`: a real adapter, real file store, and
// a fake attachment projection.
type filesHarness struct {
	t         *testing.T
	transport *scriptedTransport
	store     *DeepSeekFileStore
	adapter   *DeepSeekAdapter[conn]

	clock atomic.Int64
	mu    sync.Mutex
	reads []llm.ImageAttachmentRef

	prepares int
}

// harnessOptions are the per-test knobs of the spec's harness.
type harnessOptions struct {
	config        Options
	revoked       context.Context
	files         func(request *http.Request, body []byte) (*http.Response, error)
	messages      func(request *http.Request, body []byte) (*http.Response, error)
	store         func(*filesHarness) *DeepSeekFileStore
	attachments   attachment.AttachmentStore
	imageAccess   func(attachment.AttachmentStore, llm.ImageAttachmentRef) *llm.ImageAttachmentAccess
	noAttachments bool
}

func newFilesHarness(t *testing.T, options harnessOptions) *filesHarness {
	t.Helper()
	h := &filesHarness{t: t}
	h.clock.Store(harnessNow)
	config := Options{"baseURL": "https://gateway.example/custom"}
	for key, value := range options.config {
		config[key] = value
	}
	h.transport = &scriptedTransport{counts: map[string]int{}}
	files := options.files
	if files == nil {
		files = func(_ *http.Request, body []byte) (*http.Response, error) {
			return uploadResponse(uploadedDigit(body), 3), nil
		}
	}
	messages := options.messages
	if messages == nil {
		messages = func(*http.Request, []byte) (*http.Response, error) { return successResponse(), nil }
	}
	h.transport.handle = func(request *http.Request, body []byte) (*http.Response, error) {
		if isFilesRoute(request, body) {
			return files(request, body)
		}
		return messages(request, body)
	}
	if options.store != nil {
		h.store = options.store(h)
	}
	if h.store == nil {
		h.store = NewDeepSeekFileStore(FileStoreOptions{
			Index:      NewDeepSeekUploadIndex(t.TempDir() + "/index.json"),
			HTTPClient: h.transport,
			Now:        func() float64 { return float64(h.clock.Load()) },
		})
	}
	attachments := options.attachments
	if attachments == nil {
		attachments = &countingAttachments{harness: h}
	}
	access := options.imageAccess
	if access == nil {
		access = func(attachment.AttachmentStore, llm.ImageAttachmentRef) *llm.ImageAttachmentAccess {
			return &llm.ImageAttachmentAccess{ReadonlyPath: "/workspace/image.png"}
		}
	}
	dependencies := DeepSeekAdapterOptions[conn]{
		Options: func() (conn, error) { return ResolveAdapterOptions(config, nil) },
		ResolveAuth: func(context.Context, conn, string) (*DeepSeekRequestAuth, error) {
			return &DeepSeekRequestAuth{Headers: map[string]string{"x-api-key": "test-key"}, Revoked: options.revoked}, nil
		},
		ResolveUserID:      func() string { return "test-user" },
		ResolveImageAccess: access,
		ResolveFiles:       func() *DeepSeekFileStore { return h.store },
		PrepareExtensions: func(ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtensions, error) {
			h.mu.Lock()
			h.prepares++
			h.mu.Unlock()
			return &ext.PreparedDeepSeekLlmApiExtensions{Fields: map[string]any{}}, nil
		},
		HTTPClient: h.transport,
	}
	if !options.noAttachments {
		dependencies.ResolveAttachments = func() attachment.AttachmentStore { return attachments }
	}
	h.adapter = NewDeepSeekAdapter(dependencies)
	return h
}

// setNow moves the store clock, which invalidates indexed mappings whose
// refresh margin has passed.
func (h *filesHarness) setNow(milliseconds float64) { h.clock.Store(int64(milliseconds)) }

func (h *filesHarness) prepareCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.prepares
}

func (h *filesHarness) readRefs() []llm.ImageAttachmentRef {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]llm.ImageAttachmentRef{}, h.reads...)
}

// countingAttachments projects every reference to a request version whose
// variant id keeps the attachment digit, so distinct images never share an
// upload.
type countingAttachments struct {
	attachment.Unsupported
	harness *filesHarness
}

func (c *countingAttachments) ImageLimits() attachment.ImageAttachmentLimits {
	panic("unexpected image policy read")
}

func (c *countingAttachments) ValidateImage(attachment.SaveImageAttachment) error {
	panic("unexpected image validation")
}

func (c *countingAttachments) SaveImages([]attachment.SaveImageAttachment) ([]llm.ImageAttachmentRef, error) {
	panic("unexpected image save")
}

func (c *countingAttachments) SaveImage(attachment.SaveImageAttachment) (llm.ImageAttachmentRef, error) {
	panic("unexpected image save")
}

func (c *countingAttachments) ReadImage(context.Context, llm.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	panic("unexpected original image read")
}

func (c *countingAttachments) ReadImageRequest(ctx context.Context, ref llm.ImageAttachmentRef, _ llm.ImageRequestTarget) (llm.RequestImageAttachment, error) {
	c.harness.mu.Lock()
	c.harness.reads = append(c.harness.reads, ref)
	c.harness.mu.Unlock()
	text := string(ref.AttachmentID)
	digit := text[len("sha256:") : len("sha256:")+1]
	return llm.RequestImageAttachment{
		VariantID: llm.ImageVariantID("sha256:" + strings.Repeat(digit, 64)), Attachment: ref,
		Data: []byte{1, 2, 3}, MediaType: llm.ImagePNG, Bytes: 3, Width: ref.Width, Height: ref.Height,
		Depth: "uchar", Space: "srgb",
	}, nil
}

// imagesRef builds a reference whose digest is repeated digit.
func imagesRef(digit string) llm.ImageAttachmentRef {
	return llm.ImageAttachmentRef{AttachmentID: llm.AttachmentID("sha256:" + strings.Repeat(digit, 64)),
		MediaType: llm.ImagePNG, Width: 1, Height: 1, Bytes: 3}
}

func (h *filesHarness) request(refs []llm.ImageAttachmentRef) *llm.GenerateOptions {
	content := make([]llm.ContentBlock, 0, len(refs))
	for _, ref := range refs {
		content = append(content, llm.ImageBlock(ref))
	}
	return h.options("deepseek-flash", []llm.Message{llm.CreateUserMessage(content, llm.MessageSource{Kind: llm.SourceUser})})
}

func (h *filesHarness) options(model string, messages []llm.Message, overrides ...func(*llm.GenerateOptions)) *llm.GenerateOptions {
	options := &llm.GenerateOptions{Provider: "deepseek-official", Model: model, Messages: messages}
	for _, override := range overrides {
		override(options)
	}
	return options
}

var fileIDPattern = regexp.MustCompile(`"file_id":"([^"]+)"`)

func fileIDOrder(body []byte) []string {
	matches := fileIDPattern.FindAllSubmatch(body, -1)
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		out = append(out, string(match[1]))
	}
	return out
}

func messagesBody(t *testing.T, request *http.Request, body []byte) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return value
}

func postPath(request *http.Request) string { return request.URL.Path }

// TestBoundsConcurrentUploadsAndPreservesWireOrder ports "bounds concurrent
// uploads and preserves wire order with concurrency %s".
func TestBoundsConcurrentUploadsAndPreservesWireOrder(t *testing.T) {
	for _, limit := range []int{0, 1} {
		name := "default"
		if limit != 0 {
			name = "one"
		}
		t.Run(name, func(t *testing.T) {
			started := make(chan string, 8)
			release := make(chan struct{})
			config := Options{}
			parallel := MaxFileUploadConcurrency
			if limit != 0 {
				config["fileUploadConcurrency"] = limit
				parallel = limit
			}
			h := newFilesHarness(t, harnessOptions{
				config: config,
				files: func(request *http.Request, body []byte) (*http.Response, error) {
					digit := uploadedDigit(body)
					started <- digit
					select {
					case <-release:
					case <-request.Context().Done():
						return nil, request.Context().Err()
					}
					return uploadResponse(digit, 3), nil
				},
			})
			images := []llm.ImageAttachmentRef{imagesRef("a"), imagesRef("b"), imagesRef("c"), imagesRef("d")}
			options := h.request(append(append([]llm.ImageAttachmentRef{}, images...), images[0]))

			done := make(chan error, 1)
			go func() {
				_, err := collect(h.adapter.Stream(options))
				done <- err
			}()
			order := []string{}
			for i := 0; i < parallel; i++ {
				order = append(order, <-started)
			}
			if got := h.transport.count(http.MethodPost, "files"); got != parallel {
				t.Fatalf("concurrent uploads %d want %d (%v)", got, parallel, order)
			}
			for i := parallel; i < len(images); i++ {
				release <- struct{}{}
				order = append(order, <-started)
			}
			for i := 0; i < parallel; i++ {
				release <- struct{}{}
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if got := h.transport.count(http.MethodPost, "files"); got != len(images) {
				t.Fatalf("uploads %d want %d", got, len(images))
			}
			body := h.harnessBody()
			want := []string{"file-a", "file-b", "file-c", "file-d", "file-a"}
			if got := fileIDOrder(body); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Fatalf("%v want %v", got, want)
			}
		})
	}
}

// harnessBody returns the encoded Messages request the adapter most recently
// sent.
func (h *filesHarness) harnessBody() []byte {
	_, body := h.transport.lastMessages()
	return body
}

// TestCancelsSiblingUploadsAndLeavesQueuedImagesForInlineFallback ports the
// spec case of the same name.
func TestCancelsSiblingUploadsAndLeavesQueuedImagesForInlineFallback(t *testing.T) {
	started := make(chan string, 8)
	gateOpen := make(chan struct{})
	h := newFilesHarness(t, harnessOptions{
		files: func(request *http.Request, body []byte) (*http.Response, error) {
			digit := uploadedDigit(body)
			started <- digit
			<-gateOpen
			if digit == "a" {
				return jsonResponse(404, `{"error":{"message":"no such upload"}}`), nil
			}
			<-request.Context().Done()
			return nil, request.Context().Err()
		},
	})
	images := []llm.ImageAttachmentRef{imagesRef("a"), imagesRef("b"), imagesRef("c"), imagesRef("d")}
	done := make(chan error, 1)
	go func() {
		_, err := collect(h.adapter.Stream(h.request(images)))
		done <- err
	}()
	for i := 0; i < MaxFileUploadConcurrency; i++ {
		<-started
	}
	close(gateOpen)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := h.transport.count(http.MethodPost, "files"); got != 3 {
		t.Fatalf("uploads %d want 3", got)
	}
	if got := strings.Count(string(h.harnessBody()), `"type":"base64"`); got != 4 {
		t.Fatalf("inline images %d want 4: %s", got, h.harnessBody())
	}
}

// TestKeepsNestedToolResultImagesInOrderAndSendsOnlyFilesIDs ports the spec
// case of the same name.
func TestKeepsNestedToolResultImagesInOrderAndSendsOnlyFilesIDs(t *testing.T) {
	h := newFilesHarness(t, harnessOptions{})
	ref := imagesRef("a")
	messages := []llm.Message{
		llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("hello")}, llm.MessageSource{Kind: llm.SourceUser}),
		llm.CreateAssistantMessage([]llm.ContentBlock{llm.ToolCallBlock("image-tool", "read_image", "{}")},
			llm.AssistantProviderMetadata{Provider: "deepseek-official", Model: "deepseek-flash"}),
		llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: "image-tool",
			Content: []llm.ContentBlock{llm.ImageBlock(ref), llm.ImageBlock(ref)}}),
	}
	if _, err := collect(h.adapter.Stream(h.options("deepseek-flash", messages))); err != nil {
		t.Fatal(err)
	}
	reads := h.readRefs()
	if len(reads) != 1 || reads[0].AttachmentID != ref.AttachmentID {
		t.Fatalf("%v", reads)
	}
	if h.transport.count(http.MethodPost, "files/messages") != 0 {
		t.Fatal("unexpected upload route")
	}
	upload := h.transport.lastUpload()
	if upload == nil || upload.URL.String() != "https://gateway.example/custom/v1/files" ||
		upload.Header.Get("x-api-key") != "test-key" {
		t.Fatalf("%+v", upload)
	}
	request, _ := h.transport.lastMessages()
	if request == nil || request.URL.String() != "https://gateway.example/custom/v1/messages" {
		t.Fatalf("%+v", request)
	}
	if got := request.Header.Get("anthropic-beta"); got != MessagesFilesBeta {
		t.Fatalf("anthropic-beta %q", got)
	}
	body := h.harnessBody()
	payload := messagesBody(t, request, body)
	content := payload["messages"].([]any)[2].(map[string]any)["content"].([]any)
	tool := content[0].(map[string]any)
	if tool["type"] != "tool_result" {
		t.Fatalf("%+v", tool)
	}
	parts := tool["content"].([]any)
	if len(parts) != 4 {
		t.Fatalf("%+v", parts)
	}
	if text := parts[0].(map[string]any); text["type"] != "text" || !strings.Contains(text["text"].(string), "/workspace/image.png") {
		t.Fatalf("%+v", text)
	}
	for _, index := range []int{1, 3} {
		image := parts[index].(map[string]any)
		source := image["source"].(map[string]any)
		if image["type"] != "image" || source["type"] != "file" || source["file_id"] != "file-a" {
			t.Fatalf("%+v", image)
		}
	}
	if strings.Contains(string(body), "base64") {
		t.Fatal("inline image bytes were sent")
	}
}

// TestInvalidatesTheNamedStaleIDOnce ports "invalidates the named stale id once
// and prepares extensions for each HTTP attempt".
func TestInvalidatesTheNamedStaleIDOnce(t *testing.T) {
	attempts := atomic.Int64{}
	h := newFilesHarness(t, harnessOptions{
		messages: func(*http.Request, []byte) (*http.Response, error) {
			if attempts.Add(1) == 1 {
				return jsonResponse(400, `{"error":{"type":"invalid_request_error","message":"file-a expired"}}`), nil
			}
			return successResponse(), nil
		},
	})
	if _, err := collect(h.adapter.Stream(h.request([]llm.ImageAttachmentRef{imagesRef("a"), imagesRef("c")}))); err != nil {
		t.Fatal(err)
	}
	if got := h.transport.count(http.MethodPost, "messages"); got != 2 {
		t.Fatalf("messages %d want 2", got)
	}
	if got := h.prepareCount(); got != 2 {
		t.Fatalf("prepares %d want 2", got)
	}
	// Only the named stale mapping is invalidated, so the retry re-uploads it
	// and reuses the other durable mapping.
	if got := h.transport.count(http.MethodPost, "files"); got != 3 {
		t.Fatalf("uploads %d want 3", got)
	}
}

// TestInvalidatesAllReferencedMappingsWhenNoStaleIDIsNamed ports the spec case
// of the same name.
func TestInvalidatesAllReferencedMappingsWhenNoStaleIDIsNamed(t *testing.T) {
	h := newFilesHarness(t, harnessOptions{
		messages: func(*http.Request, []byte) (*http.Response, error) {
			return jsonResponse(400, `{"error":{"message":"file id not found"}}`), nil
		},
	})
	_, err := collect(h.adapter.Stream(h.request([]llm.ImageAttachmentRef{imagesRef("a"), imagesRef("c")})))
	wantCode(t, err, "INVALID_REQUEST")
	if got := h.transport.count(http.MethodPost, "messages"); got != 2 {
		t.Fatalf("messages %d want 2", got)
	}
	if got := h.transport.count(http.MethodPost, "files"); got != 4 {
		t.Fatalf("uploads %d want 4", got)
	}
	if strings.Contains(string(h.harnessBody()), "base64") {
		t.Fatal("inline bytes were retried")
	}
}

// TestAttributesNormalizedImageRejectionWithoutInlineRetry ports the spec case
// of the same name.
func TestAttributesNormalizedImageRejectionWithoutInlineRetry(t *testing.T) {
	h := newFilesHarness(t, harnessOptions{
		messages: func(*http.Request, []byte) (*http.Response, error) {
			return jsonResponse(400, `{"error":{"type":"invalid_request_error","message":"invalid image file-a"}}`), nil
		},
	})
	_, err := collect(h.adapter.Stream(h.request([]llm.ImageAttachmentRef{imagesRef("a")})))
	wantCode(t, err, "INVALID_REQUEST")
	if !strings.Contains(err.Error(), "message 1, image 1") {
		t.Fatalf("%v", err)
	}
	if got := h.transport.count(http.MethodPost, "messages"); got != 1 {
		t.Fatalf("messages %d want 1", got)
	}
	if got := h.transport.count(http.MethodPost, "files"); got != 1 {
		t.Fatalf("uploads %d want 1", got)
	}
}

// TestSwitchesEveryRetainedImageToInlineAfterPartialUploadFailure ports the
// spec case of the same name.
func TestSwitchesEveryRetainedImageToInlineAfterPartialUploadFailure(t *testing.T) {
	h := newFilesHarness(t, harnessOptions{
		files: func(request *http.Request, body []byte) (*http.Response, error) {
			if uploadedDigit(body) == "c" {
				return jsonResponse(404, `{"error":{"message":"no such endpoint"}}`), nil
			}
			return uploadResponse(uploadedDigit(body), 3), nil
		},
	})
	if _, err := collect(h.adapter.Stream(h.request([]llm.ImageAttachmentRef{imagesRef("a"), imagesRef("c")}))); err != nil {
		t.Fatal(err)
	}
	body := string(h.harnessBody())
	if got := strings.Count(body, `"type":"base64"`); got != 2 {
		t.Fatalf("inline images %d want 2: %s", got, body)
	}
	if strings.Contains(body, "file_id") {
		t.Fatal("file ids were sent")
	}
	if request, _ := h.transport.lastMessages(); request.Header.Get("anthropic-beta") != "" {
		t.Fatal("files beta header was sent")
	}
	if got := h.prepareCount(); got != 1 {
		t.Fatalf("prepares %d want 1", got)
	}
}

// TestAppliesTighterInlineBudgetOnlyAfterFilesFailure ports the spec case of
// the same name.
func TestAppliesTighterInlineBudgetOnlyAfterFilesFailure(t *testing.T) {
	failing := false
	h := newFilesHarness(t, harnessOptions{
		config: Options{
			"maxInlineRequestImageBytes": 4, "inlineImageOffloadByteQuantum": 1,
			"maxImagesPerRequest": 2, "imageOffloadCountQuantum": 1,
		},
		files: func(request *http.Request, body []byte) (*http.Response, error) {
			if failing {
				return jsonResponse(404, `{"error":{"message":"no such endpoint"}}`), nil
			}
			return uploadResponse(uploadedDigit(body), 3), nil
		},
	})
	original := h.request([]llm.ImageAttachmentRef{imagesRef("a"), imagesRef("c")})
	saved, _ := json.Marshal(original.Messages)
	if _, err := collect(h.adapter.Stream(original)); err != nil {
		t.Fatal(err)
	}
	if got := len(fileIDOrder(h.harnessBody())); got != 2 {
		t.Fatalf("file ids %d want 2", got)
	}
	failing = true
	// The next request re-resolves the images: their indexed mappings have
	// outlived the refresh margin, so the failing endpoint is contacted again.
	h.setNow(harnessNow + DefaultFileExpirySeconds*1000 + 1)
	_, err := collect(h.adapter.Stream(original))
	wantCode(t, err, llm.ImageOffloadRequiredCode)
	if got := h.transport.count(http.MethodPost, "messages"); got != 1 {
		t.Fatalf("messages %d want 1", got)
	}
	offloaded := llm.ImageBlock(imagesRef("a"))
	offloaded.Offloaded = true
	third := h.options("deepseek-flash", []llm.Message{llm.CreateUserMessage(
		[]llm.ContentBlock{offloaded, llm.ImageBlock(imagesRef("c"))}, llm.MessageSource{Kind: llm.SourceUser})})
	if _, err := collect(h.adapter.Stream(third)); err != nil {
		t.Fatal(err)
	}
	fallback := string(h.harnessBody())
	if got := strings.Count(fallback, `"type":"base64"`); got != 1 {
		t.Fatalf("inline images %d want 1: %s", got, fallback)
	}
	if !strings.Contains(fallback, "image omitted to fit request image limits") {
		t.Fatal(fallback)
	}
	again, _ := json.Marshal(original.Messages)
	if string(again) != string(saved) {
		t.Fatal("the caller's messages were mutated")
	}
}

// TestReadsAndPricesOnlyRetainedOccurrences ports the spec case of the same
// name.
func TestReadsAndPricesOnlyRetainedOccurrences(t *testing.T) {
	h := newFilesHarness(t, harnessOptions{config: Options{
		"maxRequestFilesBytes": 3, "imageOffloadByteQuantum": 1,
		"maxImagesPerRequest": 2, "imageOffloadCountQuantum": 1,
	}})
	offloaded := llm.ImageBlock(imagesRef("a"))
	offloaded.Offloaded = true
	content := []llm.ContentBlock{offloaded, llm.ImageBlock(imagesRef("c"))}
	if _, err := collect(h.adapter.Stream(h.options("deepseek-flash", []llm.Message{
		llm.CreateUserMessage(content, llm.MessageSource{Kind: llm.SourceUser})}))); err != nil {
		t.Fatal(err)
	}
	reads := h.readRefs()
	if len(reads) != 1 || reads[0].AttachmentID != imagesRef("c").AttachmentID {
		t.Fatalf("%v", reads)
	}
	prices := h.adapter.ImageRequestPricing("deepseek-official", "deepseek-flash").PriceImages(content)
	if len(prices) != 2 || prices[0].VisualTokens != 0 || prices[1].VisualTokens <= 0 {
		t.Fatalf("%+v", prices)
	}
}

// TestRequiresDurableOffloadOfRepeatedOccurrencesBeforeUpload ports the spec
// table of the same name.
func TestRequiresDurableOffloadOfRepeatedOccurrencesBeforeUpload(t *testing.T) {
	for _, config := range []Options{
		{"maxRequestFilesBytes": 5, "imageOffloadByteQuantum": 1, "maxImagesPerRequest": 2, "imageOffloadCountQuantum": 1},
		{"maxRequestFilesBytes": 100, "imageOffloadByteQuantum": 1, "maxImagesPerRequest": 1, "imageOffloadCountQuantum": 1},
	} {
		h := newFilesHarness(t, harnessOptions{config: config})
		original := h.request([]llm.ImageAttachmentRef{imagesRef("a"), imagesRef("a")})
		saved, _ := json.Marshal(original.Messages)
		_, err := collect(h.adapter.Stream(original))
		wantCode(t, err, llm.ImageOffloadRequiredCode)
		if failure := llmFailure(t, err); failure.OffloadImages == nil || *failure.OffloadImages != 1 {
			t.Fatalf("%+v", failure)
		}
		if len(h.readRefs()) != 1 {
			t.Fatalf("reads %v", h.readRefs())
		}
		if got := h.transport.count(http.MethodPost, "files"); got != 0 {
			t.Fatalf("uploads %d want 0", got)
		}
		if got := h.transport.count(http.MethodPost, "messages"); got != 0 {
			t.Fatalf("messages %d want 0", got)
		}
		again, _ := json.Marshal(original.Messages)
		if string(again) != string(saved) {
			t.Fatal("messages were mutated")
		}
	}
}

// llmFailure extracts the failure facts of one error.
func llmFailure(t *testing.T, err error) llm.LlmFailure {
	t.Helper()
	var carrier llm.LlmFailureCarrier
	if err == nil {
		t.Fatal("want a failure")
	}
	if !errors.As(err, &carrier) {
		t.Fatalf("%v", err)
	}
	return carrier.LlmFailure()
}

// TestUsesExactPreparedBytesWhenTheDurableReferenceFitsTheFilesBudget ports the
// spec case of the same name.
func TestUsesExactPreparedBytesWhenTheDurableReferenceFitsTheFilesBudget(t *testing.T) {
	h := newFilesHarness(t, harnessOptions{
		config: Options{"maxRequestFilesBytes": 3, "imageOffloadByteQuantum": 1, "imageOffloadCountQuantum": 1},
		attachments: &projectedAttachments{read: func(context.Context, llm.ImageAttachmentRef, llm.ImageRequestTarget) (llm.RequestImageAttachment, error) {
			return llm.RequestImageAttachment{
				VariantID: llm.ImageVariantID("sha256:" + strings.Repeat("a", 64)), Attachment: imagesRef("a"),
				Data: []byte{1, 2, 3, 4}, MediaType: llm.ImagePNG, Bytes: 4, Width: 1, Height: 1, Depth: "uchar", Space: "srgb",
			}, nil
		}},
	})
	_, err := collect(h.adapter.Stream(h.request([]llm.ImageAttachmentRef{imagesRef("a")})))
	wantCode(t, err, llm.ImageOffloadRequiredCode)
	if got := h.transport.count(http.MethodPost, "files"); got != 0 {
		t.Fatalf("uploads %d want 0", got)
	}
}

// TestProjectsNestedLoggedOffloadsWithoutAttachmentServiceOrVisionModel ports
// the spec case of the same name.
func TestProjectsNestedLoggedOffloadsWithoutAttachmentServiceOrVisionModel(t *testing.T) {
	offloaded := llm.ImageBlock(imagesRef("a"))
	offloaded.Offloaded = true
	messages := []llm.Message{llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: "offloaded",
		Content: []llm.ContentBlock{offloaded}})}
	connection := mustConnection(t, Options{})
	prepared, versions, err := prepareImages(context.Background(), messages, connection, "text-model", nil,
		func(llm.ImageAttachmentRef) *llm.ImageAttachmentAccess {
			return &llm.ImageAttachmentAccess{ReadonlyPath: "/workspace/image.png"}
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(versions.versions) != 0 {
		t.Fatalf("%d versions", len(versions.versions))
	}
	if len(prepared[0].Content) != 1 || prepared[0].Content[0].Type != llm.BlockText ||
		!strings.Contains(prepared[0].Content[0].Text, "image omitted to fit request image limits") {
		t.Fatalf("%+v", prepared[0].Content)
	}
	encoded, _ := json.Marshal(prepared)
	if !strings.Contains(string(encoded), "/workspace/image.png") {
		t.Fatal(string(encoded))
	}
	if len(messages[0].Content) != 1 || !messages[0].Content[0].Offloaded {
		t.Fatal("history was mutated")
	}
}

// TestFallsBackWhenTheFilesDeadlineExpires ports the first half of the spec
// case "falls back when the Files deadline expires but never converts caller
// cancellation into another request".
func TestFallsBackWhenTheFilesDeadlineExpires(t *testing.T) {
	h := newFilesHarness(t, harnessOptions{
		config: Options{"filesApiTimeoutMs": 20},
		files: func(request *http.Request, body []byte) (*http.Response, error) {
			<-request.Context().Done()
			return nil, request.Context().Err()
		},
	})
	if _, err := collect(h.adapter.Stream(h.request([]llm.ImageAttachmentRef{imagesRef("a")}))); err != nil {
		t.Fatal(err)
	}
	if got := h.transport.count(http.MethodPost, "messages"); got != 1 {
		t.Fatalf("messages %d want 1", got)
	}
}

// TestCallerCancellationNeverBecomesAnotherRequest ports the second half of the
// same spec case: a caller abort while the upload waits ends the request
// without sending anything. It uses a fresh store because the Go store records
// the upload timeout above as a request-level skip for that namespace.
func TestCallerCancellationNeverBecomesAnotherRequest(t *testing.T) {
	entered := make(chan struct{}, 1)
	h := newFilesHarness(t, harnessOptions{
		files: func(request *http.Request, body []byte) (*http.Response, error) {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-request.Context().Done()
			return nil, request.Context().Err()
		},
	})
	controller, cancel := context.WithCancel(context.Background())
	defer cancel()
	options := h.request([]llm.ImageAttachmentRef{imagesRef("a")})
	options.Signal = controller
	done := make(chan error, 1)
	go func() {
		_, err := collect(h.adapter.Stream(options))
		done <- err
	}()
	<-entered
	cancel()
	wantCode(t, <-done, "ABORTED")
	if got := h.transport.count(http.MethodPost, "messages"); got != 0 {
		t.Fatalf("messages %d want 0", got)
	}
}

// TestEndsPendingUploadWithWithdrawnCredential ports "ends a pending upload
// with its withdrawn credential and sends no request".
func TestEndsPendingUploadWithWithdrawnCredential(t *testing.T) {
	revoked, withdraw := context.WithCancel(context.Background())
	defer withdraw()
	uploading := make(chan struct{}, 1)
	h := newFilesHarness(t, harnessOptions{
		revoked: revoked,
		files: func(request *http.Request, body []byte) (*http.Response, error) {
			select {
			case uploading <- struct{}{}:
			default:
			}
			<-request.Context().Done()
			return nil, request.Context().Err()
		},
	})
	done := make(chan error, 1)
	go func() {
		_, err := collect(h.adapter.Stream(h.request([]llm.ImageAttachmentRef{imagesRef("a")})))
		done <- err
	}()
	<-uploading
	withdraw()
	wantCode(t, <-done, "TRANSPORT")
	if got := h.transport.count(http.MethodPost, "messages"); got != 0 {
		t.Fatalf("messages %d want 0", got)
	}
}

// TestClassifiesFilesRecoveryOnlyFromProviderErrorFields ports the spec case of
// the same name.
func TestClassifiesFilesRecoveryOnlyFromProviderErrorFields(t *testing.T) {
	for _, c := range []struct {
		raw  any
		want string
	}{
		{map[string]any{"extra": "file-a expired", "error": map[string]any{"message": "invalid request"}}, "invalid request"},
		{map[string]any{"error": map[string]any{"code": "file_not_found", "type": "invalid_request_error", "message": "missing"}}, "file_not_found invalid_request_error missing"},
		{map[string]any{"error": "file-a expired"}, ""},
		{nil, ""},
	} {
		if got := ProviderErrorDetail(c.raw); got != c.want {
			t.Fatalf("%v: %q want %q", c.raw, got, c.want)
		}
	}
}

// sortedIDs is a test convenience for unordered comparisons.
func sortedIDs(ids []string) []string {
	out := append([]string{}, ids...)
	sort.Strings(out)
	return out
}

var _ = sortedIDs
var _ = postPath
