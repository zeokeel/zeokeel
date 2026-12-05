// Port of DSH packages/experimental/inspector/src/shared/cdp/{remote-object,
// property,errors,operations,console,sources,debugger}.ts and the CDP
// projections owned by src/worker/cdp/domains/runtime/object-table.ts and
// src/worker/cdp/domains/debugger/projector.ts.
//
// Realm-neutral values. Backends fill these types; the CDP adapters project
// them into DevTools shapes in DSH's field order.

package inspector

import (
	"fmt"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// Runtime remote-object types accepted on the wire.
const (
	RuntimeTypeObject    = "object"
	RuntimeTypeFunction  = "function"
	RuntimeTypeUndefined = "undefined"
	RuntimeTypeString    = "string"
	RuntimeTypeNumber    = "number"
	RuntimeTypeBoolean   = "boolean"
	RuntimeTypeSymbol    = "symbol"
	RuntimeTypeBigint    = "bigint"
)

// Runtime remote-object subtype hints.
const (
	RuntimeSubtypeArray           = "array"
	RuntimeSubtypeNull            = "null"
	RuntimeSubtypeNode            = "node"
	RuntimeSubtypeRegexp          = "regexp"
	RuntimeSubtypeDate            = "date"
	RuntimeSubtypeMap             = "map"
	RuntimeSubtypeSet             = "set"
	RuntimeSubtypeWeakmap         = "weakmap"
	RuntimeSubtypeWeakset         = "weakset"
	RuntimeSubtypeIterator        = "iterator"
	RuntimeSubtypeGenerator       = "generator"
	RuntimeSubtypeError           = "error"
	RuntimeSubtypeProxy           = "proxy"
	RuntimeSubtypePromise         = "promise"
	RuntimeSubtypeTypedarray      = "typedarray"
	RuntimeSubtypeArraybuffer     = "arraybuffer"
	RuntimeSubtypeDataview        = "dataview"
	RuntimeSubtypeWebassemblymem  = "webassemblymemory"
	RuntimeSubtypeWasmvalue       = "wasmvalue"
	RuntimeSubtypeAccessorPreview = "accessor"
)

var runtimeRemoteObjectTypes = map[string]struct{}{
	RuntimeTypeObject: {}, RuntimeTypeFunction: {}, RuntimeTypeUndefined: {}, RuntimeTypeString: {},
	RuntimeTypeNumber: {}, RuntimeTypeBoolean: {}, RuntimeTypeSymbol: {}, RuntimeTypeBigint: {},
}

var runtimeRemoteObjectSubtypes = map[string]struct{}{
	RuntimeSubtypeArray: {}, RuntimeSubtypeNull: {}, RuntimeSubtypeNode: {}, RuntimeSubtypeRegexp: {},
	RuntimeSubtypeDate: {}, RuntimeSubtypeMap: {}, RuntimeSubtypeSet: {}, RuntimeSubtypeWeakmap: {},
	RuntimeSubtypeWeakset: {}, RuntimeSubtypeIterator: {}, RuntimeSubtypeGenerator: {}, RuntimeSubtypeError: {},
	RuntimeSubtypeProxy: {}, RuntimeSubtypePromise: {}, RuntimeSubtypeTypedarray: {}, RuntimeSubtypeArraybuffer: {},
	RuntimeSubtypeDataview: {}, RuntimeSubtypeWebassemblymem: {}, RuntimeSubtypeWasmvalue: {},
}

// RuntimeConsoleTypes are the Console API categories CDP Runtime exposes.
var RuntimeConsoleTypes = map[string]struct{}{
	"log": {}, "debug": {}, "info": {}, "error": {}, "warning": {}, "dir": {}, "dirxml": {}, "table": {},
	"trace": {}, "clear": {}, "startGroup": {}, "startGroupCollapsed": {}, "endGroup": {}, "assert": {},
	"profile": {}, "profileEnd": {}, "count": {}, "timeEnd": {},
}

// InspectorObjectReference is the wire-safe identity of one live object; the
// source generation supplies the realm identity.
type InspectorObjectReference struct {
	// RegistryID names the realm object table.
	RegistryID string
	// Handle is the registry-stable object handle.
	Handle string
}

// Object renders the reference in DSH field order.
func (r InspectorObjectReference) Object() *sessionformat.Object {
	return sessionformat.NewObject("registryId", r.RegistryID, "handle", r.Handle)
}

// ParseInspectorObjectReference decodes one source-local live-object reference.
func ParseInspectorObjectReference(value sessionformat.Value) (InspectorObjectReference, error) {
	record, err := ExactObject(value, []string{"registryId", "handle"}, "object reference")
	if err != nil {
		return InspectorObjectReference{}, err
	}
	registryID, err := WireID[struct{ RegistryID string }](record.At("registryId"), "registryId")
	if err != nil {
		return InspectorObjectReference{}, err
	}
	handle, err := WireID[struct{ Handle string }](record.At("handle"), "handle")
	if err != nil {
		return InspectorObjectReference{}, err
	}
	return InspectorObjectReference{RegistryID: registryID, Handle: handle}, nil
}

// RuntimePropertyPreview is a shallow property rendered inline by DevTools.
type RuntimePropertyPreview struct {
	// Name is the property name.
	Name string
	// Type is a Runtime type or "accessor".
	Type string
	// Value is the rendered value text.
	Value *string
	// ValuePreview is a nested shallow preview.
	ValuePreview *RuntimeObjectPreview
	// Subtype is an optional subtype hint.
	Subtype *string
}

// Object renders the preview entry in DSH field order.
func (p RuntimePropertyPreview) Object() *sessionformat.Object {
	object := sessionformat.NewObject("name", p.Name, "type", p.Type)
	if p.Value != nil {
		object.Set("value", *p.Value)
	}
	if p.ValuePreview != nil {
		object.Set("valuePreview", p.ValuePreview.Object())
	}
	if p.Subtype != nil {
		object.Set("subtype", *p.Subtype)
	}
	return object
}

// RuntimeObjectPreview is a shallow object rendering without live references.
type RuntimeObjectPreview struct {
	// Type is the value type.
	Type string
	// Subtype is an optional subtype hint.
	Subtype *string
	// Description is the rendered description.
	Description *string
	// Overflow reports omitted properties.
	Overflow bool
	// Properties are the retained preview entries.
	Properties []RuntimePropertyPreview
}

// Object renders the preview in DSH field order.
func (p RuntimeObjectPreview) Object() *sessionformat.Object {
	properties := make([]sessionformat.Value, len(p.Properties))
	for index, property := range p.Properties {
		properties[index] = property.Object()
	}
	object := sessionformat.NewObject("type", p.Type)
	if p.Subtype != nil {
		object.Set("subtype", *p.Subtype)
	}
	if p.Description != nil {
		object.Set("description", *p.Description)
	}
	object.Set("overflow", p.Overflow)
	object.Set("properties", properties)
	return object
}

// RuntimeRemoteObjectDescriptor is the engine-independent description of one
// JavaScript value.
type RuntimeRemoteObjectDescriptor struct {
	// Type is the value type.
	Type string
	// Subtype is an optional subtype hint.
	Subtype *string
	// ClassName is the constructor name.
	ClassName *string
	// Value is the JSON value returned by value (absent when HasValue is false).
	Value sessionformat.Value
	// HasValue reports whether Value is meaningful (JSON null included).
	HasValue bool
	// UnserializableValue carries NaN, Infinity, -0 and bigint text.
	UnserializableValue *string
	// Description is the engine rendering.
	Description *string
	// Preview is the optional shallow preview.
	Preview *RuntimeObjectPreview
}

// Object renders the descriptor in DSH field order.
func (d RuntimeRemoteObjectDescriptor) Object() *sessionformat.Object {
	object := sessionformat.NewObject("type", d.Type)
	if d.Subtype != nil {
		object.Set("subtype", *d.Subtype)
	}
	if d.ClassName != nil {
		object.Set("className", *d.ClassName)
	}
	if d.HasValue {
		object.Set("value", d.Value)
	}
	if d.UnserializableValue != nil {
		object.Set("unserializableValue", *d.UnserializableValue)
	}
	if d.Description != nil {
		object.Set("description", *d.Description)
	}
	if d.Preview != nil {
		object.Set("preview", d.Preview.Object())
	}
	return object
}

// RuntimeRemoteObject is a realm-neutral value plus optional backend handle and
// Cordis semantic identity.
type RuntimeRemoteObject struct {
	// Descriptor describes the value.
	Descriptor RuntimeRemoteObjectDescriptor
	// Handle is the backend-owned handle (empty when not retained).
	Handle string
	// SemanticReference names a retained Cordis object.
	SemanticReference *InspectorObjectReference
}

// RuntimeCallFrame is one source location in a Runtime exception stack.
type RuntimeCallFrame struct {
	// FunctionName is the JS function name.
	FunctionName string
	// ScriptKey is the optional realm script identity.
	ScriptKey *string
	// URL is the script URL.
	URL string
	// LineNumber is zero-based.
	LineNumber int64
	// ColumnNumber is zero-based.
	ColumnNumber int64
}

// RuntimeStackTrace is JavaScript stack information independent of a CDP
// Debugger script id.
type RuntimeStackTrace struct {
	// Description is the engine rendering.
	Description *string
	// CallFrames are the stack entries from innermost outwards.
	CallFrames []RuntimeCallFrame
	// Parent continues an asynchronous stack.
	Parent *RuntimeStackTrace
}

// RuntimeExceptionDetails is a JavaScript exception produced while executing
// one Runtime command.
type RuntimeExceptionDetails struct {
	// Text is the exception summary.
	Text string
	// LineNumber is zero-based.
	LineNumber int64
	// ColumnNumber is zero-based.
	ColumnNumber int64
	// URL is the script URL.
	URL *string
	// StackTrace is the optional JS stack.
	StackTrace *RuntimeStackTrace
	// Exception is the thrown value.
	Exception *RuntimeRemoteObject
}

// RuntimePropertyDescriptor is one JavaScript data or accessor descriptor.
type RuntimePropertyDescriptor struct {
	// Name is the property name.
	Name string
	// Value is the data value.
	Value *RuntimeRemoteObject
	// Writable is the data descriptor writability.
	Writable *bool
	// Get is the accessor getter.
	Get *RuntimeRemoteObject
	// Set is the accessor setter.
	Set *RuntimeRemoteObject
	// Configurable is required by CDP.
	Configurable bool
	// Enumerable is required by CDP.
	Enumerable bool
	// WasThrown reports an accessor that threw.
	WasThrown *bool
	// IsOwn reports own-property enumeration.
	IsOwn *bool
	// Symbol is the property symbol.
	Symbol *RuntimeRemoteObject
}

// RuntimeInternalPropertyDescriptor is one engine-owned property such as
// [[Prototype]].
type RuntimeInternalPropertyDescriptor struct {
	// Name is the engine property name.
	Name string
	// Value is the property value.
	Value *RuntimeRemoteObject
}

// RuntimePrivatePropertyDescriptor is one engine private property.
type RuntimePrivatePropertyDescriptor struct {
	// Name is the private property name.
	Name string
	// Value is the data value.
	Value *RuntimeRemoteObject
	// Get is the accessor getter.
	Get *RuntimeRemoteObject
	// Set is the accessor setter.
	Set *RuntimeRemoteObject
}

// RuntimeCompletion is the shared result of evaluation, calls and awaits.
type RuntimeCompletion struct {
	// Result is the produced value.
	Result RuntimeRemoteObject
	// ExceptionDetails is set for a JavaScript exception.
	ExceptionDetails *RuntimeExceptionDetails
}

// RuntimeProperties is the shared result of property enumeration.
type RuntimeProperties struct {
	// Properties are the ordinary descriptors.
	Properties []RuntimePropertyDescriptor
	// InternalProperties are engine-owned descriptors.
	InternalProperties []RuntimeInternalPropertyDescriptor
	// PrivateProperties are engine private descriptors.
	PrivateProperties []RuntimePrivatePropertyDescriptor
	// ExceptionDetails reports a thrown exception.
	ExceptionDetails *RuntimeExceptionDetails
}

// RuntimeScript is one script visible in a realm source catalog.
type RuntimeScript struct {
	// ScriptKey is the realm-wide script identity.
	ScriptKey string
	// URL is the script URL.
	URL string
	// Hash is the V8 content hash.
	Hash string
	// BuildID is the optional build identity.
	BuildID *string
	// SourceMapURL is the optional source map location.
	SourceMapURL *string
	// StartLine is the script start line.
	StartLine int64
	// StartColumn is the script start column.
	StartColumn int64
	// EndLine is the script end line.
	EndLine int64
	// EndColumn is the script end column.
	EndColumn int64
	// ExecutionContextID is the owning CDP execution context.
	ExecutionContextID *int64
	// IsModule reports an ES module.
	IsModule *bool
	// Length is the script length in characters.
	Length *int64
}

// RuntimeConsoleEvent is one Console API call in a realm.
type RuntimeConsoleEvent struct {
	// Type is the Console API category.
	Type string
	// Arguments are the printed values.
	Arguments []RuntimeRemoteObject
	// Timestamp is milliseconds since the realm time origin.
	Timestamp float64
	// ContextID is the owning execution context.
	ContextID *int64
	// StackTrace is the call site.
	StackTrace *RuntimeStackTrace
}

// RuntimeExceptionEvent is one uncaught exception observed in a realm.
type RuntimeExceptionEvent struct {
	// Timestamp is milliseconds since the realm time origin.
	Timestamp float64
	// ContextID is the owning execution context.
	ContextID *int64
	// Details describes the exception.
	Details RuntimeExceptionDetails
}

// RuntimeConsoleBackendEvent is one Console or exception event.
type RuntimeConsoleBackendEvent struct {
	// Type is "console-api" or "exception".
	Type string
	// API is set for console-api events.
	API *RuntimeConsoleEvent
	// Exception is set for exception events.
	Exception *RuntimeExceptionEvent
}

// RuntimeDebuggerLocation is one source location independent of CDP ids.
type RuntimeDebuggerLocation struct {
	// ScriptKey is the realm script identity.
	ScriptKey string
	// LineNumber is zero-based.
	LineNumber int64
	// ColumnNumber is the optional zero-based column.
	ColumnNumber *int64
}

// RuntimeDebuggerScope is one lexical scope attached to a paused frame.
type RuntimeDebuggerScope struct {
	// Type is the CDP scope type.
	Type string
	// Object is the scope object.
	Object RuntimeRemoteObject
	// Name is the optional scope name.
	Name *string
	// StartLocation is the optional scope start.
	StartLocation *RuntimeDebuggerLocation
	// EndLocation is the optional scope end.
	EndLocation *RuntimeDebuggerLocation
}

// RuntimeDebuggerCallFrame is one paused JavaScript call frame.
type RuntimeDebuggerCallFrame struct {
	// CallFrameID is the realm call-frame identity.
	CallFrameID string
	// FunctionName is the JS function name.
	FunctionName string
	// FunctionLocation is the function declaration site.
	FunctionLocation *RuntimeDebuggerLocation
	// Location is the current execution position.
	Location RuntimeDebuggerLocation
	// URL is the script URL.
	URL string
	// ScopeChain are the lexical scopes.
	ScopeChain []RuntimeDebuggerScope
	// ThisObject is the receiver.
	ThisObject RuntimeRemoteObject
	// ReturnValue is set when the frame is returning.
	ReturnValue *RuntimeRemoteObject
}

// RuntimeDebuggerEvent is one debugger lifecycle notification.
type RuntimeDebuggerEvent struct {
	// Type is "paused", "resumed" or "breakpoint-resolved".
	Type string
	// CallFrames is set for paused events.
	CallFrames []RuntimeDebuggerCallFrame
	// Reason is the pause reason.
	Reason string
	// Data is optional engine pause data.
	Data sessionformat.Value
	// HasData reports Data presence.
	HasData bool
	// HitBreakpoints are the breakpoints that fired.
	HitBreakpoints []string
	// HasHitBreakpoints reports HitBreakpoints presence.
	HasHitBreakpoints bool
	// AsyncStackTrace continues the pause stack.
	AsyncStackTrace *RuntimeStackTrace
	// BreakpointID is set for breakpoint-resolved events.
	BreakpointID string
	// Location is set for breakpoint-resolved events.
	Location RuntimeDebuggerLocation
}

// CdpRemoteObject projects one realm value into CDP RemoteObject fields.
// expose returns the connection-local objectId for a retained handle.
func CdpRemoteObject(
	value RuntimeRemoteObject,
	expose func(handle string) string,
	present func(objectID string) *RuntimeObjectPresentation,
) *sessionformat.Object {
	objectID := ""
	if value.Handle != "" && expose != nil {
		objectID = expose(value.Handle)
	}
	var presentation *RuntimeObjectPresentation
	if objectID != "" && value.SemanticReference != nil && present != nil {
		presentation = present(objectID)
	}
	descriptor := value.Descriptor
	if presentation != nil {
		subtype := presentation.Subtype
		descriptor.Subtype = &subtype
		className := presentation.ClassName
		descriptor.ClassName = &className
		description := presentation.Description
		descriptor.Description = &description
	}
	object := descriptor.Object()
	if objectID != "" {
		object.Set("objectId", objectID)
	}
	return object
}

// RuntimeObjectPresentation is the semantic presentation applied when an object
// belongs to a projected Cordis node.
type RuntimeObjectPresentation struct {
	// Subtype is always "node".
	Subtype string
	// ClassName is Fiber or Context.
	ClassName string
	// Description is the element rendering.
	Description string
}

// CdpStackTrace projects one realm stack trace into CDP StackTrace fields.
func CdpStackTrace(stack RuntimeStackTrace) *sessionformat.Object {
	object := sessionformat.NewObject()
	if stack.Description != nil {
		object.Set("description", *stack.Description)
	}
	frames := make([]sessionformat.Value, len(stack.CallFrames))
	for index, frame := range stack.CallFrames {
		scriptID := "0"
		if frame.ScriptKey != nil {
			scriptID = *frame.ScriptKey
		}
		frames[index] = sessionformat.NewObject(
			"functionName", frame.FunctionName,
			"scriptId", scriptID,
			"url", frame.URL,
			"lineNumber", float64(frame.LineNumber),
			"columnNumber", float64(frame.ColumnNumber),
		)
	}
	object.Set("callFrames", frames)
	if stack.Parent != nil {
		object.Set("parent", CdpStackTrace(*stack.Parent))
	}
	return object
}

// CdpRuntimeExceptionDetails projects realm exception details, appending the
// connection-local exception id and the owning execution context.
func CdpRuntimeExceptionDetails(
	details RuntimeExceptionDetails,
	exceptionID int64,
	executionContextID *int64,
	remote func(value RuntimeRemoteObject) *sessionformat.Object,
) *sessionformat.Object {
	object := sessionformat.NewObject(
		"text", details.Text,
		"lineNumber", float64(details.LineNumber),
		"columnNumber", float64(details.ColumnNumber),
	)
	if details.URL != nil {
		object.Set("url", *details.URL)
	}
	if details.StackTrace != nil {
		object.Set("stackTrace", CdpStackTrace(*details.StackTrace))
	}
	if details.Exception != nil && remote != nil {
		object.Set("exception", remote(*details.Exception))
	}
	object.Set("exceptionId", float64(exceptionID))
	if executionContextID != nil {
		object.Set("executionContextId", float64(*executionContextID))
	}
	return object
}

// CdpPropertyDescriptor projects one realm property descriptor.
func CdpPropertyDescriptor(
	property RuntimePropertyDescriptor,
	remote func(value RuntimeRemoteObject) *sessionformat.Object,
) *sessionformat.Object {
	object := sessionformat.NewObject("name", property.Name)
	if property.Value != nil && remote != nil {
		object.Set("value", remote(*property.Value))
	}
	if property.Writable != nil {
		object.Set("writable", *property.Writable)
	}
	if property.Get != nil && remote != nil {
		object.Set("get", remote(*property.Get))
	}
	if property.Set != nil && remote != nil {
		object.Set("set", remote(*property.Set))
	}
	object.Set("configurable", property.Configurable)
	object.Set("enumerable", property.Enumerable)
	if property.WasThrown != nil {
		object.Set("wasThrown", *property.WasThrown)
	}
	if property.IsOwn != nil {
		object.Set("isOwn", *property.IsOwn)
	}
	if property.Symbol != nil && remote != nil {
		object.Set("symbol", remote(*property.Symbol))
	}
	return object
}

// CdpInternalPropertyDescriptor projects one engine-owned descriptor.
func CdpInternalPropertyDescriptor(
	property RuntimeInternalPropertyDescriptor,
	remote func(value RuntimeRemoteObject) *sessionformat.Object,
) *sessionformat.Object {
	object := sessionformat.NewObject("name", property.Name)
	if property.Value != nil && remote != nil {
		object.Set("value", remote(*property.Value))
	}
	return object
}

// CdpPrivatePropertyDescriptor projects one private property descriptor.
func CdpPrivatePropertyDescriptor(
	property RuntimePrivatePropertyDescriptor,
	remote func(value RuntimeRemoteObject) *sessionformat.Object,
) *sessionformat.Object {
	object := sessionformat.NewObject("name", property.Name)
	if property.Value != nil && remote != nil {
		object.Set("value", remote(*property.Value))
	}
	if property.Get != nil && remote != nil {
		object.Set("get", remote(*property.Get))
	}
	if property.Set != nil && remote != nil {
		object.Set("set", remote(*property.Set))
	}
	return object
}

// CdpLocation projects one realm debugger location into a CDP Location.
func CdpLocation(value RuntimeDebuggerLocation) *sessionformat.Object {
	object := sessionformat.NewObject(
		"scriptId", value.ScriptKey,
		"lineNumber", float64(value.LineNumber),
	)
	if value.ColumnNumber != nil {
		object.Set("columnNumber", float64(*value.ColumnNumber))
	}
	return object
}

// CdpScriptParsed builds a Debugger.scriptParsed notification payload.
func CdpScriptParsed(realm InspectorRealmSession, script RuntimeScript) *sessionformat.Object {
	params := sessionformat.NewObject(
		"scriptId", script.ScriptKey,
		"url", script.URL,
		"startLine", float64(script.StartLine),
		"startColumn", float64(script.StartColumn),
		"endLine", float64(script.EndLine),
		"endColumn", float64(script.EndColumn),
		"executionContextId", float64(realmExecutionContextID(realm, script.ExecutionContextID)),
		"hash", script.Hash,
		"buildId", "",
	)
	if script.BuildID != nil {
		params.Set("buildId", *script.BuildID)
	}
	if script.SourceMapURL != nil {
		params.Set("sourceMapURL", *script.SourceMapURL)
	}
	if script.IsModule != nil {
		params.Set("isModule", *script.IsModule)
	}
	if script.Length != nil {
		params.Set("length", float64(*script.Length))
	}
	return sessionformat.NewObject("method", "Debugger.scriptParsed", "params", params)
}

func realmExecutionContextID(realm InspectorRealmSession, scriptContext *int64) int64 {
	if scriptContext != nil {
		return *scriptContext
	}
	if realm.Context.Kind == "synthetic" {
		return int64(realm.Context.ID)
	}
	return 0
}

// CdpDebuggerEvent projects one realm debugger event into a CDP notification.
func CdpDebuggerEvent(
	realm InspectorRealmSession,
	event RuntimeDebuggerEvent,
	remote func(value RuntimeRemoteObject, group string) *sessionformat.Object,
) *sessionformat.Object {
	switch event.Type {
	case "paused":
		frames := make([]sessionformat.Value, len(event.CallFrames))
		for index, frame := range event.CallFrames {
			entry := sessionformat.NewObject(
				"callFrameId", frame.CallFrameID,
				"functionName", frame.FunctionName,
			)
			if frame.FunctionLocation != nil {
				entry.Set("functionLocation", CdpLocation(*frame.FunctionLocation))
			}
			entry.Set("location", CdpLocation(frame.Location))
			entry.Set("url", frame.URL)
			scopes := make([]sessionformat.Value, len(frame.ScopeChain))
			for scopeIndex, scope := range frame.ScopeChain {
				scopeObject := sessionformat.NewObject(
					"type", scope.Type,
					"object", remote(scope.Object, "backtrace"),
				)
				if scope.Name != nil {
					scopeObject.Set("name", *scope.Name)
				}
				if scope.StartLocation != nil {
					scopeObject.Set("startLocation", CdpLocation(*scope.StartLocation))
				}
				if scope.EndLocation != nil {
					scopeObject.Set("endLocation", CdpLocation(*scope.EndLocation))
				}
				scopes[scopeIndex] = scopeObject
			}
			entry.Set("scopeChain", scopes)
			entry.Set("this", remote(frame.ThisObject, "backtrace"))
			if frame.ReturnValue != nil {
				entry.Set("returnValue", remote(*frame.ReturnValue, "backtrace"))
			}
			frames[index] = entry
		}
		params := sessionformat.NewObject("callFrames", frames, "reason", event.Reason)
		if event.HasData {
			params.Set("data", event.Data)
		}
		if event.HasHitBreakpoints {
			hit := make([]sessionformat.Value, len(event.HitBreakpoints))
			for index, breakpoint := range event.HitBreakpoints {
				hit[index] = breakpoint
			}
			params.Set("hitBreakpoints", hit)
		}
		if event.AsyncStackTrace != nil {
			params.Set("asyncStackTrace", CdpStackTrace(*event.AsyncStackTrace))
		}
		return sessionformat.NewObject("method", "Debugger.paused", "params", params)
	case "resumed":
		return sessionformat.NewObject("method", "Debugger.resumed", "params", sessionformat.NewObject())
	case "breakpoint-resolved":
		return sessionformat.NewObject(
			"method", "Debugger.breakpointResolved",
			"params", sessionformat.NewObject(
				"breakpointId", event.BreakpointID,
				"location", CdpLocation(event.Location),
			),
		)
	}
	panic(protocolError(fmt.Sprintf("Unexpected debugger event: %s", quoteJSONString(event.Type))))
}
