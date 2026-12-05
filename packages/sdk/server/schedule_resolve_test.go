// Port of the `schedule/resolve-agent` reminder hook DSH registers in
// packages/sdk/server/src/server.ts (HANDOFF §5 follow-up): a reminder delivery
// restores the persisted Session on demand, and the restored Session is adopted
// by a later session/resume.

package sdkserver

import (
	"context"
	"errors"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/schedule/schedule"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// reminderBench boots the dependencies, the loop, the JSONL persistence owner,
// and the scripted model.
func reminderBench(t *testing.T, workspace string, entries ...agentlooptestkit.ScriptEntry) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(&sessionpersistencejsonl.Plugin{}, map[string]any{
		"root": workspace, "compression": "none",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, agentlooptestkit.NewMockAdapter(entries...)); err != nil {
		t.Fatal(err)
	}
	return root
}

// resolveReminder dispatches `schedule/resolve-agent` the way the schedule
// runtime does, with a terminal that reports no other provider.
func resolveReminder(t *testing.T, root cordis.Context, sessionID string) (coreagent.Agent, error) {
	t.Helper()
	raw := root.WaterfallAsync(context.Background(), schedule.EvResolveAgent,
		[]cordis.Value{sessionID}, func(context.Context, []cordis.Value) cordis.Value {
			return schedule.NewAgentResolution(nil, errors.New("no other activation provider"))
		})
	resolved, ok := raw.(schedule.AgentResolution)
	if !ok {
		t.Fatalf("resolve-agent returned %T", raw)
	}
	return resolved.Agent, resolved.Err
}

// persistClosedSession writes a durable Session header and one committed turn
// that no live Agent owns (DSH's `sessionPersistence.create` fixture).
func persistClosedSession(t *testing.T, root cordis.Context, workspace, sessionID string) {
	t.Helper()
	persistence, ok := cordis.Get(root, sessionpersistence.Key)
	if !ok || persistence == nil {
		t.Fatal("the sessionPersistence service is missing")
	}
	handle, err := persistence.Create(context.Background(), session.SessionHeader{
		Version: session.SessionFormatVersion, ID: session.SessionID(sessionID),
		CreatedAt: 1, Cwd: workspace,
	}, nil)
	if err != nil {
		t.Fatalf("create persisted session: %v", err)
	}
	defer func() {
		if err := handle.Close(); err != nil {
			t.Fatalf("close persisted session: %v", err)
		}
	}()
	events := []session.SessionEvent{
		{Type: session.EventTurnStart, Seq: 0, Time: 1, Data: session.TurnStartData{Turn: 1}},
	}
	if err := handle.Append(context.Background(), events); err != nil {
		t.Fatalf("append session events: %v", err)
	}
	if err := handle.Flush(context.Background()); err != nil {
		t.Fatalf("flush session events: %v", err)
	}
}

// TestScheduleResolveAgentRestoresAClosedSession is DSH's reminder hook: a
// delivery restores the persisted Session and returns its live Agent.
func TestScheduleResolveAgentRestoresAClosedSession(t *testing.T) {
	workspace := t.TempDir()
	root := reminderBench(t, workspace)
	transport := newRecordingTransport()
	server := startServer(t, root, transport, Options{})
	if _, err := server.Initialize(protocol.InitializeParams{CWD: workspace, Provider: "mock", Model: "mock"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}

	const sessionID = "reminder-target"
	persistClosedSession(t, root, workspace, sessionID)

	agent, err := resolveReminder(t, root, sessionID)
	if err != nil {
		t.Fatalf("resolve reminder: %v", err)
	}
	if agent == nil || string(agent.Session().ID()) != sessionID {
		t.Fatalf("resolved agent = %v", agent)
	}
	// The restored Session is marked for the SDK, so a later session/resume
	// adopts it instead of opening a second Agent.
	if err := server.Resume(protocol.SessionResumeParams{SessionID: sessionID}); err != nil {
		t.Fatalf("resume the restored session: %v", err)
	}
	registry, _ := cordis.Get(root, coreagent.Key)
	live, ok := registry.Get(session.SessionID(sessionID))
	if !ok || live != agent {
		t.Fatalf("resume opened a second Agent: %v", live)
	}
	// The second resolve returns the same live Agent.
	again, err := resolveReminder(t, root, sessionID)
	if err != nil {
		t.Fatalf("second resolve: %v", err)
	}
	if again != agent {
		t.Fatal("the second resolve returned a different Agent")
	}
}

// TestScheduleResolveAgentRejectsAfterShutdown is DSH's `if (this.shuttingDown)
// throw new Error('SDK server is shutting down')`.
func TestScheduleResolveAgentRejectsAfterShutdown(t *testing.T) {
	workspace := t.TempDir()
	root := reminderBench(t, workspace)
	transport := newRecordingTransport()
	server := startServer(t, root, transport, Options{})
	if _, err := server.Initialize(protocol.InitializeParams{CWD: workspace, Provider: "mock", Model: "mock"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	// Shutdown removes the server's listeners, so the hook itself is gone; the
	// dispatch then falls through to the terminal exactly like DSH's disposed
	// server would not answer.
	if err := server.Shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if agent, err := resolveReminder(t, root, "after-shutdown"); err == nil && agent != nil {
		t.Fatal("a shut-down server still restored a session")
	}
}

// TestScheduleResolveAgentWaitsForInitialization is DSH's `await
// this.initialization.promise`: a delivery before the handshake settles once the
// server initializes.
func TestScheduleResolveAgentWaitsForInitialization(t *testing.T) {
	workspace := t.TempDir()
	root := reminderBench(t, workspace)
	transport := newRecordingTransport()
	server := startServer(t, root, transport, Options{})
	const sessionID = "early-reminder"
	persistClosedSession(t, root, workspace, sessionID)

	type outcome struct {
		agent coreagent.Agent
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		agent, err := resolveReminder(t, root, sessionID)
		done <- outcome{agent: agent, err: err}
	}()
	// The hook is waiting on initialization; finishing the handshake releases it.
	if _, err := server.Initialize(protocol.InitializeParams{CWD: workspace, Provider: "mock", Model: "mock"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	result := <-done
	if result.err != nil {
		t.Fatalf("resolve reminder: %v", result.err)
	}
	if result.agent == nil || string(result.agent.Session().ID()) != sessionID {
		t.Fatalf("resolved agent = %v", result.agent)
	}
}
