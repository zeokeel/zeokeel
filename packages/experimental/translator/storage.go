// Port of DSH packages/experimental/translator/src/storage.ts.
//
// Durable provider-independent translations through an existing Session
// writer.

package translator

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// TranslationLog is one live Session's translation writes; failures preserve
// safe diagnostics or the caller's cancellation cause. Calls block until the
// write is durable and verified.
type TranslationLog interface {
	// Request retains one immutable request before dispatch and returns the
	// request sequence used by its eventual result.
	Request(data TranslationRequestRecord) (session.SessionSeq, error)
	// Result retains a successful result before it is returned to the caller.
	Result(requestSeq session.SessionSeq, text string) error
}

func required() *TranslationError {
	return NewTranslationError(CodeSessionRequired, "Translation requires an existing durable Session")
}

func invalid() *TranslationError {
	return NewTranslationError(CodeStorageError, "Stored translation records are invalid or unavailable")
}

// failure classifies a storage failure: cancellation first, then a missing
// Session, then the error's own TranslationError, else invalid records.
func failure(err error, signal context.Context) error {
	if cause := aborted(signal); cause != nil {
		return cause
	}
	var notFound *sessionpersistence.SessionPersistenceNotFoundError
	if errors.As(err, &notFound) {
		return required()
	}
	if translation, ok := AsTranslationError(err); ok {
		return translation
	}
	return invalid()
}

var requestFields = []string{"provider", "text", "sourceLanguage", "targetLanguage", "recipe"}

func requestData(value sf.Value) (TranslationIdentity, error) {
	object, ok := sf.AsObject(value)
	if !ok {
		return TranslationIdentity{}, invalid()
	}
	fields := make([]string, len(requestFields))
	for index, key := range requestFields {
		member, _ := object.Get(key)
		text, ok := sf.AsString(member)
		if !ok {
			return TranslationIdentity{}, invalid()
		}
		fields[index] = text
	}
	if metadata, present := object.Get("metadata"); present && !sf.IsUndefined(metadata) {
		if _, ok := sf.AsObject(metadata); !ok {
			return TranslationIdentity{}, invalid()
		}
	}
	return TranslationIdentity{Provider: fields[0], Text: fields[1], SourceLanguage: fields[2], TargetLanguage: fields[3], Recipe: fields[4]}, nil
}

func identityKey(identity TranslationIdentity) string {
	key, _ := json.Marshal([]string{identity.Provider, identity.Text, identity.SourceLanguage, identity.TargetLanguage, identity.Recipe})
	return string(key)
}

// admission is one key's tail: closed after its task and accepted writes settle.
type admission struct{ done chan struct{} }

// TranslationStorage serves saved results without a live Session; uncached
// translations use the Session's existing writer.
type TranslationStorage struct {
	ctx cordis.Context

	mu           sync.Mutex
	translations map[string]*admission
}

// NewTranslationStorage creates the storage owned by ctx; ctx's disposal
// waits for every admitted translation and its accepted writes.
func NewTranslationStorage(ctx cordis.Context) (*TranslationStorage, error) {
	s := &TranslationStorage{ctx: ctx, translations: map[string]*admission{}}
	_, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			s.mu.Lock()
			tails := make([]*admission, 0, len(s.translations))
			for _, tail := range s.translations {
				tails = append(tails, tail)
			}
			s.mu.Unlock()
			for _, tail := range tails {
				<-tail.done
			}
		})}
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// writeSet tracks one admission's accepted writes.
type writeSet struct {
	mu   sync.Mutex
	done []chan struct{}
}

func (w *writeSet) start() chan struct{} {
	ch := make(chan struct{})
	w.mu.Lock()
	w.done = append(w.done, ch)
	w.mu.Unlock()
	return ch
}

func (w *writeSet) wait() {
	w.mu.Lock()
	pending := append([]chan struct{}{}, w.done...)
	w.mu.Unlock()
	for _, ch := range pending {
		<-ch
	}
}

// Run reuses a saved result, or retains a new translation through the live
// Session writer. A cache miss without a live Session fails with
// TRANSLATION_SESSION_INACTIVE before invoking operation. Identical
// concurrent attempts (same Session and identity) share cache admission. An
// operation failure returns without waiting for accepted writes; identical
// retries and storage disposal wait for those writes to settle.
func (s *TranslationStorage) Run(id session.SessionID, identity TranslationIdentity, signal context.Context,
	operation func(log TranslationLog) (string, error)) (string, error) {
	persistence, havePersistence := persistenceOf(s.ctx)
	keyJSON, _ := json.Marshal([]string{string(id), identityKey(identity)})
	key := string(keyJSON)
	writes := &writeSet{}
	tail := &admission{done: make(chan struct{})}
	s.mu.Lock()
	previous := s.translations[key]
	s.translations[key] = tail
	s.mu.Unlock()
	if previous != nil {
		<-previous.done
	}
	text, err := s.run(id, identity, signal, operation, persistence, havePersistence, writes)
	go func() {
		writes.wait()
		s.mu.Lock()
		if s.translations[key] == tail {
			delete(s.translations, key)
		}
		s.mu.Unlock()
		close(tail.done)
	}()
	return text, err
}

func (s *TranslationStorage) run(id session.SessionID, identity TranslationIdentity, signal context.Context,
	operation func(log TranslationLog) (string, error), persistence sessionpersistence.SessionPersistence,
	havePersistence bool, writes *writeSet) (string, error) {
	if cause := aborted(signal); cause != nil {
		return "", cause
	}
	if !havePersistence {
		return "", required()
	}
	current := func() error {
		if cause := aborted(signal); cause != nil {
			return cause
		}
		now, ok := persistenceOf(s.ctx)
		if !ok || !sameService(now, persistence) {
			return required()
		}
		return nil
	}
	text, err := func() (string, error) {
		if err := current(); err != nil {
			return "", err
		}
		snapshot, err := persistence.Stat(signal, id)
		if err != nil {
			return "", err
		}
		if snapshot == nil {
			return "", required()
		}
		if err := current(); err != nil {
			return "", err
		}
		cached, found, err := s.lookup(id, identity, persistence, signal, current)
		if err != nil {
			return "", err
		}
		if err := current(); err != nil {
			return "", err
		}
		if found {
			return cached, nil
		}
		sessions, ok := sessionsOf(s.ctx)
		var live *session.Session
		if ok {
			live, _ = sessions.Get(id)
		}
		if !ok || live == nil {
			return "", NewTranslationError(CodeSessionInactive, "Uncached translation requires an active Session")
		}
		stillLive := func() error {
			if err := current(); err != nil {
				return err
			}
			now, ok := sessionsOf(s.ctx)
			if !ok {
				return required()
			}
			if got, _ := now.Get(id); got != live {
				return required()
			}
			return nil
		}
		appendRecord := func(recordType session.PluginRecordType, data any) (session.SessionSeq, error) {
			done := writes.start()
			defer close(done)
			seq, err := func() (session.SessionSeq, error) {
				if err := stillLive(); err != nil {
					return 0, err
				}
				snapshot, ok := session.ToJSONValue(data)
				if !ok {
					return 0, invalid()
				}
				seq, err := session.AppendPluginRecord(live, recordType, snapshot)
				if err != nil {
					return 0, err
				}
				if _, err := flushSession(sessions, live); err != nil {
					return 0, err
				}
				if err := stillLive(); err != nil {
					return 0, err
				}
				stored, err := s.read(id, persistence, signal, stillLive, int(seq), 1)
				if err != nil {
					return 0, err
				}
				if err := stillLive(); err != nil {
					return 0, err
				}
				if len(stored) == 0 {
					return 0, invalid()
				}
				record, ok := session.PluginRecordOf(stored[0])
				if !ok || record.Type != recordType || !sf.DeepEqual(stored[0].Data, snapshot) {
					return 0, invalid()
				}
				return seq, nil
			}()
			if err != nil {
				return 0, failure(err, signal)
			}
			return seq, nil
		}
		return operation(&translationLog{appendRecord: appendRecord})
	}()
	if err != nil {
		return "", failure(err, signal)
	}
	return text, nil
}

// translationLog is the TranslationLog over one pinned live Session.
type translationLog struct {
	appendRecord func(recordType session.PluginRecordType, data any) (session.SessionSeq, error)
}

func (l *translationLog) Request(data TranslationRequestRecord) (session.SessionSeq, error) {
	return l.appendRecord(RecordRequest, data)
}

func (l *translationLog) Result(requestSeq session.SessionSeq, text string) error {
	_, err := l.appendRecord(RecordResult, TranslationResultRecord{RequestSeq: requestSeq, Text: text})
	return err
}

func (s *TranslationStorage) read(id session.SessionID, persistence sessionpersistence.SessionPersistence,
	signal context.Context, current func() error, start, count int) ([]session.SessionEvent, error) {
	if err := current(); err != nil {
		return nil, err
	}
	handle, err := persistence.Open(signal, id, sessionpersistence.AccessRead)
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	if err := current(); err != nil {
		return nil, err
	}
	stored, err := handle.Read(signal, start, count)
	if err != nil {
		return nil, err
	}
	if err := current(); err != nil {
		return nil, err
	}
	return stored.Events, nil
}

func (s *TranslationStorage) lookup(id session.SessionID, identity TranslationIdentity, persistence sessionpersistence.SessionPersistence,
	signal context.Context, current func() error) (string, bool, error) {
	requests := map[session.SessionSeq]TranslationIdentity{}
	results := map[string]string{}
	events, err := s.read(id, persistence, signal, current, 0, sessionpersistence.ReadAll)
	if err != nil {
		return "", false, err
	}
	for _, event := range events {
		record, ok := session.PluginRecordOf(event)
		if !ok {
			continue
		}
		if record.Type == RecordRequest {
			request, err := requestData(record.Data)
			if err != nil {
				return "", false, err
			}
			requests[record.Seq] = request
		}
		if record.Type != RecordResult {
			continue
		}
		object, ok := sf.AsObject(record.Data)
		if !ok {
			return "", false, invalid()
		}
		seqValue, _ := object.Get("requestSeq")
		textValue, _ := object.Get("text")
		seq, isNumber := sf.AsNumber(seqValue)
		text, isText := sf.AsString(textValue)
		if !isNumber || !sf.IsSafeInteger(seqValue) || seq < 0 || sf.IsNegativeZero(seqValue) || math.Signbit(seq) || !isText {
			return "", false, invalid()
		}
		request, ok := requests[session.SessionSeq(seq)]
		if !ok {
			return "", false, invalid()
		}
		results[identityKey(request)] = text
	}
	text, found := results[identityKey(identity)]
	return text, found, nil
}
