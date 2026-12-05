// Port of DSH packages/experimental/inspector/src/worker/realms/client/**.ts.
//
// Worker-side adapters that project one connected Client source generation
// into the common Runtime, Console, and source-catalog backends.

package inspector

import (
	"encoding/base64"
	"fmt"
	"sync"
	"unicode/utf8"
)

// clientRuntimeOperations are the Runtime operations a Client realm declares.
var clientRuntimeOperations = []string{
	"evaluate", "get-properties", "call-function", "await-promise",
	"release-object", "release-object-group", "global-lexical-scope-names",
}

// ClientScriptIdentity allocates one shared script identity namespace for all
// backends in a Client realm.
type ClientScriptIdentity struct {
	mutex         sync.Mutex
	contextID     float64
	publicByLocal map[string]string
}

// NewClientScriptIdentity creates the identity namespace for one context.
func NewClientScriptIdentity(contextID float64) *ClientScriptIdentity {
	return &ClientScriptIdentity{contextID: contextID, publicByLocal: map[string]string{}}
}

// ToRuntime converts a Client-local key to the realm's public script key.
func (i *ClientScriptIdentity) ToRuntime(localKey string) string {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	if key, ok := i.publicByLocal[localKey]; ok {
		return key
	}
	key := fmt.Sprintf("client:%d:%d", absFloat(i.contextID), len(i.publicByLocal)+1)
	i.publicByLocal[localKey] = key
	return key
}

func absFloat(value float64) int64 {
	if value < 0 {
		return int64(-value)
	}
	return int64(value)
}

// ClientInspectorRealm is an active Client realm exposed through the common
// Worker realm model.
type ClientInspectorRealm struct {
	target       *ClientRuntimeTarget
	descriptor   InspectorRealmDescriptor
	context      InspectorRealmContext
	capabilities InspectorRealmCapabilities
	scriptIDs    *ClientScriptIdentity
	runtime      *ClientRuntimeRouter
	sources      *ClientSourceRouter
}

// NewClientInspectorRealm creates the realm over one connected Client target.
func NewClientInspectorRealm(
	target *ClientRuntimeTarget,
	runtime *ClientRuntimeRouter,
	sources *ClientSourceRouter,
) *ClientInspectorRealm {
	realm := &ClientInspectorRealm{
		target: target, runtime: runtime, sources: sources,
		descriptor: InspectorRealmDescriptor{
			RealmID:  RandomUUID(),
			SourceID: target.Source.SourceID, Generation: target.Source.Generation,
			Kind: SourceKindClient, Label: target.Source.Label,
		},
		context: InspectorRealmContext{
			Kind: "synthetic", ID: target.ContextID, UniqueID: target.UniqueContextID,
			Origin: target.Capability.Origin,
		},
		scriptIDs: NewClientScriptIdentity(target.ContextID),
	}
	realm.capabilities = InspectorRealmCapabilities{
		Runtime:  clientRuntimeOperations,
		Console:  nil,
		Sources:  nil,
		Debugger: []string{},
	}
	if target.Source.Parsed.Console {
		realm.capabilities.Console = []string{"events", "exceptions", "clear"}
	}
	if target.Source.Parsed.Sources {
		realm.capabilities.Sources = []string{"catalog", "content", "source-map"}
	}
	return realm
}

// Target is the active source generation represented by this realm.
func (r *ClientInspectorRealm) Target() *ClientRuntimeTarget { return r.target }

// Descriptor describes the realm generation.
func (r *ClientInspectorRealm) Descriptor() InspectorRealmDescriptor { return r.descriptor }

// Context is the realm execution-context ownership.
func (r *ClientInspectorRealm) Context() InspectorRealmContext { return r.context }

// Capabilities is the declared operation set.
func (r *ClientInspectorRealm) Capabilities() InspectorRealmCapabilities { return r.capabilities }

// OpenSession opens one isolated set of Client backends for a DevTools
// connection.
func (r *ClientInspectorRealm) OpenSession() *InspectorRealmSession {
	runtimeSessionID := RandomUUID()
	sourceSessionID := RandomUUID()
	runtimeBackend := &ClientRuntimeBackend{
		target: r.target, sessionID: runtimeSessionID, router: r.runtime, scriptIDs: r.scriptIDs,
	}
	session := &InspectorRealmSession{
		Descriptor: r.descriptor,
		Context:    r.context,
		Runtime:    SupportedCapability[RuntimeBackend](runtimeBackend),
		Debugger: UnsupportedCapability[DebuggerBackend](
			"Client native debugging is unavailable"),
		NativeDomains: UnsupportedCapability[NativeDomainBackend](
			"Client realm has no native CDP transport"),
	}
	var console *ClientConsoleBackend
	if r.target.Source.Parsed.Console {
		console = &ClientConsoleBackend{
			target: r.target, sessionID: runtimeSessionID, router: r.runtime, scriptIDs: r.scriptIDs,
		}
		session.Console = SupportedCapability[ConsoleBackend](console)
	} else {
		session.Console = UnsupportedCapability[ConsoleBackend](
			"Client source does not provide Console events")
	}
	var sources *ClientSourceBackend
	if r.target.Source.Parsed.Sources {
		sources = &ClientSourceBackend{
			target: r.target, sessionID: sourceSessionID, router: r.sources, scriptIDs: r.scriptIDs,
		}
		session.Sources = SupportedCapability[SourceBackend](sources)
	} else {
		session.Sources = UnsupportedCapability[SourceBackend](
			"Client source does not provide a script catalog")
	}
	session.Close = func() {
		if console != nil {
			console.Close()
		}
		if sources != nil {
			sources.Close()
		}
		runtimeBackend.Close()
	}
	return session
}

// ClientRuntimeBackend adapts one connection-local Client Runtime session to
// the common backend API.
type ClientRuntimeBackend struct {
	target    *ClientRuntimeTarget
	sessionID string
	router    *ClientRuntimeRouter
	scriptIDs *ClientScriptIdentity
	mutex     sync.Mutex
	closed    bool
}

// Enable prepares Runtime state for this connection.
func (b *ClientRuntimeBackend) Enable() error { return nil }

// Disable releases this connection's Runtime session.
func (b *ClientRuntimeBackend) Disable() error {
	b.router.CloseTargetSession(b.target, b.sessionID)
	return nil
}

// Evaluate evaluates source text in the Client realm.
func (b *ClientRuntimeBackend) Evaluate(request RuntimeEvaluateRequest) (RuntimeCompletion, error) {
	if err := assertClientEvaluationOptions(request); err != nil {
		return RuntimeCompletion{}, err
	}
	command := ClientRuntimeCommand{
		Op: "evaluate", Expression: request.Expression,
		ObjectGroup: request.ObjectGroup, IncludeCommandLineAPI: request.IncludeCommandLineAPI,
		Silent: request.Silent, ReturnByValue: request.ReturnByValue,
		GeneratePreview: request.GeneratePreview, UserGesture: request.UserGesture,
		AwaitPromise: request.AwaitPromise, DisableBreaks: request.DisableBreaks,
		ReplMode: request.ReplMode, AllowUnsafeEvalBlockedByCSP: request.AllowUnsafeEvalBlockedByCSP,
		TimeoutMs: request.TimeoutMs,
	}
	result, err := b.request(command)
	if err != nil {
		return RuntimeCompletion{}, err
	}
	return clientCompletion(result, b.scriptIDs)
}

// GetProperties enumerates one retained Client object's properties.
func (b *ClientRuntimeBackend) GetProperties(request RuntimeGetPropertiesRequest) (RuntimeProperties, error) {
	command := ClientRuntimeCommand{
		Op: "get-properties", Handle: request.Handle,
		OwnProperties: request.OwnProperties, AccessorPropertiesOnly: request.AccessorPropertiesOnly,
		GeneratePreview: request.GeneratePreview, NonIndexedPropertiesOnly: request.NonIndexedPropertiesOnly,
	}
	result, err := b.request(command)
	if err != nil {
		return RuntimeProperties{}, err
	}
	properties := RuntimeProperties{
		Properties:         make([]RuntimePropertyDescriptor, len(result.Properties)),
		InternalProperties: make([]RuntimeInternalPropertyDescriptor, len(result.InternalProperties)),
		ExceptionDetails:   result.ExceptionDetails,
	}
	for index, property := range result.Properties {
		properties.Properties[index] = clientProperty(property, b.scriptIDs)
	}
	for index, property := range result.InternalProperties {
		properties.InternalProperties[index] = clientInternalProperty(property, b.scriptIDs)
	}
	if !result.HasInternalProperties {
		properties.InternalProperties = nil
	}
	return properties, nil
}

// CallFunction invokes a function declaration in the Client realm.
func (b *ClientRuntimeBackend) CallFunction(request RuntimeCallFunctionRequest) (RuntimeCompletion, error) {
	if err := assertClientCallOptions(request); err != nil {
		return RuntimeCompletion{}, err
	}
	command := ClientRuntimeCommand{
		Op: "call-function", FunctionDeclaration: request.FunctionDeclaration,
		ObjectGroup: request.ObjectGroup, Silent: request.Silent,
		ReturnByValue: request.ReturnByValue, GeneratePreview: request.GeneratePreview,
		AwaitPromise: request.AwaitPromise,
	}
	if request.Receiver != nil {
		command.Receiver = request.Receiver
	}
	if request.Arguments != nil {
		command.HasArguments = true
		command.Arguments = make([]ClientCallArgument, len(request.Arguments))
		for index, argument := range request.Arguments {
			if argument.Kind == "object" {
				handle := argument.Handle
				command.Arguments[index] = ClientCallArgument{Kind: "object", Handle: handle}
				continue
			}
			command.Arguments[index] = ClientCallArgument{Kind: argument.Kind, Value: argument.Value}
		}
	}
	result, err := b.request(command)
	if err != nil {
		return RuntimeCompletion{}, err
	}
	return clientCompletion(result, b.scriptIDs)
}

// AwaitPromise awaits one retained Client promise.
func (b *ClientRuntimeBackend) AwaitPromise(request RuntimeAwaitPromiseRequest) (RuntimeCompletion, error) {
	command := ClientRuntimeCommand{
		Op: "await-promise", Promise: request.Promise,
		ReturnByValue: request.ReturnByValue, GeneratePreview: request.GeneratePreview,
	}
	result, err := b.request(command)
	if err != nil {
		return RuntimeCompletion{}, err
	}
	return clientCompletion(result, b.scriptIDs)
}

// GlobalLexicalScopeNames reads names in the Client global lexical scope.
func (b *ClientRuntimeBackend) GlobalLexicalScopeNames(context *RuntimeExecutionContext) ([]string, error) {
	if context != nil {
		return nil, fmt.Errorf("Client Runtime does not support native execution contexts")
	}
	result, err := b.request(ClientRuntimeCommand{Op: "global-lexical-scope-names"})
	if err != nil {
		return nil, err
	}
	return result.Names, nil
}

// ReleaseObject releases one Client object handle.
func (b *ClientRuntimeBackend) ReleaseObject(handle string) error {
	_, err := b.request(ClientRuntimeCommand{Op: "release-object", Handle: handle})
	return err
}

// ReleaseObjectGroup releases every Client object under one group.
func (b *ClientRuntimeBackend) ReleaseObjectGroup(group string) error {
	value := group
	_, err := b.request(ClientRuntimeCommand{Op: "release-object-group", ObjectGroup: &value})
	return err
}

// Close closes this connection's session and rejects further requests.
func (b *ClientRuntimeBackend) Close() {
	b.mutex.Lock()
	if b.closed {
		b.mutex.Unlock()
		return
	}
	b.closed = true
	b.mutex.Unlock()
	b.router.CloseTargetSession(b.target, b.sessionID)
}

func (b *ClientRuntimeBackend) request(command ClientRuntimeCommand) (ClientRuntimeResult, error) {
	b.mutex.Lock()
	closed := b.closed
	b.mutex.Unlock()
	if closed {
		return ClientRuntimeResult{}, fmt.Errorf("Client realm session is closed")
	}
	result, err := b.router.Request(b.target, b.sessionID, command)
	if err != nil {
		return ClientRuntimeResult{}, err
	}
	if result.Op != command.Op {
		return ClientRuntimeResult{}, fmt.Errorf("Client Runtime returned %s for %s", result.Op, command.Op)
	}
	return result, nil
}

// ClientConsoleBackend adapts session-local Client Console events to common
// Runtime values.
type ClientConsoleBackend struct {
	target    *ClientRuntimeTarget
	sessionID string
	router    *ClientRuntimeRouter
	scriptIDs *ClientScriptIdentity
	mutex     sync.Mutex
	disposers map[*clientConsoleDisposer]struct{}
}

// clientConsoleDisposer carries one idempotent Console subscription disposer.
type clientConsoleDisposer struct {
	dispose func()
}

// Subscribe observes Client Console and exception events.
func (b *ClientConsoleBackend) Subscribe(listener func(RuntimeConsoleBackendEvent)) func() {
	dispose, err := b.router.SubscribeConsole(b.target, b.sessionID, func(event RuntimeConsoleBackendEvent) {
		listener(clientConsoleEvent(event, b.scriptIDs))
	})
	if err != nil {
		return func() {}
	}
	entry := &clientConsoleDisposer{dispose: dispose}
	b.mutex.Lock()
	if b.disposers == nil {
		b.disposers = map[*clientConsoleDisposer]struct{}{}
	}
	b.disposers[entry] = struct{}{}
	b.mutex.Unlock()
	return func() {
		b.mutex.Lock()
		_, active := b.disposers[entry]
		delete(b.disposers, entry)
		b.mutex.Unlock()
		if active {
			entry.dispose()
		}
	}
}

// Clear clears backend-owned Console history.
func (b *ClientConsoleBackend) Clear() error { return nil }

// Close disables every active Console subscription for this connection.
func (b *ClientConsoleBackend) Close() {
	b.mutex.Lock()
	entries := make([]*clientConsoleDisposer, 0, len(b.disposers))
	for entry := range b.disposers {
		entries = append(entries, entry)
	}
	b.disposers = map[*clientConsoleDisposer]struct{}{}
	b.mutex.Unlock()
	for _, entry := range entries {
		entry.dispose()
	}
}

// ClientSourceBackend presents one Client bundle catalog through the common
// read-only source model.
type ClientSourceBackend struct {
	target    *ClientRuntimeTarget
	sessionID string
	router    *ClientSourceRouter
	scriptIDs *ClientScriptIdentity
	mutex     sync.Mutex
	routes    map[string]string
	catalog   []RuntimeScript
	loaded    bool
	closed    bool
}

// ListScripts returns the Client script catalog.
func (b *ClientSourceBackend) ListScripts() ([]RuntimeScript, error) {
	b.mutex.Lock()
	closed := b.closed
	loaded := b.loaded
	catalog := b.catalog
	b.mutex.Unlock()
	if closed {
		return nil, fmt.Errorf("Client source session is closed")
	}
	if loaded {
		return catalog, nil
	}
	result, err := b.router.Request(b.target.Source, b.sessionID, ClientSourceCommand{Op: "list-scripts"})
	if err != nil {
		return nil, err
	}
	if result.Op != "list-scripts" {
		return nil, fmt.Errorf("Client source returned %s for list-scripts", result.Op)
	}
	b.mutex.Lock()
	if b.routes == nil {
		b.routes = map[string]string{}
	}
	scripts := make([]RuntimeScript, len(result.Scripts))
	for index, script := range result.Scripts {
		localKey := script.ScriptKey
		publicKey := b.scriptIDs.ToRuntime(localKey)
		contextID := int64(b.target.ContextID)
		script.ScriptKey = publicKey
		script.ExecutionContextID = &contextID
		b.routes[publicKey] = localKey
		scripts[index] = script
	}
	b.catalog = scripts
	b.loaded = true
	b.mutex.Unlock()
	return scripts, nil
}

// GetScriptSource reads one Client script's complete source text.
func (b *ClientSourceBackend) GetScriptSource(scriptKey string) (string, error) {
	localKey, err := b.route(scriptKey)
	if err != nil {
		return "", err
	}
	source, err := b.read(localKey, "source")
	if err != nil {
		return "", err
	}
	if source == nil {
		return "", fmt.Errorf("Client script source is unavailable")
	}
	return *source, nil
}

// GetSourceMap reads one Client script's source map, when present.
func (b *ClientSourceBackend) GetSourceMap(scriptKey string) (*string, error) {
	localKey, err := b.route(scriptKey)
	if err != nil {
		return nil, err
	}
	return b.read(localKey, "source-map")
}

// Subscribe observes newly discovered scripts.
func (b *ClientSourceBackend) Subscribe(func(RuntimeScript)) func() { return func() {} }

// Close rejects pending reads owned by this DevTools connection.
func (b *ClientSourceBackend) Close() {
	b.mutex.Lock()
	if b.closed {
		b.mutex.Unlock()
		return
	}
	b.closed = true
	b.routes = map[string]string{}
	b.catalog = nil
	b.mutex.Unlock()
	b.router.CloseSession(b.target.Source, b.sessionID)
}

func (b *ClientSourceBackend) route(scriptKey string) (string, error) {
	if _, err := b.ListScripts(); err != nil {
		return "", err
	}
	b.mutex.Lock()
	localKey, ok := b.routes[scriptKey]
	b.mutex.Unlock()
	if !ok {
		return "", fmt.Errorf("Client script is no longer available")
	}
	return localKey, nil
}

func (b *ClientSourceBackend) read(scriptKey string, content string) (*string, error) {
	var chunks []byte
	var offset int64
	for {
		result, err := b.router.Request(b.target.Source, b.sessionID, ClientSourceCommand{
			Op: "get-content-chunk", ScriptKey: scriptKey, Content: content,
			Offset: offset, MaxBytes: b.router.ChunkBytes(),
		})
		if err != nil {
			return nil, err
		}
		if result.Op != "get-content-chunk" {
			return nil, fmt.Errorf("Client source returned %s for get-content-chunk", result.Op)
		}
		if !result.Available {
			return nil, nil
		}
		bytes, err := base64.StdEncoding.DecodeString(result.Data)
		if err != nil {
			return nil, fmt.Errorf("Client source returned an invalid content chunk")
		}
		if int64(len(bytes)) > b.router.ChunkBytes() ||
			result.NextOffset != offset+int64(len(bytes)) ||
			(!result.EOF && result.NextOffset == offset) ||
			result.NextOffset > int64(b.router.MaxContentBytes()) {
			return nil, fmt.Errorf("Client source returned an invalid content chunk")
		}
		chunks = append(chunks, bytes...)
		offset = result.NextOffset
		if result.EOF {
			break
		}
	}
	if !utf8.Valid(chunks) {
		return nil, fmt.Errorf("Client source returned invalid UTF-8")
	}
	text := string(chunks)
	return &text, nil
}

// clientCompletion converts one Client completion and all nested objects.
func clientCompletion(result ClientRuntimeResult, scriptIDs *ClientScriptIdentity) (RuntimeCompletion, error) {
	if result.Completion == nil {
		return RuntimeCompletion{}, fmt.Errorf("Client Runtime returned %s without a completion", result.Op)
	}
	completion := RuntimeCompletion{Result: clientRemoteObject(result.Completion.Result, scriptIDs)}
	if result.Completion.ExceptionDetails != nil {
		details := clientException(*result.Completion.ExceptionDetails, scriptIDs)
		completion.ExceptionDetails = &details
	}
	return completion, nil
}

func clientProperty(
	value RuntimePropertyDescriptor,
	scriptIDs *ClientScriptIdentity,
) RuntimePropertyDescriptor {
	descriptor := value
	if value.Value != nil {
		remote := clientRemoteObject(*value.Value, scriptIDs)
		descriptor.Value = &remote
	}
	if value.Get != nil {
		remote := clientRemoteObject(*value.Get, scriptIDs)
		descriptor.Get = &remote
	}
	if value.Set != nil {
		remote := clientRemoteObject(*value.Set, scriptIDs)
		descriptor.Set = &remote
	}
	if value.Symbol != nil {
		remote := clientRemoteObject(*value.Symbol, scriptIDs)
		descriptor.Symbol = &remote
	}
	return descriptor
}

func clientInternalProperty(
	value RuntimeInternalPropertyDescriptor,
	scriptIDs *ClientScriptIdentity,
) RuntimeInternalPropertyDescriptor {
	descriptor := value
	if value.Value != nil {
		remote := clientRemoteObject(*value.Value, scriptIDs)
		descriptor.Value = &remote
	}
	return descriptor
}

func clientException(
	value RuntimeExceptionDetails,
	scriptIDs *ClientScriptIdentity,
) RuntimeExceptionDetails {
	details := value
	if value.StackTrace != nil {
		stack := clientStackTrace(*value.StackTrace, scriptIDs)
		details.StackTrace = &stack
	}
	if value.Exception != nil {
		remote := clientRemoteObject(*value.Exception, scriptIDs)
		details.Exception = &remote
	}
	return details
}

func clientConsoleEvent(
	value RuntimeConsoleBackendEvent,
	scriptIDs *ClientScriptIdentity,
) RuntimeConsoleBackendEvent {
	if value.Type == "console-api" && value.API != nil {
		event := *value.API
		arguments := make([]RuntimeRemoteObject, len(event.Arguments))
		for index, argument := range event.Arguments {
			arguments[index] = clientRemoteObject(argument, scriptIDs)
		}
		event.Arguments = arguments
		if value.API.StackTrace != nil {
			stack := clientStackTrace(*value.API.StackTrace, scriptIDs)
			event.StackTrace = &stack
		}
		return RuntimeConsoleBackendEvent{Type: value.Type, API: &event}
	}
	if value.Exception != nil {
		event := *value.Exception
		event.Details = clientException(event.Details, scriptIDs)
		return RuntimeConsoleBackendEvent{Type: value.Type, Exception: &event}
	}
	return value
}

func clientRemoteObject(value RuntimeRemoteObject, scriptIDs *ClientScriptIdentity) RuntimeRemoteObject {
	remote := value
	if value.SemanticReference != nil {
		reference := *value.SemanticReference
		remote.SemanticReference = &reference
	}
	return remote
}

func clientStackTrace(value RuntimeStackTrace, scriptIDs *ClientScriptIdentity) RuntimeStackTrace {
	stack := value
	stack.CallFrames = make([]RuntimeCallFrame, len(value.CallFrames))
	for index, frame := range value.CallFrames {
		if frame.ScriptKey != nil {
			mapped := scriptIDs.ToRuntime(*frame.ScriptKey)
			frame.ScriptKey = &mapped
		}
		stack.CallFrames[index] = frame
	}
	if value.Parent != nil {
		parent := clientStackTrace(*value.Parent, scriptIDs)
		stack.Parent = &parent
	}
	return stack
}

func assertClientEvaluationOptions(request RuntimeEvaluateRequest) error {
	if request.Context != nil {
		return fmt.Errorf("Client Runtime does not support native execution contexts")
	}
	if request.ThrowOnSideEffect != nil && *request.ThrowOnSideEffect {
		return fmt.Errorf("Client Runtime does not support throwOnSideEffect")
	}
	if request.HasSerializationOptions {
		return fmt.Errorf("Client Runtime does not support serializationOptions")
	}
	if request.DisableBreaks != nil && *request.DisableBreaks {
		return fmt.Errorf("Client Runtime does not support disableBreaks")
	}
	if request.AllowUnsafeEvalBlockedByCSP != nil && *request.AllowUnsafeEvalBlockedByCSP {
		return fmt.Errorf("Client Runtime cannot bypass the page Content Security Policy")
	}
	if request.TimeoutMs != nil && (request.AwaitPromise == nil || !*request.AwaitPromise) {
		return fmt.Errorf("Client Runtime supports timeout only when awaitPromise is enabled")
	}
	return nil
}

func assertClientCallOptions(request RuntimeCallFunctionRequest) error {
	if request.Context != nil {
		return fmt.Errorf("Client Runtime does not support native execution contexts")
	}
	if request.ThrowOnSideEffect != nil && *request.ThrowOnSideEffect {
		return fmt.Errorf("Client Runtime does not support throwOnSideEffect")
	}
	if request.HasSerializationOptions {
		return fmt.Errorf("Client Runtime does not support serializationOptions")
	}
	if request.UserGesture != nil && *request.UserGesture {
		return fmt.Errorf("Client Runtime does not support userGesture")
	}
	return nil
}
