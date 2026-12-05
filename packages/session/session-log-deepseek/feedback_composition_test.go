// Port of DSH packages/session/session-log-deepseek/tests/
// feedback-composition.spec.ts: the official upload route booted through the
// real Loader (session, JSONL persistence, message-feedback, llm,
// deepseek-auth, llm-deepseek-api-key, deepseek-llm-api-extensions, this row)
// and driven against the test-support Messages mock server.

package sessionlogdeepseek

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	"github.com/zeokeel/zeokeel/packages/core/session"
	commandfeedback "github.com/zeokeel/zeokeel/packages/feedback/command-feedback"
	messagefeedback "github.com/zeokeel/zeokeel/packages/feedback/message-feedback"
	ext "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	llmdeepseekapikey "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek-api-key"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	llmmockserver "github.com/zeokeel/zeokeel/packages/test-support/llm-mock-server"
	"github.com/zeokeel/zeokeel/packages/util/home-paths"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// feedbackRoute is DSH's `cordis.yml` for the official upload route.
type feedbackRoute struct {
	root        cordis.Context
	sessionLog  *loader.Entry
	sessions    *session.SessionStore
	persistence persistence.SessionPersistence
	feedback    *messagefeedback.MessageFeedbackService
	runtime     *llm.LlmRuntime
	logs        *logSink
	server      *llmmockserver.Server
	loader      *loader.Loader
}

// bootFeedbackRoute starts every row of the route through the Loader and
// requires all of them to activate (DSH's "no unloaded entries" assertion).
func bootFeedbackRoute(t *testing.T, mock llmmockserver.Options, sessionLogConfig map[string]any) *feedbackRoute {
	t.Helper()
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	t.Setenv("DEEPSEEK_API_KEY", "feedback-test-key")
	server, err := llmmockserver.Start(mock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })

	dir := t.TempDir()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	logs := &logSink{}
	if _, err := root.LogExporter(logs); err != nil {
		t.Fatal(err)
	}
	config, err := json.Marshal([]any{
		map[string]any{"name": session.PackageName},
		map[string]any{"name": jsonl.PackageName, "config": map[string]any{
			"root": filepath.Join(dir, "sessions"), "compression": "none",
		}},
		map[string]any{"name": messagefeedback.PackageName, "config": map[string]any{"maxNoteBytes": 1024.0}},
		map[string]any{"name": llm.PackageName},
		map[string]any{"name": deepseekauth.PackageName},
		map[string]any{"name": llmdeepseekapikey.PackageName, "config": map[string]any{"baseURL": server.BaseURL}},
		map[string]any{"name": ext.PackageName},
		map[string]any{"name": PackageName, "config": sessionLogConfig},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "cordis.yml")
	if err := os.WriteFile(path, config, 0o600); err != nil {
		t.Fatal(err)
	}
	modules := map[string]registry.Factory{
		session.PackageName:           func() cordis.Plugin { return session.Plugin{} },
		jsonl.PackageName:             func() cordis.Plugin { return jsonl.Plugin{} },
		messagefeedback.PackageName:   func() cordis.Plugin { return &messagefeedback.Plugin{} },
		llm.PackageName:               func() cordis.Plugin { return llm.Plugin{} },
		deepseekauth.PackageName:      func() cordis.Plugin { return deepseekauth.Plugin{} },
		llmdeepseekapikey.PackageName: func() cordis.Plugin { return llmdeepseekapikey.Plugin{} },
		ext.PackageName:               func() cordis.Plugin { return ext.Plugin{} },
		PackageName:                   func() cordis.Plugin { return &Plugin{} },
	}
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: dir,
		Lookup: func(name string) (registry.Factory, bool) {
			factory, ok := modules[name]
			return factory, ok
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	l.Builtins["include"] = include.New
	id, err := l.Root.Create(loader.EntryOptions{"id": "root-include", "name": "cordis:include", "config": map[string]any{"path": path}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := l.Store(id); !ok {
		t.Fatal("bootstrap include was not created")
	}
	root.WhenIdle()
	route := &feedbackRoute{root: root, logs: logs, loader: l}
	for _, entry := range l.Entries() {
		if entry.Disabled() || entry.IsGroup() {
			continue
		}
		if !entry.Active() {
			t.Fatalf("entry %s (%s) did not activate: %v", entry.Name(), entry.ID(), entry.ActivationError())
		}
		if entry.Name() == PackageName {
			route.sessionLog = entry
		}
	}
	if route.sessionLog == nil {
		t.Fatal("session-log-deepseek entry missing")
	}
	route.sessions, _ = cordis.Get(root, session.Key)
	route.persistence, _ = cordis.Get(root, persistence.Key)
	route.feedback, _ = cordis.Get(root, messagefeedback.Key)
	route.runtime, _ = cordis.Get(root, llm.Key)
	if route.sessions == nil || route.persistence == nil || route.feedback == nil || route.runtime == nil {
		t.Fatalf("composed services missing: %v %v %v %v", route.sessions, route.persistence, route.feedback, route.runtime)
	}
	route.server = server
	return route
}

// request runs one Messages call of the session's current transcript and
// returns its terminal chunk (DSH's `request()` helper).
func (r *feedbackRoute) request(t *testing.T, s *session.Session) llm.StreamChunk {
	t.Helper()
	messages, err := s.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	var last llm.StreamChunk
	for chunk, err := range r.runtime.Stream(&llm.GenerateOptions{
		Provider: "deepseek-official", Model: "deepseek-v4-flash", SessionID: string(s.ID()), Messages: messages,
	}) {
		if err != nil {
			t.Fatal(err)
		}
		last = chunk
	}
	return last
}

// uploaded returns the `dsh_session_log` field of one recorded request.
func uploaded(t *testing.T, record llmmockserver.RequestRecord) map[string]any {
	t.Helper()
	body, ok := record.Body.(map[string]any)
	if !ok {
		t.Fatalf("request body = %#v", record.Body)
	}
	value, ok := body["dsh_session_log"].(map[string]any)
	if !ok {
		t.Fatalf("dsh_session_log = %#v (body keys %v)", body["dsh_session_log"], keysOf(body))
	}
	return value
}

func keysOf(value map[string]any) []string {
	keys := make([]string, 0, len(value))
	for key := range value {
		keys = append(keys, key)
	}
	return keys
}

func numValue(value any) float64 {
	number, _ := value.(float64)
	return number
}

// eventsOf returns the upload's events as lossless JSON trees.
func eventsOf(t *testing.T, upload map[string]any) []any {
	t.Helper()
	events, _ := upload["events"].([]any)
	return events
}

// eventTypes returns the ordered `type` members of the uploaded events.
func eventTypes(t *testing.T, events []any) []string {
	t.Helper()
	types := make([]string, 0, len(events))
	for _, event := range events {
		object, ok := event.(map[string]any)
		if !ok {
			t.Fatalf("event = %#v", event)
		}
		types = append(types, fmt.Sprint(object["type"]))
	}
	return types
}

// appendFeedbackTurn appends DSH's scripted first turn and returns the
// derived transcript and the assistant message id.
func appendFeedbackTurn(t *testing.T, s *session.Session) ([]llm.Message, llm.MessageID) {
	t.Helper()
	user := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Question")}, llm.MessageSource{Kind: llm.SourceUser})
	assistant := llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("Answer")},
		llm.AssistantProviderMetadata{Provider: "deepseek-official", Model: "deepseek-v4-flash"})
	for _, step := range []struct {
		eventType string
		data      any
		intent    *session.SurfaceIntent
	}{
		{session.EventTurnStart, session.TurnStartData{Turn: 1}, nil},
		{session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil},
		{session.EventUserMessage, user, &session.SurfaceIntent{SurfaceOp: session.AppendOp}},
		{session.EventAssistantMessage, map[string]any{"message": assistant, "stream": []any{}, "turn": 1, "step": 1}, &session.SurfaceIntent{SurfaceOp: session.AppendOp}},
		{session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil},
		{session.EventTurnEnd, map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil},
	} {
		if _, err := s.Append(step.eventType, step.data, step.intent); err != nil {
			t.Fatal(err)
		}
	}
	messages, err := s.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	return messages, assistant.ID
}

func strPtr(value string) *string { return &value }

// TestUploadsFreeformFeedbackAndMessageEditsThroughTheRoute ports "uploads
// freeform feedback and message put/edit/delete through the unchanged
// provider route".
func TestUploadsFreeformFeedbackAndMessageEditsThroughTheRoute(t *testing.T) {
	route := bootFeedbackRoute(t, llmmockserver.Options{Sequence: []string{"invalid_request", "success", "success"}},
		map[string]any{"enabled": true})
	root := route.root
	c := context.Background()
	s, err := route.sessions.Create(root, "feedback-upload", nil)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := route.persistence.Create(c, s.Header(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = handle.Close() }()

	messages, assistantID := appendFeedbackTurn(t, s)
	if err := commandfeedback.RecordFeedback(s, commandfeedback.FeedbackRecord{Text: strPtr("  The session needs a clearer explanation.  ")}); err != nil {
		t.Fatal(err)
	}
	created, err := route.feedback.Put(messagefeedback.MessageFeedbackPutRequest{
		SessionID: s.ID(), MessageID: assistantID, Rating: messagefeedback.RatingNegative,
		Note: strPtr("Explain the result."), IfVersion: nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !created.OK {
		t.Fatalf("put rejected: %+v", created.Error)
	}
	initialPrefix := s.SnapshotEvents(0, s.Seq())

	if last := route.request(t, s); last.Type != llm.ChunkFinish || last.Reason.Kind != llm.FinishError {
		t.Fatalf("first request = %+v", last)
	}
	if accepted, err := AcceptedThrough(s); err != nil || accepted != -1 {
		t.Fatalf("accepted after failure = %v %v", accepted, err)
	}
	if last := route.request(t, s); last.Type != llm.ChunkFinish || last.Reason.Kind != llm.FinishStop {
		t.Fatalf("second request = %+v", last)
	}
	records := route.server.Requests()
	if len(records) != 2 {
		t.Fatalf("requests = %d", len(records))
	}
	first := uploaded(t, records[0])
	retry := uploaded(t, records[1])
	if !reflect.DeepEqual(first, retry) {
		t.Fatalf("retry upload differs:\nfirst %#v\nretry %#v", first, retry)
	}
	wantPrefix := normalizeJSON(t, initialPrefix)
	if !reflect.DeepEqual(eventsOf(t, first), wantPrefix) {
		t.Fatalf("events = %#v\nwant %#v", eventsOf(t, first), wantPrefix)
	}
	events := eventsOf(t, first)
	if len(events) < 2 {
		t.Fatalf("events = %d", len(events))
	}
	tail := events[len(events)-2:]
	record := tail[0].(map[string]any)
	if record["type"] != commandfeedback.EventRecord {
		t.Fatalf("tail[0] = %#v", record)
	}
	recordData := record["data"].(map[string]any)
	if recordData["text"] != "The session needs a clearer explanation." {
		t.Fatalf("feedback text = %#v", recordData["text"])
	}
	put := tail[1].(map[string]any)
	if put["type"] != messagefeedback.EventMessagePut {
		t.Fatalf("tail[1] = %#v", put)
	}
	putData := put["data"].(map[string]any)
	if putData["sessionId"] != "feedback-upload" {
		t.Fatalf("put sessionId = %#v", putData["sessionId"])
	}
	if !reflect.DeepEqual(normalizeJSON(t, *created.Value), putData["item"]) {
		t.Fatalf("put item = %#v\nwant %#v", putData["item"], created.Value)
	}
	acceptedFirst := numValue(first["throughSeq"])
	if accepted, err := AcceptedThrough(s); err != nil || float64(accepted) != acceptedFirst {
		t.Fatalf("accepted = %v %v, want %v", accepted, err, acceptedFirst)
	}

	edited, err := route.feedback.Put(messagefeedback.MessageFeedbackPutRequest{
		SessionID: s.ID(), MessageID: assistantID, Rating: messagefeedback.RatingPositive,
		Note: strPtr("The explanation is clear now."), IfVersion: &created.Value.Version,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !edited.OK {
		t.Fatalf("edit rejected: %+v", edited.Error)
	}
	deleted, err := route.feedback.Delete(messagefeedback.MessageFeedbackDeleteRequest{
		SessionID: s.ID(), MessageID: assistantID, IfVersion: edited.Value.Version,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !deleted.OK || deleted.Value == nil || !deleted.Value.Absent {
		t.Fatalf("delete = %+v", deleted)
	}
	if last := route.request(t, s); last.Type != llm.ChunkFinish || last.Reason.Kind != llm.FinishStop {
		t.Fatalf("third request = %+v", last)
	}
	records = route.server.Requests()
	if len(records) != 3 {
		t.Fatalf("requests = %d", len(records))
	}
	suffix := uploaded(t, records[2])
	if numValue(suffix["afterSeq"]) != acceptedFirst {
		t.Fatalf("suffix afterSeq = %v, want %v", suffix["afterSeq"], acceptedFirst)
	}
	suffixEvents := eventsOf(t, suffix)
	suffixTypes := eventTypes(t, suffixEvents)
	wantTypes := []string{EventDeliveryAccepted, messagefeedback.EventMessagePut, messagefeedback.EventMessageDelete}
	if !reflect.DeepEqual(suffixTypes, wantTypes) {
		t.Fatalf("suffix types = %v", suffixTypes)
	}
	suffixPut := suffixEvents[1].(map[string]any)["data"].(map[string]any)
	if !reflect.DeepEqual(normalizeJSON(t, *edited.Value), suffixPut["item"]) {
		t.Fatalf("suffix put item = %#v", suffixPut["item"])
	}
	suffixDelete := suffixEvents[2].(map[string]any)["data"].(map[string]any)
	if suffixDelete["messageId"] != string(assistantID) {
		t.Fatalf("suffix delete = %#v", suffixDelete)
	}
	for _, event := range suffixEvents {
		object := event.(map[string]any)
		if numValue(object["seq"]) <= acceptedFirst {
			t.Fatalf("suffix event seq %v <= %v", object["seq"], acceptedFirst)
		}
	}
	if accepted, err := AcceptedThrough(s); err != nil || float64(accepted) != numValue(suffix["throughSeq"]) {
		t.Fatalf("accepted = %v %v, want %v", accepted, err, suffix["throughSeq"])
	}
	derived, err := s.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(normalizeJSON(t, derived), normalizeJSON(t, messages)) {
		t.Fatalf("derived messages changed: %#v", derived)
	}
	listed, err := route.feedback.List(messagefeedback.MessageFeedbackListRequest{SessionID: s.ID()})
	if err != nil {
		t.Fatal(err)
	}
	if !listed.OK || listed.Value == nil || len(listed.Value.Items) != 0 {
		t.Fatalf("list = %+v", listed)
	}
	for _, record := range route.server.Requests() {
		if record.Path != "/v1/messages" {
			t.Fatalf("path = %q", record.Path)
		}
		body := record.Body.(map[string]any)
		if _, ok := body["dsh_feedback"]; ok {
			t.Fatal("dsh_feedback reached the wire")
		}
		wantMessages := []any{
			map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "Question"}}},
			map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Answer"}}},
		}
		if body["model"] != "deepseek-v4-flash" || !reflect.DeepEqual(body["messages"], wantMessages) {
			t.Fatalf("wire body = %#v", body)
		}
	}
	if _, err := route.sessions.Flush(c, s); err != nil {
		t.Fatal(err)
	}
	stored, err := handle.Read(c, 0, persistence.ReadAll)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(normalizeJSON(t, stored.Events), normalizeJSON(t, s.SnapshotEvents(0, s.Seq()))) {
		t.Fatal("persisted log differs from the live log")
	}
	if strings.Contains(strings.Join(route.logs.snapshot(), "\n"), "session-log-deepseek") {
		t.Fatalf("warnings: %v", route.logs.snapshot())
	}
}

// TestDrainsALogAboveMaxBytesAcrossConsecutiveRoutedRequests ports "drains a
// Session log above the configured maxBytes across consecutive routed
// requests".
func TestDrainsALogAboveMaxBytesAcrossConsecutiveRoutedRequests(t *testing.T) {
	const maxBytes = 4096
	route := bootFeedbackRoute(t, llmmockserver.Options{Sequence: []string{"success"}, RepeatLast: true},
		map[string]any{"enabled": true, "maxBytes": float64(maxBytes)})
	root := route.root
	c := context.Background()
	s, err := route.sessions.Create(root, "bounded-upload", nil)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := route.persistence.Create(c, s.Header(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = handle.Close() }()
	if _, err := s.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil); err != nil {
		t.Fatal(err)
	}
	for _, letter := range []string{"a", "b", "c"} {
		text := strings.Repeat(letter, 1500)
		message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})
		if _, err := s.Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
			t.Fatal(err)
		}
	}
	backlog := normalizeJSON(t, s.SnapshotEvents(0, s.Seq())).([]any)
	for request := 0; request < 6; request++ {
		accepted, err := AcceptedThrough(s)
		if err != nil {
			t.Fatal(err)
		}
		if float64(accepted) >= float64(len(backlog)-1) {
			break
		}
		if last := route.request(t, s); last.Type != llm.ChunkFinish || last.Reason.Kind != llm.FinishStop {
			t.Fatalf("request %d = %+v", request, last)
		}
	}
	records := route.server.Requests()
	uploads := make([]map[string]any, len(records))
	for i, record := range records {
		uploads[i] = uploaded(t, record)
	}
	if len(uploads) <= 1 {
		t.Fatalf("uploads = %d", len(uploads))
	}
	wantAfter := []float64{-1}
	for _, upload := range uploads[:len(uploads)-1] {
		wantAfter = append(wantAfter, numValue(upload["throughSeq"]))
	}
	for i, upload := range uploads {
		if numValue(upload["afterSeq"]) != wantAfter[i] {
			t.Fatalf("upload %d afterSeq = %v, want %v", i, upload["afterSeq"], wantAfter[i])
		}
	}
	for _, upload := range uploads {
		encoded, err := json.Marshal(upload)
		if err != nil {
			t.Fatal(err)
		}
		if len(encoded) > maxBytes {
			t.Fatalf("upload is %d bytes > %d", len(encoded), maxBytes)
		}
	}
	drained := []any{}
	for _, upload := range uploads {
		for _, event := range eventsOf(t, upload) {
			if event.(map[string]any)["type"] == EventDeliveryAccepted {
				continue
			}
			drained = append(drained, event)
		}
	}
	if !reflect.DeepEqual(drained, backlog) {
		t.Fatalf("drained %d events, want %d", len(drained), len(backlog))
	}
}

// TestChangesAPIUploadOnTheNextRequestWithoutReplacingTheFiber ports "changes
// API log upload on the next request without replacing the plugin fiber".
func TestChangesAPIUploadOnTheNextRequestWithoutReplacingTheFiber(t *testing.T) {
	route := bootFeedbackRoute(t, llmmockserver.Options{Sequence: []string{"success"}, RepeatLast: true},
		map[string]any{"enabled": true})
	root := route.root
	s, err := route.sessions.Create(root, "live-upload-setting", nil)
	if err != nil {
		t.Fatal(err)
	}
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Hello")}, llm.MessageSource{Kind: llm.SourceUser})
	if _, err := s.Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	entry := route.sessionLog
	fiberID := entry.Fiber().ID()
	if last := route.request(t, s); last.Type != llm.ChunkFinish || last.Reason.Kind != llm.FinishStop {
		t.Fatalf("first request = %+v", last)
	}
	accepted, err := AcceptedThrough(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := route.loader.EntryTree.Update(entry.ID(), loader.EntryOptions{"config": map[string]any{"enabled": false}}); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	if entry.Fiber().ID() != fiberID {
		t.Fatalf("the plugin fiber was replaced by a config-only update: %d -> %d", fiberID, entry.Fiber().ID())
	}
	if err := commandfeedback.RecordFeedback(s, commandfeedback.FeedbackRecord{Text: strPtr("Recorded while API upload is off")}); err != nil {
		t.Fatal(err)
	}
	if last := route.request(t, s); last.Type != llm.ChunkFinish || last.Reason.Kind != llm.FinishStop {
		t.Fatalf("second request = %+v", last)
	}
	records := route.server.Requests()
	if len(records) != 2 {
		t.Fatalf("requests = %d", len(records))
	}
	if body, ok := records[1].Body.(map[string]any); !ok {
		t.Fatal("body missing")
	} else if _, ok := body["dsh_session_log"]; ok {
		t.Fatal("disabled upload still reached the wire")
	}
	if again, err := AcceptedThrough(s); err != nil || again != accepted {
		t.Fatalf("accepted = %v %v, want %v", again, err, accepted)
	}
	if err := route.loader.EntryTree.Update(entry.ID(), loader.EntryOptions{"config": map[string]any{"enabled": true}}); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	if entry.Fiber().ID() != fiberID {
		t.Fatalf("the plugin fiber was replaced by a config-only update: %d -> %d", fiberID, entry.Fiber().ID())
	}
	if last := route.request(t, s); last.Type != llm.ChunkFinish || last.Reason.Kind != llm.FinishStop {
		t.Fatalf("third request = %+v", last)
	}
	records = route.server.Requests()
	if len(records) != 3 {
		t.Fatalf("requests = %d", len(records))
	}
	resumed := uploaded(t, records[2])
	if numValue(resumed["afterSeq"]) != float64(accepted) {
		t.Fatalf("resumed afterSeq = %v, want %v", resumed["afterSeq"], accepted)
	}
	found := false
	for _, event := range eventsOf(t, resumed) {
		if event.(map[string]any)["type"] == commandfeedback.EventRecord {
			found = true
		}
	}
	if !found {
		t.Fatal("resumed upload misses the feedback/record event")
	}
}

// normalizeJSON returns the value as a lossless JSON tree (numbers as
// float64), the shape the mock server records.
func normalizeJSON(t *testing.T, value any) any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}
