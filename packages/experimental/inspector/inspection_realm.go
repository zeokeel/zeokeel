// Port of DSH packages/experimental/inspector/src/shared/cdp/realm.ts and
// src/worker/inspection/realm.ts.
//
// Worker-owned lifecycle model for active Host and Client JavaScript realms.
// DSH backends are async because every operation crosses a transport; Go
// backends block on the same transports and report the same error strings.

package inspector

import (
	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// RuntimeExecutionContext selects a native execution context within one realm.
type RuntimeExecutionContext struct {
	// Kind is "numeric" or "unique".
	Kind string
	// NumericID is the CDP execution-context id ("numeric").
	NumericID float64
	// UniqueID is the globally unique execution-context id ("unique").
	UniqueID string
}

// RuntimeEvaluateRequest is an engine-independent evaluation request.
type RuntimeEvaluateRequest struct {
	// Expression is the source text.
	Expression string
	// Context selects a native sub-context.
	Context *RuntimeExecutionContext
	// ObjectGroup retains produced objects.
	ObjectGroup *string
	// IncludeCommandLineAPI exposes DevTools helpers.
	IncludeCommandLineAPI *bool
	// Silent suppresses Console output.
	Silent *bool
	// ReturnByValue serializes the value.
	ReturnByValue *bool
	// GeneratePreview adds a shallow preview.
	GeneratePreview *bool
	// UserGesture marks a user activation.
	UserGesture *bool
	// AwaitPromise awaits a returned promise.
	AwaitPromise *bool
	// DisableBreaks disables breakpoints while evaluating.
	DisableBreaks *bool
	// ReplMode enables REPL semantics.
	ReplMode *bool
	// AllowUnsafeEvalBlockedByCSP bypasses CSP (native only).
	AllowUnsafeEvalBlockedByCSP *bool
	// ThrowOnSideEffect rejects side effects.
	ThrowOnSideEffect *bool
	// SerializationOptions is forwarded to native engines.
	SerializationOptions sessionformat.Value
	// HasSerializationOptions reports SerializationOptions presence.
	HasSerializationOptions bool
	// TimeoutMs bounds the evaluation.
	TimeoutMs *float64
}

// RuntimeGetPropertiesRequest is a property enumeration request.
type RuntimeGetPropertiesRequest struct {
	// Handle is the backend object handle.
	Handle string
	// OwnProperties restricts to own properties.
	OwnProperties *bool
	// AccessorPropertiesOnly restricts to accessors.
	AccessorPropertiesOnly *bool
	// GeneratePreview adds previews.
	GeneratePreview *bool
	// NonIndexedPropertiesOnly omits indexed properties.
	NonIndexedPropertiesOnly *bool
}

// RuntimeCallArgument is one argument supplied to a function in a realm.
type RuntimeCallArgument struct {
	// Kind is "value", "unserializable", "object" or "undefined".
	Kind string
	// Value is the JSON value ("value") or text ("unserializable").
	Value sessionformat.Value
	// Handle is the backend handle ("object").
	Handle string
}

// RuntimeCallFunctionRequest invokes a function declaration in one realm.
type RuntimeCallFunctionRequest struct {
	// FunctionDeclaration is the function source.
	FunctionDeclaration string
	// Context selects a native sub-context.
	Context *RuntimeExecutionContext
	// Receiver is the `this` object.
	Receiver *string
	// Arguments are the invocation arguments.
	Arguments []RuntimeCallArgument
	// ObjectGroup retains produced objects.
	ObjectGroup *string
	// Silent suppresses Console output.
	Silent *bool
	// ReturnByValue serializes the value.
	ReturnByValue *bool
	// GeneratePreview adds a shallow preview.
	GeneratePreview *bool
	// UserGesture marks a user activation.
	UserGesture *bool
	// AwaitPromise awaits a returned promise.
	AwaitPromise *bool
	// ThrowOnSideEffect rejects side effects.
	ThrowOnSideEffect *bool
	// SerializationOptions is forwarded to native engines.
	SerializationOptions sessionformat.Value
	// HasSerializationOptions reports SerializationOptions presence.
	HasSerializationOptions bool
}

// RuntimeAwaitPromiseRequest awaits one retained promise.
type RuntimeAwaitPromiseRequest struct {
	// Promise is the backend promise handle.
	Promise string
	// ReturnByValue serializes the value.
	ReturnByValue *bool
	// GeneratePreview adds a shallow preview.
	GeneratePreview *bool
}

// RuntimeCallFrameEvaluationRequest evaluates an expression in one paused frame.
type RuntimeCallFrameEvaluationRequest struct {
	// CallFrameID is the realm call-frame identity.
	CallFrameID string
	// Expression is the source text.
	Expression string
	// ObjectGroup retains produced objects.
	ObjectGroup *string
	// IncludeCommandLineAPI exposes DevTools helpers.
	IncludeCommandLineAPI *bool
	// Silent suppresses Console output.
	Silent *bool
	// ReturnByValue serializes the value.
	ReturnByValue *bool
	// GeneratePreview adds a shallow preview.
	GeneratePreview *bool
	// ThrowOnSideEffect rejects side effects.
	ThrowOnSideEffect *bool
	// TimeoutMs bounds the evaluation.
	TimeoutMs *float64
}

// RuntimeDebuggerEnableRequest is the optional script-cache limit.
type RuntimeDebuggerEnableRequest struct {
	// MaxScriptsCacheSize is the native cache bound.
	MaxScriptsCacheSize *float64
}

// RuntimeDebuggerResumeRequest is the optional resume termination flag.
type RuntimeDebuggerResumeRequest struct {
	// TerminateOnResume terminates execution instead of resuming.
	TerminateOnResume *bool
}

// NativeProtocolNotification is a raw notification from a native engine.
type NativeProtocolNotification struct {
	// Method is the engine CDP method.
	Method string
	// Params are the raw parameters.
	Params *sessionformat.Object
}

// RuntimeBackend implements the closed Runtime operation set for one realm.
type RuntimeBackend interface {
	// Enable prepares Runtime events for one connection.
	Enable() error
	// Disable releases Runtime events and session state.
	Disable() error
	// Evaluate evaluates source text in the realm.
	Evaluate(request RuntimeEvaluateRequest) (RuntimeCompletion, error)
	// GetProperties enumerates one retained object's properties.
	GetProperties(request RuntimeGetPropertiesRequest) (RuntimeProperties, error)
	// CallFunction invokes a function declaration.
	CallFunction(request RuntimeCallFunctionRequest) (RuntimeCompletion, error)
	// AwaitPromise awaits one retained promise.
	AwaitPromise(request RuntimeAwaitPromiseRequest) (RuntimeCompletion, error)
	// GlobalLexicalScopeNames reads names in one global lexical scope.
	GlobalLexicalScopeNames(context *RuntimeExecutionContext) ([]string, error)
	// ReleaseObject releases one backend handle.
	ReleaseObject(handle string) error
	// ReleaseObjectGroup releases every handle retained under one group.
	ReleaseObjectGroup(group string) error
}

// ConsoleBackend is a realm Console event source.
type ConsoleBackend interface {
	// Subscribe observes Console and exception events.
	Subscribe(listener func(RuntimeConsoleBackendEvent)) func()
	// Clear clears backend-owned Console history.
	Clear() error
}

// SourceBackend is a realm script catalog.
type SourceBackend interface {
	// ListScripts returns every script known to the realm.
	ListScripts() ([]RuntimeScript, error)
	// GetScriptSource reads one script's complete source text.
	GetScriptSource(scriptKey string) (string, error)
	// GetSourceMap reads one script's source map, when present.
	GetSourceMap(scriptKey string) (*string, error)
	// Subscribe observes scripts discovered after the catalog read.
	Subscribe(listener func(RuntimeScript)) func()
}

// DebuggerBackend is an active JavaScript debugging backend.
type DebuggerBackend interface {
	// Enable enables debugger events for one connection.
	Enable(request RuntimeDebuggerEnableRequest) (*sessionformat.Object, error)
	// Disable disables debugger events for one connection.
	Disable() (*sessionformat.Object, error)
	// Pause pauses the realm.
	Pause() (*sessionformat.Object, error)
	// Resume resumes the realm.
	Resume(request RuntimeDebuggerResumeRequest) (*sessionformat.Object, error)
	// EvaluateOnCallFrame evaluates an expression in one paused frame.
	EvaluateOnCallFrame(request RuntimeCallFrameEvaluationRequest) (RuntimeCompletion, error)
	// Subscribe observes paused, resumed and breakpoint events.
	Subscribe(listener func(RuntimeDebuggerEvent)) func()
}

// NativeDomainBackend forwards explicit Host-native CDP domains.
type NativeDomainBackend interface {
	// Request executes one native protocol request.
	Request(method string, params *sessionformat.Object) (*sessionformat.Object, error)
	// Subscribe observes native protocol notifications.
	Subscribe(listener func(NativeProtocolNotification)) func()
}

// RealmCapability is an explicitly supported or unsupported realm capability.
type RealmCapability[Backend any] struct {
	// State is "supported" or "unsupported".
	State string
	// Backend is meaningful when State is "supported".
	Backend Backend
	// Reason explains an unsupported capability.
	Reason string
}

// SupportedCapability returns the supported capability form.
func SupportedCapability[Backend any](backend Backend) RealmCapability[Backend] {
	return RealmCapability[Backend]{State: "supported", Backend: backend}
}

// UnsupportedCapability returns the unsupported capability form.
func UnsupportedCapability[Backend any](reason string) RealmCapability[Backend] {
	return RealmCapability[Backend]{State: "unsupported", Reason: reason}
}

// InspectorRealmDescriptor is the stable description of one realm generation.
type InspectorRealmDescriptor struct {
	// RealmID is the Worker identity of this realm incarnation.
	RealmID string
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the active transport generation.
	Generation string
	// Kind is "host" or "client".
	Kind string
	// Label is the human-readable label.
	Label string
}

// InspectorRealmContext is the execution-context ownership for one realm.
type InspectorRealmContext struct {
	// Kind is "native" or "synthetic".
	Kind string
	// ID is the synthetic numeric context id.
	ID float64
	// UniqueID is the synthetic globally unique context id.
	UniqueID string
	// Origin is the Client origin.
	Origin string
}

// InspectorRealmCapabilities is the complete capability declaration for one
// inspected realm (DSH `InspectorRealmCapabilities`).
type InspectorRealmCapabilities struct {
	// Runtime lists the implemented Runtime operations.
	Runtime []string
	// Console lists the implemented Console operations.
	Console []string
	// Sources lists the implemented source operations.
	Sources []string
	// Debugger lists the implemented debugger operations.
	Debugger []string
}

// InspectorRealmSession is the capabilities bound to one realm and one DevTools
// connection.
type InspectorRealmSession struct {
	// Descriptor describes the realm generation.
	Descriptor InspectorRealmDescriptor
	// Context is the realm execution-context ownership.
	Context InspectorRealmContext
	// Runtime is the connection-local Runtime backend.
	Runtime RealmCapability[RuntimeBackend]
	// Console is the connection-local Console backend.
	Console RealmCapability[ConsoleBackend]
	// Sources is the connection-local script catalog.
	Sources RealmCapability[SourceBackend]
	// Debugger is the connection-local debugger backend.
	Debugger RealmCapability[DebuggerBackend]
	// NativeDomains is the explicit Host-native CDP adapter.
	NativeDomains RealmCapability[NativeDomainBackend]
	// Close releases every connection-owned backend resource.
	Close func()
}

// InspectorRealm is an active realm that can create isolated state for each
// DevTools connection.
type InspectorRealm interface {
	// Descriptor describes the realm generation.
	Descriptor() InspectorRealmDescriptor
	// Context is the realm execution-context ownership.
	Context() InspectorRealmContext
	// Capabilities is the declared operation set.
	Capabilities() InspectorRealmCapabilities
	// OpenSession opens isolated backend state for one DevTools connection.
	OpenSession() *InspectorRealmSession
}
