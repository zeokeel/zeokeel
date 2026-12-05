// Port of DSH packages/llm/token-meter/tests/turn-usage.spec.ts.

package tokenmeter

import (
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// Chunk fixtures shared by the attempt cases.
const (
	finishError   = `{"type":"finish","reason":{"kind":"error","failure":{"code":"HTTP","message":"failed"}}}`
	finishStop    = `{"type":"finish","reason":{"kind":"stop"}}`
	finishAborted = `{"type":"finish","reason":{"kind":"aborted","failure":{"message":"aborted","code":"ABORTED"}}}`
)

// turnEvent builds one synthetic Turn-local event envelope.
func turnEvent(t *testing.T, seq int, eventType string, data string) session.SessionEvent {
	t.Helper()
	return eventValue(t, `{"type":"`+eventType+`","seq":`+itoa(seq)+`,"time":`+itoa(seq)+`,"data":`+data+`}`)
}

// usageOverrides mutates the DSH sample usage object.
type usageOverrides func(*llm.TokenUsage)

// sampleUsage builds the spec's 100/20/170/50 sample with optional overrides.
func sampleUsage(t *testing.T, overrides usageOverrides) llm.TokenUsage {
	t.Helper()
	value := llm.TokenUsage{InputTokens: 100, OutputTokens: 20, TotalTokens: intp(170), CacheReadTokens: intp(50)}
	if overrides != nil {
		overrides(&value)
	}
	return value
}

// usageJSON renders a usage object, dropping nil buckets the way the spec's
// Object.fromEntries filter does.
func usageJSON(t *testing.T, value llm.TokenUsage) string {
	t.Helper()
	fields := []string{}
	appendOptional := func(name string, number *int) {
		if number == nil {
			return
		}
		fields = append(fields, `"`+name+`":`+itoa(*number))
	}
	fields = append(fields, `"inputTokens":`+itoa(value.InputTokens), `"outputTokens":`+itoa(value.OutputTokens))
	appendOptional("totalTokens", value.TotalTokens)
	appendOptional("cacheReadTokens", value.CacheReadTokens)
	appendOptional("cacheWriteTokens", value.CacheWriteTokens)
	appendOptional("reasoningTokens", value.ReasoningTokens)
	out := "{"
	for index, field := range fields {
		if index > 0 {
			out += ","
		}
		out += field
	}
	return out + "}"
}

// usageChunkOf wraps a usage object in its stream chunk.
func usageChunkOf(t *testing.T, value llm.TokenUsage) string {
	t.Helper()
	return `{"type":"usage","usage":` + usageJSON(t, value) + `}`
}

// messageEvent builds one assistant/message envelope with optional usage.
func messageEvent(t *testing.T, seq int, usage *llm.TokenUsage, provider, model string, step int, streamUsage *llm.TokenUsage) session.SessionEvent {
	t.Helper()
	stream := `[{"type":"chunk","time":` + itoa(seq) + `,"chunk":{"type":"block-start","index":0,"blockType":"text"}}`
	if streamUsage != nil {
		stream += `,{"type":"chunk","time":` + itoa(seq) + `,"chunk":{"type":"usage","usage":` + usageJSON(t, *streamUsage) + `}}`
	}
	stream += `]`
	extra := ""
	if usage != nil {
		extra = `,"usage":` + usageJSON(t, *usage)
	}
	payload := `{"turn":1,"step":` + itoa(step) + `,"stream":` + stream +
		`,"message":{"id":"message-` + itoa(seq) + `","role":"assistant","content":[{"type":"text","text":"done"}],` +
		`"source":{"kind":"model","provider":"` + provider + `","model":"` + model + `"}}` + extra + `}`
	return turnEvent(t, seq, session.EventAssistantMessage, payload)
}

// attemptEvent builds one assistant/attempt envelope from raw chunks.
func attemptEvent(t *testing.T, seq int, chunks ...string) session.SessionEvent {
	t.Helper()
	records := []string{}
	for index, chunk := range chunks {
		records = append(records, `{"type":"chunk","time":`+itoa(seq+index)+`,"chunk":`+chunk+`}`)
	}
	payload := `{"turn":1,"step":1,"stream":[` + joinStrings(records, ",") + `]}`
	return turnEvent(t, seq, session.EventAssistantAttempt, payload)
}

// completeAttempt wraps middle events with the turn lifecycle boundaries.
func completeAttempt(t *testing.T, middle ...session.SessionEvent) []session.SessionEvent {
	events := []session.SessionEvent{
		turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
		turnEvent(t, 2, session.EventStepStart, `{"turn":1,"step":1}`),
	}
	events = append(events, middle...)
	events = append(events,
		turnEvent(t, 90, session.EventStepEnd, `{"turn":1,"step":1}`),
		turnEvent(t, 91, session.EventTurnEnd, `{"turn":1,"reason":{"kind":"completed"}}`),
	)
	return events
}

func TestTurnUsagePreservesAuthoritativeTotalsAndOptionalBuckets(t *testing.T) {
	value := sampleUsage(t, func(u *llm.TokenUsage) {
		u.CacheWriteTokens = intp(0)
		u.ReasoningTokens = intp(8)
	})
	got := DeriveTurnTokenUsage(completeAttempt(t, messageEvent(t, 3, &value, "deepseek", "deepseek-chat", 1, &value)))
	if got == nil {
		t.Fatal("no usage derived")
	}
	eq(t, *got, TurnTokenUsage{
		UncachedInputTokens: 100, OutputTokens: 20, TotalTokens: 170,
		CacheReadTokens: intp(50), CacheWriteTokens: intp(0), ReasoningTokens: intp(8),
		Routes: []TurnTokenUsageRoute{{Provider: "deepseek", Model: "deepseek-chat"}},
	})
}

func TestTurnUsageDerivesAnExactTotalOnlyWithBothCacheBuckets(t *testing.T) {
	derived := sampleUsage(t, func(u *llm.TokenUsage) {
		u.TotalTokens = nil
		u.InputTokens, u.OutputTokens = 10, 4
		u.CacheReadTokens, u.CacheWriteTokens = intp(2), intp(1)
	})
	got := DeriveTurnTokenUsage(completeAttempt(t, messageEvent(t, 3, &derived, "deepseek", "deepseek-chat", 1, &derived)))
	if got == nil || got.TotalTokens != 17 {
		t.Fatalf("derived total wrong: %#v", got)
	}
	missing := sampleUsage(t, func(u *llm.TokenUsage) {
		u.TotalTokens = nil
		u.CacheWriteTokens = nil
	})
	if DeriveTurnTokenUsage(completeAttempt(t, messageEvent(t, 3, &missing, "deepseek", "deepseek-chat", 1, &missing))) != nil {
		t.Fatal("missing cache buckets still produced a total")
	}
}

func TestTurnUsageFinalMessageUsageReplacesTheStreamingSample(t *testing.T) {
	final := sampleUsage(t, func(u *llm.TokenUsage) {
		u.InputTokens, u.OutputTokens, u.TotalTokens, u.CacheReadTokens = 30, 5, intp(45), intp(10)
	})
	stream := sampleUsage(t, nil)
	got := DeriveTurnTokenUsage(completeAttempt(t, messageEvent(t, 4, &final, "deepseek", "deepseek-chat", 1, &stream)))
	if got == nil {
		t.Fatal("no usage derived")
	}
	eq(t, got.TotalTokens, 45)
	eq(t, got.UncachedInputTokens, 30)
	eq(t, got.OutputTokens, 5)
}

func TestTurnUsageKeepsTheLatestSampleWhenTheFinalMessageOmitsUsage(t *testing.T) {
	stream := sampleUsage(t, nil)
	got := DeriveTurnTokenUsage(completeAttempt(t, messageEvent(t, 4, nil, "deepseek", "deepseek-chat", 1, &stream)))
	if got == nil {
		t.Fatal("no usage derived")
	}
	eq(t, got.TotalTokens, 170)
	eq(t, got.UncachedInputTokens, 100)
}

func TestTurnUsageCountsAnErrorFinishedAttemptOnceAcrossARetry(t *testing.T) {
	first := sampleUsage(t, nil)
	second := sampleUsage(t, func(u *llm.TokenUsage) {
		u.InputTokens, u.OutputTokens, u.TotalTokens, u.CacheReadTokens = 40, 10, intp(70), intp(20)
	})
	events := completeAttempt(t,
		attemptEvent(t, 3, usageChunkOf(t, first), finishError),
		turnEvent(t, 5, "llm/retry", `{"turn":1,"step":1}`),
		turnEvent(t, 6, "llm/retry-started", `{"turn":1,"step":1,"retry":1}`),
		messageEvent(t, 7, &second, "deepseek", "deepseek-chat", 1, &second),
	)
	got := DeriveTurnTokenUsage(events)
	if got == nil {
		t.Fatal("no usage derived")
	}
	eq(t, *got, TurnTokenUsage{
		UncachedInputTokens: 140, OutputTokens: 30, TotalTokens: 240, CacheReadTokens: intp(70),
	})
}

func TestTurnUsageDoesNotInventAnAttemptForAScheduledRetry(t *testing.T) {
	first := sampleUsage(t, nil)
	events := completeAttempt(t,
		attemptEvent(t, 3, usageChunkOf(t, first), finishError),
		turnEvent(t, 4, "llm/retry", `{"turn":1,"step":1}`),
	)
	got := DeriveTurnTokenUsage(events)
	if got == nil {
		t.Fatal("no usage derived")
	}
	eq(t, got.TotalTokens, 170)
	eq(t, got.UncachedInputTokens, 100)
}

func TestTurnUsageFailsClosedForMissingLifecycleOrUsage(t *testing.T) {
	value := sampleUsage(t, nil)
	missingLifecycle := []session.SessionEvent{
		turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
		messageEvent(t, 2, &value, "deepseek", "deepseek-chat", 1, &value),
		turnEvent(t, 3, session.EventTurnEnd, `{"turn":1,"reason":{"kind":"completed"}}`),
	}
	if DeriveTurnTokenUsage(missingLifecycle) != nil {
		t.Fatal("missing step boundary produced usage")
	}
	if DeriveTurnTokenUsage(completeAttempt(t, messageEvent(t, 3, nil, "deepseek", "deepseek-chat", 1, nil))) != nil {
		t.Fatal("missing attempt usage produced a result")
	}
}

func TestTurnUsageFailsClosedForInvalidUsage(t *testing.T) {
	cases := []struct {
		label string
		usage llm.TokenUsage
	}{
		{"negative", sampleUsage(t, func(u *llm.TokenUsage) { u.InputTokens = -1 })},
		{"negative cache read", sampleUsage(t, func(u *llm.TokenUsage) { u.CacheReadTokens = intp(-1) })},
		{"negative exact prompt", sampleUsage(t, func(u *llm.TokenUsage) {
			u.OutputTokens, u.TotalTokens, u.CacheReadTokens = 20, intp(10), nil
		})},
		{"total below known prompt", sampleUsage(t, func(u *llm.TokenUsage) { u.TotalTokens = intp(160) })},
		{"contradictory complete buckets", sampleUsage(t, func(u *llm.TokenUsage) {
			u.TotalTokens, u.CacheWriteTokens = intp(171), intp(0)
		})},
		{"reasoning exceeds output", sampleUsage(t, func(u *llm.TokenUsage) { u.ReasoningTokens = intp(21) })},
	}
	for _, testCase := range cases {
		got := DeriveTurnTokenUsage(completeAttempt(t, messageEvent(t, 3, &testCase.usage, "deepseek", "deepseek-chat", 1, &testCase.usage)))
		if got != nil {
			t.Fatalf("%s usage was accepted: %#v", testCase.label, got)
		}
	}
}

func TestTurnUsageOmitsOptionalAggregatesAndRoutesWhenNotUniversal(t *testing.T) {
	first := sampleUsage(t, func(u *llm.TokenUsage) {
		u.TotalTokens, u.CacheWriteTokens, u.ReasoningTokens = intp(175), intp(5), intp(2)
	})
	second := sampleUsage(t, func(u *llm.TokenUsage) {
		u.CacheReadTokens, u.CacheWriteTokens, u.ReasoningTokens = nil, nil, nil
	})
	events := []session.SessionEvent{
		turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
		turnEvent(t, 2, session.EventStepStart, `{"turn":1,"step":1}`),
		messageEvent(t, 3, &first, "deepseek", "deepseek-chat", 1, &first),
		turnEvent(t, 4, session.EventStepEnd, `{"turn":1,"step":1}`),
		turnEvent(t, 5, session.EventStepStart, `{"turn":1,"step":2}`),
		turnEvent(t, 6, session.EventAssistantMessage, `{"turn":1,"step":2,`+
			`"message":{"id":"message-6","role":"assistant","content":[],"source":{"kind":"model","provider":"","model":""}},`+
			`"usage":`+usageJSON(t, second)+`}`),
		turnEvent(t, 7, session.EventStepEnd, `{"turn":1,"step":2}`),
		turnEvent(t, 8, session.EventTurnEnd, `{"turn":1,"reason":{"kind":"completed"}}`),
	}
	got := DeriveTurnTokenUsage(events)
	if got == nil {
		t.Fatal("no usage derived")
	}
	eq(t, *got, TurnTokenUsage{UncachedInputTokens: 200, OutputTokens: 40, TotalTokens: 345})
}

func TestTurnUsageSumsStepsAndPreservesDistinctRoutes(t *testing.T) {
	value := sampleUsage(t, nil)
	events := []session.SessionEvent{
		turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
		turnEvent(t, 2, session.EventStepStart, `{"turn":1,"step":1}`),
		messageEvent(t, 3, &value, "deepseek", "deepseek-chat", 1, &value),
		turnEvent(t, 4, session.EventStepEnd, `{"turn":1,"step":1}`),
		turnEvent(t, 5, session.EventStepStart, `{"turn":1,"step":2}`),
		messageEvent(t, 6, &value, "openai", "gpt-5", 2, &value),
		turnEvent(t, 7, session.EventStepEnd, `{"turn":1,"step":2}`),
		turnEvent(t, 8, session.EventTurnEnd, `{"turn":1,"reason":{"kind":"completed"}}`),
	}
	got := DeriveTurnTokenUsage(events)
	if got == nil {
		t.Fatal("no usage derived")
	}
	eq(t, *got, TurnTokenUsage{
		UncachedInputTokens: 200, OutputTokens: 40, TotalTokens: 340, CacheReadTokens: intp(100),
		Routes: []TurnTokenUsageRoute{{Provider: "deepseek", Model: "deepseek-chat"}, {Provider: "openai", Model: "gpt-5"}},
	})
}

func TestTurnUsageFailsClosedWhenAggregationOverflows(t *testing.T) {
	half := session.MaxSafeInteger/2 + 1
	attempt := sampleUsage(t, func(u *llm.TokenUsage) {
		u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.TotalTokens = 0, 0, nil, intp(half)
	})
	events := []session.SessionEvent{
		turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
		turnEvent(t, 2, session.EventStepStart, `{"turn":1,"step":1}`),
		messageEvent(t, 3, &attempt, "deepseek", "deepseek-chat", 1, &attempt),
		turnEvent(t, 4, session.EventStepEnd, `{"turn":1,"step":1}`),
		turnEvent(t, 5, session.EventStepStart, `{"turn":1,"step":2}`),
		messageEvent(t, 6, &attempt, "deepseek", "deepseek-chat", 2, &attempt),
		turnEvent(t, 7, session.EventStepEnd, `{"turn":1,"step":2}`),
		turnEvent(t, 8, session.EventTurnEnd, `{"turn":1,"reason":{"kind":"completed"}}`),
	}
	if DeriveTurnTokenUsage(events) != nil {
		t.Fatal("overflow was accepted")
	}
}

func TestTurnUsageClosesASampledAttemptAtStepEnd(t *testing.T) {
	value := sampleUsage(t, nil)
	events := completeAttempt(t,
		attemptEvent(t, 3, usageChunkOf(t, value), finishStop),
		turnEvent(t, 5, "tool/call", `{"turn":1,"step":1,"callId":"c","name":"bash","arguments":"{}"}`),
	)
	got := DeriveTurnTokenUsage(events)
	if got == nil || got.TotalTokens != 170 {
		t.Fatalf("unexpected result %#v", got)
	}
}

func TestTurnUsageAcceptsAnAbortedFinishAfterObservingUsage(t *testing.T) {
	value := sampleUsage(t, nil)
	events := completeAttempt(t,
		attemptEvent(t, 3, usageChunkOf(t, value), finishAborted),
	)
	got := DeriveTurnTokenUsage(events)
	if got == nil || got.TotalTokens != 170 {
		t.Fatalf("unexpected result %#v", got)
	}
}

func TestTurnUsageFailsClosedForInvalidLifecycles(t *testing.T) {
	value := sampleUsage(t, nil)
	usageText := usageJSON(t, value)

	messageOf := func(seq int) string {
		return `{"turn":1,"step":1,"message":{"id":"message-` + itoa(seq) + `","role":"assistant","content":[{"type":"text","text":"done"}],` +
			`"source":{"kind":"model","provider":"deepseek","model":"deepseek-chat"}},"usage":` + usageText + `}`
	}
	cases := []struct {
		label  string
		events []session.SessionEvent
	}{
		{"empty turn", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventTurnEnd, `{"turn":1,"reason":{"kind":"completed"}}`),
		}},
		{"duplicate turn start", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventTurnStart, `{"turn":1}`),
		}},
		{"wrong turn end", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventTurnEnd, `{"turn":2,"reason":{"kind":"completed"}}`),
		}},
		{"turn end during an open attempt", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventStepStart, `{"turn":1,"step":1}`),
			turnEvent(t, 3, session.EventTurnEnd, `{"turn":1,"reason":{"kind":"completed"}}`),
		}},
		{"duplicate turn end", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventTurnEnd, `{"turn":1,"reason":{"kind":"completed"}}`),
			turnEvent(t, 3, session.EventTurnEnd, `{"turn":1,"reason":{"kind":"completed"}}`),
		}},
		{"event after turn end", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventTurnEnd, `{"turn":1,"reason":{"kind":"completed"}}`),
			turnEvent(t, 3, session.EventStepStart, `{"turn":1,"step":1}`),
		}},
		{"wrong-turn step start", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventStepStart, `{"turn":2,"step":1}`),
		}},
		{"nested step start", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventStepStart, `{"turn":1,"step":1}`),
			turnEvent(t, 3, session.EventStepStart, `{"turn":1,"step":2}`),
		}},
		{"retry start without a scheduled retry", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, "llm/retry-started", `{"turn":1,"step":1,"retry":1}`),
		}},
		{"retry start after a final message", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventStepStart, `{"turn":1,"step":1}`),
			turnEvent(t, 3, session.EventAssistantMessage, messageOf(3)),
			turnEvent(t, 4, "llm/retry-started", `{"turn":1,"step":1,"retry":1}`),
		}},
		{"retry start for the wrong step", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventStepStart, `{"turn":1,"step":1}`),
			attemptEvent(t, 3, usageChunkOf(t, value), finishError),
			turnEvent(t, 4, "llm/retry", `{"turn":1,"step":1}`),
			turnEvent(t, 5, "llm/retry-started", `{"turn":1,"step":2,"retry":1}`),
		}},
		{"attempt outside a step", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			attemptEvent(t, 2, usageChunkOf(t, value)),
		}},
		{"attempt for the wrong step", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventStepStart, `{"turn":1,"step":1}`),
			attemptEvent(t, 3, usageChunkOf(t, value)),
		}},
		{"error finish without usage", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventStepStart, `{"turn":1,"step":1}`),
			attemptEvent(t, 3, finishError),
		}},
		{"retry outside an attempt", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, "llm/retry", `{"turn":1,"step":1}`),
		}},
		{"retry for the wrong step", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventStepStart, `{"turn":1,"step":1}`),
			attemptEvent(t, 3, usageChunkOf(t, value), finishError),
			turnEvent(t, 4, "llm/retry", `{"turn":1,"step":2}`),
		}},
		{"retry after a final message", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventStepStart, `{"turn":1,"step":1}`),
			turnEvent(t, 3, session.EventAssistantMessage, messageOf(3)),
			turnEvent(t, 4, "llm/retry", `{"turn":1,"step":1}`),
		}},
		{"retry before any usage", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventStepStart, `{"turn":1,"step":1}`),
			turnEvent(t, 3, "llm/retry", `{"turn":1,"step":1}`),
		}},
		{"step end outside an attempt", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventStepEnd, `{"turn":1,"step":1}`),
		}},
		{"step end for the wrong step", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventStepStart, `{"turn":1,"step":1}`),
			turnEvent(t, 3, session.EventStepEnd, `{"turn":1,"step":2}`),
		}},
		{"step end before any usage", []session.SessionEvent{
			turnEvent(t, 1, session.EventTurnStart, `{"turn":1}`),
			turnEvent(t, 2, session.EventStepStart, `{"turn":1,"step":1}`),
			turnEvent(t, 3, session.EventStepEnd, `{"turn":1,"step":1}`),
		}},
	}
	for _, testCase := range cases {
		if got := DeriveTurnTokenUsage(testCase.events); got != nil {
			t.Fatalf("%s was accepted: %#v", testCase.label, got)
		}
	}
}

func TestTurnUsageRequiresTheCompleteTurnWindow(t *testing.T) {
	value := sampleUsage(t, nil)
	full := completeAttempt(t, messageEvent(t, 3, &value, "deepseek", "deepseek-chat", 1, &value))
	if DeriveTurnTokenUsage(full[1:]) != nil {
		t.Fatal("missing turn/start produced usage")
	}
	if DeriveTurnTokenUsage(full[:len(full)-1]) != nil {
		t.Fatal("missing turn/end produced usage")
	}
}

// splitChunks splits a comma-joined chunk list at top-level commas.
func splitChunks(chunks string) []string {
	out := []string{}
	depth := 0
	start := 0
	for index := 0; index < len(chunks); index++ {
		switch chunks[index] {
		case '{':
			depth++
		case '}':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, chunks[start:index])
				start = index + 1
			}
		}
	}
	if start < len(chunks) {
		out = append(out, chunks[start:])
	}
	return out
}

// joinStrings joins with a separator.
func joinStrings(values []string, separator string) string {
	out := ""
	for index, value := range values {
		if index > 0 {
			out += separator
		}
		out += value
	}
	return out
}
