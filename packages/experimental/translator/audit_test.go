// Port of DSH packages/experimental/translator/tests/audit.spec.ts: common
// paid requests and results survive Host restart without altering main
// conversation input.

package translator

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// historicalMain appends DSH `historicalEvents()`.
func historicalMain(t *testing.T) func(*session.Session) {
	return func(s *session.Session) { appendMain(t, s) }
}

func TestKeepsPendingResultAheadOfImmediateRetryWithoutBillingAgain(t *testing.T) {
	for _, interruption := range []string{"caller cancellation", "provider deadline"} {
		t.Run(interruption, func(t *testing.T) {
			timeoutMs := 60000.0
			if interruption == "provider deadline" {
				// DSH advances fake timers to the deadline; a short real deadline is equivalent.
				timeoutMs = 300
			}
			b := paidFixture(t, paidOptions{translator: map[string]any{"deepseekTimeoutMs": timeoutMs}})
			entered, release := newGate(), newGate()
			t.Cleanup(release.open)
			// Hold the durable write of the result record (DSH spies persistBatch).
			spyFlush(t, func(store *session.SessionStore, live *session.Session) (bool, error) {
				events := live.SnapshotEvents(0, -1)
				if len(resultRecords(events)) > 0 {
					entered.open()
					release.wait()
				}
				return store.Flush(context.Background(), live)
			})
			reason := errors.New("Canceled while saving the translation")
			caller, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			first := async(func() error { _, err := b.translate("deepseek-official", "", caller); return err })
			entered.wait()
			if len(b.requests()) != 1 {
				t.Fatal(len(b.requests()))
			}
			if interruption == "caller cancellation" {
				cancel(reason)
				expectSame(t, <-first, reason)
			} else {
				expectCode(t, <-first, CodeTimeout, "")
			}
			// DSH also asserts the result is not yet stored: it holds the
			// JSONL batch write itself. The Go JSONL writer drains live
			// events in the background and only the flush checkpoint can be
			// held, so the record may already be on disk here; admission
			// still waits for the held checkpoint below.
			spy := spyPersistence(t)
			type outcome struct {
				text string
				err  error
			}
			retry := make(chan outcome, 1)
			go func() {
				text, err := b.translate("deepseek-official", "", nil)
				retry <- outcome{text, err}
			}()
			time.Sleep(20 * time.Millisecond)
			readsBeforeCommit := spy.statCalls()
			release.open()
			result := <-retry
			if result.err != nil || result.text != "翻译结果" {
				t.Fatal(result)
			}
			if readsBeforeCommit != 0 || len(b.requests()) != 1 {
				t.Fatal(readsBeforeCommit, len(b.requests()))
			}
			committed := b.readEvents(b.session.ID())
			requests, results := requestRecords(committed), resultRecords(committed)
			if len(requests) != 1 || len(results) != 1 || number(field(results[0], "requestSeq")) != float64(requests[0].Seq) || text(field(results[0], "text")) != "翻译结果" {
				t.Fatal("committed records")
			}
		})
	}
}

func TestReusesPaidResultAfterRestartWithUnavailableRouteAndZeroNewHTTP(t *testing.T) {
	for _, provider := range []string{"deepseek-account", "deepseek-official"} {
		for _, unavailable := range []string{"credentials", "native-owner"} {
			t.Run(provider+"/"+unavailable, func(t *testing.T) {
				b := paidFixture(t, paidOptions{})
				id := b.session.ID()
				oldContext := b.ctx
				request := TranslationRequest{Provider: provider, Text: "Original paragraph", TargetLanguage: "zh", SessionID: id}
				if got := mustTranslate(t, b.service(), mustResolve(t, b.service(), request)); got != "翻译结果" {
					t.Fatal(got)
				}
				committed := b.readEvents(id)
				requests, results := requestRecords(committed), resultRecords(committed)
				if len(requests) != 1 || len(results) != 1 || !results[0].Ignorable || number(field(results[0], "requestSeq")) != float64(requests[0].Seq) {
					t.Fatal("committed records")
				}
				b.setConfigured(false)
				b.setSignedIn(false)
				owners := unavailable != "native-owner"
				b.restart(&owners, nil)
				if b.ctx == oldContext {
					t.Fatal("Host was not replaced")
				}
				if len(b.sessions.List()) != 0 {
					t.Fatal("live Sessions after restart")
				}
				expectProviders(t, b, "bing", "google")
				if got := mustTranslate(t, b.service(), mustResolve(t, b.service(), request)); got != "翻译结果" {
					t.Fatal(got)
				}
				if !eventsEqual(b.readEvents(id), committed) || len(b.requests()) != 1 {
					t.Fatal("cached read wrote or dispatched")
				}
				uncached := request
				uncached.Text = "Uncached fragment"
				_, err := b.service().Translate(mustResolve(t, b.service(), uncached), nil)
				expectCode(t, err, CodeSessionInactive, "")
				if !eventsEqual(b.readEvents(id), committed) || len(b.requests()) != 1 {
					t.Fatal("inactive Session wrote or dispatched")
				}
			})
		}
	}
}

func TestRequiresLiveWriterForUncachedPaidTranslation(t *testing.T) {
	for _, provider := range []string{"deepseek-account", "deepseek-official"} {
		t.Run(provider, func(t *testing.T) {
			id := session.SessionID("historical-paid-translation")
			b := paidFixture(t, paidOptions{withoutSession: true})
			original := b.createHistorical(id, historicalMain(t))
			b.restart(nil, nil)
			if _, ok := b.sessions.Get(id); ok {
				t.Fatal("historical Session is live")
			}
			spec := mustResolve(t, b.service(), TranslationRequest{Provider: provider, Text: "Original paragraph", TargetLanguage: "zh", SessionID: id})
			spy := spyLlm(t)
			_, err := b.service().Translate(spec, nil)
			expectCode(t, err, CodeSessionInactive, "")
			if prepare, _, _ := spy.counts(); prepare != 0 || len(b.requests()) != 0 {
				t.Fatal("prepared or dispatched")
			}
			if current, _ := os.ReadFile(original.file); !sameBytes(current, original.bytes) {
				t.Fatal("artifact changed")
			}
			live := b.activate(id)
			resumed := b.readEvents(id)
			persistence := spyPersistence(t)
			if got := mustTranslate(t, b.service(), spec); got != "翻译结果" {
				t.Fatal(got)
			}
			for _, access := range persistence.accesses {
				if access != sessionpersistence.AccessRead {
					t.Fatal(access)
				}
			}
			wire := b.requests()[0]
			if !eventsEqual(wire.audit[:len(resumed)], resumed) || len(wire.audit) != len(resumed)+1 {
				t.Fatal("audit prefix")
			}
			logged := requestRecords(wire.audit)[0]
			if !logged.Ignorable || text(field(logged, "provider")) != provider {
				t.Fatalf("%+v", logged)
			}
			jsonEqual(t, wire.body["messages"], `[{"role":"user","content":[{"type":"text","text":"Original paragraph"}]}]`)
			jsonEqual(t, wire.body["thinking"], `{"type":"disabled"}`)
			if wire.sessionHeader || containsText(wire.body, "Main conversation") {
				t.Fatal("main conversation leaked into the paid request")
			}
			committed := b.readEvents(id)
			if !eventsEqual(committed[:len(resumed)], resumed) || len(resultRecords(committed)) != 1 {
				t.Fatal("committed records")
			}
			if current, _ := os.ReadFile(original.file); !sameBytes(current[:len(original.bytes)], original.bytes) {
				t.Fatal("artifact prefix changed")
			}
			if got, _ := b.sessions.Get(id); got != live {
				t.Fatal("live Session replaced")
			}
		})
	}
}

func containsText(value any, needle string) bool { return strings.Contains(mustJSON(value), needle) }

func TestRefusesMissingHistoricalSessionBeforePaidDispatch(t *testing.T) {
	b := paidFixture(t, paidOptions{withoutSession: true})
	_, err := b.service().Translate(mustResolve(t, b.service(), TranslationRequest{Provider: "deepseek-official", Text: "source", TargetLanguage: "zh", SessionID: "missing-historical"}), nil)
	expectCode(t, err, CodeSessionRequired, "")
	if len(b.requests()) != 0 || len(b.sessions.List()) != 0 {
		t.Fatal("dispatched or activated")
	}
}

func TestDoesNotClaimHistoricalWriterOnCacheMiss(t *testing.T) {
	b := paidFixture(t, paidOptions{withoutSession: true})
	original := b.createHistorical("owned-history", historicalMain(t))
	writer, err := b.persistence().Open(context.Background(), original.id, sessionpersistence.AccessWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	_, err = b.service().Translate(mustResolve(t, b.service(), TranslationRequest{Provider: "deepseek-official", Text: "source", TargetLanguage: "zh", SessionID: original.id}), nil)
	expectCode(t, err, CodeSessionInactive, "")
	read, err := writer.Read(context.Background(), 0, sessionpersistence.ReadAll)
	if err != nil || !eventsEqual(read.Events, b.readEvents(original.id)) || len(read.Events) != len(original.events) {
		t.Fatal("writer events changed", err)
	}
	if current, _ := os.ReadFile(original.file); !sameBytes(current, original.bytes) {
		t.Fatal("artifact changed")
	}
	if len(b.requests()) != 0 || len(b.sessions.List()) != 0 {
		t.Fatal("dispatched or activated")
	}
}

func TestWithholdsPaidTextWhenDurableResultCannotBeWritten(t *testing.T) {
	b := paidFixture(t, paidOptions{})
	var failing atomic.Bool
	failing.Store(true)
	spyFlush(t, func(store *session.SessionStore, live *session.Session) (bool, error) {
		if failing.Load() && len(b.requests()) > 0 {
			return false, errors.New("Fixture result storage unavailable")
		}
		return store.Flush(context.Background(), live)
	})
	_, err := b.translate("deepseek-official", "", nil)
	expectCode(t, err, CodeStorageError, "")
	if len(b.requests()) != 1 || len(requestRecords(b.requests()[0].audit)) != 1 {
		t.Fatal("unexpected requests")
	}
	failing.Store(false)
	if _, err := b.sessions.Flush(context.Background(), b.session); err != nil {
		t.Fatal(err)
	}
}

func TestDoesNotReuseSavedPaidResultWhenOutputCapChanges(t *testing.T) {
	b := paidFixture(t, paidOptions{})
	id := b.session.ID()
	request := TranslationRequest{Provider: "deepseek-official", Text: "Original paragraph", TargetLanguage: "zh", SessionID: id}
	if got := mustTranslate(t, b.service(), mustResolve(t, b.service(), request)); got != "翻译结果" {
		t.Fatal(got)
	}
	b.restart(nil, map[string]any{"deepseekMaxOutputTokens": 16.0})
	_, err := b.service().Translate(mustResolve(t, b.service(), request), nil)
	expectCode(t, err, CodeSessionInactive, "")
	if len(b.requests()) != 1 {
		t.Fatal(len(b.requests()))
	}
	b.activate(id)
	if got := mustTranslate(t, b.service(), mustResolve(t, b.service(), request)); got != "翻译结果" {
		t.Fatal(got)
	}
	requests := b.requests()
	if len(requests) != 2 || requests[1].body["max_tokens"] != 16.0 {
		t.Fatal("output cap not applied")
	}
	committed := b.readEvents(id)
	if len(requestRecords(committed)) != 2 || len(resultRecords(committed)) != 2 ||
		number(field(resultRecords(committed)[1], "requestSeq")) != float64(requestRecords(committed)[1].Seq) {
		t.Fatal("committed records")
	}
}
