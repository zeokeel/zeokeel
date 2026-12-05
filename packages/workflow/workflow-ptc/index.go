// Port of DSH packages/workflow/workflow-ptc/src/index.ts.
//
// Workflow orchestration through the shared sandboxed Node PTC executor. The
// VM supplies script helpers; the process applies the calling Session's file
// policy.

package workflowptc

import (
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/packages/util/values"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name (DSH `workflow-ptc`).
const Name = "workflow-ptc"

// Config is the plugin config (all optional).
type Config struct {
	// Provider is the `ctx.subagents` provider children run on (default
	// `spawn`).
	Provider string `json:"provider"`
	// MaxConcurrentAgents is the concurrent `agent()` ceiling; 0 auto-resolves
	// to min(16, max(1, cores-2)).
	MaxConcurrentAgents int `json:"maxConcurrentAgents"`
	// MaxTotalAgents is the total `agent()` calls one run may start.
	MaxTotalAgents int `json:"maxTotalAgents"`
	// MaxItemsPerCall is the items one `parallel()`/`pipeline()` call accepts.
	MaxItemsPerCall int `json:"maxItemsPerCall"`
	// SyncTimeoutMs is the VM timeout for the script's initial synchronous
	// slice.
	SyncTimeoutMs int `json:"syncTimeoutMs"`
}

// ConfigSchema is DSH `PtcWorkflowEngine.Config`.
var ConfigSchema = z.Object(
	z.Field("provider", z.String().Default("spawn")),
	z.Field("maxConcurrentAgents", z.Natural().Default(0)),
	z.Field("maxTotalAgents", z.Natural().Min(1).Default(1000)),
	z.Field("maxItemsPerCall", z.Natural().Min(1).Default(4096)),
	z.Field("syncTimeoutMs", z.Natural().Min(1).Default(5000)),
)

// metaStatement matches a body that still carries the meta header.
var metaStatement = regexp.MustCompile(`^\s*export\s+const\s+meta\b`)

// maxSafeInteger is JavaScript's Number.MAX_SAFE_INTEGER.
const maxSafeInteger = int64(1)<<53 - 1

// Plugin is the Loader row `@deepseek-ai/dsh-workflow-ptc` (DSH default export
// PtcWorkflowEngine).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `static inject = ['subagents', 'ptcRuntime', 'sandboxPolicy',
// 'workingDirectory']`.
func (*Plugin) Inject() []string {
	return []string{subagent.ServiceName, ptcruntime.ServiceName, sandboxpolicy.ServiceName,
		workingdirectory.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate validates the runtime language and provides `workflowEngine`.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := z.Decode(value, &config); err != nil {
		return err
	}
	if config.Provider == "" {
		config.Provider = "spawn"
	}
	if config.MaxTotalAgents == 0 {
		config.MaxTotalAgents = 1000
	}
	if config.MaxItemsPerCall == 0 {
		config.MaxItemsPerCall = 4096
	}
	if config.SyncTimeoutMs == 0 {
		config.SyncTimeoutMs = 5000
	}
	runtimeService, ok := cordis.Get(ctx, ptcruntime.Key)
	if !ok || runtimeService == nil {
		return fmt.Errorf("workflow-ptc: the ptcRuntime service is unavailable")
	}
	if runtimeService.Language() != "typescript" {
		return fmt.Errorf("workflow-ptc requires the Node TypeScript PTC runtime")
	}
	engine := &Engine{ctx: ctx, config: config, runtime: runtimeService}
	if err := engine.bind(); err != nil {
		return err
	}
	_, err := workflow.Provide(ctx, engine)
	return err
}

// Engine is the PTC-backed workflow engine.
type Engine struct {
	ctx     cordis.Context
	config  Config
	runtime ptcruntime.PtcRuntime

	mu      sync.Mutex
	subs    *subagent.Runtime
	policy  *sandboxpolicy.SandboxPolicyService
	workdir *workingdirectory.WorkingDirectoryService
}

// bind captures the services one run needs.
func (e *Engine) bind() error {
	subs, ok := cordis.Get(e.ctx, subagent.Key)
	if !ok || subs == nil {
		return fmt.Errorf("workflow-ptc: the subagents service is unavailable")
	}
	policy, ok := cordis.Get(e.ctx, sandboxpolicy.Key)
	if !ok || policy == nil {
		return fmt.Errorf("workflow-ptc: the sandboxPolicy service is unavailable")
	}
	workdir, ok := cordis.Get(e.ctx, workingdirectory.Key)
	if !ok || workdir == nil {
		return fmt.Errorf("workflow-ptc: the workingDirectory service is unavailable")
	}
	e.mu.Lock()
	e.subs, e.policy, e.workdir = subs, policy, workdir
	e.mu.Unlock()
	return nil
}

// Start validates and executes a workflow script in a sandboxed Node process.
func (e *Engine) Start(request workflow.WorkflowStartRequest) (workflow.WorkflowRun, error) {
	metaData, err := metaDataOf(request.Meta)
	if err != nil {
		return nil, workflow.NewWorkflowError("invalid meta: meta must be an object", workflow.META_INVALID, err)
	}
	meta, err := ValidateMeta(metaData)
	if err != nil {
		return nil, err
	}
	if err := e.assertBodyParses(request.Script, meta.Name); err != nil {
		return nil, err
	}
	provider, err := e.resolveSubagentProvider(request.SubagentProvider)
	if err != nil {
		return nil, err
	}
	maxTotalAgents, err := resolveMaxTotalAgents(request.MaxTotalAgents, e.config.MaxTotalAgents)
	if err != nil {
		return nil, err
	}
	id := crypto.RandomUUID()
	info := workflow.WorkflowRunInfo{ID: id, Meta: meta}
	concurrency := e.config.MaxConcurrentAgents
	if concurrency == 0 {
		concurrency = min(16, max(1, runtime.NumCPU()-2))
	}
	limits := WorkerLimits{
		MaxConcurrentAgents: concurrency,
		MaxTotalAgents:      maxTotalAgents,
		MaxItemsPerCall:     e.config.MaxItemsPerCall,
		SyncTimeoutMs:       e.config.SyncTimeoutMs,
	}
	init := WorkerInit{Meta: meta, Body: request.Script, Limits: limits}
	if request.Args != nil {
		// DSH snapshots `args` at start with `structuredClone`, so a caller
		// mutating its object after `start()` cannot change what the script
		// runs with (and the script's own mutations stay inside the guest).
		// Lossless JSON is the seam's value domain; a value outside it is kept
		// as-is so `begin` reports DSH's lossless-JSON failure instead.
		init.Args = request.Args
		if snapshot, ok := values.SnapshotJsonValue(request.Args); ok {
			init.Args = snapshot
		}
		init.HasArgs = true
	}
	policy, err := e.policy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: request.Parent.Session()})
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	subs, workdir := e.subs, e.workdir
	e.mu.Unlock()
	observer := ExecutionObserver{
		Phase: func(title string) { workflow.EmitWorkflowEvent(e.ctx, workflow.EventPhase, info, title) },
		Log:   func(message string) { workflow.EmitWorkflowEvent(e.ctx, workflow.EventLog, info, message) },
		AgentStart: func(agentInfo workflow.WorkflowAgentInfo) {
			workflow.EmitWorkflowEvent(e.ctx, workflow.EventAgentStart, info, agentInfo)
		},
		AgentEnd: func(end workflow.WorkflowAgentEndInfo) {
			workflow.EmitWorkflowEvent(e.ctx, workflow.EventAgentEnd, info, end)
		},
	}
	r := newRun(e.ctx, subs, workdir, e.runtime, id, meta, request.Parent, init, provider, policy,
		observer, request.Signal)
	workflow.EmitWorkflowEvent(e.ctx, workflow.EventStart, info)
	// `workflow/end` fires as the (never-failing) result settles, with the
	// outcome DATA only — the value stays with the run's holder.
	go func() {
		settled := r.Result()
		workflow.EmitWorkflowEvent(e.ctx, workflow.EventEnd, info, workflow.WorkflowResultInfo{
			StopReason: settled.StopReason, Error: settled.Error, ErrorCode: settled.ErrorCode,
			AgentsStarted: settled.AgentsStarted,
		})
	}()
	return r, nil
}

// wrappedScript is the async wrapper DSH compiles the body inside.
func wrappedScript(body string) string {
	return "(async () => {\n" + body + "\n})()"
}

// assertBodyParses rejects an unparseable body synchronously, before a run is
// published.
//
// DSH compiles the wrapped body in the host process with `new vm.Script`
// (same wrapper, `filename: workflow:<name>`, `lineOffset: -1`). The Go host
// has no JavaScript parser, so the identical compilation runs on the user's
// Node through the runtime's optional `ptcruntime.ScriptSyntaxChecker`
// capability (D9); the engine therefore needs a runtime whose substrate can
// parse, which the Node PTC runtime is. Without that capability — or without a
// usable Node — the guest's own compile still reports the failure as a
// `SCRIPT_PARSE` error result. See PARITY.md.
func (e *Engine) assertBodyParses(body, name string) error {
	if metaStatement.MatchString(body) {
		return workflow.NewWorkflowError(
			"workflow meta rides the `meta` request field, not the script: remove the `export const meta = {...}` statement from the body",
			workflow.SCRIPT_PARSE, nil)
	}
	checker, ok := e.runtime.(ptcruntime.ScriptSyntaxChecker)
	if !ok {
		return nil
	}
	parseError, err := checker.CheckScriptSyntax(wrappedScript(body), "workflow:"+name)
	if err != nil {
		// The user's Node is unavailable (D9): the run reports the
		// runtime-unavailable path instead of a parse verdict.
		return nil
	}
	if parseError == nil {
		return nil
	}
	return workflow.NewWorkflowError(
		"workflow script does not parse: "+parseError.Text,
		workflow.SCRIPT_PARSE, syntaxCause(parseError))
}

// syntaxCause builds the chained cause DSH passes as `{ cause: error }`: the
// engine's own error class name and message. Go cannot carry a live JavaScript
// SyntaxError (no code frame, no JavaScript stack), so the message text is the
// contract.
func syntaxCause(parseError *ptcruntime.ScriptParseError) error {
	name := parseError.Name
	if name == "" {
		name = "Error"
	}
	message := parseError.Message
	if message == "" {
		message = parseError.Text
	}
	return dsherror.Named(name, message, "", nil)
}

// resolveSubagentProvider resolves one run's provider route.
func (e *Engine) resolveSubagentProvider(override string) (string, error) {
	provider := override
	if provider == "" {
		provider = e.config.Provider
	}
	if provider == "" || provider != trimSpace(provider) {
		return "", workflow.NewWorkflowError("workflow subagentProvider must be a non-empty normalized string", workflow.INVALID_ARGUMENT, nil)
	}
	e.mu.Lock()
	subs := e.subs
	e.mu.Unlock()
	if subs == nil {
		return "", workflow.NewWorkflowError(`no subagent provider registered for "`+provider+`"`, workflow.AGENT_START, nil)
	}
	if _, ok := subs.GetProvider(provider); !ok {
		return "", workflow.NewWorkflowError(`no subagent provider registered for "`+provider+`"`, workflow.AGENT_START, nil)
	}
	return provider, nil
}

// resolveMaxTotalAgents resolves one run's total-child cap.
func resolveMaxTotalAgents(requested *int, ceiling int) (int, error) {
	if requested == nil {
		return ceiling, nil
	}
	value := int64(*requested)
	if value < 1 || value > maxSafeInteger {
		return 0, workflow.NewWorkflowError("workflow maxTotalAgents must be a positive safe integer", workflow.INVALID_ARGUMENT, nil)
	}
	if int(value) > ceiling {
		return 0, workflow.NewWorkflowError(
			"workflow maxTotalAgents "+strconv.FormatInt(value, 10)+" exceeds the engine ceiling "+strconv.Itoa(ceiling),
			workflow.INVALID_ARGUMENT, nil)
	}
	return int(value), nil
}

// trimSpace trims JavaScript `String.prototype.trim` whitespace.
func trimSpace(value string) string {
	start, end := 0, len(value)
	for start < end && isJSWhitespace(value[start]) {
		start++
	}
	for end > start && isJSWhitespace(value[end-1]) {
		end--
	}
	return value[start:end]
}

// isJSWhitespace reports one JS WhiteSpace/LineTerminator byte.
func isJSWhitespace(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	}
	return false
}
