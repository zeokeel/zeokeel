// Port of DSH packages/feedback/message-feedback/tests/loader-composition.spec.ts
// over the real session-persistence-jsonl backend (composed directly; the
// YAML Include composition has no Go counterpart).

package messagefeedback

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
)

func composeJSONL(t *testing.T, root string) cordis.Context {
	t.Helper()
	ctx := cordis.Root()
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{session.Plugin{}, nil},
		{jsonl.Plugin{}, map[string]any{"root": filepath.Join(root, "sessions"), "compression": "none"}},
		{&Plugin{}, map[string]any{"maxNoteBytes": float64(32)}},
	} {
		fiber, err := ctx.Plugin(step.plugin, step.config)
		if err != nil || fiber.State() != cordis.Active {
			t.Fatalf("%s: %v %v", step.plugin.Name(), err, fiber.Error())
		}
	}
	return ctx
}

func TestPersistsCanonicalFeedbackAcrossLiveAndColdOperations(t *testing.T) {
	root := t.TempDir()
	c := context.Background()
	first := composeJSONL(t, root)
	service, _ := first.Get(Key)
	sessions, _ := first.Get(session.Key)
	persistence, _ := first.Get(sessionpersistence.Key)

	unowned := must(sessions.Create(first, "unowned-feedback", nil))
	unownedFixture := appendMessageFixture(unowned)
	request := MessageFeedbackPutRequest{SessionID: unowned.ID(), MessageID: unownedFixture.assistantMessageIDs[0], Rating: RatingPositive}
	// A mounted JSONL listener alone does not persist Sessions without a write handle.
	if _, err := service.Put(request); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatal(err)
	}
	if snapshot := must(persistence.Stat(c, unowned.ID())); snapshot != nil {
		t.Fatal("unowned session persisted")
	}
	unownedItems := must(service.List(MessageFeedbackListRequest{SessionID: unowned.ID()}))
	request.IfVersion = &unownedItems.Value.Items[0].Version
	if _, err := service.Put(request); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatal(err)
	}

	live := must(sessions.Create(first, "loader-feedback", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: root}}))
	writeHandle := must(persistence.Create(c, live.Header(), nil))
	fixture := appendMessageFixture(live)
	note := "survives restart"
	put := must(service.Put(MessageFeedbackPutRequest{SessionID: live.ID(), MessageID: fixture.assistantMessageIDs[0], Rating: RatingPositive, Note: &note}))
	if !put.OK {
		t.Fatal(put.Error.Code)
	}
	readHandle := must(persistence.Open(c, live.ID(), sessionpersistence.AccessRead))
	durable := must(readHandle.Read(c, 0, sessionpersistence.ReadAll)).Events
	_ = readHandle.Close()
	found := false
	for _, event := range durable {
		if message := session.DeriveEventMessage(event, nil); event.Type == session.EventAssistantMessage && message != nil && message.ID == fixture.assistantMessageIDs[0] {
			found = true
		}
	}
	if !found {
		t.Fatal("target not durable")
	}
	_ = writeHandle.Close()
	_ = first.DisposeAll()

	second := composeJSONL(t, root)
	t.Cleanup(func() { _ = second.DisposeAll() })
	service, _ = second.Get(Key)
	sessions, _ = second.Get(session.Key)
	persistence, _ = second.Get(sessionpersistence.Key)
	expectJSON(t, must(service.List(MessageFeedbackListRequest{SessionID: live.ID()})), `{"ok":true,"value":{"items":[`+jsonOf(put.Value)+`]}}`)
	coldNote := "cold edit"
	edited := must(service.Put(MessageFeedbackPutRequest{SessionID: live.ID(), MessageID: fixture.assistantMessageIDs[0], Rating: RatingNegative, Note: &coldNote, IfVersion: &put.Value.Version}))
	if !edited.OK {
		t.Fatal(edited.Error.Code)
	}
	must(service.Delete(MessageFeedbackDeleteRequest{SessionID: live.ID(), MessageID: edited.Value.MessageID, IfVersion: edited.Value.Version}))
	coldHandle := must(persistence.Open(c, live.ID(), sessionpersistence.AccessRead))
	defer coldHandle.Close()
	cold := must(coldHandle.Read(c, 0, sessionpersistence.ReadAll)).Events
	if jsonOf(cold[:len(durable)]) != jsonOf(durable) {
		t.Fatal("durable prefix changed")
	}
	var tail []string
	for _, event := range cold[len(durable):] {
		tail = append(tail, event.Type)
	}
	if !reflect.DeepEqual(tail, []string{EventMessagePut, EventMessageDelete}) {
		t.Fatal(tail)
	}
	if _, ok := sessions.Get(live.ID()); ok {
		t.Fatal("cold operations published a live session")
	}
}
