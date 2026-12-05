// Port of DSH packages/feedback/message-feedback/tests/message-feedback.spec.ts
// and tests/loader-composition.spec.ts (live + cold through the real
// session-persistence-jsonl backend), plus a Gateway end-to-end test.

package messagefeedback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/core/session"
	commandfeedback "github.com/zeokeel/zeokeel/packages/feedback/command-feedback"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

func ptr[T any](value T) *T { return &value }

func staleVersion() *MessageFeedbackVersion { return ptr(randomUUID()) }

func expectItem(t *testing.T, result MessageFeedbackPutResult, err error) MessageFeedbackItem {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if !result.OK {
		t.Fatalf("expected feedback item, got %s", result.Error.Code)
	}
	return *result.Value
}

func jsonOf(value any) string { return string(must(json.Marshal(value))) }

func expectJSON(t *testing.T, value any, want string) {
	t.Helper()
	if got := jsonOf(value); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func put(h *testHarness, sessionID session.SessionID, messageID llm.MessageID, rating MessageFeedbackRating, ifVersion *MessageFeedbackVersion) MessageFeedbackPutRequest {
	return MessageFeedbackPutRequest{SessionID: sessionID, MessageID: messageID, Rating: rating, IfVersion: ifVersion}
}

func TestReturnsSessionNotFoundOnlyForADefinitePersistenceMiss(t *testing.T) {
	h := setupHarness(t, 64)
	result, err := h.service.List(MessageFeedbackListRequest{SessionID: "missing-session"})
	if err != nil {
		t.Fatal(err)
	}
	expectJSON(t, result, `{"ok":false,"error":{"code":"session-not-found","sessionId":"missing-session"}}`)
	fixture := newMessageFixture("corrupt-session", 0, "")
	h.persistence.persist(fixture.session)
	corruption := errors.New("stored log checksum mismatch")
	h.persistence.readFailure = corruption
	if _, err := h.service.List(MessageFeedbackListRequest{SessionID: fixture.session.ID()}); err != corruption {
		t.Fatal(err)
	}
}

func TestRechecksLiveOwnershipBeforeReturningAColdCatalogMiss(t *testing.T) {
	h := setupHarness(t, 64)
	listed, release := make(chan struct{}), make(chan struct{})
	h.persistence.onStat = func() { close(listed); <-release }
	done := make(chan MessageFeedbackListResult, 1)
	go func() { done <- must(h.service.List(MessageFeedbackListRequest{SessionID: "catalog-live-race"})) }()
	<-listed
	createdAt := int64(1_700_000_000_001)
	must(h.sessions.Create(h.root, "catalog-live-race", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{CreatedAt: &createdAt}}))
	close(release)
	expectJSON(t, <-done, `{"ok":true,"value":{"items":[]}}`)
	if h.persistence.statCalls != 1 || h.persistence.readCalls != 0 {
		t.Fatal(h.persistence.statCalls, h.persistence.readCalls)
	}
}

func TestMutationsReportSessionNotFoundAndAbsentItemConflicts(t *testing.T) {
	h := setupHarness(t, 64)
	result, err := h.service.Put(put(h, "missing-mutations", "missing-message", RatingPositive, nil))
	if err != nil {
		t.Fatal(err)
	}
	expectJSON(t, result, `{"ok":false,"error":{"code":"session-not-found","sessionId":"missing-mutations"}}`)
	deleted, _ := h.service.Delete(MessageFeedbackDeleteRequest{SessionID: "missing-mutations", MessageID: "missing-message", IfVersion: *staleVersion()})
	expectJSON(t, deleted, `{"ok":false,"error":{"code":"session-not-found","sessionId":"missing-mutations"}}`)
	fixture := newMessageFixture("absent-version-conflict", 0, "")
	h.persistence.persist(fixture.session)
	conflict, _ := h.service.Put(put(h, fixture.session.ID(), fixture.assistantMessageIDs[0], RatingPositive, staleVersion()))
	expectJSON(t, conflict, `{"ok":false,"error":{"code":"version-conflict","current":null}}`)
}

func TestCreatesUpdatesAndRetryReadsItemsWithMonotonicHostTimes(t *testing.T) {
	h := setupHarness(t, 64)
	fixture := newMessageFixture("timestamps", 0, "")
	h.persistence.persist(fixture.session)
	id, messageID := fixture.session.ID(), fixture.assistantMessageIDs[0]
	previous := now
	t.Cleanup(func() { now = previous })
	now = func() int64 { return 1_700_000_001_000 }
	request := put(h, id, messageID, RatingPositive, nil)
	request.Note = ptr("  exact prose  ")
	created := itemOf(t)(h.service.Put(request))
	if created.MessageID != messageID || created.Rating != RatingPositive || *created.Note != "  exact prose  " || created.CreatedAt != 1_700_000_001_000 || created.UpdatedAt != 1_700_000_001_000 {
		t.Fatal(created)
	}
	if !regexp.MustCompile(`^[0-9a-f-]{36}$`).MatchString(string(created.Version)) {
		t.Fatal(created.Version)
	}
	now = func() int64 { return 1_700_000_000_000 }
	updated := itemOf(t)(h.service.Put(put(h, id, messageID, RatingNegative, &created.Version)))
	if updated.Rating != RatingNegative || updated.Note != nil || updated.CreatedAt != created.CreatedAt || updated.UpdatedAt != created.UpdatedAt || updated.Version == created.Version {
		t.Fatal(updated)
	}
	retry := itemOf(t)(h.service.Put(put(h, id, messageID, RatingNegative, &updated.Version)))
	if !reflect.DeepEqual(retry, updated) {
		t.Fatal(retry)
	}
	listed := must(h.service.List(MessageFeedbackListRequest{SessionID: id}))
	if !listed.OK || !reflect.DeepEqual(listed.Value.Items, []MessageFeedbackItem{updated}) {
		t.Fatal(listed)
	}
}

func itemOf(t *testing.T) func(MessageFeedbackPutResult, error) MessageFeedbackItem {
	return func(result MessageFeedbackPutResult, err error) MessageFeedbackItem {
		t.Helper()
		return expectItem(t, result, err)
	}
}

func TestStoresACategoryAndValidatesStoredCategories(t *testing.T) {
	h := setupHarness(t, 64)
	fixture := newMessageFixture("categories", 0, "")
	h.persistence.persist(fixture.session)
	id, messageID := fixture.session.ID(), fixture.assistantMessageIDs[0]
	category := func(value string) *commandfeedback.FeedbackCategory {
		return ptr(commandfeedback.FeedbackCategory(value))
	}
	request := put(h, id, messageID, RatingNegative, nil)
	request.Note, request.Category = ptr("wrong file"), category("task-result")
	created := itemOf(t)(h.service.Put(request))
	if *created.Note != "wrong file" || *created.Category != "task-result" {
		t.Fatal(created)
	}
	request.IfVersion = &created.Version
	same := itemOf(t)(h.service.Put(request))
	if !reflect.DeepEqual(same, created) {
		t.Fatal(same)
	}
	request.Category = category("other")
	recategorized := itemOf(t)(h.service.Put(request))
	if recategorized.Version == created.Version || *recategorized.Category != "other" {
		t.Fatal(recategorized)
	}
	dropped := itemOf(t)(h.service.Put(put(h, id, messageID, RatingNegative, &recategorized.Version)))
	if strings.Contains(jsonOf(dropped), "category") || strings.Contains(jsonOf(dropped), "note") {
		t.Fatal(jsonOf(dropped))
	}
	var categories []string
	for _, event := range h.persistence.events(id) {
		if event.Type == EventMessagePut {
			var data MessageFeedbackPut
			_ = event.DecodeData(&data)
			if data.Item.Category == nil {
				categories = append(categories, "<absent>")
			} else {
				categories = append(categories, string(*data.Item.Category))
			}
		}
	}
	if !reflect.DeepEqual(categories, []string{"task-result", "other", "<absent>"}) {
		t.Fatal(categories)
	}

	corrupt := newMessageFixture("corrupt-category", 0, "")
	must(corrupt.session.Append(EventMessagePut, map[string]any{"sessionId": "corrupt-category", "item": map[string]any{
		"messageId": string(corrupt.assistantMessageIDs[0]), "rating": "negative", "category": "not-a-category",
		"version": string(randomUUID()), "createdAt": 1, "updatedAt": 1,
	}}, nil))
	h.persistence.persist(corrupt.session)
	if _, err := h.service.List(MessageFeedbackListRequest{SessionID: "corrupt-category"}); err == nil {
		t.Fatal("stored category outside the taxonomy was accepted")
	}
}

func TestReportsNoteLimitsWithoutTouchingPersistence(t *testing.T) {
	h := setupHarness(t, 4)
	fixture := newMessageFixture("note-limits", 0, "")
	h.persistence.persist(fixture.session)
	before := h.persistence.statCalls + h.persistence.readCalls
	request := put(h, fixture.session.ID(), fixture.assistantMessageIDs[0], RatingPositive, nil)
	request.Note = ptr(" \n\t ")
	expectJSON(t, must(h.service.Put(request)), `{"ok":false,"error":{"code":"note-blank"}}`)
	request.Note = ptr("ééé")
	expectJSON(t, must(h.service.Put(request)), `{"ok":false,"error":{"code":"note-too-large","maxBytes":4,"actualBytes":6}}`)
	if h.persistence.statCalls+h.persistence.readCalls != before {
		t.Fatal("persistence touched")
	}
	request.Note = ptr("😀")
	itemOf(t)(h.service.Put(request))
}

func TestAcceptsOnlyNonEmptyAssistantProjectionsAsTargets(t *testing.T) {
	h := setupHarness(t, 64)
	fixture := newMessageFixture("targets", 0, "")
	h.persistence.persist(fixture.session)
	for _, messageID := range []llm.MessageID{fixture.userMessageID, fixture.emptyAssistantID} {
		expectJSON(t, must(h.service.Put(put(h, "targets", messageID, RatingPositive, nil))),
			fmt.Sprintf(`{"ok":false,"error":{"code":"target-not-found","sessionId":"targets","messageId":"%s"}}`, messageID))
	}
	itemOf(t)(h.service.Put(put(h, "targets", fixture.assistantMessageIDs[0], RatingPositive, nil)))
}

func TestRejectsInvalidConfiguration(t *testing.T) {
	for _, value := range []float64{0, 1.5, -1} {
		if _, err := NewMessageFeedbackService(cordis.Root(), Config{MaxNoteBytes: value}); err == nil || !strings.Contains(err.Error(), "positive safe integer") {
			t.Fatal(value, err)
		}
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	must(root.Plugin(session.Plugin{}, nil))
	must(root.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(newTestPersistence())))
	if fiber, err := root.Plugin(&Plugin{}, map[string]any{}); err == nil && fiber.State() == cordis.Active {
		t.Fatal("missing maxNoteBytes accepted")
	}
}

func TestAllowsOnlyOneOfTwoConcurrentCreates(t *testing.T) {
	h := setupHarness(t, 64)
	fixture := newMessageFixture("same-item-race", 0, "")
	h.persistence.persist(fixture.session)
	request := put(h, "same-item-race", fixture.assistantMessageIDs[0], RatingPositive, nil)
	results := make([]MessageFeedbackPutResult, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func() { defer wg.Done(); results[i] = must(h.service.Put(request)) }()
	}
	wg.Wait()
	if results[0].OK == results[1].OK {
		t.Fatal(jsonOf(results))
	}
	winner, loser := results[0], results[1]
	if !winner.OK {
		winner, loser = loser, winner
	}
	expectJSON(t, loser, `{"ok":false,"error":{"code":"version-conflict","current":`+jsonOf(winner.Value)+`}}`)
	if h.persistence.appendCalls != 1 {
		t.Fatal(h.persistence.appendCalls)
	}
}

func TestSerializesEventWritesWithIndependentVersionsPerMessage(t *testing.T) {
	h := setupHarness(t, 64)
	fixture := newMessageFixture("concurrent-items", 0, "")
	h.persistence.persist(fixture.session)
	firstID, secondID := fixture.assistantMessageIDs[0], fixture.assistantMessageIDs[1]
	var first, second MessageFeedbackItem
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		first = itemOf(t)(h.service.Put(put(h, "concurrent-items", firstID, RatingPositive, nil)))
	}()
	go func() {
		defer wg.Done()
		second = itemOf(t)(h.service.Put(put(h, "concurrent-items", secondID, RatingNegative, nil)))
	}()
	wg.Wait()
	request := put(h, "concurrent-items", firstID, RatingNegative, &first.Version)
	request.Note = ptr("changed")
	updated := itemOf(t)(h.service.Put(request))
	request.Rating, request.Note = RatingPositive, ptr("stale change")
	expectJSON(t, must(h.service.Put(request)), `{"ok":false,"error":{"code":"version-conflict","current":`+jsonOf(updated)+`}}`)
	listed := must(h.service.List(MessageFeedbackListRequest{SessionID: "concurrent-items"}))
	items := listed.Value.Items
	// Insertion order follows which concurrent create committed first.
	if len(items) != 2 || !slices.ContainsFunc(items, func(item MessageFeedbackItem) bool { return reflect.DeepEqual(item, updated) }) ||
		!slices.ContainsFunc(items, func(item MessageFeedbackItem) bool {
			return item.MessageID == secondID && item.Version == second.Version
		}) {
		t.Fatal(jsonOf(items))
	}
}

func TestRejectsAStalePutAfterABA(t *testing.T) {
	h := setupHarness(t, 64)
	fixture := newMessageFixture("put-aba", 0, "")
	h.persistence.persist(fixture.session)
	messageID := fixture.assistantMessageIDs[0]
	first := itemOf(t)(h.service.Put(put(h, "put-aba", messageID, RatingPositive, nil)))
	second := itemOf(t)(h.service.Put(put(h, "put-aba", messageID, RatingNegative, &first.Version)))
	current := itemOf(t)(h.service.Put(put(h, "put-aba", messageID, RatingPositive, &second.Version)))
	expectJSON(t, must(h.service.Put(put(h, "put-aba", messageID, RatingPositive, &first.Version))),
		`{"ok":false,"error":{"code":"version-conflict","current":`+jsonOf(current)+`}}`)
}

func TestDeleteRetriesAreStableAndPreventDeleteRecreateABA(t *testing.T) {
	h := setupHarness(t, 64)
	fixture := newMessageFixture("delete-aba", 0, "")
	h.persistence.persist(fixture.session)
	messageID := fixture.assistantMessageIDs[0]
	created := itemOf(t)(h.service.Put(put(h, "delete-aba", messageID, RatingPositive, nil)))
	expectJSON(t, must(h.service.Delete(MessageFeedbackDeleteRequest{SessionID: "delete-aba", MessageID: messageID, IfVersion: *staleVersion()})),
		`{"ok":false,"error":{"code":"version-conflict","current":`+jsonOf(created)+`}}`)
	request := MessageFeedbackDeleteRequest{SessionID: "delete-aba", MessageID: messageID, IfVersion: created.Version}
	for range 2 {
		expectJSON(t, must(h.service.Delete(request)), `{"ok":true,"value":{"absent":true}}`)
	}
	recreated := itemOf(t)(h.service.Put(put(h, "delete-aba", messageID, RatingNegative, nil)))
	if recreated.Version == created.Version {
		t.Fatal("version reused")
	}
	expectJSON(t, must(h.service.Delete(request)), `{"ok":false,"error":{"code":"version-conflict","current":`+jsonOf(recreated)+`}}`)
}

func TestStartsCleanWhenAStoredLogIsReplacedWithoutFeedbackEvents(t *testing.T) {
	h := setupHarness(t, 64)
	old := newMessageFixture("reused-session", 10, "/old")
	h.persistence.persist(old.session)
	oldItem := itemOf(t)(h.service.Put(put(h, "reused-session", old.assistantMessageIDs[0], RatingPositive, nil)))
	header := old.session.Header()
	header.CreatedAt, header.Cwd = 20, "/new"
	replacement := must(session.NewSession(header.ID, old.session.Events(), &header, nil, nil))
	h.persistence.persist(replacement)
	expectJSON(t, must(h.service.List(MessageFeedbackListRequest{SessionID: "reused-session"})), `{"ok":true,"value":{"items":[]}}`)
	expectJSON(t, must(h.service.Delete(MessageFeedbackDeleteRequest{SessionID: "reused-session", MessageID: old.assistantMessageIDs[0], IfVersion: oldItem.Version})),
		`{"ok":true,"value":{"absent":true}}`)
	newItem := itemOf(t)(h.service.Put(put(h, "reused-session", old.assistantMessageIDs[0], RatingNegative, nil)))
	if newItem.Version == oldItem.Version {
		t.Fatal("version reused")
	}
}

func TestDrainsAdmittedMutationsBeforeDisposalAndRejectsLaterAdmission(t *testing.T) {
	h := setupHarness(t, 64)
	fixture := newMessageFixture("dispose-quiescence", 0, "")
	h.persistence.persist(fixture.session)
	started, release := make(chan struct{}), make(chan struct{})
	var reads sync.Mutex
	physicalReads := 0
	h.persistence.onRead = func() {
		reads.Lock()
		physicalReads++
		n := physicalReads
		reads.Unlock()
		if n == 1 {
			close(started)
			<-release
		}
	}
	results := make(chan MessageFeedbackPutResult, 2)
	go func() {
		results <- must(h.service.Put(put(h, "dispose-quiescence", fixture.assistantMessageIDs[0], RatingPositive, nil)))
	}()
	<-started
	secondAdmitted := make(chan struct{})
	go func() {
		// Admission happens synchronously before the queue wait.
		go func() {
			deadline := time.Now().Add(time.Second)
			for time.Now().Before(deadline) {
				h.service.mu.Lock()
				queued := h.service.queues["dispose-quiescence"]
				admitted := queued != nil && queued.refs == 2
				h.service.mu.Unlock()
				if admitted {
					break
				}
				time.Sleep(time.Millisecond)
			}
			close(secondAdmitted)
		}()
		results <- must(h.service.Put(put(h, "dispose-quiescence", fixture.assistantMessageIDs[1], RatingNegative, nil)))
	}()
	<-secondAdmitted
	disposed := make(chan struct{})
	go func() { _ = h.fiber.Dispose(); close(disposed) }()
	deadline := time.Now().Add(time.Second)
	for {
		h.service.mu.Lock()
		open := h.service.mutationAdmissionOpen
		h.service.mu.Unlock()
		if !open {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("admission never closed")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := h.service.Delete(MessageFeedbackDeleteRequest{SessionID: "dispose-quiescence", MessageID: fixture.assistantMessageIDs[0], IfVersion: *staleVersion()}); err == nil || err.Error() != "message-feedback: service is disposing" {
		t.Fatal(err)
	}
	close(release)
	for range 2 {
		if result := <-results; !result.OK {
			t.Fatal(jsonOf(result))
		}
	}
	<-disposed
	if physicalReads != 2 || h.persistence.appendCalls != 2 || h.persistence.closeCalls != 2 {
		t.Fatal(physicalReads, h.persistence.appendCalls, h.persistence.closeCalls)
	}
}

func TestAppendsOnlyMaterialColdMutations(t *testing.T) {
	h := setupHarness(t, 64)
	fixture := newMessageFixture("cold-log", 0, "")
	id, messageID := fixture.session.ID(), fixture.assistantMessageIDs[0]
	h.persistence.persist(fixture.session)
	prefix := fixture.session.Events()
	var lifecycle []string
	must(session.OnCreated(h.root, func(*session.Session) error { lifecycle = append(lifecycle, "created"); return nil }))
	must(session.OnEvent(h.root, func(*session.Session, session.SessionEvent) { lifecycle = append(lifecycle, "event") }))
	var committed []sessionpersistence.SessionInspection
	must(h.root.On(EventCommitted, func(args []cordis.Value) cordis.EventResult {
		committed = append(committed, args[0].(sessionpersistence.SessionInspection))
		return cordis.Continue()
	}))
	request := put(h, id, messageID, RatingPositive, nil)
	request.Note = ptr("  exact\ntext  ")
	created := itemOf(t)(h.service.Put(request))
	edited := itemOf(t)(h.service.Put(put(h, id, messageID, RatingNegative, &created.Version)))
	itemOf(t)(h.service.Put(put(h, id, messageID, RatingNegative, &edited.Version)))
	for range 2 {
		must(h.service.Delete(MessageFeedbackDeleteRequest{SessionID: id, MessageID: messageID, IfVersion: edited.Version}))
	}
	events := h.persistence.events(id)
	if jsonOf(events[:len(prefix)]) != jsonOf(prefix) {
		t.Fatal("prefix changed")
	}
	var tail []string
	for _, event := range events[len(prefix):] {
		tail = append(tail, `{"type":"`+event.Type+`","data":`+string(must(sf.MarshalJS(event.Data)))+`}`)
	}
	want := []string{
		`{"type":"feedback/message-put","data":{"sessionId":"cold-log","item":` + jsonOf(created) + `}}`,
		`{"type":"feedback/message-put","data":{"sessionId":"cold-log","item":` + jsonOf(edited) + `}}`,
		`{"type":"feedback/message-delete","data":{"sessionId":"cold-log","messageId":"` + string(messageID) + `"}}`,
	}
	if !reflect.DeepEqual(tail, want) {
		t.Fatalf("%v\n%v", tail, want)
	}
	for index, event := range events {
		if int(event.Seq) != index {
			t.Fatal("non-contiguous seqs")
		}
	}
	if len(lifecycle) != 0 {
		t.Fatal(lifecycle)
	}
	if _, live := h.sessions.Get(id); live {
		t.Fatal("a live session was published")
	}
	if !reflect.DeepEqual(h.persistence.openCalls, []sessionpersistence.SessionAccess{"write", "write", "write", "write", "write"}) || h.persistence.closeCalls != 5 {
		t.Fatal(h.persistence.openCalls, h.persistence.closeCalls)
	}
	if len(committed) != 3 || len(committed[2].Events) != len(events) || committed[0].Meta.ID != id {
		t.Fatal(len(committed))
	}
}

func TestStartsAForkWithoutInheritedFeedback(t *testing.T) {
	h := setupHarness(t, 64)
	parent := newMessageFixture("feedback-parent", 0, "")
	h.persistence.persist(parent.session)
	messageID := parent.assistantMessageIDs[0]
	parentItem := itemOf(t)(h.service.Put(put(h, "feedback-parent", messageID, RatingPositive, nil)))
	seed := h.persistence.events("feedback-parent")
	header := parent.session.Header()
	header.ID, header.IsSeeded, header.ParentSession = "feedback-child", true, "feedback-parent"
	inherited := session.SessionLogOffset(len(seed))
	child := must(session.NewSession("feedback-child", seed, &header, &inherited, nil))
	h.persistence.persist(child)
	expectJSON(t, must(h.service.List(MessageFeedbackListRequest{SessionID: "feedback-child"})), `{"ok":true,"value":{"items":[]}}`)
	childItem := itemOf(t)(h.service.Put(put(h, "feedback-child", messageID, RatingNegative, nil)))
	must(h.service.Delete(MessageFeedbackDeleteRequest{SessionID: "feedback-parent", MessageID: messageID, IfVersion: parentItem.Version}))
	expectJSON(t, must(h.service.List(MessageFeedbackListRequest{SessionID: "feedback-child"})), `{"ok":true,"value":{"items":[`+jsonOf(childItem)+`]}}`)
}

func TestFlushesLiveFeedbackAndRetriesDurabilityWithoutADuplicateEvent(t *testing.T) {
	h := setupHarness(t, 64)
	live := must(h.sessions.Create(h.root, "live-log", nil))
	fixture := appendMessageFixture(live)
	before := len(live.Events())
	failure := errors.New("disk unavailable")
	fail := true
	must(session.OnFlush(h.root, func(_ context.Context, current *session.Session) error {
		if fail {
			return failure
		}
		h.persistence.persist(current)
		return nil
	}))
	request := put(h, "live-log", fixture.assistantMessageIDs[0], RatingPositive, nil)
	if _, err := h.service.Put(request); err != failure {
		t.Fatal(err)
	}
	listed := must(h.service.List(MessageFeedbackListRequest{SessionID: "live-log"}))
	if !listed.OK {
		t.Fatal("missing live session")
	}
	fail = false
	request.IfVersion = &listed.Value.Items[0].Version
	itemOf(t)(h.service.Put(request))
	if len(live.Events()) != before+1 || jsonOf(h.persistence.events("live-log")) != jsonOf(live.Events()) {
		t.Fatal("durable log differs")
	}
	if !reflect.DeepEqual(h.persistence.openCalls, []sessionpersistence.SessionAccess{"read"}) {
		t.Fatal(h.persistence.openCalls)
	}
}

func TestRejectsAMismatchedLiveCheckpoint(t *testing.T) {
	for _, kind := range []string{"missing-tail", "different-tail", "different-lifecycle"} {
		t.Run(kind, func(t *testing.T) {
			h := setupHarness(t, 64)
			live := must(h.sessions.Create(h.root, "mismatched-checkpoint", nil))
			fixture := appendMessageFixture(live)
			must(session.OnFlush(h.root, func(context.Context, *session.Session) error {
				events := slices.Clone(live.Events())
				switch kind {
				case "missing-tail":
					events = events[:len(events)-1]
				case "different-tail":
					last := events[len(events)-1]
					events[len(events)-1] = session.SessionEvent{Type: last.Type, Seq: last.Seq, Time: 0, Data: last.Data}
				}
				meta := live.Header()
				if kind == "different-lifecycle" {
					meta.CreatedAt = 0
				}
				h.persistence.setDurable(meta, events)
				return nil
			}))
			_, err := h.service.Put(put(h, "mismatched-checkpoint", fixture.assistantMessageIDs[0], RatingPositive, nil))
			if err == nil || !strings.Contains(err.Error(), "feedback prefix is not durable") {
				t.Fatal(err)
			}
			if h.persistence.closeCalls != 1 {
				t.Fatal(h.persistence.closeCalls)
			}
		})
	}
}

func TestVerifiesAnEmptyLiveNoOpAndCapturesItsCheckpointBeforeConcurrentAppends(t *testing.T) {
	h := setupHarness(t, 64)
	live := must(h.sessions.Create(h.root, "checkpoint-prefix", nil))
	must(session.OnFlush(h.root, func(context.Context, *session.Session) error { h.persistence.persist(live); return nil }))
	expectJSON(t, must(h.service.Delete(MessageFeedbackDeleteRequest{SessionID: "checkpoint-prefix", MessageID: "absent", IfVersion: *staleVersion()})),
		`{"ok":true,"value":{"absent":true}}`)
	fixture := appendMessageFixture(live)
	h.persistence.onRead = func() { must(live.Append(session.EventTurnStart, map[string]any{"turn": 2}, nil)) }
	itemOf(t)(h.service.Put(put(h, "checkpoint-prefix", fixture.assistantMessageIDs[0], RatingPositive, nil)))
	if len(h.persistence.events("checkpoint-prefix")) != len(live.Events())-1 {
		t.Fatal("checkpoint")
	}
}

func TestRejectsAnUnownedCheckpointAndClosesColdHandlesOnFailures(t *testing.T) {
	h := setupHarness(t, 64)
	live := must(h.sessions.Create(h.root, "no-flush-owner", nil))
	fixture := appendMessageFixture(live)
	if _, err := h.service.Put(put(h, "no-flush-owner", fixture.assistantMessageIDs[0], RatingPositive, nil)); err == nil || !strings.Contains(err.Error(), "no durability listener participated") {
		t.Fatal(err)
	}
	cold := newMessageFixture("cold-failures", 0, "")
	h.persistence.persist(cold.session)
	request := put(h, "cold-failures", cold.assistantMessageIDs[0], RatingPositive, nil)
	appendFailure := errors.New("append failed")
	h.persistence.appendFailure = appendFailure
	if _, err := h.service.Put(request); err != appendFailure || h.persistence.closeCalls != 1 {
		t.Fatal(err, h.persistence.closeCalls)
	}
	h.persistence.appendFailure = nil
	flushFailure := errors.New("flush failed")
	h.persistence.flushFailure = flushFailure
	if _, err := h.service.Put(request); err != flushFailure || h.persistence.closeCalls != 2 {
		t.Fatal(err, h.persistence.closeCalls)
	}
}

func TestRejectsMalformedDurableFeedbackPayloads(t *testing.T) {
	item := func(patch string) string {
		base := `"messageId":"message","rating":"positive","version":"` + string(randomUUID()) + `","createdAt":1,"updatedAt":1`
		return `{"sessionId":"x","item":{` + base + patch + `}}`
	}
	records := []struct{ kind, data string }{
		{EventMessagePut, `null`},
		{EventMessagePut, `{"sessionId":"x","item":{}}`},
		{EventMessagePut, strings.Replace(item(""), `"messageId":"message"`, `"messageId":""`, 1)},
		{EventMessagePut, strings.Replace(item(""), `"rating":"positive"`, `"rating":"neutral"`, 1)},
		{EventMessagePut, `{"sessionId":"x","item":{"messageId":"message","rating":"positive","version":"bad-token","createdAt":1,"updatedAt":1}}`},
		{EventMessagePut, item(`,"note":" \t"`)},
		{EventMessagePut, strings.Replace(item(""), `"createdAt":1`, `"createdAt":-1`, 1)},
		{EventMessagePut, strings.Replace(item(""), `"updatedAt":1`, `"updatedAt":0`, 1)},
		{EventMessagePut, strings.Replace(item(""), `"updatedAt":1`, `"updatedAt":1.5`, 1)},
		{EventMessageDelete, `{"sessionId":"x","messageId":""}`},
		{EventMessageDelete, `{"sessionId":12,"messageId":"message"}`},
	}
	for index, record := range records {
		t.Run(fmt.Sprint(index), func(t *testing.T) {
			h := setupHarness(t, 64)
			fixture := newMessageFixture("invalid-feedback", 0, "")
			events := fixture.session.Events()
			events = append(events, session.SessionEvent{Type: record.kind, Seq: session.SessionSeq(len(events)), Time: 1, Data: must(sf.ParseJSON([]byte(record.data)))})
			h.persistence.setDurable(fixture.session.Header(), events)
			if _, err := h.service.List(MessageFeedbackListRequest{SessionID: "invalid-feedback"}); err == nil {
				t.Fatal("accepted", record.data)
			}
			if h.persistence.closeCalls != 1 {
				t.Fatal(h.persistence.closeCalls)
			}
		})
	}
}

// TestGatewayEndToEnd drives the three Remote methods through the real
// Gateway with the DSH wire shapes.
func TestGatewayEndToEnd(t *testing.T) {
	persistence := newTestPersistence()
	host := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: persistencePlugin{persistence}},
		gatewaytest.Step{Plugin: &Plugin{}, Config: map[string]any{"maxNoteBytes": float64(8192)}},
	)
	service, _ := host.Root.Get(Key)
	fixture := newMessageFixture("gateway", 0, "")
	persistence.persist(fixture.session)
	messageID := string(fixture.assistantMessageIDs[0])
	status, body := host.Call(t, "messageFeedback/list", `{"request":{"sessionId":"missing"}}`)
	if status != 200 || body != gatewaytest.Value(`{"ok":false,"error":{"code":"session-not-found","sessionId":"missing"}}`) {
		t.Fatal(status, body)
	}
	status, body = host.Call(t, "messageFeedback/put", `{"request":{"sessionId":"gateway","messageId":"`+messageID+`","rating":"positive","category":"other","ifVersion":null}}`)
	items := must(service.List(MessageFeedbackListRequest{SessionID: "gateway"}))
	if status != 200 || len(items.Value.Items) != 1 || body != gatewaytest.Value(`{"ok":true,"value":`+jsonOf(items.Value.Items[0])+`}`) {
		t.Fatal(status, body)
	}
	if !strings.Contains(body, `"category":"other","version":"`) {
		t.Fatal(body)
	}
	status, body = host.Call(t, "messageFeedback/list", `{"request":{"sessionId":"gateway"}}`)
	if status != 200 || body != gatewaytest.Value(`{"ok":true,"value":{"items":[`+jsonOf(items.Value.Items[0])+`]}}`) {
		t.Fatal(status, body)
	}
	status, body = host.Call(t, "messageFeedback/delete", `{"request":{"sessionId":"gateway","messageId":"`+messageID+`","ifVersion":"`+string(items.Value.Items[0].Version)+`"}}`)
	if status != 200 || body != gatewaytest.Value(`{"ok":true,"value":{"absent":true}}`) {
		t.Fatal(status, body)
	}
	for _, args := range []string{
		`{"request":{"sessionId":"gateway","messageId":"m","rating":"neutral","ifVersion":null}}`,
		`{"request":{"sessionId":"gateway","messageId":"m","rating":"positive"}}`,
	} {
		if _, body := host.Call(t, "messageFeedback/put", args); !strings.Contains(body, `"ok":false`) {
			t.Fatal(args, body)
		}
	}
}

type persistencePlugin struct{ p *testPersistence }

func (persistencePlugin) Name() string { return "test-persistence" }

func (p persistencePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(p.p))
	return err
}
