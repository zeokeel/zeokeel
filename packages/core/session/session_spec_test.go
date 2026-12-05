// Additional cases from DSH packages/core/session/tests/session.spec.ts
// (the remaining portable behaviours not covered by session_test.go).

package session

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func TestSessionSpecRoundTripsMaxTokensTurnEndReason(t *testing.T) {
	s, err := NewSession("s1", nil, nil, nil, nil)
	mustOK(t, err)
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	_, err = s.Append(EventTurnEnd, TurnEndData{Turn: 1, Reason: TurnEndReason{Kind: "max-tokens"}}, nil)
	mustOK(t, err)
	ends := eventsOfTest(s, EventTurnEnd)
	if len(ends) != 1 {
		t.Fatalf("turn/end = %d", len(ends))
	}
	raw := sfStringify(t, ends[0].Data)
	if raw != `{"turn":1,"reason":{"kind":"max-tokens"}}` {
		t.Fatalf("turn/end data = %s", raw)
	}
	decoded, err := DecodeData[TurnEndData](ends[0])
	mustOK(t, err)
	if decoded.Reason.Kind != "max-tokens" || decoded.Reason.Reason != nil {
		t.Fatalf("reason = %+v", decoded.Reason)
	}
}

func TestSessionSpecRoundTripsAbortedTurnWithCancellationCause(t *testing.T) {
	s, err := NewSession("aborted", nil, nil, nil, nil)
	mustOK(t, err)
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	_, err = s.Append(EventTurnEnd, TurnEndData{Turn: 1, Reason: TurnEndReason{Kind: "aborted", Reason: &TurnEndCancelCause{Kind: "user"}}}, nil)
	mustOK(t, err)
	replayed, err := NewSession("aborted-replay", s.Events(), nil, nil, nil)
	mustOK(t, err)
	original := s.Events()
	for i, event := range original {
		if sfStringify(t, replayed.Events()[i].Data) != sfStringify(t, event.Data) || replayed.Events()[i].Type != event.Type {
			t.Fatalf("replay differs at %d", i)
		}
	}
	ends := eventsOfTest(replayed, EventTurnEnd)
	decoded, err := DecodeData[TurnEndData](ends[len(ends)-1])
	mustOK(t, err)
	if decoded.Reason.Kind != "aborted" || decoded.Reason.Reason == nil || decoded.Reason.Reason.Kind != "user" {
		t.Fatalf("reason = %+v", decoded.Reason)
	}
}

func TestSessionSpecRendersInjectedContextAsPlainUserContent(t *testing.T) {
	s, err := NewSession("s2", nil, nil, nil, nil)
	mustOK(t, err)
	_, err = s.Append(EventUserMessage, llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("file changed: a.ts")}, llm.MessageSource{Kind: "watcher"}), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	_, err = s.Append(EventUserMessage, llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("focus on tests")}, llm.MessageSource{Kind: llm.SourceUser}), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	messages, err := s.DeriveMessages()
	mustOK(t, err)
	if len(messages) != 2 {
		t.Fatalf("messages = %d", len(messages))
	}
	for i, want := range []string{"file changed: a.ts", "focus on tests"} {
		if messages[i].Role != llm.RoleUser || len(messages[i].Content) != 1 || messages[i].Content[0].Text != want {
			t.Fatalf("message %d = %+v", i, messages[i])
		}
	}
}

func TestSessionSpecKeepsTheExactIdentifiedContextMessage(t *testing.T) {
	s, err := NewSession("s2-raw", nil, nil, nil, nil)
	mustOK(t, err)
	message := jv(t, `{"role":"user","id":"ctx","content":[{"type":"text","text":"<system-reminder>Additional instructions from: pkg/AGENTS.md</system-reminder>"}],"source":{"kind":"agent-instructions","form":"instructions","changes":[]}}`)
	event, err := s.Append(EventUserMessage, message, &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	messages, err := s.DeriveMessages()
	mustOK(t, err)
	if len(messages) != 1 || messages[0].ID != "ctx" || messages[0].Content[0].Text != "<system-reminder>Additional instructions from: pkg/AGENTS.md</system-reminder>" {
		t.Fatalf("messages = %+v", messages)
	}
	if source := sfStringify(t, get(event.Data, "source")); source != `{"kind":"agent-instructions","form":"instructions","changes":[]}` {
		t.Fatalf("source = %s", source)
	}
}

func TestSessionSpecRoundTripsReasoningEffort(t *testing.T) {
	valid := `{"type":"request/header","seq":0,"time":1,"data":{"header":{"config":{"provider":"mock","model":"model","reasoningEffort":"adapter-owned"}},"reason":"initial"}}`
	event := ev(t, valid)
	session, err := NewSession("reasoning-effort", []SessionEvent{event}, nil, nil, nil)
	mustOK(t, err)
	stored, ok := session.EventAt(0)
	if !ok || sfStringify(t, stored.ToObject()) != sfStringify(t, event.ToObject()) {
		t.Fatal("the header event must round-trip")
	}
	for _, effort := range []string{`""`, `1`} {
		invalid := ev(t, `{"type":"request/header","seq":0,"time":1,"data":{"header":{"config":{"provider":"mock","model":"model","reasoningEffort":`+effort+`}},"reason":"initial"}}`)
		_, err := NewSession("invalid-reasoning-effort", []SessionEvent{invalid}, nil, nil, nil)
		mustErr(t, err, "seed request/header at index 0 has an invalid reasoningEffort")
	}
}

func TestSessionSpecRoundTripsAdapterDefaults(t *testing.T) {
	valid := `{"type":"request/header","seq":0,"time":1,"data":{"header":{"config":{"provider":"mock","model":"model","maxTokens":256000},"adapterDefaults":{"maxTokens":true}},"reason":"initial"}}`
	event := ev(t, valid)
	session, err := NewSession("adapter-defaults", []SessionEvent{event}, nil, nil, nil)
	mustOK(t, err)
	stored, ok := session.EventAt(0)
	if !ok || sfStringify(t, stored.ToObject()) != sfStringify(t, event.ToObject()) {
		t.Fatal("the header event must round-trip")
	}
	for _, defaults := range []string{`null`, `[]`, `{"unknown":true}`, `{"maxTokens":false}`, `{"reasoningEffort":true}`} {
		invalid := ev(t, `{"type":"request/header","seq":0,"time":1,"data":{"header":{"config":{"provider":"mock","model":"model"},"adapterDefaults":`+defaults+`},"reason":"initial"}}`)
		_, err := NewSession("invalid-adapter-defaults", []SessionEvent{invalid}, nil, nil, nil)
		mustErr(t, err, "invalid adapterDefaults")
	}
}

func TestSessionSpecAttachesHeaderMeta(t *testing.T) {
	root, store := newStore(t)
	depth := 2
	session, err := store.Create(root, "with-meta", &CreateSessionOptions{Meta: &SessionHeaderMeta{
		Cwd: "/work/dir", ParentSession: "parent", Origin: OriginSubagent,
		DelegationDepth: &depth, AgentPreset: "preset", IsSeeded: false,
	}})
	mustOK(t, err)
	header := session.Header()
	if header.Cwd != "/work/dir" || header.ParentSession != "parent" || header.Origin != OriginSubagent ||
		header.DelegationDepth == nil || *header.DelegationDepth != 2 || header.AgentPreset != "preset" {
		t.Fatalf("header = %+v", header)
	}
	side, err := store.Create(root, "side-meta", &CreateSessionOptions{Meta: &SessionHeaderMeta{Origin: OriginSide}})
	mustOK(t, err)
	if side.Header().Origin != OriginSide || side.Header().DelegationDepth != nil {
		t.Fatalf("side header = %+v", side.Header())
	}
}

func TestSessionSpecRejectsInvalidHeaderScalars(t *testing.T) {
	header := func(member string) string {
		if member == "" {
			return `{"version":4,"id":"header-scalars","createdAt":1}`
		}
		return `{"version":4,"id":"header-scalars","createdAt":1,` + member + `}`
	}
	cases := map[string]string{
		"version":         `"version":3`,
		"id":              `"id":"other"`,
		"createdAt":       `"createdAt":-1`,
		"cwd":             `"cwd":"relative/path"`,
		"origin":          `"origin":"unknown"`,
		"delegationDepth": `"delegationDepth":-1`,
		"agentPreset":     `"agentPreset":1`,
		"seedLength":      `"seedLength":0`,
	}
	for name, member := range cases {
		value := jv(t, header(member))
		if _, err := ValidateRestoredSessionHeader("header-scalars", value); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
}

func TestSessionSpecRejectsInvalidEnvelopeFields(t *testing.T) {
	cases := []struct{ name, raw string }{
		{"missing type", `{"seq":0,"time":1,"data":{"turn":1}}`},
		{"missing data", `{"type":"turn/start","seq":0,"time":1}`},
		{"negative seq", `{"type":"turn/start","seq":-1,"time":1,"data":{"turn":1}}`},
		{"fractional time", `{"type":"turn/start","seq":0,"time":1.5,"data":{"turn":1}}`},
		{"extra member", `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1},"extra":true}`},
		{"non-boolean ignorable", `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1},"ignorable":"yes"}`},
	}
	for _, tc := range cases {
		if _, err := EventFromValue(jv(t, tc.raw)); err == nil {
			t.Errorf("%s must be rejected", tc.name)
		} else if !strings.Contains(err.Error(), "invalid event envelope") {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func sfStringify(t testing.TB, value any) string {
	t.Helper()
	snapshot, ok := ToJSONValue(value)
	if !ok {
		t.Fatalf("not a JSON value: %T", value)
	}
	return sf.Stringify(snapshot)
}

func eventsOfTest(s *Session, eventType string) []SessionEvent {
	var out []SessionEvent
	for _, event := range s.Events() {
		if event.Type == eventType {
			out = append(out, event)
		}
	}
	return out
}
