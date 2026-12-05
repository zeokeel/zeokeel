// Port of DSH packages/feedback/command-feedback/tests/command-feedback.spec.ts
// (and the registration case of tests/loader-composition.spec.ts), plus a
// Gateway end-to-end test of `sessionFeedback/record`.

package commandfeedback

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

const userID = "01234567-89ab-4cde-8f01-23456789abcd"

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

type harness struct {
	root    cordis.Context
	agent   *agenttest.Stub
	session *session.Session
	fiber   *cordis.Fiber
	runtime *commands.CommandRuntime
	idCalls int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := &harness{root: root}
	previous := anonymousUserID
	anonymousUserID = func() string { h.idCalls++; return userID }
	t.Cleanup(func() { anonymousUserID = previous })
	must(root.Plugin(&commands.Plugin{}, nil))
	must(root.Plugin(sessionprojection.Plugin{}, nil))
	must(root.Plugin(&coreagent.Plugin{}, nil))
	must(root.Plugin(session.Plugin{}, nil))
	h.fiber = must(root.Plugin(&Plugin{}, nil))
	if h.fiber.State() != cordis.Active {
		t.Fatal(h.fiber.Error())
	}
	sessions, _ := root.Get(session.Key)
	h.session = must(sessions.Create(root, "command-feedback", nil))
	h.agent = agenttest.WithSession(root, h.session)
	agents, _ := root.Get(coreagent.Key)
	must(agents.Register(root, h.agent))
	h.runtime, _ = root.Get(commands.Key)
	return h
}

func (h *harness) run(suffix string) commands.CommandResult {
	return must(h.runtime.Execute(context.Background(), h.agent, "/feedback"+suffix, nil)).Result
}

func (h *harness) types() []string {
	var out []string
	for _, event := range h.session.SnapshotEvents(0, -1) {
		out = append(out, event.Type)
	}
	return out
}

func (h *harness) records() []string {
	var out []string
	for _, event := range h.session.SnapshotEvents(0, -1) {
		if event.Type == EventRecord {
			out = append(out, string(must(sf.MarshalJS(event.Data))))
		}
	}
	return out
}

func text(r commands.CommandResult) string { return r.Kind + ":" + *r.Text }

func TestRegistersOneGlobalCommandAndDisposesIt(t *testing.T) {
	h := newHarness(t)
	found := false
	for _, descriptor := range h.runtime.List(h.agent) {
		if descriptor.Name == "feedback" {
			found = true
			if !reflect.DeepEqual(descriptor, commands.CommandDescriptor{
				DefinitionID: "@deepseek-ai/dsh-command-feedback", Name: "feedback",
				Description: "Record feedback about this session", Input: &commands.CommandInputDescriptor{Hint: "<text>"},
			}) {
				t.Fatalf("%#v", descriptor)
			}
		}
	}
	definition, ok := h.runtime.Find(h.agent, "feedback")
	if !found || !ok || definition.RecordInput == nil || *definition.RecordInput {
		t.Fatal("feedback not registered with recordInput false")
	}
	if _, ok := h.root.Get(Key); !ok {
		t.Fatal("sessionFeedback not provided")
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.runtime.Find(h.agent, "feedback"); ok {
		t.Fatal("command survives dispose")
	}
	if _, ok := h.root.Get(Key); ok {
		t.Fatal("sessionFeedback survives dispose")
	}
}

func TestRecordRemote(t *testing.T) {
	h := newHarness(t)
	service, _ := h.root.Get(Key)
	text, category := "  the diff view is unreadable ", FeedbackCategory("product-interaction")
	result := must(service.Record(SessionFeedbackRecordRequest{SessionID: h.session.ID(), Text: &text, Category: &category}))
	if string(must(json.Marshal(result))) != `{"ok":true,"value":{"recorded":true}}` {
		t.Fatal(result)
	}
	must(service.Record(SessionFeedbackRecordRequest{SessionID: h.session.ID()}))
	if !reflect.DeepEqual(h.types(), []string{EventRecord, EventRecord}) ||
		!reflect.DeepEqual(h.records(), []string{`{"text":"the diff view is unreadable","category":"product-interaction"}`, `{}`}) {
		t.Fatal(h.records())
	}
	if h.idCalls != 0 {
		t.Fatal("anonymous id read")
	}
	missing := must(service.Record(SessionFeedbackRecordRequest{SessionID: "no-such-session"}))
	if string(must(json.Marshal(missing))) != `{"ok":false,"error":{"code":"session-not-found","sessionId":"no-such-session"}}` {
		t.Fatal(missing)
	}
}

func TestCommandAcknowledgesAndRecordsOnce(t *testing.T) {
	h := newHarness(t)
	want := "success:Feedback recorded for session command-feedback\nAnonymous user: " + userID + "."
	if got := text(h.run(" the diff view is unreadable")); got != want {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(h.records(), []string{`{"text":"the diff view is unreadable"}`}) {
		t.Fatal(h.records())
	}
	if !reflect.DeepEqual(h.types(), []string{"command/run", EventRecord, "command/done"}) {
		t.Fatal(h.types())
	}
	log := string(must(json.Marshal(h.session.SnapshotEvents(0, -1))))
	if strings.Count(log, "the diff view is unreadable") != 1 {
		t.Fatal(log)
	}
	for _, event := range h.session.SnapshotEvents(0, -1) {
		if event.SurfaceOp != nil {
			t.Fatal("surface event")
		}
	}
	if len(h.session.Surface().Nodes()) != 0 {
		t.Fatal("surface not empty")
	}
}

func TestProducerAndTaxonomy(t *testing.T) {
	h := newHarness(t)
	outside, blank, category := "  recorded outside a command  ", " \n\t ", FeedbackCategory("service-stability")
	if err := RecordFeedback(h.session, FeedbackRecord{Text: &outside}); err != nil {
		t.Fatal(err)
	}
	if err := RecordFeedback(h.session, FeedbackRecord{Text: &blank, Category: &category}); err != nil {
		t.Fatal(err)
	}
	if err := RecordFeedback(h.session, FeedbackRecord{}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(h.records(), []string{`{"text":"recorded outside a command"}`, `{"category":"service-stability"}`, `{}`}) {
		t.Fatal(h.records())
	}
	if !reflect.DeepEqual(FEEDBACK_CATEGORIES, []FeedbackCategory{"task-result", "instruction-following", "product-interaction",
		"service-stability", "resource-cost", "security-privacy-permission", "other"}) {
		t.Fatal(FEEDBACK_CATEGORIES)
	}
}

func TestNormalizesAndKeepsEntries(t *testing.T) {
	h := newHarness(t)
	h.run(" /plan felt SLOW\n\ttwice today ")
	h.run(" first")
	h.run(" second")
	if !reflect.DeepEqual(h.records(), []string{`{"text":"/plan felt SLOW\n\ttwice today"}`, `{"text":"first"}`, `{"text":"second"}`}) {
		t.Fatal(h.records())
	}
}

func TestRejectsEmptyInput(t *testing.T) {
	h := newHarness(t)
	want := "error:Feedback text is required. Usage: /feedback <text>"
	if got := text(h.run("")); got != want {
		t.Fatal(got)
	}
	if got := text(h.run("   \n\t ")); got != want {
		t.Fatal(got)
	}
	if h.idCalls != 0 || len(h.records()) != 0 {
		t.Fatal(h.idCalls, h.records())
	}
	for _, event := range h.session.SnapshotEvents(0, -1) {
		if event.Type == "command/run" && strings.Contains(string(must(sf.MarshalJS(event.Data))), `"args"`) {
			t.Fatal("args recorded")
		}
	}
}

func TestCancelledDispatchRecordsNothing(t *testing.T) {
	h := newHarness(t)
	signal, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("user cancelled the command"))
	if _, err := h.runtime.Execute(signal, h.agent, "/feedback too late", nil); err == nil || !strings.Contains(err.Error(), "user cancelled the command") {
		t.Fatal(err)
	}
	if len(h.types()) != 0 {
		t.Fatal(h.types())
	}
}

func TestRecordEndToEnd(t *testing.T) {
	host := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: &commands.Plugin{}},
		gatewaytest.Step{Plugin: &Plugin{}},
	)
	sessions, _ := host.Root.Get(session.Key)
	s := must(sessions.Create(host.Root, "e2e-feedback", nil))
	status, body := host.Call(t, "sessionFeedback/record", `{"request":{"sessionId":"e2e-feedback","text":" slow ","category":"resource-cost"}}`)
	if status != 200 || body != gatewaytest.Value(`{"ok":true,"value":{"recorded":true}}`) {
		t.Fatalf("%d %s", status, body)
	}
	if got := string(must(sf.MarshalJS(s.SnapshotEvents(0, -1)[0].Data))); got != `{"text":"slow","category":"resource-cost"}` {
		t.Fatal(got)
	}
	_, body = host.Call(t, "sessionFeedback/record", `{"request":{"sessionId":"missing"}}`)
	if body != gatewaytest.Value(`{"ok":false,"error":{"code":"session-not-found","sessionId":"missing"}}`) {
		t.Fatal(body)
	}
	_, body = host.Call(t, "sessionFeedback/record", `{"request":{"sessionId":"e2e-feedback","category":"bogus"}}`)
	if !strings.Contains(body, `"ok":false`) || len(s.SnapshotEvents(0, -1)) != 1 {
		t.Fatal(body)
	}
}
