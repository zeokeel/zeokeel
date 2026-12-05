// Port of DSH packages/experimental/translator/tests/paid-fixture.ts: real
// Loader rows for the native DeepSeek owners (customized settings ids) with
// fixture-owned credentials and a bounded loopback Messages wire.

package translator

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	llmdeepseekaccount "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek-account"
	llmdeepseekapikey "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek-api-key"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// nativeRequest is one provider-visible request, without credential values.
type nativeRequest struct {
	path          string
	body          map[string]any
	accountAuth   bool
	officialAuth  bool
	sessionHeader bool
	audit         []session.SessionEvent
}

// replyEvents is a native SSE text reply; alternate stop reasons exercise
// incomplete output.
func replyEvents(text, stop string) []map[string]any {
	return []map[string]any{
		{"type": "message_start", "message": map[string]any{"id": "translation-response", "model": "deepseek-flash", "usage": map[string]any{"input_tokens": 3, "output_tokens": 0}}},
		{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}},
		{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": text}},
		{"type": "content_block_stop", "index": 0},
		{"type": "message_delta", "delta": map[string]any{"stop_reason": stop}, "usage": map[string]any{"output_tokens": 3}},
		{"type": "message_stop"},
	}
}

func sse(events []map[string]any) string {
	var out strings.Builder
	for _, event := range events {
		encoded, _ := json.Marshal(event)
		fmt.Fprintf(&out, "event: %v\ndata: %s\n\n", event["type"], encoded)
	}
	return out.String()
}

type paidOptions struct {
	translator         map[string]any
	officialModels     []any
	accountModels      []any
	officialName       string
	withoutCredentials bool
	withoutSession     bool
	credentialMissing  bool
	ambientMissing     bool
	signedOut          bool
	responseStatus     int
	reply              func(w http.ResponseWriter, r *http.Request, request nativeRequest)
}

// fixtureCredentials is the fixture `credentials` service (describe/resolve only).
type fixtureCredentials struct {
	credentials.CredentialProvider
	configured *atomic.Bool
	describe   func(ref credentials.CredentialRef) (credentials.CredentialInfo, error)
}

func (c *fixtureCredentials) Describe(ref credentials.CredentialRef) (credentials.CredentialInfo, error) {
	if c.describe != nil {
		return c.describe(ref)
	}
	return credentials.CredentialInfo{Configured: c.configured.Load(), Writable: true}, nil
}

func (c *fixtureCredentials) Resolve(credentials.CredentialRef) (*credentials.ResolvedCredential, error) {
	if !c.configured.Load() {
		return nil, nil
	}
	return &credentials.ResolvedCredential{Value: "fixture-native-key", Source: "fixture"}, nil
}

// fixtureAccount is account/deepseek-account/tests/account-stub.ts.
type fixtureAccount struct{ signedIn *atomic.Bool }

func (a *fixtureAccount) ResolveRequestCredential(string) (*deepseekaccount.AccountRequestCredential, error) {
	if !a.signedIn.Load() {
		return nil, nil
	}
	return &deepseekaccount.AccountRequestCredential{
		Headers: map[string]string{deepseekaccount.AccountTokenHeader: "fixture-account-token"},
		Revoked: context.Background(), Reject: func() {},
	}, nil
}

func (a *fixtureAccount) RegisterRunningTaskReport(func() bool) func() { return func() {} }

var accountServiceKey = cordis.NewServiceKey[deepseekauth.AccountCredentials](deepseekaccount.ServiceName)

type paidBed struct {
	t           *testing.T
	options     paidOptions
	root        string
	stored      string
	path        string
	baseURL     string
	configured  atomic.Bool
	signedIn    atomic.Bool
	credentials *fixtureCredentials
	translator  map[string]any
	nativeRows  bool

	mu       sync.Mutex
	calls    []nativeRequest
	auditID  session.SessionID
	ctx      cordis.Context
	loader   *loader.Loader
	session  *session.Session
	sessions *session.SessionStore
}

func (b *paidBed) requests() []nativeRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]nativeRequest{}, b.calls...)
}

func (b *paidBed) service() *Translator {
	b.t.Helper()
	translator, ok := cordis.Get(b.ctx, Key)
	if !ok {
		b.t.Fatal("translator is not provided")
	}
	return translator
}

func (b *paidBed) persistence() sessionpersistence.SessionPersistence {
	persistence, _ := cordis.Get(b.ctx, sessionpersistence.Key)
	return persistence
}

func (b *paidBed) llm() *llm.LlmRuntime {
	runtime, _ := cordis.Get(b.ctx, llm.Key)
	return runtime
}

func (b *paidBed) entry(id string) *loader.Entry {
	b.t.Helper()
	for _, entry := range b.loader.Entries() {
		if entry.LocalID() == id {
			return entry
		}
	}
	b.t.Fatalf("missing loader row %s", id)
	return nil
}

func (b *paidBed) readEvents(id session.SessionID) []session.SessionEvent {
	persistence := b.persistence()
	if persistence == nil {
		return nil
	}
	if snapshot, err := persistence.Stat(context.Background(), id); err != nil || snapshot == nil {
		return nil
	}
	handle, err := persistence.Open(context.Background(), id, sessionpersistence.AccessRead)
	if err != nil {
		return nil
	}
	defer handle.Close()
	read, err := handle.Read(context.Background(), 0, sessionpersistence.ReadAll)
	if err != nil {
		return nil
	}
	return read.Events
}

func (b *paidBed) rows() []any {
	officialName := b.options.officialName
	if officialName == "" {
		officialName = llmdeepseekapikey.PackageName
	}
	officialModels := b.options.officialModels
	if officialModels == nil {
		officialModels = []any{map[string]any{"id": "deepseek-flash", "name": "Flash version-independent name"}}
	}
	return []any{
		map[string]any{"id": "llm", "name": llm.PackageName},
		map[string]any{"id": "session", "name": session.PackageName},
		map[string]any{"id": "storage", "name": sessionpersistencejsonl.PackageName, "config": map[string]any{"root": b.stored, "compression": "none"}},
		map[string]any{"id": "deepseek-auth", "name": deepseekauth.PackageName},
		map[string]any{"id": "official-custom-id", "name": officialName, "disabled": !b.nativeRows, "config": map[string]any{
			"baseURL": b.baseURL, "apiKeyEnv": "PAID_TRANSLATION_FIXTURE_KEY", "models": officialModels}},
		map[string]any{"id": "account-custom-id", "name": llmdeepseekaccount.PackageName, "disabled": !b.nativeRows, "config": map[string]any{"baseURL": b.baseURL}},
		map[string]any{"id": "translator", "name": PackageName, "config": b.translator},
	}
}

func (b *paidBed) start() {
	b.t.Helper()
	encoded, _ := json.Marshal(b.rows())
	if err := os.WriteFile(b.path, encoded, 0o600); err != nil {
		b.t.Fatal(err)
	}
	modules := map[string]registry.Factory{
		llm.PackageName:                     func() cordis.Plugin { return llm.Plugin{} },
		session.PackageName:                 func() cordis.Plugin { return session.Plugin{} },
		sessionpersistencejsonl.PackageName: func() cordis.Plugin { return sessionpersistencejsonl.Plugin{} },
		deepseekauth.PackageName:            func() cordis.Plugin { return deepseekauth.Plugin{} },
		llmdeepseekapikey.PackageName:       func() cordis.Plugin { return llmdeepseekapikey.Plugin{} },
		llmdeepseekaccount.PackageName:      func() cordis.Plugin { return llmdeepseekaccount.Plugin{} },
		PackageName:                         func() cordis.Plugin { return &Plugin{} },
	}
	if b.options.officialName != "" {
		// A non-native package name owning the same route (DSH registers the
		// api-key module under the pi-ai name).
		modules[b.options.officialName] = modules[llmdeepseekapikey.PackageName]
	}
	root := cordis.Root()
	values := map[string]string{"PAID_TRANSLATION_FIXTURE_KEY": "fixture-native-key"}
	if b.options.ambientMissing {
		values = map[string]string{}
	}
	snapshot := launchenvironment.CreateLaunchEnvironmentSnapshot([]launchenvironment.LaunchEnvironmentLayerInput{{Source: launchenvironment.SourceProcess, Values: values}})
	if _, err := root.Provide(launchenvironment.LaunchEnvironmentKey, snapshot); err != nil {
		b.t.Fatal(err)
	}
	if !b.options.withoutCredentials {
		if _, err := root.Provide(credentials.Key, credentials.CredentialProvider(b.credentials)); err != nil {
			b.t.Fatal(err)
		}
	}
	if _, err := root.Provide(accountServiceKey, deepseekauth.AccountCredentials(&fixtureAccount{signedIn: &b.signedIn})); err != nil {
		b.t.Fatal(err)
	}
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
	b.sessions, _ = cordis.Get(root, session.Key)
}

// restart closes the whole Host and boots it again from the written rows.
func (b *paidBed) restart(withNativeOwners *bool, translator map[string]any) {
	b.t.Helper()
	if err := b.ctx.DisposeAll(); err != nil {
		b.t.Fatal(err)
	}
	b.session = nil
	if withNativeOwners != nil {
		b.nativeRows = *withNativeOwners
	}
	if translator != nil {
		b.translator = translator
	}
	b.start()
}

// activate resumes a stored Session as live with a write handle (DSH `activate`).
func (b *paidBed) activate(id session.SessionID) *session.Session {
	b.t.Helper()
	writer, err := b.persistence().Open(context.Background(), id, sessionpersistence.AccessWrite)
	if err != nil {
		b.t.Fatal(err)
	}
	stored, err := writer.Read(context.Background(), 0, sessionpersistence.ReadAll)
	if err != nil {
		b.t.Fatal(err)
	}
	resumed := session.SessionEvent{Type: session.EventEndSeed, Seq: session.SessionSeq(len(stored.Events)), Time: 1, Data: sf.NewObject()}
	if err := writer.Append(context.Background(), []session.SessionEvent{resumed}); err != nil {
		b.t.Fatal(err)
	}
	header := writer.Header()
	inherited := writer.InheritedEventCount()
	meta := &session.SessionHeaderMeta{Cwd: header.Cwd, ParentSession: header.ParentSession, CreatedAt: &header.CreatedAt,
		IsSeeded: header.IsSeeded, Origin: header.Origin, DelegationDepth: header.DelegationDepth, AgentPreset: header.AgentPreset}
	created, err := b.sessions.Create(b.ctx, id, &session.CreateSessionOptions{
		Seed: append(append([]session.SessionEvent{}, stored.Events...), resumed), Meta: meta, InheritedEventCount: &inherited})
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := b.sessions.Flush(context.Background(), created); err != nil {
		b.t.Fatal(err)
	}
	b.session = created
	return created
}

func (b *paidBed) setConfigured(value bool) { b.configured.Store(value) }
func (b *paidBed) setSignedIn(value bool)   { b.signedIn.Store(value) }

// translate resolves and translates one fragment in the audit Session.
func (b *paidBed) translate(provider, text string, signal context.Context) (string, error) {
	b.t.Helper()
	if text == "" {
		text = "Original paragraph"
	}
	request := TranslationRequest{Text: text, TargetLanguage: "zh", Provider: provider}
	if b.session != nil {
		request.SessionID = b.session.ID()
	}
	spec, err := b.service().Resolve(request)
	if err != nil {
		return "", err
	}
	return b.service().Translate(spec, signal)
}

func paidFixture(t *testing.T, options paidOptions) *paidBed {
	t.Helper()
	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	t.Setenv(homepaths.DshHomeEnv, root)
	t.Setenv("DEEPSEEK_API_KEY", "")
	// The credential fallback's ambient layer is the process environment.
	if options.ambientMissing {
		t.Setenv("PAID_TRANSLATION_FIXTURE_KEY", "")
	} else {
		t.Setenv("PAID_TRANSLATION_FIXTURE_KEY", "fixture-native-key")
	}
	b := &paidBed{t: t, options: options, root: root, stored: filepath.Join(root, "sessions"), path: filepath.Join(root, "cordis.yml"),
		translator: options.translator, nativeRows: true, auditID: "paid-translation"}
	if b.translator == nil {
		b.translator = map[string]any{}
	}
	b.configured.Store(!options.credentialMissing)
	b.signedIn.Store(!options.signedOut)
	b.credentials = &fixtureCredentials{configured: &b.configured}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/models" {
			listed := options.accountModels
			if listed == nil {
				listed = []any{map[string]any{"id": "deepseek-flash", "name": "Another arbitrary Flash version"}}
			}
			data := []any{}
			for _, model := range listed {
				row := map[string]any{"api_capabilities": map[string]any{"anthropic_messages": map[string]any{}}}
				for key, value := range model.(map[string]any) {
					row[key] = value
				}
				data = append(data, row)
			}
			encoded, _ := json.Marshal(map[string]any{"object": "list", "data": data})
			writeJSON(w, string(encoded))
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("expected native Messages request object: %s", raw)
			return
		}
		b.mu.Lock()
		audit := b.auditID
		b.mu.Unlock()
		request := nativeRequest{path: r.URL.Path, body: body,
			accountAuth:   r.Header.Get(deepseekaccount.AccountTokenHeader) != "",
			officialAuth:  r.Header.Get("x-api-key") != "",
			sessionHeader: r.Header.Get("x-deepseek-harness-session-id") != "",
			audit:         b.readEvents(audit)}
		b.mu.Lock()
		b.calls = append(b.calls, request)
		b.mu.Unlock()
		w.Header().Set("content-type", "text/event-stream")
		status := options.responseStatus
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		if options.reply == nil {
			_, _ = io.WriteString(w, sse(replyEvents("翻译结果", "end_turn")))
			return
		}
		options.reply(w, r, request)
	}))
	b.baseURL = server.URL + "/anthropic"
	b.start()
	t.Cleanup(func() {
		_ = b.ctx.DisposeAll()
		server.CloseClientConnections()
		server.Close()
	})
	if !options.withoutSession {
		created, err := b.sessions.Create(b.ctx, b.auditID, &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: root}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.persistence().Create(context.Background(), created.Header(), nil); err != nil {
			t.Fatal(err)
		}
		if _, err := b.sessions.Flush(context.Background(), created); err != nil {
			t.Fatal(err)
		}
		b.session = created
	}
	return b
}

// createHistorical stores a Session that is not live (DSH `createHistorical`).
func (b *paidBed) createHistorical(id session.SessionID, events func(*session.Session)) storedSession {
	b.t.Helper()
	b.mu.Lock()
	b.auditID = id
	b.mu.Unlock()
	createdAt, depth := int64(1), 0
	header := session.BuildSessionHeader(id, &session.SessionHeaderMeta{CreatedAt: &createdAt, Cwd: b.root, DelegationDepth: &depth})
	detached, err := session.NewSession(id, nil, &header, nil, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	events(detached)
	snapshot := detached.SnapshotEvents(0, -1)
	handle, err := b.persistence().Create(context.Background(), header, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	if err := handle.Append(context.Background(), snapshot); err != nil {
		b.t.Fatal(err)
	}
	if err := handle.Flush(context.Background()); err != nil {
		b.t.Fatal(err)
	}
	_ = handle.Close()
	file := filepath.Join(b.stored, string(id), "session.v"+itoa(session.SessionFormatVersion)+".jsonl")
	var found []string
	_ = filepath.Walk(b.stored, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(path, filepath.Join(string(id), "session.v"+itoa(session.SessionFormatVersion)+".jsonl")) {
			found = append(found, path)
		}
		return nil
	})
	if len(found) != 1 {
		b.t.Fatalf("expected one current Session artifact under %s, got %v", file, found)
	}
	data, err := os.ReadFile(found[0])
	if err != nil {
		b.t.Fatal(err)
	}
	return storedSession{id: id, events: snapshot, file: found[0], bytes: data}
}

// llmSpy is the Go form of `vi.spyOn(ctx.llm, ...)` through the wrapLlm seam.
type llmSpy struct {
	mu                sync.Mutex
	listConfigurable  func(base llmView) []llm.LlmConfigurableProvider
	listModels        func(base llmView, provider string) ([]llm.LlmModelInfo, error)
	prepareCall       func(base llmView, signal context.Context, config llm.LlmCallConfig) (preparedCall, error)
	prepareCalls      int
	listModelsCalls   int
	configurableCalls int
}

type spiedLlm struct {
	llmView
	spy *llmSpy
}

func (s spiedLlm) ListConfigurableProviders() []llm.LlmConfigurableProvider {
	s.spy.mu.Lock()
	s.spy.configurableCalls++
	hook := s.spy.listConfigurable
	s.spy.mu.Unlock()
	if hook != nil {
		return hook(s.llmView)
	}
	return s.llmView.ListConfigurableProviders()
}

func (s spiedLlm) ListModels(provider string) ([]llm.LlmModelInfo, error) {
	s.spy.mu.Lock()
	s.spy.listModelsCalls++
	hook := s.spy.listModels
	s.spy.mu.Unlock()
	if hook != nil {
		return hook(s.llmView, provider)
	}
	return s.llmView.ListModels(provider)
}

func (s spiedLlm) PrepareCall(signal context.Context, config llm.LlmCallConfig) (preparedCall, error) {
	s.spy.mu.Lock()
	s.spy.prepareCalls++
	hook := s.spy.prepareCall
	s.spy.mu.Unlock()
	if hook != nil {
		return hook(s.llmView, signal, config)
	}
	return s.llmView.PrepareCall(signal, config)
}

func spyLlm(t *testing.T) *llmSpy {
	spy := &llmSpy{}
	wrapLlm = func(base llmView) llmView { return spiedLlm{llmView: base, spy: spy} }
	t.Cleanup(func() { wrapLlm = nil })
	return spy
}

// once wraps a hook so it applies to the first call only (mockImplementationOnce).
func (s *llmSpy) counts() (prepare, models, configurable int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prepareCalls, s.listModelsCalls, s.configurableCalls
}
