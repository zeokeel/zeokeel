// Port of DSH packages/session/working-directory/tests/working-directory.spec.ts
// and tests/stored-changes.spec.ts (see PARITY.md for omitted cases).
//
// The agent-loop testkit is not ported: stub Agents over real Sessions
// record their injected notices.

package workingdirectory

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

type liveAgent struct {
	*agenttest.Stub
	mu        sync.Mutex
	notices   []llm.Message
	injectErr error
}

func (a *liveAgent) Inject(message llm.Message) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.injectErr != nil {
		return a.injectErr
	}
	a.notices = append(a.notices, message)
	return nil
}

// claim drains the queued notices as texts.
func (a *liveAgent) claim() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, message := range a.notices {
		out = append(out, message.Content[0].Text)
	}
	a.notices = nil
	return out
}

type fixture struct {
	t        *testing.T
	root     cordis.Context
	dir      string
	sessions *session.SessionStore
	service  *WorkingDirectoryService
	prompt   *systemprompt.SystemPrompt
	fiber    *cordis.Fiber
	agent    *liveAgent
	n        int
}

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	return fiber, err
}

func newFixture(t *testing.T, config func(root string) map[string]any) (*fixture, error) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{session.Plugin{}, nil},
		{sessionprojection.Plugin{}, nil},
		{&systemprompt.Plugin{}, nil},
		{fslocal.Plugin{}, map[string]any{"cwd": dir}},
	} {
		if _, err := mount(t, root, step.plugin, step.config); err != nil {
			t.Fatal(err)
		}
	}
	var value cordis.Value
	if config != nil {
		value = config(dir)
	}
	fiber, err := mount(t, root, &Plugin{}, value)
	if err != nil {
		return nil, err
	}
	f := &fixture{t: t, root: root, dir: dir, fiber: fiber}
	f.sessions, _ = cordis.Get(root, session.Key)
	f.service, _ = cordis.Get(root, Key)
	f.prompt, _ = cordis.Get(root, systemprompt.Key)
	f.agent = f.create("directory-owner", dir)
	return f, nil
}

func mustFixture(t *testing.T) *fixture {
	f, err := newFixture(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) create(id, cwd string) *liveAgent {
	f.t.Helper()
	s, err := f.sessions.Create(f.root, session.SessionID(id), &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: cwd}})
	if err != nil {
		f.t.Fatal(err)
	}
	return &liveAgent{Stub: agenttest.WithSession(f.root, s)}
}

func (f *fixture) replay(s *session.Session) *session.Session {
	f.t.Helper()
	f.n++
	var meta *session.SessionHeaderMeta
	if cwd := s.Header().Cwd; cwd != "" {
		meta = &session.SessionHeaderMeta{Cwd: cwd}
	}
	replayed, err := f.sessions.Create(f.root, session.SessionID("replayed-"+string(rune('a'+f.n))), &session.CreateSessionOptions{Meta: meta, Seed: s.Events()})
	if err != nil {
		f.t.Fatal(err)
	}
	return replayed
}

func (f *fixture) observed(s *session.Session) any {
	f.t.Helper()
	registry, _ := cordis.Get(f.root, sessionprojection.Key)
	snapshot, err := registry.Snapshot(s, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	encoded, _ := json.Marshal(snapshot.Values)
	var values map[string]any
	_ = json.Unmarshal(encoded, &values)
	return values[ProjectionKey]
}

func roots(s *session.Session) []string {
	var out []string
	for _, event := range s.Events() {
		if event.Type == EventWorkspaceRootChange {
			data, _ := session.DecodeData[WorkspaceRootChangeData](event)
			out = append(out, data.Cwd)
		}
	}
	return out
}

func (f *fixture) set(agent coreagent.Agent, path string) string {
	f.t.Helper()
	directory, err := f.service.Set(nil, agent, path)
	if err != nil {
		f.t.Fatal(err)
	}
	return directory
}

func mkdir(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func (f *fixture) contextSnapshot(agent coreagent.Agent) string {
	f.t.Helper()
	actx := &systemprompt.AssembleContext{}
	if agent != nil {
		actx = coreagent.AssembleContextFor(agent)
		actx.Session = nil
	}
	assembly, err := f.prompt.Assemble(context.Background(), actx)
	if err != nil {
		f.t.Fatal(err)
	}
	text, err := systemprompt.RenderContextSnapshot(assembly)
	if err != nil {
		f.t.Fatal(err)
	}
	prompt, _ := systemprompt.RenderPrompt(assembly)
	if agent != nil && strings.Contains(prompt, f.dir) {
		f.t.Fatalf("system prompt names the directory: %s", prompt)
	}
	return text
}

func q(s string) string { return stringify(s) }

func expectCode(t *testing.T, err error, code, contains string) {
	t.Helper()
	harness, ok := AsWorkingDirectoryError(err)
	if !ok || harness.Code != code || !strings.Contains(harness.Message, contains) {
		t.Fatalf("err = %v, want %s containing %q", err, code, contains)
	}
}

func TestKeepsOriginAndOtherSessionsIndependent(t *testing.T) {
	f := mustFixture(t)
	child := mkdir(t, filepath.Join(f.dir, "child"))
	sibling := f.create("sibling", f.dir)
	if got := f.set(f.agent, "child"); got != child {
		t.Fatal(got)
	}
	if f.service.Get(f.agent.Session()) != child || f.service.Get(sibling.Session()) != f.dir || f.agent.Session().Header().Cwd != f.dir {
		t.Fatal("directories")
	}
	if got := roots(f.agent.Session()); len(got) != 1 || got[0] != child {
		t.Fatal(got)
	}
	notices := f.agent.claim()
	if len(notices) != 1 || notices[0] != "The working directory changed from "+q(f.dir)+" to "+q(child)+"." {
		t.Fatal(notices)
	}
	if source := f.agent.notices; source != nil {
		t.Fatal("not drained")
	}
}

func TestRestoresDirectoryStateFromTheLog(t *testing.T) {
	f := mustFixture(t)
	child := mkdir(t, filepath.Join(f.dir, "child"))
	f.set(f.agent, child)
	if got := f.service.Get(f.replay(f.agent.Session())); got != child {
		t.Fatal(got)
	}
}

func TestExposesDirectoryInWireObservations(t *testing.T) {
	f := mustFixture(t)
	directory := mkdir(t, filepath.Join(f.dir, "moved"))
	without, err := f.sessions.Create(f.root, "wire-without-origin", nil)
	if err != nil {
		t.Fatal(err)
	}
	if f.observed(without) != nil || f.observed(f.agent.Session()) != f.dir {
		t.Fatal("initial observations")
	}
	f.set(f.agent, directory)
	restored := f.replay(f.agent.Session())
	if f.observed(restored) != directory || restored.Header().Cwd != f.dir {
		t.Fatal("restored observation")
	}
}

func TestSerializesConcurrentRelativeChanges(t *testing.T) {
	f := mustFixture(t)
	mkdir(t, filepath.Join(f.dir, "a", "b"))
	// Serialized in call order: the second relative change resolves from
	// the first's committed directory.
	first := make(chan string, 1)
	release := make(chan struct{})
	if _, err := OnAccess(f.root, func(c context.Context, request AccessRequest, next func() (string, error)) (string, error) {
		if request.Path != nil && *request.Path == "a" {
			<-release
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	go func() { first <- f.set(f.agent, "a") }()
	waitPending(t, f)
	second := make(chan string, 1)
	go func() { second <- f.set(f.agent, "b") }()
	close(release)
	if a, b := <-first, <-second; a != filepath.Join(f.dir, "a") || b != filepath.Join(f.dir, "a", "b") {
		t.Fatal(a, b)
	}
	_, err := f.service.Set(nil, f.agent, "missing")
	expectCode(t, err, CodeNotFound, "directory does not exist")
	if got := f.set(f.agent, ".."); got != filepath.Join(f.dir, "a") {
		t.Fatal(got)
	}
}

func waitPending(t *testing.T, f *fixture) {
	t.Helper()
	for i := 0; ; i++ {
		f.service.mu.Lock()
		n := len(f.service.pending)
		f.service.mu.Unlock()
		if n > 0 {
			return
		}
		if i > 5000 {
			t.Fatal("never pending")
		}
		runtime.Gosched()
	}
}

func TestReturnsToOriginalProjectWhenDirectoryDisappears(t *testing.T) {
	f := mustFixture(t)
	child := mkdir(t, filepath.Join(f.dir, "temporary"))
	f.set(f.agent, child)
	f.agent.claim()
	_ = os.RemoveAll(child)
	got, err := f.service.Ensure(nil, f.agent)
	if err != nil || got != f.dir {
		t.Fatal(got, err)
	}
	if notices := f.agent.claim(); len(notices) != 1 || notices[0] != "The working directory "+q(child)+" is unavailable. The working directory is now "+q(f.dir)+"." {
		t.Fatal(notices)
	}
}

func TestReportsMissingOriginalProject(t *testing.T) {
	f := mustFixture(t)
	origin := mkdir(t, filepath.Join(f.dir, "original"))
	agent := f.create("removed-origin", origin)
	_ = os.RemoveAll(origin)
	_, err := f.service.Ensure(nil, agent)
	expectCode(t, err, CodeUnavailable, "is also unavailable")
	if !strings.Contains(err.Error(), "directory does not exist") {
		t.Fatal(err)
	}
	if got := f.set(agent, f.dir); got != f.dir {
		t.Fatal(got)
	}
}

func TestRejectsFilesEmptyPathsAndCancelledChanges(t *testing.T) {
	f := mustFixture(t)
	if err := os.WriteFile(filepath.Join(f.dir, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := f.service.Set(nil, f.agent, "file")
	expectCode(t, err, CodeNotFound, "directory does not exist")
	_, err = f.service.Set(nil, f.agent, "")
	expectCode(t, err, CodeInvalid, "path must not be empty")
	signal, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("cancelled directory change"))
	if _, err := f.service.Set(signal, f.agent, f.dir); err == nil || err.Error() != "cancelled directory change" {
		t.Fatal(err)
	}
	if f.service.Get(f.agent.Session()) != f.dir || len(roots(f.agent.Session())) != 0 {
		t.Fatal("state changed")
	}
}

func TestUnchangedReadsAndChangesQueueNoNotice(t *testing.T) {
	f := mustFixture(t)
	if _, err := f.service.Ensure(nil, f.agent); err != nil {
		t.Fatal(err)
	}
	f.set(f.agent, f.dir)
	if notices := f.agent.claim(); len(notices) != 0 {
		t.Fatal(notices)
	}
}

func TestProvidesRequiredUserContextIncludingRecovery(t *testing.T) {
	f := mustFixture(t)
	child := mkdir(t, filepath.Join(f.dir, "temporary"))
	f.set(f.agent, child)
	_ = os.RemoveAll(child)
	if text := f.contextSnapshot(f.agent); !strings.Contains(text, "Current working directory: "+q(f.dir)+".") {
		t.Fatal(text)
	}
	if text := f.contextSnapshot(nil); text != "" {
		t.Fatal(text)
	}
}

func TestUsesAndRecordsLaunchFallback(t *testing.T) {
	f := mustFixture(t)
	agent := f.create("without-origin", "")
	fallback := f.service.DefaultDirectory
	got, err := f.service.Ensure(nil, agent)
	if err != nil || got != fallback {
		t.Fatal(got, err)
	}
	if r := roots(agent.Session()); len(r) != 1 || r[0] != fallback {
		t.Fatal(r)
	}
}

func TestRejectsRelativeDeploymentDefault(t *testing.T) {
	_, err := newFixture(t, func(string) map[string]any { return map[string]any{"defaultDirectory": "relative/project"} })
	if err == nil || !strings.Contains(err.Error(), "defaultDirectory must be absolute") {
		t.Fatal(err)
	}
}

func TestRecoversSessionWithoutOriginToConfiguredDefault(t *testing.T) {
	f, err := newFixture(t, func(root string) map[string]any { return map[string]any{"defaultDirectory": root} })
	if err != nil {
		t.Fatal(err)
	}
	agent := f.create("fallback-recovery", "")
	temporary := mkdir(t, filepath.Join(f.dir, "temporary"))
	f.set(agent, temporary)
	agent.claim()
	_ = os.RemoveAll(temporary)
	got, err := f.service.Ensure(nil, agent)
	if err != nil || got != f.dir || agent.Session().Header().Cwd != "" {
		t.Fatal(got, err)
	}
	if notices := agent.claim(); len(notices) != 1 || notices[0] != "The working directory "+q(temporary)+" is unavailable. The working directory is now "+q(f.dir)+"." {
		t.Fatal(notices)
	}
}

func TestRetainsRequiredContextAfterTransforms(t *testing.T) {
	for _, change := range []string{"remove", "replace"} {
		t.Run(change, func(t *testing.T) {
			f := mustFixture(t)
			if _, err := systemprompt.OnAssemble(f.root, func(_ context.Context, _ *systemprompt.PromptPresentation, _ *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
				assembled, err := next()
				if err != nil {
					return nil, err
				}
				out := *assembled
				out.Contexts = nil
				if change == "replace" {
					out.Contexts = []systemprompt.AssembledContext{{Name: ContextName, Text: "outdated directory"}}
				}
				return &out, nil
			}); err != nil {
				t.Fatal(err)
			}
			actx := coreagent.AssembleContextFor(f.agent)
			actx.Session = nil
			assembled, err := f.prompt.Assemble(context.Background(), actx)
			if err != nil {
				t.Fatal(err)
			}
			if len(assembled.Contexts) != 1 || assembled.Contexts[0].Name != ContextName ||
				assembled.Contexts[0].Text != "Current working directory: "+q(f.dir)+"." || assembled.Contexts[0].Interpolate == nil || *assembled.Contexts[0].Interpolate {
				t.Fatalf("%+v", assembled.Contexts)
			}
		})
	}
}

func TestRendersVariableLookingDirectoryNamesLiterally(t *testing.T) {
	for _, removeContext := range []bool{false, true} {
		f := mustFixture(t)
		directory := mkdir(t, filepath.Join(f.dir, "{{project}}-{{unknown}}-{{malformed-name}}"))
		if _, err := f.prompt.Variable(f.root, "project", func(*systemprompt.AssembleContext) (string, bool) { return "wrong-directory", true }); err != nil {
			t.Fatal(err)
		}
		if removeContext {
			if _, err := systemprompt.OnAssemble(f.root, func(_ context.Context, _ *systemprompt.PromptPresentation, _ *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
				assembled, err := next()
				if err != nil {
					return nil, err
				}
				out := *assembled
				out.Contexts = nil
				return &out, nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		f.set(f.agent, directory)
		text := f.contextSnapshot(nil)
		actx := coreagent.AssembleContextFor(f.agent)
		actx.Session = nil
		assembly, err := f.prompt.Assemble(context.Background(), actx)
		if err != nil {
			t.Fatal(err)
		}
		text, _ = systemprompt.RenderContextSnapshot(assembly)
		if !strings.Contains(text, "Current working directory: "+q(directory)+".") || strings.Contains(text, "wrong-directory") {
			t.Fatal(text)
		}
	}
}

// blockingFS parks the first Stat until released.
type blockingFS struct {
	dshfs.FileSystem
	entered chan context.Context
	release chan struct{}
	once    sync.Once
}

func (b *blockingFS) Stat(c context.Context, target dshfs.FsTarget) (*dshfs.FsInfo, error) {
	info, err := b.FileSystem.Stat(c, target)
	parked := false
	b.once.Do(func() { parked = true })
	if parked {
		b.entered <- c
		<-b.release
	}
	return info, err
}

func (f *fixture) block() *blockingFS {
	b := &blockingFS{FileSystem: f.service.fs, entered: make(chan context.Context, 1), release: make(chan struct{})}
	f.service.fs = b
	return b
}

func TestCancelledLookupDoesNotCommit(t *testing.T) {
	f := mustFixture(t)
	mkdir(t, filepath.Join(f.dir, "first"))
	second := mkdir(t, filepath.Join(f.dir, "second"))
	probe := f.block()
	signal, cancel := context.WithCancelCause(context.Background())
	cancelled := make(chan error, 1)
	go func() { _, err := f.service.Set(signal, f.agent, "first"); cancelled <- err }()
	<-probe.entered
	queued := make(chan string, 1)
	go func() { queued <- f.set(f.agent, "second") }()
	cancel(errors.New("cancelled while checking directory"))
	close(probe.release)
	if err := <-cancelled; err == nil || err.Error() != "cancelled while checking directory" {
		t.Fatal(err)
	}
	if got := <-queued; got != second {
		t.Fatal(got)
	}
	if r := roots(f.agent.Session()); len(r) != 1 || r[0] != second {
		t.Fatal(r)
	}
	if len(f.agent.claim()) != 1 {
		t.Fatal("notices")
	}
}

func TestAbortsAndDrainsPendingBeforeDisposal(t *testing.T) {
	for _, operation := range []string{"ensure", "set"} {
		t.Run(operation, func(t *testing.T) {
			f := mustFixture(t)
			probe := f.block()
			pending := make(chan error, 1)
			go func() {
				var err error
				if operation == "ensure" {
					_, err = f.service.Ensure(nil, f.agent)
				} else {
					_, err = f.service.Set(nil, f.agent, f.dir)
				}
				pending <- err
			}()
			signal := <-probe.entered
			disposed := make(chan struct{})
			go func() { f.fiber.Dispose(); close(disposed) }()
			<-signal.Done()
			select {
			case <-disposed:
				t.Fatal("disposal completed before the pending operation drained")
			default:
			}
			close(probe.release)
			expectCode(t, <-pending, CodeUnavailable, "working-directory service disposed")
			<-disposed
			if len(roots(f.agent.Session())) != 0 || len(f.agent.claim()) != 0 {
				t.Fatal("committed after disposal")
			}
			_, err := f.service.Ensure(nil, f.agent)
			expectCode(t, err, CodeUnavailable, "working-directory service disposed")
		})
	}
}

func TestRefusesAgentDisposedDuringInspection(t *testing.T) {
	f := mustFixture(t)
	mkdir(t, filepath.Join(f.dir, "child"))
	agentFiber, err := f.root.Plugin(&emptyPlugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	agentCtx, _ := agentFiber.Context()
	agent := &liveAgent{Stub: agenttest.WithSession(agentCtx, f.agent.Session())}
	probe := f.block()
	pending := make(chan error, 1)
	go func() { _, err := f.service.Set(nil, agent, "child"); pending <- err }()
	<-probe.entered
	agentFiber.Dispose()
	close(probe.release)
	if err := <-pending; !errors.Is(err, cordis.ErrInactiveEffect) {
		t.Fatal(err)
	}
	if len(roots(agent.Session())) != 0 {
		t.Fatal("committed")
	}
	if _, err := f.service.Ensure(nil, agent); !errors.Is(err, cordis.ErrInactiveEffect) {
		t.Fatal(err)
	}
}

func TestReturnsCommittedStateWhenNoticeFails(t *testing.T) {
	f := mustFixture(t)
	child := mkdir(t, filepath.Join(f.dir, "child"))
	f.agent.injectErr = errors.New("inbox unavailable")
	if got := f.set(f.agent, child); got != child || f.service.Get(f.agent.Session()) != child {
		t.Fatal(got)
	}
	restored := f.replay(f.agent.Session())
	agent := &liveAgent{Stub: agenttest.WithSession(f.root, restored)}
	if text := f.contextSnapshot(agent); !strings.Contains(text, "Current working directory: "+q(child)+".") {
		t.Fatal(text)
	}
}

// --- stored-changes.spec.ts ---

type stored struct {
	*fixture
	project, inside, worktree, outside string
}

func storedFixture(t *testing.T) *stored {
	f := mustFixture(t)
	project := mkdir(t, filepath.Join(f.dir, "repo"))
	s := &stored{fixture: f, project: project,
		inside:   mkdir(t, filepath.Join(project, "packages", "foo")),
		worktree: mkdir(t, filepath.Join(project, ".agents", "worktrees", "topic")),
		outside:  mkdir(t, filepath.Join(f.dir, "outside"))}
	mkdir(t, project+"-sibling")
	return s
}

func (s *stored) directories(sess *session.Session) []any {
	return []any{s.service.Get(sess), s.service.Get(s.replay(sess)), s.observed(sess)}
}

func appendChange(t *testing.T, sess *session.Session, cwd string) {
	t.Helper()
	if _, err := sess.Append(EventChange, WorkspaceRootChangeData{Cwd: cwd}, nil); err != nil {
		t.Fatal(err)
	}
}

func same(got []any, want string) bool {
	for _, value := range got {
		if value != want {
			return false
		}
	}
	return true
}

func TestStoredChangesAreIgnored(t *testing.T) {
	s := storedFixture(t)
	agent := s.create("stored-changes", s.project)
	for _, change := range []string{s.worktree, s.inside, s.outside, filepath.Dir(s.project)} {
		appendChange(t, agent.Session(), change)
		if got := s.directories(agent.Session()); !same(got, s.project) {
			t.Fatal(got)
		}
	}
	if text := s.contextSnapshot(agent); !strings.Contains(text, "Current working directory: "+q(s.project)+".") {
		t.Fatal(text)
	}
}

func TestStoredChangesFollowHostMoves(t *testing.T) {
	s := storedFixture(t)
	agent := s.create("host-moved", s.project)
	appendChange(t, agent.Session(), s.inside)
	if got := s.set(agent, s.inside); got != s.inside || len(agent.claim()) != 1 {
		t.Fatal(got)
	}
	s.set(agent, s.outside)
	if r := roots(agent.Session()); len(r) != 2 || r[0] != s.inside || r[1] != s.outside {
		t.Fatal(r)
	}
	appendChange(t, agent.Session(), s.project)
	if got := s.directories(agent.Session()); !same(got, s.outside) {
		t.Fatal(got)
	}
}

func TestStoredChangesLeaveSessionWithoutOriginOnDefault(t *testing.T) {
	s := storedFixture(t)
	sess, err := s.sessions.Create(s.root, "stored-0", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{}})
	if err != nil {
		t.Fatal(err)
	}
	appendChange(t, sess, s.inside)
	if s.observed(sess) != nil || s.service.Get(sess) != s.service.DefaultDirectory {
		t.Fatal("stored change moved a Session without origin")
	}
	agent := s.create("without-origin", "")
	appendChange(t, agent.Session(), s.inside)
	fallback, err := s.service.Ensure(nil, agent)
	if err != nil || fallback != s.service.DefaultDirectory {
		t.Fatal(fallback, err)
	}
	if r := roots(agent.Session()); len(r) != 1 || r[0] != fallback {
		t.Fatal(r)
	}
	if got := s.directories(agent.Session()); !same(got, fallback) {
		t.Fatal(got)
	}
}

func TestRecordsCanonicalProjectForSymlinkedHeader(t *testing.T) {
	s := storedFixture(t)
	link := filepath.Join(filepath.Dir(s.project), "link")
	if err := os.Symlink(s.project, link); err != nil {
		t.Fatal(err)
	}
	agent := s.create("linked-origin", link)
	if s.service.Get(agent.Session()) != link {
		t.Fatal("header directory")
	}
	s.set(agent, s.outside)
	if got := s.set(agent, link); got != s.project || s.service.Get(agent.Session()) != s.project {
		t.Fatal(got)
	}
	s.set(agent, s.worktree)
	agent.claim()
	_ = os.RemoveAll(s.worktree)
	got, err := s.service.Ensure(nil, agent)
	if err != nil || got != s.project {
		t.Fatal(got, err)
	}
	if notices := agent.claim(); len(notices) != 1 || notices[0] != "The working directory "+q(s.worktree)+" is unavailable. The working directory is now "+q(s.project)+"." {
		t.Fatal(notices)
	}
}

type emptyPlugin struct{}

func (*emptyPlugin) Name() string                                { return "agent" }
func (*emptyPlugin) Activate(cordis.Context, cordis.Value) error { return nil }
