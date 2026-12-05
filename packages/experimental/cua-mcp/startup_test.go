// Port of DSH packages/experimental/cua-mcp/tests/startup.spec.ts: the
// frontend parses its invocation and, only after readiness, creates the
// workspace and serves MCP.

package cuamcp

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
)

// testStdin is a controllable stdin for one invocation.
type testStdin struct {
	mu        sync.Mutex
	ended     bool
	listeners map[int]func()
	next      int
}

func (s *testStdin) Read([]byte) (int, error) { return 0, io.EOF }

func (s *testStdin) ReadableEnded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ended
}

func (s *testStdin) OnceEnd(listener func()) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listeners == nil {
		s.listeners = map[int]func(){}
	}
	id := s.next
	s.next++
	s.listeners[id] = listener
	return func() {
		s.mu.Lock()
		delete(s.listeners, id)
		s.mu.Unlock()
	}
}

func (s *testStdin) end() {
	s.mu.Lock()
	s.ended = true
	listeners := s.listeners
	s.listeners = nil
	s.mu.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

// lockedLines records writes chunk by chunk.
type lockedLines struct {
	mu     sync.Mutex
	chunks []string
}

func (l *lockedLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	l.chunks = append(l.chunks, string(p))
	l.mu.Unlock()
	return len(p), nil
}

func (l *lockedLines) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string{}, l.chunks...)
}

// testReady is a readiness signal committed by the test.
type testReady struct {
	mu        sync.Mutex
	committed bool
	listeners map[int]func()
	next      int
}

func (r *testReady) OnReady(listener func()) func() {
	r.mu.Lock()
	if r.committed {
		r.mu.Unlock()
		listener()
		return func() {}
	}
	if r.listeners == nil {
		r.listeners = map[int]func(){}
	}
	id := r.next
	r.next++
	r.listeners[id] = listener
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		delete(r.listeners, id)
		r.mu.Unlock()
	}
}

func (r *testReady) commit() {
	r.mu.Lock()
	r.committed = true
	listeners := r.listeners
	r.listeners = nil
	r.mu.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

// exitRecorder records requested exit codes.
type exitRecorder struct {
	mu    sync.Mutex
	codes []int
}

func (e *exitRecorder) exit(code int) {
	e.mu.Lock()
	e.codes = append(e.codes, code)
	e.mu.Unlock()
}

func (e *exitRecorder) calls() []int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]int{}, e.codes...)
}

// fakeTransport stands in for the stdio transport: Start returns what the
// test configures, optionally after blocking.
type fakeTransport struct {
	start func() error
}

func (f *fakeTransport) Start(func(json.RawMessage), func()) error {
	if f.start == nil {
		return nil
	}
	return f.start()
}
func (f *fakeTransport) Send(any) error { return nil }
func (f *fakeTransport) Close() error   { return nil }

// startupFixture replaces the server and transport constructors.
type startupFixture struct {
	mu         sync.Mutex
	creations  []CuaMcpServerOptions
	create     []func(CuaMcpServerOptions) (*CuaMcpServer, error)
	transports int
	connects   int
	starts     []func() error
	disposals  int
	scratch    string
	workspace  string
	served     *CuaMcpServer
}

func newStartupFixture(t *testing.T) *startupFixture {
	t.Helper()
	scratch := t.TempDir()
	f := &startupFixture{scratch: scratch, workspace: filepath.Join(scratch, "home", "workspace")}
	f.served = &CuaMcpServer{
		Server: NewServer(Implementation{Name: "startup-fixture", Version: "1"}, ServerOptions{}),
		Dispose: func() error {
			f.mu.Lock()
			f.disposals++
			f.mu.Unlock()
			return nil
		},
	}
	previousCreate, previousTransport := createServer, newTransport
	createServer = func(_ cordis.Context, options CuaMcpServerOptions) (*CuaMcpServer, error) {
		f.mu.Lock()
		f.creations = append(f.creations, options)
		var create func(CuaMcpServerOptions) (*CuaMcpServer, error)
		if len(f.create) > 0 {
			create, f.create = f.create[0], f.create[1:]
		}
		f.mu.Unlock()
		if create != nil {
			return create(options)
		}
		return f.served, nil
	}
	newTransport = func(io.Reader, io.Writer) Transport {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.transports++
		var start func() error
		if len(f.starts) > 0 {
			start, f.starts = f.starts[0], f.starts[1:]
		}
		return &fakeTransport{start: func() error {
			f.mu.Lock()
			f.connects++
			f.mu.Unlock()
			if start != nil {
				return start()
			}
			return nil
		}}
	}
	t.Cleanup(func() { createServer, newTransport = previousCreate, previousTransport })
	return f
}

func (f *startupFixture) counts() (creations, transports, connects, disposals int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.creations), f.transports, f.connects, f.disposals
}

// The launcher facts of the profile; the launch directory is deliberately
// not the workspace.
var startupProfile = &appboot.ProfileContext{
	Name: "cua-mcp", Dir: "/profiles/cua-mcp", PatchPath: "/profiles/cua-mcp/cordis.patch.yml",
	InstallAnchor: "/dsh/package.json", Cwd: "/launch", Home: "/home/me/.dsh",
	StartedBundles: []string{"@deepseek-ai/dsh-cua-mcp"}, OverlayPaths: []string{},
}

type booted struct {
	root   cordis.Context
	exit   *exitRecorder
	stdout *lockedLines
	stderr *lockedLines
	stdin  *testStdin
	ready  *testReady
}

func (b *booted) dispose(t *testing.T) {
	t.Helper()
	if err := b.root.DisposeAll(); err != nil {
		t.Fatal(err)
	}
}

func boot(t *testing.T, f *startupFixture, args []string, config map[string]any) *booted {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	b := &booted{root: root, exit: &exitRecorder{}, stdout: &lockedLines{}, stderr: &lockedLines{}, stdin: &testStdin{}, ready: &testReady{}}
	restore := cmdline.SetInternals(cmdline.Streams{Stdin: b.stdin, Stdout: b.stdout, Stderr: b.stderr})
	t.Cleanup(restore)
	if err := cmdline.ProvideCmdline(root, cmdline.CmdlineHost{Args: args, Exit: b.exit.exit, Ready: b.ready}); err != nil {
		t.Fatal(err)
	}
	// The served connection reads these services inside the substituted
	// server; the rows only need to exist for activation.
	must := func(_ *cordis.Disposer, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(cordis.Provide(root, coreagent.Key, &coreagent.AgentRegistry{}))
	must(cordis.Provide(root, agentpresetregistry.Key, &agentpresetregistry.AgentPresetRegistry{}))
	must(cordis.Provide(root, tools.Key, &tools.ToolsService{}))
	must(cordis.Provide(root, systemprompt.Key, &systemprompt.SystemPrompt{}))
	must(cordis.Provide[attachment.AttachmentStore](root, attachment.Key, placeholderAttachments{}))
	must(cordis.Provide(root, appboot.ProfileContextKey, startupProfile))
	value := map[string]any{"workspace": f.workspace}
	for key, item := range config {
		value[key] = item
	}
	if _, err := root.Plugin(Plugin{}, value); err != nil {
		t.Fatal(err)
	}
	return b
}

// placeholderAttachments only fills the attachment row; the substituted
// server never reads it.
type placeholderAttachments struct{ attachment.AttachmentStore }

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestStartupCreatesTheWorkspaceAfterReadinessThenServesWithTheConfiguredConsentAndJoinsDisposal(t *testing.T) {
	f := newStartupFixture(t)
	var workspaceExistedAtCreation bool
	f.create = append(f.create, func(CuaMcpServerOptions) (*CuaMcpServer, error) {
		workspaceExistedAtCreation = exists(f.workspace)
		return f.served, nil
	})
	b := boot(t, f, nil, map[string]any{"consent": "allow"})
	// Before readiness nothing is created: neither the workspace nor an Agent.
	if creations, _, _, _ := f.counts(); creations != 0 || exists(f.workspace) {
		t.Fatal("created before readiness")
	}
	b.ready.commit()
	waitFor(t, "connect", func() bool { _, _, connects, _ := f.counts(); return connects == 1 })
	options := f.creations[0]
	// The Agent works in the workspace, which exists before it, not in the
	// directory the client launched the profile from.
	if options.Consent != ConsentAllow || options.Cwd != f.workspace || !workspaceExistedAtCreation {
		t.Fatalf("options %+v, existed %v", options, workspaceExistedAtCreation)
	}
	if info, err := os.Stat(f.workspace); err != nil || !info.IsDir() {
		t.Fatalf("workspace: %v", err)
	}
	if _, transports, _, _ := f.counts(); transports != 1 {
		t.Fatalf("transports %d", transports)
	}
	b.stdin.end()
	if got := b.exit.calls(); !reflect.DeepEqual(got, []int{0}) {
		t.Fatalf("exit %v", got)
	}
	b.dispose(t)
	if options.Signal.Err() == nil {
		t.Fatal("the lifetime signal was not aborted")
	}
	if _, _, _, disposals := f.counts(); disposals != 1 {
		t.Fatalf("disposals %d", disposals)
	}
}

func TestStartupRejectsAnUnknownOptionAndDocumentsHelpWithoutStartingAnything(t *testing.T) {
	f := newStartupFixture(t)
	unknown := boot(t, f, []string{"--print-client-config", "json"}, nil)
	if got := unknown.exit.calls(); !reflect.DeepEqual(got, []int{1}) {
		t.Fatalf("unknown exit %v", got)
	}
	if got := joined(unknown.stderr.all()); !strings.Contains(got, "unknown option '--print-client-config'") {
		t.Fatalf("stderr %q", got)
	}
	if got := joined(unknown.stdout.all()); got != "" {
		t.Fatalf("stdout %q", got)
	}
	help := boot(t, f, []string{"--help"}, nil)
	out := joined(help.stdout.all())
	for _, want := range []string{"Usage: dsh --profile cua-mcp [options]", "DSH_CUA_CONSENT=allow", "DSH_CUA_WORKSPACE=/work"} {
		if !strings.Contains(out, want) {
			t.Fatalf("help %q lacks %q", out, want)
		}
	}
	if got := help.exit.calls(); !reflect.DeepEqual(got, []int{0}) {
		t.Fatalf("help exit %v", got)
	}
	// Neither invocation serves, so readiness creates neither the workspace
	// nor an Agent.
	unknown.ready.commit()
	help.ready.commit()
	if creations, transports, _, _ := f.counts(); exists(f.workspace) || creations != 0 || transports != 0 {
		t.Fatal("an invocation that does not serve started something")
	}
}

func TestStartupReportsARelativeOrUncreatableWorkspaceOnStderrAndExitsWithCode1BeforeAnyAgentExists(t *testing.T) {
	f := newStartupFixture(t)
	relative := boot(t, f, nil, map[string]any{"workspace": "relative/workspace"})
	relative.ready.commit()
	waitFor(t, "exit", func() bool { return len(relative.exit.calls()) == 1 })
	if got := relative.exit.calls(); got[0] != 1 {
		t.Fatalf("exit %v", got)
	}
	if got, want := relative.stderr.all(), []string{
		"dsh: MCP startup failed: the workspace \"relative/workspace\" is not an absolute directory path; set DSH_CUA_WORKSPACE to an absolute path\n",
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("stderr %q", got)
	}
	// A file occupies the parent, so the directory cannot be created.
	if err := os.WriteFile(filepath.Join(f.scratch, "occupied"), nil, 0o666); err != nil {
		t.Fatal(err)
	}
	occupied := filepath.Join(f.scratch, "occupied", "workspace")
	blocked := boot(t, f, nil, map[string]any{"workspace": occupied})
	blocked.ready.commit()
	waitFor(t, "exit", func() bool { return len(blocked.exit.calls()) == 1 })
	if got := blocked.exit.calls(); got[0] != 1 {
		t.Fatalf("exit %v", got)
	}
	stderr := blocked.stderr.all()
	if len(stderr) != 1 || !strings.Contains(stderr[0], "dsh: MCP startup failed: the workspace directory "+jsonString(occupied)+" cannot be created (Error: ENOTDIR") ||
		!strings.Contains(stderr[0], "set DSH_CUA_WORKSPACE to a writable location\n") {
		t.Fatalf("stderr %q", stderr)
	}
	if len(blocked.stdout.all()) != 0 {
		t.Fatalf("stdout %q", blocked.stdout.all())
	}
	if creations, _, connects, _ := f.counts(); creations != 0 || connects != 0 {
		t.Fatal("an Agent was created")
	}
}

// stringError is a rejection that is not an Error: it reports as its string
// form.
type stringError string

func (e stringError) Error() string { return string(e) }

func TestStartupReportsAnAgentCreationOrTransportStartupFailureOnStderrThroughBoundedExitExceptDuringDisposal(t *testing.T) {
	f := newStartupFixture(t)
	f.create = append(f.create, func(CuaMcpServerOptions) (*CuaMcpServer, error) { return nil, errors.New("registry refused the Agent") })
	refused := boot(t, f, nil, nil)
	refused.ready.commit()
	waitFor(t, "exit", func() bool { return len(refused.exit.calls()) == 1 })
	if got := refused.exit.calls(); got[0] != 1 {
		t.Fatalf("exit %v", got)
	}
	if got := refused.stderr.all(); !reflect.DeepEqual(got, []string{"dsh: MCP startup failed: registry refused the Agent\n"}) {
		t.Fatalf("stderr %q", got)
	}
	if _, _, connects, _ := f.counts(); connects != 0 {
		t.Fatal("connected after a refused creation")
	}
	refused.dispose(t)

	f.mu.Lock()
	f.starts = append(f.starts, func() error { return stringError("transport start failed") })
	f.mu.Unlock()
	failing := boot(t, f, nil, nil)
	failing.ready.commit()
	waitFor(t, "exit", func() bool { return len(failing.exit.calls()) == 1 })
	if got := failing.stderr.all(); !reflect.DeepEqual(got, []string{"dsh: MCP startup failed: transport start failed\n"}) {
		t.Fatalf("stderr %q", got)
	}

	// A transport that fails while the frontend is being disposed is not a
	// startup failure.
	opening := make(chan struct{})
	f.mu.Lock()
	f.starts = append(f.starts, func() error {
		<-opening
		return errors.New("transport released")
	})
	f.mu.Unlock()
	closing := boot(t, f, nil, nil)
	closing.ready.commit()
	waitFor(t, "connect", func() bool { _, _, connects, _ := f.counts(); return connects == 2 })
	disposal := make(chan error, 1)
	go func() { disposal <- closing.root.DisposeAll() }()
	// Disposal aborts the lifetime before it waits for the opening transport.
	waitFor(t, "abort", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.creations[len(f.creations)-1].Signal.Err() != nil
	})
	close(opening)
	if err := <-disposal; err != nil {
		t.Fatal(err)
	}
	if got := closing.exit.calls(); len(got) != 0 {
		t.Fatalf("exit %v", got)
	}
	if got := closing.stderr.all(); len(got) != 0 {
		t.Fatalf("stderr %q", got)
	}
}

func TestStartupRequiresTheProfileLauncherAWorkspaceAndAKnownConsentMode(t *testing.T) {
	newStartupFixture(t)
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := cmdline.ProvideCmdline(root, cmdline.CmdlineHost{Args: []string{}, Exit: func(int) {}, Ready: &testReady{}}); err != nil {
		t.Fatal(err)
	}
	if err := Apply(root, Config{Consent: ConsentElicit, Workspace: "/work"}); err == nil || !strings.Contains(err.Error(), "requires the dsh profile launcher") {
		t.Fatalf("apply: %v", err)
	}
	config, err := ParseConfig(map[string]any{"workspace": "/work"})
	if err != nil || config != (Config{Consent: ConsentElicit, Workspace: "/work"}) {
		t.Fatalf("config %+v %v", config, err)
	}
	if _, err := ParseConfig(map[string]any{}); err == nil {
		t.Fatal("a missing workspace was accepted")
	}
	if _, err := ParseConfig(map[string]any{"workspace": "/work", "consent": "ask"}); err == nil {
		t.Fatal("an unknown consent mode was accepted")
	}
}
