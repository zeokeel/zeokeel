// Wire-shape tests for the named protocol types (DSH types.ts has no spec of
// its own; the shapes are the contract `lib/typert.remote-client.js` and the
// server's notifications speak).

package protocol

import (
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sfpkg "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

func marshal(t *testing.T, value any) string {
	t.Helper()
	payload, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(payload)
}

func TestInitializeResultKeepsTheWireStableIdentity(t *testing.T) {
	want := `{"serverInfo":{"name":"deepseek-harness-sdk-runtime","version":"0.0.1"}}`
	if got := marshal(t, NewInitializeResult()); got != want {
		t.Fatalf("result = %s, want %s", got, want)
	}
}

func TestInitializeParamsOmitAbsentOptionals(t *testing.T) {
	want := `{"cwd":"/work","provider":"deepseek-official","model":"deepseek-chat"}`
	got := marshal(t, InitializeParams{CWD: "/work", Provider: "deepseek-official", Model: "deepseek-chat"})
	if got != want {
		t.Fatalf("params = %s, want %s", got, want)
	}
}

func TestSessionEventNotificationShape(t *testing.T) {
	event := session.SessionEvent{Type: "session/title", Seq: 0, Time: 1767225600000, Data: sfpkg.NewObject("title", "hello")}
	got := marshal(t, SessionEventNotification{SessionID: "s1", Event: event})
	want := `{"sessionId":"s1","event":{"type":"session/title","seq":0,"time":` +
		marshal(t, event.Time) + `,"data":{"title":"hello"}}}`
	if got != want {
		t.Fatalf("notification = %s, want %s", got, want)
	}
}

func TestStatusAndSubagentNotificationShapes(t *testing.T) {
	if got := marshal(t, SessionStatusNotification{SessionID: "s1", Status: SessionStatusRunning}); got != `{"sessionId":"s1","status":"running"}` {
		t.Fatalf("status = %s", got)
	}
	if got := marshal(t, SubagentStartedNotification{ParentSessionID: "p", ChildSessionID: "c"}); got != `{"parentSessionId":"p","childSessionId":"c"}` {
		t.Fatalf("started = %s", got)
	}
	finished := SubagentFinishedNotification{
		Provider:        "in-process",
		AgentID:         "c",
		ParentSessionID: "p",
		ChildSessionID:  "c",
		Status:          RunStatusError,
		StopReason:      subagent.StopMaxTokens,
	}
	want := `{"provider":"in-process","agentId":"c","parentSessionId":"p","childSessionId":"c","status":"error","stopReason":"max-tokens"}`
	if got := marshal(t, finished); got != want {
		t.Fatalf("finished = %s, want %s", got, want)
	}
	finished.LastAssistantMessage = []llm.ContentBlock{llm.TextBlock("done")}
	want = `{"provider":"in-process","agentId":"c","parentSessionId":"p","childSessionId":"c","status":"error","stopReason":"max-tokens","lastAssistantMessage":[{"type":"text","text":"done"}]}`
	if got := marshal(t, finished); got != want {
		t.Fatalf("finished with output = %s, want %s", got, want)
	}
}

func TestQueryCompletedAndApprovalShapes(t *testing.T) {
	completed := SessionQueryCompletedNotification{SessionID: "s1", CommandID: "cmd1", FinalResponse: "hi", FinishReason: "stop"}
	want := `{"sessionId":"s1","commandId":"cmd1","finalResponse":"hi","finishReason":"stop"}`
	if got := marshal(t, completed); got != want {
		t.Fatalf("completed = %s, want %s", got, want)
	}
	callID, reason := "call1", "writes outside the workspace"
	params := ApprovalRequestParams{SessionID: "s1", ToolName: "bash", CallID: &callID, Reason: &reason}
	want = `{"sessionId":"s1","toolName":"bash","callId":"call1","reason":"writes outside the workspace"}`
	if got := marshal(t, params); got != want {
		t.Fatalf("approval params = %s, want %s", got, want)
	}
	if got := marshal(t, ApprovalRequestResult{Outcome: ApprovalAllowedOnce}); got != `{"outcome":"allowed-once"}` {
		t.Fatalf("approval result = %s", got)
	}
}

func TestPromptContentBlockUnion(t *testing.T) {
	durable := NewPromptContentBlock(llm.TextBlock("hello"))
	if got := marshal(t, durable); got != `{"type":"text","text":"hello"}` {
		t.Fatalf("durable = %s", got)
	}
	name := "shot.png"
	encoded := NewPromptContentBlockImage(SdkEncodedImageBlock{
		Type: llm.BlockImage, Data: "AAAA", MimeType: MimePNG, Name: &name,
	})
	want := `{"type":"image","data":"AAAA","mimeType":"image/png","name":"shot.png"}`
	if got := marshal(t, encoded); got != want {
		t.Fatalf("encoded = %s, want %s", got, want)
	}

	var decoded SdkPromptContentBlock
	if err := json.Unmarshal([]byte(want), &decoded); err != nil {
		t.Fatalf("decode encoded: %v", err)
	}
	if decoded.Encoded == nil || decoded.Encoded.MimeType != MimePNG || decoded.Encoded.Data != "AAAA" {
		t.Fatalf("decoded encoded = %+v", decoded)
	}
	var attachment SdkPromptContentBlock
	raster := `{"type":"image","attachment":{"attachmentId":"att_1","mediaType":"image/png","width":2,"height":2,"bytes":3}}`
	if err := json.Unmarshal([]byte(raster), &attachment); err != nil {
		t.Fatalf("decode durable image: %v", err)
	}
	if attachment.Encoded != nil || attachment.Block.Type != llm.BlockImage {
		t.Fatalf("durable image = %+v", attachment)
	}
	if attachment.Block.Image == nil || attachment.Block.Image.AttachmentID != "att_1" {
		t.Fatalf("durable image ref = %+v", attachment.Block.Image)
	}
}

func TestUserQuestionResultUnion(t *testing.T) {
	dismissed := SdkUserQuestionResult{Cancelled: true}
	if got := marshal(t, dismissed); got != `{"cancelled":true}` {
		t.Fatalf("dismissed = %s", got)
	}
	answer := SdkUserQuestionResult{Answer: userquestions.AskUserQuestionAnswer{
		Answers: []userquestions.AskUserQuestionAnswerItem{{ID: "q1", Selected: []string{"yes"}}},
	}}
	want := `{"answers":[{"id":"q1","selected":["yes"]}]}`
	if got := marshal(t, answer); got != want {
		t.Fatalf("answer = %s, want %s", got, want)
	}
	var decoded SdkUserQuestionResult
	if err := json.Unmarshal([]byte(want), &decoded); err != nil {
		t.Fatalf("decode answer: %v", err)
	}
	if decoded.Cancelled || len(decoded.Answer.Answers) != 1 || decoded.Answer.Answers[0].Selected[0] != "yes" {
		t.Fatalf("decoded answer = %+v", decoded)
	}
	if err := json.Unmarshal([]byte(`{"cancelled":true}`), &decoded); err != nil {
		t.Fatalf("decode dismissal: %v", err)
	}
	if !decoded.Cancelled {
		t.Fatalf("decoded dismissal = %+v", decoded)
	}
}

func TestSessionQueryResultVariants(t *testing.T) {
	prompt := NewPromptQueryResult(SessionPromptResult{MessageID: "m1"})
	if got := marshal(t, prompt); got != `{"kind":"prompt","messageId":"m1"}` {
		t.Fatalf("prompt = %s", got)
	}
	execution := commands.CommandExecution{CommandID: "cmd1", Result: commands.SuccessSilent()}
	command := NewCommandQueryResult(execution)
	want := `{"kind":"command","execution":{"commandId":"cmd1","result":{"kind":"success"}}}`
	if got := marshal(t, command); got != want {
		t.Fatalf("command = %s, want %s", got, want)
	}
}

func TestMethodTablesMatchTheDSHDeclarationOrder(t *testing.T) {
	want := []string{
		"initialize", "session/prompt", "session/query", "session/resume",
		"session/wait", "session/working-directory/get", "session/working-directory/set", "shutdown",
	}
	if len(RequestMethods) != len(want) {
		t.Fatalf("request methods = %v", RequestMethods)
	}
	for i := range want {
		if RequestMethods[i] != want[i] {
			t.Fatalf("request methods = %v, want %v", RequestMethods, want)
		}
	}
	notifications := []string{
		"user-question.cancelled", "session.event", "session.status",
		"session.query.completed", "subagent.started", "subagent.finished",
	}
	if len(NotificationMethods) != len(notifications) {
		t.Fatalf("notification methods = %v", NotificationMethods)
	}
	for i := range notifications {
		if NotificationMethods[i] != notifications[i] {
			t.Fatalf("notification methods = %v, want %v", NotificationMethods, notifications)
		}
	}
}
