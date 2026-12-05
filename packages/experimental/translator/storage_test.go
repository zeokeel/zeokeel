// Port of DSH packages/experimental/translator/tests/storage.spec.ts:
// successful Session translations survive remounts and restarts without
// another provider query, and the storage guards.

package translator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

var storageIdentity = TranslationIdentity{Provider: "bing", Text: "Original paragraph", SourceLanguage: "auto", TargetLanguage: "zh", Recipe: "fixture-recipe"}

// field reads one member of an event's object data.
func field(event session.SessionEvent, key string) sf.Value {
	object, _ := sf.AsObject(event.Data)
	if object == nil {
		return nil
	}
	value, _ := object.Get(key)
	return value
}

func text(value sf.Value) string {
	out, _ := sf.AsString(value)
	return out
}

func number(value sf.Value) float64 {
	out, _ := sf.AsNumber(value)
	return out
}

func eventsEqual(left, right []session.SessionEvent) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		a, _ := json.Marshal(left[index])
		b, _ := json.Marshal(right[index])
		if string(a) != string(b) {
			return false
		}
	}
	return true
}

func translateIn(t *testing.T, b *storageBed, request TranslationRequest) (string, error) {
	t.Helper()
	translator := b.translator()
	spec, err := translator.Resolve(request)
	if err != nil {
		t.Fatal(err)
	}
	return translator.Translate(spec, nil)
}

func TestReusesResultAfterCompleteHostRestartWithZeroNewHTTP(t *testing.T) {
	for _, provider := range []string{"bing", "google"} {
		t.Run(provider, func(t *testing.T) {
			b := storageFixture(t, storageOptions{})
			original := b.createSession("", true)
			request := TranslationRequest{Text: "Original paragraph", TargetLanguage: "zh", Provider: provider, SessionID: original.id}
			if got, err := translateIn(t, b, request); err != nil || got != "Stored translation" {
				t.Fatal(got, err)
			}
			first := b.readEvents(original.id)
			if !eventsEqual(first[:len(original.events)], original.events) {
				t.Fatal("main events changed")
			}
			requests, results := requestRecords(first), resultRecords(first)
			if len(requests) != 1 || len(results) != 1 {
				t.Fatalf("%d %d", len(requests), len(results))
			}
			if !requests[0].Ignorable || text(field(requests[0], "provider")) != provider || text(field(requests[0], "text")) != "Original paragraph" ||
				text(field(requests[0], "sourceLanguage")) != "auto" || text(field(requests[0], "targetLanguage")) != "zh" {
				t.Fatalf("%+v", requests[0])
			}
			if _, ok := sf.AsString(field(requests[0], "recipe")); !ok {
				t.Fatal("recipe is not a string")
			}
			if !results[0].Ignorable || number(field(results[0], "requestSeq")) != float64(requests[0].Seq) || text(field(results[0], "text")) != "Stored translation" {
				t.Fatalf("%+v", results[0])
			}
			current, _ := os.ReadFile(original.file)
			if !sameBytes(current[:len(original.bytes)], original.bytes) {
				t.Fatal("artifact prefix changed")
			}
			b.restart()
			if len(b.sessions().List()) != 0 {
				t.Fatal("restart restored a live Session")
			}
			if got, err := translateIn(t, b, request); err != nil || got != "Stored translation" {
				t.Fatal(got, err)
			}
			if len(b.requests()) != 1 {
				t.Fatal(len(b.requests()))
			}
			if !eventsEqual(b.readEvents(original.id), first) {
				t.Fatal("cached read wrote records")
			}
			if len(b.sessions().List()) != 0 {
				t.Fatal("cached read activated a Session")
			}
		})
	}
}

func TestPersistsRequestBeforeDispatchAndResultBeforeReturn(t *testing.T) {
	var atDispatch []session.SessionEvent
	var b *storageBed
	b = storageFixture(t, storageOptions{reply: func(call storageWireCall, w http.ResponseWriter, _ *http.Request) {
		atDispatch = b.readEvents("stored-translation")
		storageReply(call, w, "Stored translation")
	}})
	original := b.createSession("", true)
	derived, err := original.session.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	messages, _ := json.Marshal(derived)
	if got, err := translateIn(t, b, TranslationRequest{Text: "Original paragraph", TargetLanguage: "zh", SessionID: original.id}); err != nil || got != "Stored translation" {
		t.Fatal(got, err)
	}
	if len(requestRecords(atDispatch)) != 1 || len(resultRecords(atDispatch)) != 0 {
		t.Fatal("request was not durable before dispatch")
	}
	committed := b.readEvents(original.id)
	if len(resultRecords(committed)) != 1 {
		t.Fatal("result was not durable")
	}
	derivedAfter, err := original.session.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(derivedAfter)
	if string(after) != string(messages) {
		t.Fatal("translation records changed derived messages")
	}
	if !eventsEqual(committed[:len(original.events)], original.events) {
		t.Fatal("main events changed")
	}
}

func TestSerializesSimultaneousIdenticalRequests(t *testing.T) {
	entered, release := newGate(), newGate()
	b := storageFixture(t, storageOptions{reply: func(call storageWireCall, w http.ResponseWriter, _ *http.Request) {
		entered.open()
		release.wait()
		storageReply(call, w, "Stored translation")
	}})
	t.Cleanup(release.open)
	original := b.createSession("", true)
	spec := mustResolve(t, b.translator(), TranslationRequest{Text: "Original paragraph", TargetLanguage: "zh", SessionID: original.id})
	outcomes := make(chan string, 2)
	for range 2 {
		go func() {
			text, err := b.translator().Translate(spec, nil)
			if err != nil {
				text = err.Error()
			}
			outcomes <- text
		}()
	}
	entered.wait()
	if len(b.requests()) != 1 {
		t.Fatal(len(b.requests()))
	}
	release.open()
	for range 2 {
		if got := <-outcomes; got != "Stored translation" {
			t.Fatal(got)
		}
	}
	if len(b.requests()) != 1 || len(resultRecords(b.readEvents(original.id))) != 1 {
		t.Fatal("identical requests were not serialized")
	}
}

func TestLetsAnotherSessionTranslateWhileFirstIsHeld(t *testing.T) {
	entered, release := newGate(), newGate()
	b := storageFixture(t, storageOptions{reply: func(call storageWireCall, w http.ResponseWriter, _ *http.Request) {
		if call.text == "Held source" {
			entered.open()
			release.wait()
		}
		storageReply(call, w, "Stored translation")
	}})
	t.Cleanup(release.open)
	first, second := b.createSession("first-session", true), b.createSession("second-session", true)
	pending := make(chan error, 1)
	go func() {
		_, err := translateIn(t, b, TranslationRequest{Text: "Held source", TargetLanguage: "zh", SessionID: first.id})
		pending <- err
	}()
	entered.wait()
	if got, err := translateIn(t, b, TranslationRequest{Text: "Other source", TargetLanguage: "zh", SessionID: second.id}); err != nil || got != "Stored translation" {
		t.Fatal(got, err)
	}
	var texts []string
	for _, call := range b.requests() {
		texts = append(texts, call.text)
	}
	if !reflect.DeepEqual(texts, []string{"Held source", "Other source"}) {
		t.Fatal(texts)
	}
	release.open()
	if err := <-pending; err != nil {
		t.Fatal(err)
	}
}

func TestOverlapsDifferentFragmentsThroughSameWriter(t *testing.T) {
	release := newGate()
	b := storageFixture(t, storageOptions{reply: func(call storageWireCall, w http.ResponseWriter, _ *http.Request) {
		release.wait()
		storageReply(call, w, "Translation of "+call.text)
	}})
	t.Cleanup(release.open)
	original := b.createSession("", true)
	type outcome struct {
		index int
		text  string
		err   error
	}
	outcomes := make(chan outcome, 2)
	for index, fragment := range []string{"First fragment", "Second fragment"} {
		spec := mustResolve(t, b.translator(), TranslationRequest{Text: fragment, TargetLanguage: "zh", SessionID: original.id})
		go func() {
			text, err := b.translator().Translate(spec, nil)
			outcomes <- outcome{index, text, err}
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(b.requests()) != 2 {
		if time.Now().After(deadline) {
			t.Fatal("fragments did not overlap")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(resultRecords(b.readEvents(original.id))) != 0 || len(requestRecords(b.readEvents(original.id))) != 2 {
		t.Fatal("unexpected records while held")
	}
	release.open()
	got := make([]string, 2)
	for range 2 {
		result := <-outcomes
		if result.err != nil {
			t.Fatal(result.err)
		}
		got[result.index] = result.text
	}
	if !reflect.DeepEqual(got, []string{"Translation of First fragment", "Translation of Second fragment"}) {
		t.Fatal(got)
	}
	committed := b.readEvents(original.id)
	for index, event := range committed {
		if int(event.Seq) != index {
			t.Fatal("sequence gap")
		}
	}
	if len(resultRecords(committed)) != 2 {
		t.Fatal(len(resultRecords(committed)))
	}
}

func TestRetainsUnmatchedFailedRequestAndPermitsRetry(t *testing.T) {
	fail := true
	b := storageFixture(t, storageOptions{reply: func(call storageWireCall, w http.ResponseWriter, _ *http.Request) {
		if fail {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		storageReply(call, w, "Stored translation")
	}})
	original := b.createSession("", true)
	spec := mustResolve(t, b.translator(), TranslationRequest{Text: "Original paragraph", TargetLanguage: "zh", SessionID: original.id})
	_, err := b.translator().Translate(spec, nil)
	expectCode(t, err, CodeHTTPError, "")
	if len(requestRecords(b.readEvents(original.id))) != 1 || len(resultRecords(b.readEvents(original.id))) != 0 {
		t.Fatal("failed request records")
	}
	fail = false
	if got, err := b.translator().Translate(spec, nil); err != nil || got != "Stored translation" {
		t.Fatal(got, err)
	}
	committed := b.readEvents(original.id)
	requests, results := requestRecords(committed), resultRecords(committed)
	if len(requests) != 2 || number(field(results[0], "requestSeq")) != float64(requests[1].Seq) || text(field(results[0], "text")) != "Stored translation" {
		t.Fatal("retry result does not reference the retry request")
	}
}

func TestCancelsBeforeProviderCompletionAndLeavesNoResult(t *testing.T) {
	entered, closed := newGate(), newGate()
	b := storageFixture(t, storageOptions{reply: func(_ storageWireCall, w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		entered.open()
		<-r.Context().Done()
		closed.open()
	}})
	original := b.createSession("", true)
	reason := errors.New("Stop translation")
	caller, cancel := context.WithCancelCause(context.Background())
	spec := mustResolve(t, b.translator(), TranslationRequest{Text: "Original paragraph", TargetLanguage: "zh", SessionID: original.id})
	done := make(chan error, 1)
	go func() {
		_, err := b.translator().Translate(spec, caller)
		done <- err
	}()
	entered.wait()
	cancel(reason)
	expectSame(t, <-done, reason)
	closed.wait()
	if len(requestRecords(b.readEvents(original.id))) != 1 || len(resultRecords(b.readEvents(original.id))) != 0 {
		t.Fatal("canceled translation records")
	}
}

func updateTranslatorConfig(t *testing.T, b *storageBed, patch map[string]any) {
	t.Helper()
	config := map[string]any{}
	for key, value := range b.config {
		config[key] = value
	}
	for key, value := range patch {
		config[key] = value
	}
	entry := b.entry("translator")
	if err := b.loader.EntryTree.Update(entry.ID(), loader.EntryOptions{"config": config}); err != nil {
		t.Fatal(err)
	}
	b.ctx.WhenIdle()
}

func TestSeparatesProviderTargetSourceTextAndEndpointRecipes(t *testing.T) {
	b := storageFixture(t, storageOptions{})
	original := b.createSession("", true)
	base := TranslationRequest{Text: "Original paragraph", TargetLanguage: "zh", SessionID: original.id}
	google, japanese, english, different := base, base, base, base
	google.Provider, japanese.TargetLanguage, english.SourceLanguage, different.Text = "google", "ja", "en", "Different paragraph"
	for _, selection := range []TranslationRequest{base, google, japanese, english, different} {
		if _, err := translateIn(t, b, selection); err != nil {
			t.Fatal(err)
		}
	}
	updateTranslatorConfig(t, b, map[string]any{"bingEndpoint": b.config["bingEndpoint"].(string) + "-alternate"})
	if _, err := translateIn(t, b, base); err != nil {
		t.Fatal(err)
	}
	if len(b.requests()) != 6 {
		t.Fatal(len(b.requests()))
	}
	recipes := map[string]bool{}
	for _, event := range requestRecords(b.readEvents(original.id)) {
		recipes[text(field(event, "recipe"))] = true
	}
	if len(recipes) != 3 {
		t.Fatal(recipes)
	}
}

func TestProviderOwnedEndpointQueryDoesNotChangeCacheIdentity(t *testing.T) {
	b := storageFixture(t, storageOptions{})
	original := b.createSession("", true)
	base := TranslationRequest{Text: "Original paragraph", TargetLanguage: "zh", SessionID: original.id}
	if _, err := translateIn(t, b, base); err != nil {
		t.Fatal(err)
	}
	updateTranslatorConfig(t, b, map[string]any{"bingEndpoint": b.config["bingEndpoint"].(string) + "?from=legacy&to=legacy&isEnterpriseClient=true"})
	if got, err := translateIn(t, b, base); err != nil || got != "Stored translation" {
		t.Fatal(got, err)
	}
	if len(b.requests()) != 1 {
		t.Fatal(len(b.requests()))
	}
}

func TestRefusesUncachedInactiveSessionsBeforeExternalIO(t *testing.T) {
	for _, withSessions := range []bool{false, true} {
		t.Run(fmt.Sprint(withSessions), func(t *testing.T) {
			b := storageFixture(t, storageOptions{withSessions: boolRef(withSessions)})
			original := b.createSession("inactive", false)
			spy := spyPersistence(t)
			_, err := translateIn(t, b, TranslationRequest{Text: "source", TargetLanguage: "zh", SessionID: original.id})
			expectCode(t, err, CodeSessionInactive, "")
			for _, access := range spy.accesses {
				if access != sessionpersistence.AccessRead {
					t.Fatal(access)
				}
			}
			current, _ := os.ReadFile(original.file)
			if !sameBytes(current, original.bytes) {
				t.Fatal("artifact changed")
			}
			if len(b.requests()) != 0 {
				t.Fatal("dispatched")
			}
			if store := b.sessions(); store != nil && len(store.List()) != 0 {
				t.Fatal("activated a Session")
			}
		})
	}
}

func TestRefusesMissingStorageOrMissingSessionBeforeExternalIO(t *testing.T) {
	absent := storageFixture(t, storageOptions{withPersistence: boolRef(false)})
	_, err := translateIn(t, absent, TranslationRequest{Text: "source", TargetLanguage: "zh", SessionID: "missing"})
	expectCode(t, err, CodeSessionRequired, "")
	b := storageFixture(t, storageOptions{})
	_, err = translateIn(t, b, TranslationRequest{Text: "source", TargetLanguage: "zh", SessionID: "missing"})
	expectCode(t, err, CodeSessionRequired, "")
	if len(absent.requests())+len(b.requests()) != 0 {
		t.Fatal("dispatched")
	}
}

func TestDoesNotReturnProviderResponseWhenResultDurabilityFails(t *testing.T) {
	var original storedSession
	b := storageFixture(t, storageOptions{reply: func(call storageWireCall, w http.ResponseWriter, _ *http.Request) {
		_ = original.writer.Close()
		storageReply(call, w, "Stored translation")
	}})
	original = b.createSession("", true)
	_, err := translateIn(t, b, TranslationRequest{Text: "source", TargetLanguage: "zh", SessionID: original.id})
	expectCode(t, err, CodeStorageError, "")
	if len(b.requests()) != 1 || len(resultRecords(b.readEvents(original.id))) != 0 {
		t.Fatal("result durability failure")
	}
}

func TestRefusesPersistedMalformedRecordsBeforeDispatch(t *testing.T) {
	identityWith := func(extra map[string]any) map[string]any {
		out := map[string]any{"provider": storageIdentity.Provider, "text": storageIdentity.Text, "sourceLanguage": storageIdentity.SourceLanguage,
			"targetLanguage": storageIdentity.TargetLanguage, "recipe": storageIdentity.Recipe}
		for key, value := range extra {
			out[key] = value
		}
		return out
	}
	cases := []struct {
		kind       string
		recordType string
		data       map[string]any
	}{
		{"request missing provider", "plugin:translator/request", map[string]any{"text": "source", "sourceLanguage": "auto", "targetLanguage": "zh", "recipe": "recipe"}},
		{"request metadata array", "plugin:translator/request", identityWith(map[string]any{"metadata": []any{}})},
		{"result orphan", "plugin:translator/result", map[string]any{"requestSeq": 0, "text": "orphan"}},
		{"result unsafe seq", "plugin:translator/result", map[string]any{"requestSeq": 0.5, "text": "orphan"}},
		{"result negative zero", "plugin:translator/result", map[string]any{"requestSeq": 0, "text": "orphan"}},
		{"result non-text", "plugin:translator/result", map[string]any{"requestSeq": 0, "text": 1}},
	}
	for _, c := range cases {
		t.Run(c.kind, func(t *testing.T) {
			b := storageFixture(t, storageOptions{})
			original := b.createSession("malformed", false)
			encoded, _ := json.Marshal(map[string]any{"type": c.recordType, "data": c.data, "seq": len(original.events), "time": time.Now().UnixMilli(), "ignorable": true})
			record := string(encoded)
			if c.kind == "result negative zero" {
				record = strings.Replace(record, `"requestSeq":0`, `"requestSeq":-0`, 1)
			}
			if err := os.WriteFile(original.file, append(append([]byte{}, original.bytes...), []byte(record+"\n")...), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := translateIn(t, b, TranslationRequest{Text: "source", TargetLanguage: "zh", SessionID: original.id})
			expectCode(t, err, CodeStorageError, "")
			if len(b.requests()) != 0 {
				t.Fatal("dispatched")
			}
		})
	}
}

func TestPreservesRequestMetadataIgnoresUnrelatedRecordsAndReusesSuccess(t *testing.T) {
	b := storageFixture(t, storageOptions{})
	original := b.createSession("", true)
	storage, err := NewTranslationStorage(b.ctx)
	if err != nil {
		t.Fatal(err)
	}
	request := TranslationRequestRecord{TranslationIdentity: storageIdentity, Metadata: map[string]any{"model": "owned-model", "maxTokens": 12}}
	if _, err := storage.Run(original.id, storageIdentity, context.Background(), func(log TranslationLog) (string, error) {
		seq, err := log.Request(request)
		if err != nil {
			return "", err
		}
		return "Retained result", log.Result(seq, "Retained result")
	}); err != nil {
		t.Fatal(err)
	}
	saved := b.readEvents(original.id)
	file, err := os.OpenFile(original.file, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	unrelated, _ := json.Marshal(map[string]any{"type": "plugin:other/unrelated", "seq": len(saved), "time": time.Now().UnixMilli(), "data": map[string]any{"opaque": true}, "ignorable": true})
	_, _ = file.Write(append(unrelated, '\n'))
	_ = file.Close()
	cached, err := storage.Run(original.id, storageIdentity, context.Background(), func(TranslationLog) (string, error) {
		return "", errors.New("Cached translation must skip provider dispatch")
	})
	if err != nil || cached != "Retained result" {
		t.Fatal(cached, err)
	}
	stored, _ := json.Marshal(requestRecords(b.readEvents(original.id))[0].Data)
	want, _ := json.Marshal(map[string]any{"provider": "bing", "text": "Original paragraph", "sourceLanguage": "auto", "targetLanguage": "zh",
		"recipe": "fixture-recipe", "metadata": map[string]any{"model": "owned-model", "maxTokens": 12}})
	var left, right any
	_ = json.Unmarshal(stored, &left)
	_ = json.Unmarshal(want, &right)
	if !reflect.DeepEqual(left, right) {
		t.Fatalf("%s", stored)
	}
	if len(b.requests()) != 0 {
		t.Fatal("dispatched")
	}
}
