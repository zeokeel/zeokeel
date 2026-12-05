// Port of DSH packages/experimental/timeline/tests/persistence.spec.ts and
// tests/persistence-process.e2e.ts (+ tests/host-process.mjs).
//
// The process e2e re-executes this test binary as the independent Host
// process (TestPersHostProcessHelper, gated by an environment variable), so
// the writer is a real separate OS process that is killed with SIGKILL after
// its acknowledged saves, exactly as DSH spawns host-process.mjs.

package timeline

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// persAdapter is DSH fixture.ts's Adapter with `calls = 0`: main turns answer
// with text, optionally held until hold closes; auxiliary calls are summaries.
type persAdapter struct {
	mu     sync.Mutex
	main   []*llm.GenerateOptions
	checks []*llm.GenerateOptions
	hold   chan struct{}
	// mainError, when non-nil, makes every main request fail (host-process.mjs).
	mainError error
}

func (a *persAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.mu.Lock()
	if options.Purpose != "" {
		a.checks = append(a.checks, options)
		a.mu.Unlock()
		return llm.ChunksOf(textChunksOf(`{"progress":["The session recovery fix is in place."],"uncertainties":[],"userActions":[]}`)...)
	}
	if a.mainError != nil {
		a.mu.Unlock()
		return llm.FailedStream(a.mainError)
	}
	a.main = append(a.main, options)
	hold := a.hold
	a.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-options.Signal.Done():
			return llm.FailedStream(context.Cause(options.Signal))
		}
	}
	return llm.ChunksOf(textChunksOf("Main task finished.")...)
}

func (a *persAdapter) mains() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*llm.GenerateOptions{}, a.main...)
}

func (a *persAdapter) checkCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.checks)
}

func (a *persAdapter) setHold(hold chan struct{}) {
	a.mu.Lock()
	a.hold = hold
	a.mu.Unlock()
}

// persHost is one composed Timeline host over a caller-chosen JSONL root.
type persHost struct {
	*timelineFixture
	pa        *persAdapter
	closeOnce sync.Once
}

const persSessionID = "timeline-persistence"

// persSetup composes a host over root; resume restores sessionID instead of
// creating it (DSH fixture.ts `setup(config, adapter, restore)`).
func persSetup(t *testing.T, root string, overrides map[string]any, adapter *persAdapter, sessionID string, resume bool) *persHost {
	t.Helper()
	if adapter == nil {
		adapter = &persAdapter{}
	}
	config := map[string]any{"intervalMs": float64(86400000), "rollupFactors": []any{}}
	for key, value := range overrides {
		config[key] = value
	}
	h := &persHost{timelineFixture: &timelineFixture{t: t, root: root, adapter: &timelineAdapter{}}, pa: adapter}
	h.ctx = cordis.Root()
	t.Cleanup(h.close)
	if err := agentlooptestkit.MountDependencies(h.ctx, &agentlooptestkit.DependenciesOptions{}); err != nil {
		t.Fatalf("dependencies: %v", err)
	}
	if _, err := h.ctx.Plugin(sessionpersistencejsonl.Plugin{}, map[string]any{
		"root": root + "/sessions", "compression": "none",
	}); err != nil {
		t.Fatalf("persistence: %v", err)
	}
	h.llm, _ = cordis.Get(h.ctx, llm.Key)
	h.tools, _ = cordis.Get(h.ctx, tools.Key)
	h.sessions, _ = cordis.Get(h.ctx, session.Key)
	if _, err := h.llm.RegisterAdapter(h.ctx, []string{"fixture"}, adapter); err != nil {
		t.Fatalf("adapter: %v", err)
	}
	if _, err := h.ctx.Plugin(&Plugin{}, config); err != nil {
		t.Fatalf("timeline: %v", err)
	}
	harness, err := agentlooptestkit.MountHarness(h.ctx)
	if err != nil {
		t.Fatalf("harness: %v", err)
	}
	options := &coreagent.AgentOptions{Provider: "fixture", Model: "timeline"}
	if resume {
		registry, _ := cordis.Get(h.ctx, coreagent.Key)
		handle, err := registry.Resume(h.ctx, coreagent.ResumeAgentOptions{ResumeSessionID: session.SessionID(sessionID), AgentOptions: options})
		if err != nil {
			t.Fatalf("resume: %v", err)
		}
		h.agent = handle.Agent
	} else {
		agent, err := harness.Create(session.SessionID(sessionID), options, &session.SessionHeaderMeta{Cwd: root})
		if err != nil {
			t.Fatalf("agent: %v", err)
		}
		h.agent = agent
	}
	return h
}

// close cancels every agent and disposes the host, releasing write ownership
// (DSH `close({ preserve: true })`; the root is a test temp directory).
func (h *persHost) close() {
	h.closeOnce.Do(func() {
		if registry, ok := cordis.Get(h.ctx, coreagent.Key); ok && registry != nil {
			for _, agent := range registry.List() {
				_ = agent.Cancel(session.AgentCancelCause{Kind: "disposed"}, nil)
			}
			for _, agent := range registry.List() {
				_ = agent.WhenIdle(context.Background())
			}
		}
		_ = h.ctx.DisposeAll()
	})
}

// restart closes the host and recomposes it over the same root.
func (h *persHost) restart(adapter *persAdapter) *persHost {
	h.t.Helper()
	id := string(h.agent.Session().ID())
	h.close()
	return persSetup(h.t, h.root, nil, adapter, id, true)
}

// start queues the fixture user turn (DSH `start()`).
func (h *persHost) start() {
	h.t.Helper()
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Fix session recovery.")}, llm.MessageSource{Kind: "user"})
	if err := h.agent.Followup(message); err != nil {
		h.t.Fatal(err)
	}
}

// idle waits for the agent to reach quiescence.
func (h *persHost) idle() {
	h.t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 20*stdtime.Second)
	defer cancel()
	// A followup wakes the driver asynchronously; let it leave idle first.
	stdtime.Sleep(10 * stdtime.Millisecond)
	if err := h.agent.WhenIdle(c); err != nil {
		h.t.Fatal(err)
	}
}

// call executes one tool as the caller Agent with a fresh call identity.
func (h *persHost) call(name string, args any) (any, error) {
	return h.callWith("call-"+randomUUID(), name, args)
}

func (h *persHost) callWith(callID, name string, args any) (any, error) {
	h.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		h.t.Fatal(err)
	}
	definition, err := h.tools.Get(name, nil)
	if err != nil || definition == nil {
		h.t.Fatalf("tool %s: %v", name, err)
	}
	return definition.Execute(raw, &tools.ToolExecution{CallID: llm.ToolCallID(callID), Name: name, Agent: h.agent, Signal: context.Background()})
}

func (h *persHost) mustCall(name string, args any) any {
	h.t.Helper()
	value, err := h.call(name, args)
	if err != nil {
		h.t.Fatalf("%s: %v", name, err)
	}
	return value
}

// diskRecords reads the durable Timeline records through a read handle.
func (h *persHost) diskRecords() []session.PluginRecord {
	h.t.Helper()
	persistence, _ := cordis.Get(h.ctx, sessionpersistence.Key)
	handle, err := persistence.Open(context.Background(), h.agent.Session().ID(), sessionpersistence.AccessRead)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = handle.Close() }()
	result, err := handle.Read(context.Background(), 0, sessionpersistence.ReadAll)
	if err != nil {
		h.t.Fatal(err)
	}
	out := []session.PluginRecord{}
	for _, event := range result.Events {
		if record, ok := session.PluginRecordOf(event); ok && strings.HasPrefix(string(record.Type), "plugin:timeline/") {
			out = append(out, record)
		}
	}
	return out
}

// persSeed starts a tree with one weighted active task (DSH `seed`).
func persSeed(h *persHost) string {
	h.t.Helper()
	h.mustCall(ToolTree, map[string]any{"action": "start", "title": "Recovery review"})
	h.mustCall(ToolTasks, map[string]any{"tasks": []any{map[string]any{
		"id": "check", "title": "Check recovery", "status": "active", "done": []any{1, 3}, "weight": 2.5,
	}}})
	tree := h.view().ActiveTreeID
	if tree == "" {
		h.t.Fatal("Missing tree")
	}
	return string(tree)
}

func TestPersReopensAnOrdinarySavedSessionWithoutCreatingAPlan(t *testing.T) {
	f := persSetup(t, t.TempDir(), nil, nil, persSessionID, false)
	f.flush()
	adapter := &persAdapter{}
	next := f.restart(adapter)
	if !next.storage().Available(next.agent.Session()) {
		t.Fatal("restored session is unavailable")
	}
	if len(next.view().Trees) != 0 {
		t.Fatal("restart created a plan")
	}
	next.start()
	waitFor(t, 20*stdtime.Second, func() bool { return len(adapter.mains()) == 1 })
	next.idle()
	messages, err := next.agent.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stringify(messages), "Main task finished.") {
		t.Fatal("next turn did not finish")
	}
	view := next.view()
	if view.Error != nil || len(view.Annotations) != 0 || len(view.Reports) != 0 {
		t.Fatalf("view = %+v", view)
	}
}

func TestPersRestoresPlansPriorityDiscussionsAndReportCoverage(t *testing.T) {
	f := persSetup(t, t.TempDir(), nil, nil, persSessionID, false)
	tree := persSeed(f)
	sessionID := string(f.agent.Session().ID())
	if _, err := f.edit(UserEdit{Action: "priority", SessionID: sessionID, Tree: tree, Task: "check", Priority: Some(Ref("P0"))}); err != nil {
		t.Fatal(err)
	}
	id := newID("note", "")
	if _, err := f.edit(UserEdit{
		Action: "annotate", SessionID: sessionID, ID: id,
		Target: &AnnotationTarget{Kind: "task", Tree: tree, Task: "check"}, Text: "Check the saved recovery result.",
	}); err != nil {
		t.Fatal(err)
	}
	f.mustCall(ToolReply, map[string]any{"id": id, "text": "The saved result is retained."})
	end := now()
	report := IntervalReport{
		ID: newID("report", ""), Level: 0, Start: end - 60000, End: end, Policy: "[60000,5,3]", Children: []string{},
		Source: "model", ToolCount: 0, Covered: 0, ContextSeq: 0, WorkMs: ptr(60000.0), Ranges: &[]TimeRange{{end - 60000, end}},
		Summary: Summary{Progress: []string{
			"The saved recovery result is retained.",
			"The task keeps its completed units after restart.",
			"The user priority and discussion reply remain attached.",
			"No new report query ran during recovery.",
		}, Uncertainties: []string{}, UserActions: []string{}},
	}
	if err := f.storage().Append(f.agent.Session(), RecordReport, func(*TimelineState) (any, error) {
		return ReportRecord{Version: 1, SessionID: sessionID, Report: report}, nil
	}); err != nil {
		t.Fatal(err)
	}
	saved := f.state()
	adapter := &persAdapter{}
	next := f.restart(adapter)
	current := next.state()
	for _, pair := range [][2]any{
		{current.View.Trees, saved.View.Trees}, {current.Calls, saved.Calls},
		{current.View.Annotations, saved.View.Annotations}, {current.View.Reports, saved.View.Reports},
	} {
		if stringify(pair[0]) != stringify(pair[1]) {
			t.Fatalf("restored %s\nsaved %s", stringify(pair[0]), stringify(pair[1]))
		}
	}
	if current.LastReportEnd != saved.LastReportEnd || adapter.checkCount() != 0 {
		t.Fatalf("lastReportEnd %v/%v checks %d", current.LastReportEnd, saved.LastReportEnd, adapter.checkCount())
	}
}

func TestPersDoesNotReapplyAnOlderToolCallAfterNewerCheckpointsOrRestart(t *testing.T) {
	f := persSetup(t, t.TempDir(), nil, nil, persSessionID, false)
	tree := persSeed(f)
	first := map[string]any{"tasks": []any{map[string]any{"id": "check", "done": []any{2, 3}, "note": "The second check completed."}}}
	if _, err := f.callWith("retained-checkpoint", ToolTasks, first); err != nil {
		t.Fatal(err)
	}
	f.mustCall(ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "check", "status": "done", "note": "All checks completed."}}})
	f.mustCall(ToolTree, map[string]any{"action": "start", "title": "Another goal"})
	next := f.restart(nil)
	selected := next.view().ActiveTreeID
	result, err := next.callWith("retained-checkpoint", ToolTasks, first)
	if err != nil {
		t.Fatal(err)
	}
	value, ok := result.(TaskValue)
	if !ok || !strings.Contains(value.Content, tree) {
		t.Fatalf("result = %#v", result)
	}
	current := next.view()
	if current.ActiveTreeID != selected {
		t.Fatal("replay changed the selection")
	}
	for _, item := range current.Trees {
		if item.ID == tree && item.Tasks[0].Done != [2]float64{3, 3} {
			t.Fatalf("done = %v", item.Tasks[0].Done)
		}
	}
}

// --- persistence-process.e2e.ts ---

const persHelperEnv = "TIMELINE_PERS_HOST_PROCESS"

// TestPersHostProcessHelper is host-process.mjs: it only runs when re-executed
// by TestPersRefusesACompetingProcessAndRestoresAcknowledgedSavesAfterKill.
func TestPersHostProcessHelper(t *testing.T) {
	spec := os.Getenv(persHelperEnv)
	if spec == "" {
		t.Skip("helper process only")
	}
	mode, rest, _ := strings.Cut(spec, "|")
	root, id, _ := strings.Cut(rest, "|")
	if mode == "compete" {
		ctx := cordis.Root()
		defer func() { _ = ctx.DisposeAll() }()
		if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{}); err != nil {
			t.Fatal(err)
		}
		if _, err := ctx.Plugin(sessionpersistencejsonl.Plugin{}, map[string]any{"root": root + "/sessions", "compression": "none"}); err != nil {
			t.Fatal(err)
		}
		persistence, _ := cordis.Get(ctx, sessionpersistence.Key)
		handle, err := persistence.Open(context.Background(), session.SessionID(id), sessionpersistence.AccessWrite)
		if err == nil {
			_ = handle.Close()
			t.Fatal("A second process acquired write ownership")
		}
		var owned *sessionpersistence.SessionAlreadyOwnedError
		if !errors.As(err, &owned) {
			t.Fatal(err)
		}
		fmt.Println("owned")
		return
	}
	h := persSetup(t, root, nil, &persAdapter{mainError: errors.New("This process must not query a model")}, id, false)
	h.mustCall(ToolTree, map[string]any{"action": "start", "title": "Process recovery"})
	h.mustCall(ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "check", "title": "Check recovery", "status": "active", "done": []any{2, 3}}}})
	tree := string(h.view().ActiveTreeID)
	if _, err := h.edit(UserEdit{
		Action: "annotate", SessionID: id, ID: "note-0123456789abcdef",
		Target: &AnnotationTarget{Kind: "task", Tree: tree, Task: "check"}, Text: "Retain the completed checks.",
	}); err != nil {
		t.Fatal(err)
	}
	h.mustCall(ToolReply, map[string]any{"id": "note-0123456789abcdef", "text": "Two checks are saved."})
	fmt.Println("committed")
	// The parent kills this process after acknowledged saves, before any cleanup can run.
	select {}
}

type persProcess struct {
	cmd    *exec.Cmd
	lines  chan string
	closed chan error
}

func persStart(t *testing.T, mode, root, id string) *persProcess {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestPersHostProcessHelper$", "-test.count=1")
	cmd.Env = append(os.Environ(), persHelperEnv+"="+mode+"|"+root+"|"+id)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &persProcess{cmd: cmd, lines: make(chan string, 64), closed: make(chan error, 1)}
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			p.lines <- scanner.Text()
		}
		close(p.lines)
		p.closed <- cmd.Wait()
	}()
	return p
}

func (p *persProcess) ready(t *testing.T, line string) {
	t.Helper()
	timeout := stdtime.After(60 * stdtime.Second)
	for {
		select {
		case text, ok := <-p.lines:
			if !ok {
				t.Fatalf("Host closed before %s", line)
			}
			if text == line {
				return
			}
		case <-timeout:
			t.Fatalf("Host did not print %s", line)
		}
	}
}

func TestPersRefusesACompetingProcessAndRestoresAcknowledgedSavesAfterKill(t *testing.T) {
	if os.Getenv(persHelperEnv) != "" {
		t.Skip("parent only")
	}
	root := t.TempDir()
	id := "timeline-process-recovery"
	owner := persStart(t, "commit", root, id)
	killed := false
	defer func() {
		if !killed {
			_ = owner.cmd.Process.Kill()
			<-owner.closed
		}
	}()
	owner.ready(t, "committed")
	competitor := persStart(t, "compete", root, id)
	competitor.ready(t, "owned")
	for range competitor.lines {
	}
	if err := <-competitor.closed; err != nil {
		t.Fatalf("competitor exit: %v", err)
	}
	if err := owner.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	killed = true
	for range owner.lines {
	}
	var exitErr *exec.ExitError
	if err := <-owner.closed; !errors.As(err, &exitErr) || exitErr.Success() {
		t.Fatalf("owner exit = %v", err)
	}
	adapter := &persAdapter{}
	recovered := persSetup(t, root, nil, adapter, id, true)
	view := recovered.view()
	if len(view.Trees) == 0 || len(view.Trees[0].Tasks) == 0 || view.Trees[0].Tasks[0].Done != [2]float64{2, 3} {
		t.Fatalf("trees = %s", stringify(view.Trees))
	}
	if len(view.Annotations) == 0 || view.Annotations[0].Text != "Retain the completed checks." ||
		view.Annotations[0].Reply == nil || view.Annotations[0].Reply.Text != "Two checks are saved." {
		t.Fatalf("annotations = %s", stringify(view.Annotations))
	}
	if adapter.checkCount() != 0 {
		t.Fatal("recovery queried a model")
	}
}
