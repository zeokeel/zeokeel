// Port of DSH packages/experimental/translator/tests/storage-fixture.ts:
// a Loader-owned anonymous provider, live Sessions, and restartable real
// JSONL storage.

package translator

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// storageWireCall is one external anonymous request.
type storageWireCall struct {
	provider, path, text, source, target string
}

type storageOptions struct {
	reply           func(call storageWireCall, w http.ResponseWriter, r *http.Request)
	withPersistence *bool
	withSessions    *bool
}

func boolRef(value bool) *bool { return &value }

// storageReply writes the JSON response of the selected protocol.
func storageReply(call storageWireCall, w http.ResponseWriter, text string) {
	var payload any
	if call.provider == "bing" {
		payload = []any{map[string]any{"translations": []any{map[string]any{"text": text, "to": call.target}}}}
	} else {
		payload = []any{[]any{[]any{text, call.text, nil, nil}}, nil, "en"}
	}
	encoded, _ := json.Marshal(payload)
	writeJSON(w, string(encoded))
}

type storageBed struct {
	t        *testing.T
	root     string
	stored   string
	path     string
	config   map[string]any
	modules  map[string]registry.Factory
	mu       sync.Mutex
	calls    []storageWireCall
	ctx      cordis.Context
	loader   *loader.Loader
	disposed bool
}

func (b *storageBed) requests() []storageWireCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]storageWireCall{}, b.calls...)
}

func (b *storageBed) translator() *Translator {
	b.t.Helper()
	translator, ok := cordis.Get(b.ctx, Key)
	if !ok {
		b.t.Fatal("translator is not provided")
	}
	return translator
}

func (b *storageBed) sessions() *session.SessionStore {
	store, _ := cordis.Get(b.ctx, session.Key)
	return store
}

func (b *storageBed) persistence() sessionpersistence.SessionPersistence {
	persistence, _ := cordis.Get(b.ctx, sessionpersistence.Key)
	return persistence
}

// entry finds a loader row by its local id.
func (b *storageBed) entry(id string) *loader.Entry {
	b.t.Helper()
	for _, entry := range b.loader.Entries() {
		if entry.LocalID() == id {
			return entry
		}
	}
	b.t.Fatalf("missing loader row %s", id)
	return nil
}

func (b *storageBed) start() {
	b.t.Helper()
	root := cordis.Root()
	modules := b.modules
	l, _, err := loader.Start(root, loader.Options{BaseDir: b.root, Lookup: func(name string) (registry.Factory, bool) {
		factory, ok := modules[name]
		return factory, ok
	}})
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := appboot.MountRootInclude(l, b.path, nil); err != nil {
		b.t.Fatal(err)
	}
	root.WhenIdle()
	b.ctx, b.loader = root, l
}

func (b *storageBed) restart() {
	b.t.Helper()
	if err := b.ctx.DisposeAll(); err != nil {
		b.t.Fatal(err)
	}
	b.start()
}

func (b *storageBed) readEvents(id session.SessionID) []session.SessionEvent {
	b.t.Helper()
	handle, err := b.persistence().Open(context.Background(), id, sessionpersistence.AccessRead)
	if err != nil {
		b.t.Fatal(err)
	}
	defer handle.Close()
	read, err := handle.Read(context.Background(), 0, sessionpersistence.ReadAll)
	if err != nil {
		b.t.Fatal(err)
	}
	return read.Events
}

// applyPlugin is an inline plugin (DSH `ctx.plugin({ apply })`).
type applyPlugin struct {
	apply func(ctx cordis.Context) error
}

func (applyPlugin) Name() string                                        { return "fixture" }
func (p applyPlugin) Activate(ctx cordis.Context, _ cordis.Value) error { return p.apply(ctx) }

type storedSession struct {
	id      session.SessionID
	session *session.Session
	scope   *cordis.Fiber
	writer  sessionpersistence.SessionHandle
	events  []session.SessionEvent
	file    string
	bytes   []byte
}

var appendIntent = &session.SurfaceIntent{SurfaceOp: session.AppendOp}

// appendMain appends DSH `mainEvents()` to s.
func appendMain(t *testing.T, s *session.Session) {
	t.Helper()
	steps := []struct {
		kind   string
		data   any
		intent *session.SurfaceIntent
	}{
		{session.EventTurnStart, session.TurnStartData{Turn: 1}, nil},
		{session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Main conversation")}, llm.MessageSource{Kind: llm.SourceUser}), appendIntent},
		{session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil},
		{session.EventAssistantMessage, session.AssistantMessageData{Turn: 1, Step: 1, Stream: []llm.AssistantStreamRecord{},
			Message: llm.CreateAssistantMessage([]llm.ContentBlock{llm.ReasoningBlock("Original paragraph")}, llm.AssistantProviderMetadata{Provider: "main-provider", Model: "main-model"})}, appendIntent},
		{session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil},
		{session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: session.TurnEndCompleted}}, nil},
	}
	for _, step := range steps {
		if _, err := s.Append(step.kind, step.data, step.intent); err != nil {
			t.Fatal(err)
		}
	}
}

// createSession creates a stored Session; live keeps it in the store with an
// open writer, otherwise it is only historical storage.
func (b *storageBed) createSession(id session.SessionID, live bool) storedSession {
	b.t.Helper()
	if id == "" {
		id = "stored-translation"
	}
	createdAt, depth := int64(1), 0
	meta := &session.SessionHeaderMeta{CreatedAt: &createdAt, Cwd: b.root, DelegationDepth: &depth}
	out := storedSession{id: id}
	if live {
		var created *session.Session
		scope, err := b.ctx.Plugin(applyPlugin{apply: func(owner cordis.Context) error {
			store, _ := cordis.Get(owner, session.Key)
			s, err := store.Create(owner, id, &session.CreateSessionOptions{Meta: meta})
			created = s
			return err
		}}, nil)
		if err != nil {
			b.t.Fatal(err)
		}
		b.ctx.WhenIdle()
		if created == nil {
			b.t.Fatal("live Session was not published")
		}
		writer, err := b.persistence().Create(context.Background(), created.Header(), nil)
		if err != nil {
			b.t.Fatal(err)
		}
		appendMain(b.t, created)
		if _, err := b.sessions().Flush(context.Background(), created); err != nil {
			b.t.Fatal(err)
		}
		out.session, out.scope, out.writer = created, scope, writer
	} else {
		// Historical events are produced by a detached Session, then written
		// through a fresh handle (DSH `handle.append(events)`).
		header := session.BuildSessionHeader(id, meta)
		detached, err := session.NewSession(id, nil, &header, nil, nil)
		if err != nil {
			b.t.Fatal(err)
		}
		appendMain(b.t, detached)
		events := detached.SnapshotEvents(0, -1)
		handle, err := b.persistence().Create(context.Background(), header, nil)
		if err != nil {
			b.t.Fatal(err)
		}
		if err := handle.Append(context.Background(), events); err != nil {
			b.t.Fatal(err)
		}
		if err := handle.Flush(context.Background()); err != nil {
			b.t.Fatal(err)
		}
		_ = handle.Close()
	}
	var artifacts []string
	suffix := filepath.Join(string(id), "session.v"+itoa(session.SessionFormatVersion)+".jsonl")
	_ = filepath.WalkDir(b.stored, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && strings.HasSuffix(path, suffix) {
			artifacts = append(artifacts, path)
		}
		return nil
	})
	if len(artifacts) != 1 {
		b.t.Fatalf("expected one current Session artifact, got %v", artifacts)
	}
	out.file = artifacts[0]
	out.events = b.readEvents(id)
	data, err := os.ReadFile(out.file)
	if err != nil {
		b.t.Fatal(err)
	}
	out.bytes = data
	return out
}

func itoa(value int) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

// storageFixture boots session + JSONL persistence + translator through the
// real Loader against a loopback anonymous provider.
func storageFixture(t *testing.T, options storageOptions) *storageBed {
	t.Helper()
	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	b := &storageBed{t: t, root: root, stored: filepath.Join(root, "sessions"), path: filepath.Join(root, "cordis.yml")}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		provider := "bing"
		if strings.HasPrefix(r.URL.Path, "/google") {
			provider = "google"
		}
		call := storageWireCall{provider: provider, path: r.URL.Path}
		if provider == "google" {
			form, _ := url.ParseQuery(string(body))
			call.text, call.source, call.target = form.Get("q"), form.Get("sl"), form.Get("tl")
		} else {
			var texts []string
			if err := json.Unmarshal(body, &texts); err != nil || len(texts) == 0 {
				t.Errorf("expected Bing text array: %s", body)
				return
			}
			call.text, call.target = texts[0], r.URL.Query().Get("to")
			call.source = "auto"
			if r.URL.Query().Has("from") {
				call.source = r.URL.Query().Get("from")
			}
		}
		b.mu.Lock()
		b.calls = append(b.calls, call)
		b.mu.Unlock()
		if options.reply == nil {
			storageReply(call, w, "Stored translation")
		} else {
			options.reply(call, w, r)
		}
	}))
	b.config = map[string]any{"bingEndpoint": server.URL + "/bing", "googleEndpoint": server.URL + "/google", "timeoutMs": 60000.0}
	var rows []any
	if options.withSessions == nil || *options.withSessions {
		rows = append(rows, map[string]any{"id": "sessions", "name": session.PackageName})
	}
	if options.withPersistence == nil || *options.withPersistence {
		rows = append(rows, map[string]any{"id": "storage", "name": sessionpersistencejsonl.PackageName,
			"config": map[string]any{"root": b.stored, "compression": "none"}})
	}
	rows = append(rows, map[string]any{"id": "translator", "name": PackageName, "config": b.config})
	encoded, _ := json.Marshal(rows)
	if err := os.WriteFile(b.path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	b.modules = map[string]registry.Factory{
		session.PackageName:                 func() cordis.Plugin { return session.Plugin{} },
		sessionpersistencejsonl.PackageName: func() cordis.Plugin { return sessionpersistencejsonl.Plugin{} },
		PackageName:                         func() cordis.Plugin { return &Plugin{} },
	}
	b.start()
	t.Cleanup(func() {
		_ = b.ctx.DisposeAll()
		server.CloseClientConnections()
		server.Close()
	})
	return b
}

// recordsOf filters plugin records by type.
func recordsOf(events []session.SessionEvent, kind session.PluginRecordType) []session.SessionEvent {
	var out []session.SessionEvent
	for _, event := range events {
		if record, ok := session.PluginRecordOf(event); ok && record.Type == kind {
			out = append(out, event)
		}
	}
	return out
}

func requestRecords(events []session.SessionEvent) []session.SessionEvent {
	return recordsOf(events, RecordRequest)
}

func resultRecords(events []session.SessionEvent) []session.SessionEvent {
	return recordsOf(events, RecordResult)
}

// persistenceSpy is the Go form of `vi.spyOn(ctx.sessionPersistence, ...)`:
// installed through the wrapPersistence seam, one stable wrapper per backend.
type persistenceSpy struct {
	mu       sync.Mutex
	wrappers map[sessionpersistence.SessionPersistence]*spiedPersistence
	open     func(base sessionpersistence.SessionPersistence, ctx context.Context, id session.SessionID, access sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error)
	stat     func(base sessionpersistence.SessionPersistence, ctx context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error)
	accesses []sessionpersistence.SessionAccess
	stats    int
}

type spiedPersistence struct {
	sessionpersistence.SessionPersistence
	spy *persistenceSpy
}

func (p *spiedPersistence) Open(ctx context.Context, id session.SessionID, access sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
	p.spy.mu.Lock()
	p.spy.accesses = append(p.spy.accesses, access)
	open := p.spy.open
	p.spy.mu.Unlock()
	if open != nil {
		return open(p.SessionPersistence, ctx, id, access)
	}
	return p.SessionPersistence.Open(ctx, id, access)
}

func (p *spiedPersistence) Stat(ctx context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	p.spy.mu.Lock()
	p.spy.stats++
	stat := p.spy.stat
	p.spy.mu.Unlock()
	if stat != nil {
		return stat(p.SessionPersistence, ctx, id)
	}
	return p.SessionPersistence.Stat(ctx, id)
}

func spyPersistence(t *testing.T) *persistenceSpy {
	spy := &persistenceSpy{wrappers: map[sessionpersistence.SessionPersistence]*spiedPersistence{}}
	wrapPersistence = func(base sessionpersistence.SessionPersistence) sessionpersistence.SessionPersistence {
		spy.mu.Lock()
		defer spy.mu.Unlock()
		wrapper, ok := spy.wrappers[base]
		if !ok {
			wrapper = &spiedPersistence{SessionPersistence: base, spy: spy}
			spy.wrappers[base] = wrapper
		}
		return wrapper
	}
	t.Cleanup(func() { wrapPersistence = nil })
	return spy
}

func (s *persistenceSpy) statCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// spyFlush is the Go form of `vi.spyOn(ctx.sessions, 'flush')`.
func spyFlush(t *testing.T, hook func(store *session.SessionStore, live *session.Session) (bool, error)) {
	flushHook = hook
	t.Cleanup(func() { flushHook = nil })
}

// gate is a Promise.withResolvers stand-in.
type gate struct {
	once sync.Once
	ch   chan struct{}
}

func newGate() *gate  { return &gate{ch: make(chan struct{})} }
func (g *gate) open() { g.once.Do(func() { close(g.ch) }) }
func (g *gate) wait() { <-g.ch }
func (g *gate) done() bool {
	select {
	case <-g.ch:
		return true
	default:
		return false
	}
}

func sameBytes(left, right []byte) bool { return bytes.Equal(left, right) }
