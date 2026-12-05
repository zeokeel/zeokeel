// Go-only test harness (DSH tests mount SessionStore plus a fake-telemetry
// plugin composing the coordinator on a fresh Context).

package sessiontelemetry

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

type fakeBackend struct {
	mu            sync.Mutex
	records       []*SessionTelemetryRecord
	calls         []string
	emitError     error
	rejectSeq     *int
	shutdownError error
	flushes       int
}

func (b *fakeBackend) Emit(record *SessionTelemetryRecord) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.emitError != nil {
		panic(b.emitError)
	}
	seq, hasSeq := record.Attributes.Get("event.seq")
	if b.rejectSeq != nil && hasSeq && seq == *b.rejectSeq {
		panic(fmt.Errorf("backend rejected seq %d", *b.rejectSeq))
	}
	b.records = append(b.records, record)
	label := seq
	if !hasSeq {
		label, _ = record.Attributes.Get("telemetry.op")
	}
	b.calls = append(b.calls, fmt.Sprintf("emit:%v", label))
}

func (b *fakeBackend) Flush() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.flushes++
}

func (b *fakeBackend) Shutdown(context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, "shutdown")
	return b.shutdownError
}

func (b *fakeBackend) snapshot() []*SessionTelemetryRecord {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]*SessionTelemetryRecord(nil), b.records...)
}

func (b *fakeBackend) ledger() []*SessionTelemetryRecord {
	out := []*SessionTelemetryRecord{}
	for _, record := range b.snapshot() {
		if record.Channel == ChannelLedger {
			out = append(out, record)
		}
	}
	return out
}

func (b *fakeBackend) ops() []*SessionTelemetryRecord {
	out := []*SessionTelemetryRecord{}
	for _, record := range b.snapshot() {
		if record.Channel == ChannelOps {
			out = append(out, record)
		}
	}
	return out
}

type logSink struct {
	mu       sync.Mutex
	warnings []string
}

func (s *logSink) Export(record cordis.LogRecord) {
	if record.Level != cordis.LogWarn {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.warnings = append(s.warnings, record.Message)
}

func (s *logSink) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.warnings...)
}

type pluginFunc struct {
	name   string
	inject []string
	apply  func(ctx cordis.Context) error
}

func (p pluginFunc) Name() string                                      { return p.name }
func (p pluginFunc) Inject() []string                                  { return p.inject }
func (p pluginFunc) Activate(ctx cordis.Context, _ cordis.Value) error { return p.apply(ctx) }

type harness struct {
	t           *testing.T
	root        cordis.Context
	sessions    *session.SessionStore
	backend     *fakeBackend
	coordinator *SessionTelemetryCoordinator
	fiber       *cordis.Fiber
	logs        *logSink
}

func setup(t *testing.T, backend *fakeBackend, options *SessionTelemetryCaptureOptions) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	logs := &logSink{}
	if _, err := root.LogExporter(logs); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, root: root, backend: backend, logs: logs}
	h.sessions, _ = cordis.Get(root, session.Key)
	h.mount(options)
	return h
}

func (h *harness) mount(options *SessionTelemetryCaptureOptions) {
	h.t.Helper()
	fiber, err := h.root.Plugin(pluginFunc{name: "fake-telemetry", inject: []string{"sessions"}, apply: func(ctx cordis.Context) error {
		coordinator, err := NewSessionTelemetryCoordinator(ctx, h.backend, options)
		h.coordinator = coordinator
		return err
	}}, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	h.fiber = fiber
}

func (h *harness) create(id string, options *session.CreateSessionOptions) *session.Session {
	h.t.Helper()
	s, err := h.sessions.Create(h.root, session.SessionID(id), options)
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

var appendIntent = &session.SurfaceIntent{SurfaceOp: session.AppendOp}

func mustAppend(t *testing.T, s *session.Session, eventType string, data any, intent *session.SurfaceIntent) session.SessionEvent {
	t.Helper()
	event, err := s.Append(eventType, data, intent)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func userMessage(t *testing.T, s *session.Session, text string) session.SessionEvent {
	t.Helper()
	return mustAppend(t, s, session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser}), appendIntent)
}

func appendTurn(t *testing.T, s *session.Session) {
	t.Helper()
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	userMessage(t, s, "hi")
	mustAppend(t, s, session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: session.TurnEndCompleted}}, nil)
}

func seqs(records []*SessionTelemetryRecord) []any {
	out := []any{}
	for _, record := range records {
		seq, _ := record.Attributes.Get("event.seq")
		out = append(out, seq)
	}
	return out
}

func types(records []*SessionTelemetryRecord) []string {
	out := []string{}
	for _, record := range records {
		value, _ := record.Attributes.Get("event.type")
		text, _ := value.(string)
		out = append(out, text)
	}
	return out
}

var errExploded = errors.New("rule exploded")
