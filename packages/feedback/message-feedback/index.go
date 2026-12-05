// Port of DSH packages/feedback/message-feedback/src/index.ts.
//
// Canonical Session-log feedback for finalized assistant messages. Cold
// operations never construct a Session or Agent: they read and append the
// stored log through `sessionPersistence`; a live Session is used directly
// and flushed through `sessions.Flush`.

package messagefeedback

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/session"
	commandfeedback "github.com/zeokeel/zeokeel/packages/feedback/command-feedback"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the `messageFeedback` service and Remote namespace.
const ServiceName = "messageFeedback"

// Key resolves `ctx.messageFeedback`.
var Key = cordis.NewServiceKey[*MessageFeedbackService](ServiceName)

// Config is the required deployment policy for optional notes.
type Config struct {
	// MaxNoteBytes is the maximum UTF-8 byte length accepted for one note.
	MaxNoteBytes float64 `json:"maxNoteBytes"`
}

// ConfigSchema is the DSH `MessageFeedbackService.Config` schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxNoteBytes", schemastery.Number().Step(1).Min(1).Required()),
)

// now is the Host clock (Unix ms); a test seam for DSH's fake timers.
var now = func() int64 { return time.Now().UnixMilli() }

// randomUUID is crypto.randomUUID (RFC 9562 version 4).
func randomUUID() MessageFeedbackVersion {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return MessageFeedbackVersion(fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]))
}

// uuidPattern is zod v4's `z.uuid()`.
var uuidPattern = regexp.MustCompile(`^([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}|00000000-0000-0000-0000-000000000000|ffffffff-ffff-ffff-ffff-ffffffffffff)$`)

// isJSSpace is ECMAScript WhiteSpace ∪ LineTerminator (String.prototype.trim).
func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

func blank(text string) bool {
	for _, r := range text {
		if !isJSSpace(r) {
			return false
		}
	}
	return true
}

// --- durable payload validation (DSH zod schemas) ---

func nonEmptyString(value sf.Value) bool {
	s, ok := value.(string)
	return ok && s != ""
}

func timestamp(value sf.Value) (float64, bool) {
	n, ok := value.(float64)
	return n, ok && sf.IsSafeInteger(value) && n >= 0
}

func validateItem(value sf.Value) error {
	item, ok := sf.AsObject(value)
	if !ok {
		return errors.New("item must be an object")
	}
	if !nonEmptyString(item.At("messageId")) {
		return errors.New("item.messageId must be a non-empty string")
	}
	if rating, _ := item.At("rating").(string); rating != string(RatingPositive) && rating != string(RatingNegative) {
		return errors.New("item.rating must be positive or negative")
	}
	if note := item.At("note"); !sf.IsUndefined(note) {
		if s, ok := note.(string); !ok || blank(s) {
			return errors.New("item.note must be a non-blank string")
		}
	}
	if category := item.At("category"); !sf.IsUndefined(category) {
		if s, ok := category.(string); !ok || !slices.Contains(commandfeedback.FEEDBACK_CATEGORIES, commandfeedback.FeedbackCategory(s)) {
			return errors.New("item.category is not a feedback category")
		}
	}
	if version, ok := item.At("version").(string); !ok || !uuidPattern.MatchString(version) {
		return errors.New("item.version must be a UUID")
	}
	createdAt, ok := timestamp(item.At("createdAt"))
	if !ok {
		return errors.New("item.createdAt must be a non-negative safe integer")
	}
	updatedAt, ok := timestamp(item.At("updatedAt"))
	if !ok {
		return errors.New("item.updatedAt must be a non-negative safe integer")
	}
	if updatedAt < createdAt {
		return errors.New("item.updatedAt must not precede item.createdAt")
	}
	return nil
}

func validatePut(value sf.Value) error {
	data, ok := sf.AsObject(value)
	if !ok || !nonEmptyString(data.At("sessionId")) {
		return fmt.Errorf("message-feedback: invalid %s payload: sessionId must be a non-empty string", EventMessagePut)
	}
	if err := validateItem(data.At("item")); err != nil {
		return fmt.Errorf("message-feedback: invalid %s payload: %w", EventMessagePut, err)
	}
	return nil
}

func validateDelete(value sf.Value) error {
	data, ok := sf.AsObject(value)
	if !ok || !nonEmptyString(data.At("sessionId")) || !nonEmptyString(data.At("messageId")) {
		return fmt.Errorf("message-feedback: invalid %s payload", EventMessageDelete)
	}
	return nil
}

// currentItems validates persisted payloads before deriving current,
// Session-owned feedback, in first-creation (Map insertion) order.
func currentItems(sessionID session.SessionID, events []session.SessionEvent) ([]MessageFeedbackItem, error) {
	var order []llm.MessageID
	items := map[llm.MessageID]MessageFeedbackItem{}
	for _, event := range events {
		switch event.Type {
		case EventMessagePut:
			if err := validatePut(event.Data); err != nil {
				return nil, err
			}
			var data MessageFeedbackPut
			if err := event.DecodeData(&data); err != nil {
				return nil, err
			}
			if data.SessionID == sessionID {
				if _, ok := items[data.Item.MessageID]; !ok {
					order = append(order, data.Item.MessageID)
				}
				items[data.Item.MessageID] = data.Item
			}
		case EventMessageDelete:
			if err := validateDelete(event.Data); err != nil {
				return nil, err
			}
			var data MessageFeedbackDelete
			if err := event.DecodeData(&data); err != nil {
				return nil, err
			}
			if _, ok := items[data.MessageID]; ok && data.SessionID == sessionID {
				delete(items, data.MessageID)
				order = slices.DeleteFunc(order, func(id llm.MessageID) bool { return id == data.MessageID })
			}
		}
	}
	out := make([]MessageFeedbackItem, 0, len(order))
	for _, id := range order {
		out = append(out, snapshotItem(items[id]))
	}
	return out, nil
}

// snapshotItem returns a caller-owned value, detached from the log.
func snapshotItem(item MessageFeedbackItem) MessageFeedbackItem {
	if item.Note != nil {
		note := *item.Note
		item.Note = &note
	}
	if item.Category != nil {
		category := *item.Category
		item.Category = &category
	}
	return item
}

func sameString[T ~string](a, b *T) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// mutation is one feedback event to append; nil appends nothing but still
// runs the durability checkpoint.
type mutation struct {
	Type string
	Data any
}

type appendFunc func(event *mutation) error

// sessionQueue serializes complete operations of one Session in arrival
// order: tail is closed when the most recently admitted operation settles
// (DSH chains each operation onto the Session's promise tail).
type sessionQueue struct {
	tail chan struct{}
	refs int
}

// MessageFeedbackService is the Session-log feedback service; cold
// operations never construct a Session or Agent.
type MessageFeedbackService struct {
	ctx          cordis.Context
	maxNoteBytes int

	mu                    sync.Mutex
	mutationAdmissionOpen bool
	queues                map[session.SessionID]*sessionQueue
	inflight              sync.WaitGroup
}

// NewMessageFeedbackService validates config (DSH constructor).
func NewMessageFeedbackService(ctx cordis.Context, config Config) (*MessageFeedbackService, error) {
	n := config.MaxNoteBytes
	if n != math.Trunc(n) || n < 1 || n > 1<<53-1 {
		return nil, errors.New("message-feedback: maxNoteBytes must be a positive safe integer")
	}
	return &MessageFeedbackService{ctx: ctx, maxNoteBytes: int(n), mutationAdmissionOpen: true, queues: map[session.SessionID]*sessionQueue{}}, nil
}

func (s *MessageFeedbackService) sessions() *session.SessionStore {
	store, _ := s.ctx.Get(session.Key)
	return store
}

func (s *MessageFeedbackService) persistence() sessionpersistence.SessionPersistence {
	persistence, _ := s.ctx.Get(sessionpersistence.Key)
	return persistence
}

// List reads current feedback from the canonical log.
func (s *MessageFeedbackService) List(request MessageFeedbackListRequest) (MessageFeedbackListResult, error) {
	return enqueue(s, request.SessionID, func() (MessageFeedbackListResult, error) {
		var result MessageFeedbackListResult
		found, err := s.withSession(request.SessionID, false, func(events []session.SessionEvent, _ appendFunc) error {
			items, err := currentItems(request.SessionID, events)
			if err != nil {
				return err
			}
			result = success(MessageFeedbackListValue{Items: items})
			return nil
		})
		if err != nil || !found {
			return notFound[MessageFeedbackListValue](request.SessionID, found), err
		}
		return result, nil
	})
}

// Put creates or replaces feedback after checking its current version.
// Matching no-ops retain the version and append no event.
func (s *MessageFeedbackService) Put(request MessageFeedbackPutRequest) (MessageFeedbackPutResult, error) {
	note, failure := s.resolveNote(request.Note)
	if failure != nil {
		return rejected[MessageFeedbackItem](*failure), nil
	}
	return enqueue(s, request.SessionID, func() (MessageFeedbackPutResult, error) {
		var result MessageFeedbackPutResult
		found, err := s.withSession(request.SessionID, true, func(events []session.SessionEvent, appendEvent appendFunc) error {
			items, err := currentItems(request.SessionID, events)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(events, func(event session.SessionEvent) bool {
				if event.Type != session.EventAssistantMessage || !session.IsAppendSurfaceEvent(event) {
					return false
				}
				message := session.DeriveEventMessage(event, nil)
				return message != nil && message.ID == request.MessageID
			}) {
				result = rejected[MessageFeedbackItem](MessageFeedbackFailure{Code: CodeTargetNotFound, SessionID: request.SessionID, MessageID: request.MessageID})
				return nil
			}
			var existing *MessageFeedbackItem
			for i := range items {
				if items[i].MessageID == request.MessageID {
					existing = &items[i]
				}
			}
			var existingVersion *MessageFeedbackVersion
			if existing != nil {
				existingVersion = &existing.Version
			}
			if !sameString(request.IfVersion, existingVersion) {
				result = rejected[MessageFeedbackItem](versionConflict(existing))
				return nil
			}
			if existing != nil && existing.Rating == request.Rating && sameString(existing.Note, note) && sameString(existing.Category, request.Category) {
				if err := appendEvent(nil); err != nil {
					return err
				}
				result = success(snapshotItem(*existing))
				return nil
			}
			at := now()
			item := MessageFeedbackItem{MessageID: request.MessageID, Rating: request.Rating, Note: note, Category: request.Category, Version: randomUUID(), CreatedAt: at, UpdatedAt: at}
			if existing != nil {
				item.CreatedAt, item.UpdatedAt = existing.CreatedAt, max(at, existing.UpdatedAt)
			}
			if err := appendEvent(&mutation{Type: EventMessagePut, Data: MessageFeedbackPut{SessionID: request.SessionID, Item: item}}); err != nil {
				return err
			}
			result = success(snapshotItem(item))
			return nil
		})
		if err != nil || !found {
			return notFound[MessageFeedbackItem](request.SessionID, found), err
		}
		return result, nil
	})
}

// Delete deletes one item after checking its version; absence succeeds
// without an event.
func (s *MessageFeedbackService) Delete(request MessageFeedbackDeleteRequest) (MessageFeedbackDeleteResult, error) {
	return enqueue(s, request.SessionID, func() (MessageFeedbackDeleteResult, error) {
		var result MessageFeedbackDeleteResult
		found, err := s.withSession(request.SessionID, true, func(events []session.SessionEvent, appendEvent appendFunc) error {
			items, err := currentItems(request.SessionID, events)
			if err != nil {
				return err
			}
			index := slices.IndexFunc(items, func(item MessageFeedbackItem) bool { return item.MessageID == request.MessageID })
			if index >= 0 {
				if request.IfVersion != items[index].Version {
					result = rejected[MessageFeedbackDeleteValue](versionConflict(&items[index]))
					return nil
				}
				err = appendEvent(&mutation{Type: EventMessageDelete, Data: MessageFeedbackDelete{SessionID: request.SessionID, MessageID: request.MessageID}})
			} else {
				err = appendEvent(nil)
			}
			if err != nil {
				return err
			}
			result = success(MessageFeedbackDeleteValue{Absent: true})
			return nil
		})
		if err != nil || !found {
			return notFound[MessageFeedbackDeleteValue](request.SessionID, found), err
		}
		return result, nil
	})
}

func notFound[T any](sessionID session.SessionID, found bool) MessageFeedbackResult[T] {
	if found {
		return MessageFeedbackResult[T]{}
	}
	return rejected[T](MessageFeedbackFailure{Code: CodeSessionNotFound, SessionID: sessionID})
}

func versionConflict(current *MessageFeedbackItem) MessageFeedbackFailure {
	failure := MessageFeedbackFailure{Code: CodeVersionConflict}
	if current != nil {
		item := snapshotItem(*current)
		failure.Current = &item
	}
	return failure
}

func (s *MessageFeedbackService) resolveNote(note *string) (*string, *MessageFeedbackFailure) {
	if note == nil {
		return nil, nil
	}
	if blank(*note) {
		return nil, &MessageFeedbackFailure{Code: CodeNoteBlank}
	}
	if actual := len(*note); actual > s.maxNoteBytes {
		return nil, &MessageFeedbackFailure{Code: CodeNoteTooLarge, MaxBytes: s.maxNoteBytes, ActualBytes: actual}
	}
	value := *note
	return &value, nil
}

// withSession holds cold write ownership across read/compare/append and
// uses live owners directly. found is false for a definite persistence miss.
func (s *MessageFeedbackService) withSession(sessionID session.SessionID, write bool, operation func(events []session.SessionEvent, appendEvent appendFunc) error) (found bool, err error) {
	c := context.Background()
	sessions, persistence := s.sessions(), s.persistence()
	if _, live := sessions.Get(sessionID); !live {
		snapshot, err := persistence.Stat(c, sessionID)
		if err != nil {
			return false, err
		}
		if _, live := sessions.Get(sessionID); snapshot == nil && !live {
			return false, nil
		}
	}
	if live, ok := sessions.Get(sessionID); ok {
		return true, operation(live.Events(), func(event *mutation) error {
			if event != nil {
				if _, err := live.Append(event.Type, event.Data, nil); err != nil {
					return err
				}
			}
			events := live.Events()
			var last *session.SessionEvent
			if len(events) > 0 {
				tail := events[len(events)-1]
				last = &tail
			}
			participated, err := sessions.Flush(c, live)
			if err != nil {
				return err
			}
			if !participated {
				return fmt.Errorf("message-feedback: no durability listener participated for live session '%s'", sessionID)
			}
			// Listener participation alone does not prove this Session has a
			// persistence writer.
			handle, err := persistence.Open(c, sessionID, sessionpersistence.AccessRead)
			if err != nil {
				return err
			}
			defer handle.Close()
			offset := 0
			if last != nil {
				offset = int(last.Seq)
			}
			stored, err := handle.Read(c, offset, 1)
			if err != nil {
				return err
			}
			stat, header := handle.Header(), live.Header()
			if stat.ID != header.ID || stat.CreatedAt != header.CreatedAt || stat.Cwd != header.Cwd ||
				(last != nil && (len(stored.Events) == 0 || !sameEvent(stored.Events[0], *last))) {
				return fmt.Errorf("message-feedback: feedback prefix is not durable for live session '%s'", sessionID)
			}
			return nil
		})
	}
	access := sessionpersistence.AccessRead
	if write {
		access = sessionpersistence.AccessWrite
	}
	handle, err := persistence.Open(c, sessionID, access)
	if err != nil {
		return true, err
	}
	defer handle.Close()
	read, err := handle.Read(c, 0, sessionpersistence.ReadAll)
	if err != nil {
		return true, err
	}
	events := read.Events
	return true, operation(events, func(event *mutation) error {
		var entry *session.SessionEvent
		if event != nil {
			raw, err := json.Marshal(event.Data)
			if err != nil {
				return err
			}
			data, err := sf.ParseJSON(raw)
			if err != nil {
				return err
			}
			entry = &session.SessionEvent{Type: event.Type, Seq: session.SessionSeq(len(events)), Time: now(), Data: data}
			if err := handle.Append(c, []session.SessionEvent{*entry}); err != nil {
				return err
			}
		}
		if err := handle.Flush(c); err != nil {
			return err
		}
		if entry != nil {
			s.ctx.ParallelAsync(EventCommitted, sessionpersistence.SessionInspection{
				SessionStorageMetadata: sessionpersistence.SessionStorageMetadata{Meta: handle.Header(), InheritedEventCount: handle.InheritedEventCount()},
				Events:                 append(slices.Clone(events), *entry),
			})
		}
		return nil
	})
}

// sameEvent is DSH isDeepStrictEqual over two stored events.
func sameEvent(a, b session.SessionEvent) bool {
	left, err1 := a.MarshalJSON()
	right, err2 := b.MarshalJSON()
	return err1 == nil && err2 == nil && bytes.Equal(left, right)
}

// enqueue serializes complete operations per Session and drains them before
// disposal.
func enqueue[T any](s *MessageFeedbackService, sessionID session.SessionID, operation func() (T, error)) (T, error) {
	s.mu.Lock()
	if !s.mutationAdmissionOpen {
		s.mu.Unlock()
		var zero T
		return zero, errors.New("message-feedback: service is disposing")
	}
	queue := s.queues[sessionID]
	if queue == nil {
		queue = &sessionQueue{}
		s.queues[sessionID] = queue
	}
	queue.refs++
	previous := queue.tail
	settled := make(chan struct{})
	queue.tail = settled
	s.inflight.Add(1)
	s.mu.Unlock()
	defer func() {
		close(settled)
		s.mu.Lock()
		queue.refs--
		if queue.refs == 0 {
			delete(s.queues, sessionID)
		}
		s.mu.Unlock()
		s.inflight.Done()
	}()
	if previous != nil {
		<-previous
	}
	return operation()
}

// close stops admission and waits for admitted operations.
func (s *MessageFeedbackService) close() {
	s.mu.Lock()
	s.mutationAdmissionOpen = false
	s.mu.Unlock()
	s.inflight.Wait()
}

type listArgs struct {
	Request MessageFeedbackListRequest `remote:"request"`
}

type putArgs struct {
	Request MessageFeedbackPutRequest `remote:"request"`
}

type deleteArgs struct {
	Request MessageFeedbackDeleteRequest `remote:"request"`
}

// Plugin is the `@deepseek-ai/dsh-message-feedback` Loader row: it provides
// `ctx.messageFeedback` and the `messageFeedback/*` Remote methods.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "MessageFeedbackService" }

// Inject is DSH `static inject = ['sessionPersistence', 'sessions']`.
func (*Plugin) Inject() []string {
	return []string{sessionpersistence.ServiceName, session.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin (constructor plus `[Service.init]`).
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	service, err := NewMessageFeedbackService(ctx, config)
	if err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("message-feedback.drain", func() cordis.Effect {
		return cordis.Effect{service.close}
	}); err != nil {
		return err
	}
	if _, err := gateway.Register(ctx, messageFeedbackMethods...); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}

// messageFeedbackOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func messageFeedbackOf(inv *gateway.Invocation) *MessageFeedbackService {
	return gateway.MustReceiver[*MessageFeedbackService](inv)
}

// messageFeedbackMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
// messageFeedbackService is the option every method here carries: the Cordis key
// checked (and resolved) at call time.
var messageFeedbackService = gateway.WithService(ServiceName)

var messageFeedbackMethods = []gateway.Method{
	gateway.Unary(ServiceName, "list", func(inv *gateway.Invocation, args listArgs) (MessageFeedbackListResult, error) {
		return messageFeedbackOf(inv).List(args.Request)
	}, messageFeedbackService),
	gateway.Unary(ServiceName, "put", func(inv *gateway.Invocation, args putArgs) (MessageFeedbackPutResult, error) {
		return messageFeedbackOf(inv).Put(args.Request)
	}, messageFeedbackService),
	gateway.Unary(ServiceName, "delete", func(inv *gateway.Invocation, args deleteArgs) (MessageFeedbackDeleteResult, error) {
		return messageFeedbackOf(inv).Delete(args.Request)
	}, messageFeedbackService),
}

func init() { gateway.Declare(PackageName, messageFeedbackMethods...) }
