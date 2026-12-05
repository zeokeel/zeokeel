// Port of DSH packages/client/file-upload/src/index.ts.
//
// Host file-upload service: streamed intake and Session-owned staged
// receipts. Agents come from @deepseek-ai/dsh-agent (packages/core/agent)
// and `commands` from @deepseek-ai/dsh-commands (packages/interaction/commands).

package fileupload

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	harnesserror "github.com/zeokeel/zeokeel/packages/util/error"
)

// ServiceName is the Cordis service name (`ctx.fileUploads`).
const ServiceName = "fileUploads"

// Key is the `fileUploads` service.
var Key = cordis.NewServiceKey[*FileUploads](ServiceName)

// AgentResolver resolves or resumes the ordinary Agent owning one Session.
type AgentResolver func(ctx context.Context, sessionID string) (coreagent.Agent, error)

// PromptFileBinding restores its previous owners on Dispose unless Commit
// was called.
type PromptFileBinding struct {
	settled  bool
	rollback func()
}

// Commit keeps the bindings until queue or history observation retires them.
func (b *PromptFileBinding) Commit() { b.settled = true }

// Dispose rolls back uncommitted bindings.
func (b *PromptFileBinding) Dispose() {
	if b.settled {
		return
	}
	b.settled = true
	b.rollback()
}

type stagedFileUpload struct {
	attachment StagedAttachment
	requestID  *string
}

// FileUploads owns upload storage and receipts keyed by each receiving
// Agent's exact Session.
type FileUploads struct {
	ctx cordis.Context

	mu       sync.Mutex
	staged   map[*session.Session]map[FileUploadReceiptID]*stagedFileUpload
	resolver *AgentResolver
}

func (s *FileUploads) attachments() (attachment.AttachmentStore, error) {
	return s.ctx.Require(attachment.Key)
}

// RegisterAgentResolver registers the resolver used when a raw upload
// addresses a cold Session.
func (s *FileUploads) RegisterAgentResolver(resolve AgentResolver) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.resolver != nil {
		return nil, errors.New("file-upload: Agent resolver is already registered")
	}
	handle := &resolve
	s.resolver = handle
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.resolver == handle {
			s.resolver = nil
		}
	}, nil
}

// Upload persists one encoded upload and stages it under the Agent (the
// `fileUploads/upload` Remote).
func (s *FileUploads) Upload(ctx context.Context, agent coreagent.Agent, request EncodedFileUploadRequest) (FileUploadValue, error) {
	if ctx != nil && ctx.Err() != nil {
		return FileUploadValue{}, context.Cause(ctx)
	}
	file, err := store(s, agent, func(store attachment.AttachmentStore) (attachment.FileAttachmentRef, error) {
		return attachment.AdmitEncodedFile(store, attachment.EncodedFileAttachment{Data: request.Data, Name: request.Name})
	})
	if err != nil {
		return FileUploadValue{}, err
	}
	receipt, err := s.stage(agent, StagedAttachment{Type: StagedFile, File: &file})
	if err != nil {
		return FileUploadValue{}, err
	}
	return FileUploadValue{ReceiptID: receipt, File: file}, nil
}

// StreamUpload is one raw upload for a Session.
type StreamUpload struct {
	SessionID string
	Data      io.Reader
	// Signal is optional cancellation.
	Signal context.Context
	Name   *string
}

// UploadStream persists raw chunks for one Session without aggregating them.
func (s *FileUploads) UploadStream(request StreamUpload) (FileUploadValue, error) {
	agent, err := s.resolveAgent(request.Signal, request.SessionID)
	if err != nil {
		return FileUploadValue{}, err
	}
	file, err := store(s, agent, func(store attachment.AttachmentStore) (attachment.FileAttachmentRef, error) {
		return store.SaveFileStream(attachment.SaveFileStreamAttachment{Data: request.Data, Signal: request.Signal, Name: request.Name})
	})
	if err != nil {
		return FileUploadValue{}, err
	}
	receipt, err := s.stage(agent, StagedAttachment{Type: StagedFile, File: &file})
	if err != nil {
		return FileUploadValue{}, err
	}
	return FileUploadValue{ReceiptID: receipt, File: file}, nil
}

func signalErr(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return nil
}

// UploadImageStream persists one prompt image for a Session: read at most
// min(maxImageBytes, maxMessageImageBytes), then validate, normalize and
// store it the way prompt admission does.
func (s *FileUploads) UploadImageStream(request StreamUpload, mediaType string) (ImageUploadValue, error) {
	agent, err := s.resolveAgent(request.Signal, request.SessionID)
	if err != nil {
		return ImageUploadValue{}, err
	}
	attachments, err := s.attachments()
	if err != nil {
		return ImageUploadValue{}, err
	}
	limits := attachments.ImageLimits()
	if !slices.Contains(limits.MediaTypes, attachment.ImageMediaType(mediaType)) {
		return ImageUploadValue{}, gateway.NewRemoteError("session/attachment-invalid",
			fmt.Sprintf("Image type %s is not accepted by this deployment.", mediaType), map[string]any{"reason": "UNSUPPORTED_IMAGE_TYPE"})
	}
	staged, err := store(s, agent, func(store attachment.AttachmentStore) (StagedAttachment, error) {
		data, err := readAtMost(request.Data, min(limits.MaxImageBytes, limits.MaxMessageImageBytes), request.Signal)
		if err != nil {
			return StagedAttachment{}, err
		}
		if err := signalErr(request.Signal); err != nil {
			return StagedAttachment{}, err
		}
		refs, err := store.SaveImages([]attachment.SaveImageAttachment{{Data: data, MediaType: attachment.ImageMediaType(mediaType), Name: request.Name}})
		if err != nil {
			return StagedAttachment{}, err
		}
		if err := signalErr(request.Signal); err != nil {
			return StagedAttachment{}, err
		}
		return StagedAttachment{Type: StagedImage, Image: &refs[0], EncodedBytes: len(data)}, nil
	})
	if err != nil {
		return ImageUploadValue{}, err
	}
	receipt, err := s.stage(agent, staged)
	if err != nil {
		return ImageUploadValue{}, err
	}
	return ImageUploadValue{ReceiptID: receipt, Image: *staged.Image}, nil
}

// Resolve resolves one staged receipt for the Agent's exact Session.
func (s *FileUploads) Resolve(agent coreagent.Agent, receiptID FileUploadReceiptID) (StagedAttachment, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	upload, ok := s.staged[agent.Session()][receiptID]
	if !ok {
		return StagedAttachment{}, false
	}
	return upload.attachment, true
}

// BindPrompt binds receipts while one prompt enters an Agent inbox.
func (s *FileUploads) BindPrompt(agent coreagent.Agent, receiptIDs []FileUploadReceiptID, requestID string) (*PromptFileBinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	staged := s.staged[agent.Session()]
	type bound struct {
		upload   *stagedFileUpload
		previous *string
	}
	bindings := make([]bound, 0, len(receiptIDs))
	for _, receiptID := range receiptIDs {
		upload, ok := staged[receiptID]
		if !ok {
			return nil, fileNotStaged()
		}
		bindings = append(bindings, bound{upload, upload.requestID})
	}
	for _, b := range bindings {
		id := requestID
		b.upload.requestID = &id
	}
	return &PromptFileBinding{rollback: func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, b := range bindings {
			b.upload.requestID = b.previous
		}
	}}, nil
}

// RetirePrompt retires every receipt accepted by one removed queue occurrence.
func (s *FileUploads) RetirePrompt(agent coreagent.Agent, requestID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retire(agent.Session(), requestID)
}

// store stores one upload for an ordinary Agent; storage failures become
// Remote failures.
func store[T any](s *FileUploads, agent coreagent.Agent, save func(attachment.AttachmentStore) (T, error)) (T, error) {
	var zero T
	if err := assertOrdinaryAgent(agent); err != nil {
		return zero, err
	}
	attachments, err := s.attachments()
	if err == nil {
		var value T
		if value, err = save(attachments); err == nil {
			return value, nil
		}
	}
	if gateway.RemoteErrorOf(err) != nil {
		return zero, err
	}
	if attachment.IsAttachmentError(err) {
		message := err.Error()
		var harness *harnesserror.HarnessError
		if errors.As(err, &harness) {
			message = harness.Message
		}
		return zero, gateway.NewRemoteError("session/attachment-invalid", message, map[string]any{"reason": attachment.CodeOf(err)})
	}
	return zero, withCause(gateway.NewRemoteError("gateway/internal", "failed to store file upload: "+jsErrorString(err), map[string]any{}), err)
}

// jsErrorString is JS String(error): `Name: message` for an Error.
func jsErrorString(err error) string {
	return "Error: " + err.Error()
}

type causedRemoteError struct {
	*gateway.RemoteError
	cause error
}

func (e causedRemoteError) Unwrap() []error { return []error{e.RemoteError, e.cause} }

func withCause(remote *gateway.RemoteError, cause error) error {
	return causedRemoteError{remote, cause}
}

func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func (s *FileUploads) agents() (*coreagent.AgentRegistry, bool) { return s.ctx.Get(coreagent.Key) }

// stage stages one stored upload under a new receipt.
func (s *FileUploads) stage(agent coreagent.Agent, attachment StagedAttachment) (FileUploadReceiptID, error) {
	agents, ok := s.agents()
	var live coreagent.Agent
	found := false
	if ok {
		live, found = agents.Get(agent.ID())
	}
	if !found || live != agent {
		id := string(agent.ID())
		return "", gateway.NewRemoteError("session/not-found",
			`session "`+id+`" was disposed before its file upload completed`, map[string]any{"sessionId": id})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	staged := s.staged[agent.Session()]
	if staged == nil {
		staged = map[FileUploadReceiptID]*stagedFileUpload{}
		s.staged[agent.Session()] = staged
	}
	receipt := FileUploadReceiptID(randomUUID())
	staged[receipt] = &stagedFileUpload{attachment: attachment}
	return receipt, nil
}

func (s *FileUploads) resolveAgent(ctx context.Context, sessionID string) (coreagent.Agent, error) {
	if agents, ok := s.agents(); ok {
		if live, found := agents.Get(session.SessionID(sessionID)); found {
			return live, nil
		}
	}
	s.mu.Lock()
	resolver := s.resolver
	s.mu.Unlock()
	if resolver == nil {
		return nil, gateway.NewRemoteError("session/not-found", `session "`+sessionID+`" is not attached`, map[string]any{"sessionId": sessionID})
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return (*resolver)(ctx, sessionID)
}

func assertOrdinaryAgent(agent coreagent.Agent) error {
	if agent.Session().Header().Origin == session.OriginSubagent {
		return gateway.NewRemoteError("subagent/attachment-invalid", "subagent conversations do not accept file uploads", map[string]any{"reason": "SUBAGENT_FILE_UNSUPPORTED"})
	}
	return nil
}

// userMessageSource is the part of a `user/message` payload this service
// reads: the source kind and the accepting rpcId.
type userMessageSource struct {
	Source struct {
		Kind  string          `json:"kind"`
		RPCID json.RawMessage `json:"rpcId"`
	} `json:"source"`
}

func (s *FileUploads) observeSessionEvent(owner *session.Session, event session.SessionEvent) {
	if event.Type != session.EventUserMessage {
		return
	}
	data, err := session.DecodeData[userMessageSource](event)
	if err != nil || data.Source.Kind != llm.SourceUser || data.Source.RPCID == nil {
		return
	}
	var rpcID string
	if json.Unmarshal(data.Source.RPCID, &rpcID) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retire(owner, rpcID)
}

func (s *FileUploads) retire(session *session.Session, requestID string) {
	staged := s.staged[session]
	if staged == nil {
		return
	}
	for receipt, upload := range staged {
		if upload.requestID != nil && *upload.requestID == requestID {
			delete(staged, receipt)
		}
	}
	if len(staged) == 0 {
		delete(s.staged, session)
	}
}

// readAtMost collects one body of at most limit bytes, refusing it as soon
// as it passes the limit.
func readAtMost(data io.Reader, limit int, signal context.Context) ([]byte, error) {
	var out []byte
	buffer := make([]byte, 1<<16)
	for {
		n, err := data.Read(buffer)
		if n > 0 {
			if err := signalErr(signal); err != nil {
				return nil, err
			}
			if len(out)+n > limit {
				return nil, gateway.NewRemoteError("session/attachment-invalid", "Image exceeds the configured byte limit.", map[string]any{"reason": "IMAGE_TOO_LARGE"})
			}
			out = append(out, buffer[:n]...)
		}
		if err == io.EOF {
			if out == nil {
				out = []byte{}
			}
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func fileNotStaged() error {
	return gateway.NewRemoteError("session/attachment-invalid", "File was not uploaded for this session.", map[string]any{"reason": "FILE_NOT_STAGED"})
}

type uploadArgs struct {
	Agent   coreagent.Agent          `remote:"agent,lookup"`
	Request EncodedFileUploadRequest `remote:"request"`
}

// Plugin provides `fileUploads`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return "file-upload" }

// Inject is DSH `['agents', 'attachments', 'commands', 'connection']`.
func (Plugin) Inject() []string {
	return []string{coreagent.ServiceName, attachment.ServiceName, commands.ServiceName, connection.ServiceName}
}

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	service := &FileUploads{ctx: ctx, staged: map[*session.Session]map[FileUploadReceiptID]*stagedFileUpload{}}
	runtime, err := ctx.Require(commands.Key)
	if err != nil {
		return err
	}
	// Commands accept staged files only; an image receipt is unknown to them.
	resolve := func(agent coreagent.Agent, receiptID string) (attachment.FileAttachmentRef, bool) {
		staged, ok := service.Resolve(agent, FileUploadReceiptID(receiptID))
		if !ok || staged.Type != StagedFile || staged.File == nil {
			return attachment.FileAttachmentRef{}, false
		}
		return *staged.File, true
	}
	disposeResolver, err := runtime.RegisterFileReceiptResolver(resolve)
	if err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("file-upload: command file receipt resolver", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(disposeResolver)}
	}); err != nil {
		disposeResolver()
		return err
	}
	conn, err := ctx.Require(connection.Key)
	if err != nil {
		return err
	}
	if _, err := conn.RegisterFetch(ctx, connection.ConnectionFetchRoute{
		Path:        FileUploadPath,
		Methods:     []string{"POST"},
		RequestBody: connection.BodyStreaming,
		Fetch: func(request *http.Request) (*connection.Response, error) {
			return HandleFileUploadHTTP(service, request), nil
		},
	}); err != nil {
		return err
	}
	if _, err := session.OnEvent(ctx, service.observeSessionEvent); err != nil {
		return err
	}
	if _, err := session.OnDisposed(ctx, func(disposed *session.Session) {
		service.mu.Lock()
		delete(service.staged, disposed)
		service.mu.Unlock()
	}); err != nil {
		return err
	}
	if _, err := gateway.Register(ctx, uploadMethods...); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}

// uploadOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func uploadOf(inv *gateway.Invocation) *FileUploads {
	return gateway.MustReceiver[*FileUploads](inv)
}

// uploadMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var uploadMethods = []gateway.Method{
	gateway.Unary(ServiceName, "upload", func(inv *gateway.Invocation, args uploadArgs) (FileUploadValue, error) {
		return uploadOf(inv).Upload(inv.Signal, args.Agent, args.Request)
	}, gateway.WithService(ServiceName), gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, uploadMethods...) }
