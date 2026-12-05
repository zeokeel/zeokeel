// Port of DSH packages/core/session/tests/canonical-envelopes.spec.ts.

package session

import (
	"strings"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const requestHeaderConfig = `{"provider":"mock","model":"mock","maxTokens":1}`
const toolFailure = `{"name":"ToolError","code":"FAILED"}`

func canonicalRequestEvent(t testing.TB, data string) SessionEvent {
	t.Helper()
	return ev(t, `{"type":"request/header","seq":0,"time":1,"data":`+data+`}`)
}

func canonicalToolEvent(t testing.TB, data string) SessionEvent {
	t.Helper()
	return ev(t, `{"type":"tool/result","seq":0,"time":1,"data":`+data+`,"surfaceOp":"append"}`)
}

func canonicalToolData(isError bool) string {
	return `{"turn":1,"step":1,"message":{"role":"tool","id":"m1","content":[],"source":{"kind":"tool","callId":"tool"},"toolCallId":"tool","isError":` + itoaBool(isError) + `}}`
}

func itoaBool(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// envelopeEntry is one persisted event entry path (DSH entryPaths).
type envelopeEntry struct {
	name   string
	accept func(t *testing.T, event SessionEvent) error
}

func intentOf(event SessionEvent) *SurfaceIntent {
	if event.SurfaceOp == nil {
		return nil
	}
	op := *event.SurfaceOp
	return &SurfaceIntent{SurfaceOp: op, SourceEventSeqs: cloneSeqs(event.SourceEventSeqs)}
}

func envelopeEntries() []envelopeEntry {
	return []envelopeEntry{
		{"append", func(t *testing.T, event SessionEvent) error {
			session, err := NewSession("canonical-envelopes", nil, nil, nil, nil)
			if err != nil {
				return err
			}
			_, err = session.Append(event.Type, event.Data, intentOf(event))
			return err
		}},
		{"batch", func(t *testing.T, event SessionEvent) error {
			session, err := NewSession("canonical-envelopes", nil, nil, nil, nil)
			if err != nil {
				return err
			}
			_, err = session.AppendBatch([]SessionEventInput{{Type: event.Type, Data: event.Data, Surface: intentOf(event)}})
			return err
		}},
		{"seed", func(t *testing.T, event SessionEvent) error {
			_, err := NewSession("canonical-envelopes", []SessionEvent{event}, nil, nil, nil)
			return err
		}},
		{"restore", func(t *testing.T, event SessionEvent) error {
			header := SessionHeader{Version: SessionFormatVersion, ID: "canonical-envelopes", CreatedAt: 1}
			_, err := RestoreSession("canonical-envelopes", []SessionEvent{event}, header, 0, SeedDetached, nil)
			return err
		}},
		{"adopt", func(t *testing.T, event SessionEvent) error {
			_, err := AdoptSessionEvent(event)
			return err
		}},
		{"snapshot", func(t *testing.T, event SessionEvent) error {
			_, err := SnapshotSessionEvent(event)
			return err
		}},
	}
}

func TestCanonicalEnvelopesRejectInvalidPayloadOnEveryEntryPath(t *testing.T) {
	type invalidCase struct {
		name  string
		event SessionEvent
		rule  string
	}
	var cases []invalidCase
	for _, data := range []string{`null`, `[]`, `1`, `"invalid"`} {
		cases = append(cases,
			invalidCase{"request data is not an object", canonicalRequestEvent(t, data), "data must be an object"},
			invalidCase{"request header is not an object", canonicalRequestEvent(t, `{"header":`+data+`,"reason":"initial"}`), "header must be an object"},
			invalidCase{"tool data is not an object", canonicalToolEvent(t, data), "data must be an object"},
		)
	}
	cases = append(cases,
		invalidCase{"missing request header", canonicalRequestEvent(t, `{"reason":"initial"}`), "header must be an object"},
		invalidCase{"empty optional request field tools", canonicalRequestEvent(t, `{"header":{"config":`+requestHeaderConfig+`,"tools":[]},"reason":"initial"}`), "must omit empty"},
		invalidCase{"empty optional request field adapterDefaults", canonicalRequestEvent(t, `{"header":{"config":`+requestHeaderConfig+`,"adapterDefaults":{}},"reason":"initial"}`), "must omit empty"},
	)
	for _, system := range []string{`""`, `" "`, `"system"`, `null`, `[]`, `{}`} {
		cases = append(cases, invalidCase{
			"obsolete request header system",
			canonicalRequestEvent(t, `{"header":{"config":`+requestHeaderConfig+`,"system":`+system+`},"reason":"initial"}`),
			"must omit header.system",
		})
	}
	cases = append(cases,
		invalidCase{"successful tool has failure metadata", canonicalToolEvent(t, strings.TrimSuffix(canonicalToolData(false), "}")+`,"error":`+toolFailure+`}`), "error requires"},
	)
	for _, message := range []string{"", `"message":null`, `"message":[]`, `"message":{}`, `"message":{"isError":"true"}`, `"message":{"content":[{"isError":true}]}`} {
		data := `{"turn":1,"step":1` + map[bool]string{true: "", false: "," + message}[message == ""] + `,"error":` + toolFailure + `}`
		cases = append(cases, invalidCase{"malformed tool message with failure metadata", canonicalToolEvent(t, data), "error requires"})
	}
	for _, path := range envelopeEntries() {
		for _, tc := range cases {
			event := tc.event
			if err := path.accept(t, event); err == nil {
				t.Errorf("%s: %s must be rejected", path.name, tc.name)
			} else if !strings.Contains(err.Error(), tc.rule) {
				t.Errorf("%s: %s: error %q does not contain %q", path.name, tc.name, err.Error(), tc.rule)
			} else if !strings.Contains(err.Error(), "seq 0") && !strings.Contains(err.Error(), "index 0") {
				t.Errorf("%s: %s: error %q is not located", path.name, tc.name, err.Error())
			}
			// The candidate must not be mutated by a rejection.
			if sf.Stringify(event.Data) != sf.Stringify(tc.event.Data) {
				t.Errorf("%s: %s: rejected input was mutated", path.name, tc.name)
			}
		}
	}
}

func TestCanonicalEnvelopesAcceptOptionalFieldsOnEveryEntryPath(t *testing.T) {
	events := []SessionEvent{
		canonicalRequestEvent(t, `{"header":{"config":`+requestHeaderConfig+`},"reason":"initial"}`),
		canonicalRequestEvent(t, `{"header":{"config":`+requestHeaderConfig+`,"extension":{"nested":true},"tools":[{"name":"tool","description":"","parameters":{}}],"adapterDefaults":{"maxTokens":true}},"reason":"initial"}`),
		canonicalToolEvent(t, canonicalToolData(false)),
		canonicalToolEvent(t, canonicalToolData(true)),
		canonicalToolEvent(t, strings.TrimSuffix(canonicalToolData(true), "}")+`,"error":`+toolFailure+`}`),
	}
	for _, path := range envelopeEntries() {
		for _, event := range events {
			if err := path.accept(t, event); err != nil {
				t.Errorf("%s must accept %s: %v", path.name, sf.Stringify(event.Data), err)
			}
		}
	}
}

func TestCanonicalEnvelopesPreserveNestedExtras(t *testing.T) {
	events := []SessionEvent{
		canonicalRequestEvent(t, `{"header":{"config":`+requestHeaderConfig+`,"extra":{"nested":[true,null]}},"reason":"initial","extra":["retained"]}`),
		ev(t, `{"type":"system/message","seq":0,"time":1,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"role":"system","id":"m1","content":[],"source":{"kind":"system-prompt","complete":true,"extra":{"nested":true}}},"extra":["retained"]}}`),
	}
	for _, event := range events {
		for _, path := range envelopeEntries() {
			before := sf.Stringify(event.ToObject())
			if err := path.accept(t, event); err != nil {
				t.Errorf("%s must accept %s: %v", path.name, before, err)
			}
			if after := sf.Stringify(event.ToObject()); after != before {
				t.Errorf("%s accepted event gained or lost members: %s -> %s", path.name, before, after)
			}
		}
		session, err := NewSession("canonical-envelopes", []SessionEvent{event}, nil, nil, nil)
		mustOK(t, err)
		stored, ok := session.EventAt(0)
		if !ok || sf.Stringify(stored.ToObject()) != sf.Stringify(event.ToObject()) {
			t.Fatalf("seed changed the event: %s", sf.Stringify(event.ToObject()))
		}
	}
}

func TestCanonicalEnvelopesRejectObsoleteHeaderSystemEvenWhenNull(t *testing.T) {
	event := canonicalRequestEvent(t, `{"header":{"config":`+requestHeaderConfig+`,"system":null},"reason":"initial"}`)
	_, err := AdoptSessionEvent(event)
	mustErr(t, err, "must omit header.system")
}

func TestCanonicalEnvelopesAdoptAssistantMessage(t *testing.T) {
	event := ev(t, `{"type":"assistant/message","seq":0,"time":1,"surfaceOp":"append","data":{"turn":1,"step":1,"stream":[],"message":{"role":"assistant","id":"m1","content":[{"type":"text","text":"answer"}],"source":{"kind":"model","provider":"mock","model":"mock"}}}}`)
	adopted, err := AdoptSessionEvent(event)
	mustOK(t, err)
	if sf.Stringify(adopted.ToObject()) != sf.Stringify(event.ToObject()) {
		t.Fatal("adoption must not normalize the event")
	}
	snapshot, err := SnapshotSessionEvent(event)
	mustOK(t, err)
	if sf.Stringify(snapshot.ToObject()) != sf.Stringify(event.ToObject()) {
		t.Fatal("snapshot must preserve the event")
	}
}

func TestCanonicalEnvelopesRejectNonObjectRestoredRequestConfig(t *testing.T) {
	for _, config := range []string{`null`, `"invalid"`} {
		event := canonicalRequestEvent(t, `{"header":{"config":`+config+`},"reason":"initial"}`)
		_, err := NewSession("canonical-envelopes", []SessionEvent{event}, nil, nil, nil)
		mustErr(t, err, "lacks provider/model")
		_, err = RestoreSession("canonical-envelopes", []SessionEvent{event},
			SessionHeader{Version: SessionFormatVersion, ID: "canonical-envelopes", CreatedAt: 1}, 0, SeedDetached, nil)
		mustErr(t, err, "lacks provider/model")
	}
}

func TestCanonicalEnvelopesCacheRequestHeaderOnlyForAcceptedSnapshots(t *testing.T) {
	session, err := NewSession("canonical-envelopes", nil, nil, nil, nil)
	mustOK(t, err)
	_, err = session.Append(EventRequestHeader, jv(t, `{"header":{"config":`+requestHeaderConfig+`,"tools":[{"name":"tool","description":"","parameters":{}}]},"reason":"initial"}`), nil)
	mustOK(t, err)
	first := session.RequestHeader()
	if first == nil || len(first.Tools) != 1 {
		t.Fatalf("request header = %+v", first)
	}
	if second := session.RequestHeader(); second == nil || len(second.Tools) != 1 || second.Config.Provider != "mock" {
		t.Fatal("an unchanged cache must report the same header")
	}
	_, err = session.Append(EventRequestHeader, jv(t, `{"header":{"config":`+requestHeaderConfig+`,"system":""},"reason":"change"}`), nil)
	mustErr(t, err, "must omit header.system")
	if header := session.RequestHeader(); header == nil || len(header.Tools) != 1 {
		t.Fatal("a rejected append must not change the cache")
	}
	_, err = session.Append(EventRequestHeader, jv(t, `{"header":{"config":`+requestHeaderConfig+`},"reason":"change"}`), nil)
	mustOK(t, err)
	second := session.RequestHeader()
	if second == nil || len(second.Tools) != 0 {
		t.Fatalf("request header = %+v", second)
	}
	if header := session.RequestHeader(); header == nil || header == second || len(header.Tools) != 0 {
		t.Fatal("an accepted append must replace the cache content")
	}
	if len(first.Tools) != 1 {
		t.Fatal("the earlier header snapshot must stay stable")
	}
}

func TestCanonicalEnvelopesPrepareRestoredEventsWithoutPublication(t *testing.T) {
	root, store := newStore(t)
	var created []SessionID
	_, err := OnCreated(root, func(session *Session) error {
		created = append(created, session.ID())
		return nil
	})
	mustOK(t, err)
	event := canonicalRequestEvent(t, `{"header":{"config":`+requestHeaderConfig+`},"reason":"initial"}`)
	for _, state := range []SessionSeedEventState{SeedDetached, SeedSharedFrozen} {
		prepared, err := store.PrepareRestored("canonical-envelopes", RestoredSessionOptions{
			Seed: []SessionEvent{event}, Meta: SessionHeader{Version: SessionFormatVersion, ID: "canonical-envelopes", CreatedAt: 1},
			InheritedEventCount: 0, EventState: state,
		})
		mustOK(t, err)
		stored, ok := prepared.EventAt(0)
		if !ok || sf.Stringify(stored.ToObject()) != sf.Stringify(event.ToObject()) {
			t.Fatalf("%s: prepared event changed", state)
		}
		if header := prepared.RequestHeader(); header == nil || header.Config.Provider != "mock" {
			t.Fatalf("%s: request header = %+v", state, header)
		}
		if _, live := store.Get("canonical-envelopes"); live {
			t.Fatalf("%s: prepare must not publish", state)
		}
		invalid := canonicalRequestEvent(t, `{"header":{"config":`+requestHeaderConfig+`,"tools":[]},"reason":"initial"}`)
		_, err = store.PrepareRestored("canonical-envelopes", RestoredSessionOptions{
			Seed: []SessionEvent{invalid}, Meta: SessionHeader{Version: SessionFormatVersion, ID: "canonical-envelopes", CreatedAt: 1},
			InheritedEventCount: 0, EventState: state,
		})
		mustErr(t, err, "must omit empty tools")
	}
	if len(created) != 0 {
		t.Fatalf("prepare must not create: %v", created)
	}
}

func TestCanonicalEnvelopesRejectedAppendsDoNotPublishOrChangeState(t *testing.T) {
	root, store := newStore(t)
	session, err := store.Create(root, "canonical-envelopes", nil)
	mustOK(t, err)
	var created, published []SessionEvent
	_, err = OnCreated(root, func(*Session) error { created = append(created, SessionEvent{}); return nil })
	mustOK(t, err)
	_, err = OnEvent(root, func(_ *Session, event SessionEvent) { published = append(published, event) })
	mustOK(t, err)
	invalid := []SessionEvent{
		canonicalRequestEvent(t, `null`),
		canonicalRequestEvent(t, `{"header":{"config":`+requestHeaderConfig+`,"tools":[]},"reason":"initial"}`),
		canonicalToolEvent(t, `{"turn":1,"step":1,"message":{"role":"tool","id":"m1","content":[],"source":{"kind":"tool","callId":"tool"},"toolCallId":"tool","isError":false},"error":`+toolFailure+`}`),
	}
	for _, event := range invalid {
		_, err := session.Append(event.Type, event.Data, intentOf(event))
		if err == nil {
			t.Fatalf("expected rejection for %s", sf.Stringify(event.Data))
		}
		if session.Seq() != 0 || len(session.Surface().Nodes()) != 0 || session.Surface().ReplaceGeneration() != 0 {
			t.Fatal("a rejected append must not change the log or surface")
		}
	}
	if len(created) != 0 || len(published) != 0 {
		t.Fatalf("created %d published %d", len(created), len(published))
	}
}

func TestCanonicalEnvelopesRestoreSystemPromptsOnlyWithProducerAttribution(t *testing.T) {
	good := ev(t, `{"type":"system/message","seq":0,"time":1,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"role":"system","id":"m1","content":[],"source":{"kind":"system-prompt","complete":true}}}}`)
	for _, path := range envelopeEntries()[2:] {
		if err := path.accept(t, good); err != nil {
			t.Errorf("%s must accept a producer-attributed prompt: %v", path.name, err)
		}
		for _, source := range []string{`{"kind":"runtime-context"}`, `{"kind":"plugin","plugin":"@deepseek-ai/dsh-system-prompt"}`, `{"kind":"user"}`} {
			invalid := ev(t, `{"type":"system/message","seq":0,"time":1,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"role":"system","id":"m1","content":[],"source":`+source+`}}}`)
			err := path.accept(t, invalid)
			if err == nil || !strings.Contains(err.Error(), "system-prompt source") {
				t.Errorf("%s must reject %s: %v", path.name, source, err)
			}
		}
	}
}

func canonicalSectionMessage(t *testing.T, sections string, content string) SessionEvent {
	t.Helper()
	return ev(t, `{"type":"system/message","seq":0,"time":1,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"role":"system","id":"m1","content":`+content+`,"source":{"kind":"system-prompt","complete":true,"sections":`+sections+`}}}}`)
}

const canonicalSectionContent = `[{"type":"text","text":"Replacement notice.\n\n"},{"type":"text","text":"instructions"},{"type":"text","text":"legacy instructions"}]`
const canonicalSection = `{"name":"policy","order":0,"state":"active","contentIndex":1,"noticeIndex":[0]}`

func TestCanonicalEnvelopesValidateSystemSectionAttribution(t *testing.T) {
	paths := envelopeEntries()[2:]
	valid := canonicalSectionMessage(t, `[`+canonicalSection+`]`, canonicalSectionContent)
	for _, path := range paths {
		if err := path.accept(t, valid); err != nil {
			t.Errorf("%s must accept canonical sections: %v", path.name, err)
		}
	}
	invalidSections := []string{
		`null`,
		`[null]`, `[{}]`,
		`[{"name":"","order":0,"state":"active"}]`,
		`[{"name":"policy","order":"0","state":"active"}]`,
		`[{"name":"policy","order":0,"state":"unknown"}]`,
		`[{"name":"policy","order":0,"state":"active","contentIndex":-1}]`,
		`[{"name":"policy","order":0,"state":"active","contentIndex":3}]`,
		`[{"name":"policy","order":0,"state":"active","contentIndex":0.5}]`,
		`[{"name":"policy","order":0,"state":"active","contentIndex":"1"}]`,
		`[{"name":"policy","order":0,"state":"active"}]`,
		`[{"name":"policy","order":0,"state":"active","contentIndex":1,"noticeIndex":[null]}]`,
		`[{"name":"policy","order":0,"state":"active","contentIndex":1,"noticeIndex":[0]},{"name":"policy","order":0,"state":"active","contentIndex":2}]`,
		`[{"name":"policy","order":0,"state":"active","contentIndex":1,"noticeIndex":[0]},{"name":"second","order":0,"state":"active","contentIndex":2,"noticeIndex":[0]}]`,
		`[{"name":"policy","order":0,"state":"active","contentIndex":1},{"name":"second","order":0,"state":"active","contentIndex":1}]`,
	}
	for _, sections := range invalidSections {
		event := canonicalSectionMessage(t, sections, canonicalSectionContent)
		for _, path := range paths {
			err := path.accept(t, event)
			if err == nil || !strings.Contains(err.Error(), "section attribution") {
				t.Errorf("%s must reject sections %s: %v", path.name, sections, err)
			}
		}
	}
	event := canonicalSectionMessage(t, `[`+canonicalSection+`]`, `[{"type":"reasoning","text":"not instructions"}]`)
	for _, path := range paths {
		err := path.accept(t, event)
		if err == nil || !strings.Contains(err.Error(), "section attribution") {
			t.Errorf("%s must reject non-text instruction content: %v", path.name, err)
		}
	}
	// A non-array or empty content list is refused before section attribution.
	for _, content := range []string{`"text"`, `[]`} {
		event := canonicalSectionMessage(t, `[`+canonicalSection+`]`, content)
		for _, path := range paths {
			if err := path.accept(t, event); err == nil {
				t.Errorf("%s must reject content %s", path.name, content)
			}
		}
	}
	for _, sections := range []string{
		`[{"name":"policy","order":0,"state":"active","contentIndex":1,"noticeIndex":[]}]`,
		`[{"name":"policy","state":"retired","noticeIndex":[0]}]`,
		`[{"name":"policy","order":0,"state":"retired"}]`,
	} {
		event := canonicalSectionMessage(t, sections, canonicalSectionContent)
		for _, path := range paths {
			if err := path.accept(t, event); err != nil {
				t.Errorf("%s must accept sections %s: %v", path.name, sections, err)
			}
		}
	}
	for _, marker := range []string{"\"complete\":false", "\"reset\":false"} {
		event := ev(t, `{"type":"system/message","seq":0,"time":1,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"role":"system","id":"m1","content":`+canonicalSectionContent+`,"source":{"kind":"system-prompt",`+marker+`,"sections":[`+canonicalSection+`]}}}}`)
		for _, path := range paths {
			err := path.accept(t, event)
			if err == nil || !strings.Contains(err.Error(), "system prompt marker") {
				t.Errorf("%s must reject %s: %v", path.name, marker, err)
			}
		}
	}
}

func TestCanonicalEnvelopesRejectNoncanonicalReplaceMetadata(t *testing.T) {
	invalidOps := []string{
		`{"op":"replace","start":0,"end":0}`,
		`{"op":"replace","start":0,"endSeq":0}`,
		`{"op":"replace","startSeq":0,"end":0}`,
		`{"op":"replace","startSeq":0,"endSeq":0,"start":0}`,
		`{"op":"replace","startSeq":0,"endSeq":0,"extra":true}`,
		`{"op":"replace","startSeq":-1,"endSeq":0}`,
	}
	for _, op := range invalidOps {
		event, err := EventFromValue(jv(t, `{"type":"user/message","seq":0,"time":1,"surfaceOp":`+op+`,"data":{"role":"user","id":"m1","content":[],"source":{"kind":"user"}}}`))
		mustOK(t, err)
		// Go's typed SurfaceIntent cannot represent a noncanonical replace op;
		// the envelope paths that retain raw metadata exercise the rule.
		for _, path := range envelopeEntries()[2:] {
			err := path.accept(t, event)
			if err == nil || !strings.Contains(err.Error(), "invalid replace surfaceOp") {
				t.Errorf("%s must reject %s: %v", path.name, op, err)
			}
		}
	}
}

func TestCanonicalEnvelopesRequireMarkersAndForbidNonSurfaceReferences(t *testing.T) {
	markerless, err := EventFromValue(jv(t, `{"type":"user/message","seq":0,"time":1,"data":{"role":"user","id":"m1","content":[],"source":{"kind":"user"}}}`))
	mustOK(t, err)
	nonSurface, err := EventFromValue(jv(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1},"surfaceOp":"append"}`))
	mustOK(t, err)
	nonSurfaceRefs, err := EventFromValue(jv(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1},"sourceEventSeqs":[0]}`))
	mustOK(t, err)
	assistantRefs, err := EventFromValue(jv(t, `{"type":"assistant/message","seq":0,"time":1,"surfaceOp":"append","sourceEventSeqs":[0],"data":{"turn":1,"step":1,"stream":[],"message":{"role":"assistant","id":"m1","content":[],"source":{"kind":"model","provider":"mock","model":"mock"}}}}`))
	mustOK(t, err)
	for _, path := range envelopeEntries() {
		if err := path.accept(t, markerless); err == nil || !strings.Contains(err.Error(), "requires a surfaceOp marker") {
			t.Errorf("%s must require a marker: %v", path.name, err)
		}
		if err := path.accept(t, nonSurface); err == nil || !strings.Contains(err.Error(), "not surface-eligible") {
			t.Errorf("%s must reject non-surface markers: %v", path.name, err)
		}
		if path.name == "append" || path.name == "batch" {
			// The typed intent turns a reference-only intent into an append op,
			// which the same rule refuses.
			if err := path.accept(t, nonSurface); err == nil || !strings.Contains(err.Error(), "not surface-eligible") {
				t.Errorf("%s must reject a log-only surface intent: %v", path.name, err)
			}
			continue
		}
		if err := path.accept(t, nonSurfaceRefs); err == nil || !strings.Contains(err.Error(), "not surface-eligible") {
			t.Errorf("%s must reject non-surface references: %v", path.name, err)
		}
		if err := path.accept(t, assistantRefs); err == nil || !strings.Contains(err.Error(), "cannot carry sourceEventSeqs") {
			t.Errorf("%s must reject assistant references: %v", path.name, err)
		}
	}
}

func TestCanonicalEnvelopesRetainOpaqueIgnorableMetadata(t *testing.T) {
	for _, eventType := range []string{"extension/event", "tool/code-dispatch", "tool/code-dispatch-start"} {
		event, err := EventFromValue(jv(t, `{"type":"`+eventType+`","seq":0,"time":1,"data":{"nested":{"retained":true}},"ignorable":true,"surfaceOp":{"opaque":["not","placement"]},"sourceEventSeqs":{"opaque":[null,true]}}`))
		mustOK(t, err)
		for _, path := range envelopeEntries()[2:] {
			if err := path.accept(t, event); err != nil {
				t.Errorf("%s must retain opaque %s metadata: %v", path.name, eventType, err)
			}
		}
		session, err := NewSession("canonical-envelopes", []SessionEvent{event}, nil, nil, nil)
		mustOK(t, err)
		stored, ok := session.EventAt(0)
		if !ok {
			t.Fatal("event missing")
		}
		if sf.Stringify(stored.ToObject()) != sf.Stringify(event.ToObject()) {
			t.Fatalf("%s: opaque metadata changed", eventType)
		}
		if len(session.Surface().Nodes()) != 0 {
			t.Fatalf("%s: opaque metadata must not create surface nodes", eventType)
		}
		derived, err := session.DeriveMessages()
		if err != nil || len(derived) != 0 {
			t.Fatalf("%s: deriveMessages = %+v, %v", eventType, derived, err)
		}
	}
}

func TestCanonicalEnvelopesRejectKnownLogOnlyMetadataEvenWhenIgnorable(t *testing.T) {
	for _, eventType := range []string{"turn/start", "assistant/attempt", "request/context", "session/title", "tool/ptc-dispatch"} {
		for _, metadata := range []string{`"surfaceOp":"append"`, `"sourceEventSeqs":[0]`} {
			event, err := EventFromValue(jv(t, `{"type":"`+eventType+`","seq":0,"time":1,"data":{"turn":1,"step":1,"stream":[]},"ignorable":true,`+metadata+`}`))
			if err != nil {
				// Envelope decoding may already refuse the typed surface member.
				if !strings.Contains(err.Error(), "surfaceOp") && !strings.Contains(err.Error(), "envelope") {
					t.Fatalf("%s: %v", eventType, err)
				}
				continue
			}
			for _, path := range envelopeEntries()[2:] {
				if err := path.accept(t, event); err == nil || !strings.Contains(err.Error(), "not surface-eligible") {
					t.Errorf("%s must reject known log-only %s metadata %s: %v", path.name, eventType, metadata, err)
				}
			}
		}
	}
}

func TestCanonicalEnvelopesRequireSystemPlacementOnHeadReplacement(t *testing.T) {
	session, err := NewSession("canonical-envelopes", nil, nil, nil, nil)
	mustOK(t, err)
	data := `{"turn":1,"step":1,"message":{"role":"system","id":"m1","content":[{"type":"text","text":"head"}],"source":{"kind":"system-prompt","complete":true}},"extra":{"nested":true}}`
	head, err := session.Append(EventSystemMessage, jv(t, data), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	nextData := `{"turn":1,"step":1,"message":{"role":"system","id":"m2","content":[{"type":"text","text":"next"}],"source":{"kind":"system-prompt","complete":true}},"extra":{"nested":true}}`
	next, err := session.Append(EventSystemMessage, jv(t, nextData), &SurfaceIntent{
		SurfaceOp:       ReplaceOp(head.Seq, head.Seq),
		SourceEventSeqs: []SessionSeq{head.Seq},
	})
	mustOK(t, err)
	if sf.Stringify(next.Data) != sf.Stringify(jv(t, nextData)) {
		t.Fatalf("replacement data changed: %s", sf.Stringify(next.Data))
	}
	nodes := session.Surface().Nodes()
	if len(nodes) != 1 || nodes[0] != next.Seq {
		t.Fatalf("nodes = %v", nodes)
	}
	messages, err := session.DeriveMessages()
	mustOK(t, err)
	if len(messages) != 1 || messages[0].Content[0].Text != "next" {
		t.Fatalf("messages = %+v", messages)
	}
	for _, path := range envelopeEntries() {
		markerless := head
		markerless.SurfaceOp = nil
		markerless.SourceEventSeqs = nil
		if err := path.accept(t, markerless); err == nil || !strings.Contains(err.Error(), "requires a surfaceOp marker") {
			t.Errorf("%s must require system placement: %v", path.name, err)
		}
	}
}

func TestCanonicalEnvelopesAdoptionRejectsCurrentOrFutureEndpoints(t *testing.T) {
	for _, endpoint := range []int{1, 2} {
		raw := `{"type":"user/message","seq":1,"time":1,"surfaceOp":{"op":"replace","startSeq":` + itoa(endpoint) + `,"endSeq":0},"data":{"role":"user","id":"m1","content":[],"source":{"kind":"user"}}}`
		event, err := EventFromValue(jv(t, raw))
		mustOK(t, err)
		if _, err := AdoptSessionEvent(event); err == nil || !strings.Contains(err.Error(), "must reference earlier events") {
			t.Errorf("adopt must reject endpoint %d: %v", endpoint, err)
		}
		if _, err := SnapshotSessionEvent(event); err == nil || !strings.Contains(err.Error(), "must reference earlier events") {
			t.Errorf("snapshot must reject endpoint %d: %v", endpoint, err)
		}
	}
}

func TestCanonicalEnvelopesAdoptionValidatesOnlyLocalMetadata(t *testing.T) {
	event, err := EventFromValue(jv(t, `{"type":"user/message","seq":12,"time":1,"surfaceOp":{"op":"replace","startSeq":11,"endSeq":4},"sourceEventSeqs":[11,4],"data":{"role":"user","id":"m1","content":[],"source":{"kind":"user"}}}`))
	mustOK(t, err)
	adopted, err := AdoptSessionEvent(event)
	mustOK(t, err)
	if sf.Stringify(adopted.ToObject()) != sf.Stringify(event.ToObject()) {
		t.Fatal("adoption must not rewrite the event")
	}
	snapshot, err := SnapshotSessionEvent(event)
	mustOK(t, err)
	if sf.Stringify(snapshot.ToObject()) != sf.Stringify(event.ToObject()) {
		t.Fatal("snapshot must not rewrite the event")
	}
}
