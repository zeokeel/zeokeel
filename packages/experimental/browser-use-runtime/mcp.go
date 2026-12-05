// Port of DSH packages/experimental/browser-use-runtime/src/mcp.ts:
// Session-owned MCP browser processes and provider catalog activation.
//
// The contract is the one DSH states: one MCP process per live Session mounted
// in that Session's scope, `attach` reserved for one Session at a time, tool
// calls serialized per Session and refused for any other Session, and the
// browser prompt section withdrawn while an activation is blocked. Which
// executable runs is the provider's business (`internal/browsermcp` in this
// port), so a Node-packaged upstream server and the built-in Go server are
// interchangeable behind this same contract.

package browseruseruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	browseruse "github.com/zeokeel/zeokeel/packages/browser-use/browser-use"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	mcpclient "github.com/zeokeel/zeokeel/packages/mcp/mcp-client"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Browser mode discriminants.
const (
	ModeLaunch = "launch"
	ModeAttach = "attach"
)

// BrowserMcpConfig is the fixed launch or attachment choice for one MCP
// browser provider. DSH models it as the union
// `BrowserMcpLaunchConfig | BrowserMcpAttachConfig`; Go keeps one struct
// discriminated by Mode, and ConfigSchema below refuses the fields the other
// branch does not declare (the union is the same).
type BrowserMcpConfig struct {
	// Mode launches a new isolated Chromium browser for each live Session, or
	// attaches to an externally owned browser.
	Mode string `json:"mode"`
	// Headless hides the launched Chromium window; defaults to true.
	Headless bool `json:"headless"`
	// ExecutablePath is the Chromium executable; empty uses the upstream
	// server's installation discovery.
	ExecutablePath string `json:"executablePath,omitempty"`
	// Endpoint is the HTTP(S) debugging URL or WS(S) browser debugging
	// endpoint of the attached browser.
	Endpoint string `json:"endpoint,omitempty"`
	// ToolCallTimeoutMs overrides the per-call budget; nil keeps the MCP
	// client default.
	ToolCallTimeoutMs *float64 `json:"toolCallTimeoutMs,omitempty"`
}

// HeadlessDefault is DSH's `Schema.boolean().default(true)`.
const HeadlessDefault = true

// MinimalToolCallTimeoutMs is DSH's `Schema.number().min(1)`.
const MinimalToolCallTimeoutMs = 1

// endpointPattern is DSH's attach
// `Schema.string().pattern(/^https?:\/\/[^\s/]+|^wss?:\/\/[^\s/]+/u)`.
var endpointPattern = regexp.MustCompile(`^https?://[^\s/]+|^wss?://[^\s/]+`)

// whitespacePattern is DSH's `/\s/u` test in validateBrowserMcpConfig.
var whitespacePattern = regexp.MustCompile(`\s`)

// LaunchSchema is the `launch` branch.
var LaunchSchema = schemastery.Object(
	schemastery.Field("mode", schemastery.Const(ModeLaunch).Required()),
	schemastery.Field("headless", schemastery.Boolean().Default(HeadlessDefault)),
	schemastery.Field("executablePath", schemastery.String().Pattern(`\S`)),
	schemastery.Field("toolCallTimeoutMs", schemastery.Number().Min(MinimalToolCallTimeoutMs)),
)

// AttachSchema is the `attach` branch.
var AttachSchema = schemastery.Object(
	schemastery.Field("mode", schemastery.Const(ModeAttach).Required()),
	schemastery.Field("endpoint", schemastery.String().Pattern(endpointPattern.String()).Required()),
	schemastery.Field("toolCallTimeoutMs", schemastery.Number().Min(MinimalToolCallTimeoutMs)),
)

// ConfigSchema validates the browser mode before the provider reserves
// browser use (DSH `BrowserMcpConfig`).
var ConfigSchema = schemastery.Union(LaunchSchema, AttachSchema)

// ParseBrowserMcpConfig validates a configuration value and fills the
// defaults (DSH `BrowserMcpConfig(value)`).
func ParseBrowserMcpConfig(value any) (BrowserMcpConfig, error) {
	return schemastery.Parse[BrowserMcpConfig](ConfigSchema, value)
}

// ErrInvalidEndpoint is DSH's attach-endpoint diagnostic.
var ErrInvalidEndpoint = errors.New("browser endpoint")

// ValidateBrowserMcpConfig rejects an invalid debugging endpoint before
// acquiring provider or browser resources.
func ValidateBrowserMcpConfig(config BrowserMcpConfig) error {
	if config.Mode != ModeAttach {
		return nil
	}
	if !isValidBrowserEndpoint(config.Endpoint) {
		return fmt.Errorf("%s must be a valid HTTP(S) or WS(S) URL without whitespace", ErrInvalidEndpoint.Error())
	}
	return nil
}

// isValidBrowserEndpoint is DSH's `new URL()` + protocol + whitespace check.
func isValidBrowserEndpoint(endpoint string) bool {
	if whitespacePattern.MatchString(endpoint) {
		return false
	}
	lower := strings.ToLower(endpoint)
	switch {
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"),
		strings.HasPrefix(lower, "ws://"), strings.HasPrefix(lower, "wss://"):
	default:
		return false
	}
	rest := endpoint[strings.Index(endpoint, "//")+2:]
	authority := rest
	if index := strings.IndexAny(rest, "/?#"); index >= 0 {
		authority = rest[:index]
	}
	if authority == "" {
		return false
	}
	host := authority
	if at := strings.LastIndex(host, "@"); at >= 0 {
		host = host[at+1:]
	}
	if colon := strings.LastIndex(host, ":"); colon >= 0 {
		if port := host[colon+1:]; port != "" {
			if _, err := strconv.ParseUint(port, 10, 16); err != nil {
				return false
			}
		}
		host = host[:colon]
	}
	return host != ""
}

// SessionMcpOptions are the provider-owned connection options for one live
// Session.
type SessionMcpOptions struct {
	// Name is the provider identity and MCP tool namespace.
	Name string
	// Exclusive makes another live Session wait for the attached browser to be
	// released.
	Exclusive bool
	// Command is the executable used to start the installed MCP server.
	Command string
	// Args are passed directly without a shell.
	Args []string
	// Env is merged into the MCP client's scrubbed child environment.
	Env map[string]string
	// ToolCallTimeoutMs overrides the per-call timeout; nil keeps the MCP
	// client default.
	ToolCallTimeoutMs *float64
}

// clientState is one Agent's activation status and, while it owns the browser,
// its mask scope and MCP client.
type clientState struct {
	status string // "ready" | "blocked"
	mask   *scope.Scope
	// client is the Agent's own MCP client, which records the browser tools it
	// registered; nil while blocked.
	client mcpclient.McpConnectionStatusHandle
}

// sessionClient is the provider resource of one live Session.
type sessionClient struct {
	scope  *scope.Scope
	client mcpclient.McpConnectionStatusHandle
}

// inject names the services the DSH rows declare.
var inject = []string{"browserUse", "agents", "tools", "systemPrompt", "workingDirectory"}

// InjectNames lists the services MountSessionMcp reads (the DSH providers'
// `inject`), so a provider row declares the same list.
func InjectNames() []string { return append([]string(nil), inject...) }

// browserMount is one provider's mounted installation; it owns the mutable
// state of the Session activations.
type browserMount struct {
	ctx              cordis.Context
	options          SessionMcpOptions
	tools            *tools.ToolsService
	workingDirectory *workingdirectory.WorkingDirectoryService
	toolPrefix       string
	resourceTools    map[string]bool
	resources        *SessionResources[sessionClient]

	mu              sync.Mutex
	clients         map[coreagent.Agent]*clientState
	stopping        bool
	refreshingMasks bool
}

// MountSessionMcp awaits one MCP client during each future Agent's creation.
// A busy attachment leaves that activation without browser tools; its other
// turns continue. Calls are serialized per Session; unload closes every server
// before releasing the registration.
func MountSessionMcp(ctx cordis.Context, options SessionMcpOptions) error {
	workingDirectory, ok := cordis.Get(ctx, workingdirectory.Key)
	if !ok {
		return errors.New(options.Name + ": browser MCP requires a working-directory provider")
	}
	toolsService, hasTools := cordis.Get(ctx, tools.Key)
	if !hasTools {
		return errors.New(options.Name + ": browser MCP requires a tool registry")
	}
	mount := &browserMount{
		ctx:              ctx,
		options:          options,
		tools:            toolsService,
		workingDirectory: workingDirectory,
		toolPrefix:       "mcp__" + options.Name + "__",
		resourceTools: map[string]bool{
			"list_mcp_resources":          true,
			"list_mcp_resource_templates": true,
			"read_mcp_resource":           true,
		},
		clients: map[coreagent.Agent]*clientState{},
	}

	// The provider's own lifetime: the browserUse reservation, the resource
	// layer, and their teardown ordering (registration first, then closing
	// every server, then releasing the reservation).
	_, err := ctx.EffectAsyncLabeled(options.Name+".sessions", func() cordis.AsyncEffect {
		registration := func(context.Context) error { return nil }
		if registry, hasRegistry := cordis.Get(ctx, browseruse.Key); hasRegistry {
			if dispose, registerErr := registry.Register(ctx, browseruse.NewBrowserUseProviderName(options.Name)); registerErr != nil {
				return cordis.AsyncEffect{func(context.Context) error { return registerErr }}
			} else {
				registration = func(context.Context) error { dispose(); return nil }
			}
		}
		mount.resources = NewSessionResources(ctx, SessionResourceOptions[sessionClient]{
			Label:     options.Name,
			Exclusive: options.Exclusive,
			Open:      mount.openSessionClient,
		})
		return cordis.AsyncEffect{func(cleanupCtx context.Context) error {
			mount.mu.Lock()
			mount.stopping = true
			mount.mu.Unlock()
			disposeErr := mount.resources.Dispose(cleanupCtx)
			mount.mu.Lock()
			mount.clients = map[coreagent.Agent]*clientState{}
			mount.mu.Unlock()
			if err := registration(cleanupCtx); err != nil && disposeErr == nil {
				disposeErr = err
			}
			return disposeErr
		}}
	})
	if err != nil {
		return err
	}

	// Each future Agent's client is awaited during its creation, before the
	// Agent's own `agent/created` listeners (DSH `{ prepend: true }`).
	if _, err := mount.onCreated(); err != nil {
		return err
	}
	if _, err := tools.OnChange(ctx, mount.refreshBlockedMasks); err != nil {
		return err
	}
	if _, err := tools.OnExecute(ctx, mount.wrapBrowserCall); err != nil {
		return err
	}
	// A blocked activation loses the browser prompt section but keeps every
	// other MCP section.
	if _, err := systemprompt.OnAssemble(ctx, mount.assemblePrompt); err != nil {
		return err
	}
	return nil
}

// onCreated registers the Agent-creation listener ahead of later listeners.
func (m *browserMount) onCreated() (*cordis.Disposer, error) {
	return m.ctx.OnAsyncWith(coreagent.EventCreated, true, true, func(c context.Context, args []cordis.Value) cordis.EventResult {
		payload := createdPayload(m.ctx, args)
		if payload.Agent == nil {
			return cordis.Continue()
		}
		if err := m.admitActivation(c, payload.Agent); err != nil {
			return cordis.Bail(err)
		}
		return cordis.Continue()
	})
}

// createdPayload unwraps one `agent/created` dispatch for a listener owned by
// ctx (DSH's scope carrier + payload admission).
func createdPayload(ctx cordis.Context, args []cordis.Value) coreagent.CreatedPayload {
	if len(args) > 0 {
		if carrier, isCarrier := args[0].(*scope.Scoped); isCarrier {
			if carrier != nil && !carrier.Filter(ctx) {
				return coreagent.CreatedPayload{}
			}
			args = args[1:]
		}
	}
	if len(args) == 0 {
		return coreagent.CreatedPayload{}
	}
	payload, _ := args[0].(coreagent.CreatedPayload)
	return payload
}

// admitActivation acquires this Agent's browser or records it as blocked.
func (m *browserMount) admitActivation(c context.Context, a coreagent.Agent) error {
	status := "ready"
	if !m.resources.Available(a) {
		status = "blocked"
	}
	// The mask and the client registration belong to the activation: both end
	// with the Agent.
	if _, err := a.Ctx().EffectAsyncLabeled(m.options.Name+".activation", func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(context.Context) error {
			m.mu.Lock()
			state := m.clients[a]
			delete(m.clients, a)
			m.mu.Unlock()
			if state != nil && state.mask != nil {
				return state.mask.Dispose()
			}
			return nil
		}}
	}); err != nil {
		return err
	}
	if status == "blocked" {
		m.mu.Lock()
		m.clients[a] = &clientState{status: "blocked"}
		m.mu.Unlock()
		m.refreshBlockedMasks()
		return nil
	}
	resource, err := m.resources.Get(c, a)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.clients[a] = &clientState{status: "ready", client: resource.client}
	m.mu.Unlock()
	return nil
}

// rootEntries lists the entries an Agent's root offers; without a selected
// root it offers none.
func (m *browserMount) rootEntries(a coreagent.Agent) []*tools.ToolDefinition {
	listed, err := m.tools.GetAll(a)
	if err != nil {
		var unavailable *tools.ToolRegistryUnavailableError
		if errors.As(err, &unavailable) {
			return nil
		}
		return nil
	}
	return listed
}

// refreshBlockedMasks denies every inherited browser tool to a blocked
// activation's scope.
func (m *browserMount) refreshBlockedMasks() {
	m.mu.Lock()
	if m.stopping || m.refreshingMasks {
		m.mu.Unlock()
		return
	}
	m.refreshingMasks = true
	pending := make([]coreagent.Agent, 0, len(m.clients))
	for a, state := range m.clients {
		if state.status == "blocked" {
			pending = append(pending, a)
		}
	}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.refreshingMasks = false
		m.mu.Unlock()
	}()
	for _, a := range pending {
		inherited := []string{}
		for _, tool := range m.rootEntries(a) {
			if strings.HasPrefix(tool.Name, m.toolPrefix) {
				inherited = append(inherited, tool.Name)
			}
		}
		if len(inherited) == 0 {
			continue
		}
		m.mu.Lock()
		state := m.clients[a]
		if state == nil || state.status != "blocked" {
			m.mu.Unlock()
			continue
		}
		mask := state.mask
		m.mu.Unlock()
		if mask == nil {
			minted, err := scope.CreateScope(m.ctx, a, nil)
			if err != nil {
				continue
			}
			m.mu.Lock()
			if state = m.clients[a]; state != nil && state.status == "blocked" && state.mask == nil {
				state.mask = minted
			}
			m.mu.Unlock()
			mask = minted
		}
		if _, err := m.tools.Restrict(mask.Ctx, tools.ToolRestriction{Deny: inherited}); err != nil {
			continue
		}
	}
}

// wrapBrowserCall serializes one Session's browser work and refuses tools
// that belong to another Session.
func (m *browserMount) wrapBrowserCall(c context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
	ownResource := m.resourceTools[exec.Name] && serverArgument(exec.Arguments) == m.options.Name
	if !strings.HasPrefix(exec.Name, m.toolPrefix) && !ownResource {
		return next()
	}
	a := exec.Agent
	if a == nil {
		return tools.ToolExecutionResult{}, tools.NewToolContextUnavailableError(m.options.Name+": browser tools require a calling Agent", nil)
	}
	m.mu.Lock()
	state := m.clients[a]
	m.mu.Unlock()
	if state == nil || state.status != "ready" {
		return tools.ToolExecutionResult{}, NewBrowserSessionError(m.options.Name+": browser tool belongs to another Session", CodeBrowserForeignSession, nil)
	}
	value, err := m.resources.Run(exec.Signal, a, func(_ sessionClient, combined context.Context) (any, error) {
		original := exec.Signal
		exec.Signal = combined
		defer func() { exec.Signal = original }()
		return next()
	})
	if err != nil {
		return tools.ToolExecutionResult{}, err
	}
	result, _ := value.(tools.ToolExecutionResult)
	return result, nil
}

// assemblePrompt withdraws the browser prompt section from a blocked
// activation.
func (m *browserMount) assemblePrompt(c context.Context, assembly *systemprompt.PromptPresentation, actx *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
	nextAssembly, err := next()
	if err != nil {
		return nextAssembly, err
	}
	a, ok := coreagent.AssemblyAgent(actx)
	if !ok || a == nil || nextAssembly == nil {
		return nextAssembly, nil
	}
	m.mu.Lock()
	state := m.clients[a]
	m.mu.Unlock()
	if state != nil && state.status == "ready" {
		return nextAssembly, nil
	}
	filtered := make([]systemprompt.AssembledSection, 0, len(nextAssembly.Sections))
	for _, section := range nextAssembly.Sections {
		if section.Name == "mcp:"+m.options.Name {
			continue
		}
		filtered = append(filtered, section)
	}
	clone := *nextAssembly
	clone.Sections = filtered
	return &clone, nil
}

// openSessionClient mounts one Agent's MCP client in that Agent's scope.
func (m *browserMount) openSessionClient(c context.Context, a coreagent.Agent) (*OwnedSessionResource[sessionClient], error) {
	minted, err := scope.CreateScope(m.ctx, a, nil)
	if err != nil {
		return nil, err
	}
	// A descendant Agent runs only the browser tools its own client registered,
	// never this Session's browser.
	if _, err := tools.OnExecute(minted.Ctx, func(inner context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		if !strings.HasPrefix(exec.Name, m.toolPrefix) || exec.Agent == a {
			return next()
		}
		// A call that resolved no definition runs no browser tool; dispatch
		// fails it as an unknown tool.
		if exec.Definition == nil {
			return next()
		}
		var own mcpclient.McpConnectionStatusHandle
		if caller := exec.Agent; caller != nil {
			m.mu.Lock()
			if state := m.clients[caller]; state != nil {
				own = state.client
			}
			m.mu.Unlock()
		}
		if own != nil && own.Registers(exec.Definition) {
			return next()
		}
		return tools.ToolExecutionResult{}, NewBrowserSessionError(m.options.Name+": browser tool belongs to another Session", CodeBrowserForeignSession, nil)
	}); err != nil {
		_ = minted.Dispose()
		return nil, err
	}
	cwd, err := m.workingDirectory.Ensure(c, a)
	if err != nil {
		_ = minted.Dispose()
		return nil, err
	}
	config := mcpclient.Config{
		Transport:          mcpclient.TransportStdio,
		ServerName:         m.options.Name,
		Command:            m.options.Command,
		Args:               m.options.Args,
		Env:                m.options.Env,
		Cwd:                cwd,
		ToolCallTimeoutMs:  mcpclient.DefaultToolCallTimeoutMs,
		CloseTimeoutMs:     mcpclient.DefaultCloseTimeoutMs,
		FailOnStartupError: true,
		Reconnect:          &mcpclient.ReconnectConfig{Enabled: booleanPointer(false)},
	}
	if m.options.ToolCallTimeoutMs != nil {
		config.ToolCallTimeoutMs = *m.options.ToolCallTimeoutMs
	}
	host := mcpclient.NewMcpClientHost(minted.Ctx.Isolate("mcpClientHost"))
	instance := host.Mount(config)
	client, err := instance.Ready()
	if err != nil {
		_ = minted.Dispose()
		return nil, err
	}
	if cause := context.Cause(c); cause != nil {
		_ = minted.Dispose()
		return nil, cancellationError(cause)
	}
	// The acquisition's cancellation disposes the scope, so a canceled caller
	// never leaves a mounted server behind.
	stop := context.AfterFunc(c, func() { _ = minted.Dispose() })
	return &OwnedSessionResource[sessionClient]{
		Value: sessionClient{scope: minted, client: client},
		Close: func(context.Context) error {
			stop()
			m.mu.Lock()
			delete(m.clients, a)
			m.mu.Unlock()
			return minted.Dispose()
		},
	}, nil
}

// serverArgument reads the `server` argument of an MCP resource tool call.
func serverArgument(arguments []byte) string {
	if len(arguments) == 0 {
		return ""
	}
	var parsed map[string]any
	if err := json.Unmarshal(arguments, &parsed); err != nil {
		return ""
	}
	name, _ := parsed["server"].(string)
	return name
}

// booleanPointer is a helper for optional DSH configuration fields.
func booleanPointer(value bool) *bool { return &value }
