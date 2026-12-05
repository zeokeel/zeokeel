// The archive fixture of DSH packages/experimental/worktree/tests/archive.spec.ts:
// a composition with the Session store, persistence, the Session query engine,
// the Workspace registry and, optionally, the projection cache, plus seams
// standing in for the spec's spies.

package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessionprojectioncache "github.com/zeokeel/zeokeel/packages/session/session-projection-cache"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

type dshfsFileSystem = dshfs.FileSystem

// archiveQueries is DSH `ArchiveQueries`: archive tests only use the query
// service's listing and observation APIs.
type archiveQueries struct{}

func (archiveQueries) Name() string { return "ArchiveQueries" }

func (archiveQueries) Activate(ctx cordis.Context, _ cordis.Value) error {
	engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, unusedSearch{})
	if err != nil {
		return err
	}
	return engine.Provide()
}

type unusedSearch struct{}

func (unusedSearch) SearchSessions(context.Context, sessionquery.SessionSearchRequest) (sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
	return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, errors.New("search is not used")
}

func (unusedSearch) SearchEvents(context.Context, sessionquery.SessionEventSearchRequest) (sessionquery.SessionEventSearchPage, error) {
	return sessionquery.SessionEventSearchPage{}, errors.New("search is not used")
}

// recordingSandbox is the fixture's sandbox: unused by default; under a
// confined default it records each policy and runs the command unconfined.
type recordingSandbox struct {
	passthrough bool
	mu          sync.Mutex
	calls       int
}

func (s *recordingSandbox) Confine(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	if !s.passthrough {
		return sandbox.ConfinedArgv{}, errors.New("unexpected confinement in a danger-full-access fixture")
	}
	return sandbox.ConfinedArgv{Argv: append([]string{}, argv...)}, nil
}

func (s *recordingSandbox) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func (s *recordingSandbox) clear() {
	s.mu.Lock()
	s.calls = 0
	s.mu.Unlock()
}

// warnSink counts warnings (DSH `vi.spyOn(ctx.logger, 'warn')`).
type warnSink struct {
	mu       sync.Mutex
	messages []string
}

func (s *warnSink) Export(record cordis.LogRecord) {
	if record.Level != cordis.LogWarn {
		return
	}
	s.mu.Lock()
	s.messages = append(s.messages, record.Message)
	s.mu.Unlock()
}

func (s *warnSink) warnings() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.messages...)
}

type archiveOptions struct {
	cache           bool
	retainOnArchive bool
	maxOutputBytes  float64
	mode            string
	// defaultInWorktree points the deployment's default directory inside the
	// checkout the fixture creates.
	defaultInWorktree bool
}

type archiveFixture struct {
	t           *testing.T
	ctx         cordis.Context
	root        string
	temporary   string
	sessions    *session.SessionStore
	agents      *coreagent.AgentRegistry
	directories *workingdirectory.WorkingDirectoryService
	projections *sessionprojection.SessionProjectionRegistry
	persistence sessionpersistence.SessionPersistence
	cache       *sessionprojectioncache.SessionProjectionCache
	registry    *workspace.WorkspaceRegistry
	worktrees   *WorktreeService
	fiber       *cordis.Fiber
	confine     *recordingSandbox
	logs        *warnSink
	session     *session.Session
	agent       *agentStub
	worktree    CreatedWorktree
}

// resetSeams restores the seams the archive cases replace.
func resetSeams(t *testing.T) {
	t.Cleanup(func() {
		listSessions = (*sessionquery.SessionQueryEngine).ListSessions
		observeSession = (*sessionquery.SessionQueryEngine).ObserveSession
		removeCheckoutStep = RemoveCheckout
	})
}

func archiveFixtureOf(t *testing.T, options archiveOptions) *archiveFixture {
	t.Helper()
	requireTools(t)
	resetSeams(t)
	dir, err := os.MkdirTemp("", "dsh-worktree-archive-")
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	temporary, err := filepath.EvalSymlinks(dir)
	must(t, err)
	root := repository(t, temporary)
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	f := &archiveFixture{t: t, ctx: ctx, root: root, temporary: temporary, logs: &warnSink{}}
	_, err = ctx.LogExporter(f.logs)
	must(t, err)
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sessionprojection.Plugin{}, nil)
	f.agents, err = agenttest.Mount(ctx)
	must(t, err)
	mount(t, ctx, &systemprompt.Plugin{}, nil)
	var fs *hookedFS
	mount(t, ctx, fsPlugin{cwd: root, fs: &fs}, nil)
	var runtime *hookedRuntime
	mount(t, ctx, runtimePlugin{runtime: &runtime}, nil)
	f.confine = &recordingSandbox{passthrough: options.mode != ""}
	mount(t, ctx, providerPlugin{name: "UnusedSandbox", provider: f.confine}, nil)
	mode := options.mode
	if mode == "" {
		mode = "danger-full-access"
	}
	mount(t, ctx, &sandboxpolicy.Plugin{}, map[string]any{"mode": mode, "workspaceRoot": root})
	if options.defaultInWorktree {
		mount(t, ctx, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": filepath.Join(root, ".agents", "worktrees", "archive-me")})
	} else {
		mount(t, ctx, &workingdirectory.Plugin{}, nil)
	}
	mount(t, ctx, storage.Plugin{}, nil)
	hub, _ := cordis.Get(ctx, storage.Key)
	_, err = hub.Backend.Register("memory", storagejson.NewJSONStorageBackend(filepath.Join(temporary, "storage")))
	must(t, err)
	facility := storagedomain.NewDomainFacility(ctx, storagedomain.Config{Backend: "memory"})
	_, err = hub.Mount(storagedomain.FormName, facility)
	must(t, err)
	_, err = ctx.Provide(storagedomain.Key, facility)
	must(t, err)
	mount(t, ctx, sessionpersistencejsonl.Plugin{}, map[string]any{"root": filepath.Join(temporary, "sessions"), "compression": "none"})
	mount(t, ctx, archiveQueries{}, nil)
	if options.cache {
		mount(t, ctx, &sessionprojectioncache.Plugin{}, map[string]any{"writeEveryEvents": 1_000, "writeIntervalMs": 60_000})
		f.cache, _ = cordis.Get(ctx, sessionprojectioncache.Key)
	}
	mount(t, ctx, workspace.Plugin{}, nil)
	config := map[string]any{"retainOnArchive": options.retainOnArchive}
	if options.maxOutputBytes != 0 {
		config["maxOutputBytes"] = options.maxOutputBytes
	}
	f.fiber = mount(t, ctx, &Plugin{}, config)
	f.sessions, _ = cordis.Get(ctx, session.Key)
	f.directories, _ = cordis.Get(ctx, workingdirectory.Key)
	f.projections, _ = cordis.Get(ctx, sessionprojection.Key)
	f.persistence, _ = cordis.Get(ctx, sessionpersistence.Key)
	f.registry, _ = cordis.Get(ctx, workspace.Key)
	f.worktrees, _ = cordis.Get(ctx, Key)
	if f.registry == nil || f.worktrees == nil || f.persistence == nil {
		t.Fatal("the archive composition is incomplete")
	}
	f.session = f.create("archive-owner", &session.SessionHeaderMeta{Cwd: root})
	f.agent = f.agentFor(f.session)
	_, err = f.agents.Register(ctx, f.agent)
	must(t, err)
	f.worktree, err = f.worktrees.Create(f.agent, named("archive-me"), context.Background(), nil)
	must(t, err)
	return f
}

func (f *archiveFixture) create(id string, meta *session.SessionHeaderMeta) *session.Session {
	f.t.Helper()
	s, err := f.sessions.Create(f.ctx, session.SessionID(id), &session.CreateSessionOptions{Meta: meta})
	must(f.t, err)
	return s
}

// fork creates a live fork of source seeded with its whole log.
func (f *archiveFixture) fork(id string, source *session.Session, meta *session.SessionHeaderMeta) *session.Session {
	f.t.Helper()
	seed := source.Events()
	count := session.SessionLogOffset(len(seed))
	s, err := f.sessions.Create(f.ctx, session.SessionID(id), &session.CreateSessionOptions{Seed: seed, InheritedEventCount: &count, Meta: meta})
	must(f.t, err)
	return s
}

func (f *archiveFixture) agentFor(s *session.Session) *agentStub {
	f.t.Helper()
	scope, _ := mount(f.t, f.ctx, &scopePlugin{}, nil).Context()
	return agenttest.WithSession(scope, s)
}

func (f *archiveFixture) archive(id session.SessionID) {
	f.t.Helper()
	must(f.t, f.registry.ArchiveSession(id, workspace.ArchiveSessionOptions{}))
}

func (f *archiveFixture) unarchive(id session.SessionID) {
	f.t.Helper()
	must(f.t, f.registry.UnarchiveSession(id))
}

// settled is the settled attempt of s, or nil when the service registered none.
func (f *archiveFixture) settled(s *session.Session) *WorktreeCleanup {
	scheduled := f.worktrees.CleanupOf(s.ID(), nil)
	if scheduled == nil {
		return nil
	}
	return f.worktrees.CleanupOf(s.ID(), &scheduled.Revision)
}

func (f *archiveFixture) wantSettled(s *session.Session, status string) {
	f.t.Helper()
	got := f.settled(s)
	if got == nil || got.Status != status {
		f.t.Fatalf("cleanup of %s = %+v, want %s", s.ID(), got, status)
	}
}

// persisted writes the Session's log to the persistence backend.
func (f *archiveFixture) persisted(s *session.Session) {
	f.t.Helper()
	var options *sessionpersistence.SessionPersistenceCreateOptions
	if inherited := s.InheritedEventCount(); inherited != 0 {
		options = &sessionpersistence.SessionPersistenceCreateOptions{InheritedEventCount: &inherited}
	}
	handle, err := f.persistence.Create(context.Background(), s.Header(), options)
	must(f.t, err)
	must(f.t, handle.Append(context.Background(), s.Events()))
	must(f.t, handle.Flush(context.Background()))
	must(f.t, handle.Close())
}

// detachable is a live Session whose store entry the test detaches itself,
// leaving only its persisted log.
func (f *archiveFixture) detachable(id string, meta *session.SessionHeaderMeta, fork *session.Session) (*session.Session, func()) {
	f.t.Helper()
	options := &session.CreateSessionOptions{Meta: meta}
	if fork != nil {
		seed := fork.Events()
		count := session.SessionLogOffset(len(seed))
		options.Seed, options.InheritedEventCount = seed, &count
	}
	s, err := f.sessions.Prepare(session.SessionID(id), options)
	must(f.t, err)
	detach, err := f.sessions.Enter(s)
	must(f.t, err)
	must(f.t, f.sessions.Announce(s))
	return s, detach
}

func (f *archiveFixture) writeCache(s *session.Session) {
	f.t.Helper()
	must(f.t, f.cache.Write(context.Background(), s))
}

// coldCreator is a Session that created a checkout, optionally recorded a
// sandbox mode, and went cold: persisted, its Agent unregistered, and its
// store entry detached.
func (f *archiveFixture) coldCreator(id, mode string, cache bool) (*session.Session, CreatedWorktree) {
	f.t.Helper()
	s, detach := f.detachable(id, &session.SessionHeaderMeta{Cwd: f.root}, nil)
	agent := f.agentFor(s)
	unregister, err := f.agents.Register(f.ctx, agent)
	must(f.t, err)
	worktree, err := f.worktrees.Create(agent, named(id), context.Background(), nil)
	must(f.t, err)
	if mode != "" {
		_, err := s.Append("sandbox/mode", map[string]any{"mode": mode}, nil)
		must(f.t, err)
	}
	if cache {
		f.writeCache(s)
	}
	f.persisted(s)
	unregister()
	detach()
	if _, ok := f.sessions.Get(s.ID()); ok {
		f.t.Fatal("the cold creator is still live")
	}
	return s, worktree
}

func (f *archiveFixture) fs() dshfs.FileSystem {
	fs, _ := cordis.Get(f.ctx, dshfs.Key)
	return fs
}
