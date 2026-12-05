// Port of DSH packages/experimental/cua/src/index.ts.
//
// Shared CUA tool execution, application consent, and object-runtime
// integration.

package cua

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	computeruse "github.com/zeokeel/zeokeel/packages/computer-use/computer-use"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	atomicwrite "github.com/zeokeel/zeokeel/packages/util/atomic-write"
	harnesserror "github.com/zeokeel/zeokeel/packages/util/error"
)

// CuaWindowRead is a window read on a session's authorized native
// connection.
type CuaWindowRead struct {
	Agent  agent.Agent
	Client *NativeClient
	// Access performs consent-checked cached reads (use ReadCached).
	Access    *ApplicationAccess
	AppHandle CuaAppHandle
	WindowID  string
}

// CuaBackend is the prepared platform executable, transport,
// platform-specific instructions and startup capabilities.
type CuaBackend struct {
	HelperPath    string
	CreateChannel NativeChannelFactory
	// DisposeNative stops the provider's shared transport after every Agent
	// and permission connection has closed (nil = none).
	DisposeNative func() error
	// GetGuidance selects platform operation instructions for the exposed
	// tool form: "raw" cua calls or "standalone" cua_run_code programs.
	GetGuidance  func(kind string) string
	Capabilities CuaStartupCapabilities
	// AcceptsPidSelector preserves discovery PIDs when getApp accepts a
	// decimal PID as an exact process selector.
	AcceptsPidSelector bool
	// HeldInputState opts in to connection-scoped getHeldInputs and
	// releaseHeldInputs.
	HeldInputState bool
	// WindowRead registers a window read; the returned receipt handler sees
	// the native reply only after Host decoding succeeds (nil = none).
	WindowRead func(read CuaWindowRead) func(reply json.RawMessage)
	// PermissionParameters builds native permission parameters for the
	// selected action and Client language.
	PermissionParameters PermissionParameters
}

// callerCancelledError is native cancellation after the caller cancelled:
// it keeps its diagnostic and carries no identity, so the tool pipeline
// records it as `ABORTED`.
type callerCancelledError struct {
	message string
	cause   error
}

func (e *callerCancelledError) Error() string   { return e.message }
func (e *callerCancelledError) Unwrap() []error { return []error{context.Canceled, e.cause} }

// requestViolation describes one request issue for the model. A union that
// no accepted form matches lists each form's own issues.
func requestViolation(issue ZodIssue, base []any) string {
	path := append(append([]any{}, base...), issue.Path...)
	field := "arguments"
	if len(path) > 0 {
		parts := make([]string, len(path))
		for i, p := range path {
			parts[i] = jsString(p)
		}
		field = strings.Join(parts, ".")
	}
	if issue.Code != "invalid_union" || len(issue.Errors) == 0 {
		return field + ": " + issue.Message
	}
	forms := make([]string, len(issue.Errors))
	for i, form := range issue.Errors {
		nested := make([]string, len(form))
		for j, n := range form {
			nested[j] = requestViolation(n, path)
		}
		forms[i] = "(" + strings.Join(nested, "; ") + ")"
	}
	return field + ": matches none of the accepted forms: " + strings.Join(forms, " or ")
}

// parseRequest parses the tool request; refinements the parameter schema
// cannot express fail as argument errors.
func parseRequest(schema zodSchema, args json.RawMessage) (CuaOperation, error) {
	value, err := decodeJSON(args)
	if err != nil {
		return CuaOperation{}, tools.NewToolArgsError([]string{"arguments: " + err.Error()})
	}
	parsed, issues := schema.parse(value, nil)
	if len(issues) > 0 {
		violations := make([]string, len(issues))
		for i, issue := range issues {
			violations[i] = requestViolation(issue, nil)
		}
		return CuaOperation{}, tools.NewToolArgsError(violations)
	}
	object := parsed.(*jsonObject)
	method, _ := object.Get("method")
	params, _ := object.Get("params")
	return CuaOperation{Method: method.(string), Params: params.(*jsonObject)}, nil
}

var nativeDiscoveryRows = zArray(zRecord(zStr(), zJSON()))

// renderResult keeps native values available to programs; only metadata
// and the stored image enter model content.
func renderResult(args, value json.RawMessage) ([]llm.ContentBlock, error) {
	var request struct {
		Method string `json:"method"`
	}
	_ = json.Unmarshal(args, &request)
	decoded, err := decodeJSON(value)
	if err != nil {
		return nil, err
	}
	if request.Method != "screenshot" {
		return []llm.ContentBlock{llm.TextBlock(stringifyJS(decoded))}, nil
	}
	object, ok := decoded.(*jsonObject)
	if !ok {
		return nil, errors.New("screenshot result must be an object")
	}
	var ref attachment.ImageAttachmentRef
	rawAttachment, _ := object.Get("attachment")
	if err := json.Unmarshal([]byte(stringifyJS(rawAttachment)), &ref); err != nil {
		return nil, err
	}
	metadata := object.Clone()
	metadata.Delete("data")
	metadata.Delete("mimeType")
	metadata.Delete("attachment")
	return []llm.ContentBlock{llm.TextBlock(stringifyJS(metadata)), llm.ImageBlock(ref)}, nil
}

// sliceUTF16 is `string.slice(0, n)` in UTF-16 code units.
func sliceUTF16(s string, n int) string {
	units := utf16.Encode([]rune(s))
	if len(units) <= n {
		return s
	}
	return string(utf16.Decode(units[:n]))
}

type agentOwner struct {
	close       func() error
	release     func()
	signal      controller
	mu          sync.Mutex
	coordinates *CuaCoordinates
}

func (o *agentOwner) currentCoordinates() *CuaCoordinates {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.coordinates
}

func (o *agentOwner) resetCoordinates() {
	o.mu.Lock()
	o.coordinates = NewCuaCoordinates()
	o.mu.Unlock()
}

type cuaExecution struct {
	*tools.ToolExecution
	agent       agent.Agent
	signal      context.Context
	client      *NativeClient
	coordinates *CuaCoordinates
}

type pendingOperation struct {
	agent agent.Agent
	done  chan struct{}
}

type installation struct {
	ctx               cordis.Context
	config            CuaConfig
	backend           CuaBackend
	heldInputs        *CuaHeldInputs
	systemInput       bool
	systemInputRoutes *SystemInputControl
	requestSchema     zodSchema
	native            NativeClientConfig
	access            *cuaAccessInstall
	lifetime          controller

	mu           sync.Mutex
	clients      map[agent.Agent]*NativeClient
	pending      map[*pendingOperation]bool
	owners       map[agent.Agent]*agentOwner
	closedOwners map[agent.Agent]bool
}

// InstallCua installs authorized CUA calls and Agent-owned native
// connections into the provider context ctx, which needs the computer-use,
// tools, prompt, and Agent services.
func InstallCua(ctx cordis.Context, config CuaConfig, backend CuaBackend) error {
	in := &installation{ctx: ctx, config: config, backend: backend, systemInput: backend.Capabilities.SystemInput,
		lifetime: newController(), clients: map[agent.Agent]*NativeClient{}, pending: map[*pendingOperation]bool{},
		owners: map[agent.Agent]*agentOwner{}, closedOwners: map[agent.Agent]bool{}}
	if backend.HeldInputState {
		in.heldInputs = NewCuaHeldInputs(ctx)
	}
	in.requestSchema = Request
	if in.systemInput {
		in.systemInputRoutes = NewSystemInputControl(ctx, config.RequireSystemInputApproval)
		in.requestSchema = SystemInputRequest
	}
	formatGuidance := func(text string) (string, error) {
		if in.heldInputs != nil {
			text = WithHeldInputGuidance(text)
		}
		if in.systemInput {
			var err error
			if text, err = WithSystemInputGuidance(text); err != nil {
				return "", err
			}
		}
		return text + "\n\nAccessibility tree defaults: maxElements=" + jsNumber(config.MaxElements) + ", maxDepth=" + jsNumber(config.MaxDepth) +
			".\n\nMaximum click holdMs: " + jsNumber(config.MaxClickHoldMs) + " ms.", nil
	}
	guidance, err := formatGuidance(backend.GetGuidance("raw"))
	if err != nil {
		return err
	}
	programGuidance, err := formatGuidance(backend.GetGuidance("standalone"))
	if err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	in.native = NativeClientConfig{
		HelperPath: backend.HelperPath, Cwd: cwd, TimeoutMs: config.TimeoutMs, AxTimeoutMs: config.AxTimeoutMs,
		ConnectTimeoutMs: config.ConnectTimeoutMs, ScreenshotTimeoutMs: config.ScreenshotTimeoutMs,
		MaxRequestBytes: config.MaxRequestBytes, MaxResponseBytes: config.MaxResponseBytes, GraceMs: config.GraceMs,
		TextEventIntervalMs: config.TextEventIntervalMs, MaxClickHoldMs: config.MaxClickHoldMs,
	}
	legacy := make([]CuaApplicationGrant, len(config.AllowedApps))
	for i, grant := range config.AllowedApps {
		legacy[i] = CuaApplicationGrant{ID: CuaApplicationId(grant.ID), Name: grant.Name, ExecutablePath: grant.ExecutablePath, IconPath: grant.IconPath}
	}
	in.access, err = installCuaAccess(ctx, accessOptions{
		native: in.native, createChannel: backend.CreateChannel, permissionParameters: backend.PermissionParameters,
		store: NewCuaPermissionStore(ctx, legacy, config.TimeoutMs),
	})
	if err != nil {
		return err
	}
	if in.heldInputs != nil {
		remove, err := in.heldInputs.install()
		if err != nil {
			return err
		}
		if err := addCleanup(ctx, "dsh-cua.held-inputs", remove); err != nil {
			remove()
			return err
		}
	}
	registry, err := cordis.Require(ctx, computeruse.Key)
	if err != nil {
		return err
	}
	unregister, err := registry.Register(ctx, computeruse.ComputerUseProviderName("dsh-cua"))
	if err != nil {
		return err
	}
	if err := addCleanup(ctx, "dsh-cua.computer-use", unregister); err != nil {
		unregister()
		return err
	}
	if err := addCleanup(ctx, "dsh-cua.runtime", in.dispose); err != nil {
		return err
	}
	tool, err := in.toolDefinition()
	if err != nil {
		return err
	}
	removeTools, err := installCuaTools(ctx, config, tool, guidance, programGuidance, func(a agent.Agent) error {
		if in.heldInputs == nil {
			return nil
		}
		return in.heldInputs.Release(a)
	})
	if err != nil {
		return err
	}
	return addCleanup(ctx, "dsh-cua.tools", removeTools)
}

func (in *installation) dispose() {
	in.lifetime.abort(nil)
	permissions := make(chan struct{})
	go func() { in.access.dispose(); close(permissions) }()
	in.mu.Lock()
	var waits []chan struct{}
	for operation := range in.pending {
		waits = append(waits, operation.done)
	}
	in.mu.Unlock()
	for _, done := range waits {
		<-done
	}
	in.mu.Lock()
	owners := make([]*agentOwner, 0, len(in.owners))
	for _, owner := range in.owners {
		owners = append(owners, owner)
	}
	in.mu.Unlock()
	var errs []error
	var errMu sync.Mutex
	var wg sync.WaitGroup
	for _, owner := range owners {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := owner.close(); err != nil {
				errMu.Lock()
				errs = append(errs, err)
				errMu.Unlock()
			}
		}()
	}
	wg.Wait()
	for _, owner := range owners {
		owner.release()
	}
	<-permissions
	if in.backend.DisposeNative != nil {
		if err := in.backend.DisposeNative(); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		in.ctx.Logger().Error((&AggregateError{Message: "dsh-cua helper cleanup failed", Errors: errs}).Error()+": "+errors.Join(errs...).Error(), nil)
	}
}

func (in *installation) ownerFor(a agent.Agent) (*agentOwner, error) {
	registry, _ := cordis.Get(in.ctx, agent.Key)
	var live agent.Agent
	if registry != nil {
		live, _ = registry.Get(a.ID())
	}
	in.mu.Lock()
	if in.closedOwners[a] || live != a {
		in.mu.Unlock()
		return nil, tools.NewToolContextUnavailableError("dsh-cua agent has been disposed", nil)
	}
	if existing := in.owners[a]; existing != nil {
		in.mu.Unlock()
		return existing, nil
	}
	owner := &agentOwner{signal: newController(), coordinates: NewCuaCoordinates()}
	var closeOnce sync.Once
	var closeErr error
	owner.close = func() error {
		in.mu.Lock()
		in.closedOwners[a] = true
		in.mu.Unlock()
		owner.signal.abort(nil)
		closeOnce.Do(func() {
			in.mu.Lock()
			client := in.clients[a]
			in.mu.Unlock()
			if client != nil {
				closeErr = client.Dispose()
			}
			in.mu.Lock()
			var waits []chan struct{}
			for operation := range in.pending {
				if operation.agent == a {
					waits = append(waits, operation.done)
				}
			}
			in.mu.Unlock()
			for _, done := range waits {
				<-done
			}
			in.mu.Lock()
			delete(in.clients, a)
			if in.owners[a] == owner {
				delete(in.owners, a)
			}
			in.mu.Unlock()
			in.access.Forget(a)
		})
		return closeErr
	}
	in.owners[a] = owner
	in.mu.Unlock()
	disposer, err := a.Ctx().EffectLabeled("dsh-cua.agent", func() cordis.Effect {
		return cordis.Effect{func() { _ = owner.close() }}
	})
	if err != nil {
		in.mu.Lock()
		delete(in.owners, a)
		in.mu.Unlock()
		return nil, err
	}
	owner.release = func() { disposer.Dispose() }
	return owner, nil
}

func (in *installation) toolDefinition() (*tools.ToolDefinition, error) {
	parameters := toJSONSchema(in.requestSchema)
	parameters.Set("type", "object")
	return &tools.ToolDefinition{
		ToolSchema: llm.ToolSchema{
			Name:        "cua",
			Description: "Inspect desktop access, select an application and window, read accessibility state, capture screenshots or dispatch input. Use appHandle from getApp; verify actions by reading fresh state.",
			Parameters:  json.RawMessage(stringifyJS(parameters)),
		},
		Output:  tools.ToolOutputDefinition{Schema: &tools.JsonSchemaNode{}, Render: renderResult},
		Execute: in.execute,
	}, nil
}

func (in *installation) execute(args json.RawMessage, execution *tools.ToolExecution) (any, error) {
	request, err := parseRequest(in.requestSchema, args)
	if err != nil {
		return nil, err
	}
	a := execution.Agent
	if a == nil {
		return nil, tools.NewToolContextUnavailableError("dsh-cua requires an agent-owned execution", nil)
	}
	callerSignal := execution.Signal
	if callerSignal == nil {
		callerSignal = context.Background()
	}
	if err := throwIfAborted(callerSignal); err != nil {
		return nil, err
	}
	if err := throwIfAborted(in.lifetime.ctx); err != nil {
		return nil, err
	}
	owner, err := in.ownerFor(a)
	if err != nil {
		return nil, err
	}
	signals := []context.Context{callerSignal, in.lifetime.ctx, owner.signal.ctx}
	if in.heldInputs != nil {
		inputOwner, err := in.heldInputs.ready(a)
		if err != nil {
			return nil, err
		}
		signals = append(signals, inputOwner.controller.ctx)
	}
	signal, stop := anySignal(signals...)
	defer stop()
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	operation := &pendingOperation{agent: a, done: make(chan struct{})}
	in.mu.Lock()
	in.pending[operation] = true
	in.mu.Unlock()
	defer func() {
		in.mu.Lock()
		delete(in.pending, operation)
		in.mu.Unlock()
		close(operation.done)
	}()
	result, err := in.operate(request, execution, a, owner, signal)
	if err != nil {
		if native, ok := AsNativeError(err); ok && callerSignal.Err() != nil && native.Code == "NATIVE_CANCELLED" {
			return nil, &callerCancelledError{message: native.Message, cause: native}
		}
		return nil, err
	}
	return result, nil
}

func (in *installation) operate(request CuaOperation, execution *tools.ToolExecution, a agent.Agent, owner *agentOwner, signal context.Context) (any, error) {
	in.mu.Lock()
	previous := in.clients[a]
	in.mu.Unlock()
	if previous != nil && previous.Disposed() {
		if err := previous.Dispose(); err != nil {
			// Retire the settled failed connection even when native cleanup
			// could not be acknowledged. This call reports failure; a later
			// selection may connect afresh, but must never reuse its handles
			// or coordinates.
			in.mu.Lock()
			retire := in.clients[a] == previous
			if retire {
				delete(in.clients, a)
			}
			in.mu.Unlock()
			if retire {
				in.access.Forget(a)
				owner.resetCoordinates()
			}
			return nil, err
		}
	}
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	appHandle, scoped := request.stringParam("appHandle")
	scoped = scoped || request.Params.Has("appHandle")
	in.mu.Lock()
	client := in.clients[a]
	in.mu.Unlock()
	if scoped && client == nil {
		return nil, NewNativeError("APP_ACCESS_REQUIRED", "Select the application with getApp before reading or controlling it", nil)
	}
	if client == nil || (client.Disposed() && !scoped) {
		created, err := NewNativeClient(in.ctx, in.native, in.backend.CreateChannel, func(message string) { in.ctx.Logger().Debug(message, nil) })
		if err != nil {
			return nil, err
		}
		client = created
		in.mu.Lock()
		in.clients[a] = client
		in.mu.Unlock()
		owner.resetCoordinates()
	}
	var route *systemInputRoute
	direction, _ := request.stringParam("direction")
	if !(in.heldInputs != nil && request.Method == "toggleMouse" && direction == "up") && in.systemInputRoutes != nil {
		requested, _ := request.Params.Get("useSystemInput")
		resolved, err := in.systemInputRoutes.Resolve(a, requested == true)
		if err != nil {
			return nil, err
		}
		route = &resolved
	}
	if route != nil && route.prepare != nil {
		if _, err := owner.currentCoordinates().Parameters(request); err != nil {
			return nil, err
		}
	}
	dispatch := func(signal context.Context) (any, error) {
		var useSystemInput *bool
		if route != nil {
			useSystemInput = &route.useSystemInput
		}
		result, err := in.callNative(request, cuaExecution{ToolExecution: execution, agent: a, signal: signal, client: client,
			coordinates: owner.currentCoordinates()}, useSystemInput)
		if err != nil {
			return nil, err
		}
		if err := throwIfAborted(signal); err != nil {
			return nil, err
		}
		return result, nil
	}
	if scoped {
		var prepare func(context.Context) error
		if route != nil {
			prepare = route.prepare
		}
		return Run(in.access.ApplicationAccess, client, CuaAppHandle(appHandle), signal, dispatch, prepare)
	}
	return dispatch(signal)
}

func plainParams(params *jsonObject) map[string]any {
	plain, _ := toPlain(params).(map[string]any)
	if plain == nil {
		plain = map[string]any{}
	}
	return plain
}

func (in *installation) callNative(request CuaOperation, execution cuaExecution, useSystemInput *bool) (any, error) {
	method := request.Method
	params, err := execution.coordinates.Parameters(request)
	if err != nil {
		return nil, err
	}
	a := execution.agent
	signal := execution.signal
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	client := execution.client
	// Earlier helpers accept an explicit false only for mouseMove.
	if method != "mouseMove" && (useSystemInput == nil || !*useSystemInput) {
		params.Delete("useSystemInput")
	} else if useSystemInput != nil {
		params.Set("useSystemInput", *useSystemInput)
	}
	if direction, _ := params.Get("direction"); in.heldInputs != nil && (method == "sendKeyEvent" || method == "toggleMouse") && direction == "down" {
		owner, err := in.heldInputs.ready(a)
		if err != nil {
			return nil, err
		}
		if err := owner.track(client, in.heldInputs.inTurn(a)); err != nil {
			return nil, err
		}
	}
	nativeParams := params
	switch method {
	case "findApps":
		nativeParams = params.Clone()
		nativeParams.Set("maxAppMatches", in.config.MaxAppMatches)
	case "paste":
		nativeParams = params.Clone()
		nativeParams.Set("maxClipboardBytes", in.config.MaxClipboardBytes)
		nativeParams.Set("pasteReadTimeoutMs", in.config.PasteReadTimeoutMs)
		nativeParams.Set("maxElements", in.config.MaxElements)
		nativeParams.Set("maxDepth", in.config.MaxDepth)
	case "getState":
		nativeParams = newObject("maxElements", in.config.MaxElements, "maxDepth", in.config.MaxDepth)
		for _, k := range params.Keys() {
			v, _ := params.Get(k)
			nativeParams.Set(k, v)
		}
	case "drag":
		nativeParams = params.Clone()
		nativeParams.Set("durationMs", in.config.DragDurationMs)
		nativeParams.Set("steps", in.config.DragSteps)
	}
	callID := string(execution.CallID)
	requestNative := func() (json.RawMessage, error) {
		return client.Request(signal, method, plainParams(nativeParams), callID)
	}
	var confirmRead func(json.RawMessage)
	if windowID, ok := request.stringParam("windowId"); ok && windowID != "" && (method == "getState" || method == "screenshot") && in.backend.WindowRead != nil {
		appHandle, _ := request.stringParam("appHandle")
		confirmRead = in.backend.WindowRead(CuaWindowRead{Agent: a, Client: client, Access: in.access.ApplicationAccess,
			AppHandle: CuaAppHandle(appHandle), WindowID: windowID})
	}
	if method == "screenshot" {
		return in.screenshot(request, execution, requestNative, confirmRead)
	}
	var raw json.RawMessage
	if method == "paste" {
		wait := time.Duration(in.config.TimeoutMs * float64(time.Millisecond))
		raw, err = atomicwrite.WithFileLock(signal, filepath.Join(os.TempDir(), "dsh-cua-system-clipboard"), requestNative,
			atomicwrite.FileLockOptions{Wait: &wait})
		if err != nil && signal.Err() != nil && isAbort(err) {
			err = abortReason(signal)
		}
	} else {
		raw, err = requestNative()
	}
	if err != nil {
		return nil, err
	}
	result, err := decodeJSON(raw)
	if err != nil {
		return nil, NewNativeError("NATIVE_PROTOCOL", err.Error(), err)
	}
	if method == "getApp" {
		return in.getApp(result, execution)
	}
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	if (method == "listApps" || method == "findApps") && !in.backend.AcceptsPidSelector {
		rows, err := zParse(nativeDiscoveryRows, result)
		if err != nil {
			return nil, err
		}
		out := []any{}
		for _, row := range rows.([]any) {
			record := row.(*jsonObject).Clone()
			record.Delete("pid")
			out = append(out, record)
		}
		return out, nil
	}
	if method == "getCapabilities" {
		parsed, err := zParse(zRecord(zStr(), zJSON()), result)
		if err != nil {
			return nil, err
		}
		runtime := parsed.(*jsonObject)
		capabilities := in.backend.Capabilities
		list := func(values []string) []any {
			out := make([]any, len(values))
			for i, v := range values {
				out[i] = v
			}
			return out
		}
		runtime.Set("platform", capabilities.Platform)
		runtime.Set("systemInput", in.systemInput)
		runtime.Set("methods", list(capabilities.Methods))
		runtime.Set("appLevelAccessibility", capabilities.AppLevelAccessibility)
		runtime.Set("keyboard", list(capabilities.Keyboard))
		runtime.Set("browser", capabilities.Browser)
		runtime.Set("coordinateSpace", capabilities.CoordinateSpace)
		return runtime, nil
	}
	if method == "getState" || method == "listWindows" {
		observation, err := observeNativeWindows(request, result, execution.coordinates)
		if err != nil {
			return nil, err
		}
		if confirmRead != nil {
			confirmRead(raw)
		}
		return observation, nil
	}
	return json.RawMessage(raw), nil
}

var getAppAuthorization = zObject("authorization", ApplicationAuthorizationResultSchema, "applicationIcon", zOptional(ApplicationIcon))

func (in *installation) getApp(result any, execution cuaExecution) (any, error) {
	parsed, err := zParse(AppResult, result)
	if err != nil {
		return nil, err
	}
	prepared := parsed.(*jsonObject)
	extra, err := zParse(getAppAuthorization, result)
	if err != nil {
		return nil, err
	}
	authorizationValue, _ := extra.(*jsonObject).Get("authorization")
	authorization, err := parseApplicationAuthorization(authorizationValue)
	if err != nil {
		return nil, err
	}
	icon := ""
	if value, ok := extra.(*jsonObject).Get("applicationIcon"); ok {
		icon, _ = value.(string)
	}
	handleValue, _ := prepared.Get("appHandle")
	handle := CuaAppHandle(handleValue.(string))
	signal := execution.signal
	if err := in.access.Select(execution.agent, execution.client, handle, authorization, signal, icon); err != nil {
		return nil, err
	}
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	selected := prepared
	if running, _ := prepared.Get("running"); running != true {
		launched, err := Run(in.access.ApplicationAccess, execution.client, handle, signal, func(signal context.Context) (json.RawMessage, error) {
			return execution.client.Request(signal, "launchApp", map[string]any{"appHandle": string(handle)}, string(execution.CallID))
		}, nil)
		if err != nil {
			return nil, err
		}
		parsed, err := zParseJSON(AppResult, launched)
		if err != nil {
			return nil, err
		}
		selected = parsed.(*jsonObject)
	}
	if selectedHandle, _ := selected.Get("appHandle"); selectedHandle != string(handle) {
		return nil, NewNativeError("NATIVE_PROTOCOL", "Launched application has another handle", nil)
	}
	return selected, nil
}

// screenshotTarget resolves the attachment store and the request-image
// target before requesting a screenshot.
func (in *installation) screenshotTarget(execution cuaExecution) (attachment.AttachmentStore, func(attachment.ImageAttachmentRef) (attachment.ImageRequestTarget, error), error) {
	attachments, ok := cordis.Get(in.ctx, attachment.Key)
	if !ok || attachments == nil {
		return nil, nil, tools.NewToolContextUnavailableError("CUA screenshots require an attachment store", nil)
	}
	if configured := in.config.ScreenshotTarget; configured != nil {
		return attachments, func(image attachment.ImageAttachmentRef) (attachment.ImageRequestTarget, error) {
			return FixedScreenshotTarget(*configured, image), nil
		}, nil
	}
	a := execution.agent
	var provider, model string
	if header := a.Session().RequestHeader(); header != nil {
		provider, model = header.Config.Provider, header.Config.Model
	}
	if provider == "" {
		provider = a.Options().Provider
	}
	if model == "" {
		model = a.Options().Model
	}
	runtime, ok := cordis.Get(in.ctx, llm.Key)
	if provider == "" || model == "" || !ok || runtime == nil {
		return nil, nil, tools.NewToolContextUnavailableError("CUA screenshot model route could not be resolved", nil)
	}
	info, err := runtime.ResolveModelInfo(execution.signal, provider, model)
	if err != nil {
		return nil, nil, err
	}
	if err := throwIfAborted(execution.signal); err != nil {
		return nil, nil, err
	}
	if !slices.Contains(info.InputModalities, llm.ModalityImage) {
		return nil, nil, NewNativeError("MODEL_DOES_NOT_SUPPORT_IMAGES", `CUA screenshots require model "`+model+`" to declare image input`, nil)
	}
	return attachments, func(image attachment.ImageAttachmentRef) (attachment.ImageRequestTarget, error) {
		return runtime.ImageRequestTarget(provider, model, image)
	}, nil
}

func (in *installation) screenshot(request CuaOperation, execution cuaExecution, requestNative func() (json.RawMessage, error),
	confirmRead func(json.RawMessage)) (any, error) {
	signal := execution.signal
	attachments, target, err := in.screenshotTarget(execution)
	if err != nil {
		return nil, err
	}
	reply, err := requestNative()
	if err != nil {
		return nil, err
	}
	parsed, err := zParseJSON(NativeScreenshotResult, reply)
	if err != nil {
		return nil, err
	}
	screenshot := parsed.(*jsonObject)
	field := func(key string) any { v, _ := screenshot.Get(key); return v }
	windowID, _ := field("windowId").(string)
	requested, _ := request.stringParam("windowId")
	if windowID != requested {
		return nil, NewNativeError("NATIVE_PROTOCOL", "Native screenshot belongs to another window", nil)
	}
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	data, _ := field("data").(string)
	pixelWidth, _ := field("pixelWidth").(float64)
	pixelHeight, _ := field("pixelHeight").(float64)
	stage := func(name string, err error) error {
		if signal.Err() != nil {
			return abortReason(signal)
		}
		code := "SCREENSHOT_IMAGE_FAILED"
		if attachment.IsAttachmentError(err) {
			code, _ = harnesserror.CodeOf(err)
		}
		summary := sliceUTF16(err.Error(), 300)
		cause := ""
		if inner := errors.Unwrap(err); inner != nil {
			cause = " Cause: " + sliceUTF16(inner.Error(), 300)
		}
		return NewNativeError(code, fmt.Sprintf("Screenshot %s failed for window %s (%sx%s, %d encoded bytes): %s%s No screenshot was delivered; capture fresh state before using image coordinates.",
			name, windowID, jsNumber(pixelWidth), jsNumber(pixelHeight), len(data), summary, cause), err)
	}
	refs, err := attachment.AdmitEncodedImages(attachments, []attachment.EncodedImageAttachment{{Data: data, MediaType: attachment.ImageMediaType(field("mimeType").(string))}})
	if err != nil {
		return nil, stage("image admission", err)
	}
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	stored := refs[0]
	original := attachment.Dimensions{Width: stored.Width, Height: stored.Height}
	if stored.OriginalDimensions != nil {
		original = *stored.OriginalDimensions
	}
	if float64(original.Width) != pixelWidth || float64(original.Height) != pixelHeight {
		return nil, NewNativeError("NATIVE_PROTOCOL", "Native screenshot dimensions disagree with its decoded image", nil)
	}
	requestTarget, err := target(stored)
	if err != nil {
		return nil, stage("model image preparation", err)
	}
	image, err := attachments.ReadImageRequest(signal, stored, requestTarget)
	if err != nil {
		return nil, stage("model image preparation", err)
	}
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	if image.Width != stored.Width || image.Height != stored.Height {
		stored, err = attachments.SaveImage(attachment.SaveImageAttachment{Data: image.Data, MediaType: image.MediaType})
		if err != nil {
			return nil, stage("image storage", err)
		}
		if err := throwIfAborted(signal); err != nil {
			return nil, err
		}
	}
	bounds, _ := field("bounds").(*jsonObject)
	boundsWidth, _ := bounds.Get("width")
	boundsHeight, _ := bounds.Get("height")
	appHandle, _ := request.stringParam("appHandle")
	execution.coordinates.Screenshot(CuaAppHandle(appHandle), windowID, frameSize{boundsWidth.(float64), boundsHeight.(float64)},
		frameSize{float64(image.Width), float64(image.Height)})
	if confirmRead != nil {
		confirmRead(reply)
	}
	out := screenshot.Clone()
	out.Set("mimeType", string(image.MediaType))
	out.Set("data", base64.StdEncoding.EncodeToString(image.Data))
	out.Set("pixelWidth", float64(image.Width))
	out.Set("pixelHeight", float64(image.Height))
	out.Set("coordinateSpace", "screenshot-pixels")
	encoded, err := json.Marshal(stored)
	if err != nil {
		return nil, err
	}
	ref, _ := decodeJSON(encoded)
	out.Set("attachment", ref)
	return out, nil
}
