// Port of DSH packages/api/terminal-controller/src/index.ts.
//
// Session-owned user terminals with the execution environment's system-user
// permissions: typed Remote control of transient Session-owned terminal
// processes (the `terminal` namespace), plus the in-process Agent terminal
// API (OpenForAgent, ReadScreen, InspectActivity).

package terminalcontroller

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service key (`ctx.terminalController`).
const ServiceName = "terminalController"

// Namespace is the Remote namespace.
const Namespace = "terminal"

// Key resolves the controller.
var Key = cordis.NewServiceKey[*TerminalController](ServiceName)

const maxSafeInteger = float64(1<<53 - 1)

// Config is the DSH `TerminalController.Config` schema.
var Config = schemastery.Object(
	schemastery.Field("shell", schemastery.Union(schemastery.Object(
		schemastery.Field("path", schemastery.String().Required()),
		schemastery.Field("name", schemastery.String().Required()),
		schemastery.Field("args", schemastery.Array(schemastery.String()).Default([]any{})),
	), schemastery.Const(nil))),
	schemastery.Field("shellCandidates", schemastery.Array(schemastery.String().Min(1)).Default([]any{"zsh", "bash", "fish", "pwsh", "powershell", "cmd"})),
	schemastery.Field("maxTerminals", schemastery.Number().Step(1).Min(1).Default(8)),
	schemastery.Field("maxAgentTerminals", schemastery.Number().Step(1).Min(1).Default(4)),
	schemastery.Field("maxCols", schemastery.Number().Step(1).Min(2).Default(500)),
	schemastery.Field("maxRows", schemastery.Number().Step(1).Min(1).Default(200)),
	schemastery.Field("scrollback", schemastery.Number().Step(1).Min(0).Default(1000)),
	schemastery.Field("maxBufferedBytes", schemastery.Number().Step(1).Min(1024).Default(2*1024*1024)),
	schemastery.Field("maxInputBytes", schemastery.Number().Step(1).Min(1).Default(64*1024)),
	schemastery.Field("disposeGraceMs", schemastery.Number().Step(1).Min(1).Default(1000)),
	schemastery.Field("unattendedTimeoutMs", schemastery.Number().Step(1).Min(0).Max(maxSafeInteger).Default(7_200_000)),
	schemastery.Field("activityPollIntervalMs", schemastery.Number().Step(1).Min(1).Max(maxSafeInteger).Default(30_000)),
	schemastery.Field("cleanupRetryMs", schemastery.Number().Step(1).Min(1).Max(maxSafeInteger).Default(60_000)),
)

// Options is the decoded Config.
type Options struct {
	Shell                  *TerminalShell `json:"shell"`
	ShellCandidates        []string       `json:"shellCandidates"`
	MaxTerminals           int            `json:"maxTerminals"`
	MaxAgentTerminals      int            `json:"maxAgentTerminals"`
	MaxCols                int            `json:"maxCols"`
	MaxRows                int            `json:"maxRows"`
	Scrollback             int            `json:"scrollback"`
	MaxBufferedBytes       int64          `json:"maxBufferedBytes"`
	MaxInputBytes          int64          `json:"maxInputBytes"`
	DisposeGraceMs         int64          `json:"disposeGraceMs"`
	UnattendedTimeoutMs    int64          `json:"unattendedTimeoutMs"`
	ActivityPollIntervalMs int64          `json:"activityPollIntervalMs"`
	CleanupRetryMs         int64          `json:"cleanupRetryMs"`
}

func (o Options) retention() TerminalRetentionPolicy {
	return TerminalRetentionPolicy{UnattendedTimeoutMs: o.UnattendedTimeoutMs, ActivityPollIntervalMs: o.ActivityPollIntervalMs, CleanupRetryMs: o.CleanupRetryMs}
}

// Plugin mounts the controller.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "terminal-controller" }

// Inject is DSH `['subprocess', 'sandboxPolicy', 'workingDirectory',
// 'typert']` reduced to `typert`: the controller reads every execution
// provider from each Agent context at call time (see PARITY.md).
func (*Plugin) Inject() []string { return []string{registry.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var options Options
	if err := schemastery.Decode(value, &options); err != nil {
		return err
	}
	controller, err := New(ctx, options)
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, controller); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, methods...)
	return err
}

type allocation struct {
	info    WebTerminalInfo
	cleanup *TerminalRetention
}

type pendingAllocation struct {
	done     chan struct{}
	terminal *BrowserTerminal
	err      error
}

type ownedSession struct {
	lifetime    context.Context
	cancel      context.CancelFunc
	closedIDs   map[WebTerminalID]bool
	cleanup     chan struct{}
	cleanupErr  error
	order       []WebTerminalID
	terminals   map[WebTerminalID]*BrowserTerminal
	pending     map[WebTerminalID]*pendingAllocation
	allocations map[WebTerminalID]*allocation
	// agentPending are Agent allocations not yet committed; with running
	// Agent-controlled terminals, they count toward maxAgentTerminals.
	agentPending map[WebTerminalID]bool
}

// terminalLaunch is a process launch and the metadata published once the
// process is committed.
type terminalLaunch struct {
	argv []string
	env  map[string]string
	info WebTerminalInfo
	// release removes files the launch created once the process has ended;
	// it must not fail.
	release func()
}

// TerminalController is typed Remote control of transient Session-owned
// terminal processes.
type TerminalController struct {
	ctx    cordis.Context
	config Options

	lifetime context.Context
	cancel   context.CancelCauseFunc

	mu      sync.Mutex
	owners  map[string]*ownedSession
	rosters map[string]map[chan struct{}]bool
}

// New builds the controller owned by ctx; unloading it terminates every
// Session's terminals.
func New(ctx cordis.Context, config Options) (*TerminalController, error) {
	lifetime, cancel := context.WithCancelCause(context.Background())
	c := &TerminalController{ctx: ctx, config: config, lifetime: lifetime, cancel: cancel,
		owners: map[string]*ownedSession{}, rosters: map[string]map[chan struct{}]bool{}}
	if _, err := ctx.EffectLabeled("terminal-controller.processes", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			c.cancel(errors.New("Terminal controller disposed"))
			c.mu.Lock()
			owners := make(map[string]*ownedSession, len(c.owners))
			for id, owner := range c.owners {
				owners[id] = owner
			}
			c.mu.Unlock()
			var errs []error
			for id, owner := range owners {
				if err := c.disposeOwner(id, owner); err != nil {
					errs = append(errs, err)
				}
			}
			if len(errs) > 0 {
				ctx.Logger().Error("Browser terminal cleanup failed", map[string]any{"error": errors.Join(errs...).Error()})
			}
		})}
	}); err != nil {
		cancel(nil)
		return nil, err
	}
	return c, nil
}

type agentArgs struct {
	Agent coreagent.Agent `remote:"agent,lookup"`
}

type sessionArgs struct {
	SessionID string `remote:"sessionId"`
}

type createArgs struct {
	Agent   coreagent.Agent       `remote:"agent,lookup"`
	Request TerminalCreateRequest `remote:"request"`
}

type idArgs struct {
	Agent coreagent.Agent `remote:"agent,lookup"`
	ID    string          `remote:"id"`
}

type retainArgs struct {
	SessionID string `remote:"sessionId"`
	ID        string `remote:"id"`
}

type renameArgs struct {
	Agent coreagent.Agent `remote:"agent,lookup"`
	ID    string          `remote:"id"`
	Title string          `remote:"title"`
}

// terminalOf resolves the controller owning one `terminal` invocation. The
// Gateway already refused the call when the service is absent.
func terminalOf(inv *gateway.Invocation) *TerminalController {
	return gateway.MustReceiver[*TerminalController](inv)
}

var (
	// service is the option every `terminal` method carries: the Cordis key
	// checked (and resolved) at call time.
	service = gateway.WithService(ServiceName)
	// cancellation marks the trailing `signal` parameter.
	cancellation = gateway.WithCancellation()
)

// methods is this package's static Remote surface, declared at package load
// (see packages/api/gateway/static.go).
var methods = []gateway.Method{
	gateway.Unary(Namespace, "environment", func(inv *gateway.Invocation, a agentArgs) (TerminalEnvironment, error) {
		return terminalOf(inv).Environment(inv.Signal, a.Agent)
	}, service, cancellation),
	gateway.Unary(Namespace, "shells", func(inv *gateway.Invocation, a agentArgs) ([]TerminalShell, error) {
		return terminalOf(inv).Shells(inv.Signal, a.Agent)
	}, service, cancellation),
	gateway.Unary(Namespace, "list", func(inv *gateway.Invocation, a sessionArgs) ([]WebTerminalInfo, error) {
		return terminalOf(inv).List(a.SessionID), nil
	}, service),
	gateway.Unary(Namespace, "create", func(inv *gateway.Invocation, a createArgs) (WebTerminalInfo, error) {
		return terminalOf(inv).Create(inv.Signal, a.Agent, a.Request)
	}, service, cancellation),
	gateway.Stream(Namespace, "watch", func(inv *gateway.Invocation, a sessionArgs, yield func([]WebTerminalInfo) error) error {
		return terminalOf(inv).Watch(inv.Signal, a.SessionID, yield)
	}, service, cancellation),
	gateway.Stream(Namespace, "retain", func(inv *gateway.Invocation, a retainArgs, yield func(TerminalRetentionFrame) error) error {
		return terminalOf(inv).Retain(inv.Signal, a.SessionID, a.ID, yield)
	}, service, cancellation),
	gateway.Stream(Namespace, "attach", func(inv *gateway.Invocation, a idArgs, yield func(TerminalFrame) error) error {
		return terminalOf(inv).Attach(inv, a.Agent, a.ID, yield)
	}, service, cancellation, gateway.WithUplink[TerminalInput]()),
	gateway.Unary(Namespace, "rename", func(inv *gateway.Invocation, a renameArgs) (gateway.Void, error) {
		return gateway.Void{}, terminalOf(inv).Rename(a.Agent, a.ID, a.Title)
	}, service),
	gateway.Unary(Namespace, "close", func(inv *gateway.Invocation, a idArgs) (gateway.Void, error) {
		return gateway.Void{}, terminalOf(inv).Close(a.Agent, a.ID)
	}, service),
}

func init() { gateway.Declare(PackageName, methods...) }

// terminalTitle validates a terminal display title.
func terminalTitle(title string) (string, error) {
	if strings.TrimSpace(title) == "" || len([]rune(title)) > 120 {
		return "", errors.New("Terminal title must contain 1–120 characters")
	}
	return strings.TrimSpace(title), nil
}

// execution resolves the Agent context's execution providers; the Agent
// context selects them but does not inject consumer services.
func (c *TerminalController) execution(agent coreagent.Agent) (subprocess.Runtime, *workingdirectory.WorkingDirectoryService, error) {
	ctx := agent.Ctx()
	runtime, ok := ctx.Get(subprocess.Key)
	policy, hasPolicy := ctx.Get(sandboxpolicy.Key)
	if !ok || runtime == nil || !hasPolicy || policy == nil {
		return nil, nil, errors.New("The Session execution environment requires subprocess and sandbox policy providers")
	}
	wd, ok := ctx.Get(workingdirectory.Key)
	if !ok || wd == nil {
		return nil, nil, errors.New("The Session execution environment requires a working-directory provider")
	}
	return runtime, wd, nil
}

// Environment reads the Session's current directory and terminal limits.
func (c *TerminalController) Environment(signal context.Context, agent coreagent.Agent) (TerminalEnvironment, error) {
	if err := context.Cause(signal); err != nil {
		return TerminalEnvironment{}, err
	}
	_, wd, err := c.execution(agent)
	if err != nil {
		return TerminalEnvironment{}, err
	}
	return TerminalEnvironment{Cwd: wd.Get(agent.Session()), MaxInputBytes: c.config.MaxInputBytes, MaxBufferedBytes: c.config.MaxBufferedBytes,
		MaxCols: c.config.MaxCols, MaxRows: c.config.MaxRows, Scrollback: c.config.Scrollback}, nil
}

// Shells discovers installed shells, the configured or system default first.
func (c *TerminalController) Shells(signal context.Context, agent coreagent.Agent) ([]TerminalShell, error) {
	if err := context.Cause(signal); err != nil {
		return nil, err
	}
	runtime, _, err := c.execution(agent)
	if err != nil {
		return nil, err
	}
	return discoverShells(signal, runtime, c.config.Shell, c.config.ShellCandidates)
}

// List lists retained terminals without resolving or activating an Agent.
func (c *TerminalController) List(sessionID string) []WebTerminalInfo {
	c.mu.Lock()
	owner := c.owners[sessionID]
	c.mu.Unlock()
	infos := []WebTerminalInfo{}
	if owner == nil {
		return infos
	}
	c.mu.Lock()
	var terminals []*BrowserTerminal
	var allocated []WebTerminalInfo
	for _, id := range owner.order {
		if terminal := owner.terminals[id]; terminal != nil {
			terminals = append(terminals, terminal)
		}
	}
	for _, id := range owner.order {
		if a := owner.allocations[id]; a != nil {
			allocated = append(allocated, a.info)
		}
	}
	c.mu.Unlock()
	for _, terminal := range terminals {
		infos = append(infos, terminal.Info())
	}
	return append(infos, allocated...)
}

var terminalIDPattern = regexp.MustCompile(`^[\w-]{1,128}$`)

// Create allocates a user shell once for a caller-generated identity.
func (c *TerminalController) Create(signal context.Context, agent coreagent.Agent, request TerminalCreateRequest) (WebTerminalInfo, error) {
	if err := context.Cause(c.lifetime); err != nil {
		return WebTerminalInfo{}, err
	}
	if !terminalIDPattern.MatchString(request.ID) {
		return WebTerminalInfo{}, errors.New("Invalid terminal identity")
	}
	if err := c.dimensions(request.Cols, request.Rows); err != nil {
		return WebTerminalInfo{}, err
	}
	owner, err := c.owner(agent)
	if err != nil {
		return WebTerminalInfo{}, err
	}
	if err := owner.lifetime.Err(); err != nil {
		return WebTerminalInfo{}, err
	}
	c.mu.Lock()
	if err := requireOpen(owner, request.ID); err != nil {
		c.mu.Unlock()
		return WebTerminalInfo{}, err
	}
	if existing := owner.terminals[request.ID]; existing != nil {
		c.mu.Unlock()
		return existing.Info(), nil
	}
	if pending := owner.pending[request.ID]; pending != nil {
		c.mu.Unlock()
		<-pending.done
		if pending.err != nil {
			return WebTerminalInfo{}, pending.err
		}
		c.mu.Lock()
		err := requireOpen(owner, request.ID)
		c.mu.Unlock()
		if err != nil {
			return WebTerminalInfo{}, err
		}
		return pending.terminal.Info(), nil
	}
	if err := c.requireCapacity(owner); err != nil {
		c.mu.Unlock()
		return WebTerminalInfo{}, err
	}
	pending := &pendingAllocation{done: make(chan struct{})}
	owner.pending[request.ID] = pending
	c.mu.Unlock()
	terminal, err := c.allocate(signal, agent, owner, request.ID, pending, func(signal context.Context) (terminalLaunch, error) {
		return c.userLaunch(signal, agent, request)
	})
	if err != nil {
		return WebTerminalInfo{}, err
	}
	return terminal.Info(), nil
}

// OpenForAgent opens a terminal for the Session's Agent under a
// caller-resolved sandbox policy; it appears in every window that watches
// the Session and passes to the person on the person's first typed input.
// signal cancels allocation; a committed terminal outlives it. It fails
// with RemoteError `terminal/limit-reached` when the Session or Agent
// terminal limit is reached.
func (c *TerminalController) OpenForAgent(signal context.Context, agent coreagent.Agent, request AgentTerminalRequest) (AgentTerminal, error) {
	if err := context.Cause(c.lifetime); err != nil {
		return nil, err
	}
	title, err := terminalTitle(request.Title)
	if err != nil {
		return nil, err
	}
	if err := c.dimensions(float64(request.Cols), float64(request.Rows)); err != nil {
		return nil, err
	}
	owner, err := c.owner(agent)
	if err != nil {
		return nil, err
	}
	if err := owner.lifetime.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if err := c.requireCapacity(owner); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	controlled := map[WebTerminalID]bool{}
	for id := range owner.agentPending {
		controlled[id] = true
	}
	var infos []WebTerminalInfo
	var terminals []*BrowserTerminal
	for _, terminal := range owner.terminals {
		terminals = append(terminals, terminal)
	}
	for _, a := range owner.allocations {
		infos = append(infos, a.info)
	}
	c.mu.Unlock()
	for _, terminal := range terminals {
		infos = append(infos, terminal.Info())
	}
	for _, info := range infos {
		if info.Origin == "agent" && info.Control == "agent" && info.State == "running" {
			controlled[info.ID] = true
		}
	}
	if len(controlled) >= c.config.MaxAgentTerminals {
		return nil, gateway.NewRemoteError(CodeLimitReached, "Session Agent terminal limit reached", map[string]any{"limit": c.config.MaxAgentTerminals})
	}
	id := crypto.RandomUUID()
	pending := &pendingAllocation{done: make(chan struct{})}
	c.mu.Lock()
	owner.agentPending[id] = true
	owner.pending[id] = pending
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(owner.agentPending, id)
		c.mu.Unlock()
	}()
	request.Title = title
	terminal, err := c.allocate(signal, agent, owner, id, pending, func(signal context.Context) (terminalLaunch, error) {
		return c.agentLaunch(signal, agent, id, request)
	})
	if err != nil {
		return nil, err
	}
	return &agentTerminalHandle{terminal: terminal, closeTerminal: func() error { return c.Close(agent, id) }}, nil
}

// ReadScreen renders a page of any terminal in the Agent's Session,
// including terminals the person opened, after output received before the
// call. It fails with RemoteError `terminal/unavailable` when the terminal
// is missing or closes before the screen is read.
func (c *TerminalController) ReadScreen(agent coreagent.Agent, id WebTerminalID, request TerminalScreenRequest) (TerminalScreenPage, error) {
	terminal, err := c.terminal(agent, id)
	if err != nil {
		return TerminalScreenPage{}, err
	}
	terminal.Drain()
	if terminal.ScreenReleased() {
		return TerminalScreenPage{}, gateway.NewRemoteError(CodeUnavailable, "Terminal was closed in this Session", map[string]any{})
	}
	return terminal.ReadScreen(request)
}

// InspectActivity observes whether a Session terminal's shell is running a
// command: idle, busy, or unknown for unsupported shells and sandboxed
// launches.
func (c *TerminalController) InspectActivity(agent coreagent.Agent, id WebTerminalID) (string, error) {
	terminal, err := c.terminal(agent, id)
	if err != nil {
		return "", err
	}
	return terminal.InspectActivity()
}

// Watch streams the Session's retained terminals as whole sets.
func (c *TerminalController) Watch(signal context.Context, sessionID string, yield func([]WebTerminalInfo) error) error {
	wake := make(chan struct{}, 1)
	wake <- struct{}{}
	c.mu.Lock()
	listeners := c.rosters[sessionID]
	if listeners == nil {
		listeners = map[chan struct{}]bool{}
		c.rosters[sessionID] = listeners
	}
	listeners[wake] = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(listeners, wake)
		if len(listeners) == 0 && c.rosters[sessionID] != nil && len(c.rosters[sessionID]) == 0 {
			delete(c.rosters, sessionID)
		}
		c.mu.Unlock()
	}()
	for {
		select {
		case <-wake:
			if err := yield(c.List(sessionID)); err != nil {
				return err
			}
		case <-signal.Done():
			return nil
		case <-c.lifetime.Done():
			return nil
		}
	}
}

// Retain retains an existing terminal for a window without activating its
// Agent or taking input control.
func (c *TerminalController) Retain(signal context.Context, sessionID, id string, yield func(TerminalRetentionFrame) error) error {
	c.mu.Lock()
	owner := c.owners[sessionID]
	var terminal *BrowserTerminal
	if owner != nil {
		terminal = owner.terminals[id]
	}
	unavailable := terminal == nil || owner.closedIDs[id] || owner.lifetime.Err() != nil
	c.mu.Unlock()
	if unavailable {
		return gateway.NewRemoteError(CodeUnavailable, "Terminal is closing or unavailable", map[string]any{})
	}
	return terminal.Retain(signal, yield)
}

// Attach attaches terminal input and output to one physical Remote stream.
func (c *TerminalController) Attach(inv *gateway.Invocation, agent coreagent.Agent, id string, yield func(TerminalFrame) error) error {
	terminal, err := c.terminal(agent, id)
	if err != nil {
		return err
	}
	return terminal.Attach(inv, inputLimits{MaxInputBytes: c.config.MaxInputBytes, MaxCols: c.config.MaxCols, MaxRows: c.config.MaxRows}, yield)
}

// Rename renames a terminal without changing its shell.
func (c *TerminalController) Rename(agent coreagent.Agent, id, title string) error {
	trimmed, err := terminalTitle(title)
	if err != nil {
		return err
	}
	terminal, err := c.terminal(agent, id)
	if err != nil {
		return err
	}
	terminal.Rename(trimmed)
	return nil
}

// Close closes an identity to future creation and kills its process range;
// repeated closes succeed. A failure retains the terminal for retry.
func (c *TerminalController) Close(agent coreagent.Agent, id string) error {
	owner, err := c.owner(agent)
	if err != nil {
		return err
	}
	c.mu.Lock()
	owner.closedIDs[id] = true
	pending := owner.pending[id]
	c.mu.Unlock()
	if pending != nil {
		// Creation reports its failure; close still owns any allocated process.
		<-pending.done
	}
	c.mu.Lock()
	terminal := owner.terminals[id]
	alloc := owner.allocations[id]
	c.mu.Unlock()
	switch {
	case terminal != nil:
		if err := terminal.Close(); err != nil {
			return err
		}
		c.mu.Lock()
		removeTerminal(owner, id)
		c.mu.Unlock()
	case alloc != nil:
		if err := alloc.cleanup.Close(); err != nil {
			return err
		}
		c.mu.Lock()
		delete(owner.allocations, id)
		c.mu.Unlock()
	default:
		return nil
	}
	c.changed(string(agent.ID()))
	return nil
}

func removeTerminal(owner *ownedSession, id WebTerminalID) {
	delete(owner.terminals, id)
	for i, other := range owner.order {
		if other == id && owner.allocations[id] == nil {
			owner.order = append(owner.order[:i:i], owner.order[i+1:]...)
			break
		}
	}
}

func (c *TerminalController) owner(agent coreagent.Agent) (*ownedSession, error) {
	c.mu.Lock()
	owner := c.owners[string(agent.ID())]
	if owner != nil {
		c.mu.Unlock()
		return owner, nil
	}
	lifetime, cancel := context.WithCancel(context.Background())
	owner = &ownedSession{lifetime: lifetime, cancel: cancel, closedIDs: map[WebTerminalID]bool{},
		terminals: map[WebTerminalID]*BrowserTerminal{}, pending: map[WebTerminalID]*pendingAllocation{}, allocations: map[WebTerminalID]*allocation{},
		agentPending: map[WebTerminalID]bool{}}
	c.owners[string(agent.ID())] = owner
	c.mu.Unlock()
	id := string(agent.ID())
	if _, err := agent.Ctx().EffectLabeled("terminal-controller.owner", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			if err := c.disposeOwner(id, owner); err != nil {
				c.ctx.Logger().Error("Session terminal cleanup failed", map[string]any{"error": err.Error()})
			}
		})}
	}); err != nil {
		return nil, err
	}
	return owner, nil
}

func (c *TerminalController) disposeOwner(id string, owner *ownedSession) error {
	c.mu.Lock()
	if owner.cleanup != nil {
		done := owner.cleanup
		c.mu.Unlock()
		<-done
		c.mu.Lock()
		err := owner.cleanupErr
		c.mu.Unlock()
		return err
	}
	owner.cancel()
	done := make(chan struct{})
	owner.cleanup = done
	var pendings []*pendingAllocation
	for _, p := range owner.pending {
		pendings = append(pendings, p)
	}
	c.mu.Unlock()
	for _, p := range pendings {
		<-p.done
	}
	c.mu.Lock()
	var terminals []*BrowserTerminal
	for _, t := range owner.terminals {
		terminals = append(terminals, t)
	}
	var allocations []*allocation
	for _, a := range owner.allocations {
		allocations = append(allocations, a)
	}
	c.mu.Unlock()
	var errs []error
	for _, t := range terminals {
		if err := t.Dispose(); err != nil {
			errs = append(errs, err)
		}
	}
	for _, a := range allocations {
		if err := a.cleanup.Dispose(); err != nil {
			errs = append(errs, err)
		}
	}
	c.mu.Lock()
	if len(errs) > 0 {
		owner.cleanupErr = errors.Join(append([]error{errors.New("Session terminal cleanup failed")}, errs...)...)
		owner.cleanup = nil
	} else {
		owner.terminals = map[WebTerminalID]*BrowserTerminal{}
		owner.allocations = map[WebTerminalID]*allocation{}
		owner.order = nil
		if c.owners[id] == owner {
			delete(c.owners, id)
		}
	}
	err := owner.cleanupErr
	c.mu.Unlock()
	close(done)
	if err == nil {
		c.changed(id)
	}
	return err
}

func (c *TerminalController) changed(sessionID string) {
	c.mu.Lock()
	var listeners []chan struct{}
	for listener := range c.rosters[sessionID] {
		listeners = append(listeners, listener)
	}
	c.mu.Unlock()
	for _, listener := range listeners {
		select {
		case listener <- struct{}{}:
		default:
		}
	}
}

// requireCapacity must be called with c.mu held.
func (c *TerminalController) requireCapacity(owner *ownedSession) error {
	ids := map[WebTerminalID]bool{}
	for id := range owner.terminals {
		ids[id] = true
	}
	for id := range owner.pending {
		ids[id] = true
	}
	for id := range owner.allocations {
		ids[id] = true
	}
	if len(ids) >= c.config.MaxTerminals {
		return gateway.NewRemoteError(CodeLimitReached, "Session terminal limit reached", map[string]any{"limit": c.config.MaxTerminals})
	}
	return nil
}

// allocate spawns and commits one terminal for a pending identity the
// caller published under the controller lock; the pending entry settles and
// is removed when allocation ends.
func (c *TerminalController) allocate(signal context.Context, agent coreagent.Agent, owner *ownedSession, id WebTerminalID, pending *pendingAllocation, prepare func(context.Context) (terminalLaunch, error)) (terminal *BrowserTerminal, err error) {
	defer func() {
		pending.terminal, pending.err = terminal, err
		c.mu.Lock()
		delete(owner.pending, id)
		c.mu.Unlock()
		close(pending.done)
	}()
	combined, stop := context.WithCancelCause(signal)
	defer stop(nil)
	go func() {
		select {
		case <-c.lifetime.Done():
			stop(context.Cause(c.lifetime))
		case <-owner.lifetime.Done():
			stop(context.Cause(owner.lifetime))
		case <-combined.Done():
		}
	}()
	terminal, err = c.spawn(combined, agent, owner, id, prepare)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	owner.terminals[id] = terminal
	delete(owner.allocations, id)
	owner.order = appendUnique(owner.order, id)
	c.mu.Unlock()
	terminal.monitor(c.config.retention(), func() {
		c.mu.Lock()
		owner.closedIDs[id] = true
		c.mu.Unlock()
	}, func() {
		c.mu.Lock()
		removeTerminal(owner, id)
		c.mu.Unlock()
		c.changed(string(agent.ID()))
	}, func(err error) {
		c.ctx.Logger().Error("Browser terminal cleanup failed", map[string]any{"error": err.Error()})
	})
	terminal.SetStateListener(func() { c.changed(string(agent.ID())) })
	c.changed(string(agent.ID()))
	c.mu.Lock()
	err = requireOpen(owner, id)
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return terminal, nil
}

func appendUnique(order []WebTerminalID, id WebTerminalID) []WebTerminalID {
	for _, other := range order {
		if other == id {
			return order
		}
	}
	return append(order, id)
}

// userLaunch prepares a user shell launch.
func (c *TerminalController) userLaunch(signal context.Context, agent coreagent.Agent, request TerminalCreateRequest) (terminalLaunch, error) {
	runtime, wd, err := c.execution(agent)
	if err != nil {
		return terminalLaunch{}, err
	}
	cwd, err := wd.Ensure(signal, agent)
	if err != nil {
		return terminalLaunch{}, err
	}
	var shell *TerminalShell
	if request.ShellPath == nil {
		resolved, err := resolveShell(signal, runtime, c.config.Shell)
		if err != nil {
			return terminalLaunch{}, err
		}
		shell = &resolved
	} else {
		shells, err := c.Shells(signal, agent)
		if err != nil {
			return terminalLaunch{}, err
		}
		for i := range shells {
			if shells[i].Path == *request.ShellPath {
				shell = &shells[i]
				break
			}
		}
	}
	if shell == nil {
		return terminalLaunch{}, errors.New("Selected shell is not available in this execution environment")
	}
	return terminalLaunch{
		argv: append([]string{shell.Path}, shell.Args...), env: map[string]string{"DSH_SESSION_ID": string(agent.ID())},
		info: WebTerminalInfo{ID: request.ID, Shell: *shell, Title: shell.Name, Cwd: cwd, Cols: int(request.Cols), Rows: int(request.Rows),
			State: "running", Origin: "user", Control: "user"},
	}, nil
}

// agentLaunch prepares an Agent shell launch: confined POSIX shells cannot
// write the person's history file and must not load it. Only
// workspace-write grants /tmp, so a read-only shell gets an empty HISTFILE
// and keeps no history file.
func (c *TerminalController) agentLaunch(signal context.Context, agent coreagent.Agent, id WebTerminalID, request AgentTerminalRequest) (terminalLaunch, error) {
	runtime, wd, err := c.execution(agent)
	if err != nil {
		return terminalLaunch{}, err
	}
	cwd := request.Cwd
	if cwd == "" {
		if cwd, err = wd.Ensure(signal, agent); err != nil {
			return terminalLaunch{}, err
		}
	}
	shell, err := c.agentShell(signal, agent, request.PreferredShells)
	if err != nil {
		return terminalLaunch{}, err
	}
	argv, err := c.confine(signal, agent, append([]string{shell.Path}, shell.Args...), request.Policy)
	if err != nil {
		return terminalLaunch{}, err
	}
	environment, err := runtime.TerminalEnvironment(signal)
	if err != nil {
		return terminalLaunch{}, err
	}
	historyFile := "/tmp/dsh-agent-history-" + id
	keepsHistory := environment.Platform == "posix" && request.Policy.Mode == sandbox.ModeWorkspaceWrite
	confined := environment.Platform == "posix" && request.Policy.Mode != sandbox.ModeDangerFullAccess
	env := map[string]string{}
	for key, value := range request.Env {
		env[key] = value
	}
	env["DSH_SESSION_ID"] = string(agent.ID())
	if confined {
		env["HISTFILE"] = ""
		if keepsHistory {
			env["HISTFILE"] = historyFile
		}
	}
	launch := terminalLaunch{argv: argv, env: env, info: WebTerminalInfo{ID: id, Shell: shell, Title: request.Title, Cwd: cwd,
		Cols: request.Cols, Rows: request.Rows, State: "running", Origin: "agent", Control: "agent", SandboxMode: request.Policy.Mode}}
	if keepsHistory {
		launch.release = func() { c.removeHistory(runtime, historyFile) }
	}
	return launch, nil
}

// removeHistory deletes a confined Agent shell's history file in its
// execution environment after the shell ends; a failure is logged because
// the file only holds the ended shell's own history.
func (c *TerminalController) removeHistory(runtime subprocess.Runtime, path string) {
	err := func() error {
		handle, err := runtime.Spawn(subprocess.SpawnSpec{
			Argv: []string{"rm", "-f", "--", path}, Cwd: "/",
			Stdio: subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore},
				Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 4096}), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 4096})},
			GraceMs: float64(c.config.DisposeGraceMs),
		})
		if err != nil {
			return err
		}
		outcome, err := handle.Done()
		if err != nil {
			return err
		}
		if outcome.ExitCode == nil || *outcome.ExitCode != 0 {
			ended := outcome.Signal
			if outcome.ExitCode != nil {
				ended = fmt.Sprint(*outcome.ExitCode)
			}
			return fmt.Errorf("rm ended with %s", ended)
		}
		return nil
	}()
	if err != nil {
		c.ctx.Logger().Warn("Agent terminal history cleanup failed", map[string]any{"path": path, "error": err.Error()})
	}
}

func (c *TerminalController) agentShell(signal context.Context, agent coreagent.Agent, preferred []string) (TerminalShell, error) {
	if len(preferred) > 0 {
		shells, err := c.Shells(signal, agent)
		if err != nil {
			return TerminalShell{}, err
		}
		for _, name := range preferred {
			if shell := findShell(shells, name); shell != nil {
				return *shell, nil
			}
		}
	}
	runtime, _, err := c.execution(agent)
	if err != nil {
		return TerminalShell{}, err
	}
	return resolveShell(signal, runtime, c.config.Shell)
}

func (c *TerminalController) confine(signal context.Context, agent coreagent.Agent, argv []string, policy sandbox.SandboxExecutionPolicy) ([]string, error) {
	if policy.Mode == sandbox.ModeDangerFullAccess {
		return argv, nil
	}
	provider, ok := agent.Ctx().Get(sandbox.Key)
	if !ok || provider == nil {
		return nil, fmt.Errorf(`Agent terminals in sandbox mode "%s" require a sandbox provider in the execution environment`, policy.Mode)
	}
	confined, err := provider.Confine(signal, argv, policy)
	if err != nil {
		return nil, err
	}
	return confined.Argv, nil
}

func (c *TerminalController) spawn(signal context.Context, agent coreagent.Agent, owner *ownedSession, id WebTerminalID, prepare func(context.Context) (terminalLaunch, error)) (*BrowserTerminal, error) {
	launch, err := prepare(signal)
	if err != nil {
		return nil, err
	}
	runtime, _, err := c.execution(agent)
	if err != nil {
		return nil, err
	}
	info := launch.info
	handle, err := runtime.SpawnTerminal(subprocess.TerminalSpawnSpec{
		Argv: launch.argv, Cwd: info.Cwd, Cols: info.Cols, Rows: info.Rows, TerminalType: "xterm-256color", Env: launch.env,
		ShellActivity: true, GraceMs: float64(c.config.DisposeGraceMs), Signal: signal,
	})
	if err != nil {
		return nil, err
	}
	release := launch.release
	if release == nil {
		release = func() {}
	}
	if cause := context.Cause(signal); cause != nil {
		cleanup := newTerminalRetention(c.config.retention(), handle.InspectActivity, func() error {
			c.mu.Lock()
			owner.closedIDs[id] = true
			c.mu.Unlock()
			if err := handle.Terminate(); err != nil {
				return err
			}
			release()
			c.mu.Lock()
			delete(owner.allocations, id)
			c.mu.Unlock()
			c.changed(string(agent.ID()))
			return nil
		}, func(err error) {
			c.ctx.Logger().Error("Browser terminal allocation cleanup failed", map[string]any{"error": err.Error()})
		})
		message := cause.Error()
		failed := info
		failed.State, failed.Error = "failed", &message
		c.mu.Lock()
		owner.allocations[id] = &allocation{info: failed, cleanup: cleanup}
		owner.order = appendUnique(owner.order, id)
		c.mu.Unlock()
		c.changed(string(agent.ID()))
		if err := cleanup.Close(); err != nil {
			return nil, errors.Join(errors.New("Terminal allocation cleanup failed"), cause, err)
		}
		return nil, cause
	}
	return newBrowserTerminal(handle, info, c.config.Scrollback, c.config.MaxBufferedBytes, release), nil
}

func (c *TerminalController) terminal(agent coreagent.Agent, id string) (*BrowserTerminal, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	owner := c.owners[string(agent.ID())]
	var terminal *BrowserTerminal
	if owner != nil {
		terminal = owner.terminals[id]
	}
	if terminal == nil {
		return nil, gateway.NewRemoteError(CodeUnavailable, "Terminal no longer exists in this Session", map[string]any{})
	}
	if err := requireOpen(owner, id); err != nil {
		return nil, err
	}
	return terminal, nil
}

// requireOpen must be called with the controller lock held.
func requireOpen(owner *ownedSession, id WebTerminalID) error {
	if owner.closedIDs[id] {
		return gateway.NewRemoteError(CodeUnavailable, "Terminal was closed in this Session", map[string]any{})
	}
	return nil
}

func (c *TerminalController) dimensions(cols, rows float64) error {
	if !isSafeInteger(cols) || cols < 2 || cols > float64(c.config.MaxCols) || !isSafeInteger(rows) || rows < 1 || rows > float64(c.config.MaxRows) {
		return errors.New("Terminal dimensions exceed the configured limits")
	}
	return nil
}
