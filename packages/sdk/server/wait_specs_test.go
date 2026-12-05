// Port of DSH packages/sdk/server/tests/wait.spec.ts: `session/wait` joins the
// root Agent and its managed descendants, retains live failures that have no
// durable terminal outcome, and settles children whose steering stays
// unclaimed.
//
// The spec's `vi.spyOn` calls on live internals are replaced by the Go-only
// test seams on Server (waitForTreeWorkHook) and by the production
// `Session.AddAppendVeto` commit veto, which is where DSH's throwing
// `session.append` spy lands (see PARITY.md).

package sdkserver

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	subagent "github.com/zeokeel/zeokeel/packages/subagent/subagent"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// localTestProvider is DSH's `local-test` provider: a continuable backend with
// no start-time capabilities.
type localTestProvider struct{ name string }

// Name implements subagent.Provider.
func (p localTestProvider) Name() string { return p.name }

// Capabilities implements subagent.Provider.
func (localTestProvider) Capabilities() subagent.Capabilities { return subagent.NO_START_CAPABILITIES }

// InheritsParentContext implements subagent.Provider.
func (localTestProvider) InheritsParentContext() bool { return false }

// PrepareContinuable implements subagent.ProviderContinuable.
func (localTestProvider) PrepareContinuable(subagent.ContinuableCreateRequest) (subagent.ContinuableCreateSpec, error) {
	return subagent.ContinuableCreateSpec{}, nil
}

// waitBench boots DSH's `setup(...)`: dependencies, the production loop, the
// working-directory fixture, the subagent runtime, JSONL persistence, the
// scripted model, and one initialized server.
func waitBench(t *testing.T, beforeServer func(cordis.Context)) (*resumeRuntime, cordis.Context) {
	t.Helper()
	storage := t.TempDir()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(&subagent.Plugin{}, map[string]any{"maxDepth": 4}); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(&sessionpersistencejsonl.Plugin{}, map[string]any{
		"root": storage, "compression": "none",
	}); err != nil {
		t.Fatal(err)
	}
	entries := make([]agentlooptestkit.ScriptEntry, 5)
	for index := range entries {
		entries[index] = agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer"))
	}
	adapter := agentlooptestkit.NewMockAdapter(entries...)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	if beforeServer != nil {
		beforeServer(root)
	}
	transport := newRecordingTransport()
	server, err := NewServer(root, transport, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Shutdown() })
	if _, err := server.Initialize(protocol.InitializeParams{CWD: storage, Provider: "mock", Model: "mock"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	return &resumeRuntime{ctx: root, server: server, adapter: adapter, transport: transport}, root
}

// registerLocalTest registers DSH's `local-test` provider.
func registerLocalTest(t *testing.T, root cordis.Context) *subagent.Runtime {
	t.Helper()
	runtime, ok := cordis.Get(root, subagent.Key)
	if !ok || runtime == nil {
		t.Fatal("the subagents service is missing")
	}
	if _, err := runtime.RegisterProvider(localTestProvider{name: "local-test"}); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	return runtime
}

// startChild starts one `local-test` activation.
func startChild(t *testing.T, runtime *subagent.Runtime, parent coreagent.Agent, prompt string) *subagent.Activation {
	t.Helper()
	activation, err := runtime.StartActivation(subagent.ActivationSpec{
		Provider: "local-test",
		Label:    "child",
		Delivery: subagent.DeliveryCaller,
		Signal:   context.Background(),
		Parent:   parent,
		Prompt:   []llm.ContentBlock{llm.TextBlock(prompt)},
	})
	if err != nil {
		t.Fatalf("start activation: %v", err)
	}
	return activation
}

// mainAgent returns the live SDK root Agent.
func mainAgent(t *testing.T, root cordis.Context) coreagent.Agent {
	t.Helper()
	registry, _ := cordis.Get(root, coreagent.Key)
	agent, live := registry.Get("main")
	if !live {
		t.Fatal("the main agent is not live")
	}
	return agent
}

// TestWaitKeepsAnUnownedDescendantFailureSeparate is DSH's `keeps an unowned
// descendant failure separate from the SDK root outcome`.
func TestWaitKeepsAnUnownedDescendantFailureSeparate(t *testing.T) {
	runtime, root := waitBench(t, nil)
	if _, err := runtime.server.Prompt(protocol.SessionPromptParams{
		SessionID:     "main",
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("first"))},
	}); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	parent := mainAgent(t, root)
	if err := parent.WhenIdle(context.Background()); err != nil {
		t.Fatalf("when idle: %v", err)
	}
	failure := errors.New("delegated work failed")
	var observed []error
	if _, err := coreagent.OnError(root, func(payload coreagent.ErrorPayload) error {
		if payload.Agent.Session().Header().ParentSession == parent.ID() {
			observed = append(observed, payload.Error)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnPreStep(root, func(_ context.Context, payload coreagent.PreStepPayload,
		next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		if payload.Agent.Session().Header().ParentSession == parent.ID() {
			return coreagent.PreStepDecision{}, failure
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	subagents := registerLocalTest(t, root)
	logger, _ := cordis.Get(root, cordis.LoggerKey)
	warningsBefore := len(warnMessages(root))
	activation := startChild(t, subagents, parent, "delegated task")
	defer func() { _ = activation.Dispose() }()
	registry, _ := cordis.Get(root, coreagent.Key)
	parked, _ := registry.Get(activation.ChildID)
	if err := parked.WhenIdle(context.Background()); err != nil {
		t.Fatalf("child when idle: %v", err)
	}
	if len(observed) != 1 || observed[0] != failure {
		t.Fatalf("observed failures = %v", observed)
	}
	if len(parked.Inbox().NextTurn()) != 1 {
		t.Fatalf("child next-turn messages = %d", len(parked.Inbox().NextTurn()))
	}
	if err := runtime.server.Wait(protocol.SessionWaitParams{SessionID: "main"}); err != nil {
		t.Fatalf("wait: %v", err)
	}
	if warnings := warnMessages(root); len(warnings) != warningsBefore {
		t.Fatalf("wait logged warnings: %v", warnings[warningsBefore:])
	}
	if logger == nil {
		t.Fatal("the logger service is missing")
	}
	if err := activation.Dispose(); err != nil {
		t.Fatalf("dispose child: %v", err)
	}
	result, err := activation.Result.Wait(context.Background())
	if err != nil {
		t.Fatalf("child result: %v", err)
	}
	if result.StopReason != subagent.StopError {
		t.Fatalf("child result = %+v", result)
	}
	if _, err := runtime.server.Prompt(protocol.SessionPromptParams{
		SessionID:     "main",
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("continue parent"))},
	}); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if err := runtime.server.Wait(protocol.SessionWaitParams{SessionID: "main"}); err != nil {
		t.Fatalf("wait: %v", err)
	}
}

// TestWaitRejectsALaterTurnFailure is DSH's `rejects a later %s failure %s
// waiting and allows successful recovery`; the append spy is the production
// commit veto and the waitForTreeWork spy is the Server seam.
func TestWaitRejectsALaterTurnFailure(t *testing.T) {
	for _, failedEvent := range []string{session.EventTurnStart, session.EventTurnEnd} {
		for _, timing := range []string{"before", "during"} {
			t.Run(failedEvent+"/"+timing, func(t *testing.T) {
				runtime, root := waitBench(t, nil)
				if _, err := runtime.server.Prompt(protocol.SessionPromptParams{
					SessionID:     "main",
					ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("first"))},
				}); err != nil {
					t.Fatalf("prompt: %v", err)
				}
				parent := mainAgent(t, root)
				if err := parent.WhenIdle(context.Background()); err != nil {
					t.Fatalf("when idle: %v", err)
				}
				failure := errors.New("summary " + failedEvent + " unavailable")
				children := make(chan bool, 1)
				entered := make(chan struct{})
				if timing == "during" {
					var once sync.Once
					calls := 0
					runtime.server.waitForTreeWorkHook = func(coreagent.Agent) (bool, error) {
						calls++
						if calls == 1 {
							once.Do(func() { close(entered) })
							return <-children, nil
						}
						return false, nil
					}
				}
				completion := make(chan error, 1)
				if timing == "during" {
					go func() { completion <- runtime.server.Wait(protocol.SessionWaitParams{SessionID: "main"}) }()
					select {
					case <-entered:
					case <-time.After(5 * time.Second):
						t.Fatal("the wait never joined the tree")
					}
				}
				remove := parent.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
					if event.Type == failedEvent {
						return failure
					}
					return nil
				})
				if err := parent.Followup(llm.CreateUserMessage(
					[]llm.ContentBlock{llm.TextBlock("child result")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
					t.Fatalf("followup: %v", err)
				}
				children <- true
				if timing == "before" {
					if err := parent.WhenIdle(context.Background()); err != nil {
						t.Fatalf("when idle: %v", err)
					}
					go func() { completion <- runtime.server.Wait(protocol.SessionWaitParams{SessionID: "main"}) }()
				}
				select {
				case err := <-completion:
					if err == nil || !strings.Contains(err.Error(), failure.Error()) {
						t.Fatalf("wait error = %v, want %q", err, failure)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("wait did not reject")
				}
				remove()
				if _, err := runtime.server.Prompt(protocol.SessionPromptParams{
					SessionID:     "main",
					ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("recover"))},
				}); err != nil {
					t.Fatalf("prompt: %v", err)
				}
				if err := runtime.server.Wait(protocol.SessionWaitParams{SessionID: "main"}); err != nil {
					t.Fatalf("wait: %v", err)
				}
				assertLastTurnEnd(t, parent.Session(), lastTurn(t, parent.Session()), "completed")
			})
		}
	}
}

// lastTurn returns the turn number of the newest turn/start event.
func lastTurn(t *testing.T, sess *session.Session) int {
	t.Helper()
	events := sess.SnapshotEvents(0, -1)
	for index := len(events) - 1; index >= 0; index-- {
		if events[index].Type != session.EventTurnStart {
			continue
		}
		var data session.TurnStartData
		if err := events[index].DecodeData(&data); err != nil {
			t.Fatalf("decode turn/start: %v", err)
		}
		return data.Turn
	}
	t.Fatal("no turn/start event")
	return 0
}

// TestWaitLeavesARepresentedTurnErrorInTheDurableOutcome is DSH's `leaves a
// represented turn error in the durable outcome`.
func TestWaitLeavesARepresentedTurnErrorInTheDurableOutcome(t *testing.T) {
	runtime, root := waitBench(t, nil)
	if _, err := coreagent.OnPreStep(root, func(context.Context, coreagent.PreStepPayload,
		func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		return coreagent.PreStepDecision{}, errors.New("represented failure")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.server.Prompt(protocol.SessionPromptParams{
		SessionID:     "main",
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("fail normally"))},
	}); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if err := runtime.server.Wait(protocol.SessionWaitParams{SessionID: "main"}); err != nil {
		t.Fatalf("wait: %v", err)
	}
	parent := mainAgent(t, root)
	events := parent.Session().SnapshotEvents(0, -1)
	var reason session.TurnEndReason
	found := false
	for index := len(events) - 1; index >= 0; index-- {
		if events[index].Type != session.EventTurnEnd {
			continue
		}
		var data session.TurnEndData
		if err := events[index].DecodeData(&data); err != nil {
			t.Fatalf("decode turn/end: %v", err)
		}
		reason = data.Reason
		found = true
		break
	}
	if !found || reason.Kind != "error" {
		t.Fatalf("turn/end reason = %+v", reason)
	}
	if reason.Error == nil || reason.Error.Message != "represented failure" {
		t.Fatalf("turn/end error = %+v", reason.Error)
	}
}

// TestWaitRunsAFailedTurnPromptOnTheNextPrompt is DSH's `runs a prompt a failed
// Turn returned on the next prompt, after the wait reported the failure`.
func TestWaitRunsAFailedTurnPromptOnTheNextPrompt(t *testing.T) {
	var mu sync.Mutex
	fail := true
	runtime, root := waitBench(t, nil)
	if _, err := coreagent.OnPreStep(root, func(_ context.Context, _ coreagent.PreStepPayload,
		next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		mu.Lock()
		shouldFail := fail
		if shouldFail {
			fail = false
		}
		mu.Unlock()
		if shouldFail {
			return coreagent.PreStepDecision{}, errors.New("represented failure")
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	receipt, err := runtime.server.Prompt(protocol.SessionPromptParams{
		SessionID:     "main",
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("returned"))},
	})
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if err := runtime.server.Wait(protocol.SessionWaitParams{SessionID: "main"}); err != nil {
		t.Fatalf("wait: %v", err)
	}
	parent := mainAgent(t, root)
	queued := parent.Inbox().NextTurn()
	if len(queued) != 1 || string(queued[0].ID) != receipt.MessageID {
		t.Fatalf("next-turn ids = %v, want [%s]", queued, receipt.MessageID)
	}
	if _, err := runtime.server.Prompt(protocol.SessionPromptParams{
		SessionID:     "main",
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("next"))},
	}); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if err := runtime.server.Wait(protocol.SessionWaitParams{SessionID: "main"}); err != nil {
		t.Fatalf("wait: %v", err)
	}
	var texts []string
	for _, event := range parent.Session().SnapshotEvents(0, -1) {
		if event.Type != session.EventUserMessage {
			continue
		}
		var message llm.Message
		if err := event.DecodeData(&message); err != nil {
			t.Fatalf("decode user/message: %v", err)
		}
		// The loop publishes its runtime-context reminder as its own user
		// message; the spec compares the operator messages only.
		text := ""
		reminder := false
		for _, block := range message.Content {
			if block.Type == "text" {
				text = strings.TrimSpace(strings.SplitN(block.Text, "<system-reminder>", 2)[0])
				reminder = strings.HasPrefix(block.Text, "<system-reminder>")
				break
			}
		}
		if reminder {
			continue
		}
		texts = append(texts, text)
	}
	if len(texts) != 2 || texts[0] != "returned" || texts[1] != "next" {
		t.Fatalf("user messages = %q", texts)
	}
}

// TestWaitRetainsAnErrorFromTerminalPublication is DSH's `retains an error
// emitted during terminal publication`.
func TestWaitRetainsAnErrorFromTerminalPublication(t *testing.T) {
	// DSH's second iteration emits `undefined` as the failure; Go's error model
	// has no failing nil value, so only the Error variant is representable (see
	// PARITY.md).
	failure := errors.New("terminal publication failed")
	for _, emitted := range []error{failure} {
		t.Run("failure", func(t *testing.T) {
			var mu sync.Mutex
			enabled := true
			runtime, root := waitBench(t, func(root cordis.Context) {
				if _, err := session.OnEvent(root, func(current *session.Session, event session.SessionEvent) {
					mu.Lock()
					active := enabled
					mu.Unlock()
					if !active || event.Type != session.EventTurnEnd {
						return
					}
					registry, _ := cordis.Get(root, coreagent.Key)
					agent, ok := registry.Get(current.ID())
					if !ok {
						t.Error("missing fixture Agent")
						return
					}
					var data session.TurnEndData
					_ = event.DecodeData(&data)
					coreagent.EmitAgentEvent(root, agent, coreagent.EventError, coreagent.ErrorPayload{
						Turn: data.Turn, Step: 0, Error: emitted,
					})
				}); err != nil {
					t.Fatal(err)
				}
			})
			if _, err := runtime.server.Prompt(protocol.SessionPromptParams{
				SessionID:     "main",
				ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("first"))},
			}); err != nil {
				t.Fatalf("prompt: %v", err)
			}
			if err := mainAgent(t, root).WhenIdle(context.Background()); err != nil {
				t.Fatalf("when idle: %v", err)
			}
			err := runtime.server.Wait(protocol.SessionWaitParams{SessionID: "main"})
			if err == nil || !strings.Contains(err.Error(), emitted.Error()) {
				t.Fatalf("wait error = %v", err)
			}
			mu.Lock()
			enabled = false
			mu.Unlock()
			if _, err := runtime.server.Prompt(protocol.SessionPromptParams{
				SessionID:     "main",
				ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("recover"))},
			}); err != nil {
				t.Fatalf("prompt: %v", err)
			}
			if err := runtime.server.Wait(protocol.SessionWaitParams{SessionID: "main"}); err != nil {
				t.Fatalf("wait: %v", err)
			}
		})
	}
}

// warnMessages returns the buffered warning texts.
func warnMessages(root cordis.Context) []string {
	logger := root.Logger()
	if logger == nil {
		return nil
	}
	service := logger.Service()
	if service == nil {
		return nil
	}
	var out []string
	for _, record := range service.Records() {
		if record.Level == cordis.LogWarn {
			out = append(out, record.Message)
		}
	}
	return out
}

// closeIfOpen closes a channel unless it is already closed.
func closeIfOpen(ch chan struct{}) {
	select {
	case <-ch:
	default:
		close(ch)
	}
}

// ensure the persistence import stays meaningful for the bench.
var _ sessionpersistence.SessionPersistence
