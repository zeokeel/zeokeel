// Port of DSH packages/api/session-controller/tests/commands-upload-file.host.spec.ts
// (37 cases): the file-upload staging service, its HTTP route, prompt
// admission of staged receipts, and the prompt-idempotency recovery around it.
//
// Fixture differences are structural (PARITY):
//   - DSH builds `new SessionCommandController(ctx, agents, '/workspace')` and
//     spies `ctx.llm.resolveModelInfo` / `ctx.attachments.admitPromptContent` /
//     `ctx.attachments.save*`; here the same two controller seams
//     (`modelInfo`, `admitPrompt`) are nil-default and the attachment store is a
//     real `AttachmentStore` double, so every save is a recorded call.
//   - DSH's `new FileUploads(ctx)` is the real Go `fileUploads` service from
//     `fileupload.Plugin`, driven through the same exported methods.
//   - Interrupting one upload mid-flight is a gate on that save; `AbortError` is
//     `context.Canceled`, which the Go error vocabulary reports as
//     `gateway/internal` with `failed to store file upload: Error: ...`.
//   - The Connection filters Fetch methods at registration, so a GET on the
//     upload path answers 404 before the handler; the handler's own 405 is
//     asserted directly.

package sessioncontroller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/client/file-upload"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// uploadSessionID is DSH's `SESSION`.
const uploadSessionID = session.SessionID("upload-session")

// uploadLimits is DSH's `IMAGE_LIMITS`.
var uploadLimits = attachment.ImageAttachmentLimits{
	MaxImageBytes:        4,
	MaxImagesPerMessage:  2,
	MaxMessageImageBytes: 8,
	MaxImagePixels:       64,
	MaxImageDimension:    8,
	MediaTypes:           []attachment.ImageMediaType{"image/png"},
}

// uploadStagedImage is DSH's `STAGED_IMAGE`.
var uploadStagedImage = attachment.ImageAttachmentRef{
	AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("12", 32)),
	MediaType:    "image/png",
	Bytes:        3,
	Width:        1,
	Height:       1,
	Name:         uploadStringPointer("shot.png"),
}

// uploadStringPointer boxes one string.
func uploadStringPointer(value string) *string { return &value }

// uploadImageReply is one programmable `saveImages` answer; a non-nil gate holds
// the caller until it closes.
type uploadImageReply struct {
	refs []attachment.ImageAttachmentRef
	err  error
	gate <-chan struct{}
}

// uploadStore is the attachment service double: DSH's saveFile/saveFileStream/
// saveImages spies plus the deployment image policy.
type uploadStore struct {
	attachment.Unsupported
	limits attachment.ImageAttachmentLimits

	mu         sync.Mutex
	files      []attachment.SaveFileAttachment
	streams    []attachment.SaveFileStreamAttachment
	images     [][]attachment.SaveImageAttachment
	fileHook   func(attachment.SaveFileAttachment) (attachment.FileAttachmentRef, error)
	streamHook func(attachment.SaveFileStreamAttachment) (attachment.FileAttachmentRef, error)
	replies    []*uploadImageReply
}

func (s *uploadStore) ImageLimits() attachment.ImageAttachmentLimits { return s.limits }

// SaveImage implements AttachmentStore through the batch save.
func (s *uploadStore) SaveImage(input attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	refs, err := s.SaveImages([]attachment.SaveImageAttachment{input})
	if err != nil {
		return attachment.ImageAttachmentRef{}, err
	}
	if len(refs) == 0 {
		return attachment.ImageAttachmentRef{}, errors.New("fixture stored no image")
	}
	return refs[0], nil
}

// ValidateImage implements AttachmentStore: the fixture trusts every image.
func (s *uploadStore) ValidateImage(attachment.SaveImageAttachment) error { return nil }

// ReadImage implements AttachmentStore: the fixture stores no image bodies.
func (s *uploadStore) ReadImage(context.Context, attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	return attachment.StoredImageAttachment{}, attachment.NewAttachmentError(
		"Image attachment not found.", "NOT_FOUND", nil)
}

// SaveFile stores one verbatim upload through the scripted hook.
func (s *uploadStore) SaveFile(input attachment.SaveFileAttachment) (attachment.FileAttachmentRef, error) {
	s.mu.Lock()
	s.files = append(s.files, input)
	hook := s.fileHook
	s.mu.Unlock()
	if hook != nil {
		return hook(input)
	}
	name := "file"
	if input.Name != nil {
		name = *input.Name
	}
	return attachment.FileAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("cd", 32)),
		Name:         name, Bytes: len(input.Data),
	}, nil
}

// SaveFileStream stores one streamed upload through the scripted hook.
func (s *uploadStore) SaveFileStream(input attachment.SaveFileStreamAttachment) (attachment.FileAttachmentRef, error) {
	s.mu.Lock()
	s.streams = append(s.streams, input)
	hook := s.streamHook
	s.mu.Unlock()
	if hook != nil {
		return hook(input)
	}
	var total int
	buffer := make([]byte, 1<<16)
	for {
		n, err := input.Data.Read(buffer)
		total += n
		if err == io.EOF {
			break
		}
		if err != nil {
			return attachment.FileAttachmentRef{}, err
		}
	}
	name := "file"
	if input.Name != nil {
		name = *input.Name
	}
	return attachment.FileAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("ef", 32)),
		Name:         name, Bytes: total,
	}, nil
}

// SaveImages answers from the queued replies; an empty queue is the fixture's
// "did not expect image persistence" refusal.
func (s *uploadStore) SaveImages(inputs []attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	s.mu.Lock()
	s.images = append(s.images, append([]attachment.SaveImageAttachment(nil), inputs...))
	var reply *uploadImageReply
	if len(s.replies) > 0 {
		reply = s.replies[0]
		s.replies = s.replies[1:]
	}
	s.mu.Unlock()
	if reply == nil {
		return nil, errors.New("fixture did not expect image persistence")
	}
	if reply.gate != nil {
		<-reply.gate
	}
	return reply.refs, reply.err
}

// queueImages queues one `saveImages` answer.
func (s *uploadStore) queueImages(refs ...attachment.ImageAttachmentRef) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replies = append(s.replies, &uploadImageReply{refs: refs})
}

// queueGatedImages queues one answer released by the returned channel.
func (s *uploadStore) queueGatedImages() (chan struct{}, func(refs ...attachment.ImageAttachmentRef)) {
	gate := make(chan struct{})
	reply := &uploadImageReply{gate: gate}
	s.mu.Lock()
	s.replies = append(s.replies, reply)
	s.mu.Unlock()
	return gate, func(refs ...attachment.ImageAttachmentRef) {
		reply.refs = refs
		close(gate)
	}
}

// queueError makes the next streamed save fail.
func (s *uploadStore) queueStreamError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.streamHook = func(attachment.SaveFileStreamAttachment) (attachment.FileAttachmentRef, error) {
		return attachment.FileAttachmentRef{}, err
	}
}

// counts reports how often each save ran.
func (s *uploadStore) counts() (files, streams, images int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.files), len(s.streams), len(s.images)
}

// uploadInbox is DSH's `createInboxStub()` with mutable pending lists.
type uploadInbox struct {
	mu   sync.Mutex
	turn []llm.Message
	step []llm.Message
}

func (i *uploadInbox) NextTurn() []llm.Message {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]llm.Message(nil), i.turn...)
}

func (i *uploadInbox) NextStep() []llm.Message {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]llm.Message(nil), i.step...)
}

func (i *uploadInbox) Clear() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.turn, i.step = nil, nil
	return nil
}

func (i *uploadInbox) Append(target agent.InboxTarget, message llm.Message) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if target == agent.NextStep {
		i.step = append(i.step, message)
	} else {
		i.turn = append(i.turn, message)
	}
	return nil
}

func (i *uploadInbox) Prepend(target agent.InboxTarget, message llm.Message) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if target == agent.NextStep {
		i.step = append([]llm.Message{message}, i.step...)
	} else {
		i.turn = append([]llm.Message{message}, i.turn...)
	}
	return nil
}

func (i *uploadInbox) Replace(id llm.MessageID, message llm.Message) (bool, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, list := range [][]llm.Message{i.turn, i.step} {
		for index := range list {
			if list[index].ID == id {
				list[index] = message
				return true, nil
			}
		}
	}
	return false, nil
}

func (i *uploadInbox) Remove(id llm.MessageID) (bool, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, list := range []*[]llm.Message{&i.turn, &i.step} {
		for index := range *list {
			if (*list)[index].ID == id {
				*list = append((*list)[:index:index], (*list)[index+1:]...)
				return true, nil
			}
		}
	}
	return false, nil
}

func (i *uploadInbox) Splice(agent.InboxTarget, int, int, []llm.Message) ([]llm.Message, error) {
	return nil, nil
}

// uploadAgent is DSH's fixture Agent: delivery verbs append the inbox splice the
// production inbox would record, so prompt-idempotency recovery is real.
type uploadAgent struct {
	id      session.SessionID
	session *session.Session
	ctx     cordis.Context
	options *agent.AgentOptions
	model   *agent.AgentModel
	inbox   *uploadInbox
	status  agent.AgentStatus

	mu        sync.Mutex
	followups []llm.Message
	steers    []llm.Message
	rejected  int
	onAccept  func(target agent.InboxTarget, message llm.Message)
	followErr error
}

func (a *uploadAgent) ID() session.SessionID        { return a.id }
func (a *uploadAgent) Session() *session.Session    { return a.session }
func (a *uploadAgent) Ctx() cordis.Context          { return a.ctx }
func (a *uploadAgent) Options() *agent.AgentOptions { return a.options }
func (a *uploadAgent) Model() agent.Model           { return a.model }
func (a *uploadAgent) Inbox() agent.Inbox           { return a.inbox }
func (a *uploadAgent) Status() agent.AgentStatus    { return a.status }
func (a *uploadAgent) WhenIdle(context.Context) error {
	return nil
}
func (a *uploadAgent) RunMaintenance(func(context.Context) (any, error)) (any, error) {
	return nil, errors.New("unexpected maintenance")
}
func (a *uploadAgent) Send(llm.Message, agent.InboxTarget, bool) error { return nil }
func (a *uploadAgent) Inject(llm.Message) error                        { return nil }
func (a *uploadAgent) Cancel(session.AgentCancelCause, *agent.CancelOptions) error {
	return nil
}

// accept is DSH's `accept(target, message)`: record the splice, then insert.
func (a *uploadAgent) accept(target agent.InboxTarget, message llm.Message) {
	pending := len(a.inbox.NextTurn())
	if target == agent.NextStep {
		pending = len(a.inbox.NextStep())
	}
	if _, err := a.session.Append(agent.EventInboxSpliced, agent.InboxSplicedData{
		Target: target, Start: pending, Inserted: []llm.Message{message},
	}, nil); err != nil {
		panic(err)
	}
	if err := a.inbox.Append(target, message); err != nil {
		panic(err)
	}
	if a.onAccept != nil {
		a.onAccept(target, message)
	}
}

// Followup implements agent.Agent.
func (a *uploadAgent) Followup(message llm.Message) error {
	a.mu.Lock()
	failure := a.followErr
	a.mu.Unlock()
	if failure != nil {
		a.rejected++
		return failure
	}
	a.mu.Lock()
	a.followups = append(a.followups, message)
	a.mu.Unlock()
	a.accept(agent.NextTurn, message)
	return nil
}

// Steer implements agent.Agent.
func (a *uploadAgent) Steer(message llm.Message) error {
	a.mu.Lock()
	a.steers = append(a.steers, message)
	a.mu.Unlock()
	a.accept(agent.NextStep, message)
	return nil
}

// followupCount reports how many follow-ups were accepted.
func (a *uploadAgent) followupCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.followups)
}

// steerCount reports how many steers were accepted.
func (a *uploadAgent) steerCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.steers)
}

// failNextFollowup makes the next delivery fail.
func (a *uploadAgent) failNextFollowup() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.followErr = errors.New("busy")
}

// uploadResolverOwner registers the Agent resolver from a plugin of its own, so
// the registering fiber owns the unregistration.
type uploadResolverOwner struct{ resolve fileupload.AgentResolver }

func (*uploadResolverOwner) Name() string     { return "upload-resolver-owner" }
func (*uploadResolverOwner) Inject() []string { return []string{fileupload.ServiceName} }

func (p *uploadResolverOwner) Activate(ctx cordis.Context, _ cordis.Value) error {
	uploads, ok := cordis.Get(ctx, fileupload.Key)
	if !ok || uploads == nil {
		return errors.New("fileUploads service is missing")
	}
	dispose, err := uploads.RegisterAgentResolver(p.resolve)
	if err != nil {
		return err
	}
	_, err = ctx.Effect(func() cordis.Effect { return cordis.Effect{dispose} })
	return err
}

// uploadHost is DSH's `uploadHarness()`: the Session command controller over the
// real Host services, with the upload service and its route.
type uploadHost struct {
	t *testing.T

	root        cordis.Context
	sessions    *session.SessionStore
	projections *sp.SessionProjectionRegistry
	agents      *agent.AgentRegistry
	commands    *commands.CommandRuntime
	controller  *SessionCommandController
	uploadSvc   *fileupload.FileUploads
	store       *uploadStore
	agent       *uploadAgent
	dispose     func()

	route connection.ConnectionFetchHandler
	peer  *connection.Peer

	modelInfoCalls int32
	modelInfoHook  func(provider, model string) (llm.LlmResolvedModelInfo, error)
	admitHook      func(attachment.AttachmentStore, []attachment.AttachmentAdmissionPart) ([]llm.ContentBlock, error)
}

// newUploadHost composes DSH's upload fixture.
func newUploadHost(
	t *testing.T, origin session.SessionOrigin, limits attachment.ImageAttachmentLimits, seed []session.SessionEvent,
) *uploadHost {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := &uploadHost{t: t, root: root, store: &uploadStore{limits: limits}}
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sp.Plugin{}, nil)
	mount(t, root, &agent.Plugin{}, nil)
	mount(t, root, llm.Plugin{}, nil)
	mount(t, root, &commands.Plugin{}, nil)
	mount(t, root, connection.Plugin{}, nil)
	if _, err := root.Provide(attachment.Key, attachment.AttachmentStore(h.store)); err != nil {
		t.Fatal(err)
	}
	mount(t, root, fileupload.Plugin{}, nil)
	engine, err := sessionquery.NewSessionQueryEngine(root, sessionquery.Config{}, stubSearchBackend{})
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Provide(); err != nil {
		t.Fatal(err)
	}
	h.sessions, _ = cordis.Get(root, session.Key)
	h.projections, _ = cordis.Get(root, sp.Key)
	h.agents, _ = cordis.Get(root, agent.Key)
	h.commands, _ = cordis.Get(root, commands.Key)
	h.uploadSvc, _ = cordis.Get(root, fileupload.Key)
	if h.sessions == nil || h.agents == nil || h.commands == nil || h.uploadSvc == nil {
		t.Fatal("fixture services were not provided")
	}

	options := &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Cwd: "/workspace", Origin: origin},
	}
	if seed != nil {
		inherited := session.SessionLogOffset(len(seed))
		options.Seed = seed
		options.InheritedEventCount = &inherited
		options.Meta.IsSeeded = true
	}
	created, err := h.sessions.Create(root, uploadSessionID, options)
	if err != nil {
		t.Fatal(err)
	}
	h.agent = &uploadAgent{
		id: uploadSessionID, session: created, options: &agent.AgentOptions{Provider: "fixture", Model: "fixture-model"},
		inbox: &uploadInbox{}, status: agent.StatusIdle,
	}
	h.agent.model = agent.NewAgentModel(func() *agent.ModelSelectionProjectionState { return nil },
		created, h.agent.options)
	scoped, err := scope.CreateScope(root, h.agent, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = scoped.Dispose() })
	h.agent.ctx = scoped.Ctx
	dispose, err := h.agents.Register(root, h.agent)
	if err != nil {
		t.Fatal(err)
	}
	h.dispose = dispose

	agentController := NewApiSessionAgentController(root)
	if err := agentController.Initialize(); err != nil {
		t.Fatal(err)
	}
	h.controller = NewSessionCommandController(root, agentController, "/workspace")
	if err := h.controller.Initialize(); err != nil {
		t.Fatal(err)
	}
	h.controller.modelInfo = func(provider, model string) (llm.LlmResolvedModelInfo, error) {
		atomic.AddInt32(&h.modelInfoCalls, 1)
		if h.modelInfoHook != nil {
			return h.modelInfoHook(provider, model)
		}
		return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{
			Provider: "fixture", ID: "fixture-model", Name: "Fixture",
		}}, nil
	}
	h.controller.admitPrompt = func(store attachment.AttachmentStore, parts []attachment.AttachmentAdmissionPart) ([]llm.ContentBlock, error) {
		if h.admitHook != nil {
			return h.admitHook(store, parts)
		}
		return admissionToBlocks(store, parts)
	}

	conn, _ := cordis.Get(root, connection.Key)
	h.route = conn.CreateSharedFetchHandler(connection.APIPath)
	peer, err := connection.NewPeer(root, connection.PeerOptions{Principal: connection.OwnerPrincipal()})
	if err != nil {
		t.Fatal(err)
	}
	h.peer = peer
	return h
}

// userSource is the owner source `SessionController.prompt()` builds.
func userSource() llm.MessageSource {
	return buildUserMessageSource("user", "req-1", "", nil)
}

// promptRequest builds one prompt request with the fixture Session.
func (h *uploadHost) promptRequest(requestID, mode string, content []PromptContentPart) SessionPromptRequest {
	return SessionPromptRequest{
		RequestID: requestID, SessionID: uploadSessionID, Mode: mode, Content: content,
	}
}

// prompt runs one prompt admission with the owner source.
func (h *uploadHost) prompt(request SessionPromptRequest) (SessionPromptValue, error) {
	return h.controller.Prompt(request, userSource())
}

// filePart builds one staged-file prompt part.
func uploadFilePart(receiptID string) PromptContentPart {
	return PromptContentPart{Type: PromptPartFile, ReceiptID: receiptID}
}

// uploadTextPart builds one text prompt part.
func uploadTextPart(text string) PromptContentPart {
	return PromptContentPart{Type: PromptPartText, Text: text}
}

// uploadImagePart builds one encoded image prompt part.
func uploadImagePart(encoded string) PromptContentPart {
	return PromptContentPart{Type: PromptPartImage, MediaType: "image/png", Data: encoded}
}

// uploadCode reads the Remote failure code of one error.
func uploadCode(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		t.Fatal("expected a failure, got nil")
	}
	remote := gateway.RemoteErrorOf(err)
	if remote == nil {
		t.Fatalf("expected a Remote failure, got %v", err)
	}
	return remote.Code
}

// uploadReason reads one Remote failure's `reason` detail.
func uploadReason(t *testing.T, err error) string {
	t.Helper()
	remote := gateway.RemoteErrorOf(err)
	if remote == nil {
		t.Fatalf("expected a Remote failure, got %v", err)
	}
	reason, _ := remote.Details["reason"].(string)
	return reason
}

// uploadChunks is DSH's `chunks(...)`: one reader yielding each part in order.
type uploadChunks struct {
	parts [][]byte
	index int
	after func()
	fail  error
}

// newUploadChunks builds a chunk reader; after (optional) runs once the last part
// was read.
func newUploadChunks(parts ...[]byte) *uploadChunks {
	return &uploadChunks{parts: parts}
}

func (r *uploadChunks) Read(buffer []byte) (int, error) {
	if r.index >= len(r.parts) {
		if r.fail != nil {
			err := r.fail
			r.fail = nil
			return 0, err
		}
		return 0, io.EOF
	}
	part := r.parts[r.index]
	if len(part) == 0 {
		r.index++
		return r.Read(buffer)
	}
	n := copy(buffer, part)
	r.parts[r.index] = part[n:]
	if len(r.parts[r.index]) == 0 {
		r.index++
		if r.index == len(r.parts) && r.after != nil {
			r.after()
		}
	}
	return n, nil
}

// uploadRouteFetch calls the bound Fetch route as the owner Peer.
func (h *uploadHost) routeFetch(request *http.Request) (*connection.Response, error) {
	return h.route.Fetch(request, h.peer)
}

// uploadRouteBody posts one body to the upload route.
func (h *uploadHost) routeBody(t *testing.T, method, query string, contentType string, body io.Reader) (int, string) {
	t.Helper()
	request, err := http.NewRequest(method, "http://host"+fileupload.FileUploadPath+query, body)
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		request.Header.Set("content-type", contentType)
	}
	response, err := h.routeFetch(request)
	if err != nil {
		t.Fatalf("route: %v", err)
	}
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.Status, string(data)
}

// contentJSON renders one message's content for structural comparison.
func contentJSON(t *testing.T, message llm.Message) string {
	t.Helper()
	return jsonOf(t, message.Content)
}

// TestUploadRegistersAnHTTPRoute ports "registers an HTTP route bound to the
// upload service".
func TestUploadRegistersAnHTTPRoute(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	// The bound route answers the handler's own validation, which proves the
	// service (not another route) owns the path.
	status, body := h.routeBody(t, http.MethodPost, "", "application/octet-stream", strings.NewReader("x"))
	if status != http.StatusBadRequest || body != "sessionId is required" {
		t.Fatalf("status = %d body = %q", status, body)
	}
	// A GET is filtered by the Connection before the handler, which owns the
	// 405 answer itself (PARITY: DSH's route receives every method).
	status, _ = h.routeBody(t, http.MethodGet, "", "", nil)
	if status != http.StatusNotFound {
		t.Fatalf("GET status = %d, want the Connection's 404", status)
	}
	request, err := http.NewRequest(http.MethodGet, "http://host"+fileupload.FileUploadPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	response := fileupload.HandleFileUploadHTTP(h.uploadSvc, request)
	if response.Status != http.StatusMethodNotAllowed || response.Header.Get("allow") != http.MethodPost {
		t.Fatalf("handler status = %d allow = %q", response.Status, response.Header.Get("allow"))
	}
}

// TestUploadStagesOneVerbatimUploadInOrder ports "stages one verbatim upload and
// preserves its order with an admitted image".
func TestUploadStagesOneVerbatimUploadInOrder(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	receipt, err := h.uploadSvc.Upload(context.Background(), h.agent, fileupload.EncodedFileUploadRequest{
		Data: "AAAA", Name: uploadStringPointer("notes.pdf"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if files, _, _ := h.store.counts(); files != 1 {
		t.Fatalf("saveFile calls = %d, want 1", files)
	}
	if receipt.File.Name != "notes.pdf" || receipt.File.Bytes != 3 {
		t.Fatalf("file = %+v", receipt.File)
	}
	if staged, ok := h.uploadSvc.Resolve(h.agent, receipt.ReceiptID); !ok ||
		staged.Type != fileupload.StagedFile || staged.File == nil || *staged.File != receipt.File {
		t.Fatalf("resolve = %+v ok=%v", staged, ok)
	}
	if _, ok := h.uploadSvc.Resolve(h.agent, "missing"); ok {
		t.Fatal("an unknown receipt resolved")
	}

	var invocations []commands.CommandInvocation
	if _, err := h.commands.Register(h.root, commands.CommandDefinition{
		Name: "files", Description: "Use staged files",
		Input: &commands.CommandInputDescriptor{Hint: "<task>", Attachments: true},
		Handler: func(invocation commands.CommandInvocation) (commands.CommandResult, error) {
			invocations = append(invocations, invocation)
			return commands.SuccessSilent(), nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.commands.Execute(context.Background(), h.agent, "/files inspect",
		[]commands.CommandSubmitAttachment{{Type: "file", ReceiptID: string(receipt.ReceiptID)}}); err != nil {
		t.Fatal(err)
	}
	if len(invocations) != 1 {
		t.Fatalf("handler calls = %d, want 1", len(invocations))
	}
	if got, want := jsonOf(t, invocations[0].Attachments), jsonOf(t, []llm.ContentBlock{llm.FileBlock(receipt.File)}); got != want {
		t.Fatalf("attachments = %s, want %s", got, want)
	}

	image := attachment.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("ab", 32)),
		MediaType:    "image/png", Bytes: 3, Width: 1, Height: 1,
	}
	h.store.queueImages(image)
	if _, err := h.prompt(h.promptRequest("req-1", "queue", []PromptContentPart{
		uploadFilePart(string(receipt.ReceiptID)),
		uploadImagePart("AAAA"),
		uploadTextPart("read it"),
	})); err != nil {
		t.Fatal(err)
	}
	if h.agent.followupCount() != 1 {
		t.Fatalf("followup calls = %d, want 1", h.agent.followupCount())
	}
	message := h.agent.followups[0]
	want := jsonOf(t, []llm.ContentBlock{
		llm.FileBlock(receipt.File), llm.ImageBlock(image), llm.TextBlock("read it"),
	})
	if got := contentJSON(t, message); got != want {
		t.Fatalf("content = %s, want %s", got, want)
	}
}

// TestUploadStagesABoundedByteStream ports "stages a bounded byte stream and
// forwards cancellation to storage".
func TestUploadStagesABoundedByteStream(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	name := "huge.bin"
	receipt, err := h.uploadSvc.UploadStream(fileupload.StreamUpload{
		SessionID: string(uploadSessionID),
		Data:      newUploadChunks([]byte{1, 2}, []byte{3, 4, 5}),
		Signal:    signal, Name: &name,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.store.mu.Lock()
	if len(h.store.streams) != 1 {
		h.store.mu.Unlock()
		t.Fatalf("saveFileStream calls = %d, want 1", len(h.store.streams))
	}
	recorded := h.store.streams[0]
	h.store.mu.Unlock()
	if recorded.Signal != signal || recorded.Name == nil || *recorded.Name != "huge.bin" {
		t.Fatalf("saveFileStream = %+v", recorded)
	}
	if receipt.File.Name != "huge.bin" || receipt.File.Bytes != 5 {
		t.Fatalf("file = %+v", receipt.File)
	}
	if _, err := h.prompt(h.promptRequest("req-1", "queue", []PromptContentPart{
		uploadFilePart(string(receipt.ReceiptID)),
	})); err != nil {
		t.Fatal(err)
	}
	want := jsonOf(t, []llm.ContentBlock{llm.FileBlock(receipt.File)})
	if got := contentJSON(t, h.agent.followups[0]); got != want {
		t.Fatalf("content = %s, want %s", got, want)
	}
}

// TestUploadStagesAnImageReceiptCommandsRefuse ports "stages an uploaded image
// and admits its receipt as that image, which commands do not accept".
func TestUploadStagesAnImageReceiptCommandsRefuse(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	h.store.queueImages(uploadStagedImage)
	receipt, err := h.uploadSvc.UploadImageStream(fileupload.StreamUpload{
		SessionID: string(uploadSessionID),
		Data:      newUploadChunks([]byte{1, 2}, []byte{3, 4}),
		Name:      uploadStringPointer("shot.png"),
	}, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	h.store.mu.Lock()
	if len(h.store.images) != 1 || len(h.store.images[0]) != 1 {
		h.store.mu.Unlock()
		t.Fatalf("saveImages calls = %+v", h.store.images)
	}
	saved := h.store.images[0][0]
	h.store.mu.Unlock()
	if string(saved.Data) != string([]byte{1, 2, 3, 4}) || saved.MediaType != "image/png" ||
		saved.Name == nil || *saved.Name != "shot.png" {
		t.Fatalf("saved image = %+v", saved)
	}
	if receipt.Image != uploadStagedImage {
		t.Fatalf("receipt image = %+v", receipt.Image)
	}
	staged, ok := h.uploadSvc.Resolve(h.agent, receipt.ReceiptID)
	if !ok || staged.Type != fileupload.StagedImage || staged.Image == nil ||
		*staged.Image != uploadStagedImage || staged.EncodedBytes != 4 {
		t.Fatalf("resolve = %+v ok=%v", staged, ok)
	}

	invocations := 0
	if _, err := h.commands.Register(h.root, commands.CommandDefinition{
		Name: "files", Description: "Use staged files",
		Input: &commands.CommandInputDescriptor{Hint: "<task>", Attachments: true},
		Handler: func(commands.CommandInvocation) (commands.CommandResult, error) {
			invocations++
			return commands.SuccessSilent(), nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	execution, err := h.commands.Execute(context.Background(), h.agent, "/files inspect",
		[]commands.CommandSubmitAttachment{{Type: "file", ReceiptID: string(receipt.ReceiptID)}})
	if err != nil {
		t.Fatal(err)
	}
	if invocations != 0 {
		t.Fatalf("handler calls = %d, want none", invocations)
	}
	if execution == nil || execution.Result.Kind != commands.KindError {
		t.Fatalf("execution = %+v, want an error result", execution)
	}
	if _, err := h.prompt(h.promptRequest("req-1", "queue", []PromptContentPart{
		uploadFilePart(string(receipt.ReceiptID)), uploadTextPart("look"),
	})); err != nil {
		t.Fatal(err)
	}
	want := jsonOf(t, []llm.ContentBlock{llm.ImageBlock(uploadStagedImage), llm.TextBlock("look")})
	if got := contentJSON(t, h.agent.followups[0]); got != want {
		t.Fatalf("content = %s, want %s", got, want)
	}
	if _, _, images := h.store.counts(); images != 1 {
		t.Fatalf("saveImages calls = %d, want 1", images)
	}
}

// TestUploadRefusesAnImageForATextModel ports "refuses an uploaded image for a
// model without image input".
func TestUploadRefusesAnImageForATextModel(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	h.store.queueImages(uploadStagedImage)
	receipt, err := h.uploadSvc.UploadImageStream(fileupload.StreamUpload{
		SessionID: string(uploadSessionID), Data: newUploadChunks([]byte{1}),
	}, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	h.modelInfoHook = func(provider, model string) (llm.LlmResolvedModelInfo, error) {
		return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{
			Provider: "fixture", ID: "fixture-model", Name: "Fixture",
			InputModalities: []llm.ModelModality{llm.ModalityText},
		}}, nil
	}
	_, err = h.prompt(h.promptRequest("req-1", "queue", []PromptContentPart{
		uploadFilePart(string(receipt.ReceiptID)),
	}))
	if code := uploadCode(t, err); code != "session/attachment-invalid" {
		t.Fatalf("error = %v", err)
	}
	if reason := uploadReason(t, err); reason != "MODEL_DOES_NOT_SUPPORT_IMAGES" {
		t.Fatalf("reason = %q", reason)
	}
	if h.agent.followupCount() != 0 {
		t.Fatal("the prompt was delivered")
	}
}

// TestUploadRefusesImagesOverTheMessageLimit ports "refuses image receipts whose
// uploads together exceed the message image-byte limit".
func TestUploadRefusesImagesOverTheMessageLimit(t *testing.T) {
	limits := uploadLimits
	limits.MaxMessageImageBytes = 5
	h := newUploadHost(t, "", limits, nil)
	h.store.queueImages(uploadStagedImage)
	h.store.queueImages(uploadStagedImage)
	first, err := h.uploadSvc.UploadImageStream(fileupload.StreamUpload{
		SessionID: string(uploadSessionID), Data: newUploadChunks([]byte{1, 2, 3}),
	}, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.uploadSvc.UploadImageStream(fileupload.StreamUpload{
		SessionID: string(uploadSessionID), Data: newUploadChunks([]byte{4, 5, 6}),
	}, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.prompt(h.promptRequest("req-1", "queue", []PromptContentPart{
		uploadFilePart(string(first.ReceiptID)), uploadFilePart(string(second.ReceiptID)),
	}))
	if code := uploadCode(t, err); code != "session/attachment-invalid" {
		t.Fatalf("error = %v", err)
	}
	if reason := uploadReason(t, err); reason != "IMAGES_TOO_LARGE" {
		t.Fatalf("reason = %q", reason)
	}
	if h.agent.followupCount() != 0 {
		t.Fatal("the prompt was delivered")
	}
}

// TestUploadIssuesNoReceiptForACancelledImage ports "issues no receipt for an
// image upload cancelled after its last chunk or during storage".
func TestUploadIssuesNoReceiptForACancelledImage(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	afterBody, cancelBody := context.WithCancel(context.Background())
	chunks := newUploadChunks([]byte{1, 2, 3})
	chunks.after = cancelBody
	if _, err := h.uploadSvc.UploadImageStream(fileupload.StreamUpload{
		SessionID: string(uploadSessionID), Data: chunks, Signal: afterBody,
	}, "image/png"); err == nil {
		t.Fatal("a cancelled upload produced a receipt")
	} else if remote := gateway.RemoteErrorOf(err); remote == nil ||
		remote.Code != "gateway/internal" || !strings.Contains(remote.Message, "failed to store file upload") {
		t.Fatalf("error = %v", err)
	}
	if _, _, images := h.store.counts(); images != 0 {
		t.Fatalf("saveImages calls = %d, want none", images)
	}

	duringStorage, cancelStorage := context.WithCancel(context.Background())
	release, complete := h.store.queueGatedImages()
	uploading := make(chan error, 1)
	go func() {
		_, err := h.uploadSvc.UploadImageStream(fileupload.StreamUpload{
			SessionID: string(uploadSessionID), Data: newUploadChunks([]byte{1, 2, 3}),
			Signal: duringStorage,
		}, "image/png")
		uploading <- err
	}()
	waitForUpload(t, func() bool {
		_, _, images := h.store.counts()
		return images == 1
	})
	cancelStorage()
	complete(uploadStagedImage)
	// The image whose storage began stays stored; only its receipt is withheld.
	if err := <-uploading; err == nil {
		t.Fatal("a cancelled upload produced a receipt")
	} else if remote := gateway.RemoteErrorOf(err); remote == nil ||
		remote.Code != "gateway/internal" || !strings.Contains(remote.Message, "failed to store file upload") {
		t.Fatalf("error = %v", err)
	}
	_ = release
}

// waitForUpload polls cond until it holds, failing the test on timeout.
func waitForUpload(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition never held")
}

// TestUploadRefusesImagesPastTheLimits ports "refuses an image past the
// per-image byte limit without reading further, and an unaccepted type".
func TestUploadRefusesImagesPastTheLimits(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	overLimit := newUploadChunks([]byte{1, 2, 3}, []byte{4, 5})
	overLimit.fail = errors.New("read past the limit")
	if _, err := h.uploadSvc.UploadImageStream(fileupload.StreamUpload{
		SessionID: string(uploadSessionID), Data: overLimit,
	}, "image/png"); uploadCode(t, err) != "session/attachment-invalid" ||
		uploadReason(t, err) != "IMAGE_TOO_LARGE" {
		t.Fatalf("error = %v", err)
	}
	if _, err := h.uploadSvc.UploadImageStream(fileupload.StreamUpload{
		SessionID: string(uploadSessionID), Data: newUploadChunks([]byte{1}),
	}, "image/bmp"); uploadCode(t, err) != "session/attachment-invalid" ||
		uploadReason(t, err) != "UNSUPPORTED_IMAGE_TYPE" {
		t.Fatalf("error = %v", err)
	}
	if _, _, images := h.store.counts(); images != 0 {
		t.Fatalf("saveImages calls = %d, want none", images)
	}
}

// TestUploadStopsAtTheMessageByteLimit ports "stops reading an image at the
// message byte limit when it is below the per-image limit".
func TestUploadStopsAtTheMessageByteLimit(t *testing.T) {
	limits := uploadLimits
	limits.MaxImageBytes = 8
	limits.MaxMessageImageBytes = 3
	h := newUploadHost(t, "", limits, nil)
	overLimit := newUploadChunks([]byte{1, 2}, []byte{3, 4})
	overLimit.fail = errors.New("read past the limit")
	if _, err := h.uploadSvc.UploadImageStream(fileupload.StreamUpload{
		SessionID: string(uploadSessionID), Data: overLimit,
	}, "image/png"); uploadCode(t, err) != "session/attachment-invalid" ||
		uploadReason(t, err) != "IMAGE_TOO_LARGE" {
		t.Fatalf("error = %v", err)
	}
	if _, _, images := h.store.counts(); images != 0 {
		t.Fatalf("saveImages calls = %d, want none", images)
	}
}

// TestUploadStreamNameIsOptionalAndFailuresMap ports "keeps the stream name
// optional and maps storage failures through the same error vocabulary".
func TestUploadStreamNameIsOptionalAndFailuresMap(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	stream := newUploadChunks()
	receipt, err := h.uploadSvc.UploadStream(fileupload.StreamUpload{
		SessionID: string(uploadSessionID), Data: stream,
	})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.File.Name != "file" || receipt.File.Bytes != 0 {
		t.Fatalf("file = %+v", receipt.File)
	}
	h.store.mu.Lock()
	last := h.store.streams[len(h.store.streams)-1]
	h.store.mu.Unlock()
	if last.Data != stream || last.Name != nil || last.Signal != nil {
		t.Fatalf("last saveFileStream = %+v", last)
	}
	h.store.queueStreamError(errors.New("disk offline"))
	_, err = h.uploadSvc.UploadStream(fileupload.StreamUpload{
		SessionID: string(uploadSessionID), Data: newUploadChunks([]byte{1}),
	})
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/internal" ||
		remote.Message != "failed to store file upload: Error: disk offline" {
		t.Fatalf("error = %v", err)
	}
}

// TestPromptRejectsAFileThatWasNeverStaged ports "rejects a prompt citing a file
// that was never staged for the session".
func TestPromptRejectsAFileThatWasNeverStaged(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	_, err := h.prompt(h.promptRequest("req-1", "queue", []PromptContentPart{
		uploadImagePart("AAAA"), uploadFilePart("missing-receipt"),
	}))
	if code := uploadCode(t, err); code != "session/attachment-invalid" {
		t.Fatalf("error = %v", err)
	}
	if reason := uploadReason(t, err); reason != "FILE_NOT_STAGED" {
		t.Fatalf("reason = %q", reason)
	}
	if h.agent.followupCount() != 0 {
		t.Fatal("the prompt was delivered")
	}
	if _, _, images := h.store.counts(); images != 0 {
		t.Fatalf("saveImages calls = %d, want none", images)
	}
}

// TestPromptAdmitsAnImageWithoutAModelSelection ports "admits an image before
// the Agent has a model selection".
func TestPromptAdmitsAnImageWithoutAModelSelection(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	h.agent.options.Provider = ""
	h.agent.options.Model = ""
	if current := h.agent.model.Current(); current != nil {
		t.Fatalf("current = %+v, want none", current)
	}
	image := attachment.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("ab", 32)),
		MediaType:    "image/png", Bytes: 3, Width: 1, Height: 1,
	}
	h.store.queueImages(image)
	value, err := h.prompt(h.promptRequest("req-1", "queue", []PromptContentPart{
		uploadImagePart("AAAA"),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !value.Accepted {
		t.Fatalf("value = %+v", value)
	}
	if atomic.LoadInt32(&h.modelInfoCalls) != 0 {
		t.Fatal("the model metadata was read without a selection")
	}
	if h.agent.followupCount() != 1 {
		t.Fatalf("followup calls = %d, want 1", h.agent.followupCount())
	}
	want := jsonOf(t, []llm.ContentBlock{llm.ImageBlock(image)})
	if got := contentJSON(t, h.agent.followups[0]); got != want {
		t.Fatalf("content = %s, want %s", got, want)
	}
}

// TestUploadPublishesNoReceiptAfterDisposal ports "publishes no receipt when its
// exact Agent is disposed during storage".
func TestUploadPublishesNoReceiptAfterDisposal(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	saved := make(chan attachment.FileAttachmentRef, 1)
	h.store.fileHook = func(attachment.SaveFileAttachment) (attachment.FileAttachmentRef, error) {
		ref := <-saved
		return ref, nil
	}
	uploading := make(chan error, 1)
	go func() {
		_, err := h.uploadSvc.Upload(context.Background(), h.agent, fileupload.EncodedFileUploadRequest{
			Data: "AAAA", Name: uploadStringPointer("late.bin"),
		})
		uploading <- err
	}()
	waitForUpload(t, func() bool {
		files, _, _ := h.store.counts()
		return files == 1
	})
	h.dispose()
	saved <- attachment.FileAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("ab", 32)),
		Name:         "late.bin", Bytes: 3,
	}
	// A disposed Agent has no live registration, so staging refuses.
	if err := <-uploading; uploadCode(t, err) != "session/not-found" {
		t.Fatalf("error = %v", err)
	}
}

// TestUploadResolverIsFiberScoped ports "resolves a cold ordinary Agent and
// releases the resolver with its registering fiber".
func TestUploadResolverIsFiberScoped(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	h.dispose()
	calls := 0
	resolve := func(_ context.Context, sessionID string) (agent.Agent, error) {
		calls++
		if _, err := h.agents.Register(h.root, h.agent); err != nil {
			return nil, err
		}
		return h.agent, nil
	}
	owner := &uploadResolverOwner{resolve: resolve}
	first, err := h.root.Plugin(owner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.uploadSvc.RegisterAgentResolver(resolve); err == nil {
		t.Fatal("a second resolver was accepted")
	} else if !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("error = %v", err)
	}
	if _, err := h.uploadSvc.UploadStream(fileupload.StreamUpload{
		SessionID: string(uploadSessionID), Data: newUploadChunks([]byte{1}),
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("resolver calls = %d, want 1", calls)
	}
	if err := first.Dispose(); err != nil {
		t.Fatal(err)
	}
	second, err := h.root.Plugin(&uploadResolverOwner{resolve: resolve}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if second.State() != cordis.Active {
		t.Fatalf("second fiber state = %v", second.State())
	}
	if err := second.Dispose(); err != nil {
		t.Fatal(err)
	}
	disposeResolver, err := h.uploadSvc.RegisterAgentResolver(resolve)
	if err != nil {
		t.Fatal(err)
	}
	disposeResolver()
	replacement := func(context.Context, string) (agent.Agent, error) { return h.agent, nil }
	disposeReplacement, err := h.uploadSvc.RegisterAgentResolver(replacement)
	if err != nil {
		t.Fatal(err)
	}
	// The stale disposer must not remove the replacement.
	disposeResolver()
	if _, err := h.uploadSvc.RegisterAgentResolver(replacement); err == nil {
		t.Fatal("the replacement was released by a stale disposer")
	}
	disposeReplacement()
}

// TestUploadRejectsAColdUploadWithoutAResolver ports "rejects a cold upload when
// no Agent resolver is registered".
func TestUploadRejectsAColdUploadWithoutAResolver(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	h.dispose()
	if _, err := h.uploadSvc.UploadStream(fileupload.StreamUpload{
		SessionID: string(uploadSessionID), Data: newUploadChunks(),
	}); uploadCode(t, err) != "session/not-found" {
		t.Fatalf("error = %v", err)
	}
}

// TestUploadRejectsSubagentUploads ports "rejects subagent uploads before
// storing bytes".
func TestUploadRejectsSubagentUploads(t *testing.T) {
	h := newUploadHost(t, session.OriginSubagent, uploadLimits, nil)
	if _, err := h.uploadSvc.Upload(context.Background(), h.agent, fileupload.EncodedFileUploadRequest{
		Data: "AAAA",
	}); uploadCode(t, err) != "subagent/attachment-invalid" ||
		uploadReason(t, err) != "SUBAGENT_FILE_UNSUPPORTED" {
		t.Fatalf("error = %v", err)
	}
	if files, _, _ := h.store.counts(); files != 0 {
		t.Fatalf("saveFile calls = %d, want none", files)
	}
	if _, err := h.uploadSvc.UploadImageStream(fileupload.StreamUpload{
		SessionID: string(uploadSessionID), Data: newUploadChunks([]byte{1}),
	}, "image/png"); uploadCode(t, err) != "subagent/attachment-invalid" ||
		uploadReason(t, err) != "SUBAGENT_FILE_UNSUPPORTED" {
		t.Fatalf("error = %v", err)
	}
	if _, _, images := h.store.counts(); images != 0 {
		t.Fatalf("saveImages calls = %d, want none", images)
	}
}

// TestUploadIsolatesReceiptsBySessionObject ports "isolates receipts by Session
// object even when Session ids match".
func TestUploadIsolatesReceiptsBySessionObject(t *testing.T) {
	owner := newUploadHost(t, "", uploadLimits, nil)
	other := newUploadHost(t, "", uploadLimits, nil)
	if other.agent.session.ID() != owner.agent.session.ID() {
		t.Fatal("the fixture ids differ")
	}
	if other.agent.session == owner.agent.session {
		t.Fatal("the fixture shares one Session object")
	}
	receipt, err := owner.uploadSvc.Upload(context.Background(), owner.agent, fileupload.EncodedFileUploadRequest{Data: "AAAA"})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := owner.uploadSvc.BindPrompt(owner.agent,
		[]fileupload.FileUploadReceiptID{receipt.ReceiptID}, "owner-prompt")
	if err != nil {
		t.Fatal(err)
	}
	binding.Commit()

	if _, ok := owner.uploadSvc.Resolve(other.agent, receipt.ReceiptID); ok {
		t.Fatal("the other Session resolved the owner's receipt")
	}
	if _, err := owner.uploadSvc.BindPrompt(other.agent,
		[]fileupload.FileUploadReceiptID{receipt.ReceiptID}, "other-prompt"); err == nil {
		t.Fatal("the other Session bound the owner's receipt")
	} else if uploadCode(t, err) != "session/attachment-invalid" || uploadReason(t, err) != "FILE_NOT_STAGED" {
		t.Fatalf("error = %v", err)
	}
	owner.uploadSvc.RetirePrompt(other.agent, "owner-prompt")
	if staged, ok := owner.uploadSvc.Resolve(owner.agent, receipt.ReceiptID); !ok ||
		staged.Type != fileupload.StagedFile {
		t.Fatal("the other Session retired the owner's receipt")
	}
	owner.uploadSvc.RetirePrompt(owner.agent, "owner-prompt")
	if _, ok := owner.uploadSvc.Resolve(owner.agent, receipt.ReceiptID); ok {
		t.Fatal("the owner's receipt was not retired")
	}
}

// TestUploadRetiresAcceptedReceipts ports "retires accepted receipts after their
// rpcId becomes observable".
func TestUploadRetiresAcceptedReceipts(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	h.uploadSvc.RetirePrompt(h.agent, "not-staged")
	receipt, err := h.uploadSvc.Upload(context.Background(), h.agent, fileupload.EncodedFileUploadRequest{Data: "AAAA"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.prompt(h.promptRequest("req-1", "queue", []PromptContentPart{
		uploadFilePart(string(receipt.ReceiptID)),
	})); err != nil {
		t.Fatal(err)
	}
	if staged, ok := h.uploadSvc.Resolve(h.agent, receipt.ReceiptID); !ok || staged.Type != fileupload.StagedFile {
		t.Fatal("the accepted receipt was retired too early")
	}
	h.uploadSvc.RetirePrompt(h.agent, "other-request")
	if _, ok := h.uploadSvc.Resolve(h.agent, receipt.ReceiptID); !ok {
		t.Fatal("an unrelated request retired the receipt")
	}
	h.uploadSvc.RetirePrompt(h.agent, "req-1")
	if _, ok := h.uploadSvc.Resolve(h.agent, receipt.ReceiptID); ok {
		t.Fatal("the observing request did not retire the receipt")
	}
}

// TestUploadRetiresObservedReceipts ports "retires observed prompt receipts and
// drops staged state with the Session".
func TestUploadRetiresObservedReceipts(t *testing.T) {
	first := newUploadHost(t, "", uploadLimits, nil)
	observed, err := first.uploadSvc.Upload(context.Background(), first.agent,
		fileupload.EncodedFileUploadRequest{Data: "AAAA"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.prompt(first.promptRequest("req-1", "queue", []PromptContentPart{
		uploadFilePart(string(observed.ReceiptID)),
	})); err != nil {
		t.Fatal(err)
	}
	// A numeric rpcId is not the observing identity, so nothing retires.
	if _, err := first.agent.session.Append(session.EventUserMessage, llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("extension event")},
		llm.MessageSource{Kind: llm.SourceUser, Raw: []byte(`{"kind":"user","rpcId":1}`)},
	), &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	if _, ok := first.uploadSvc.Resolve(first.agent, observed.ReceiptID); !ok {
		t.Fatal("a numeric rpcId retired the receipt")
	}
	if _, err := first.agent.session.Append(session.EventUserMessage, llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("observed")},
		userSource(),
	), &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	if _, ok := first.uploadSvc.Resolve(first.agent, observed.ReceiptID); ok {
		t.Fatal("the observed rpcId did not retire the receipt")
	}

	second := newUploadHost(t, "", uploadLimits, nil)
	abandoned, err := second.uploadSvc.Upload(context.Background(), second.agent,
		fileupload.EncodedFileUploadRequest{Data: "AAAA"})
	if err != nil {
		t.Fatal(err)
	}
	second.root.Emit(session.EventSessionDisposed, second.agent.session)
	if _, ok := second.uploadSvc.Resolve(second.agent, abandoned.ReceiptID); ok {
		t.Fatal("a disposed Session kept its staged state")
	}
}

// TestPromptDeduplicatesARetriedRPCID ports "deduplicates a retried rpcId already
// present in the Agent inbox".
func TestPromptDeduplicatesARetriedRPCID(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	request := h.promptRequest("req-1", "queue", []PromptContentPart{uploadTextPart("once")})
	if _, err := h.prompt(request); err != nil {
		t.Fatal(err)
	}
	value, err := h.prompt(request)
	if err != nil || !value.Accepted {
		t.Fatalf("retry = %+v err=%v", value, err)
	}
	if h.agent.followupCount() != 1 {
		t.Fatalf("followup calls = %d, want 1", h.agent.followupCount())
	}
}

// TestPromptDeduplicatesAClaimedOrRemovedInput ports the it.each
// "deduplicates a %s input before user/message is logged" (claimed, removed).
func TestPromptDeduplicatesAClaimedOrRemovedInput(t *testing.T) {
	for _, state := range []string{"claimed", "removed"} {
		t.Run(state, func(t *testing.T) {
			h := newUploadHost(t, "", uploadLimits, nil)
			file, err := h.uploadSvc.Upload(context.Background(), h.agent,
				fileupload.EncodedFileUploadRequest{Data: "AAAA"})
			if err != nil {
				t.Fatal(err)
			}
			request := h.promptRequest("req-1", "queue", []PromptContentPart{uploadFilePart(string(file.ReceiptID))})
			if _, err := h.prompt(request); err != nil {
				t.Fatal(err)
			}
			if state == "removed" {
				nextTurn := h.agent.inbox.NextTurn()
				if len(nextTurn) != 1 {
					t.Fatalf("pending = %d, want 1", len(nextTurn))
				}
				result, err := h.controller.UpdateQueue(SessionUpdateQueueRequest{
					SessionID: h.agent.ID(), ItemID: nextTurn[0].ID,
					Action: QueueAction{Kind: QueueActionRemove},
				})
				if err != nil || !result.Accepted {
					t.Fatalf("remove = %+v err=%v", result, err)
				}
				if _, ok := h.uploadSvc.Resolve(h.agent, file.ReceiptID); ok {
					t.Fatal("the removed occurrence kept its receipt")
				}
			} else {
				if _, err := h.agent.session.Append(agent.EventInboxSpliced, agent.InboxSplicedData{
					Target: agent.NextTurn, Start: 0, RemovedCount: uploadIntPointer(1), Inserted: []llm.Message{},
				}, nil); err != nil {
					t.Fatal(err)
				}
				if err := h.agent.inbox.Clear(); err != nil {
					t.Fatal(err)
				}
			}
			if pending := h.agent.inbox.NextTurn(); len(pending) != 0 {
				t.Fatalf("pending = %d, want none", len(pending))
			}
			value, err := h.prompt(request)
			if err != nil || !value.Accepted {
				t.Fatalf("retry = %+v err=%v", value, err)
			}
			if h.agent.followupCount() != 1 {
				t.Fatalf("followup calls = %d, want 1", h.agent.followupCount())
			}
		})
	}
}

// uploadIntPointer boxes one int.
func uploadIntPointer(value int) *int { return &value }

// TestPromptDoesNotReuseInheritedAcceptance ports "does not reuse inherited
// acceptance when a copied message is reinserted in the child".
func TestPromptDoesNotReuseInheritedAcceptance(t *testing.T) {
	ancestor, err := session.NewSession("ancestor", nil,
		&session.SessionHeader{Version: session.SessionFormatVersion, ID: "ancestor"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("parent input")}, userSource())
	if _, err := ancestor.Append(agent.EventInboxSpliced, agent.InboxSplicedData{
		Target: agent.NextTurn, Start: 0, Inserted: []llm.Message{message},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ancestor.Append(agent.EventInboxSpliced, agent.InboxSplicedData{
		Target: agent.NextTurn, Start: 0, RemovedCount: uploadIntPointer(1), Inserted: []llm.Message{},
	}, nil); err != nil {
		t.Fatal(err)
	}
	h := newUploadHost(t, "", uploadLimits, ancestor.SnapshotEvents(0, -1))
	if _, err := h.agent.session.Append(agent.EventInboxSpliced, agent.InboxSplicedData{
		Target: agent.NextStep, Start: 0, Inserted: []llm.Message{message},
	}, nil); err != nil {
		t.Fatal(err)
	}
	request := h.promptRequest("req-1", "queue", []PromptContentPart{uploadTextPart("child input")})
	if _, err := h.prompt(request); err != nil {
		t.Fatal(err)
	}
	if _, err := h.prompt(request); err != nil {
		t.Fatal(err)
	}
	if h.agent.followupCount() != 1 {
		t.Fatalf("followup calls = %d, want 1", h.agent.followupCount())
	}
	if pending := h.agent.inbox.NextTurn(); len(pending) != 1 || pending[0].ID == message.ID {
		t.Fatalf("pending = %+v, want one new message", pending)
	}
}

// TestPromptRecoversAcceptanceFromARemovedInsertion ports "recovers acceptance
// from an insertion already removed before the first retry lookup".
func TestPromptRecoversAcceptanceFromARemovedInsertion(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("accepted")}, userSource())
	if _, err := h.agent.session.Append(agent.EventInboxSpliced, agent.InboxSplicedData{
		Target: agent.NextTurn, Start: 0, Inserted: []llm.Message{message},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.agent.session.Append(agent.EventInboxSpliced, agent.InboxSplicedData{
		Target: agent.NextTurn, Start: 0, RemovedCount: uploadIntPointer(1), Inserted: []llm.Message{},
		Outcome: agent.InboxOutcomeCanceled,
	}, nil); err != nil {
		t.Fatal(err)
	}
	value, err := h.prompt(h.promptRequest("req-1", "queue", []PromptContentPart{uploadTextPart("retry")}))
	if err != nil || !value.Accepted {
		t.Fatalf("prompt = %+v err=%v", value, err)
	}
	if h.agent.followupCount() != 0 {
		t.Fatal("the recovered acceptance delivered a second message")
	}
}

// TestPromptAcceptsConcurrentRetriesOnce ports the it.each "accepts concurrent
// %s retries only once after asynchronous preparation" (queue, steer).
func TestPromptAcceptsConcurrentRetriesOnce(t *testing.T) {
	for _, mode := range []string{"queue", "steer"} {
		t.Run(mode, func(t *testing.T) {
			h := newUploadHost(t, "", uploadLimits, nil)
			entered := make(chan struct{})
			firstRelease := make(chan struct{})
			secondRelease := make(chan struct{})
			accepted := make(chan struct{})
			var once sync.Once
			h.agent.onAccept = func(agent.InboxTarget, llm.Message) { once.Do(func() { close(accepted) }) }
			var calls int32
			h.admitHook = func(store attachment.AttachmentStore, parts []attachment.AttachmentAdmissionPart) ([]llm.ContentBlock, error) {
				switch atomic.AddInt32(&calls, 1) {
				case 1:
					<-firstRelease
				case 2:
					close(entered)
					<-secondRelease
				}
				return admissionToBlocks(store, parts)
			}
			request := h.promptRequest("req-1", mode, []PromptContentPart{uploadTextPart("once")})
			type outcome struct {
				value SessionPromptValue
				err   error
			}
			firstDone := make(chan outcome, 1)
			secondDone := make(chan outcome, 1)
			go func() {
				value, err := h.prompt(request)
				firstDone <- outcome{value, err}
			}()
			// The second caller must arrive while the first is still admitting.
			waitForUpload(t, func() bool { return atomic.LoadInt32(&calls) >= 1 })
			go func() {
				value, err := h.prompt(request)
				secondDone <- outcome{value, err}
			}()
			<-entered
			close(firstRelease)
			<-accepted
			close(secondRelease)
			first, second := <-firstDone, <-secondDone
			if first.err != nil || !first.value.Accepted || second.err != nil || !second.value.Accepted {
				t.Fatalf("first = %+v err=%v second = %+v err=%v", first.value, first.err, second.value, second.err)
			}
			wantFollowups := 1
			wantSteers := 0
			if mode == "steer" {
				wantFollowups, wantSteers = 0, 1
			}
			if h.agent.followupCount() != wantFollowups || h.agent.steerCount() != wantSteers {
				t.Fatalf("deliveries = followup %d steer %d", h.agent.followupCount(), h.agent.steerCount())
			}
			if mode == "queue" && len(h.agent.inbox.NextTurn()) != 1 {
				t.Fatalf("next-turn = %d, want 1", len(h.agent.inbox.NextTurn()))
			}
			if mode == "steer" && len(h.agent.inbox.NextStep()) != 1 {
				t.Fatalf("next-step = %d, want 1", len(h.agent.inbox.NextStep()))
			}
		})
	}
}

// TestPromptSkipsImagePreparationForAReusedRetry ports "skips image preparation
// for a serialized retry already accepted".
func TestPromptSkipsImagePreparationForAReusedRetry(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	release, complete := h.store.queueGatedImages()
	request := h.promptRequest("req-1", "queue", []PromptContentPart{uploadImagePart("AAAA")})
	type outcome struct {
		value SessionPromptValue
		err   error
	}
	firstDone := make(chan outcome, 1)
	secondDone := make(chan outcome, 1)
	go func() {
		value, err := h.prompt(request)
		firstDone <- outcome{value, err}
	}()
	waitForUpload(t, func() bool {
		_, _, images := h.store.counts()
		return images == 1
	})
	go func() {
		value, err := h.prompt(request)
		secondDone <- outcome{value, err}
	}()
	complete(uploadStagedImage)
	first, second := <-firstDone, <-secondDone
	if first.err != nil || !first.value.Accepted || second.err != nil || !second.value.Accepted {
		t.Fatalf("first = %+v err=%v second = %+v err=%v", first.value, first.err, second.value, second.err)
	}
	_ = release
	if _, _, images := h.store.counts(); images != 1 {
		t.Fatalf("saveImages calls = %d, want 1", images)
	}
	if h.agent.followupCount() != 1 {
		t.Fatalf("followup calls = %d, want 1", h.agent.followupCount())
	}
}

// TestPromptAcknowledgesAcceptanceAfterAFailedConcurrentPreparation ports
// "acknowledges acceptance when concurrent preparation fails after another call
// accepts".
func TestPromptAcknowledgesAcceptanceAfterAFailedConcurrentPreparation(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	h.admitHook = func(attachment.AttachmentStore, []attachment.AttachmentAdmissionPart) ([]llm.ContentBlock, error) {
		enteredNeed := false
		once.Do(func() { enteredNeed = true })
		if enteredNeed {
			close(entered)
			<-release
			return nil, errors.New("preparation failed")
		}
		return []llm.ContentBlock{llm.TextBlock("once")}, nil
	}
	request := h.promptRequest("req-1", "queue", []PromptContentPart{uploadTextPart("once")})
	type outcome struct {
		value SessionPromptValue
		err   error
	}
	firstDone := make(chan outcome, 1)
	go func() {
		value, err := h.prompt(request)
		firstDone <- outcome{value, err}
	}()
	<-entered
	value, err := h.prompt(request)
	if err != nil || !value.Accepted {
		t.Fatalf("second = %+v err=%v", value, err)
	}
	close(release)
	first := <-firstDone
	if first.err != nil || !first.value.Accepted {
		t.Fatalf("first = %+v err=%v", first.value, first.err)
	}
	if h.agent.followupCount() != 1 {
		t.Fatalf("followup calls = %d, want 1", h.agent.followupCount())
	}
}

// TestPromptDeduplicatesARetryInTheDurableLog ports "deduplicates a retried rpcId
// already present in the durable log".
func TestPromptDeduplicatesARetryInTheDurableLog(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	request := h.promptRequest("req-1", "queue", []PromptContentPart{uploadTextPart("once")})
	if _, err := h.agent.session.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.agent.session.Append(session.EventUserMessage, llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("unidentified")},
		llm.MessageSource{Kind: llm.SourceUser},
	), &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.agent.session.Append(session.EventUserMessage, llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("accepted")}, userSource(),
	), &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	value, err := h.prompt(request)
	if err != nil || !value.Accepted {
		t.Fatalf("prompt = %+v err=%v", value, err)
	}
	if h.agent.followupCount() != 0 {
		t.Fatal("the durable retry was delivered again")
	}
}

// TestPromptRejectsWhenTheAgentDisappears ports "rejects when the Agent
// disappears during prompt admission".
func TestPromptRejectsWhenTheAgentDisappears(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	release, complete := h.store.queueGatedImages()
	result := make(chan error, 1)
	go func() {
		_, err := h.prompt(h.promptRequest("req-1", "queue", []PromptContentPart{uploadImagePart("AAAA")}))
		result <- err
	}()
	waitForUpload(t, func() bool {
		_, _, images := h.store.counts()
		return images == 1
	})
	h.dispose()
	complete(attachment.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("admitted-image"), MediaType: "image/png",
		Bytes: 3, Width: 1, Height: 1,
	})
	_ = release
	if err := <-result; uploadCode(t, err) != "session/not-found" {
		t.Fatalf("error = %v", err)
	}
}

// TestPromptRejectsWhenABoundReceiptRetires ports "rejects when a previously
// bound receipt retires during image admission".
func TestPromptRejectsWhenABoundReceiptRetires(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	receipt, err := h.uploadSvc.Upload(context.Background(), h.agent,
		fileupload.EncodedFileUploadRequest{Data: "AAAA"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.prompt(h.promptRequest("req-1", "queue", []PromptContentPart{
		uploadFilePart(string(receipt.ReceiptID)),
	})); err != nil {
		t.Fatal(err)
	}
	release, complete := h.store.queueGatedImages()
	result := make(chan error, 1)
	go func() {
		_, err := h.prompt(h.promptRequest("req-2", "queue", []PromptContentPart{
			uploadFilePart(string(receipt.ReceiptID)), uploadImagePart("AAAA"),
		}))
		result <- err
	}()
	waitForUpload(t, func() bool {
		_, _, images := h.store.counts()
		return images == 1
	})
	h.uploadSvc.RetirePrompt(h.agent, "req-1")
	complete(attachment.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("admitted-image"), MediaType: "image/png",
		Bytes: 3, Width: 1, Height: 1,
	})
	_ = release
	err = <-result
	if uploadCode(t, err) != "session/attachment-invalid" || uploadReason(t, err) != "FILE_NOT_STAGED" {
		t.Fatalf("error = %v", err)
	}
}

// TestPromptKeepsThePriorBindingWhenALaterAttemptFails ports "keeps the prior
// receipt binding when a later prompt attempt fails".
func TestPromptKeepsThePriorBindingWhenALaterAttemptFails(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	receipt, err := h.uploadSvc.Upload(context.Background(), h.agent,
		fileupload.EncodedFileUploadRequest{Data: "AAAA"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.prompt(h.promptRequest("req-1", "queue", []PromptContentPart{
		uploadFilePart(string(receipt.ReceiptID)),
	})); err != nil {
		t.Fatal(err)
	}
	h.agent.failNextFollowup()
	if _, err := h.prompt(h.promptRequest("req-2", "queue", []PromptContentPart{
		uploadFilePart(string(receipt.ReceiptID)),
	})); uploadCode(t, err) != "session/agent-busy" {
		t.Fatalf("error = %v", err)
	}
	h.uploadSvc.RetirePrompt(h.agent, "req-1")
	if _, ok := h.uploadSvc.Resolve(h.agent, receipt.ReceiptID); ok {
		t.Fatal("the failed attempt kept the receipt bound to itself")
	}
}

// TestPromptRestoresAnUnboundReceipt ports "restores an unbound receipt after
// prompt delivery fails".
func TestPromptRestoresAnUnboundReceipt(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	receipt, err := h.uploadSvc.Upload(context.Background(), h.agent,
		fileupload.EncodedFileUploadRequest{Data: "AAAA"})
	if err != nil {
		t.Fatal(err)
	}
	h.agent.failNextFollowup()
	if _, err := h.prompt(h.promptRequest("req-1", "queue", []PromptContentPart{
		uploadFilePart(string(receipt.ReceiptID)),
	})); uploadCode(t, err) != "session/agent-busy" {
		t.Fatalf("error = %v", err)
	}
	h.uploadSvc.RetirePrompt(h.agent, "req-1")
	if staged, ok := h.uploadSvc.Resolve(h.agent, receipt.ReceiptID); !ok ||
		staged.Type != fileupload.StagedFile {
		t.Fatal("the failed delivery retired an unbound receipt")
	}
}

// TestPromptRetiresAQueuedReceiptWhenRemoved ports "retires a prompt-bound
// receipt when its queued occurrence is removed".
func TestPromptRetiresAQueuedReceiptWhenRemoved(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	receipt, err := h.uploadSvc.Upload(context.Background(), h.agent,
		fileupload.EncodedFileUploadRequest{Data: "AAAA"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.prompt(h.promptRequest("req-1", "queue", []PromptContentPart{
		uploadFilePart(string(receipt.ReceiptID)),
	})); err != nil {
		t.Fatal(err)
	}
	queued := h.agent.followups[0]
	if err := h.agent.inbox.Append(agent.NextTurn, queued); err != nil {
		t.Fatal(err)
	}
	result, err := h.controller.UpdateQueue(SessionUpdateQueueRequest{
		SessionID: uploadSessionID, ItemID: queued.ID, Action: QueueAction{Kind: QueueActionRemove},
	})
	if err != nil || !result.Accepted {
		t.Fatalf("remove = %+v err=%v", result, err)
	}
	if _, ok := h.uploadSvc.Resolve(h.agent, receipt.ReceiptID); ok {
		t.Fatal("the removed occurrence kept its receipt")
	}
}

// TestUploadKeepsSeparateNamesForIdenticalBytes ports "keeps separate names for
// identical bytes uploaded more than once".
func TestUploadKeepsSeparateNamesForIdenticalBytes(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	first, err := h.uploadSvc.Upload(context.Background(), h.agent, fileupload.EncodedFileUploadRequest{
		Data: "AAAA", Name: uploadStringPointer("first.txt"),
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.uploadSvc.Upload(context.Background(), h.agent, fileupload.EncodedFileUploadRequest{
		Data: "AAAA", Name: uploadStringPointer("second.txt"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.File.AttachmentID != second.File.AttachmentID {
		t.Fatalf("ids = %q and %q, want equal", first.File.AttachmentID, second.File.AttachmentID)
	}
	if first.ReceiptID == second.ReceiptID {
		t.Fatal("the receipts are not distinct")
	}
	if _, err := h.prompt(h.promptRequest("req-1", "queue", []PromptContentPart{
		uploadFilePart(string(first.ReceiptID)), uploadFilePart(string(second.ReceiptID)),
	})); err != nil {
		t.Fatal(err)
	}
	want := jsonOf(t, []llm.ContentBlock{llm.FileBlock(first.File), llm.FileBlock(second.File)})
	if got := contentJSON(t, h.agent.followups[0]); got != want {
		t.Fatalf("content = %s, want %s", got, want)
	}
}

// TestUploadMapsANonCanonicalPayload ports "maps a non-canonical payload to the
// wire attachment error".
func TestUploadMapsANonCanonicalPayload(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	_, err := h.uploadSvc.Upload(context.Background(), h.agent, fileupload.EncodedFileUploadRequest{
		Data: "not base64!!",
	})
	if uploadCode(t, err) != "session/attachment-invalid" || uploadReason(t, err) != "INVALID_FILE_BASE64" {
		t.Fatalf("error = %v", err)
	}
	if files, _, _ := h.store.counts(); files != 0 {
		t.Fatalf("saveFile calls = %d, want none", files)
	}
}

// TestUploadMapsUnexpectedStorageFailures ports "maps an unexpected storage
// failure to the internal wire error".
func TestUploadMapsUnexpectedStorageFailures(t *testing.T) {
	h := newUploadHost(t, "", uploadLimits, nil)
	h.store.fileHook = func(attachment.SaveFileAttachment) (attachment.FileAttachmentRef, error) {
		return attachment.FileAttachmentRef{}, errors.New("disk unavailable")
	}
	_, err := h.uploadSvc.Upload(context.Background(), h.agent, fileupload.EncodedFileUploadRequest{Data: "AAAA"})
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/internal" ||
		remote.Message != "failed to store file upload: Error: disk unavailable" {
		t.Fatalf("error = %v", err)
	}
}
