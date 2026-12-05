// Port of DSH packages/core/agent-loop/tests/shutdown-drain.spec.ts: root-fiber
// shutdown drains buffered session events durably, in both mount orders
// (backend before the loop, and the loop before the backend).

package agentloop

import (
	"context"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
)

func TestShutdownDrainPersistsBufferedTurnEventsWithoutAFlush(t *testing.T) {
	for _, order := range []string{"backend-first", "loop-first"} {
		t.Run(order, func(t *testing.T) {
			dir := t.TempDir()
			root := cordis.Root()
			h := mountHarnessServices(t, root, nil)
			if _, err := h.llm.RegisterAdapter(root, []string{"mock"}, newMockAdapter(chunksEntry(textResponse("done")))); err != nil {
				t.Fatal(err)
			}
			backend := pluginEntry{sessionpersistencejsonl.Plugin{}, map[string]any{"root": dir, "compression": "none"}}
			loop := pluginEntry{&Plugin{}, map[string]any{
				"agents": []any{}, "maxParallelToolCalls": float64(DefaultMaxParallelToolCalls),
			}}
			if order == "backend-first" {
				mount(t, root, backend, loop)
			} else {
				mount(t, root, loop, backend)
			}
			handle, err := h.agents.Create(root, coreagent.CreateAgentOptions{
				SessionID:    "shutdown-drain",
				AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
			})
			if err != nil {
				t.Fatal(err)
			}
			send(t, handle.Agent, "q")
			waitIdle(t, handle.Agent)
			// No explicit flush and no agent dispose: root teardown must drain.
			if err := root.DisposeAll(); err != nil {
				t.Fatal(err)
			}

			verify := cordis.Root()
			defer func() { _ = verify.DisposeAll() }()
			if _, err := verify.Plugin(sessionpersistencejsonl.Plugin{}, map[string]any{"root": dir, "compression": "none"}); err != nil {
				t.Fatal(err)
			}
			persistence, ok := cordis.Get(verify, sessionpersistence.Key)
			if !ok {
				t.Fatal("verification backend missing")
			}
			reader, err := persistence.Open(context.Background(), "shutdown-drain", sessionpersistence.AccessRead)
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			result, err := reader.Read(context.Background(), 0, sessionpersistence.ReadAll)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if err := reader.Close(); err != nil {
				t.Fatal(err)
			}
			if len(result.Events) == 0 {
				t.Fatal("no stored events")
			}
			last := result.Events[len(result.Events)-1]
			if last.Type != session.EventTurnEnd {
				t.Fatalf("last event = %q (all: %v)", last.Type, storedTypes(result.Events))
			}
			if reason := decode[session.TurnEndData](t, last).Reason; reason.Kind != session.TurnEndCompleted {
				t.Fatalf("turn/end reason = %+v", reason)
			}
		})
	}
}
