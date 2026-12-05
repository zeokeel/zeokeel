// Port of DSH packages/session/session-telemetry/tests/redact.spec.ts.

package sessiontelemetry

import (
	"reflect"
	"strings"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const fixtureSecret = "sk-fixture1234567890"

func bodyText(t *testing.T, body any) string {
	t.Helper()
	encoded, err := sf.MarshalJS(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestRecordPassesThroughUnchangedWithoutListener(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	s := h.create("w", nil)
	userMessage(t, s, "key "+fixtureSecret)
	if body := bodyText(t, h.backend.snapshot()[0].Body); !strings.Contains(body, `"text":"key `+fixtureSecret+`"`) {
		t.Fatal(body)
	}
}

func TestMountedRuleAppliesToEveryRecordIncludingOps(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	if _, err := OnRecord(h.root, func(_ *SessionTelemetryRecord, next func() *SessionTelemetryRecord) *SessionTelemetryRecord {
		record := *next()
		record.Body = sf.NewObject("scrubbed", true)
		return &record
	}); err != nil {
		t.Fatal(err)
	}
	s := h.create("rule", nil)
	userMessage(t, s, fixtureSecret)
	if body := bodyText(t, h.backend.snapshot()[0].Body); body != `{"scrubbed":true}` {
		t.Fatal(body)
	}
	// The dispose-time shutdown ops record passes through the same waterfall.
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	ops := h.backend.ops()
	if len(ops) != 1 || bodyText(t, ops[0].Body) != `{"scrubbed":true}` {
		t.Fatalf("%+v", ops)
	}
}

func TestRuleKeepsCanonicalLogUntouched(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	if _, err := OnRecord(h.root, func(_ *SessionTelemetryRecord, next func() *SessionTelemetryRecord) *SessionTelemetryRecord {
		record := *next()
		record.Body = nil
		return &record
	}); err != nil {
		t.Fatal(err)
	}
	s := h.create("log", nil)
	userMessage(t, s, fixtureSecret)
	if logged := bodyText(t, s.Events()[0].Data); !strings.Contains(logged, fixtureSecret) {
		t.Fatal(logged)
	}
}

func TestListenersStackOutermostFirst(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	order := []string{}
	if _, err := OnRecord(h.root, func(_ *SessionTelemetryRecord, next func() *SessionTelemetryRecord) *SessionTelemetryRecord {
		order = append(order, "outer-before")
		record := *next()
		order = append(order, "outer-after")
		record.Attributes = record.Attributes.With("outer", 1)
		return &record
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := OnRecord(h.root, func(_ *SessionTelemetryRecord, next func() *SessionTelemetryRecord) *SessionTelemetryRecord {
		order = append(order, "inner")
		record := *next()
		record.Attributes = record.Attributes.With("inner", 1)
		return &record
	}); err != nil {
		t.Fatal(err)
	}
	s := h.create("stack", nil)
	userMessage(t, s, "hi")
	if !reflect.DeepEqual(order, []string{"outer-before", "inner", "outer-after"}) {
		t.Fatal(order)
	}
	attributes := h.backend.snapshot()[0].Attributes
	if outer, _ := attributes.Get("outer"); outer != 1 {
		t.Fatal(attributes)
	}
	if inner, _ := attributes.Get("inner"); inner != 1 {
		t.Fatal(attributes)
	}
}

func TestListenerSkippingNextReplacesEverythingBeneath(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	called := false
	if _, err := OnRecord(h.root, func(*SessionTelemetryRecord, func() *SessionTelemetryRecord) *SessionTelemetryRecord {
		return &SessionTelemetryRecord{Channel: ChannelOps, Severity: SeverityInfo, Attributes: Attributes{}, Body: "replaced"}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := OnRecord(h.root, func(_ *SessionTelemetryRecord, next func() *SessionTelemetryRecord) *SessionTelemetryRecord {
		called = true
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	s := h.create("veto", nil)
	userMessage(t, s, "hi")
	if h.backend.snapshot()[0].Body != "replaced" || called {
		t.Fatal(h.backend.snapshot()[0].Body, called)
	}
}

func TestThrowingRuleWithholdsRecordFailClosed(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	if _, err := OnRecord(h.root, func(*SessionTelemetryRecord, func() *SessionTelemetryRecord) *SessionTelemetryRecord {
		panic(errExploded)
	}); err != nil {
		t.Fatal(err)
	}
	s := h.create("closed", nil)
	userMessage(t, s, "hi")
	if len(h.backend.snapshot()) != 0 || len(s.Events()) != 1 {
		t.Fatalf("%d %d", len(h.backend.snapshot()), len(s.Events()))
	}
}
