// Port of DSH packages/experimental/cua-mcp/src/server.ts.
//
// One MCP connection projected onto one DSH Agent that runs Computer Use
// programs.

package cuamcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

// CuaMcpServerOptions are the connection policy and lifetime.
type CuaMcpServerOptions struct {
	// Consent says who decides application and pointer consent for the
	// connection's Agent.
	Consent ConsentMode
	// Cwd is the absolute working directory recorded on the connection's
	// Session.
	Cwd string
	// Signal is the server lifetime; its end cancels every in-flight program
	// before disposal.
	Signal context.Context
}

// CuaMcpServer is the protocol server, the Agent it serves, and the disposer
// that releases both.
type CuaMcpServer struct {
	// Server is the low-level protocol server, not yet connected to a
	// transport.
	Server *Server
	// Agent is the connection's Agent: owner of the program environment,
	// native connection, and session grants.
	Agent coreagent.Agent
	// Dispose closes the protocol connection, lets a reset in progress and
	// in-flight calls settle, and disposes the connection's Agent, which
	// releases its program environment, native connections, and
	// session-scoped application grants.
	Dispose func() error
}

// MCP_SERVER_NAME is the MCP server name clients address; external tool
// names become `mcp__dsh_cua__cua_run_code` in Claude Code.
const MCP_SERVER_NAME = "dsh_cua"

// MCP_SERVER_VERSION is the package version the server reports.
const MCP_SERVER_VERSION = "0.2.3-alpha.3"

// PROGRAM_TOOL is the DSH tool whose registration for the connection's Agent
// is served as the MCP tool of the same name.
const PROGRAM_TOOL = "cua_run_code"

// ESCALATION_FIELDS are registration fields a program may not use through
// MCP: a sandbox escalation needs an approval answerer this profile does not
// have, so the projection omits them and a call naming them is refused before
// execution.
var ESCALATION_FIELDS = []string{"sandbox_permissions", "justification"}

func isEscalationField(field string) bool {
	for _, escalation := range ESCALATION_FIELDS {
		if escalation == field {
			return true
		}
	}
	return false
}

// toolAnnotations are MCP tool annotations.
type toolAnnotations struct {
	ReadOnlyHint    bool `json:"readOnlyHint"`
	DestructiveHint bool `json:"destructiveHint"`
	IdempotentHint  bool `json:"idempotentHint"`
	OpenWorldHint   bool `json:"openWorldHint"`
}

// Tool is one MCP tool listing entry.
type Tool struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations toolAnnotations `json:"annotations"`
}

// PROGRAM_TOOL_TITLE and programToolAnnotations are the MCP presentation of
// the program tool; its name, description, and schema come from the
// registration.
const PROGRAM_TOOL_TITLE = "Computer use program"

var programToolAnnotations = toolAnnotations{ReadOnlyHint: false, DestructiveHint: true, IdempotentHint: false, OpenWorldHint: true}

// REFERENCE_TOOL is not a DSH tool: it serves the provider's `cua` guidance
// registered for the connection's Agent, the text a DSH model receives in its
// system prompt.
var REFERENCE_TOOL = Tool{
	Name:  "cua_get_api_reference",
	Title: "Computer use API reference",
	Description: "Return the complete `cua` API reference that every cua_run_code program must follow: methods, signatures, " +
		"and operating rules. Call it before the first cua_run_code program of a conversation, and again whenever the reference " +
		"is no longer in your context or a program fails on an unknown `cua` method. It only reads: nothing on the desktop or " +
		"in the program environment changes.",
	InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
	Annotations: toolAnnotations{ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false},
}

// RESET_TOOL is the host-level reset; it is not a DSH tool, so its definition
// lives here.
var RESET_TOOL = Tool{
	Name:  "cua_reset",
	Title: "Reset computer use program state",
	Description: "Discard the program environment of this connection: every variable, import, and application or " +
		"window object held by earlier cua_run_code calls. A running cua_run_code program is cancelled. Application access " +
		"grants and the desktop applications themselves are unaffected; the next cua_run_code call starts a fresh environment. " +
		"Use it when the environment has become unusable or its retained state must not carry into the next task.",
	InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
	Annotations: toolAnnotations{ReadOnlyHint: false, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false},
}

// INSTRUCTIONS are the server instructions `initialize` returns.
const INSTRUCTIONS = "DeepSeek Harness Computer Use: observe and operate desktop applications on this machine. " +
	"Start every conversation by calling cua_get_api_reference: it returns the complete cua API reference, and programs " +
	"written without it guess the API wrong. Then call cua_run_code with a TypeScript program that uses the global cua " +
	"object; program state persists across calls on this connection. A call may ask the user for application or pointer " +
	"consent before it proceeds. Call cua_reset to discard program state."

// NO_PROVIDER is the failure of a call that needs a CUA provider.
const NO_PROVIDER = "Computer Use is not available on this Host: the cua-mcp profile has no active CUA provider. " +
	"Providers exist for macOS and native Windows; on those Hosts the server's stderr names why the provider did not start."

func text(value string) *CallToolResult {
	return &CallToolResult{Content: []ContentBlock{textBlock(value)}}
}

func failure(value string) *CallToolResult {
	return &CallToolResult{Content: []ContentBlock{textBlock(value)}, IsError: true}
}

// --- services ---

// agentRegistry is the part of `ctx.agents` a connection uses.
type agentRegistry interface {
	Create(owner cordis.Context, options coreagent.CreateAgentOptions) (*coreagent.AgentHandle, error)
	WithInitiator(c context.Context, agent coreagent.Agent, operation func(c context.Context) error) error
}

// presetRegistry is the part of `ctx.agentPresets` a connection uses.
type presetRegistry interface {
	Resolve(id string) (agentpresetregistry.AgentPreset, error)
	Mount(ctx cordis.Context, id string) (agentpresetregistry.AgentPreset, error)
}

// toolService is the part of `ctx.tools` a connection uses.
type toolService interface {
	Get(name string, viewing scope.ScopeKey) (*tools.ToolDefinition, error)
	Execute(input tools.ToolBatchInput) (tools.ToolBatchResult, error)
}

// promptService is the part of `ctx.systemPrompt` a connection uses.
type promptService interface {
	Assemble(c context.Context, actx *systemprompt.AssembleContext) (*systemprompt.PromptAssembly, error)
}

// services are the injected services a connection reads, plus the optional
// `cuaPrograms`, read at each use as DSH's `ctx.get('cuaPrograms')` does.
type services struct {
	agents       agentRegistry
	agentPresets presetRegistry
	tools        toolService
	systemPrompt promptService
	attachments  ImageStore
	programs     func() cua.CuaPrograms
}

// servicesOf reads the injected services from ctx.
func servicesOf(ctx cordis.Context) (services, error) {
	agents, okAgents := ctx.Get(coreagent.Key)
	presets, okPresets := ctx.Get(agentpresetregistry.Key)
	registry, okTools := ctx.Get(tools.Key)
	prompt, okPrompt := ctx.Get(systemprompt.Key)
	store, okStore := ctx.Get(attachment.Key)
	if !okAgents || agents == nil || !okPresets || presets == nil || !okTools || registry == nil || !okPrompt || prompt == nil || !okStore || store == nil {
		return services{}, errors.New("Computer Use MCP requires the agents, agentPresets, tools, systemPrompt, and attachments services")
	}
	return services{
		agents: agents, agentPresets: presets, tools: registry, systemPrompt: prompt, attachments: store,
		programs: func() cua.CuaPrograms {
			programs, ok := ctx.Get(cua.ProgramsKey)
			if !ok {
				return nil
			}
			return programs
		},
	}, nil
}

// projectProgramTool projects the Agent's `cua_run_code` registration onto an
// MCP tool: name, description, and parameters as registered, minus the
// sandbox-escalation fields, checked against the protocol's tool type so an
// unrepresentable schema fails the listing instead of the client.
func projectProgramTool(definition *tools.ToolDefinition) (Tool, error) {
	schema, err := tools.ProjectToolSchema(definition, false)
	if err != nil {
		return Tool{}, err
	}
	parameters, isObject := parseOrderedObject(schema.Parameters)
	if !isObject {
		parameters = newOrderedObject()
	}
	inputSchema := newOrderedObject()
	for _, key := range parameters.keys {
		if key != "properties" && key != "required" {
			inputSchema.set(key, parameters.values[key])
		}
	}
	if raw, ok := parameters.get("properties"); ok && string(raw) != "null" {
		if properties, isObject := parseOrderedObject(raw); isObject {
			kept := newOrderedObject()
			for _, field := range properties.keys {
				if !isEscalationField(field) {
					kept.set(field, properties.values[field])
				}
			}
			encoded, _ := kept.MarshalJSON()
			inputSchema.set("properties", encoded)
		} else {
			// Object.entries of a non-object yields nothing: an empty record,
			// or the validator's complaint about a primitive.
			inputSchema.set("properties", json.RawMessage(`{}`))
		}
	}
	if raw, ok := parameters.get("required"); ok {
		var required []json.RawMessage
		if json.Unmarshal(raw, &required) == nil && jsonTypeName(raw) == "array" {
			kept := []json.RawMessage{}
			for _, entry := range required {
				var field string
				if json.Unmarshal(entry, &field) == nil && isEscalationField(field) {
					continue
				}
				kept = append(kept, entry)
			}
			encoded, _ := json.Marshal(kept)
			inputSchema.set("required", encoded)
		}
	}
	// specTypeSchemas.Tool: inputSchema is {type: "object", properties?:
	// record, required?: string[]} plus any other keys, in that order.
	var issues []string
	validated := newOrderedObject()
	typeValue, _ := inputSchema.get("type")
	if string(typeValue) != `"object"` {
		issues = append(issues, `Invalid input: expected "object"`)
	}
	validated.set("type", typeValue)
	if raw, ok := inputSchema.get("properties"); ok {
		if kind := jsonTypeName(raw); kind != "object" {
			issues = append(issues, "Invalid input: expected record, received "+kind)
		}
		validated.set("properties", raw)
	}
	if raw, ok := inputSchema.get("required"); ok {
		var entries []json.RawMessage
		_ = json.Unmarshal(raw, &entries)
		for _, entry := range entries {
			if kind := jsonTypeName(entry); kind != "string" {
				issues = append(issues, "Invalid input: expected string, received "+kind)
			}
		}
		validated.set("required", raw)
	}
	for _, key := range inputSchema.keys {
		if key != "type" && key != "properties" && key != "required" {
			validated.set(key, inputSchema.values[key])
		}
	}
	if len(issues) > 0 {
		return Tool{}, fmt.Errorf("The %s registration is not an MCP tool: %s", definition.Name, strings.Join(issues, "; "))
	}
	if !validated.has("type") || len(typeValue) == 0 {
		validated.values["type"] = json.RawMessage(`"object"`)
	}
	encoded, err := validated.MarshalJSON()
	if err != nil {
		return Tool{}, err
	}
	return Tool{Name: definition.Name, Title: PROGRAM_TOOL_TITLE, Description: schema.Description, InputSchema: encoded, Annotations: programToolAnnotations}, nil
}

// CreateCuaMcpServer creates the MCP server for one stdio connection. The
// connection's Agent is created first, mounts the profile's default preset,
// and lives until disposal; the provider registers `cua_run_code` for it, and
// each `tools/list` re-reads that registration beside the two tools defined
// here. A call names a listed tool or fails as an unknown tool before it
// reaches the root registry, so a tool another row registers for the Agent is
// never callable without being listed. `cua_get_api_reference` returns the
// provider's `cua` guidance for the Agent and keeps no state. `cua_run_code`
// calls pass their arguments to the Agent's root registry unchanged, one at a
// time in arrival order, each as the Agent's maintenance activity: argument
// validation is answered by DSH, and disposing the Agent cancels the running
// call and waits for it to settle. `cua_reset` bypasses the queue: it cancels
// the running program, releases the Agent's program environment through
// `ctx.cuaPrograms`, answers after the cancelled program has settled, and
// holds back programs that arrive meanwhile; the Agent, its native
// connection, and its application grants stay, and the next program starts a
// fresh process. Concurrent resets share one release. Consent questions of
// that Agent are answered by the configured mode. A call the root registry
// cannot settle, including a cancelled one, fails as a protocol error. An
// error is returned when the Agent cannot be created; nothing is served then.
func CreateCuaMcpServer(ctx cordis.Context, options CuaMcpServerOptions) (*CuaMcpServer, error) {
	svc, err := servicesOf(ctx)
	if err != nil {
		return nil, err
	}
	return createCuaMcpServer(ctx, svc, options)
}

// connection is the state of one served connection.
type connection struct {
	ctx     cordis.Context
	svc     services
	options CuaMcpServerOptions
	agent   coreagent.Agent
	server  *Server

	mu    sync.Mutex
	calls int
	// queueTail settles when the last admitted program call settles.
	queueTail chan struct{}
	// resetting is the reset in progress; concurrent `cua_reset` calls share
	// it, and programs wait for it.
	resetting *Future
}

func createCuaMcpServer(ctx cordis.Context, svc services, options CuaMcpServerOptions) (*CuaMcpServer, error) {
	if options.Signal == nil {
		options.Signal = context.Background()
	}
	preset, err := svc.agentPresets.Resolve("")
	if err != nil {
		return nil, err
	}
	agentPreset := preset.ID
	handle, err := svc.agents.Create(ctx, coreagent.CreateAgentOptions{
		SessionID: session.SessionID("cua-mcp-" + crypto.RandomUUID()),
		Meta:      &coreagent.CreateAgentMeta{Cwd: options.Cwd, AgentPreset: agentPreset},
		Setup: func(agentCtx cordis.Context, _ coreagent.Agent) (coreagent.AgentSetupCommit, error) {
			_, err := svc.agentPresets.Mount(agentCtx, agentPreset)
			return nil, err
		},
	})
	if err != nil {
		return nil, err
	}
	agent := handle.Agent
	// The listing is projected from the registry at each request; this builds
	// on the low-level protocol server, as DSH does for a dynamic tool list.
	server := NewServer(Implementation{Name: MCP_SERVER_NAME, Version: MCP_SERVER_VERSION}, ServerOptions{
		Capabilities: json.RawMessage(`{"tools":{"listChanged":false}}`),
		Instructions: INSTRUCTIONS,
	})
	queueTail := make(chan struct{})
	close(queueTail)
	c := &connection{ctx: ctx, svc: svc, options: options, agent: agent, server: server, queueTail: queueTail}
	elicitation := &serverElicitation{server: server}
	answer := CreateConsentAnswerer(options.Consent, func(candidate coreagent.Agent) bool { return candidate == agent }, elicitation)
	unregister, err := userquestions.OnRequest(ctx, func(_ context.Context, request userquestions.AskUserQuestionRequestEvent, next func() (userquestions.AskUserQuestionAnswer, error)) (userquestions.AskUserQuestionAnswer, error) {
		return answer(request, next)
	})
	if err != nil {
		_ = handle.Dispose()
		return nil, err
	}

	server.SetRequestHandler("tools/list", func(json.RawMessage, *RequestContext) *Future {
		return Async(c.listTools)
	})
	server.SetRequestHandler("tools/call", c.callTool)

	var disposeOnce sync.Once
	var disposeErr error
	return &CuaMcpServer{
		Server: server,
		Agent:  agent,
		Dispose: func() error {
			disposeOnce.Do(func() {
				unregister.Dispose()
				closeErr := server.Close()
				c.mu.Lock()
				resetting := c.resetting
				tail := c.queueTail
				c.mu.Unlock()
				if resetting != nil {
					_, _ = resetting.Wait()
				}
				<-tail
				// DSH `try { close } finally { dispose }`: a disposal failure
				// replaces the close failure.
				disposeErr = closeErr
				if agentErr := handle.Dispose(); agentErr != nil {
					disposeErr = agentErr
				}
			})
			return disposeErr
		},
	}, nil
}

// serverElicitation is the 2025 server-to-client request model of consent;
// the per-request envelope exists only on 2026-07-28 connections, which this
// server does not negotiate.
type serverElicitation struct{ server *Server }

func (e *serverElicitation) SupportsElicitation() bool {
	_, ok := e.server.GetClientCapabilities()["elicitation"]
	return ok
}

type decisionProperty struct {
	Type  string   `json:"type"`
	Title string   `json:"title"`
	Enum  []string `json:"enum"`
}

type decisionSchema struct {
	Type       string `json:"type"`
	Properties struct {
		Decision decisionProperty `json:"decision"`
	} `json:"properties"`
	Required []string `json:"required"`
}

func (e *serverElicitation) Elicit(message string, labels []string, signal context.Context) (ElicitResult, error) {
	schema := decisionSchema{Type: "object", Required: []string{"decision"}}
	schema.Properties.Decision = decisionProperty{Type: "string", Title: "Decision", Enum: append([]string{}, labels...)}
	encoded, err := marshalNoEscape(schema)
	if err != nil {
		return ElicitResult{}, err
	}
	return e.server.ElicitInput(ElicitFormParams{Mode: "form", Message: message, RequestedSchema: encoded}, signal)
}

type toolList struct {
	Tools []Tool `json:"tools"`
}

func (c *connection) listTools() (any, error) {
	definition, err := c.svc.tools.Get(PROGRAM_TOOL, c.agent)
	if err != nil {
		return nil, err
	}
	listed := []Tool{REFERENCE_TOOL}
	if definition != nil {
		program, err := projectProgramTool(definition)
		if err != nil {
			return nil, err
		}
		listed = append(listed, program)
	}
	listed = append(listed, RESET_TOOL)
	return toolList{Tools: listed}, nil
}

// apiReference is the provider's `cua` guidance for this Agent. It holds no
// connection state, so any conversation can read it at any time.
func (c *connection) apiReference() (any, error) {
	assembly, err := c.svc.systemPrompt.Assemble(context.Background(), &systemprompt.AssembleContext{Scope: c.agent})
	if err != nil {
		return nil, err
	}
	for _, section := range assembly.Sections {
		if section.Name == cua.CUA_PROMPT_SECTION_NAME {
			return text("## cua API reference\n\n" + section.Text), nil
		}
	}
	return failure(NO_PROVIDER), nil
}

// callTool answers `tools/call`. It runs on the reading goroutine: the
// dispatch and a reset's start happen in arrival order.
func (c *connection) callTool(params json.RawMessage, rc *RequestContext) *Future {
	request, ok := parseOrderedObject(params)
	if !ok {
		request = newOrderedObject()
	}
	nameRaw, hasName := request.get("name")
	var name string
	if !hasName || json.Unmarshal(nameRaw, &name) != nil {
		return Rejected(&ProtocolError{Code: CodeInvalidParams, Message: "Invalid tools/call request: params.name must be a string"})
	}
	args := newOrderedObject()
	if raw, present := request.get("arguments"); present {
		parsed, isObject := parseOrderedObject(raw)
		if !isObject {
			return Rejected(&ProtocolError{Code: CodeInvalidParams, Message: "Invalid tools/call request: params.arguments must be an object"})
		}
		args = parsed
	}
	switch name {
	case REFERENCE_TOOL.Name:
		return Async(c.apiReference)
	case RESET_TOOL.Name:
		return c.resetEnvironment()
	}
	// The same judgement as tools/list: only the listed registration reaches
	// the root registry.
	if name != PROGRAM_TOOL {
		return Resolved(failure("unknown tool " + jsonString(name)))
	}
	definition, err := c.svc.tools.Get(PROGRAM_TOOL, c.agent)
	if err != nil {
		return Rejected(err)
	}
	if definition == nil {
		return Resolved(failure("unknown tool " + jsonString(name)))
	}
	signal, cancel := context.WithCancelCause(context.Background())
	stopLifetime := context.AfterFunc(c.options.Signal, func() { cancel(context.Cause(c.options.Signal)) })
	stopRequest := context.AfterFunc(rc.Signal, func() { cancel(context.Cause(rc.Signal)) })
	// Admission: the call takes its place in the queue now, in arrival order.
	c.mu.Lock()
	previous := c.queueTail
	done := make(chan struct{})
	c.queueTail = done
	c.mu.Unlock()
	return Async(func() (any, error) {
		defer func() {
			stopLifetime()
			stopRequest()
			cancel(nil)
			close(done)
		}()
		<-previous
		return c.runTool(args, signal)
	})
}

func (c *connection) runTool(args *orderedObject, signal context.Context) (any, error) {
	escalation := []string{}
	for _, field := range ESCALATION_FIELDS {
		if args.has(field) {
			escalation = append(escalation, field)
		}
	}
	if len(escalation) > 0 {
		return failure("Program sandbox escalation is not available through cua-mcp: remove " + strings.Join(escalation, " and ") + ". " +
			"The launch-time DSH_PERMISSION_MODE selects the file sandbox of program processes."), nil
	}
	// The program runtime rejects a run while the Agent's previous process is
	// still exiting.
	for {
		c.mu.Lock()
		resetting := c.resetting
		c.mu.Unlock()
		if resetting == nil {
			break
		}
		_, _ = resetting.Wait()
	}
	programs := c.svc.programs()
	var cleanupOnce sync.Once
	cleanupDone := make(chan struct{})
	var cleanupErr error
	cleanupStarted := false
	var cleanupMu sync.Mutex
	cancelInputs := func() {
		cleanupOnce.Do(func() {
			cleanupMu.Lock()
			cleanupStarted = true
			cleanupMu.Unlock()
			go func() {
				if programs != nil {
					cleanupErr = programs.ReleaseInputs(context.Background(), c.agent)
				}
				close(cleanupDone)
			}()
		})
	}
	awaitCleanup := func() (bool, error) {
		cleanupMu.Lock()
		started := cleanupStarted
		cleanupMu.Unlock()
		if !started {
			return false, nil
		}
		<-cleanupDone
		return true, cleanupErr
	}
	stop := context.AfterFunc(signal, cancelInputs)
	defer stop()
	if signal.Err() != nil {
		cancelInputs()
	}
	// The call is the Agent's maintenance activity: Agent disposal cancels it
	// and waits for it, with its nested calls, to settle before the Agent's
	// scope and Session close.
	response, err := c.agent.RunMaintenance(func(maintenance context.Context) (any, error) {
		operation, cancelOperation := context.WithCancelCause(maintenance)
		defer cancelOperation(nil)
		stopSignal := context.AfterFunc(signal, func() { cancelOperation(context.Cause(signal)) })
		defer stopSignal()
		c.mu.Lock()
		c.calls++
		id := llm.ToolCallID(fmt.Sprintf("cua-mcp-%d", c.calls))
		c.mu.Unlock()
		var batch tools.ToolBatchResult
		err := c.svc.agents.WithInitiator(operation, c.agent, func(initiated context.Context) error {
			var err error
			batch, err = c.svc.tools.Execute(tools.ToolBatchInput{
				Calls: []llm.ContentBlock{llm.ToolCallBlock(id, PROGRAM_TOOL, string(mustMarshal(args)))},
				Agent: c.agent, Signal: initiated,
			})
			return err
		})
		if err != nil {
			return nil, err
		}
		if len(batch.Results) == 0 {
			return nil, fmt.Errorf("The root tool registry settled without a %s result", PROGRAM_TOOL)
		}
		outcome := batch.Results[0]
		result, err := ProjectToolResult(operation, outcome.Result, batch.AdditionalContexts, ScreenshotDelivery{
			Attachments: c.svc.attachments,
			Target: func(image attachment.ImageAttachmentRef) *attachment.ImageRequestTarget {
				if programs == nil {
					return nil
				}
				return programs.ScreenshotRequestTarget(image)
			},
		})
		if err != nil {
			return nil, err
		}
		if !outcome.Result.IsError && operation.Err() != nil {
			return nil, context.Cause(operation)
		}
		return result, nil
	})
	if err == nil {
		if _, cleanupFailure := awaitCleanup(); cleanupFailure != nil {
			return nil, cleanupFailure
		}
		return response, nil
	}
	cancelInputs()
	if _, cleanupFailure := awaitCleanup(); cleanupFailure != nil && cleanupFailure != err {
		return nil, fmt.Errorf("Computer Use request failed: %s. Held-input cleanup failed: %s", jsString(err), jsString(cleanupFailure))
	}
	return nil, err
}

func mustMarshal(object *orderedObject) []byte {
	encoded, err := object.MarshalJSON()
	if err != nil {
		return []byte("{}")
	}
	return encoded
}

// resetEnvironment answers `cua_reset`. Its start runs on the reading
// goroutine, so a later program sees the reset in progress.
func (c *connection) resetEnvironment() *Future {
	programs := c.svc.programs()
	if programs == nil {
		return Resolved(failure(NO_PROVIDER))
	}
	c.mu.Lock()
	if c.resetting != nil {
		resetting := c.resetting
		c.mu.Unlock()
		return resetting
	}
	resetting := newFuture()
	c.resetting = resetting
	c.mu.Unlock()
	// The running program is cancelled wherever its call stands; releasing its
	// environment then ends the process without the runtime's wait for the
	// program to yield.
	cancelErr := c.agent.Cancel(session.AgentCancelCause{Kind: "user"}, &coreagent.CancelOptions{KeepInbox: true})
	go func() {
		var outcome *CallToolResult
		var err error
		if cancelErr != nil {
			err = cancelErr
		} else {
			if releaseErr := programs.Release(context.Background(), c.agent); releaseErr != nil {
				outcome = failure("Program environment reset failed: " + errorMessage(releaseErr) + ". " +
					"Call cua_reset again before running another program.")
			} else {
				outcome = text("Program environment cleared: variables, imports, and application and window objects from earlier calls " +
					"are gone. Application access granted earlier still applies; select applications again with cua.getApp.")
			}
			// The cancelled program answers before the reset does.
			_ = c.agent.WhenIdle(context.Background())
		}
		c.mu.Lock()
		c.resetting = nil
		c.mu.Unlock()
		if err != nil {
			resetting.settle(nil, err)
			return
		}
		resetting.settle(outcome, nil)
	}()
	return resetting
}

// errorMessage is DSH's `error instanceof Error ? error.message : String(error)`.
func errorMessage(err error) string { return err.Error() }
