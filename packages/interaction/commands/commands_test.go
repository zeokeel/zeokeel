// Port of DSH packages/interaction/commands/tests/commands.spec.ts.

package commands

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func command(name string, text ...string) CommandDefinition {
	out := "ran:" + name
	if len(text) > 0 {
		out = text[0]
	}
	return CommandDefinition{
		Name:        name,
		Description: "command " + name,
		Handler:     func(CommandInvocation) (CommandResult, error) { return Success(out), nil },
	}
}

type harness struct {
	t        *testing.T
	root     cordis.Context
	commands *CommandRuntime
	sessions *session.SessionStore
}

func mount(t *testing.T) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, plugin := range []cordis.Plugin{session.Plugin{}, &Plugin{}} {
		fiber, err := root.Plugin(plugin, nil)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	runtime, _ := root.Get(Key)
	store, _ := root.Get(session.Key)
	return &harness{t: t, root: root, commands: runtime, sessions: store}
}

// mintAgentScope mints a scope whose key is a live agent over a real
// session (the executor logs lifecycle events on it).
func (h *harness) mintAgentScope(name string) (*scope.Scope, *agenttest.Stub) {
	h.t.Helper()
	s, err := h.sessions.Create(h.root, session.SessionID(name), nil)
	if err != nil {
		h.t.Fatal(err)
	}
	agent := agenttest.WithSession(h.root, s)
	sc, err := scope.CreateScope(h.root, agent, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	return sc, agent
}

func (h *harness) register(owner cordis.Context, definition CommandDefinition) *cordis.Disposer {
	h.t.Helper()
	disposer, err := h.commands.Register(owner, definition)
	if err != nil {
		h.t.Fatal(err)
	}
	return disposer
}

func (h *harness) exec(agent coreagent.Agent, line string) *CommandExecution {
	h.t.Helper()
	execution, err := h.commands.Execute(context.Background(), agent, line, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	return execution
}

type lifecycleEvent struct {
	Type string
	Data map[string]any
}

func lifecycleOf(agent coreagent.Agent) []lifecycleEvent {
	var out []lifecycleEvent
	for _, event := range agent.Session().Events() {
		if event.Type != EventCommandRun && event.Type != EventCommandDone {
			continue
		}
		data, _ := session.DecodeData[map[string]any](event)
		out = append(out, lifecycleEvent{event.Type, data})
	}
	return out
}

func eventTypes(s *session.Session) []string {
	var out []string
	for _, event := range s.Events() {
		out = append(out, event.Type)
	}
	return out
}

func mustJSON(t *testing.T, value any, want string) {
	t.Helper()
	var buf strings.Builder
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		t.Fatal(err)
	}
	data := strings.TrimSuffix(buf.String(), "\n")
	if data != want {
		t.Fatalf("\n got %s\nwant %s", data, want)
	}
}

func wantErr(t *testing.T, err error, pattern string) {
	t.Helper()
	if err == nil || !regexp.MustCompile(pattern).MatchString(err.Error()) {
		t.Fatalf("error %v, want /%s/", err, pattern)
	}
}

func TestParseCommand(t *testing.T) {
	for line, want := range map[string]ParsedCommand{
		"/goal":                   {"goal", ""},
		"/goal create the thing":  {"goal", " create the thing"},
		"/goal\ncreate the thing": {"goal", "\ncreate the thing"},
		"/goal_name-2\t x ":       {"goal_name-2", "\t x "},
	} {
		got, ok := ParseCommand(line)
		if !ok || got != want {
			t.Fatalf("%q: %+v %v", line, got, ok)
		}
	}
	for _, line := range []string{"goal", " /goal", "/", "/Goal", "/goal/path", "/goal🔥"} {
		if _, ok := ParseCommand(line); ok {
			t.Fatalf("%q parsed", line)
		}
	}
}

func TestListsImmutableGlobalDescriptorsWithInputMetadata(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	h.register(h.root, CommandDefinition{
		DefinitionID: "example/inspect", Name: "inspect", Description: "Inspect state",
		Input:   &CommandInputDescriptor{Hint: "<target>"},
		Handler: func(CommandInvocation) (CommandResult, error) { return SuccessSilent(), nil },
	})
	listed := h.commands.List(agent)
	mustJSON(t, listed, `[{"definitionId":"example/inspect","name":"inspect","description":"Inspect state","input":{"hint":"<target>"}}]`)
	listed[0].Input.Hint = "mutated"
	mustJSON(t, h.commands.List(agent)[0].Input, `{"hint":"<target>"}`)
	if found, ok := h.commands.Find(agent, "inspect"); !ok || found.Name != "inspect" || found.DefinitionID != "example/inspect" {
		t.Fatal(found)
	}
	if _, ok := h.commands.Find(agent, "missing"); ok {
		t.Fatal("missing found")
	}
}

func TestSortsDistinctEffectiveCommandNames(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	for _, name := range []string{"zeta", "alpha", "middle"} {
		h.register(h.root, command(name))
	}
	var names []string
	for _, d := range h.commands.List(agent) {
		names = append(names, d.Name)
	}
	if strings.Join(names, ",") != "alpha,middle,zeta" {
		t.Fatal(names)
	}
}

func TestUsesAgentScopedShadowsAndRemovesThemWithTheirScope(t *testing.T) {
	h := mount(t)
	sc, agent := h.mintAgentScope("a")
	other := agenttest.New(h.root, "other", "")
	shared := command("shared", "global")
	shared.DefinitionID = "example/shared"
	h.register(h.root, shared)
	h.register(sc.Ctx, command("shared", "scoped"))

	mustJSON(t, h.commands.List(agent), `[{"name":"shared","description":"command shared"}]`)
	mustJSON(t, h.commands.List(other), `[{"definitionId":"example/shared","name":"shared","description":"command shared"}]`)
	mustJSON(t, h.exec(agent, "/shared").Result, `{"kind":"success","text":"scoped"}`)

	if err := sc.Dispose(); err != nil {
		t.Fatal(err)
	}
	if h.commands.List(agent)[0].DefinitionID != "example/shared" {
		t.Fatal(h.commands.List(agent))
	}
	if *h.exec(agent, "/shared").Result.Text != "global" {
		t.Fatal("not global")
	}
}

type contributor struct{ definition CommandDefinition }

func (contributor) Name() string     { return "contributor" }
func (contributor) Inject() []string { return []string{ServiceName} }
func (p contributor) Activate(ctx cordis.Context, _ cordis.Value) error {
	runtime, _ := ctx.Get(Key)
	_, err := runtime.Register(ctx, p.definition)
	return err
}

func TestRemovesARegistrationWhenItsContributingPluginFiberIsDisposed(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	fiber, err := h.root.Plugin(contributor{command("temporary")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := h.commands.Find(agent, "temporary"); !ok {
		t.Fatal("not registered")
	}
	_ = fiber.Dispose()
	if _, ok := h.commands.Find(agent, "temporary"); ok {
		t.Fatal("still registered")
	}
}

func TestRejectsDuplicatesWithinOneLayerWhileAllowingAScopedShadow(t *testing.T) {
	h := mount(t)
	sc, _ := h.mintAgentScope("a")
	h.register(h.root, command("same"))
	_, err := h.commands.Register(h.root, command("same"))
	wantErr(t, err, `agent\.ctx`)
	h.register(sc.Ctx, command("same"))
	_, err = h.commands.Register(sc.Ctx, command("same"))
	wantErr(t, err, `already registered in this scope`)
}

func TestNotifiesOnRegistrationAndDisposalWhileContainingBrokenObservers(t *testing.T) {
	h := mount(t)
	var mu sync.Mutex
	changed := 0
	if _, err := h.root.On(EventChange, func([]cordis.Value) cordis.EventResult {
		mu.Lock()
		changed++
		mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	dispose := h.register(h.root, command("live"))
	dispose.Dispose()
	dispose.Dispose()
	if changed != 2 {
		t.Fatal(changed)
	}
	if _, err := h.root.On(EventChange, func([]cordis.Value) cordis.EventResult { panic(errors.New("observer threw")) }); err != nil {
		t.Fatal(err)
	}
	after := 0
	if _, err := h.root.On(EventChange, func([]cordis.Value) cordis.EventResult { after++; return cordis.Continue() }); err != nil {
		t.Fatal(err)
	}
	remove := h.register(h.root, command("contained"))
	_, agent := h.mintAgentScope("a")
	if _, ok := h.commands.Find(agent, "contained"); !ok || after != 1 {
		t.Fatal(ok, after)
	}
	remove.Dispose()
	if _, ok := h.commands.Find(agent, "contained"); ok || after != 2 {
		t.Fatal(ok, after)
	}
}

func TestPassesExactInvocationContextAndDetachesValidHandlerResults(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	var seen []CommandInvocation
	h.register(h.root, CommandDefinition{Name: "run", Description: "Run it", Handler: func(inv CommandInvocation) (CommandResult, error) {
		seen = append(seen, inv)
		return Success("ok"), nil
	}})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	execution, err := h.commands.Execute(signal, agent, "/run  untouched ", nil)
	if err != nil {
		t.Fatal(err)
	}
	mustJSON(t, execution.Result, `{"kind":"success","text":"ok"}`)
	if execution.CommandID == "" || len(seen) != 1 || seen[0].Agent != coreagent.Agent(agent) || seen[0].RawInput != "  untouched " || seen[0].Signal != signal {
		t.Fatal(execution, seen)
	}
	if len(seen[0].Attachments) != 0 || seen[0].CommandID != execution.CommandID {
		t.Fatal(seen[0])
	}
	if got, err := h.commands.Execute(signal, agent, "run", nil); got != nil || err != nil {
		t.Fatal(got, err)
	}
	if got, err := h.commands.Execute(signal, agent, "/missing", nil); got != nil || err != nil {
		t.Fatal(got, err)
	}
}

func TestStopsAwaitingAnAbortedHandlerAndHandlesAnAlreadyAbortedSignal(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	release := make(chan struct{})
	defer close(release)
	h.register(h.root, CommandDefinition{Name: "wait", Description: "Wait", Handler: func(CommandInvocation) (CommandResult, error) {
		<-release
		return Success("late"), nil
	}})
	running, cancel := context.WithCancelCause(context.Background())
	go func() {
		for len(lifecycleOf(agent)) == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel(errors.New("operator cancelled command"))
	}()
	_, err := h.commands.Execute(running, agent, "/wait", nil)
	wantErr(t, err, "operator cancelled command")

	already, cancelAlready := context.WithCancelCause(context.Background())
	cancelAlready(errors.New("already gone"))
	_, err = h.commands.Execute(already, agent, "/wait", nil)
	wantErr(t, err, "already gone")
}

func TestPropagatesAFailedHandler(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	h.register(h.root, CommandDefinition{Name: "reject", Description: "Reject", Handler: func(CommandInvocation) (CommandResult, error) {
		return CommandResult{}, errors.New("handler rejected")
	}})
	_, err := h.commands.Execute(nil, agent, "/reject", nil)
	wantErr(t, err, "handler rejected")
	h.register(h.root, CommandDefinition{Name: "reject-value", Description: "Reject a non-Error value", Handler: func(CommandInvocation) (CommandResult, error) {
		panic("not an Error")
	}})
	_, err = h.commands.Execute(nil, agent, "/reject-value", nil)
	wantErr(t, err, "^command handler rejected with a non-Error value: not an Error$")
}

func TestObservesAnAbortTriggeredSynchronouslyInsideTheHandler(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	signal, cancel := context.WithCancelCause(context.Background())
	h.register(h.root, CommandDefinition{Name: "self-abort", Description: "Abort before returning", Handler: func(CommandInvocation) (CommandResult, error) {
		cancel(errors.New("aborted in handler"))
		return SuccessSilent(), nil
	}})
	_, err := h.commands.Execute(signal, agent, "/self-abort", nil)
	wantErr(t, err, "aborted in handler")
}

func TestReturnsADetachedExpectedErrorResult(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	text := "not now"
	h.register(h.root, CommandDefinition{Name: "denied", Description: "Denied", Handler: func(CommandInvocation) (CommandResult, error) {
		return CommandResult{Kind: KindError, Text: &text}, nil
	}})
	execution := h.exec(agent, "/denied")
	mustJSON(t, execution.Result, `{"kind":"error","text":"not now"}`)
	text = "mutated"
	mustJSON(t, execution.Result, `{"kind":"error","text":"not now"}`)
	h.register(h.root, CommandDefinition{Name: "silent", Description: "No output", Handler: func(CommandInvocation) (CommandResult, error) { return SuccessSilent(), nil }})
	mustJSON(t, h.exec(agent, "/silent").Result, `{"kind":"success"}`)
}

func TestRejectsInvalidDefinition(t *testing.T) {
	h := mount(t)
	empty := command("empty-description")
	empty.Description = " "
	hint := command("empty-hint")
	hint.Input = &CommandInputDescriptor{Hint: ""}
	handler := command("bad-handler")
	handler.Handler = nil
	for _, c := range []struct {
		definition CommandDefinition
		pattern    string
	}{{command("Bad"), "command name"}, {empty, "description"}, {hint, "input hint"}, {handler, "handler"}} {
		_, err := h.commands.Register(h.root, c.definition)
		wantErr(t, err, c.pattern)
	}
	_, err := h.commands.Register(h.root, command("Bad"))
	wantErr(t, err, `^command name "Bad" must match /\^\[a-z\]\[a-z0-9_-\]\*\$/u$`)
}

func TestLogsAPairedRunAndDoneAroundASuccessfulHandler(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	h.register(h.root, command("deploy", "deployed"))
	execution := h.exec(agent, "/deploy now")
	lifecycle := lifecycleOf(agent)
	id := execution.CommandID
	mustJSON(t, lifecycle[0].Data, `{"args":" now","commandId":"`+string(id)+`","name":"deploy","source":{"kind":"user"}}`)
	mustJSON(t, lifecycle[1].Data, `{"commandId":"`+string(id)+`","kind":"success","text":"deployed"}`)
	if strings.Join(eventTypes(agent.Session()), ",") != "command/run,command/done" {
		t.Fatal(eventTypes(agent.Session()))
	}
	// Disk field order is DSH's.
	raw, _ := json.Marshal(agent.Session().Events()[0].Data)
	if !strings.HasPrefix(string(raw), `{"commandId":"`+string(id)+`","name":"deploy","args":" now","source"`) {
		t.Fatal(string(raw))
	}
	if !regexp.MustCompile(`^cmd-[0-9a-f]{8}-1$`).MatchString(string(id)) {
		t.Fatal(id)
	}
}

func TestPreservesAnEarlierAuthoritativeDomainEventReference(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	source, err := agent.Session().Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	seq := source.Seq
	h.register(h.root, CommandDefinition{Name: "linked", Description: "Link outcome", Handler: func(CommandInvocation) (CommandResult, error) {
		text := "linked"
		return CommandResult{Kind: KindSuccess, Text: &text, SourceEventSeq: &seq}, nil
	}})
	execution := h.exec(agent, "/linked")
	mustJSON(t, execution.Result, `{"kind":"success","text":"linked","sourceEventSeq":0}`)
	if lifecycleOf(agent)[1].Data["sourceEventSeq"] != float64(0) {
		t.Fatal(lifecycleOf(agent))
	}
}

func TestOmitsRawInputWhenAnAuthoritativeDomainEventOwnsIt(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	record := false
	var raw string
	h.register(h.root, CommandDefinition{Name: "private", Description: "Record privately", RecordInput: &record, Handler: func(inv CommandInvocation) (CommandResult, error) {
		raw = inv.RawInput
		return SuccessSilent(), nil
	}})
	h.exec(agent, "/private keep this once")
	if raw != " keep this once" {
		t.Fatal(raw)
	}
	if _, has := lifecycleOf(agent)[0].Data["args"]; has {
		t.Fatal("args recorded")
	}
}

func TestMintsDistinctMonotonicCommandIds(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	h.register(h.root, command("first"))
	h.register(h.root, command("second"))
	first, second := h.exec(agent, "/first").CommandID, h.exec(agent, "/second").CommandID
	if first == second || !strings.HasSuffix(string(second), "-2") {
		t.Fatal(first, second)
	}
}

func TestLogsDoneErrorForAFailingHandlerAndPreservesTheError(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	h.register(h.root, CommandDefinition{Name: "boom", Description: "Throw", Handler: func(CommandInvocation) (CommandResult, error) {
		panic(errors.New("handler exploded"))
	}})
	_, err := h.commands.Execute(nil, agent, "/boom", nil)
	wantErr(t, err, "handler exploded")
	lifecycle := lifecycleOf(agent)
	if len(lifecycle) != 2 || lifecycle[1].Data["kind"] != "error" || lifecycle[1].Data["text"] != "handler exploded" {
		t.Fatal(lifecycle)
	}
}

func TestLogsDoneErrorWhenTheSignalAbortsAHangingHandler(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	block := make(chan struct{})
	defer close(block)
	h.register(h.root, CommandDefinition{Name: "hang", Description: "Hang", Handler: func(CommandInvocation) (CommandResult, error) {
		<-block
		return SuccessSilent(), nil
	}})
	signal, cancel := context.WithCancelCause(context.Background())
	errs := make(chan error, 1)
	go func() {
		_, err := h.commands.Execute(signal, agent, "/hang", nil)
		errs <- err
	}()
	for len(lifecycleOf(agent)) != 1 {
		time.Sleep(time.Millisecond)
	}
	cancel(errors.New("operator cancelled command"))
	wantErr(t, <-errs, "operator cancelled command")
	lifecycle := lifecycleOf(agent)
	if len(lifecycle) != 2 || lifecycle[1].Data["text"] != "operator cancelled command" {
		t.Fatal(lifecycle)
	}
}

func TestLogsNothingForAdmissionMisses(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	h.register(h.root, command("real"))
	h.exec(agent, "not a command")
	h.exec(agent, "/missing")
	if len(agent.Session().Events()) != 0 {
		t.Fatal(eventTypes(agent.Session()))
	}
}

func TestJoinsAnOpenTurnWithoutSyntheticTurns(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	h.register(h.root, command("mid"))
	if _, err := agent.Session().Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
		t.Fatal(err)
	}
	h.exec(agent, "/mid")
	if strings.Join(eventTypes(agent.Session()), ",") != "turn/start,command/run,command/done" {
		t.Fatal(eventTypes(agent.Session()))
	}
}

func TestRejectsMalformedHandlerResult(t *testing.T) {
	negative := session.SessionSeq(-1)
	empty, blank := "", " "
	for _, c := range []struct {
		output  CommandResult
		pattern string
	}{
		{CommandResult{}, "CommandResult"},
		{CommandResult{Kind: KindSuccess, SourceEventSeq: &negative}, "sourceEventSeq"},
		{CommandResult{Kind: KindError, Text: &empty}, "error text"},
		{CommandResult{Kind: KindError, Text: &blank}, "error text"},
		{CommandResult{Kind: KindError}, "error text"},
		{CommandResult{Kind: "future", Text: &blank}, "unknown result kind"},
	} {
		h := mount(t)
		_, agent := h.mintAgentScope("a")
		output := c.output
		h.register(h.root, CommandDefinition{Name: "broken", Description: "Broken", Handler: func(CommandInvocation) (CommandResult, error) { return output, nil }})
		_, err := h.commands.Execute(nil, agent, "/broken", nil)
		wantErr(t, err, c.pattern)
	}
}

// --- command attachments ---

const png = "AAAA"

type storeDouble struct {
	attachment.Unsupported
	mu        sync.Mutex
	saved     int
	saveCalls int
	saveHook  func(input attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error, bool)
}

func (s *storeDouble) ImageLimits() attachment.ImageAttachmentLimits {
	return attachment.ImageAttachmentLimits{MaxImageBytes: 1024, MaxImagesPerMessage: 2, MaxMessageImageBytes: 1024, MaxImagePixels: 1_000_000, MaxImageDimension: 2000, MediaTypes: []attachment.ImageMediaType{"image/png"}}
}
func (s *storeDouble) ValidateImage(attachment.SaveImageAttachment) error { return nil }
func (s *storeDouble) SaveImages(inputs []attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	return attachment.SaveImagesDefault(s, inputs)
}
func (s *storeDouble) SaveImage(input attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saveCalls++
	if s.saveHook != nil {
		hook := s.saveHook
		s.saveHook = nil
		if ref, err, ok := hook(input); ok {
			return ref, err
		}
	}
	s.saved++
	return attachment.ImageAttachmentRef{AttachmentID: attachment.AttachmentID("att-" + string(rune('0'+s.saved))), MediaType: input.MediaType, Bytes: 3, Width: 1, Height: 1, Name: input.Name}, nil
}
func (s *storeDouble) ReadImage(context.Context, attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	return attachment.StoredImageAttachment{}, errors.New("unsupported")
}

type storePlugin struct{ store attachment.AttachmentStore }

func (storePlugin) Name() string { return "attachments-double" }
func (p storePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(attachment.Key, p.store)
	return err
}

func (h *harness) provideStore(store *storeDouble) {
	h.t.Helper()
	if _, err := h.root.Plugin(storePlugin{store}, nil); err != nil {
		h.t.Fatal(err)
	}
}

func accepting(handler func(CommandInvocation) (CommandResult, error)) CommandDefinition {
	return CommandDefinition{Name: "vision", Description: "accepts attachments", Input: &CommandInputDescriptor{Hint: "<objective>", Attachments: true}, Handler: handler}
}

func image(name string) CommandSubmitAttachment {
	a := CommandSubmitAttachment{Type: "image", MediaType: "image/png", Data: png}
	if name != "" {
		a.Name = &name
	}
	return a
}

func TestListsAttachmentAcceptanceAndOmitsAFalseFlag(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	h.register(h.root, accepting(func(CommandInvocation) (CommandResult, error) { return SuccessSilent(), nil }))
	plain := command("plain-input")
	plain.Input = &CommandInputDescriptor{Hint: "x"}
	h.register(h.root, plain)
	mustJSON(t, h.commands.List(agent), `[{"name":"plain-input","description":"command plain-input","input":{"hint":"x"}},{"name":"vision","description":"accepts attachments","input":{"hint":"<objective>","attachments":true}}]`)
}

func TestSettlesAttachmentsSentToANonDeclaringCommand(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	called := false
	deploy := command("deploy")
	deploy.Handler = func(CommandInvocation) (CommandResult, error) { called = true; return SuccessSilent(), nil }
	h.register(h.root, deploy)
	execution, err := h.commands.Execute(nil, agent, "/deploy now", []CommandSubmitAttachment{image("")})
	if err != nil || called {
		t.Fatal(err, called)
	}
	mustJSON(t, execution.Result, `{"kind":"error","text":"/deploy does not accept attachments"}`)
	if l := lifecycleOf(agent); len(l) != 2 || l[1].Data["text"] != "/deploy does not accept attachments" {
		t.Fatal(l)
	}
}

func TestSettlesADeclaringCommandWhenNoAttachmentStoreIsComposed(t *testing.T) {
	h := mount(t)
	_, agent := h.mintAgentScope("a")
	h.register(h.root, accepting(func(CommandInvocation) (CommandResult, error) { return SuccessSilent(), nil }))
	execution, _ := h.commands.Execute(nil, agent, "/vision x", []CommandSubmitAttachment{image("")})
	mustJSON(t, execution.Result, `{"kind":"error","text":"/vision: attachments are unavailable because no attachment store is composed"}`)
}

func TestAdmitsAMixedBatchInSelectionOrder(t *testing.T) {
	h := mount(t)
	h.provideStore(&storeDouble{})
	_, agent := h.mintAgentScope("a")
	if _, err := h.commands.RegisterFileReceiptResolver(func(_ coreagent.Agent, receiptID string) (attachment.FileAttachmentRef, bool) {
		if receiptID == "receipt-notes" {
			return attachment.FileAttachmentRef{AttachmentID: "file-notes", Name: "notes.txt", Bytes: 5}, true
		}
		return attachment.FileAttachmentRef{}, false
	}); err != nil {
		t.Fatal(err)
	}
	var seen []CommandInvocation
	h.register(h.root, accepting(func(inv CommandInvocation) (CommandResult, error) {
		seen = append(seen, inv)
		return SuccessSilent(), nil
	}))
	if _, err := h.commands.Execute(nil, agent, "/vision x", []CommandSubmitAttachment{image("a.png"), {Type: "file", ReceiptID: "receipt-notes"}, image("b.png")}); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, block := range seen[0].Attachments {
		switch block.Type {
		case llm.BlockImage:
			got = append(got, "image:"+*block.Image.Name)
		case llm.BlockFile:
			got = append(got, "file:"+block.File.Name)
		}
	}
	if strings.Join(got, ",") != "image:a.png,file:notes.txt,image:b.png" {
		t.Fatal(got)
	}
	h.exec(agent, "/vision y")
	if seen[1].Attachments == nil || len(seen[1].Attachments) != 0 {
		t.Fatal(seen[1].Attachments)
	}
}

func TestRequiresASameSessionFileReceiptResolverAndKeepsItSingleOwner(t *testing.T) {
	h := mount(t)
	store := &storeDouble{}
	h.provideStore(store)
	_, agent := h.mintAgentScope("a")
	called := false
	h.register(h.root, accepting(func(CommandInvocation) (CommandResult, error) { called = true; return SuccessSilent(), nil }))
	missing, _ := h.commands.Execute(nil, agent, "/vision x", []CommandSubmitAttachment{{Type: "file", ReceiptID: "missing"}})
	mustJSON(t, missing.Result, `{"kind":"error","text":"File upload receipt is unknown for this session."}`)
	mixed, _ := h.commands.Execute(nil, agent, "/vision x", []CommandSubmitAttachment{image(""), {Type: "file", ReceiptID: "missing"}})
	mustJSON(t, mixed.Result, `{"kind":"error","text":"File upload receipt is unknown for this session."}`)
	if called || store.saveCalls != 0 {
		t.Fatal(called, store.saveCalls)
	}
	none := func(coreagent.Agent, string) (attachment.FileAttachmentRef, bool) {
		return attachment.FileAttachmentRef{}, false
	}
	disposeFirst, _ := h.commands.RegisterFileReceiptResolver(none)
	_, err := h.commands.RegisterFileReceiptResolver(none)
	wantErr(t, err, "^commands: a file receipt resolver is already registered$")
	disposeFirst()
	disposeSecond, err := h.commands.RegisterFileReceiptResolver(none)
	if err != nil {
		t.Fatal(err)
	}
	disposeFirst()
	_, err = h.commands.RegisterFileReceiptResolver(none)
	wantErr(t, err, "already registered")
	disposeSecond()
}

func TestSettlesAnAdmissionLimitFailureAsALoggedErrorResult(t *testing.T) {
	h := mount(t)
	h.provideStore(&storeDouble{})
	_, agent := h.mintAgentScope("a")
	h.register(h.root, accepting(func(CommandInvocation) (CommandResult, error) { t.Fatal("handler ran"); return SuccessSilent(), nil }))
	execution, err := h.commands.Execute(nil, agent, "/vision x", []CommandSubmitAttachment{image(""), image(""), image("")})
	if err != nil {
		t.Fatal(err)
	}
	mustJSON(t, execution.Result, `{"kind":"error","text":"Image batch exceeds the configured image-count limit."}`)
	if l := lifecycleOf(agent); l[len(l)-1].Data["kind"] != "error" {
		t.Fatal(l)
	}
}

func TestHonorsACancellationThatLandsDuringAdmission(t *testing.T) {
	h := mount(t)
	signal, cancel := context.WithCancelCause(context.Background())
	store := &storeDouble{saveHook: func(input attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error, bool) {
		cancel(errors.New("operator cancelled during admission"))
		return attachment.ImageAttachmentRef{AttachmentID: "att-late", MediaType: input.MediaType, Bytes: 3, Width: 1, Height: 1}, nil, true
	}}
	h.provideStore(store)
	_, agent := h.mintAgentScope("a")
	h.register(h.root, accepting(func(CommandInvocation) (CommandResult, error) { t.Fatal("handler ran"); return SuccessSilent(), nil }))
	_, err := h.commands.Execute(signal, agent, "/vision x", []CommandSubmitAttachment{image("")})
	wantErr(t, err, "operator cancelled during admission")
	l := lifecycleOf(agent)
	if l[len(l)-1].Data["text"] != "operator cancelled during admission" {
		t.Fatal(l)
	}
}

func TestLogsAndRethrowsANonAttachmentAdmissionFailure(t *testing.T) {
	h := mount(t)
	store := &storeDouble{saveHook: func(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error, bool) {
		return attachment.ImageAttachmentRef{}, errors.New("disk gone"), true
	}}
	h.provideStore(store)
	_, agent := h.mintAgentScope("a")
	h.register(h.root, accepting(func(CommandInvocation) (CommandResult, error) { return SuccessSilent(), nil }))
	_, err := h.commands.Execute(nil, agent, "/vision x", []CommandSubmitAttachment{image("")})
	wantErr(t, err, "disk gone")
	l := lifecycleOf(agent)
	if l[len(l)-1].Data["text"] != "disk gone" {
		t.Fatal(l)
	}
}

func TestSubmitAttachmentWireUnion(t *testing.T) {
	var items []CommandSubmitAttachment
	if err := json.Unmarshal([]byte(`[{"type":"image","mediaType":"image/png","data":"AAAA","name":"a.png"},{"type":"file","receiptId":"r1"}]`), &items); err != nil {
		t.Fatal(err)
	}
	mustJSON(t, items, `[{"type":"image","mediaType":"image/png","data":"AAAA","name":"a.png"},{"type":"file","receiptId":"r1"}]`)
	for _, bad := range []string{`{"type":"image","data":"AAAA"}`, `{"type":"image","mediaType":"image/bmp","data":"x"}`, `{"type":"file"}`, `{"type":"video"}`, `{}`} {
		var item CommandSubmitAttachment
		if json.Unmarshal([]byte(bad), &item) == nil {
			t.Fatal(bad)
		}
	}
}
