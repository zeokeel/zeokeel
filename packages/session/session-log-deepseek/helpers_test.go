// Go-only test harness (DSH tests mount the same plugins on a fresh Context).

package sessionlogdeepseek

import (
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	ext "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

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
	return append([]string{}, s.warnings...)
}

type host struct {
	root     cordis.Context
	sessions *session.SessionStore
	registry *ext.DeepSeekLlmApiExtensionRegistry
	upload   *cordis.Fiber
	logs     *logSink
}

func newHost(t *testing.T, config map[string]any) *host {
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
	if _, err := root.Plugin(ext.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	h := &host{root: root, logs: logs}
	h.sessions, _ = cordis.Get(root, session.Key)
	h.registry, _ = cordis.Get(root, ext.Key)
	if config != nil {
		h.upload = h.mountUpload(t, config)
	}
	return h
}

func (h *host) mountUpload(t *testing.T, config map[string]any) *cordis.Fiber {
	t.Helper()
	fiber, err := h.root.Plugin(&Plugin{}, config)
	if err != nil {
		t.Fatal(err)
	}
	return fiber
}

func (h *host) service(t *testing.T) *SessionLogDeepSeekService {
	t.Helper()
	service, ok := cordis.Get(h.root, Key)
	if !ok {
		t.Fatal("sessionLogDeepSeek not live")
	}
	return service
}

func (h *host) create(t *testing.T, id string, options *session.CreateSessionOptions) *session.Session {
	t.Helper()
	s, err := h.sessions.Create(h.root, session.SessionID(id), options)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (h *host) prepare(t *testing.T, id session.SessionID, purpose string) *ext.PreparedDeepSeekLlmApiExtensions {
	t.Helper()
	prepared, err := h.registry.Prepare(ext.DeepSeekLlmApiExtensionRequest{
		DeepSeekLlmApiHeaderRequest: ext.DeepSeekLlmApiHeaderRequest{SessionID: string(id), Purpose: purpose},
		Body:                        map[string]any{"messages": []any{map[string]any{"role": "user", "content": strings.Repeat("x", 300)}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return prepared
}

// field returns the prepared `dsh_session_log` as a lossless JSON tree
// (nil when absent).
func field(t *testing.T, prepared *ext.PreparedDeepSeekLlmApiExtensions) map[string]any {
	t.Helper()
	value, ok := prepared.Fields[FieldName]
	if !ok {
		return nil
	}
	return normalize(t, value).(map[string]any)
}

func normalize(t *testing.T, value any) any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(encoded, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// jsBytes is Buffer.byteLength(JSON.stringify(value)).
func jsBytes(t *testing.T, value any) int {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := sf.ParseJSON(encoded)
	if err != nil {
		t.Fatal(err)
	}
	text, err := sf.MarshalJS(parsed)
	if err != nil {
		t.Fatal(err)
	}
	return len(text)
}

func prefix(value map[string]any, count int) map[string]any {
	out := map[string]any{}
	for k, v := range value {
		out[k] = v
	}
	events := value["events"].([]any)[:count]
	out["events"] = events
	out["throughSeq"] = events[count-1].(map[string]any)["seq"]
	return out
}

func num(v any) int { return int(v.(float64)) }

func accepted(t *testing.T, s *session.Session) int {
	t.Helper()
	through, err := AcceptedThrough(s)
	if err != nil {
		t.Fatal(err)
	}
	return through
}

func mustAccept(t *testing.T, prepared *ext.PreparedDeepSeekLlmApiExtensions) {
	t.Helper()
	if err := prepared.Accept(); err != nil {
		t.Fatal(err)
	}
}

func appendEvent(t *testing.T, s *session.Session, eventType string, data any, surface *session.SurfaceIntent) session.SessionEvent {
	t.Helper()
	event, err := s.Append(eventType, data, surface)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func eventsJSON(t *testing.T, events []session.SessionEvent) any {
	t.Helper()
	return normalize(t, events)
}

func deepEqual(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(want)
		t.Fatalf("got  %s\nwant %s", g, w)
	}
}

func parseEvents(t *testing.T, js string) []session.SessionEvent {
	t.Helper()
	value, err := sf.ParseJSON([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	var out []session.SessionEvent
	for _, item := range value.([]any) {
		event, err := session.EventFromValue(item)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, event)
	}
	return out
}

// fakeLog is the DSH duck-typed Session literal used to observe reads.
type fakeLog struct {
	id     session.SessionID
	events []session.SessionEvent
	reads  int
}

func (f *fakeLog) ID() session.SessionID { return f.id }
func (f *fakeLog) Header() session.SessionHeader {
	return session.SessionHeader{Version: session.SessionFormatVersion}
}
func (f *fakeLog) Seq() session.SessionLogOffset { return session.SessionLogOffset(len(f.events)) }
func (f *fakeLog) EventAt(seq session.SessionSeq) (session.SessionEvent, bool) {
	f.reads++
	if int(seq) >= len(f.events) {
		return session.SessionEvent{}, false
	}
	return f.events[seq], true
}

func parseEventsErr(js string) ([]session.SessionEvent, error) {
	value, err := sf.ParseJSON([]byte(js))
	if err != nil {
		return nil, err
	}
	var out []session.SessionEvent
	for _, item := range value.([]any) {
		event, err := session.EventFromValue(item)
		if err != nil {
			return nil, err
		}
		out = append(out, event)
	}
	return out, nil
}
