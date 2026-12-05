// Port of DSH packages/context/time-context/tests/{time-context,request-zone,
// initialization}.spec.ts (the request-zone, durable step context,
// configuration, and fold cases). Event times are seeded through
// session.NewSession because the session clock is package-private; the
// plugin's clock is the `now` seam.

package timecontext

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	utiltime "github.com/zeokeel/zeokeel/packages/util/time"
)

// base is 2026-07-14T00:00:00.000Z.
const base int64 = 1_783_987_200_000

type bench struct {
	t      *testing.T
	root   cordis.Context
	agents *coreagent.AgentRegistry
	fiber  *cordis.Fiber
}

func setClock(t *testing.T, value int64) {
	t.Helper()
	previous := now
	now = func() int64 { return value }
	t.Cleanup(func() { now = previous })
}

func mountWith(t *testing.T, config map[string]any) (*bench, error) {
	t.Helper()
	b := &bench{t: t, root: cordis.Root()}
	t.Cleanup(func() { _ = b.root.DisposeAll() })
	if _, err := b.root.Plugin(sessionprojection.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	agents, err := agenttest.Mount(b.root)
	if err != nil {
		t.Fatal(err)
	}
	b.agents = agents
	var value cordis.Value
	if config != nil {
		value = config
	}
	fiber, err := b.root.Plugin(&Plugin{}, value)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	b.fiber = fiber
	return b, err
}

func mount(t *testing.T, config map[string]any) *bench {
	t.Helper()
	t.Setenv("TZ", "UTC")
	b, err := mountWith(t, config)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func userSource(fields map[string]string) llm.MessageSource {
	raw := map[string]string{"kind": "user"}
	for key, value := range fields {
		raw[key] = value
	}
	encoded, _ := json.Marshal(raw)
	return llm.MessageSource{Kind: llm.SourceUser, Raw: encoded}
}

func userMessage(text string, source llm.MessageSource) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, source)
}

func appendEvent(t *testing.T, s *session.Session, eventType string, data any) {
	t.Helper()
	var surface *session.SurfaceIntent
	if eventType == session.EventUserMessage {
		surface = &session.SurfaceIntent{SurfaceOp: session.AppendOp}
	}
	if _, err := s.Append(eventType, data, surface); err != nil {
		t.Fatal(err)
	}
}

// openMessageTurn appends a turn start and its user message.
func openMessageTurn(t *testing.T, s *session.Session, turn int, zone string) {
	t.Helper()
	appendEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: turn})
	fields := map[string]string{}
	if zone != "" {
		fields = map[string]string{"rpcId": "turn", "clientTimeZone": zone}
	}
	appendEvent(t, s, session.EventUserMessage, userMessage("turn", userSource(fields)))
}

// seeded builds a Session whose events were written at `at`.
func seeded(t *testing.T, id string, build func(*session.Session)) *session.Session {
	t.Helper()
	scratch, err := session.NewSession(session.SessionID(id), nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	build(scratch)
	events := scratch.Events()
	for index := range events {
		events[index].Time = base
	}
	s, err := session.NewSession(session.SessionID(id), events, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (b *bench) agent(s *session.Session) *agenttest.Stub {
	agent := agenttest.WithSession(b.root, s)
	dispose, err := b.agents.Register(b.root, agent)
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(dispose)
	return agent
}

// fire runs one pre-step dispatch and appends every message the listener
// added, as the loop does.
func (b *bench) fire(c context.Context, agent *agenttest.Stub, turn, step int) error {
	if c == nil {
		c = context.Background()
	}
	proposed := userMessage("request proposal", llm.MessageSource{Kind: "time-context-test", Raw: json.RawMessage(`{"kind":"time-context-test"}`)})
	payload := coreagent.PreStepPayload{Messages: []llm.Message{proposed}, Turn: turn, Step: step, ModelSelection: coreagent.ModelSelection{Provider: "mock", Model: "mock"}}
	decision, err := coreagent.Waterfall(coreagent.AgentEvents(b.root, agent, nil), c, coreagent.EventPreStep, payload,
		func(context.Context) (coreagent.PreStepDecision, error) {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{proposed}}, nil
		})
	if err != nil {
		return err
	}
	if decision.Kind == coreagent.DecisionEnter {
		for _, message := range decision.Messages {
			if message.ID == proposed.ID {
				continue
			}
			appendEvent(b.t, agent.Session(), session.EventUserMessage, message)
		}
	}
	return nil
}

func (b *bench) mustFire(agent *agenttest.Stub, turn, step int) {
	b.t.Helper()
	if err := b.fire(nil, agent, turn, step); err != nil {
		b.t.Fatal(err)
	}
}

// readings are the injected events of s.
func readings(t *testing.T, s *session.Session) []session.SessionEvent {
	t.Helper()
	var out []session.SessionEvent
	for _, event := range s.Events() {
		if event.Type != session.EventUserMessage {
			continue
		}
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			t.Fatal(err)
		}
		if message.Source.Kind == Name {
			out = append(out, event)
		}
	}
	return out
}

func contextTexts(t *testing.T, s *session.Session) []string {
	t.Helper()
	texts := []string{}
	for _, event := range readings(t, s) {
		message, _ := session.DecodeData[llm.Message](event)
		texts = append(texts, message.Content[0].Text)
	}
	return texts
}

func TestRecordsTurnStepZonedTimeAndThePrecedingMessageBaseline(t *testing.T) {
	b := mount(t, map[string]any{"timeZone": "Asia/Shanghai"})
	s := seeded(t, "first", func(s *session.Session) { openMessageTurn(t, s, 1, "Asia/Shanghai") })
	setClock(t, base+90_061_000)
	b.mustFire(b.agent(s), 1, 1)

	body := "Time sampled while preparing turn 1, step 1: 2026-07-15T09:01:01+08:00[Asia/Shanghai]\n" +
		"Browser time zone for this request: Asia/Shanghai. Interpret otherwise-unqualified dates and times in this zone.\n" +
		"Elapsed since the preceding model-visible message: 1d 1h 1m 1s."
	if got := contextTexts(t, s); len(got) != 1 || got[0] != "<system-reminder>\n"+body+"\n</system-reminder>" {
		t.Fatalf("%q", got)
	}
	event := readings(t, s)[0]
	message, _ := session.DecodeData[llm.Message](event)
	source, _ := json.Marshal(message.Source)
	want := `{"kind":"time-context","form":"snapshot","sections":[{"name":"time-context","text":` + jsonString(body) + `}]}`
	if string(source) != want {
		t.Fatalf("\n got %s\nwant %s", source, want)
	}
	if event.SurfaceOp == nil || *event.SurfaceOp != session.AppendOp {
		t.Fatalf("%+v", event.SurfaceOp)
	}
}

func TestReadsAZoneFromAUserSourceWithoutAnRpcID(t *testing.T) {
	b := mount(t, nil)
	s := seeded(t, "rpc-free-zone", func(s *session.Session) {
		appendEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1})
		appendEvent(t, s, session.EventUserMessage, userMessage("turn 1", userSource(map[string]string{"clientTimeZone": "Asia/Shanghai"})))
	})
	setClock(t, base)
	b.mustFire(b.agent(s), 1, 1)
	want := "+08:00[Asia/Shanghai]\nBrowser time zone for this request: Asia/Shanghai. Interpret otherwise-unqualified dates and times in this zone.\n"
	if got := contextTexts(t, s); len(got) != 1 || !strings.Contains(got[0], want) {
		t.Fatalf("%q", got)
	}
}

func TestReportsUnavailableBaselines(t *testing.T) {
	b := mount(t, nil)
	first := seeded(t, "unavailable", func(s *session.Session) {
		appendEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1})
	})
	b.mustFire(b.agent(first), 1, 1)
	if got := contextTexts(t, first); len(got) != 1 || !strings.Contains(got[0], "Elapsed since the preceding model-visible message: unavailable.") {
		t.Fatalf("%q", got)
	}
	later := seeded(t, "later-step-boundary", func(s *session.Session) { openMessageTurn(t, s, 4, "") })
	b.mustFire(b.agent(later), 4, 2)
	if got := contextTexts(t, later); len(got) != 1 || !strings.Contains(got[0], "Elapsed since the preceding step context: unavailable.") {
		t.Fatalf("%q", got)
	}
}

func TestUsesThePrecedingStepContextAfterStepOneWithZeroInterval(t *testing.T) {
	b := mount(t, map[string]any{"refreshIntervalMs": 0})
	s := seeded(t, "later-step", func(s *session.Session) { openMessageTurn(t, s, 3, "") })
	agent := b.agent(s)
	b.mustFire(agent, 3, 1)
	setClock(t, readings(t, s)[0].Time+61_000)
	b.mustFire(agent, 3, 2)
	texts := contextTexts(t, s)
	if len(texts) != 2 || !strings.HasPrefix(texts[1], "<system-reminder>\nTime sampled while preparing turn 3, step 2: ") ||
		!strings.HasSuffix(texts[1], "+00:00[UTC]\nBrowser time zone for this request: unavailable. Ask the user to clarify otherwise-unqualified dates and times.\nElapsed since the preceding step context: 1m 1s.\n</system-reminder>") {
		t.Fatalf("%q", texts)
	}
}

func TestFormatsInOneBrowserZoneAndFallsBackForMixedZones(t *testing.T) {
	b := mount(t, map[string]any{"timeZone": "UTC"})
	setClock(t, base)
	resolved := seeded(t, "browser-zone-resolved", func(s *session.Session) { openMessageTurn(t, s, 1, "America/New_York") })
	b.mustFire(b.agent(resolved), 1, 1)
	if got := contextTexts(t, resolved); !strings.Contains(got[0], "2026-07-13T20:00:00-04:00[America/New_York]\nBrowser time zone for this request: America/New_York. Interpret otherwise-unqualified dates and times in this zone.") {
		t.Fatalf("%q", got)
	}
	mixed := seeded(t, "browser-zone-mixed", func(s *session.Session) {
		openMessageTurn(t, s, 1, "Asia/Shanghai")
		appendEvent(t, s, session.EventUserMessage, userMessage("steer", userSource(map[string]string{"rpcId": "mixed-steer", "clientTimeZone": "America/New_York"})))
	})
	b.mustFire(b.agent(mixed), 1, 1)
	if got := contextTexts(t, mixed); !strings.Contains(got[0], `2026-07-14T00:00:00+00:00[UTC]`+"\n"+`Browser time zone for this request: mixed ["America/New_York","Asia/Shanghai"]. Ask the user to clarify otherwise-unqualified dates and times.`) {
		t.Fatalf("%q", got)
	}
}

func TestInjectsAfterBackwardClockMovementAndClampsElapsedToZero(t *testing.T) {
	b := mount(t, map[string]any{"refreshIntervalMs": 60_000})
	s := seeded(t, "backward", func(s *session.Session) { openMessageTurn(t, s, 1, "") })
	agent := b.agent(s)
	b.mustFire(agent, 1, 1)
	setClock(t, readings(t, s)[0].Time-5_000)
	b.mustFire(agent, 1, 2)
	texts := contextTexts(t, s)
	if len(texts) != 2 || !strings.Contains(texts[1], "Elapsed since the preceding step context: 0s.") {
		t.Fatalf("%q", texts)
	}
}

func TestAppliesAPositiveIntervalPerSessionAtTheExactThreshold(t *testing.T) {
	for _, tc := range []struct {
		config   map[string]any
		interval int64
	}{{nil, 600_000}, {map[string]any{"refreshIntervalMs": 1_000}, 1_000}} {
		b := mount(t, tc.config)
		first := seeded(t, "interval-first", func(s *session.Session) { openMessageTurn(t, s, 1, "") })
		agent := b.agent(first)
		b.mustFire(agent, 1, 1)
		injected := readings(t, first)[0].Time
		appendEvent(t, first, session.EventTurnEnd, map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}})
		openMessageTurn(t, first, 2, "")
		setClock(t, injected+tc.interval-1)
		before := len(first.Events())
		b.mustFire(agent, 2, 1)
		if len(first.Events()) != before {
			t.Fatalf("interval %d: injected inside the interval", tc.interval)
		}
		independent := seeded(t, "interval-independent", func(s *session.Session) { openMessageTurn(t, s, 1, "") })
		b.mustFire(b.agent(independent), 1, 1)
		if len(contextTexts(t, independent)) != 1 {
			t.Fatal("independent session shared state")
		}
		setClock(t, injected+tc.interval)
		b.mustFire(agent, 2, 2)
		texts := contextTexts(t, first)
		if len(texts) != 2 || !strings.Contains(texts[1], "Elapsed since the preceding step context: unavailable.") {
			t.Fatalf("%q", texts)
		}
	}
}

func TestSkipsAnAbortedOrRejectedStep(t *testing.T) {
	b := mount(t, nil)
	s := seeded(t, "ordering", func(s *session.Session) { openMessageTurn(t, s, 1, "") })
	agent := b.agent(s)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := b.fire(cancelled, agent, 1, 1); err != nil {
		t.Fatal(err)
	}
	rejected, err := coreagent.OnPreStep(b.root, func(context.Context, coreagent.PreStepPayload, func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	b.mustFire(agent, 1, 1)
	rejected.Dispose()
	if got := contextTexts(t, s); len(got) != 0 {
		t.Fatalf("%q", got)
	}
}

func TestRejectsAnInvalidBrowserZoneAtRequestPreparation(t *testing.T) {
	b := mount(t, nil)
	s := seeded(t, "invalid", func(s *session.Session) { openMessageTurn(t, s, 1, "Etc/UTC") })
	err := b.fire(nil, b.agent(s), 1, 1)
	var typeError *TypeError
	if !errors.As(err, &typeError) || typeError.Message != `browser time zone must be canonical: "Etc/UTC"` {
		t.Fatalf("%v", err)
	}
}

func TestDefaultsToTheProcessZoneResolvedAtLoad(t *testing.T) {
	t.Setenv("TZ", "Asia/Shanghai")
	b, err := mountWith(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TZ", "America/New_York")
	setClock(t, base)
	s := seeded(t, "system-zone", func(s *session.Session) { openMessageTurn(t, s, 1, "") })
	b.mustFire(b.agent(s), 1, 1)
	if got := contextTexts(t, s); !strings.Contains(got[0], "2026-07-14T08:00:00+08:00[Asia/Shanghai]") {
		t.Fatalf("%q", got)
	}
}

func TestProcessZoneFallsBackToTheLocaltimeLinkAndUTC(t *testing.T) {
	previousEnv, previousLink := lookupEnv, readLink
	t.Cleanup(func() { lookupEnv, readLink = previousEnv, previousLink })
	lookupEnv = func(string) (string, bool) { return "", false }
	readLink = func(string) (string, error) { return "/usr/share/zoneinfo/Europe/Berlin", nil }
	if zone := processTimeZone(); zone != "Europe/Berlin" {
		t.Fatal(zone)
	}
	readLink = func(string) (string, error) { return "", errors.New("missing") }
	if zone := processTimeZone(); zone != "UTC" {
		t.Fatal(zone)
	}
	lookupEnv = func(string) (string, bool) { return ":Asia/Tokyo", true }
	if zone := processTimeZone(); zone != "Asia/Tokyo" {
		t.Fatal(zone)
	}
}

func TestFailsLoudForAnInvalidZoneOrRefreshInterval(t *testing.T) {
	t.Setenv("TZ", "UTC")
	if _, err := mountWith(t, map[string]any{"timeZone": "Not/A_Real_Zone"}); err == nil || !strings.Contains(err.Error(), `time-context: invalid IANA timeZone "Not/A_Real_Zone"`) {
		t.Fatalf("%v", err)
	}
	for _, value := range []float64{-1, 0.5, maxSafeInteger + 1} {
		if _, err := mountWith(t, map[string]any{"refreshIntervalMs": value}); err == nil || !strings.Contains(err.Error(), "time-context: refreshIntervalMs must be a non-negative safe integer") {
			t.Fatalf("%v: %v", value, err)
		}
	}
}

func TestRemovesItsListenerWhenThePluginDisposes(t *testing.T) {
	b := mount(t, nil)
	s := seeded(t, "dispose", func(s *session.Session) { openMessageTurn(t, s, 1, "") })
	agent := b.agent(s)
	b.mustFire(agent, 1, 1)
	if err := b.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	b.mustFire(agent, 1, 2)
	if got := contextTexts(t, s); len(got) != 1 {
		t.Fatalf("%q", got)
	}
}

func TestFoldCollectsZonesPerTurnAndClearsTurnInjection(t *testing.T) {
	event := func(eventType string, data any, at int64) session.SessionEvent {
		scratch, _ := session.NewSession("fold", nil, nil, nil, nil)
		appendEvent(t, scratch, eventType, data)
		e := scratch.Events()[0]
		e.Time = at
		return e
	}
	state := Projection().Init(session.SessionHeader{}, 0)
	// A zone before any turn start is not collected.
	state = FoldState(state, event(session.EventUserMessage, userMessage("x", userSource(map[string]string{"clientTimeZone": "Asia/Tokyo"})), 1))
	if len(state.BrowserTimeZones) != 0 || *state.LastMessageTime != 1 {
		t.Fatalf("%+v", state)
	}
	state = FoldState(state, event(session.EventTurnStart, session.TurnStartData{Turn: 1}, 2))
	for _, zone := range []string{"Asia/Tokyo", "Bad zone", "Asia/Tokyo"} {
		state = FoldState(state, event(session.EventUserMessage, userMessage("x", userSource(map[string]string{"clientTimeZone": zone})), 3))
	}
	if strings.Join(state.BrowserTimeZones, ",") != "Asia/Tokyo,Bad zone" {
		t.Fatalf("%+v", state.BrowserTimeZones)
	}
	reading := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("r")}, llm.MessageSource{Kind: Name, Raw: json.RawMessage(`{"kind":"time-context"}`)})
	state = FoldState(state, event(session.EventUserMessage, reading, 4))
	if *state.LastInjectionTime != 4 || *state.LastTurnInjectionTime != 4 {
		t.Fatalf("%+v", state)
	}
	state = FoldState(state, event(session.EventTurnEnd, map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, 5))
	if state.LastTurnInjectionTime != nil || *state.LastInjectionTime != 4 {
		t.Fatalf("%+v", state)
	}
	state = FoldState(state, event(session.EventTurnStart, session.TurnStartData{Turn: 2}, 6))
	if len(state.BrowserTimeZones) != 0 || *state.BrowserTurn != 2 {
		t.Fatalf("%+v", state)
	}
	encoded, _ := json.Marshal(state)
	decoded, err := decodeState(encoded)
	if err != nil || *decoded.LastInjectionTime != 4 {
		t.Fatalf("%v %+v", err, decoded)
	}
	if _, err := decodeState(json.RawMessage(`{"lastMessageTime":null}`)); err == nil {
		t.Fatal("accepted a partial checkpoint")
	}
}

func TestBrowserRequestZoneContext(t *testing.T) {
	browser := func(zone string) llm.Message {
		return userMessage(zone, userSource(map[string]string{"rpcId": "rpc-" + zone, "clientTimeZone": zone}))
	}
	plugin := userMessage("plugin", llm.MessageSource{Kind: "test", Raw: json.RawMessage(`{"kind":"test"}`)})
	check := func(messages []llm.Message, entered []string, want BrowserTimeZoneContext) {
		t.Helper()
		got, err := DeriveBrowserTimeZoneContext(messages, entered)
		if err != nil || got.Kind != want.Kind || got.TimeZone != want.TimeZone || strings.Join(got.TimeZones, ",") != strings.Join(want.TimeZones, ",") {
			t.Fatalf("%+v %v", got, err)
		}
	}
	check([]llm.Message{plugin}, nil, BrowserTimeZoneContext{Kind: BrowserMissing})
	check([]llm.Message{browser("Asia/Shanghai"), browser("Asia/Shanghai")}, nil, BrowserTimeZoneContext{Kind: BrowserResolved, TimeZone: "Asia/Shanghai"})
	check([]llm.Message{browser("Asia/Shanghai"), browser("America/New_York")}, nil, BrowserTimeZoneContext{Kind: BrowserMixed, TimeZones: []string{"America/New_York", "Asia/Shanghai"}})
	check([]llm.Message{browser("America/New_York")}, []string{"Asia/Shanghai"}, BrowserTimeZoneContext{Kind: BrowserMixed, TimeZones: []string{"America/New_York", "Asia/Shanghai"}})

	if zone, ok := ReportedBrowserTimeZone(userMessage("z", userSource(map[string]string{"clientTimeZone": "Europe/London"}))); !ok || zone != "Europe/London" {
		t.Fatal(zone)
	}
	if _, ok := ReportedBrowserTimeZone(userMessage("z", userSource(map[string]string{"rpcId": "rpc"}))); ok {
		t.Fatal("no zone")
	}
	if _, ok := ReportedBrowserTimeZone(userMessage("z", llm.MessageSource{Kind: "retry", Raw: json.RawMessage(`{"kind":"retry","clientTimeZone":"Asia/Shanghai"}`)})); ok {
		t.Fatal("retry source")
	}

	refusal := func(zone string, entered []string) *TypeError {
		t.Helper()
		_, err := DeriveBrowserTimeZoneContext([]llm.Message{browser(zone)}, entered)
		var typeError *TypeError
		if !errors.As(err, &typeError) {
			t.Fatalf("%q: %v", zone, err)
		}
		return typeError
	}
	for zone, want := range map[string]string{
		"":        `browser time zone must be canonical UTC or IANA Area/Location: ""`,
		"+08:00":  `browser time zone must be canonical UTC or IANA Area/Location: "+08:00"`,
		" UTC":    `browser time zone must be canonical UTC or IANA Area/Location: " UTC"`,
		"Etc/UTC": `browser time zone must be canonical: "Etc/UTC"`,
	} {
		if got := refusal(zone, nil).Message; got != want {
			t.Fatalf("%q: %s", zone, got)
		}
	}
	unsupported := refusal("Not/A_Real_Zone", nil)
	var rangeError *utiltime.RangeError
	if unsupported.Message != `browser time zone is unsupported: "Not/A_Real_Zone"` || !errors.As(unsupported, &rangeError) {
		t.Fatalf("%+v", unsupported)
	}
	if got := refusal("Not/A_Real_Zone", []string{"+08:00"}).Message; got != `browser time zone must be canonical UTC or IANA Area/Location: "+08:00"` {
		t.Fatal(got)
	}

	if !strings.Contains(RenderBrowserTimeZoneContext(BrowserTimeZoneContext{Kind: BrowserMixed, TimeZones: []string{"America/New_York", "Asia/Shanghai"}}), `mixed ["America/New_York","Asia/Shanghai"]`) {
		t.Fatal("mixed")
	}
	if !strings.Contains(RenderBrowserTimeZoneContext(BrowserTimeZoneContext{Kind: BrowserMissing}), "unavailable") {
		t.Fatal("missing")
	}
}

func TestFormatTimestampOffsets(t *testing.T) {
	for zone, want := range map[string]string{
		"UTC":              "2026-07-14T00:00:00+00:00[UTC]",
		"Asia/Kolkata":     "2026-07-14T05:30:00+05:30[Asia/Kolkata]",
		"America/St_Johns": "2026-07-13T21:30:00-02:30[America/St_Johns]",
	} {
		_, location, err := resolveTimeZone(zone)
		if err != nil {
			t.Fatal(err)
		}
		if got := FormatTimestamp(base, &TimestampFormatter{location: location}, zone); got != want {
			t.Fatalf("%s: %s", zone, got)
		}
	}
	if got := formatOffset(-(5*3600 + 53*60 + 28)); got != "-05:53:28" {
		t.Fatal(got)
	}
}
