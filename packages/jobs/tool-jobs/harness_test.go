// Go-only test harness for the ports of DSH
// packages/jobs/tool-jobs/tests/tool-jobs.spec.ts: the real tools runtime,
// agent registry, and jobs-local registry (behind a spy that can observe and
// hold `wait`, as the spec's `vi.spyOn(ctx.jobs, 'wait')` does), fake owner
// agents, and controllable producers.

package tooljobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	jobslocal "github.com/zeokeel/zeokeel/packages/jobs/jobs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

type pluginFunc struct {
	name string
	fn   func(ctx cordis.Context) error
}

func (p pluginFunc) Name() string                                      { return p.name }
func (p pluginFunc) Activate(ctx cordis.Context, _ cordis.Value) error { return p.fn(ctx) }

func noop() cordis.Plugin {
	return pluginFunc{name: "noop", fn: func(cordis.Context) error { return nil }}
}

func mountPlugin(ctx cordis.Context, p cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	fiber, err := ctx.Plugin(p, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = errors.New(p.Name() + " is not active")
		}
	}
	return fiber, err
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// --- spy registry ------------------------------------------------------------

type spyHooks struct {
	mu        sync.Mutex
	waits     int
	waitCh    chan struct{}
	afterWait func()
}

func (h *spyHooks) registered() {
	h.mu.Lock()
	h.waits++
	ch := h.waitCh
	h.mu.Unlock()
	if ch != nil {
		ch <- struct{}{}
	}
}

// spyRegistry wraps the local registry, keeping its context binding.
type spyRegistry struct {
	jobs.JobRegistry
	local *jobslocal.LocalJobRegistry
	hooks *spyHooks
}

func (s *spyRegistry) Bind(ctx cordis.Context) jobs.JobRegistry {
	return &spyRegistry{JobRegistry: s.local.Bind(ctx), local: s.local, hooks: s.hooks}
}

func (s *spyRegistry) Wait(signal context.Context, id jobs.JobID, timeoutMs float64, caller *session.SessionID) (jobs.JobView, error) {
	s.hooks.registered()
	view, err := s.JobRegistry.Wait(signal, id, timeoutMs, caller)
	s.hooks.mu.Lock()
	after := s.hooks.afterWait
	s.hooks.mu.Unlock()
	if after != nil {
		after()
	}
	return view, err
}

// --- logs ----------------------------------------------------------------------

type logCapture struct {
	mu       sync.Mutex
	messages []string
}

func (l *logCapture) Export(record cordis.LogRecord) {
	if record.Level != cordis.LogWarn {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.messages = append(l.messages, record.Message)
}

func (l *logCapture) contains(text string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, message := range l.messages {
		if strings.Contains(message, text) {
			return true
		}
	}
	return false
}

// --- producers ---------------------------------------------------------------

var (
	producersMu sync.Mutex
	producers   []*producer
)

func settleAllProducers() {
	producersMu.Lock()
	all := producers
	producers = nil
	producersMu.Unlock()
	for _, p := range all {
		p.settle(jobs.JobOutcome{Status: jobs.StatusKilled})
	}
}

type producer struct {
	spec    jobs.JobSpec
	outcome chan jobs.JobOutcome
	once    sync.Once
	mu      sync.Mutex
	cancels []*string
	handle  jobs.JobHandle
}

type producerOptions struct {
	kind             string
	label            string
	owner            coreagent.Agent
	outputLimitBytes int64
	cancel           func(p *producer, reason string) error
	output           []jobs.JobOutputSource
	never            bool
}

func newProducer(o producerOptions) *producer {
	p := &producer{outcome: make(chan jobs.JobOutcome, 1)}
	if !o.never {
		producersMu.Lock()
		producers = append(producers, p)
		producersMu.Unlock()
	}
	if o.kind == "" {
		o.kind = "bash"
	}
	if o.label == "" {
		o.label = "sleep 60"
	}
	p.spec = jobs.JobSpec{Kind: o.kind, Label: o.label, Output: o.output}
	if o.owner != nil {
		id := o.owner.ID()
		p.spec.Owner = &id
	}
	if o.outputLimitBytes > 0 {
		limit := o.outputLimitBytes
		p.spec.OutputLimitBytes = &limit
	}
	p.spec.Run = func(job jobs.JobHandle) (jobs.JobHooks, error) {
		p.mu.Lock()
		p.handle = job
		p.mu.Unlock()
		return jobs.JobHooks{
			Cancel: func(reason string) error {
				if o.cancel != nil {
					return o.cancel(p, reason)
				}
				p.mu.Lock()
				defer p.mu.Unlock()
				if reason == "" {
					p.cancels = append(p.cancels, nil)
				} else {
					r := reason
					p.cancels = append(p.cancels, &r)
				}
				return nil
			},
			Done: func() (jobs.JobOutcome, error) { return <-p.outcome, nil },
		}, nil
	}
	return p
}

func (p *producer) settle(outcome jobs.JobOutcome) { p.once.Do(func() { p.outcome <- outcome }) }

func (p *producer) append(text string, channel jobs.JobChannel) {
	p.mu.Lock()
	handle := p.handle
	p.mu.Unlock()
	handle.Append(text, jobs.JobAppendOptions{Channel: channel})
}

func (p *producer) progress(line string) {
	p.mu.Lock()
	handle := p.handle
	p.mu.Unlock()
	handle.UpdateProgress(line)
}

func (p *producer) cancelReasons() []*string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*string(nil), p.cancels...)
}

func str(s string) *string { return &s }

func completed(detail, result string) jobs.JobOutcome {
	outcome := jobs.JobOutcome{Status: jobs.StatusCompleted}
	if detail != "" {
		outcome.Detail = str(detail)
	}
	if result != "" {
		outcome.Result = str(result)
	}
	return outcome
}

// --- fake agents ---------------------------------------------------------------

type fakeAgent struct {
	*agenttest.Stub
	fiber *cordis.Fiber

	mu        sync.Mutex
	status    coreagent.AgentStatus
	nextStep  []llm.Message
	injected  []llm.Message
	followed  []llm.Message
	removed   []llm.MessageID
	injectErr error
	remove    bool
	detach    func()
}

func (a *fakeAgent) Status() coreagent.AgentStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.status
}

func (a *fakeAgent) Inbox() coreagent.Inbox { return fakeInbox{a} }

func (a *fakeAgent) Inject(message llm.Message) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.injected = append(a.injected, message)
	return a.injectErr
}

func (a *fakeAgent) Followup(message llm.Message) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.followed = append(a.followed, message)
	return nil
}

func (a *fakeAgent) counts() (injected, followed int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.injected), len(a.followed)
}

func (a *fakeAgent) notice(t *testing.T, index int) llm.Message {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if index >= len(a.injected) {
		t.Fatalf("no injected notice #%d (have %d)", index, len(a.injected))
	}
	return a.injected[index]
}

func (a *fakeAgent) removedIDs() []llm.MessageID {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]llm.MessageID(nil), a.removed...)
}

type fakeInbox struct{ a *fakeAgent }

func (i fakeInbox) NextTurn() []llm.Message { return nil }
func (i fakeInbox) NextStep() []llm.Message {
	i.a.mu.Lock()
	defer i.a.mu.Unlock()
	return append([]llm.Message(nil), i.a.nextStep...)
}
func (fakeInbox) Clear() error                                     { return nil }
func (fakeInbox) Append(coreagent.InboxTarget, llm.Message) error  { return nil }
func (fakeInbox) Prepend(coreagent.InboxTarget, llm.Message) error { return nil }
func (fakeInbox) Replace(llm.MessageID, llm.Message) (bool, error) { return false, nil }
func (i fakeInbox) Remove(id llm.MessageID) (bool, error) {
	i.a.mu.Lock()
	defer i.a.mu.Unlock()
	i.a.removed = append(i.a.removed, id)
	return i.a.remove, nil
}
func (fakeInbox) Splice(coreagent.InboxTarget, int, int, []llm.Message) ([]llm.Message, error) {
	return nil, nil
}

// --- world -------------------------------------------------------------------

type world struct {
	t           *testing.T
	ctx         cordis.Context
	agentsFiber *cordis.Fiber
	toolsFiber  *cordis.Fiber
	jobs        jobs.JobRegistry
	hooks       *spyHooks
	logs        *logCapture
	agents      *coreagent.AgentRegistry

	mu      sync.Mutex
	cond    *sync.Cond
	settled map[jobs.JobID]bool
}

type setupOptions struct {
	config   map[string]any
	registry map[string]any
	noAgents bool
	noTools  bool
}

func base(t *testing.T, o setupOptions) *world {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	// Service teardown awaits every producer, so settle the stragglers first.
	t.Cleanup(settleAllProducers)
	w := &world{t: t, ctx: ctx, hooks: &spyHooks{}, logs: &logCapture{}, settled: map[jobs.JobID]bool{}}
	w.cond = sync.NewCond(&w.mu)
	ctx.LoggerService().Exporter(w.logs)
	for _, p := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false}},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
	} {
		_, err := mountPlugin(ctx, p.plugin, p.config)
		must(t, err)
	}
	if !o.noAgents {
		fiber, err := mountPlugin(ctx, &coreagent.Plugin{}, nil)
		must(t, err)
		w.agentsFiber = fiber
		w.agents, _ = cordis.Get(ctx, coreagent.Key)
	}
	registryConfig := map[string]any{}
	for k, v := range o.registry {
		registryConfig[k] = v
	}
	_, err := mountPlugin(ctx, pluginFunc{name: "jobs-local", fn: func(c cordis.Context) error {
		config, err := schemastery.Parse[jobslocal.Config](jobslocal.ConfigSchema, registryConfig)
		if err != nil {
			return err
		}
		local, err := jobslocal.New(c, config)
		if err != nil {
			return err
		}
		_, err = jobs.Provide(c, &spyRegistry{JobRegistry: local, local: local, hooks: w.hooks})
		return err
	}}, nil)
	must(t, err)
	registry, _ := cordis.Get(ctx, jobs.Key)
	w.jobs = registry
	return w
}

func setup(t *testing.T, o setupOptions) *world {
	t.Helper()
	w := base(t, o)
	var config cordis.Value
	if o.config != nil {
		config = o.config
	}
	fiber, err := mountPlugin(w.ctx, &Plugin{}, config)
	must(t, err)
	w.toolsFiber = fiber
	w.observe()
	return w
}

// observe subscribes after the plugin in the same layer, so a recorded
// settlement means the plugin's delivery already ran.
func (w *world) observe() {
	w.jobs.Events().Subscribe(jobs.JobEventFilter{Owners: "scope"}, func(event jobs.JobEvent) {
		if event.Type != jobs.EventSettled {
			return
		}
		w.mu.Lock()
		w.settled[event.Job.ID] = true
		w.cond.Broadcast()
		w.mu.Unlock()
	})
}

// awaitSettled blocks until the plugin handled id's settlement.
func (w *world) awaitSettled(id jobs.JobID) {
	w.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	timer := time.AfterFunc(5*time.Second, func() { w.mu.Lock(); w.cond.Broadcast(); w.mu.Unlock() })
	defer timer.Stop()
	w.mu.Lock()
	defer w.mu.Unlock()
	for !w.settled[id] {
		if time.Now().After(deadline) {
			w.t.Fatalf("job %s never settled", id)
		}
		w.cond.Wait()
	}
}

// eventually polls cond for up to 5s.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func (w *world) start(p *producer) jobs.JobID {
	w.t.Helper()
	id, err := w.jobs.Start(p.spec)
	must(w.t, err)
	return id
}

func (w *world) settle(p *producer, id jobs.JobID, outcome jobs.JobOutcome) {
	w.t.Helper()
	p.settle(outcome)
	w.awaitSettled(id)
}

type agentOptions struct {
	status    coreagent.AgentStatus
	injectErr error
	remove    *bool
	ctx       cordis.Context
}

// fakeAgent builds a fake agent with the shared agent/session identity,
// registered in `ctx.agents` with a dedicated lifecycle scope.
func (w *world) fakeAgent(id string, o agentOptions) *fakeAgent {
	w.t.Helper()
	fiber, err := w.ctx.Plugin(noop(), nil)
	must(w.t, err)
	agentCtx, _ := fiber.Context()
	if o.ctx.Fiber() != nil {
		agentCtx = o.ctx
	}
	status := o.status
	if status == "" {
		// Defaults to running, the lane that never wakes.
		status = coreagent.StatusRunning
	}
	remove := true
	if o.remove != nil {
		remove = *o.remove
	}
	a := &fakeAgent{Stub: agenttest.New(agentCtx, id, ""), fiber: fiber, status: status, injectErr: o.injectErr, remove: remove}
	detach, err := w.agents.Register(w.ctx, a)
	must(w.t, err)
	a.detach = detach
	return a
}

// insertNextStep durably queues one next-step message and publishes its
// live insertion, as the agent inbox does.
func (w *world) insertNextStep(owner *fakeAgent, text string) {
	w.insert(owner, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: "user"}))
}

// insertNotice queues one plugin notice, the other source a waiting step can receive.
func (w *world) insertNotice(owner *fakeAgent, text string) {
	w.insert(owner, noticeMessage(text))
}

func noticeMessage(text string) llm.Message {
	raw, _ := json.Marshal(map[string]any{"kind": "tool-jobs", "form": "notice", "summary": text})
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: SourceKind, Raw: raw})
}

func (w *world) insert(owner *fakeAgent, message llm.Message) {
	owner.mu.Lock()
	owner.nextStep = append(owner.nextStep, message)
	owner.mu.Unlock()
	coreagent.EmitAgentEvent(w.ctx, owner, coreagent.EventInboxInserted, coreagent.InboxInsertedPayload{Message: message})
}

// logged reports a message as logged into the agent's Session.
func (w *world) logged(a *fakeAgent, message llm.Message) {
	w.t.Helper()
	data, err := json.Marshal(message)
	must(w.t, err)
	event := sessionEvent(w.t, fmt.Sprintf(`{"type":"user/message","seq":1,"time":0,"data":%s,"surfaceOp":"append"}`, data))
	w.ctx.Emit(session.EventSessionEvent, a.Session(), event)
}

// --- calls ---------------------------------------------------------------------

func executeToolFixture(ctx cordis.Context, input tools.ToolExecutionInput) tools.ToolExecutionResult {
	service, _ := cordis.Get(ctx, tools.Key)
	pipeline, err := tools.NewToolExecutionPipeline(ctx, tools.ToolExecutionSource{
		Get: func(name string, viewing scope.ScopeKey, step *tools.ToolStep) (*tools.ToolDefinition, error) {
			definition, err := service.Get(name, viewing)
			if err != nil || definition == nil {
				return nil, err
			}
			if step != nil && !step.Declares(definition) {
				return nil, nil
			}
			return definition, nil
		},
	})
	if err != nil {
		panic(err)
	}
	prepared := pipeline.Prepare(input)
	outcome := tools.ScheduledToolDispatch{Kind: prepared.Kind, Result: prepared.Result}
	if prepared.Kind == tools.StageDispatch {
		outcome = pipeline.Dispatch(prepared.Exec)
	}
	return pipeline.Complete(prepared.Exec, outcome)
}

var (
	callMu      sync.Mutex
	callCounter int
)

func (w *world) callWith(signal context.Context, name string, args any, agent coreagent.Agent) tools.ToolExecutionResult {
	callMu.Lock()
	callCounter++
	id := callCounter
	callMu.Unlock()
	raw, _ := json.Marshal(args)
	return executeToolFixture(w.ctx, tools.ToolExecutionInput{
		CallID: llm.ToolCallID(fmt.Sprintf("call-%d", id)), Name: name, Arguments: raw, Signal: signal, Agent: agent,
	})
}

func (w *world) call(name string, args any, agent coreagent.Agent) tools.ToolExecutionResult {
	return w.callWith(context.Background(), name, args, agent)
}

// async runs a call on its own goroutine.
func (w *world) async(signal context.Context, name string, args any, agent coreagent.Agent) <-chan tools.ToolExecutionResult {
	out := make(chan tools.ToolExecutionResult, 1)
	go func() { out <- w.callWith(signal, name, args, agent) }()
	return out
}

func await(t *testing.T, ch <-chan tools.ToolExecutionResult) tools.ToolExecutionResult {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(10 * time.Second):
		t.Fatal("call never returned")
		return tools.ToolExecutionResult{}
	}
}

func text(result tools.ToolExecutionResult) string {
	var b strings.Builder
	for _, block := range result.Content {
		if block.Type == llm.BlockText {
			b.WriteString(block.Text)
		}
	}
	return b.String()
}

func expectText(t *testing.T, result tools.ToolExecutionResult, want string) {
	t.Helper()
	if got := text(result); got != want {
		t.Fatalf("got  %q\nwant %q (error %+v)", got, want, result.Error)
	}
}

func expectInfo(t *testing.T, result tools.ToolExecutionResult, name, code string) {
	t.Helper()
	if !result.IsError || result.Error == nil || result.Error.Info == nil || result.Error.Info.Name != name || result.Error.Info.Code != code {
		t.Fatalf("want %s/%s, got %+v (%q)", name, code, result.Error, text(result))
	}
}

func agentArg(a *fakeAgent) coreagent.Agent {
	if a == nil {
		return nil
	}
	return a
}

func noticeText(t *testing.T, message llm.Message) string {
	t.Helper()
	if len(message.Content) != 1 {
		t.Fatalf("notice content: %+v", message.Content)
	}
	return message.Content[0].Text
}

func sessionEvent(t *testing.T, line string) session.SessionEvent {
	t.Helper()
	return persistencetest.Events(t, line)[0]
}
