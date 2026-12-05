// Port of DSH packages/session/session-log-deepseek/tests/upload.spec.ts.

package sessionlogdeepseek

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionformatcatalog "github.com/zeokeel/zeokeel/packages/session/session-format-catalog"
)

func uploadHost(t *testing.T, id string, options *session.CreateSessionOptions) (*host, *session.Session) {
	t.Helper()
	h := newHost(t, map[string]any{"enabled": true})
	return h, h.create(t, id, options)
}

func seeded(seed []session.SessionEvent) *session.CreateSessionOptions {
	return &session.CreateSessionOptions{Seed: seed}
}

func turnStart(t *testing.T, s *session.Session, turn int) session.SessionEvent {
	t.Helper()
	return appendEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: turn}, nil)
}

func TestUploadsSystemAppendAndReplacementWithSources(t *testing.T) {
	h, s := uploadHost(t, "wire-system", nil)
	appendData := func(step int, text string, extra bool) any {
		data := map[string]any{"turn": 1, "step": step, "message": llm.CreateSystemMessage(text)}
		if extra {
			data["extra"] = map[string]any{"retained": true}
		}
		return data
	}
	head := appendEvent(t, s, session.EventSystemMessage, appendData(1, "head", true), &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendEvent(t, s, session.EventSystemMessage, appendData(2, "later", false), &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendEvent(t, s, session.EventSystemMessage, appendData(3, "new head", false), &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(head.Seq, head.Seq), SourceEventSeqs: []session.SessionSeq{head.Seq},
	})
	value := field(t, h.prepare(t, s.ID(), ""))
	deepEqual(t, value["events"], eventsJSON(t, s.SnapshotEvents(0, s.Seq())))
}

func TestUploadsOpaqueIgnorableEventsWithoutInterpretingMetadata(t *testing.T) {
	for _, eventType := range []string{"extension/event", "tool/code-dispatch", "tool/code-dispatch-start"} {
		for _, metadata := range []string{``, `,"surfaceOp":null`, `,"sourceEventSeqs":null`, `,"surfaceOp":{"opaque":["retained"]},"sourceEventSeqs":{"opaque":[null]}`} {
			envelope := fmt.Sprintf(`{"type":%q,"seq":0,"time":1,"data":{"nested":[null,true]},"ignorable":true%s}`, eventType, metadata)
			h, s := uploadHost(t, "wire-opaque", seeded(parseEvents(t, "["+envelope+"]")))
			events := field(t, h.prepare(t, s.ID(), ""))["events"].([]any)
			deepEqual(t, events[0], normalize(t, parseEvents(t, "["+envelope+"]")[0]))
			if messages, err := s.DeriveMessages(); err != nil || len(messages) != 0 {
				t.Fatalf("%v %v", messages, err)
			}
		}
	}
}

func TestRejectsKnownLogOnlyMetadataBeforeUploading(t *testing.T) {
	for _, eventType := range []string{"turn/start", "assistant/attempt", "request/context"} {
		for _, metadata := range []string{`"surfaceOp":"append"`, `"sourceEventSeqs":[0]`} {
			js := fmt.Sprintf(`[{"type":%q,"seq":0,"time":1,"data":{"turn":1,"step":1,"stream":[]},"ignorable":true,%s}]`, eventType, metadata)
			value, err := parseEventsErr(js)
			if err == nil {
				h := newHost(t, map[string]any{"enabled": true})
				_, err = h.sessions.Create(h.root, "wire-invalid", seeded(value))
			}
			if err == nil || !strings.Contains(err.Error(), "not surface-eligible") {
				t.Fatalf("%s: %v", js, err)
			}
		}
	}
}

func TestDoesNotContributeWhenExplicitlyDisabled(t *testing.T) {
	h := newHost(t, map[string]any{"enabled": false})
	s := h.create(t, "explicit-off", nil)
	turnStart(t, s, 1)
	if _, ok := h.prepare(t, s.ID(), "").Fields[FieldName]; ok {
		t.Fatal("field contributed")
	}
}

func TestUploadsFirstPrefixRecordsAcceptanceThenOnlySuffix(t *testing.T) {
	h, s := uploadHost(t, "incremental", nil)
	turnStart(t, s, 1)
	appendEvent(t, s, session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
	first := h.prepare(t, s.ID(), "")
	value := field(t, first)
	if num(value["sessionFormatVersion"]) != session.SessionFormatVersion || num(value["afterSeq"]) != -1 || num(value["throughSeq"]) != 1 || len(value["events"].([]any)) != 2 {
		t.Fatalf("%v", value)
	}
	mustAccept(t, first)
	if got := accepted(t, s); got != 1 {
		t.Fatalf("accepted %d", got)
	}
	events := s.SnapshotEvents(0, s.Seq())
	deepEqual(t, normalize(t, events[len(events)-1].Data), map[string]any{
		"sessionId": "incremental", "sessionFormatVersion": float64(session.SessionFormatVersion), "throughSeq": 1.0,
	})
	appendEvent(t, s, session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil)
	second := field(t, h.prepare(t, s.ID(), ""))
	if num(second["afterSeq"]) != 1 || num(second["throughSeq"]) != 3 || len(second["events"].([]any)) != 2 {
		t.Fatalf("%v", second)
	}
	head := second["events"].([]any)[0].(map[string]any)
	if head["type"] != EventDeliveryAccepted || num(head["seq"]) != 2 {
		t.Fatalf("%v", head)
	}
}

func TestReconstructsPersistedCursorAndIgnoresInheritedParentWatermark(t *testing.T) {
	first, parent := uploadHost(t, "parent", nil)
	turnStart(t, parent, 1)
	mustAccept(t, first.prepare(t, parent.ID(), ""))
	seed := parent.SnapshotEvents(0, parent.Seq())

	resumedHost, resumed := uploadHost(t, "parent", seeded(seed))
	if got := accepted(t, resumed); got != 0 {
		t.Fatalf("resumed %d", got)
	}
	if got := num(field(t, resumedHost.prepare(t, resumed.ID(), ""))["afterSeq"]); got != 0 {
		t.Fatalf("afterSeq %d", got)
	}

	inherited := session.SessionLogOffset(len(seed))
	forkHost, fork := uploadHost(t, "child", &session.CreateSessionOptions{
		Seed: seed, InheritedEventCount: &inherited,
		Meta: &session.SessionHeaderMeta{ParentSession: parent.ID(), IsSeeded: true},
	})
	if got := accepted(t, fork); got != -1 {
		t.Fatalf("fork %d", got)
	}
	value := field(t, forkHost.prepare(t, fork.ID(), ""))
	if num(value["afterSeq"]) != -1 || num(value["throughSeq"]) != int(fork.Seq())-1 {
		t.Fatalf("%v", value)
	}
}

func TestTakesMaximumWatermarkWhenAcceptancesSettleOutOfOrder(t *testing.T) {
	h, s := uploadHost(t, "concurrent", nil)
	turnStart(t, s, 1)
	earlier := h.prepare(t, s.ID(), "")
	appendEvent(t, s, session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
	later := h.prepare(t, s.ID(), "")
	mustAccept(t, later)
	mustAccept(t, earlier)
	if got := accepted(t, s); got != 1 {
		t.Fatalf("accepted %d", got)
	}
}

func acceptedJS(seq int, id string, through int, format string) string {
	return fmt.Sprintf(`{"type":%q,"seq":%d,"time":%d,"data":{"sessionId":%q,"throughSeq":%d%s}}`, EventDeliveryAccepted, seq, seq+1, id, through, format)
}

var currentFormat = fmt.Sprintf(`,"sessionFormatVersion":%d`, session.SessionFormatVersion)

func TestFoldsOnlyEventsAppendedAfterCachedScan(t *testing.T) {
	log := &fakeLog{id: "incremental-fold", events: parseEvents(t, `[{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}},`+acceptedJS(1, "incremental-fold", 0, currentFormat)+`]`)}
	fold, err := foldAcceptance(log, nil)
	if err != nil || fold.throughSeq != 0 || log.reads != 2 {
		t.Fatalf("%v %v %d", fold, err, log.reads)
	}
	log.reads = 0
	fold, err = foldAcceptance(log, &fold)
	if err != nil || fold.throughSeq != 0 || log.reads != 0 {
		t.Fatalf("%v %v %d", fold, err, log.reads)
	}
	log.events = append(log.events, parseEvents(t, `[{"type":"step/start","seq":2,"time":3,"data":{"turn":1,"step":1}},`+acceptedJS(3, "incremental-fold", 2, currentFormat)+`]`)...)
	fold, err = foldAcceptance(log, &fold)
	if err != nil || fold.throughSeq != 2 || log.reads != 2 {
		t.Fatalf("%v %v %d", fold, err, log.reads)
	}
}

func TestRejectsMissingEventBelowCapturedLength(t *testing.T) {
	log := &fakeLog{id: "missing-event"}
	log.events = parseEvents(t, `[{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}]`)
	broken := &missingLog{log}
	if _, err := foldAcceptance(broken, nil); err == nil || err.Error() != "session-log-deepseek: missing event 0 below captured length 1" {
		t.Fatal(err)
	}
}

type missingLog struct{ *fakeLog }

func (m *missingLog) EventAt(session.SessionSeq) (session.SessionEvent, bool) {
	return session.SessionEvent{}, false
}

func TestIgnoresAnotherFormatGenerationBeforeInterpretingItsSequence(t *testing.T) {
	log := &fakeLog{id: "migrated-generation", events: parseEvents(t, `[{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}},`+
		acceptedJS(1, "migrated-generation", 99, "")+`,{"type":"step/start","seq":2,"time":3,"data":{"turn":1,"step":1}},`+
		acceptedJS(3, "migrated-generation", 2, currentFormat)+`]`)}
	fold, err := foldAcceptance(log, nil)
	if err != nil || fold.throughSeq != 2 {
		t.Fatalf("%v %v", fold, err)
	}
}

func TestRejectsMalformedAcceptanceFormatVersion(t *testing.T) {
	for _, version := range []string{"-1", "-0", "0.5"} {
		log := &fakeLog{id: "malformed", events: parseEvents(t, `[`+acceptedJS(0, "malformed", 0, `,"sessionFormatVersion":`+version)+`]`)}
		if _, err := foldAcceptance(log, nil); err == nil || !strings.Contains(err.Error(), "malformed acceptance format version") {
			t.Fatalf("%s: %v", version, err)
		}
	}
}

func TestFailsClosedOnMalformedPersistedWatermark(t *testing.T) {
	s, err := session.NewSession("malformed", parseEvents(t, `[`+acceptedJS(0, "malformed", 0, currentFormat)+`]`), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AcceptedThrough(s); err == nil || !strings.Contains(err.Error(), "malformed acceptance watermark") {
		t.Fatal(err)
	}
}

func TestRejectsNegativePersistedWatermark(t *testing.T) {
	log := &fakeLog{id: "negative-watermark", events: parseEvents(t, `[`+acceptedJS(0, "negative-watermark", -1, currentFormat)+`]`)}
	if _, err := foldAcceptance(log, nil); err == nil || !strings.Contains(err.Error(), "malformed acceptance watermark") {
		t.Fatal(err)
	}
}

func TestOmitsFieldForDirectOrStaleRequestsAndUploadsAcceptanceMarkerNext(t *testing.T) {
	h, s := uploadHost(t, "edges", nil)
	for _, id := range []session.SessionID{"", "missing", s.ID()} {
		if len(h.prepare(t, id, "").Fields) != 0 {
			t.Fatalf("%q contributed", id)
		}
	}
	turnStart(t, s, 1)
	mustAccept(t, h.prepare(t, s.ID(), ""))
	value := field(t, h.prepare(t, s.ID(), ""))
	events := value["events"].([]any)
	if num(value["afterSeq"]) != 0 || num(value["throughSeq"]) != 1 || len(events) != 1 || events[0].(map[string]any)["type"] != EventDeliveryAccepted {
		t.Fatalf("%v", value)
	}
}

func TestUploadsAndAcknowledgesEveryPurposeByDefault(t *testing.T) {
	for _, purpose := range []string{"", "compaction", "session-title", "auto-review"} {
		h, s := uploadHost(t, "default-upload", nil)
		turnStart(t, s, 1)
		prepared := h.prepare(t, s.ID(), purpose)
		value := field(t, prepared)
		if num(value["afterSeq"]) != -1 || num(value["throughSeq"]) != 0 {
			t.Fatalf("%v", value)
		}
		mustAccept(t, prepared)
		if accepted(t, s) != 0 {
			t.Fatal("not accepted")
		}
		events := s.SnapshotEvents(0, s.Seq())
		if events[len(events)-1].Type != EventDeliveryAccepted {
			t.Fatal("no acceptance event")
		}
	}
}

type consumerPlugin struct {
	run func(ctx cordis.Context) error
}

func (consumerPlugin) Name() string                                        { return "exclusion-consumer" }
func (consumerPlugin) Inject() []string                                    { return []string{ServiceName} }
func (p consumerPlugin) Activate(ctx cordis.Context, _ cordis.Value) error { return p.run(ctx) }

func TestOmitsMatchingUploadIndependentlyOfRegistrationOrder(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		h, s := uploadHost(t, "excluded-upload", nil)
		turnStart(t, s, 1)
		rules := []SessionLogUploadExclusion{
			func(SessionLogUploadRequest) (bool, error) { return false, nil },
			func(r SessionLogUploadRequest) (bool, error) { return r.Purpose == "private-operation", nil },
		}
		if reverse {
			rules[0], rules[1] = rules[1], rules[0]
		}
		consumer, err := h.root.Plugin(consumerPlugin{run: func(ctx cordis.Context) error {
			service, _ := cordis.Get(ctx, Key)
			for _, rule := range rules {
				if _, err := service.RegisterExclusion(ctx, rule); err != nil {
					return err
				}
			}
			return nil
		}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		excluded := h.prepare(t, s.ID(), "private-operation")
		if field(t, excluded) != nil {
			t.Fatal("excluded upload contributed")
		}
		mustAccept(t, excluded)
		if accepted(t, s) != -1 || s.Seq() != 1 {
			t.Fatal("excluded upload acknowledged")
		}
		if value := field(t, h.prepare(t, s.ID(), "")); num(value["afterSeq"]) != -1 || num(value["throughSeq"]) != 0 {
			t.Fatalf("%v", value)
		}
		consumer.Dispose()
		restored := h.prepare(t, s.ID(), "private-operation")
		if field(t, restored) == nil {
			t.Fatal("exclusion survived consumer disposal")
		}
		mustAccept(t, restored)
		if accepted(t, s) != 0 {
			t.Fatal("not accepted")
		}
	}
}

func TestOwnsDuplicatePredicatesAsSeparateRegistrations(t *testing.T) {
	h, s := uploadHost(t, "duplicate-exclusion", nil)
	turnStart(t, s, 1)
	rule := func(SessionLogUploadRequest) (bool, error) { return true, nil }
	first, err := h.service(t).RegisterExclusion(h.root, rule)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := h.service(t).RegisterExclusion(h.root, rule)
	first()
	if field(t, h.prepare(t, s.ID(), "")) != nil {
		t.Fatal("second registration lost")
	}
	second()
	if value := field(t, h.prepare(t, s.ID(), "")); num(value["throughSeq"]) != 0 {
		t.Fatalf("%v", value)
	}
}

func TestReportsFailingExclusionAndOmitsContribution(t *testing.T) {
	h, s := uploadHost(t, "failed-exclusion", nil)
	turnStart(t, s, 1)
	failure := errors.New("upload exclusion failed")
	dispose, err := h.service(t).RegisterExclusion(h.root, func(SessionLogUploadRequest) (bool, error) { return false, failure })
	if err != nil {
		t.Fatal(err)
	}
	prepared := h.prepare(t, s.ID(), "")
	if field(t, prepared) != nil {
		t.Fatal("contributed")
	}
	mustAccept(t, prepared)
	if accepted(t, s) != -1 || s.Seq() != 1 {
		t.Fatal("acknowledged")
	}
	warnings := h.logs.snapshot()
	if len(warnings) != 1 || !strings.Contains(warnings[0], `omitting field "dsh_session_log"`) || !strings.Contains(warnings[0], failure.Error()) {
		t.Fatalf("%q", warnings)
	}
	dispose()
	if value := field(t, h.prepare(t, s.ID(), "")); num(value["throughSeq"]) != 0 {
		t.Fatalf("%v", value)
	}
}

func TestRebindsCallerExclusionsAfterServiceReplacement(t *testing.T) {
	h, s := uploadHost(t, "replacement-exclusion", nil)
	turnStart(t, s, 1)
	consumer, err := h.root.Plugin(consumerPlugin{run: func(ctx cordis.Context) error {
		service, _ := cordis.Get(ctx, Key)
		_, err := service.RegisterExclusion(ctx, func(r SessionLogUploadRequest) (bool, error) { return r.SessionID == s.ID(), nil })
		return err
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if field(t, h.prepare(t, s.ID(), "")) != nil {
		t.Fatal("not excluded")
	}
	h.upload.Dispose()
	if _, ok := cordis.Get(h.root, Key); ok {
		t.Fatal("service survived disposal")
	}
	h.mountUpload(t, map[string]any{"enabled": true})
	if field(t, h.prepare(t, s.ID(), "")) != nil {
		t.Fatal("exclusion not rebound")
	}
	consumer.Dispose()
	if field(t, h.prepare(t, s.ID(), "")) == nil {
		t.Fatal("field missing")
	}
}

func TestKeepsPreparedContributionsWhenExclusionRegisteredLater(t *testing.T) {
	h, s := uploadHost(t, "prepared-exclusion", nil)
	turnStart(t, s, 1)
	prepared := h.prepare(t, s.ID(), "")
	if _, err := h.service(t).RegisterExclusion(h.root, func(SessionLogUploadRequest) (bool, error) { return true, nil }); err != nil {
		t.Fatal(err)
	}
	if field(t, prepared) == nil {
		t.Fatal("prepared field lost")
	}
	mustAccept(t, prepared)
	if accepted(t, s) != 0 {
		t.Fatal("not accepted")
	}
	if field(t, h.prepare(t, s.ID(), "")) != nil {
		t.Fatal("not excluded")
	}
}

func TestTranslatesLogicalBrandsAndIsSeededIntoRawDTO(t *testing.T) {
	seed := parseEvents(t, `[
		{"type":"user/message","seq":0,"time":1,"data":{"role":"user","id":"00000000-0000-4000-8000-000000000001","content":[{"type":"text","text":"first"}],"source":{"kind":"user"}},"ignorable":true,"surfaceOp":"append"},
		{"type":"user/message","seq":1,"time":2,"data":{"role":"user","id":"00000000-0000-4000-8000-000000000002","content":[{"type":"text","text":"replacement"}],"source":{"kind":"user"}},"sourceEventSeqs":[0],"surfaceOp":{"op":"replace","startSeq":0,"endSeq":0}}
	]`)
	inherited := session.SessionLogOffset(len(seed))
	depth := 1
	h, s := uploadHost(t, "wire-child", &session.CreateSessionOptions{Seed: seed, InheritedEventCount: &inherited, Meta: &session.SessionHeaderMeta{
		Cwd: "/wire-workspace", ParentSession: "wire-parent", IsSeeded: true, Origin: "subagent", DelegationDepth: &depth, AgentPreset: "minimal",
	}})
	value := field(t, h.prepare(t, s.ID(), ""))
	header := value["session"].(map[string]any)
	createdAt := header["createdAt"]
	deepEqual(t, header, map[string]any{
		"version": float64(session.SessionFormatVersion), "id": "wire-child", "createdAt": createdAt, "cwd": "/wire-workspace",
		"parentSession": "wire-parent", "seedLength": 2.0, "origin": "subagent", "delegationDepth": 1.0, "agentPreset": "minimal",
	})
	events := value["events"].([]any)
	first, second := events[0].(map[string]any), events[1].(map[string]any)
	if first["ignorable"] != true || first["surfaceOp"] != "append" || first["sourceEventSeqs"] != nil {
		t.Fatalf("%v", first)
	}
	deepEqual(t, second["sourceEventSeqs"], []any{0.0})
	deepEqual(t, second["surfaceOp"], map[string]any{"op": "replace", "startSeq": 0.0, "endSeq": 0.0})
	if _, has := events[len(events)-1].(map[string]any)["surfaceOp"]; has {
		// Log-only events (the fork's end-seed marker) carry no surface metadata.
		t.Fatalf("%v", events[len(events)-1])
	}
}

func TestEventMemberOrderAndEscapingMatchDSH(t *testing.T) {
	s, err := session.NewSession("order", userMessages(t, "<hi> & \u2028"), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	text, err := wireEvent(s.SnapshotEvents(0, s.Seq())[0]).MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(text), `{"seq":0,"time":1,"data":{"role":"user","id":`) || !strings.HasSuffix(string(text), `,"type":"user/message","surfaceOp":"append"}`) || !strings.Contains(string(text), "<hi> & \u2028") {
		t.Fatalf("%s", text)
	}
}

func TestWithdrawsFieldWhenContributingPluginReloads(t *testing.T) {
	h, s := uploadHost(t, "hmr", nil)
	turnStart(t, s, 1)
	if field(t, h.prepare(t, s.ID(), "")) == nil {
		t.Fatal("missing")
	}
	h.upload.Dispose()
	if field(t, h.prepare(t, s.ID(), "")) != nil {
		t.Fatal("field survived reload")
	}
}

// --- byte-bounded upload ---

func userMessages(t *testing.T, texts ...string) []session.SessionEvent {
	t.Helper()
	parts := make([]string, len(texts))
	for i, text := range texts {
		parts[i] = fmt.Sprintf(`{"type":"user/message","seq":%d,"time":%d,"data":{"role":"user","id":"00000000-0000-4000-8000-%012d","content":[{"type":"text","text":%q}],"source":{"kind":"user"}},"surfaceOp":"append"}`, i, i+1, i, text)
	}
	return parseEvents(t, "["+strings.Join(parts, ",")+"]")
}

func unbounded(t *testing.T, id string, texts ...string) (*host, *session.Session, map[string]any) {
	t.Helper()
	h, s := uploadHost(t, id, seeded(userMessages(t, texts...)))
	full := field(t, h.prepare(t, s.ID(), ""))
	h.upload.Dispose()
	return h, s, full
}

func withMaxBytes[T any](t *testing.T, h *host, maxBytes int, run func() T) T {
	t.Helper()
	fiber := h.mountUpload(t, map[string]any{"enabled": true, "maxBytes": float64(maxBytes)})
	defer fiber.Dispose()
	return run()
}

func TestApplies8MiBDefault(t *testing.T) {
	big := func(c string) string { return strings.Repeat(c, 3*1024*1024) }
	h, s := uploadHost(t, "bounded-default", seeded(userMessages(t, big("a"), big("b"), big("c"))))
	value := field(t, h.prepare(t, s.ID(), ""))
	if len(value["events"].([]any)) != 2 || jsBytes(t, value) > 8*1024*1024 {
		t.Fatalf("%d events, %d bytes", len(value["events"].([]any)), jsBytes(t, value))
	}
}

func TestFillsRequestUpToExactlyMaxBytes(t *testing.T) {
	h, s, full := unbounded(t, "bounded-exact", strings.Repeat("a", 200), strings.Repeat("b", 200), strings.Repeat("c", 200))
	limit := jsBytes(t, prefix(full, 2))
	atLimit := withMaxBytes(t, h, limit, func() map[string]any { return field(t, h.prepare(t, s.ID(), "")) })
	deepEqual(t, atLimit, prefix(full, 2))
	if jsBytes(t, atLimit) != limit {
		t.Fatal("not exact")
	}
	deepEqual(t, withMaxBytes(t, h, limit-1, func() map[string]any { return field(t, h.prepare(t, s.ID(), "")) }), prefix(full, 1))
}

func TestMeasuresMaxBytesInUTF8(t *testing.T) {
	h, s, full := unbounded(t, "bounded-utf8", strings.Repeat("界", 100), strings.Repeat("界", 100))
	limit := jsBytes(t, prefix(full, 2)) - 1
	deepEqual(t, withMaxBytes(t, h, limit, func() map[string]any { return field(t, h.prepare(t, s.ID(), "")) }), prefix(full, 1))
}

func TestDrainsBacklogThroughConsecutiveAcceptedRequests(t *testing.T) {
	texts := make([]string, 6)
	for i := range texts {
		texts[i] = strings.Repeat(fmt.Sprint(i), 200)
	}
	h, s, full := unbounded(t, "bounded-drain", texts...)
	maxBytes := jsBytes(t, prefix(full, 2))
	fullThrough := num(full["throughSeq"])
	batches := withMaxBytes(t, h, maxBytes, func() []map[string]any {
		var values []map[string]any
		for request := 0; request < 10 && accepted(t, s) < fullThrough; request++ {
			prepared := h.prepare(t, s.ID(), "")
			values = append(values, field(t, prepared))
			mustAccept(t, prepared)
		}
		return values
	})
	if accepted(t, s) < fullThrough || len(batches) <= 2 {
		t.Fatalf("%d batches", len(batches))
	}
	deepEqual(t, batches[0], prefix(full, 2))
	var uploaded []any
	for i, value := range batches {
		if jsBytes(t, value) > maxBytes {
			t.Fatal("over budget")
		}
		after := num(value["afterSeq"])
		if i > 0 && after != num(batches[i-1]["throughSeq"]) {
			t.Fatal("gap between batches")
		}
		for j, event := range value["events"].([]any) {
			e := event.(map[string]any)
			if num(e["seq"]) != after+1+j {
				t.Fatal("non-contiguous")
			}
			if e["type"] != EventDeliveryAccepted {
				uploaded = append(uploaded, e)
			}
		}
	}
	deepEqual(t, uploaded, full["events"])
}

func TestOmitsFieldWhileNextEventAloneExceedsMaxBytes(t *testing.T) {
	h, s, full := unbounded(t, "bounded-oversized", strings.Repeat("x", 1000))
	limit := jsBytes(t, prefix(full, 1)) - 1
	withMaxBytes(t, h, limit, func() any {
		prepared := h.prepare(t, s.ID(), "")
		if field(t, prepared) != nil {
			t.Fatal("contributed")
		}
		mustAccept(t, prepared)
		turnStart(t, s, 1)
		if field(t, h.prepare(t, s.ID(), "")) != nil {
			t.Fatal("contributed")
		}
		return nil
	})
	if accepted(t, s) != -1 {
		t.Fatal("watermark moved")
	}
	want := fmt.Sprintf(`session-log-deepseek: event 0 of session "bounded-oversized" needs a %d-byte dsh_session_log field, above maxBytes %d; this session's upload stays at event 0 until maxBytes admits it`, limit+1, limit)
	deepEqual(t, h.logs.snapshot(), []string{want})
}

func parseValue(t *testing.T, js string) sf.Value {
	t.Helper()
	value, err := sf.ParseJSON([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// DSH upload.spec.ts: "uploads a migrated V3 log from the beginning before
// resuming current-generation acknowledgements" — a released-v3 artifact is
// migrated by the first-party catalog, adopted as a detached Session and
// entered in the store; the v3-generation delivery marker must not count as a
// current acceptance, so the whole log uploads again from seq 0.
func TestUploadsMigratedV3LogFromTheBeginning(t *testing.T) {
	const id = "migrated-v3-delivery"
	header := parseValue(t, `{"type":"session","version":3,"id":"migrated-v3-delivery","createdAt":1,"isSeeded":false,"delegationDepth":0}`).(*sf.Object)
	catalog, err := sessionformatcatalog.CreateSessionFormatCatalogWithChildren([]sf.Value{})
	if err != nil {
		t.Fatal(err)
	}
	restore, err := catalog.CreateRestore(header, sf.RestoreOptions{
		Recovery: sf.RecoveryStrict, Validation: sf.ValidationCurrent,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []string{
		`{"type":"feedback/record","seq":0,"time":2,"data":{"text":"retained"}}`,
		`{"type":"session-log-deepseek/delivery-accepted","seq":1,"time":3,"data":{"sessionId":"migrated-v3-delivery","throughSeq":0,"sessionFormatVersion":3}}`,
	} {
		if err := restore.DecodeRow(parseValue(t, row)); err != nil {
			t.Fatal(err)
		}
	}
	artifact, err := restore.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if !sf.StrictEqual(artifact.Header.At("version"), session.SessionFormatVersion) {
		t.Fatalf("migrated header %s", sf.Stringify(artifact.Header))
	}
	adoptedHeader, err := session.ValidateRestoredSessionHeader(session.SessionID(id), artifact.Header)
	if err != nil {
		t.Fatal(err)
	}
	seed := make([]session.SessionEvent, len(artifact.Events))
	for i, event := range artifact.Events {
		if seed[i], err = session.EventFromValue(event); err != nil {
			t.Fatal(err)
		}
	}
	adopted, err := session.RestoreSession(session.SessionID(id), seed, adoptedHeader,
		session.SessionLogOffset(artifact.InheritedEventCount), session.SeedDetached, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := newHost(t, map[string]any{"enabled": true})
	release, err := h.sessions.Enter(adopted)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	if err := h.sessions.Announce(adopted); err != nil {
		t.Fatal(err)
	}

	first := field(t, h.prepare(t, session.SessionID(id), ""))
	if num(first["sessionFormatVersion"]) != session.SessionFormatVersion || num(first["afterSeq"]) != -1 {
		t.Fatalf("%v", first)
	}
	// Session.fromRestore appends the untagged `session/end-seed {}` marker, so
	// the first upload carries the two released-v3 rows and that marker.
	events := first["events"].([]any)
	if len(events) != int(adopted.Seq()) {
		t.Fatalf("%v", events)
	}
	if num(events[0].(map[string]any)["seq"]) != 0 {
		t.Fatalf("%v", events[0])
	}
	deepEqual(t, normalize(t, events[1].(map[string]any)["data"]), map[string]any{
		"sessionId": id, "sessionFormatVersion": 3.0, "throughSeq": 0.0,
	})
	throughSeq := int(adopted.Seq()) - 1
	mustAccept(t, h.prepare(t, session.SessionID(id), ""))
	last := adopted.SnapshotEvents(0, adopted.Seq())
	deepEqual(t, normalize(t, last[len(last)-1].Data), map[string]any{
		"sessionId": id, "sessionFormatVersion": float64(session.SessionFormatVersion), "throughSeq": float64(throughSeq),
	})

	second := field(t, h.prepare(t, session.SessionID(id), ""))
	if num(second["afterSeq"]) != throughSeq {
		t.Fatalf("%v", second)
	}
	var seqs []int
	for _, event := range second["events"].([]any) {
		seqs = append(seqs, num(event.(map[string]any)["seq"]))
	}
	deepEqual(t, seqs, []int{throughSeq + 1})
	original, ok := adopted.EventAt(session.SessionSeq(1))
	if !ok {
		t.Fatal("missing v3 marker")
	}
	deepEqual(t, normalize(t, original.Data), map[string]any{
		"sessionId": id, "sessionFormatVersion": 3.0, "throughSeq": 0.0,
	})
}
