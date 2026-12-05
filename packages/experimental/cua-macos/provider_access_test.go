// Ports of the launch-consent, cancellation and ended-Agent cases of DSH
// packages/experimental/cua-macos/tests/provider-lifecycle.spec.ts.

package cuamacos

import (
	"context"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
)

// userAnswer is one answer to the user questions request.
type userAnswer = userquestions.AskUserQuestionAnswer

// answerQuestions mounts user questions and answers every request.
func (f *providerFixture) answerQuestions(listen func(c context.Context) (userquestions.AskUserQuestionAnswer, error)) {
	f.t.Helper()
	if fiber, err := f.ctx.Plugin(&userquestions.Plugin{}, nil); err != nil || fiber.State() != cordis.Active {
		f.t.Fatalf("user questions: %v", err)
	}
	_, err := userquestions.OnRequest(f.ctx, func(c context.Context, _ userquestions.AskUserQuestionRequestEvent, _ func() (userquestions.AskUserQuestionAnswer, error)) (userquestions.AskUserQuestionAnswer, error) {
		return listen(c)
	})
	mustDo(f.t, err)
}

// selectApplication is DSH `selectApplication`: a session approval of the
// Fixture application without a configured grant.
func (f *providerFixture) selectApplication() {
	f.t.Helper()
	f.answerQuestions(func(context.Context) (userAnswer, error) { return accessAnswer("Allow for this session"), nil })
	f.native.resolve(map[string]any{"appHandle": "app-one", "name": "Fixture", "running": true, "authorization": pendingAuthorization})
	if selected := f.execute("getApp", map[string]any{"selector": "Fixture"}); selected.IsError {
		f.t.Fatalf("select: %s", contentText(selected))
	}
}

func accessAnswer(choice string) userquestions.AskUserQuestionAnswer {
	return userquestions.AskUserQuestionAnswer{Answers: []userquestions.AskUserQuestionAnswerItem{{ID: "cua-app-access", Selected: []string{choice}}}}
}

func methodsOf(calls []nativeCall) []string {
	methods := []string{}
	for _, call := range calls {
		methods = append(methods, call.method)
	}
	return methods
}

var pendingAuthorization = map[string]any{"id": strings.Repeat("a", 64), "name": "Fixture", "executablePath": "/fixture/app", "persistable": false}

func TestObtainsAnAnswerBeforeAStoppedApplicationCanLaunch(t *testing.T) {
	for _, choice := range []string{"Allow for this session", "Deny"} {
		t.Run(choice, func(t *testing.T) {
			f := setupProvider(t, nil)
			asked := make(chan struct{})
			answer := make(chan userquestions.AskUserQuestionAnswer, 1)
			f.answerQuestions(func(c context.Context) (userquestions.AskUserQuestionAnswer, error) {
				close(asked)
				select {
				case value := <-answer:
					return value, nil
				case <-c.Done():
					return accessAnswer("Deny"), nil
				}
			})
			f.native.setFallback(func(method string, _ map[string]any) (any, error) {
				if method == "getApp" {
					return map[string]any{"appHandle": "pending-app", "name": "Fixture", "running": false, "authorization": pendingAuthorization}, nil
				}
				return map[string]any{"appHandle": "pending-app", "name": "Fixture", "running": true}, nil
			})
			pending := make(chan tools.ToolExecutionResult, 1)
			go func() { pending <- f.execute("getApp", map[string]any{"selector": "Fixture"}) }()
			<-asked
			if got := methodsOf(f.native.recorded()); !reflect.DeepEqual(got, []string{"getApp"}) {
				t.Fatalf("before the answer: %v", got)
			}
			answer <- accessAnswer(choice)
			result := <-pending
			if result.IsError != (choice == "Deny") {
				t.Fatalf("result: %s", contentText(result))
			}
			want := []string{"getApp", "launchApp"}
			if choice == "Deny" {
				want = []string{"getApp"}
				if info := errorInfo(result); info.Name != "NativeError" || info.Code != "APP_ACCESS_DENIED" {
					t.Fatalf("info: %+v", info)
				}
			} else if value := valueOf(t, result).(map[string]any); value["appHandle"] != "pending-app" || value["running"] != true {
				t.Fatalf("value: %v", value)
			}
			if got := methodsOf(f.native.recorded()); !reflect.DeepEqual(got, want) {
				t.Fatalf("native methods: %v", got)
			}
		})
	}
}

func TestRejectsALaunchResultThatChangesTheApprovedHandle(t *testing.T) {
	f := setupProvider(t, nil)
	f.answerQuestions(func(context.Context) (userquestions.AskUserQuestionAnswer, error) {
		return accessAnswer("Allow for this session"), nil
	})
	f.native.resolve(map[string]any{"appHandle": "pending-app", "name": "Fixture", "running": false, "authorization": pendingAuthorization})
	f.native.resolve(map[string]any{"appHandle": "another-app", "name": "Fixture", "running": true})
	result := f.execute("getApp", map[string]any{"selector": "Fixture"})
	if !result.IsError {
		t.Fatal("a changed launch handle was accepted")
	}
	if info := errorInfo(result); info.Name != "NativeError" || info.Code != "NATIVE_PROTOCOL" {
		t.Fatalf("info: %+v", info)
	}
	if !strings.Contains(contentText(result), "another handle") {
		t.Fatalf("content: %s", contentText(result))
	}
}

func TestClassifiesNativeCancellationByWhetherTheCallerCancelled(t *testing.T) {
	for _, callerCancelled := range []bool{true, false} {
		t.Run(map[bool]string{true: "caller", false: "native"}[callerCancelled], func(t *testing.T) {
			f := setupProvider(t, nil)
			f.execute("listApps", map[string]any{})
			signal, cancel := context.WithCancel(context.Background())
			defer cancel()
			f.native.next(func(string, map[string]any) (any, error) {
				if callerCancelled {
					cancel()
				}
				return nil, &wireFailure{"NATIVE_CANCELLED", "Operation cancelled; inspect fresh state before retrying input"}
			})
			result := f.executeWith(f.agent, signal, "listApps", map[string]any{})
			if !result.IsError {
				t.Fatal("a cancelled operation succeeded")
			}
			want := tools.ToolErrorInfo{Name: "NativeError", Code: "NATIVE_CANCELLED"}
			if callerCancelled {
				want = tools.ToolErrorInfo{Name: "AbortError", Code: "ABORTED"}
			}
			if info := errorInfo(result); info.Name != want.Name || info.Code != want.Code {
				t.Fatalf("info: %+v", info)
			}
		})
	}
}

func TestRejectsAnEndedAgentWithPriorHelperAcquisition(t *testing.T) {
	for _, acquired := range []bool{false, true} {
		t.Run(map[bool]string{true: "acquired", false: "unacquired"}[acquired], func(t *testing.T) {
			f := setupProvider(t, nil)
			agents, ok := cordis.Get(f.ctx, coreagent.Key)
			if !ok {
				t.Fatal("agents service missing")
			}
			handle, err := agents.Create(f.ctx, coreagent.CreateAgentOptions{SessionID: session.SessionID("native-ended"), Meta: &coreagent.CreateAgentMeta{Cwd: f.t.TempDir()}})
			mustDo(t, err)
			if acquired {
				f.executeWith(handle.Agent, context.Background(), "listApps", map[string]any{})
			}
			mustDo(t, handle.Dispose())
			requests := len(f.native.recorded())
			result := f.executeWith(handle.Agent, context.Background(), "listApps", map[string]any{})
			if !result.IsError {
				t.Fatal("an ended Agent reached the helper")
			}
			if info := errorInfo(result); info.Name != "ToolContextUnavailableError" || info.Code != "TOOL_CONTEXT_UNAVAILABLE" {
				t.Fatalf("info: %+v", info)
			}
			if !strings.Contains(contentText(result), "agent has been disposed") {
				t.Fatalf("content: %s", contentText(result))
			}
			want := 0
			if acquired {
				want = 1
			}
			if got := f.native.channelCount(); got != want {
				t.Fatalf("channels: %d", got)
			}
			if got := len(f.native.recorded()); got != requests {
				t.Fatalf("requests after disposal: %d, before %d", got, requests)
			}
		})
	}
}
