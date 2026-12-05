// Ports of DSH packages/experimental/translator/tests/storage-lifecycle.spec.ts,
// storage-helper.spec.ts and storage-settlement.spec.ts. `vi.spyOn` on
// `sessions.flush` and `sessionPersistence.open/stat` maps to the package's
// flushHook and wrapPersistence test seams.

package translator

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// settles reports whether ch delivers within a short grace period.
func settles[T any](ch <-chan T, wait time.Duration) (T, bool) {
	select {
	case value := <-ch:
		return value, true
	case <-time.After(wait):
		var zero T
		return zero, false
	}
}

func disposeAsync(fiber *cordis.Fiber) <-chan error {
	done := make(chan error, 1)
	go func() { done <- fiber.Dispose() }()
	return done
}

// --- storage-lifecycle.spec.ts ---

func TestRejectsCanceledQueuedRequestPromptlyWithoutDispatch(t *testing.T) {
	entered, release := newGate(), newGate()
	b := storageFixture(t, storageOptions{reply: func(call storageWireCall, w http.ResponseWriter, _ *http.Request) {
		entered.open()
		release.wait()
		storageReply(call, w, "Stored translation")
	}})
	t.Cleanup(release.open)
	original := b.createSession("", true)
	spec := mustResolve(t, b.translator(), TranslationRequest{Text: "first", TargetLanguage: "zh", SessionID: original.id})
	first := make(chan error, 1)
	go func() {
		text, err := b.translator().Translate(spec, nil)
		if err == nil && text != "Stored translation" {
			err = errors.New(text)
		}
		first <- err
	}()
	entered.wait()
	reason := errors.New("canceled")
	cancellation, cancel := context.WithCancelCause(context.Background())
	queued := make(chan error, 1)
	go func() {
		_, err := b.translator().Translate(spec, cancellation)
		queued <- err
	}()
	cancel(reason)
	err, ok := settles(queued, 5*time.Second)
	if !ok {
		t.Fatal("queued request did not reject promptly")
	}
	expectSame(t, err, reason)
	if len(b.requests()) != 1 {
		t.Fatal(len(b.requests()))
	}
	release.open()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := b.entry("translator").Fiber().Dispose(); err != nil {
		t.Fatal(err)
	}
	if len(b.requests()) != 1 {
		t.Fatal(len(b.requests()))
	}
}

func TestJoinsAcceptedStorageCheckpointAfterPublicCancellationOnUnload(t *testing.T) {
	b := storageFixture(t, storageOptions{})
	original := b.createSession("", true)
	entered, release := newGate(), newGate()
	t.Cleanup(release.open)
	spyFlush(t, func(store *session.SessionStore, live *session.Session) (bool, error) {
		entered.open()
		release.wait()
		return store.Flush(context.Background(), live)
	})
	spec := mustResolve(t, b.translator(), TranslationRequest{Text: "source", TargetLanguage: "zh", SessionID: original.id})
	translating := make(chan error, 1)
	go func() {
		_, err := b.translator().Translate(spec, nil)
		translating <- err
	}()
	entered.wait()
	disposing := disposeAsync(b.entry("translator").Fiber())
	if err := <-translating; err == nil || err.Error() != "Translator service disposed" {
		t.Fatal(err)
	}
	if _, done := settles(disposing, 50*time.Millisecond); done {
		t.Fatal("disposal did not join the accepted checkpoint")
	}
	if len(b.requests()) != 0 {
		t.Fatal("dispatched")
	}
	release.open()
	if _, done := settles(disposing, 5*time.Second); !done {
		t.Fatal("disposal did not settle")
	}
}

func TestRefusesWithdrawnPersistenceAfterMetadataLookupSettles(t *testing.T) {
	b := storageFixture(t, storageOptions{})
	original := b.createSession("", true)
	entered, release := newGate(), newGate()
	t.Cleanup(release.open)
	spy := spyPersistence(t)
	spy.stat = func(base sessionpersistence.SessionPersistence, ctx context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		value, err := base.Stat(ctx, id)
		entered.open()
		release.wait()
		return value, err
	}
	spec := mustResolve(t, b.translator(), TranslationRequest{Text: "source", TargetLanguage: "zh", SessionID: original.id})
	translating := make(chan error, 1)
	go func() {
		_, err := b.translator().Translate(spec, nil)
		translating <- err
	}()
	entered.wait()
	if err := b.entry("storage").Fiber().Dispose(); err != nil {
		t.Fatal(err)
	}
	release.open()
	expectCode(t, <-translating, CodeSessionRequired, "")
	if len(b.requests()) != 0 {
		t.Fatal("dispatched")
	}
}

func TestPinsLiveSessionUsedByAcceptedTranslation(t *testing.T) {
	entered, release := newGate(), newGate()
	b := storageFixture(t, storageOptions{reply: func(call storageWireCall, w http.ResponseWriter, _ *http.Request) {
		entered.open()
		release.wait()
		storageReply(call, w, "Stored translation")
	}})
	t.Cleanup(release.open)
	original := b.createSession("", true)
	spec := mustResolve(t, b.translator(), TranslationRequest{Text: "source", TargetLanguage: "zh", SessionID: original.id})
	translating := make(chan error, 1)
	go func() {
		_, err := b.translator().Translate(spec, nil)
		translating <- err
	}()
	entered.wait()
	if err := original.scope.Dispose(); err != nil {
		t.Fatal(err)
	}
	release.open()
	expectCode(t, <-translating, CodeSessionRequired, "")
	if len(resultRecords(b.readEvents(original.id))) != 0 || len(b.requests()) != 1 {
		t.Fatal("unexpected result after Session withdrawal")
	}
}

func TestRequiresActiveLiveWriterRatherThanInMemoryAppend(t *testing.T) {
	b := storageFixture(t, storageOptions{})
	original := b.createSession("live-without-writer", true)
	if err := original.writer.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := translateIn(t, b, TranslationRequest{Text: "source", TargetLanguage: "zh", SessionID: original.id})
	expectCode(t, err, CodeStorageError, "")
	if !eventsEqual(b.readEvents(original.id), original.events) || len(b.requests()) != 0 {
		t.Fatal("in-memory append treated as durable")
	}
}

func TestRefusesHistoricalArtifactDeletedAfterAdmission(t *testing.T) {
	b := storageFixture(t, storageOptions{})
	original := b.createSession("deleted", false)
	spy := spyPersistence(t)
	spy.stat = func(base sessionpersistence.SessionPersistence, ctx context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		value, err := base.Stat(ctx, id)
		_ = os.Remove(original.file)
		return value, err
	}
	_, err := translateIn(t, b, TranslationRequest{Text: "source", TargetLanguage: "zh", SessionID: original.id})
	expectCode(t, err, CodeSessionRequired, "")
	if len(b.requests()) != 0 {
		t.Fatal("dispatched")
	}
}

// --- storage-helper.spec.ts ---

var helperIdentity = TranslationIdentity{Provider: "bing", Text: "source", SourceLanguage: "auto", TargetLanguage: "zh", Recipe: "fixture"}

// runStage runs one storage write stage (request or result) after prepare.
func runStage(t *testing.T, b *storageBed, original storedSession, signal context.Context, stage string, prepare func()) (observed, outcome error) {
	t.Helper()
	storage, err := NewTranslationStorage(b.ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, outcome = storage.Run(original.id, helperIdentity, signal, func(log TranslationLog) (string, error) {
		seq := session.SessionSeq(0)
		if stage == "result" {
			var err error
			if seq, err = log.Request(TranslationRequestRecord{TranslationIdentity: helperIdentity}); err != nil {
				return "", err
			}
		}
		prepare()
		if stage == "request" {
			_, observed = log.Request(TranslationRequestRecord{TranslationIdentity: helperIdentity})
		} else {
			observed = log.Result(seq, "complete")
		}
		if observed != nil {
			return "", observed
		}
		return "unexpected success", nil
	})
	return observed, outcome
}

func TestClassifiesStageIOFailuresBeforeReturningToConsumer(t *testing.T) {
	for _, stage := range []string{"request", "result"} {
		t.Run(stage, func(t *testing.T) {
			b := storageFixture(t, storageOptions{})
			original := b.createSession("", true)
			spy := spyPersistence(t)
			observed, outcome := runStage(t, b, original, context.Background(), stage, func() {
				var once atomic.Bool
				spy.open = func(base sessionpersistence.SessionPersistence, ctx context.Context, id session.SessionID, access sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
					if once.CompareAndSwap(false, true) {
						return nil, errors.New("private storage path or source")
					}
					return base.Open(ctx, id, access)
				}
			})
			expectCode(t, observed, CodeStorageError, "Stored translation records are invalid or unavailable")
			if outcome != observed {
				t.Fatal(outcome)
			}
			if len(b.requests()) != 0 {
				t.Fatal("dispatched")
			}
		})
	}
}

func TestClassifiesStageWriterFailuresAfterArtifactRemoval(t *testing.T) {
	for _, stage := range []string{"request", "result"} {
		t.Run(stage, func(t *testing.T) {
			b := storageFixture(t, storageOptions{})
			original := b.createSession("", true)
			observed, outcome := runStage(t, b, original, context.Background(), stage, func() {
				if err := os.Remove(original.file); err != nil {
					t.Fatal(err)
				}
			})
			expectCode(t, observed, CodeStorageError, "")
			if outcome != observed {
				t.Fatal(outcome)
			}
			if len(b.requests()) != 0 {
				t.Fatal("dispatched")
			}
		})
	}
}

func TestPreservesExactCallerAbortReasonInsideStage(t *testing.T) {
	for _, stage := range []string{"request", "result"} {
		t.Run(stage, func(t *testing.T) {
			b := storageFixture(t, storageOptions{})
			original := b.createSession("", true)
			reason := errors.New("canceled")
			caller, cancel := context.WithCancelCause(context.Background())
			observed, outcome := runStage(t, b, original, caller, stage, func() { cancel(reason) })
			expectSame(t, observed, reason)
			expectSame(t, outcome, reason)
			if len(b.requests()) != 0 {
				t.Fatal("dispatched")
			}
		})
	}
}

// --- storage-settlement.spec.ts ---

func TestHoldsIdenticalAdmissionUntilAcceptedResultWriteSettles(t *testing.T) {
	for _, rejectWrite := range []bool{false, true} {
		t.Run(fmt.Sprint(rejectWrite), func(t *testing.T) {
			b := storageFixture(t, storageOptions{})
			original := b.createSession("", true)
			storage, err := NewTranslationStorage(b.ctx)
			if err != nil {
				t.Fatal(err)
			}
			entered, release, deadline := newGate(), newGate(), newGate()
			t.Cleanup(release.open)
			stopped := NewTranslationError(CodeTimeout, "consumer deadline")
			writeFailure := errors.New("verification unavailable")
			var flushes atomic.Int32
			spyFlush(t, func(store *session.SessionStore, live *session.Session) (bool, error) {
				flushed, err := store.Flush(context.Background(), live)
				if flushes.Add(1) == 2 {
					entered.open()
					release.wait()
					if rejectWrite {
						return false, writeFailure
					}
				}
				return flushed, err
			})
			spy := spyPersistence(t)
			writing := make(chan error, 1)
			first := make(chan error, 1)
			go func() {
				_, err := storage.Run(original.id, helperIdentity, context.Background(), func(log TranslationLog) (string, error) {
					seq, err := log.Request(TranslationRequestRecord{TranslationIdentity: helperIdentity})
					if err != nil {
						return "", err
					}
					result := make(chan error, 1)
					go func() {
						err := log.Result(seq, "Saved translation")
						writing <- err
						result <- err
					}()
					select {
					case err := <-result:
						return "Saved translation", err
					case <-deadline.ch:
						return "", stopped
					}
				})
				first <- err
			}()
			entered.wait()
			deadline.open()
			expectCode(t, <-first, CodeTimeout, "")
			dispatched := atomic.Bool{}
			retry := make(chan string, 1)
			go func() {
				text, err := storage.Run(original.id, helperIdentity, context.Background(), func(TranslationLog) (string, error) {
					dispatched.Store(true)
					return "Unexpected second provider call", nil
				})
				if err != nil {
					text = err.Error()
				}
				retry <- text
			}()
			other := helperIdentity
			other.Text = "other source"
			got, err := storage.Run(original.id, other, context.Background(), func(log TranslationLog) (string, error) {
				seq, err := log.Request(TranslationRequestRecord{TranslationIdentity: other})
				if err != nil {
					return "", err
				}
				return "Other translation", log.Result(seq, "Other translation")
			})
			if err != nil || got != "Other translation" {
				t.Fatal(got, err)
			}
			if spy.statCalls() != 2 {
				t.Fatal(spy.statCalls())
			}
			if _, settled := settles(retry, 20*time.Millisecond); settled {
				t.Fatal("retry was admitted before the accepted write settled")
			}
			release.open()
			if text := <-retry; text != "Saved translation" {
				t.Fatal(text)
			}
			if dispatched.Load() {
				t.Fatal("retry dispatched")
			}
			settledWrite := <-writing
			if rejectWrite {
				expectCode(t, settledWrite, CodeStorageError, "")
			} else if settledWrite != nil {
				t.Fatal(settledWrite)
			}
			if len(resultRecords(b.readEvents(original.id))) != 2 {
				t.Fatal(len(resultRecords(b.readEvents(original.id))))
			}
		})
	}
}

func TestKeepsStorageDisposalPendingUntilOutlivingWriteSettles(t *testing.T) {
	b := storageFixture(t, storageOptions{})
	original := b.createSession("", true)
	var storage *TranslationStorage
	owner, err := b.ctx.Plugin(applyPlugin{apply: func(ctx cordis.Context) error {
		var err error
		storage, err = NewTranslationStorage(ctx)
		return err
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b.ctx.WhenIdle()
	if storage == nil {
		t.Fatal("storage owner did not activate")
	}
	entered, release, deadline := newGate(), newGate(), newGate()
	t.Cleanup(release.open)
	var flushes atomic.Int32
	spyFlush(t, func(store *session.SessionStore, live *session.Session) (bool, error) {
		flushed, err := store.Flush(context.Background(), live)
		if flushes.Add(1) == 2 {
			entered.open()
			release.wait()
		}
		return flushed, err
	})
	first := make(chan error, 1)
	go func() {
		_, err := storage.Run(original.id, helperIdentity, context.Background(), func(log TranslationLog) (string, error) {
			seq, err := log.Request(TranslationRequestRecord{TranslationIdentity: helperIdentity})
			if err != nil {
				return "", err
			}
			result := make(chan error, 1)
			go func() { result <- log.Result(seq, "Saved translation") }()
			select {
			case err := <-result:
				return "Saved translation", err
			case <-deadline.ch:
				return "", NewTranslationError(CodeTimeout, "consumer deadline")
			}
		})
		first <- err
	}()
	entered.wait()
	deadline.open()
	expectCode(t, <-first, CodeTimeout, "")
	disposing := disposeAsync(owner)
	b.readEvents(original.id)
	if _, done := settles(disposing, 50*time.Millisecond); done {
		t.Fatal("storage disposal did not wait for the accepted write")
	}
	release.open()
	if _, done := settles(disposing, 5*time.Second); !done {
		t.Fatal("storage disposal did not settle")
	}
}
