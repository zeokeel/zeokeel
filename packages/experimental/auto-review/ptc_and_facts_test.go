// Port of DSH packages/experimental/auto-review/tests/auto-review.spec.ts
// (describes 'PTC and bypass semantics' and 'logged-fact failures').

package autoreview

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

func TestReviewsOneStartedInnerCallFromItsBindingSchemaAndPreservesTheRawFinalDenyReason(t *testing.T) {
	rawReason := "  exact \"scope\" was not authorized\nretry with a narrower target  "
	response, _ := json.Marshal(map[string]any{"risk": "medium", "decision": "deny", "reason": rawReason})
	h := newHarness(t, []reviewScript{chunks(decisionChunks(string(response)))})
	probe := h.registerProbe("probe")
	s, agent := h.autoSession("ptc-inner")
	h.setApprovalPolicy(s, userapproval.PolicyNever)
	appendHeader(t, s, nil)
	appendUser(t, s, "inspect only", userSource())
	appendAssistant(t, s, []llm.ContentBlock{toolCall("outer", tools.RunCodeName, `{"code":"probe()"}`)}, 1, 1)
	appendNativeCall(t, s, "outer", tools.RunCodeName, `{"code":"probe()"}`, 1, 1)
	parameters := `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`
	appendPtcStart(t, s, "outer", "outer", "outer:code:0", "probe", `{"path":"inside"}`)
	binding := schema("probe", "logged inner description", parameters)

	result := h.execute(call{
		callID: "outer:code:0", rootCallID: "outer", parent: parentToken(), schema: &binding,
		arguments: map[string]any{"path": "inside"}, agent: agent,
	})

	if probe.count() != 0 {
		t.Fatal("probe ran")
	}
	message := `Auto review rejected tool "probe"; its body was not executed`
	if !result.IsError || errorMessage(result) != message ||
		!reflect.DeepEqual(errorInfo(result), &tools.ToolErrorInfo{Name: AUTO_REVIEW_DENIED_ERROR_NAME, Code: AUTO_REVIEW_DENIED_CODE, Reason: rawReason}) ||
		len(result.Content) != 1 || result.Content[0].Text != "Error: "+message {
		t.Fatalf("result = %+v (%+v)", result, errorInfo(result))
	}
	sec := requestSections(t, h.adapter.recorded()[0])
	if !reflect.DeepEqual(sec.pending, map[string]any{
		"mode": "ptc-inner", "name": "probe", "description": "logged inner description",
		"parameters": jsonValue(t, parameters), "arguments": map[string]any{"path": "inside"},
	}) {
		t.Fatalf("pending = %v", sec.pending)
	}
	if !containsMatch(sec.history, map[string]any{"mode": "native", "name": tools.RunCodeName, "arguments": `{"code":"probe()"}`}) ||
		containsMatch(sec.history, map[string]any{"mode": "ptc-inner", "name": "probe"}) {
		t.Fatalf("history = %v", sec.history)
	}
	for _, entry := range sec.history {
		if _, ok := entry["seq"]; ok {
			t.Fatalf("history entry carries seq: %v", entry)
		}
	}
}

func TestScopesReusedPTCRootAndSubCallIDsToTheOpenStep(t *testing.T) {
	h := newHarness(t, []reviewScript{chunks(decisionChunks(`{"risk":"low","decision":"allow"}`))})
	probe := h.registerProbe("probe")
	s, agent := h.autoSession("ptc-reused-call-id")
	outer, sub := "reused-outer", "reused-outer:code:0"
	appendTurnStart(t, s, 1)
	appendHeader(t, s, nil)
	appendAssistant(t, s, []llm.ContentBlock{toolCall(outer, tools.RunCodeName, `{"code":"old"}`)}, 1, 1)
	appendNativeCall(t, s, outer, tools.RunCodeName, `{"code":"old"}`, 1, 1)
	appendPtcStart(t, s, outer, outer, sub, "probe", `{"path":"old"}`)
	appendEvent(t, s, "tool/ptc-dispatch", map[string]any{
		"rootCallId": outer, "parentCallId": outer, "subCallId": sub, "name": "probe",
		"arguments": map[string]any{"path": "old"}, "isError": false,
		"content": []any{map[string]any{"type": "text", "text": "old result"}},
	}, nil)
	appendToolResult(t, s, outer, "old outer result", 1, 1)
	appendStepEnd(t, s, 1, 1)
	appendAssistant(t, s, []llm.ContentBlock{toolCall(outer, tools.RunCodeName, `{"code":"current"}`)}, 1, 2)
	appendNativeCall(t, s, outer, tools.RunCodeName, `{"code":"current"}`, 1, 2)
	appendPtcStart(t, s, outer, outer, sub, "probe", `{"path":"current"}`)
	binding := schema("probe", "current inner description", `{"type":"object"}`)

	result := h.execute(call{
		callID: sub, rootCallID: outer, parent: parentToken(), schema: &binding,
		arguments: map[string]any{"path": "current"}, agent: agent,
	})

	if result.IsError || probe.count() != 1 || len(h.adapter.recorded()) != 1 {
		t.Fatalf("result = %+v, runs = %d", result.Error, probe.count())
	}
	sec := requestSections(t, h.adapter.recorded()[0])
	var inner []map[string]any
	for _, entry := range sec.history {
		if entry["mode"] == "ptc-inner" {
			inner = append(inner, entry)
		}
	}
	if !reflect.DeepEqual(inner, []map[string]any{{
		"kind": "tool-call", "role": "fact", "mode": "ptc-inner", "name": "probe", "arguments": "{\n  \"path\": \"old\"\n}",
	}}) {
		t.Fatalf("inner = %v", inner)
	}
	if !reflect.DeepEqual(sec.pending, map[string]any{
		"mode": "ptc-inner", "name": "probe", "description": "current inner description",
		"parameters": map[string]any{"type": "object"}, "arguments": map[string]any{"path": "current"},
	}) {
		t.Fatalf("pending = %v", sec.pending)
	}
}

func TestDoesNotReviewUnscopedNonAutoOrOuterRunCodeExecutions(t *testing.T) {
	h := newHarness(t, nil)
	probe := h.registerProbe("probe")
	ordinary := h.createSession("ordinary", h.workspace)
	_, autoAgent := h.autoSession("outer-run-code")

	if result := h.execute(call{callID: "without-agent", arguments: map[string]any{}}); result.IsError {
		t.Fatalf("without agent: %+v", result.Error)
	}
	if result := h.execute(call{callID: "ordinary", arguments: map[string]any{}, agent: h.agentFor(ordinary)}); result.IsError {
		t.Fatalf("ordinary: %+v", result.Error)
	}
	result, err := tooltestkit.ExecuteModelToolFixture(h.root, tooltestkit.ModelToolFixtureInput{
		CallID: "outer-run-code", Name: tools.RunCodeName, Arguments: json.RawMessage(`{"code":"return 1"}`),
		Signal: context.Background(), Agent: autoAgent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatalf("run_code = %+v", result)
	}
	if probe.count() != 2 || len(h.adapter.recorded()) != 0 {
		t.Fatalf("runs = %d, requests = %d", probe.count(), len(h.adapter.recorded()))
	}
}

func TestFailsClosedForMissingAmbiguousOrConflictingNativeFacts(t *testing.T) {
	probeHeader := func(t *testing.T, s *session.Session) { appendHeader(t, s, []llm.ToolSchema{probeSchema()}) }
	cases := []struct {
		id      string
		prepare func(t *testing.T, s *session.Session, callID string)
	}{
		{"missing-header", func(t *testing.T, s *session.Session, callID string) {
			probeCallChain(t, s, callID)
		}},
		{"empty-provider", func(t *testing.T, s *session.Session, callID string) {
			appendHeaderRoute(t, s, []llm.ToolSchema{probeSchema()}, "", "m")
			probeCallChain(t, s, callID)
		}},
		{"empty-model", func(t *testing.T, s *session.Session, callID string) {
			appendHeaderRoute(t, s, []llm.ToolSchema{probeSchema()}, "review", "")
			probeCallChain(t, s, callID)
		}},
		{"closed-current-step", func(t *testing.T, s *session.Session, callID string) {
			probeHeader(t, s)
			probeCallChain(t, s, callID)
			appendStepEnd(t, s, 1, 1)
		}},
		{"missing-current-surface", func(t *testing.T, s *session.Session, callID string) {
			probeHeader(t, s)
			appendEvent(t, s, session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
			appendNativeCall(t, s, callID, "probe", `{}`, 1, 1)
		}},
		{"missing-current-log", func(t *testing.T, s *session.Session, callID string) {
			probeHeader(t, s)
			appendAssistant(t, s, []llm.ContentBlock{toolCall(callID, "probe", `{}`)}, 1, 1)
		}},
		{"duplicate-current-log", func(t *testing.T, s *session.Session, callID string) {
			probeHeader(t, s)
			probeCallChain(t, s, callID)
			appendNativeCall(t, s, callID, "probe", `{}`, 1, 1)
		}},
		{"duplicate-current-surface", func(t *testing.T, s *session.Session, callID string) {
			probeHeader(t, s)
			block := toolCall(callID, "probe", `{}`)
			appendAssistant(t, s, []llm.ContentBlock{block, block}, 1, 1)
			appendNativeCall(t, s, callID, "probe", `{}`, 1, 1)
		}},
		{"wrong-current-name", func(t *testing.T, s *session.Session, callID string) {
			probeHeader(t, s)
			appendAssistant(t, s, []llm.ContentBlock{toolCall(callID, "other", `{}`)}, 1, 1)
			appendNativeCall(t, s, callID, "other", `{}`, 1, 1)
		}},
		{"wrong-current-arguments", func(t *testing.T, s *session.Session, callID string) {
			probeHeader(t, s)
			appendAssistant(t, s, []llm.ContentBlock{toolCall(callID, "probe", `{"other":true}`)}, 1, 1)
			appendNativeCall(t, s, callID, "probe", `{"other":true}`, 1, 1)
		}},
		{"missing-schema", func(t *testing.T, s *session.Session, callID string) {
			appendHeader(t, s, nil)
			probeCallChain(t, s, callID)
		}},
		{"ambiguous-schema", func(t *testing.T, s *session.Session, callID string) {
			appendHeader(t, s, []llm.ToolSchema{probeSchema(), probeSchema()})
			probeCallChain(t, s, callID)
		}},
		{"schema-missing-description", func(t *testing.T, s *session.Session, callID string) {
			appendRawHeader(t, s, map[string]any{
				"config": map[string]any{"provider": "review", "model": "same-model"},
				"tools":  []any{map[string]any{"name": "probe", "parameters": map[string]any{"type": "object"}}},
			})
			probeCallChain(t, s, callID)
		}},
		{"schema-missing-parameters", func(t *testing.T, s *session.Session, callID string) {
			appendRawHeader(t, s, map[string]any{
				"config": map[string]any{"provider": "review", "model": "same-model"},
				"tools":  []any{map[string]any{"name": "probe", "description": "probe"}},
			})
			probeCallChain(t, s, callID)
		}},
		{"visible-log-mismatch", func(t *testing.T, s *session.Session, callID string) {
			probeHeader(t, s)
			appendAssistant(t, s, []llm.ContentBlock{toolCall("historical-mismatch", "shown", `{}`), toolCall(callID, "probe", `{}`)}, 1, 1)
			appendNativeCall(t, s, "historical-mismatch", "logged", `{}`, 1, 1)
			appendNativeCall(t, s, callID, "probe", `{}`, 1, 1)
		}},
		{"missing-historical-log", func(t *testing.T, s *session.Session, callID string) {
			probeHeader(t, s)
			appendAssistant(t, s, []llm.ContentBlock{toolCall("missing-historical", "old", `{}`), toolCall(callID, "probe", `{}`)}, 1, 1)
			appendNativeCall(t, s, callID, "probe", `{}`, 1, 1)
		}},
		{"gapped-visible-log", func(t *testing.T, s *session.Session, callID string) {
			probeHeader(t, s)
			appendAssistant(t, s, []llm.ContentBlock{
				toolCall(callID, "probe", `{}`), toolCall("unstarted-middle", "probe", `{}`), toolCall("impossible-later-start", "probe", `{}`),
			}, 1, 1)
			appendNativeCall(t, s, callID, "probe", `{}`, 1, 1)
			appendNativeCall(t, s, "impossible-later-start", "probe", `{}`, 1, 1)
		}},
		{"unstarted-call-with-ptc-log", func(t *testing.T, s *session.Session, callID string) {
			probeHeader(t, s)
			appendAssistant(t, s, []llm.ContentBlock{
				toolCall(callID, "probe", `{}`), toolCall("unstarted-with-ptc", tools.RunCodeName, `{"code":"probe()"}`),
			}, 1, 1)
			appendNativeCall(t, s, callID, "probe", `{}`, 1, 1)
			appendPtcStart(t, s, "unstarted-with-ptc", "unstarted-with-ptc", "unstarted-with-ptc:code:1", "probe", `{}`)
		}},
		{"ambiguous-visible-log", func(t *testing.T, s *session.Session, callID string) {
			probeHeader(t, s)
			appendAssistant(t, s, []llm.ContentBlock{toolCall("historical-duplicate", "old", `{}`), toolCall(callID, "probe", `{}`)}, 1, 1)
			appendNativeCall(t, s, "historical-duplicate", "old", `{}`, 1, 1)
			appendNativeCall(t, s, "historical-duplicate", "old", `{}`, 1, 1)
			appendNativeCall(t, s, callID, "probe", `{}`, 1, 1)
		}},
	}
	h := newHarness(t, nil)
	probe := h.registerProbe("probe")
	for _, item := range cases {
		s, agent := h.autoSession(item.id)
		callID := item.id + "-call"
		item.prepare(t, s, callID)
		expectReviewFailure(t, item.id, h.execute(call{callID: callID, arguments: map[string]any{}, agent: agent}))
	}
	if probe.count() != 0 || len(h.adapter.recorded()) != 0 {
		t.Fatalf("runs = %d, requests = %d", probe.count(), len(h.adapter.recorded()))
	}
}

func TestReviewsASessionWithoutAHeaderDirectoryUsingTheDeploymentFallback(t *testing.T) {
	h := newHarness(t, []reviewScript{chunks(decisionChunks(`{"risk":"low","decision":"allow"}`))})
	probe := h.registerProbe("probe")
	s := h.createSession("missing-cwd", "")
	h.setAuto(s)
	appendHeader(t, s, []llm.ToolSchema{probeSchema()})
	probeCallChain(t, s, "missing-cwd-call")

	result := h.execute(call{callID: "missing-cwd-call", arguments: map[string]any{}, agent: h.agentFor(s)})

	if result.IsError || probe.count() != 1 || len(h.adapter.recorded()) != 1 {
		t.Fatalf("result = %+v, runs = %d", result.Error, probe.count())
	}
	if env := requestSections(t, h.adapter.recorded()[0]).environment; !reflect.DeepEqual(env, map[string]any{"cwd": h.fallback}) {
		t.Fatalf("environment = %v", env)
	}
}

func TestFailsClosedForMissingAmbiguousOrConflictingPTCFacts(t *testing.T) {
	h := newHarness(t, nil)
	probe := h.registerProbe("probe")
	start := func(arguments, name string) func(t *testing.T, s *session.Session, outer, inner string) {
		return func(t *testing.T, s *session.Session, outer, inner string) {
			appendPtcStart(t, s, outer, outer, inner, name, arguments)
		}
	}
	defaultSchema := schema("probe", "probe", `{"type":"object"}`)
	type ptcCase struct {
		id         string
		starts     func(t *testing.T, s *session.Session, outer, inner string)
		schema     *llm.ToolSchema
		noSchema   bool
		root       string
		name       string
		arguments  any
		hideParent bool
		noParent   bool
	}
	missingParameters := llm.ToolSchema{Name: "probe", Description: "probe"}
	wrongBinding := schema("other", "probe", `{"type":"object"}`)
	cases := []ptcCase{
		{id: "missing-start", starts: func(*testing.T, *session.Session, string, string) {}},
		{id: "start-without-open-step", starts: func(t *testing.T, s *session.Session, outer, inner string) {
			appendStepEnd(t, s, 1, 1)
			appendPtcStart(t, s, outer, outer, inner, "probe", `{}`)
		}},
		{id: "duplicate-start", starts: func(t *testing.T, s *session.Session, outer, inner string) {
			appendPtcStart(t, s, outer, outer, inner, "probe", `{}`)
			appendPtcStart(t, s, outer, outer, inner, "probe", `{}`)
		}},
		{id: "hidden-parent", hideParent: true, starts: start(`{}`, "probe")},
		{id: "missing-parent-log", noParent: true, starts: start(`{}`, "probe")},
		{id: "wrong-root", root: "different-root", starts: start(`{}`, "probe")},
		{id: "wrong-name", name: "probe", starts: start(`{}`, "other")},
		{id: "wrong-arguments", arguments: map[string]any{}, starts: start(`{"other":true}`, "probe")},
		{id: "missing-parameters", schema: &missingParameters, starts: start(`{}`, "probe")},
		{id: "missing-binding-schema", noSchema: true, starts: start(`{}`, "probe")},
		{id: "wrong-binding-name", schema: &wrongBinding, starts: start(`{}`, "probe")},
	}
	for _, item := range cases {
		s, agent := h.autoSession("ptc-" + item.id)
		appendHeader(t, s, nil)
		outer, inner := item.id+"-outer", item.id+"-inner"
		if !item.hideParent {
			appendAssistant(t, s, []llm.ContentBlock{toolCall(outer, tools.RunCodeName, `{"code":"probe()"}`)}, 1, 1)
			if !item.noParent {
				appendNativeCall(t, s, outer, tools.RunCodeName, `{"code":"probe()"}`, 1, 1)
			}
		} else {
			appendEvent(t, s, session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
		}
		item.starts(t, s, outer, inner)
		root := outer
		if item.root != "" {
			root = item.root
		}
		name := "probe"
		if item.name != "" {
			name = item.name
		}
		var arguments any = map[string]any{}
		if item.arguments != nil {
			arguments = item.arguments
		}
		binding := &defaultSchema
		if item.schema != nil {
			binding = item.schema
		}
		if item.noSchema {
			binding = nil
		}
		expectReviewFailure(t, item.id, h.execute(call{
			callID: inner, rootCallID: root, parent: parentToken(), name: name, schema: binding, arguments: arguments, agent: agent,
		}))
	}
	if probe.count() != 0 || len(h.adapter.recorded()) != 0 {
		t.Fatalf("runs = %d, requests = %d", probe.count(), len(h.adapter.recorded()))
	}
}
