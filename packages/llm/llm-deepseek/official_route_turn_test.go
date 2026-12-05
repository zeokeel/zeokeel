// Port of DSH packages/llm/llm-deepseek/tests/official-route-turn.spec.ts: a
// turn on the official endpoint with an unusable key records the prompt and
// fails the request, without any network I/O.

package llmdeepseek_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	llmdeepseekapikey "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek-api-key"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

// mountRow activates one plugin and fails unless it becomes active.
func mountRow(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s: %v (%v)", plugin.Name(), fiber.State(), fiber.Error())
	}
}

func TestRecordsThePromptAndFailsAMalformedOfficialKey(t *testing.T) {
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	t.Setenv("DEEPSEEK_API_KEY", "invalid\nheader")
	var requests int
	previous := llmdeepseekapikey.HTTPClient
	llmdeepseekapikey.HTTPClient = doerFunc(func(*http.Request) (*http.Response, error) {
		requests++
		return nil, http.ErrHandlerTimeout
	})
	t.Cleanup(func() { llmdeepseekapikey.HTTPClient = previous })

	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	mountRow(t, root, deepseekauth.Plugin{}, nil)
	mountRow(t, root, llmdeepseekapikey.Plugin{}, map[string]any{})
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create(session.SessionID("malformed-official-key"),
		&coreagent.AgentOptions{Provider: "deepseek-official", Model: "deepseek-flash"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("hello")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
	events := agent.Session().SnapshotEvents(0, -1)
	prompted := false
	var attempt *session.SessionEvent
	for index := range events {
		switch events[index].Type {
		case "user/message":
			prompted = true
		case session.EventAssistantAttempt:
			attempt = &events[index]
		}
	}
	if !prompted {
		t.Fatal("the prompt was not recorded")
	}
	if attempt == nil {
		t.Fatal("no assistant/attempt event")
	}
	data, err := session.DecodeData[session.AssistantAttemptData](*attempt)
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Stream) == 0 {
		t.Fatal("the attempt recorded no chunks")
	}
	final := data.Stream[len(data.Stream)-1].Chunk
	if final == nil || final.Type != llm.ChunkFinish || final.Reason == nil ||
		final.Reason.Kind != llm.FinishError || final.Reason.Failure == nil ||
		final.Reason.Failure.Code != llm.InvalidCredentialCode {
		t.Fatalf("attempt finished with %+v", final)
	}
	if requests != 0 {
		t.Fatalf("a malformed key still issued %d HTTP request(s)", requests)
	}
}
