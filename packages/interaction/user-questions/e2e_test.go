// End-to-end test (Go-only): `userQuestions/answer` and the
// `userQuestions/attachWait` stream over the real Gateway, with the
// canonical `agent` lookup resolved by the real `agents` registry.

package userquestions

import (
	"context"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func TestE2EUserQuestionsOverTheGateway(t *testing.T) {
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: sessionprojection.Plugin{}},
		gatewaytest.Step{Plugin: &coreagent.Plugin{}},
		gatewaytest.Step{Plugin: remoteaccess.Plugin{}},
		gatewaytest.Step{Plugin: &Plugin{}},
	)
	service, _ := cordis.Get(h.Root, Key)
	agents, _ := cordis.Get(h.Root, coreagent.Key)
	store, _ := cordis.Get(h.Root, session.Key)
	s, err := store.Create(h.Root, "uq-agent", nil)
	if err != nil {
		t.Fatal(err)
	}
	agent := &liveAgent{Stub: agenttest.WithSession(h.Root, s)}
	if _, err := agents.Register(h.Root, agent); err != nil {
		t.Fatal(err)
	}

	// attachWait: one remaining-duration frame, then the stream ends when the
	// answer settles the wait.
	release := make(chan struct{})
	if _, err := OnRequest(h.Root, func(c context.Context, _ AskUserQuestionRequestEvent, _ func() (AskUserQuestionAnswer, error)) (AskUserQuestionAnswer, error) {
		<-release
		return batch, nil
	}); err != nil {
		t.Fatal(err)
	}
	result := askTimedAsync(service, AskUserQuestionRequest{Agent: agent, Questions: timedQuestions}, timedCallID, 60_000)
	waitFor(t, func() bool { return service.hasWait(agent, timedCallID) })
	mux := h.Dial(t)
	mux.Open("s1", "userQuestions/attachWait", `{"agentId":"uq-agent","callId":"ask-timed"}`)
	if frame := mux.Read(); !strings.Contains(frame, `"remainingMs":`) {
		t.Fatalf("frame = %s", frame)
	}
	close(release)
	if r := await(t, result); r.err != nil || r.result.Answer == nil {
		t.Fatalf("result = %+v", r)
	}
	if frame := mux.Read(); strings.Contains(frame, `"remainingMs":`) || !strings.Contains(frame, `"s1"`) {
		t.Fatalf("end frame = %s", frame)
	}

	// answer: a continued question takes the batch once.
	askInLog(t, agent, "late-call")
	continueInLog(t, agent, "late-call")
	args := `{"agentId":"uq-agent","callId":"late-call","answer":{"answers":[{"id":"scope","selected":["Tool only"]}]}}`
	status, body := h.Call(t, "userQuestions/answer", args)
	if status != 200 || body != gatewaytest.Value(`true`) {
		t.Fatalf("%d %s", status, body)
	}
	status, body = h.Call(t, "userQuestions/answer", args)
	// DSH carries a thrown UserQuestionError as `gateway/internal`.
	if !strings.Contains(body, `"code":"gateway/internal","message":"a reply is already queued for this question"`) {
		t.Fatalf("%d %s", status, body)
	}
	status, body = h.Call(t, "userQuestions/answer", `{"agentId":"uq-agent","callId":"unknown","answer":{"answers":[]}}`)
	if status != 200 || body != gatewaytest.Value(`false`) {
		t.Fatalf("%d %s", status, body)
	}
	if len(agent.steers()) != 1 {
		t.Fatal("steers")
	}
}
