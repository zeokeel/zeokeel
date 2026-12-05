// Port of DSH packages/acp/acp/tests/harness.ts.
//
// Go-only placement: DSH keeps the bridge harness in `tests/harness.ts` and
// every spec imports it. Go test files cannot be imported across packages, so
// the harness lives in this package's test files.

package acp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tokenmeter "github.com/zeokeel/zeokeel/packages/llm/token-meter"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// testImageLimits is DSH's `IMAGE_LIMITS` fixture.
var testImageLimits = attachment.ImageAttachmentLimits{
	MaxImageBytes:        1024,
	MaxImagesPerMessage:  4,
	MaxMessageImageBytes: 2048,
	MaxImagePixels:       1024,
	MaxImageDimension:    2000,
	MediaTypes:           []attachment.ImageMediaType{"image/png", "image/jpeg", "image/webp", "image/gif"},
}

// fakeAttachmentStore is DSH's `MemoryAttachmentStore`: a content-addressed
// in-memory store with the two observation hooks the specs use to interleave
// validation and reads.
type fakeAttachmentStore struct {
	attachment.Unsupported

	mu             sync.Mutex
	saved          []attachment.SaveImageAttachment
	objects        map[attachment.AttachmentID]attachment.StoredImageAttachment
	beforeValidate func()
	beforeRead     func() error
	// failNextSave rejects the next image batch (DSH's
	// `vi.spyOn(attachments, 'saveImages').mockRejectedValueOnce`).
	failNextSave error
}

func newFakeAttachmentStore() *fakeAttachmentStore {
	return &fakeAttachmentStore{objects: map[attachment.AttachmentID]attachment.StoredImageAttachment{}}
}

// ImageLimits implements attachment.AttachmentStore.
func (s *fakeAttachmentStore) ImageLimits() attachment.ImageAttachmentLimits { return testImageLimits }

// ValidateImage implements attachment.AttachmentStore.
func (s *fakeAttachmentStore) ValidateImage(input attachment.SaveImageAttachment) error {
	s.mu.Lock()
	hook := s.beforeValidate
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	if len(input.Data) == 0 {
		return attachment.NewAttachmentError("Image is empty.", "INVALID_IMAGE", nil)
	}
	return nil
}

// SaveImages implements attachment.AttachmentStore.
func (s *fakeAttachmentStore) SaveImages(inputs []attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	s.mu.Lock()
	refusal := s.failNextSave
	s.failNextSave = nil
	s.mu.Unlock()
	if refusal != nil {
		return nil, refusal
	}
	return attachment.SaveImagesDefault(s, inputs)
}

// SaveImage implements attachment.AttachmentStore.
func (s *fakeAttachmentStore) SaveImage(input attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	refs, err := s.SaveImages([]attachment.SaveImageAttachment{input})
	if err != nil {
		return attachment.ImageAttachmentRef{}, err
	}
	return refs[0], nil
}

// ReadImage implements attachment.AttachmentStore.
func (s *fakeAttachmentStore) ReadImage(_ context.Context, ref attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	s.mu.Lock()
	hook := s.beforeRead
	stored, ok := s.objects[ref.AttachmentID]
	s.mu.Unlock()
	if hook != nil {
		if err := hook(); err != nil {
			return attachment.StoredImageAttachment{}, err
		}
	}
	if !ok {
		return attachment.StoredImageAttachment{}, attachment.NewAttachmentError("Attachment object is missing.", "ATTACHMENT_NOT_FOUND", nil)
	}
	return attachment.StoredImageAttachment{Ref: stored.Ref, Data: append([]byte{}, stored.Data...)}, nil
}

// savedCount reports how many images the store committed.
func (s *fakeAttachmentStore) savedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.saved)
}

// commit stores one image exactly like DSH's MemoryAttachmentStore.
func (s *fakeAttachmentStore) commit(data []byte, mediaType attachment.ImageMediaType) attachment.ImageAttachmentRef {
	sum := sha256.Sum256(data)
	id := attachment.AttachmentID("sha256:" + hex.EncodeToString(sum[:]))
	ref := attachment.ImageAttachmentRef{AttachmentID: id, MediaType: mediaType, Bytes: len(data), Width: 1, Height: 1}
	s.mu.Lock()
	s.saved = append(s.saved, attachment.SaveImageAttachment{Data: append([]byte{}, data...), MediaType: mediaType})
	s.objects[id] = attachment.StoredImageAttachment{Ref: ref, Data: append([]byte{}, data...)}
	s.mu.Unlock()
	return ref
}

// scriptedAdapter is DSH's `MockAdapter` plus the image-capable and
// selectable-reasoning routes the bridge specs advertise.
type scriptedAdapter struct {
	*agentlooptestkit.MockAdapter
	imageCapable bool
	provider     string
}

func newScriptedAdapter(imageCapable bool, entries ...agentlooptestkit.ScriptEntry) *scriptedAdapter {
	return &scriptedAdapter{MockAdapter: agentlooptestkit.NewMockAdapter(entries...), imageCapable: imageCapable, provider: "mock"}
}

// ResolveModel advertises the reasoning route and image modality DSH's harness
// advertises.
func (a *scriptedAdapter) ResolveModel(ctx context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	info, err := a.MockAdapter.ResolveModel(ctx, provider, model)
	if err != nil {
		return info, err
	}
	if a.imageCapable && model == "mock" {
		info.InputModalities = []llm.ModelModality{"text", "image"}
	} else {
		info.InputModalities = []llm.ModelModality{"text"}
	}
	// DSH's harness resolves every mock route with a 1024-token context window.
	info.Context = &llm.LlmModelContext{ContextWindow: 1024}
	if model == "mock" {
		info.Reasoning = &llm.LlmModelReasoningInfo{
			Efforts: []llm.LlmReasoningEffortInfo{
				{ID: llm.ReasoningEffortID("low"), Name: "Low"},
				{ID: llm.ReasoningEffortID("high"), Name: "High"},
			},
			DefaultEffort: llm.ReasoningEffortID("high"),
		}
	}
	return info, nil
}

// PrepareCall resolves the route through this harness adapter (not the
// embedded MockAdapter), so the context window and reasoning metadata DSH's
// `harness.ts` MockAdapter advertises reach the prepared call.
func (a *scriptedAdapter) PrepareCall(signal context.Context, provider, model string) (llm.PreparedAdapterCall, error) {
	info, err := a.ResolveModel(signal, provider, model)
	if err != nil {
		return llm.PreparedAdapterCall{}, err
	}
	return llm.PreparedAdapterCall{Model: info, Stream: a.MockAdapter.Stream}, nil
}

// ListModels advertises DSH's `MockAdapter` catalog: a reasoning route plus a
// plain one.
func (a *scriptedAdapter) ListModels(provider string) ([]llm.LlmModelInfo, error) {
	if provider != a.provider {
		return nil, nil
	}
	models := []llm.LlmModelInfo{
		{Provider: provider, ID: "mock", Name: "Mock Reasoner"},
		{Provider: provider, ID: "plain", Name: "Mock Plain"},
	}
	return models, nil
}

// capturedUpdate is one `session/update` notification as the client saw it.
type capturedUpdate struct {
	SessionID string
	Update    map[string]any
}

// testACPClient is DSH's SDK client over the local line transport.
type testACPClient struct {
	t         *testing.T
	transport *protocol.LineTransport

	mu                 sync.Mutex
	updates            []capturedUpdate
	permissionRequests []map[string]any
	onPermission       func(params map[string]any) (any, error)
}

func newTestACPClient(t *testing.T, input io.Reader, output io.Writer) *testACPClient {
	t.Helper()
	client := &testACPClient{t: t, transport: protocol.NewLineTransport(input, output)}
	client.transport.OnNotification(func(method string, params json.RawMessage) {
		if method != ClientMethodSessionUpdate {
			return
		}
		var payload struct {
			SessionID string         `json:"sessionId"`
			Update    map[string]any `json:"update"`
		}
		if err := json.Unmarshal(params, &payload); err != nil {
			return
		}
		client.mu.Lock()
		client.updates = append(client.updates, capturedUpdate{SessionID: payload.SessionID, Update: payload.Update})
		client.mu.Unlock()
	})
	client.transport.OnRequest(func(method string, params json.RawMessage) (any, error) {
		if method != ClientMethodRequestPermission {
			return nil, protocol.MethodNotFoundError(method)
		}
		var payload map[string]any
		_ = json.Unmarshal(params, &payload)
		client.mu.Lock()
		client.permissionRequests = append(client.permissionRequests, payload)
		answer := client.onPermission
		client.mu.Unlock()
		if answer == nil {
			return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
		}
		return answer(payload)
	})
	client.transport.Start()
	t.Cleanup(func() { client.transport.Close() })
	return client
}

// request performs one client request and returns its raw result.
func (c *testACPClient) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.transport.Request(ctx, method, params)
}

// mustRequest performs one client request and decodes its object result.
func (c *testACPClient) mustRequest(method string, params any) map[string]any {
	c.t.Helper()
	raw, err := c.request(context.Background(), method, params)
	if err != nil {
		c.t.Fatalf("%s: %v", method, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		c.t.Fatalf("%s result: %v", method, err)
	}
	return out
}

// initialize runs the handshake.
func (c *testACPClient) initialize() map[string]any {
	c.t.Helper()
	return c.mustRequest(MethodInitialize, map[string]any{"protocolVersion": ProtocolVersion, "clientCapabilities": map[string]any{}})
}

// newSession creates one session in the given workspace.
func (c *testACPClient) newSession(cwd string) string {
	c.t.Helper()
	created := c.mustRequest(MethodSessionNew, map[string]any{"cwd": cwd, "mcpServers": []any{}})
	id, _ := created["sessionId"].(string)
	if id == "" {
		c.t.Fatalf("session/new = %v", created)
	}
	return id
}

// prompt sends one text prompt and returns the response.
func (c *testACPClient) prompt(ctx context.Context, sessionID, text string) (map[string]any, error) {
	return c.promptBlocks(ctx, sessionID, []any{map[string]any{"type": "text", "text": text}})
}

// promptBlocks sends one prompt with explicit content blocks.
func (c *testACPClient) promptBlocks(ctx context.Context, sessionID string, blocks []any) (map[string]any, error) {
	raw, err := c.request(ctx, MethodSessionPrompt, map[string]any{"sessionId": sessionID, "prompt": blocks})
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// cancel sends the standard cancellation notification.
func (c *testACPClient) cancel(sessionID string) {
	c.transport.Notify(MethodSessionCancel, map[string]any{"sessionId": sessionID})
}

// snapshot returns the captured updates.
func (c *testACPClient) snapshot() []capturedUpdate {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]capturedUpdate{}, c.updates...)
}

// messageText concatenates the agent message chunks of every session.
func (c *testACPClient) messageText() string {
	return c.messageTextFor("")
}

// messageTextFor concatenates one session's agent message chunks ("" = any).
func (c *testACPClient) messageTextFor(sessionID string) string {
	text := ""
	for _, update := range c.snapshot() {
		if sessionID != "" && update.SessionID != sessionID {
			continue
		}
		if update.Update["sessionUpdate"] != UpdateAgentMessageChunk {
			continue
		}
		content, _ := update.Update["content"].(map[string]any)
		if content["type"] != "text" {
			continue
		}
		chunk, _ := content["text"].(string)
		text += chunk
	}
	return text
}

// setPermission installs the client's permission answer.
func (c *testACPClient) setPermission(answer func(params map[string]any) (any, error)) {
	c.mu.Lock()
	c.onPermission = answer
	c.mu.Unlock()
}

// selectOption is the standard "selected one option" permission answer.
func selectOption(optionID string) func(map[string]any) (any, error) {
	return func(map[string]any) (any, error) {
		return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": optionID}}, nil
	}
}

// acpHarness is DSH's `BridgeHarness`: a real context tree with a connected
// ACP client.
type acpHarness struct {
	t         *testing.T
	root      cordis.Context
	adapter   *scriptedAdapter
	client    *testACPClient
	store     *fakeAttachmentStore
	workspace string
	plugin    *cordis.Fiber
}

// harnessOptions configure one harness.
type harnessOptions struct {
	// script builds the model script once the attachment store exists, so image
	// fixtures can reference committed objects (nil = an empty script).
	script       func(h *acpHarness) []agentlooptestkit.ScriptEntry
	imageCapable bool
	// noAttachments omits the attachment service.
	noAttachments bool
	config        map[string]any
}

// newACPHarness builds a bridge and a connected client over in-memory pipes.
func newACPHarness(t *testing.T, options harnessOptions) *acpHarness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	workspace := realTempDir(t)
	if _, err := root.Plugin(&sessionpersistencejsonl.Plugin{}, map[string]any{
		"root": workspace, "compression": "none",
	}); err != nil {
		t.Fatal(err)
	}
	h := &acpHarness{t: t, root: root, workspace: workspace}
	if !options.noAttachments {
		h.store = newFakeAttachmentStore()
		if _, err := root.Provide(attachment.Key, attachment.AttachmentStore(h.store)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := root.Plugin(&tokenmeter.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	var entries []agentlooptestkit.ScriptEntry
	if options.script != nil {
		entries = options.script(h)
	}
	h.adapter = newScriptedAdapter(options.imageCapable, entries...)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, h.adapter); err != nil {
		t.Fatal(err)
	}

	clientToAgentR, clientToAgentW := io.Pipe()
	agentToClientR, agentToClientW := io.Pipe()
	config := map[string]any{"provider": "mock", "model": "mock"}
	for key, value := range options.config {
		config[key] = value
	}
	fiber, err := root.Plugin(&Plugin{Hooks: &Hooks{Input: clientToAgentR, Output: agentToClientW}}, config)
	if err != nil {
		t.Fatal(err)
	}
	h.plugin = fiber
	h.client = newTestACPClient(t, agentToClientR, clientToAgentW)
	return h
}

// agent returns the live Agent for a session id.
func (h *acpHarness) agent(id string) coreagent.Agent {
	h.t.Helper()
	registry, _ := cordis.Get(h.root, coreagent.Key)
	agent, ok := registry.Get(session.SessionID(id))
	if !ok {
		h.t.Fatalf("agent %q is not live", id)
	}
	return agent
}

// waitFor polls a condition and reports its detail on failure.
func waitFor(t *testing.T, timeout time.Duration, condition func() bool, detail func() string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	if condition() {
		return
	}
	t.Fatalf("condition not met: %s", detail())
}

// liveSessions lists the live session ids.
func (h *acpHarness) liveSessions() map[string]bool {
	out := map[string]bool{}
	registry, ok := cordis.Get(h.root, coreagent.Key)
	if !ok || registry == nil {
		return out
	}
	for _, agent := range registry.List() {
		out[string(agent.Session().ID())] = true
	}
	return out
}

// agentLive reports whether a session id still has a live Agent in the registry.
func (h *acpHarness) agentLive(id string) bool {
	registry, ok := cordis.Get(h.root, coreagent.Key)
	if !ok || registry == nil {
		return false
	}
	_, found := registry.Get(session.SessionID(id))
	return found
}

// waitForRequests waits until the adapter has dispatched at least count model
// requests, so a script entry is really consumed before a cancellation runs.
func (h *acpHarness) waitForRequests(count int) {
	h.t.Helper()
	waitFor(h.t, 5*time.Second, func() bool { return len(h.adapter.Requests()) >= count },
		func() string {
			return "only " + strconv.Itoa(len(h.adapter.Requests())) + " model requests started, want " + strconv.Itoa(count)
		})
}

// waitForStatus polls until the agent reaches status.
func (h *acpHarness) waitForStatus(id string, status coreagent.AgentStatus) {
	h.t.Helper()
	waitFor(h.t, 5*time.Second, func() bool {
		registry, _ := cordis.Get(h.root, coreagent.Key)
		agent, ok := registry.Get(session.SessionID(id))
		return ok && agent.Status() == status
	}, func() string {
		registry, _ := cordis.Get(h.root, coreagent.Key)
		agent, ok := registry.Get(session.SessionID(id))
		if !ok {
			return "session " + id + " is not live"
		}
		return "session " + id + " status " + string(agent.Status()) + ", want " + string(status)
	})
}

// textContent is the ACP text content block.
func textContent(text string) map[string]any {
	return map[string]any{"type": "text", "text": text}
}

// base64Of encodes raw bytes for an ACP image block.
func base64Of(data []byte) string { return base64.StdEncoding.EncodeToString(data) }

// decodeUpdateContent returns the `content` object of an update.
func updateContent(update map[string]any) map[string]any {
	content, _ := update["content"].(map[string]any)
	return content
}

// updatesOfType filters the captured updates by `sessionUpdate` kind.
func updatesOfType(updates []capturedUpdate, kind string) []capturedUpdate {
	out := make([]capturedUpdate, 0, len(updates))
	for _, update := range updates {
		if update.Update["sessionUpdate"] == kind {
			out = append(out, update)
		}
	}
	return out
}

// errRequestError returns the wire error of a failed request.
func errRequestError(err error) (*protocol.ResponseError, bool) {
	var response *protocol.ResponseError
	if errors.As(err, &response) {
		return response, true
	}
	return nil, false
}

// requireRequestError asserts one wire failure message.
func requireRequestError(t *testing.T, err error, contains string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected the request to fail with %q", contains)
	}
	response, ok := errRequestError(err)
	if !ok {
		t.Fatalf("error %v is not a wire response error", err)
	}
	if !strings.Contains(response.Message, contains) {
		t.Fatalf("error = %q, want it to contain %q", response.Message, contains)
	}
}

// realTempDir is t.TempDir with symlinks resolved: session creation records
// fs.processPath(fs.resolve(cwd)) (DSH dsh-acp session.ts), so on macOS a
// /var/folders temp dir is listed as its /private/var real path.
func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
