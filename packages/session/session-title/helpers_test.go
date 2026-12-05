// Go-only test glue shared by the ported session-title specs.

package sessiontitle

import (
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

type world struct {
	ctx         cordis.Context
	sessions    *session.SessionStore
	projections *sp.SessionProjectionRegistry
	titles      *SessionTitleService
	fiber       *cordis.Fiber
	logs        *logSink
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
	return append([]string{}, s.warnings...)
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func configOf(words, fallbackBytes, titleBytes int) map[string]any {
	return map[string]any{"fallbackMaxWords": float64(words), "fallbackMaxBytes": float64(fallbackBytes), "maxTitleBytes": float64(titleBytes)}
}

// mount builds sessions + projections + agents and, when config != nil, the
// session-title service.
func mount(t *testing.T, config map[string]any) *world {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	w := &world{ctx: root, logs: &logSink{}}
	if _, err := root.LogExporter(w.logs); err != nil {
		t.Fatal(err)
	}
	must(root.Plugin(session.Plugin{}, nil))
	must(agenttest.Mount(root))
	w.sessions, _ = cordis.Get(root, session.Key)
	w.projections, _ = cordis.Get(root, sp.Key)
	if config != nil {
		w.mountTitle(t, config)
	}
	return w
}

func (w *world) mountTitle(t *testing.T, config map[string]any) {
	t.Helper()
	fiber, err := w.ctx.Plugin(&Plugin{}, config)
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("session-title not active: %v", fiber.Error())
	}
	w.fiber = fiber
	w.titles, _ = cordis.Get(w.ctx, Key)
}

func (w *world) create(id string) *session.Session {
	return must(w.sessions.Create(w.ctx, session.SessionID(id), nil))
}

// settle waits for deferred title work (DSH: setTimeout(0)).
func (w *world) settle() {
	if w.titles != nil {
		w.titles.Idle()
	}
}

var appendIntent = &session.SurfaceIntent{SurfaceOp: session.AppendOp}

func appendHumanPrompt(s *session.Session, text string) session.SessionEvent {
	return must(s.Append(session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser}), appendIntent))
}

func appendRoute(s *session.Session, reason string) session.SessionEvent {
	return must(s.Append(session.EventRequestHeader, map[string]any{
		"header": map[string]any{"config": map[string]any{"provider": "main-route", "model": "chat-model"}},
		"reason": reason,
	}, nil))
}

func turnStart(s *session.Session, turn int) {
	must(s.Append(session.EventTurnStart, map[string]any{"turn": turn}, nil))
}

func titleEvents(s *session.Session) []session.SessionEvent {
	out := []session.SessionEvent{}
	for _, event := range s.Events() {
		if event.Type == EventSessionTitle {
			out = append(out, event)
		}
	}
	return out
}

func wantErr(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error %v, want %q", err, want)
	}
}

func agenttestMount(root cordis.Context) (any, error) { return agenttest.Mount(root) }
