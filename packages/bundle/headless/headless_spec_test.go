// Port of DSH packages/bundle/headless/tests/headless.spec.ts: direct one-shot
// Agent driving, exact Session adoption, machine-readable projection, and exit
// mapping.
//
// DSH's spec mounts the real registries around a scripted Agent factory. This
// port does the same: the Session store, projection registry, agent registry,
// default-model row, approval row, permission presets and sandbox policy are the
// production rows, and the "input" side (one Agent's behaviour) is scripted so a
// test can append exact event sequences, fail appends, and control idleness.

package headless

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

	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	tools "github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	permissionpresets "github.com/zeokeel/zeokeel/packages/interaction/permission-presets"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	shell "github.com/zeokeel/zeokeel/packages/shell/shell"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	loader "github.com/zeokeel/zeokeel/third_party/loader"
)

// specScript is one bench scenario: what the Session holds before the run, and
// what the scripted Agent does when the task wakes it.
type specScript struct {
	before      func(*session.Session)
	afterPrompt func(*session.Session, llm.Message, coreagent.Agent)
}

// benchOptions configures one bench mount (DSH's BenchOptions).
type benchOptions struct {
	filesystemCwd           string
	task                    string
	useStdin                bool
	readStdin               func() (string, error)
	sessionID               string
	json                    bool
	permissionMode          string
	startupPermissionMode   string
	approvalPolicy          userapproval.ApprovalPolicy
	startupApprovalPolicy   userapproval.ApprovalPolicy
	additionalWritableRoots []string
	// snapshot is the persistence observation the runner's adoption path
	// reads (Go's sessionPersistence.Stat instead of DSH's sessionQuery).
	snapshot        *session.SessionHeader
	snapshotError   error
	omitPersistence bool
	omitPresets     bool
	omitPermissions bool
	omitApproval    bool
	omitSandbox     bool
	prelive         bool
	preliveMeta     *session.SessionHeaderMeta
	onWhenIdle      func(coreagent.Agent)
	afterIdle       func()
	previousModel   *coreagent.ModelSelection
	// permissionPresetsConfig overrides the preset row config (defaults plus
	// any scenario preset such as "auto").
	permissionPresetsConfig map[string]any
	// sandboxConfig overrides the sandbox-policy row config.
	sandboxConfig map[string]any
	// createFailure makes the scripted factory fail creation.
	createFailure error
}

// specModel is the scripted Agent's model accessor.
type specModel struct {
	mu       sync.Mutex
	previous *coreagent.ModelSelection
	selected *coreagent.ModelSelection
}

// Current implements coreagent.Model.
func (m *specModel) Current() *coreagent.ModelSelection {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.selected != nil {
		copied := *m.selected
		return &copied
	}
	if m.previous == nil {
		return nil
	}
	copied := *m.previous
	return &copied
}

// Select implements coreagent.Model.
func (m *specModel) Select(selection coreagent.ModelSelection) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.selected = &selection
	return nil
}

// specAgent is the scripted Agent DSH's bench constructs by hand.
type specAgent struct {
	id      session.SessionID
	options *coreagent.AgentOptions
	model   *specModel
	live    *session.Session
	inbox   coreagent.Inbox
	ctx     cordis.Context
	bench   *bench

	mu         sync.Mutex
	running    bool
	generation int
	activity   sync.WaitGroup
}

// ID implements coreagent.Agent.
func (a *specAgent) ID() session.SessionID { return a.id }

// Options implements coreagent.Agent.
func (a *specAgent) Options() *coreagent.AgentOptions { return a.options }

// Session implements coreagent.Agent.
func (a *specAgent) Session() *session.Session { return a.live }

// Model implements coreagent.Agent.
func (a *specAgent) Model() coreagent.Model { return a.model }

// Inbox implements coreagent.Agent.
func (a *specAgent) Inbox() coreagent.Inbox { return a.inbox }

// Status implements coreagent.Agent.
func (a *specAgent) Status() coreagent.AgentStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.running {
		return coreagent.StatusRunning
	}
	return coreagent.StatusIdle
}

// Ctx implements coreagent.Agent.
func (a *specAgent) Ctx() cordis.Context { return a.ctx }

// Cancel implements coreagent.Agent.
func (a *specAgent) Cancel(session.AgentCancelCause, *coreagent.CancelOptions) error { return nil }

// WhenIdle implements coreagent.Agent: it settles the scripted activity, and
// repeated wakes during the wait keep it waiting (DSH's `activity !== idle`
// loop).
func (a *specAgent) WhenIdle(context.Context) error {
	if a.bench.options.onWhenIdle != nil {
		a.bench.options.onWhenIdle(a)
	}
	for {
		a.mu.Lock()
		generation := a.generation
		a.mu.Unlock()
		a.activity.Wait()
		a.mu.Lock()
		settled := a.generation == generation
		a.mu.Unlock()
		if settled {
			break
		}
	}
	if a.bench.options.afterIdle != nil {
		a.bench.options.afterIdle()
	}
	return nil
}

// RunMaintenance implements coreagent.Agent.
func (a *specAgent) RunMaintenance(func(context.Context) (any, error)) (any, error) {
	return nil, errors.New("not used")
}

// Send implements coreagent.Agent.
func (a *specAgent) Send(llm.Message, coreagent.InboxTarget, bool) error { return nil }

// Followup implements coreagent.Agent: it queues the message and runs the
// scripted turn outside the caller.
func (a *specAgent) Followup(message llm.Message) error {
	if err := a.inbox.Append(coreagent.NextTurn, message); err != nil {
		return err
	}
	a.mu.Lock()
	a.running = true
	a.generation++
	a.mu.Unlock()
	a.activity.Add(1)
	go func() {
		defer a.activity.Done()
		defer func() {
			a.mu.Lock()
			a.running = false
			a.mu.Unlock()
		}()
		defer func() {
			if recovered := recover(); recovered != nil {
				a.bench.recordFailure(recovered)
			}
		}()
		a.bench.script.afterPrompt(a.live, message, a)
	}()
	return nil
}

// Steer implements coreagent.Agent.
func (a *specAgent) Steer(llm.Message) error { return nil }

// Inject implements coreagent.Agent.
func (a *specAgent) Inject(llm.Message) error { return nil }

// specFactory creates the scripted Agents.
type specFactory struct{ bench *bench }

// CreateAgent implements coreagent.AgentFactory.
func (f *specFactory) CreateAgent(owner cordis.Context, options coreagent.CreateAgentOptions) (*coreagent.AgentHandle, error) {
	if f.bench.options.createFailure != nil {
		return nil, f.bench.options.createFailure
	}
	meta := &session.SessionHeaderMeta{}
	if options.Meta != nil {
		meta.Cwd = options.Meta.Cwd
		meta.ParentSession = options.Meta.ParentSession
		meta.IsSeeded = options.Meta.IsSeeded
		meta.Origin = options.Meta.Origin
		meta.DelegationDepth = options.Meta.DelegationDepth
		meta.AgentPreset = options.Meta.AgentPreset
	}
	live, err := f.bench.sessions.Create(owner, options.SessionID, &session.CreateSessionOptions{Meta: meta})
	if err != nil {
		return nil, err
	}
	if f.bench.script.before != nil {
		f.bench.script.before(live)
	}
	agent, err := f.bench.mount(owner, live, options.AgentOptions, options.Setup)
	if err != nil {
		return nil, err
	}
	return &coreagent.AgentHandle{Agent: agent, Dispose: func() error { return nil }}, nil
}

// Resume implements coreagent.AgentFactory.
func (f *specFactory) Resume(owner cordis.Context, options coreagent.ResumeAgentOptions) (*coreagent.AgentHandle, error) {
	live, ok := f.bench.sessions.Get(options.ResumeSessionID)
	if !ok {
		return nil, fmt.Errorf("no attached Session %s", options.ResumeSessionID)
	}
	agent, err := f.bench.mount(owner, live, options.AgentOptions, options.Setup)
	if err != nil {
		return nil, err
	}
	return &coreagent.AgentHandle{Agent: agent, Dispose: func() error { return nil }}, nil
}

// specPersistence is the durable-side stub the adoption path reads.
type specPersistence struct {
	mu        sync.Mutex
	snapshots map[session.SessionID]session.SessionHeader
	failure   error
	flushes   int
}

// Create implements sessionpersistence.SessionPersistence.
func (p *specPersistence) Create(context.Context, session.SessionHeader, *sessionpersistence.SessionPersistenceCreateOptions) (sessionpersistence.SessionHandle, error) {
	return nil, errors.New("specPersistence: Create is not used")
}

// Open implements sessionpersistence.SessionPersistence.
func (p *specPersistence) Open(context.Context, session.SessionID, sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
	return nil, errors.New("specPersistence: Open is not used")
}

// Flush implements sessionpersistence.SessionPersistence.
func (p *specPersistence) Flush(context.Context) error { return nil }

// Stat observes one stored session (nil when absent).
func (p *specPersistence) Stat(_ context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failure != nil {
		return nil, p.failure
	}
	header, ok := p.snapshots[id]
	if !ok {
		return nil, nil
	}
	return &sessionpersistence.SessionPersistenceSnapshot{Header: header}, nil
}

// List implements sessionpersistence.SessionPersistence.
func (p *specPersistence) List(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	return nil, nil
}

// record stores one adoptable header.
func (p *specPersistence) record(header session.SessionHeader) {
	p.mu.Lock()
	p.snapshots[header.ID] = header
	p.mu.Unlock()
}

// stubShell is the permission-presets executor dependency (only SandboxMode is
// read in this bench).
type stubShell struct{}

// SandboxMode implements shell.ShellExecutor.
func (stubShell) SandboxMode() sandbox.SandboxMode { return DefaultPermissionMode }

// Resolve implements shell.ShellExecutor.
func (stubShell) Resolve(shell.ShellExecRequest) (shell.ShellExecSpec, error) {
	return shell.ShellExecSpec{}, errors.New("stubShell: Resolve is not used")
}

// Execute implements shell.ShellExecutor.
func (stubShell) Execute(shell.ShellExecSpec) (shell.ShellExecution, error) {
	return nil, errors.New("stubShell: Execute is not used")
}

// bench is one mounted headless tree.
type bench struct {
	t           *testing.T
	root        cordis.Context
	script      *specScript
	options     benchOptions
	sessions    *session.SessionStore
	agents      *coreagent.AgentRegistry
	persistence *specPersistence
	out         *safeBuffer
	errOut      *safeBuffer
	order       []string
	orderMu     sync.Mutex
	exited      chan int
	lastAgent   coreagent.Agent
	lastMu      sync.Mutex
	failure     error
	failureMu   sync.Mutex
	wakes       int
	wakeMu      sync.Mutex
}

// nextWake counts one scripted agent wake (the runner drives one per Followup).
func (b *bench) nextWake() int {
	b.wakeMu.Lock()
	defer b.wakeMu.Unlock()
	b.wakes++
	return b.wakes
}

// recordFailure keeps a scripted assertion failure for the run to report.
func (b *bench) recordFailure(failure any) {
	b.failureMu.Lock()
	if b.failure == nil {
		if err, ok := failure.(error); ok {
			b.failure = err
		} else {
			b.failure = fmt.Errorf("%v", failure)
		}
	}
	b.failureMu.Unlock()
}

// failureOf returns the recorded scripted failure.
func (b *bench) failureOf() error {
	b.failureMu.Lock()
	defer b.failureMu.Unlock()
	return b.failure
}

// benchPromptMessage builds one user message for scripted appends.
func benchPromptMessage(text string) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)},
		llm.MessageSource{Kind: llm.SourceUser})
}

// appendTurn appends one complete scripted turn (DSH appendTurn).
func appendTurn(live *session.Session, turn int, message llm.Message, text *string, completed bool) {
	mustAppend := func(eventType string, data any, surface *session.SurfaceIntent) {
		if _, err := live.Append(eventType, data, surface); err != nil {
			panic(err)
		}
	}
	appended := &session.SurfaceIntent{SurfaceOp: session.AppendOp}
	mustAppend(session.EventTurnStart, session.TurnStartData{Turn: turn}, nil)
	mustAppend(session.EventStepStart, session.StepData{Turn: turn, Step: 1}, nil)
	mustAppend(session.EventUserMessage, message, appended)
	if text != nil {
		mustAppend(session.EventAssistantMessage, session.AssistantMessageData{
			Turn: turn, Step: 1, Stream: []llm.AssistantStreamRecord{},
			Message: llm.Message{
				Role: llm.RoleAssistant,
				ID:   llm.MessageID(fmt.Sprintf("assistant-%d", live.Seq())),
				Content: []llm.ContentBlock{
					llm.TextBlock(*text),
				},
				Source: llm.MessageSource{Kind: llm.SourceModel, Provider: "test-provider", Model: "test-model"},
			},
		}, appended)
	}
	mustAppend(session.EventStepEnd, session.StepData{Turn: turn, Step: 1}, nil)
	reason := session.TurnEndReason{Kind: "completed"}
	if !completed {
		reason = session.TurnEndReason{Kind: "aborted", Reason: &session.AgentCancelCause{Kind: "user"}}
	}
	mustAppend(session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: reason}, nil)
}

// selectPreset appends the preset-selection event owned by the preset registry.
func selectPreset(live *session.Session, preset string) {
	if _, err := live.Append("agent-preset/selected", map[string]any{"agentPreset": preset}, nil); err != nil {
		panic(err)
	}
}

// newBench mounts the real rows around the scripted factory.
func newBench(t *testing.T, script *specScript, options benchOptions) *bench {
	t.Helper()
	root := cordis.Root()
	b := &bench{
		t: t, root: root, script: script, options: options,
		persistence: &specPersistence{snapshots: map[session.SessionID]session.SessionHeader{}},
		out:         &safeBuffer{}, errOut: &safeBuffer{}, exited: make(chan int, 1),
	}
	t.Cleanup(func() { _ = root.DisposeAll() })
	if options.filesystemCwd != "" {
		// The provider working directory is a real local filesystem rooted
		// somewhere other than the host launch directory (DSH's fs fixture).
		mountReal(t, root, fslocal.Plugin{}, map[string]any{"cwd": options.filesystemCwd})
	}
	var executor shell.ShellExecutor = stubShell{}
	if _, err := root.Provide(shell.Key, executor); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{session.Plugin{}, nil},
		{sessionprojection.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{"personaPrefix": ""}},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
		{&coreagent.Plugin{}, nil},
		{&agentdefaultmodel.Plugin{}, map[string]any{"provider": "test-provider", "model": "test-model"}},
	} {
		mountReal(t, root, entry.plugin, entry.config)
	}
	if !options.omitPresets {
		if _, _, err := loader.Start(root, loader.Options{}); err != nil {
			t.Fatal(err)
		}
		mountReal(t, root, &agentpresetregistry.Plugin{}, map[string]any{})
	}
	if !options.omitApproval {
		mountReal(t, root, &userapproval.Plugin{}, map[string]any{"policy": "ask"})
	}
	if !options.omitPermissions {
		config := options.permissionPresetsConfig
		if config == nil {
			config = map[string]any{}
		}
		mountReal(t, root, &permissionpresets.Plugin{}, config)
	}
	if !options.omitSandbox {
		config := options.sandboxConfig
		if config == nil {
			config = map[string]any{}
		}
		mountReal(t, root, &sandboxpolicy.Plugin{}, config)
	}
	b.sessions, _ = cordis.Get(root, session.Key)
	b.agents, _ = cordis.Get(root, coreagent.Key)
	if !options.omitPersistence {
		var persistence sessionpersistence.SessionPersistence = b.persistence
		if _, err := root.Provide(sessionpersistence.Key, persistence); err != nil {
			t.Fatal(err)
		}
	}
	if options.startupPermissionMode != "" || options.startupApprovalPolicy != "" ||
		options.additionalWritableRoots != nil {
		if _, err := root.Provide(StartupKey, &StartupValues{
			Task: options.task, SessionID: options.sessionID, JSON: options.json,
			PermissionMode:          options.startupPermissionMode,
			ApprovalPolicy:          options.startupApprovalPolicy,
			AdditionalWritableRoots: options.additionalWritableRoots,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.agents.SetFactory(root, &specFactory{bench: b}); err != nil {
		t.Fatal(err)
	}
	if _, err := root.On(session.EventSessionFlush, func([]cordis.Value) cordis.EventResult {
		b.appendOrder("flush")
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	return b
}

// mountReal mounts one production plugin and fails the test when it does not
// activate.
func mountReal(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
}

// mount builds one scripted Agent over a live Session (DSH bench's mount).
func (b *bench) mount(owner cordis.Context, live *session.Session, agentOptions *coreagent.AgentOptions, setup coreagent.AgentSetup) (coreagent.Agent, error) {
	agent := &specAgent{
		id: live.ID(), options: agentOptions, live: live,
		inbox: agentlooptestkit.CreateInboxStub(), ctx: owner, bench: b,
		model: &specModel{previous: b.options.previousModel},
	}
	if setup != nil {
		commit, err := setup(owner, agent)
		if err != nil {
			return nil, err
		}
		if commit != nil {
			if err := commit.Commit(); err != nil {
				return nil, err
			}
		}
	}
	if _, err := b.agents.Register(owner, agent); err != nil {
		return nil, err
	}
	b.lastMu.Lock()
	b.lastAgent = agent
	b.lastMu.Unlock()
	return agent, nil
}

// agent returns the most recently mounted scripted Agent.
func (b *bench) agent() coreagent.Agent {
	b.lastMu.Lock()
	defer b.lastMu.Unlock()
	return b.lastAgent
}

// appendOrder records one teardown step.
func (b *bench) appendOrder(step string) {
	b.orderMu.Lock()
	b.order = append(b.order, step)
	b.orderMu.Unlock()
}

// run mounts the runner row and waits for the exit request.
func (b *bench) run() (code int, out, errText string, order []string) {
	b.t.Helper()
	exit := func(value int) {
		b.appendOrder("exit")
		select {
		case b.exited <- value:
		default:
		}
	}
	if _, err := b.root.Provide(cmdline.AppExitKey, cmdline.AppExit(exit)); err != nil {
		b.t.Fatal(err)
	}
	config := map[string]any{}
	if !b.options.useStdin {
		task := b.options.task
		if task == "" {
			task = "do the thing"
		}
		config["task"] = task
	}
	if b.options.sessionID != "" {
		config["sessionId"] = b.options.sessionID
	}
	if b.options.json {
		config["json"] = true
	}
	if b.options.permissionMode != "" {
		config["permissionMode"] = b.options.permissionMode
	}
	if b.options.approvalPolicy != "" {
		config["approvalPolicy"] = string(b.options.approvalPolicy)
	}
	readIn := b.options.readStdin
	if readIn == nil {
		readIn = func() (string, error) { return "", nil }
	}
	if _, err := b.root.Plugin(&Plugin{Hooks: &IO{
		Stdout: b.out, Stderr: b.errOut, ReadIn: readIn,
	}}, config); err != nil {
		b.t.Fatal(err)
	}
	select {
	case value := <-b.exited:
		b.orderMu.Lock()
		order = append([]string{}, b.order...)
		b.orderMu.Unlock()
		if failure := b.failureOf(); failure != nil {
			b.t.Fatalf("scripted assertion failed: %v", failure)
		}
		return value, b.out.String(), b.errOut.String(), order
	case <-time.After(20 * time.Second):
		b.t.Fatal("the runner never finished")
	}
	return 0, "", "", nil
}

// preparePrelive creates the live Agent a adoption case refuses.
func (b *bench) preparePrelive() {
	b.t.Helper()
	meta := &coreagent.CreateAgentMeta{Cwd: processCwd()}
	if b.options.preliveMeta != nil {
		meta = &coreagent.CreateAgentMeta{
			Cwd: b.options.preliveMeta.Cwd, Origin: b.options.preliveMeta.Origin,
			ParentSession: b.options.preliveMeta.ParentSession, AgentPreset: b.options.preliveMeta.AgentPreset,
		}
	}
	owner, err := b.root.Plugin(funcPlugin{name: "prelive", activate: func(ctx cordis.Context, _ cordis.Value) error {
		_, err := b.agents.Create(ctx, coreagent.CreateAgentOptions{
			SessionID: session.SessionID(b.options.sessionID), Meta: meta,
		})
		return err
	}}, nil)
	if err != nil || owner.State() != cordis.Active {
		b.t.Fatalf("prelive: %v", err)
	}
}

// funcPlugin mounts a one-shot activation.
type funcPlugin struct {
	name     string
	activate func(ctx cordis.Context, value cordis.Value) error
}

// Name implements cordis.Plugin.
func (f funcPlugin) Name() string { return f.name }

// Activate implements cordis.Plugin.
func (f funcPlugin) Activate(ctx cordis.Context, value cordis.Value) error {
	return f.activate(ctx, value)
}

// createSession creates one live Session the adoption path resumes.
func (b *bench) createSession(id string, meta *session.SessionHeaderMeta) *session.Session {
	b.t.Helper()
	live, err := b.sessions.Create(b.root, session.SessionID(id), &session.CreateSessionOptions{Meta: meta})
	if err != nil {
		b.t.Fatal(err)
	}
	return live
}

// recordSnapshot records the adoptable header the runner observes.
func (b *bench) recordSnapshot(id string, header session.SessionHeader) {
	header.ID = session.SessionID(id)
	b.persistence.record(header)
}

// jsonLines decodes the runner's stdout event stream.
func jsonLines(t *testing.T, output string) []map[string]any {
	t.Helper()
	lines := []map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		if line == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("decode %q: %v", line, err)
		}
		lines = append(lines, event)
	}
	return lines
}

// lastText returns the final line's text field.
func lastLine(t *testing.T, output string) map[string]any {
	t.Helper()
	lines := jsonLines(t, output)
	if len(lines) == 0 {
		t.Fatal("no output lines")
	}
	return lines[len(lines)-1]
}
