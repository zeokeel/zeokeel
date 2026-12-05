// Port of DSH packages/context/file-reference-local/tests/service.spec.ts.

package filereferencelocal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	filereference "github.com/zeokeel/zeokeel/packages/context/file-reference"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

func mountPlugin(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	return fiber, err
}

func must(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := mountPlugin(t, root, plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

func harness(t *testing.T) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	must(t, root, session.Plugin{}, nil)
	must(t, root, sessionprojection.Plugin{}, nil)
	must(t, root, &systemprompt.Plugin{}, map[string]any{"personaPrefix": ""})
	must(t, root, &coreagent.Plugin{}, nil)
	must(t, root, fslocal.Plugin{}, nil)
	must(t, root, &workingdirectory.Plugin{}, nil)
	return root
}

type stub struct {
	agent   *agenttest.Stub
	dispose func()
	root    string
}

func stubAgent(t *testing.T, ctx cordis.Context, id string, includeCwd bool) stub {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "README.md"), "readme")
	sessions, _ := cordis.Get(ctx, session.Key)
	var options *session.CreateSessionOptions
	if includeCwd {
		options = &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: dir}}
	}
	s, err := sessions.Create(ctx, session.SessionID(id), options)
	if err != nil {
		t.Fatal(err)
	}
	agent := agenttest.WithSession(ctx, s)
	agents, _ := cordis.Get(ctx, coreagent.Key)
	dispose, err := agents.Register(ctx, agent)
	if err != nil {
		t.Fatal(err)
	}
	return stub{agent: agent, dispose: dispose, root: dir}
}

func renderedPrompt(t *testing.T, ctx cordis.Context) string {
	t.Helper()
	prompt, _ := cordis.Get(ctx, systemprompt.Key)
	assembly, err := prompt.Assemble(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	text, err := systemprompt.RenderPrompt(assembly)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func references(t *testing.T, ctx cordis.Context) filereference.FileReferenceService {
	t.Helper()
	service, ok := cordis.Get(ctx, filereference.Key)
	if !ok {
		t.Fatal("ctx.fileReferences not provided")
	}
	return service
}

func refList(t *testing.T, ctx cordis.Context, agent coreagent.Agent, query string) []cand {
	t.Helper()
	got, err := references(t, ctx).List(context.Background(), agent, query)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestDefersGuidanceUntilThePromptServiceBecomesAvailable(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	must(t, root, session.Plugin{}, nil)
	must(t, root, sessionprojection.Plugin{}, nil)
	must(t, root, &coreagent.Plugin{}, nil)
	// DSH provides a stub `workingDirectory`; list is never called here.
	if _, err := root.Provide(workingdirectory.Key, &workingdirectory.WorkingDirectoryService{}); err != nil {
		t.Fatal(err)
	}
	p := &Plugin{}
	must(t, root, p, nil)
	if references(t, root) != filereference.FileReferenceService(p.Service) {
		t.Fatal("service not provided")
	}
	agent := stubAgent(t, root, "deferred-prompt", true)
	agents, _ := cordis.Get(root, coreagent.Key)
	if got, _ := agents.Get(agent.agent.ID()); got != coreagent.Agent(agent.agent) {
		t.Fatal("agent not registered")
	}
	must(t, root, &systemprompt.Plugin{}, map[string]any{"personaPrefix": ""})
	if !strings.Contains(renderedPrompt(t, root), filereference.FileReferencePrompt) {
		t.Fatal("guidance missing after systemPrompt mounted")
	}
}

func TestServesTheWorkspaceAndInstallsGuidanceForExistingAgents(t *testing.T) {
	ctx := harness(t)
	agent := stubAgent(t, ctx, "file-reference-agent", true)
	fiber := must(t, ctx, &Plugin{}, map[string]any{"maxResults": 5, "maxEntries": 100, "excludedDirectories": []any{".git"}})
	expect(t, refList(t, ctx, agent.agent, "README"), file("README.md"))
	if !strings.Contains(renderedPrompt(t, ctx), filereference.FileReferencePrompt) {
		t.Fatal("guidance missing")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(renderedPrompt(t, ctx), filereference.FileReferencePrompt) {
		t.Fatal("guidance survived disposal")
	}
}

func TestRebuildsCompletionAfterASessionDirectoryChange(t *testing.T) {
	ctx := harness(t)
	agent := stubAgent(t, ctx, "file-reference-agent", true)
	next := t.TempDir()
	write(t, filepath.Join(next, "NEXT.md"), "next")
	must(t, ctx, &Plugin{}, nil)
	expect(t, refList(t, ctx, agent.agent, ""), file("README.md"))
	original := agent.agent.Session().Header().Cwd
	directories, _ := cordis.Get(ctx, workingdirectory.Key)
	if _, err := directories.Set(context.Background(), agent.agent, next); err != nil {
		t.Fatal(err)
	}
	expect(t, refList(t, ctx, agent.agent, ""), file("NEXT.md"))
	if agent.agent.Session().Header().Cwd != original {
		t.Fatal("header cwd moved")
	}
}

func cachedOf(p *Plugin, agent coreagent.Agent) *cachedSearch {
	p.Service.mu.Lock()
	defer p.Service.mu.Unlock()
	return p.Service.searches[agent]
}

func TestInvalidatesCachedSearchesAfterToolResultsAndDisposesThemWithTheAgent(t *testing.T) {
	ctx := harness(t)
	agent := stubAgent(t, ctx, "file-reference-agent", true)
	p := &Plugin{}
	must(t, ctx, p, nil)
	refList(t, ctx, agent.agent, "README")
	search := cachedOf(p, agent.agent).search
	invalidations := func() int { search.mu.Lock(); defer search.mu.Unlock(); return search.invalidations }

	emit := func(s *session.Session, eventType string) {
		ctx.Emit(session.EventSessionEvent, s, session.SessionEvent{Type: eventType})
	}
	emit(agent.agent.Session(), "tool/result")
	if invalidations() != 1 {
		t.Fatal(invalidations())
	}
	emit(agent.agent.Session(), "assistant/message")
	if invalidations() != 1 {
		t.Fatal(invalidations())
	}
	sessions, _ := cordis.Get(ctx, session.Key)
	orphan, err := sessions.Create(ctx, "file-reference-orphan", nil)
	if err != nil {
		t.Fatal(err)
	}
	emit(orphan, "tool/result")
	if invalidations() != 1 {
		t.Fatal(invalidations())
	}

	agent.dispose()
	search.mu.Lock()
	disposed := search.disposed
	search.mu.Unlock()
	if !disposed || cachedOf(p, agent.agent) != nil {
		t.Fatal("search not disposed with the agent")
	}
}

func TestInstallsGuidanceForLaterAgentsAndValidatesTunables(t *testing.T) {
	ctx := harness(t)
	must(t, ctx, &Plugin{}, nil)
	agent := stubAgent(t, ctx, "later", true)
	expect(t, refList(t, ctx, agent.agent, ""), file("README.md"))
	if !strings.Contains(renderedPrompt(t, ctx), filereference.FileReferencePrompt) {
		t.Fatal("guidance missing")
	}

	f := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		config Config
		want   string
	}{
		{Config{MaxResults: f(0)}, "maxResults"},
		{Config{MaxEntries: f(1.5)}, "maxEntries"},
		{Config{ExcludedDirectories: []string{"nested/name"}}, "excludedDirectories"},
		{Config{MaxResults: f(1.5)}, "maxResults"},
		{Config{MaxEntries: f(0)}, "maxEntries"},
		{Config{ExcludedDirectories: []string{""}}, "excludedDirectories"},
		{Config{ExcludedDirectories: []string{`nested\name`}}, "excludedDirectories"},
	} {
		if _, err := NewLocalFileReferenceService(harness(t), c.config); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%+v: %v", c.config, err)
		}
	}
	// The schema rejects the same values before the constructor runs.
	if _, err := mountPlugin(t, harness(t), &Plugin{}, map[string]any{"maxResults": 0}); err == nil {
		t.Fatal("schema accepted maxResults 0")
	}
}

func TestDeduplicatesLifecycleAnnouncementsAndFallsBackToTheProcessCwd(t *testing.T) {
	ctx := harness(t)
	p := &Plugin{}
	must(t, ctx, p, nil)
	agent := stubAgent(t, ctx, "cwd-fallback", false)
	if err := coreagent.AgentEvents(ctx, agent.agent, coreagent.AgentCarrier(agent.agent)).Serial(context.Background(), coreagent.EventCreated, coreagent.CreatedPayload{Agent: agent.agent, Source: coreagent.SourceStartup}); err != nil {
		t.Fatal(err)
	}
	p.Service.mu.Lock()
	fibers := len(p.Service.promptFibers)
	p.Service.mu.Unlock()
	if fibers != 1 {
		t.Fatal(fibers)
	}
	var reads atomic.Int32
	p.Service.readDir = func(path string) ([]os.DirEntry, error) { reads.Add(1); return nil, nil }
	expect(t, refList(t, ctx, agent.agent, ""))
	expect(t, refList(t, ctx, agent.agent, "src"))
	cwd, _ := os.Getwd()
	if cached := cachedOf(p, agent.agent); cached == nil || cached.cwd != cwd {
		t.Fatalf("expected the process cwd %q, got %+v", cwd, cached)
	}
	if reads.Load() == 0 {
		t.Fatal("search not consulted")
	}
}

func TestPromptCleanupOnAgentDisposalDoesNotFailServiceTeardown(t *testing.T) {
	ctx := harness(t)
	p := &Plugin{}
	fiber := must(t, ctx, p, nil)
	first := stubAgent(t, ctx, "cleanup-one", true)
	second := stubAgent(t, ctx, "cleanup-two", true)
	p.Service.mu.Lock()
	installed := len(p.Service.promptFibers)
	p.Service.mu.Unlock()
	if installed != 2 {
		t.Fatal(installed)
	}
	first.dispose()
	second.dispose()
	p.Service.promptDisposal.Wait()
	p.Service.mu.Lock()
	remaining := len(p.Service.promptFibers)
	p.Service.mu.Unlock()
	if remaining != 0 {
		t.Fatal(remaining)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
}
