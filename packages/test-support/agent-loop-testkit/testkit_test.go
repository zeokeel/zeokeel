// Port of DSH packages/test-support/agent-loop-testkit/tests/agent-loop-testkit.spec.ts.

package agentlooptestkit_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// userMessage builds the DSH spec's `message(text)` helper.
func userMessage(text string) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})
}

// newRoot creates a disposable root context for one test.
func newRoot(t *testing.T) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	return root
}

// must fails the test on a non-nil error.
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// ids renders message identities for failure messages.
func ids(messages []llm.Message) []string {
	out := make([]string, 0, len(messages))
	for _, message := range messages {
		out = append(out, string(message.ID))
	}
	return out
}

// assertPanics checks that fn panics with exactly the expected message.
func assertPanics(t *testing.T, want string, fn func()) {
	t.Helper()
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatalf("expected a panic with %q", want)
		}
		if got := fmt.Sprint(recovered); got != want {
			t.Fatalf("panic = %q, want %q", got, want)
		}
	}()
	fn()
}

func intPtr(value int) *int { return &value }

func TestRejectsAnInvalidProgramConcurrencyLimitDuringPrerequisiteMounting(t *testing.T) {
	root := newRoot(t)
	if err := agentlooptestkit.MountFixturePtcRuntime(root); err != nil {
		t.Fatal(err)
	}
	err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{
		Tools: &agentlooptestkit.ToolsOptions{Mode: agentlooptestkit.ModePTC, MaxParallelSubCalls: intPtr(0)},
	})
	// DSH rejects with schemastery's field detail ("maxParallelSubCalls must be
	// >= 1"); the Go kernel still reports only the generic invalid-config
	// message (HANDOFF §5), so assert the rejection and its owning row.
	if err == nil || !strings.Contains(err.Error(), "ptc-tool-registry") ||
		!strings.Contains(err.Error(), "invalid config") {
		t.Fatalf("MountDependencies error = %v, want a ptc-tool-registry config rejection", err)
	}
}

func TestRejectsReadsAndChangesThroughAnUnsupportedAgentStubModel(t *testing.T) {
	model := agentlooptestkit.UnsupportedModel()
	assertPanics(t, "this test Agent does not support model selection", func() { model.Current() })
	assertPanics(t, "this test Agent does not support model selection", func() {
		_ = model.Select(coreagent.ModelSelection{Provider: "mock", Model: "mock"})
	})
}

func TestRejectsMutationsThroughAnUnsupportedAgentStubInbox(t *testing.T) {
	inbox := agentlooptestkit.UnsupportedInbox()
	if len(inbox.NextTurn()) != 0 || len(inbox.NextStep()) != 0 {
		t.Fatal("unsupported inbox must start empty")
	}
	assertPanics(t, "this test Agent does not support Inbox mutations", func() { _ = inbox.Clear() })
	assertPanics(t, "this test Agent does not support Inbox mutations", func() {
		_ = inbox.Append(coreagent.NextTurn, userMessage("x"))
	})
}

// TestMountsThePTCExecutorWithItsRuntime mirrors the DSH spec's `mounts the
// PTC executor with its runtime` case: after mounting the fixture runtime and
// the PTC prerequisite spine, `run_code` is the only offered tool.
func TestMountsThePTCExecutorWithItsRuntime(t *testing.T) {
	root := newRoot(t)
	if err := agentlooptestkit.MountFixturePtcRuntime(root); err != nil {
		t.Fatal(err)
	}
	must(t, agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{
		Tools: &agentlooptestkit.ToolsOptions{Mode: agentlooptestkit.ModePTC},
	}))
	prompt, ok := cordis.Get(root, systemprompt.Key)
	if !ok || prompt == nil {
		t.Fatal("systemPrompt service missing")
	}
	assembly, err := prompt.Assemble(context.Background(), nil)
	must(t, err)
	names := make([]string, 0, len(assembly.Tools))
	for _, schema := range assembly.Tools {
		names = append(names, schema.Name)
	}
	if len(names) != 1 || names[0] != "run_code" {
		t.Fatalf("assembled tools = %v, want [run_code]", names)
	}
}

func TestMountsAConfigurablePrerequisiteSpineAndTheProductionAgentLoop(t *testing.T) {
	root := newRoot(t)
	must(t, agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{
		SystemPrompt: map[string]any{"personaPrefix": "Test persona."},
		Tools:        &agentlooptestkit.ToolsOptions{Mode: agentlooptestkit.ModeNative},
	}))
	prompt, ok := cordis.Get(root, systemprompt.Key)
	if !ok || prompt == nil {
		t.Fatal("systemPrompt service missing")
	}
	assembly, err := prompt.Assemble(context.Background(), nil)
	must(t, err)
	rendered, err := systemprompt.RenderPrompt(assembly)
	must(t, err)
	if !strings.Contains(rendered, "Test persona.") {
		t.Fatalf("assembled prompt misses the configured persona prefix:\n%s", rendered)
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatalf("MountHarness: %v", err)
	}
}

func TestProvidesAMutableInMemoryInboxStubForStructuralAgentTests(t *testing.T) {
	inbox := agentlooptestkit.CreateInboxStub()
	firstTurn := userMessage("first turn")
	secondTurn := userMessage("second turn")
	firstStep := userMessage("first step")
	editedTurn := userMessage("edited turn")
	editedStep := userMessage("edited step")

	must(t, inbox.Append(coreagent.NextTurn, firstTurn))
	must(t, inbox.Prepend(coreagent.NextTurn, secondTurn))
	must(t, inbox.Append(coreagent.NextStep, firstStep))
	if got := inbox.NextTurn(); len(got) != 2 || got[0].ID != secondTurn.ID || got[1].ID != firstTurn.ID {
		t.Fatalf("nextTurn = %v, want [secondTurn firstTurn]", ids(got))
	}
	if got := inbox.NextStep(); len(got) != 1 || got[0].ID != firstStep.ID {
		t.Fatalf("nextStep = %v, want [firstStep]", ids(got))
	}

	if ok, err := inbox.Replace(firstTurn.ID, editedTurn); err != nil || !ok {
		t.Fatalf("Replace(firstTurn) = %v, %v", ok, err)
	}
	if ok, err := inbox.Replace(firstStep.ID, editedStep); err != nil || !ok {
		t.Fatalf("Replace(firstStep) = %v, %v", ok, err)
	}
	if ok, err := inbox.Replace(firstTurn.ID, userMessage("missing replacement")); err != nil || ok {
		t.Fatalf("Replace(missing) = %v, %v, want false", ok, err)
	}
	if ok, err := inbox.Remove(firstTurn.ID); err != nil || ok {
		t.Fatalf("Remove(missing) = %v, %v, want false", ok, err)
	}
	removed, err := inbox.Splice(coreagent.NextTurn, -1, 1, nil)
	must(t, err)
	if len(removed) != 1 || removed[0].ID != editedTurn.ID {
		t.Fatalf("Splice(-1,1) = %v, want [editedTurn]", ids(removed))
	}
	if ok, err := inbox.Remove(editedStep.ID); err != nil || !ok {
		t.Fatalf("Remove(editedStep) = %v, %v", ok, err)
	}

	must(t, inbox.Clear())
	if len(inbox.NextTurn()) != 0 || len(inbox.NextStep()) != 0 {
		t.Fatal("Clear must empty both queues")
	}
}

func TestDrivesDurableInboxBehaviorThroughAProductionAgent(t *testing.T) {
	root := newRoot(t)
	must(t, agentlooptestkit.MountDependencies(root, nil))
	harness, err := agentlooptestkit.MountHarness(root)
	must(t, err)
	agent, err := harness.Create(session.SessionID("agent-loop-testkit-inbox"), nil, nil)
	must(t, err)
	turn := userMessage("turn")
	step := userMessage("step")
	var inserted, claimed []string
	if _, err := coreagent.OnInboxInserted(root, func(payload coreagent.InboxInsertedPayload) error {
		if payload.Agent == agent {
			inserted = append(inserted, string(payload.Message.ID))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnInboxClaimed(root, func(payload coreagent.InboxClaimedPayload) error {
		if payload.Agent == agent {
			claimed = append(claimed, fmt.Sprintf("%s:%d", payload.Message.ID, payload.Turn))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	must(t, agent.Inbox().Append(coreagent.NextTurn, turn))
	must(t, agent.Inbox().Append(coreagent.NextStep, step))

	if len(inserted) != 2 || inserted[0] != string(turn.ID) || inserted[1] != string(step.ID) {
		t.Fatalf("inserted = %v", inserted)
	}
	if err := agent.Inbox().Append(coreagent.NextStep, turn); err == nil ||
		!strings.Contains(err.Error(), `message "`+string(turn.ID)+`" is already pending`) {
		t.Fatalf("duplicate append error = %v", err)
	}
	claimedMessages, err := harness.Claim(agent, coreagent.NextTurn, 3)
	must(t, err)
	if len(claimedMessages) != 2 || claimedMessages[0].ID != step.ID || claimedMessages[1].ID != turn.ID {
		t.Fatalf("Claim = %v, want [step turn]", ids(claimedMessages))
	}
	if len(claimed) != 2 || claimed[0] != string(step.ID)+":3" || claimed[1] != string(turn.ID)+":3" {
		t.Fatalf("claimed = %v", claimed)
	}
	want := []string{
		coreagent.EventInboxSpliced, coreagent.EventInboxSpliced,
		coreagent.EventInboxSpliced, coreagent.EventInboxSpliced,
	}
	types := make([]string, 0, len(want))
	for _, event := range agent.Session().Events() {
		types = append(types, event.Type)
	}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("session events = %v, want %v", types, want)
	}
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := agent.WhenIdle(c); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
}

func TestMountsAConfigurableWorkingDirectoryOwner(t *testing.T) {
	root := newRoot(t)
	directory := t.TempDir()
	must(t, agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}))
	harness, err := agentlooptestkit.MountHarness(root)
	must(t, err)
	agent, err := harness.Create(session.SessionID("existing-filesystem"), nil, &session.SessionHeaderMeta{Cwd: directory})
	must(t, err)
	service, ok := cordis.Get(root, workingdirectory.Key)
	if !ok || service == nil {
		t.Fatal("workingDirectory service missing")
	}
	if got := service.Get(agent.Session()); got != directory {
		t.Fatalf("workingDirectory.Get = %q, want %q", got, directory)
	}
	ensured, err := service.Ensure(context.Background(), agent)
	must(t, err)
	if ensured != directory {
		t.Fatalf("workingDirectory.Ensure = %q, want %q", ensured, directory)
	}
}
