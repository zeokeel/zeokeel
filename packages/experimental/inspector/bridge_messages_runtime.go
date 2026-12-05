// Port of DSH packages/experimental/inspector/src/shared/bridge/messages/runtime/
// {commands,frames,command-codec,console-frames,value-codec}.ts plus the Client
// capability decoders of src/shared/bridge/messages/observation.ts.
//
// Closed command/result protocol for Runtime operations executed by a Client,
// and the versioned envelopes that carry it over the ingest socket.

package inspector

import (
	"fmt"
	"math"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ClientRuntimeError is a deliberate transport-level Client Runtime failure.
type ClientRuntimeError struct {
	// Code is one of the ClientRuntimeErrorCodes.
	Code string
	// Message is the human-readable reason.
	Message string
}

// Error renders the message like the DSH Error subclass.
func (e *ClientRuntimeError) Error() string { return e.Message }

// ClientRuntimeErrorCodes are the stable Client Runtime failure codes.
var ClientRuntimeErrorCodes = map[string]struct{}{
	"invalid-request": {}, "object-not-found": {}, "unsupported": {},
	"timeout": {}, "result-too-large": {}, "internal-error": {},
}

// ClientRuntimeCapability is the source capability that permits synthetic
// Runtime execution contexts.
type ClientRuntimeCapability struct {
	// Origin is the Client origin reported by the browser.
	Origin string
}

// Object renders the capability in DSH field order.
func (c ClientRuntimeCapability) Object() *sessionformat.Object {
	return sessionformat.NewObject("type", "client-runtime", "origin", c.Origin)
}

// ClientConsoleCapability is the marker capability for Console forwarding.
type ClientConsoleCapability struct{}

// Object renders the capability in DSH field order.
func (ClientConsoleCapability) Object() *sessionformat.Object {
	return sessionformat.NewObject("type", "client-console")
}

// ClientSourcesCapability is the marker capability for script discovery.
type ClientSourcesCapability struct{}

// Object renders the capability in DSH field order.
func (ClientSourcesCapability) Object() *sessionformat.Object {
	return sessionformat.NewObject("type", "client-sources")
}

// ClientCallArgument is one argument supplied to a Client function.
type ClientCallArgument struct {
	// Kind is "value", "unserializable", "object" or "undefined".
	Kind string
	// Value is the JSON value ("value") or text ("unserializable").
	Value sessionformat.Value
	// Handle is the Client object handle ("object").
	Handle string
}

// Object renders the argument in DSH field order.
func (a ClientCallArgument) Object() *sessionformat.Object {
	switch a.Kind {
	case "value", "unserializable":
		return sessionformat.NewObject("kind", a.Kind, "value", a.Value)
	case "object":
		return sessionformat.NewObject("kind", "object", "handle", a.Handle)
	default:
		return sessionformat.NewObject("kind", "undefined")
	}
}

// ClientRuntimeCommand is one validated operation for a Client realm.
type ClientRuntimeCommand struct {
	// Op selects the operation.
	Op string
	// Expression is the evaluated source text.
	Expression string
	// FunctionDeclaration is the invoked function source.
	FunctionDeclaration string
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
	// AllowUnsafeEvalBlockedByCSP bypasses CSP.
	AllowUnsafeEvalBlockedByCSP *bool
	// TimeoutMs bounds the evaluation.
	TimeoutMs *float64
	// Handle is the inspected object ("get-properties", "release-object").
	Handle string
	// OwnProperties restricts to own properties.
	OwnProperties *bool
	// AccessorPropertiesOnly restricts to accessors.
	AccessorPropertiesOnly *bool
	// NonIndexedPropertiesOnly omits indexed properties.
	NonIndexedPropertiesOnly *bool
	// Receiver is the `this` object ("call-function").
	Receiver *string
	// Arguments are the invocation arguments ("call-function").
	Arguments []ClientCallArgument
	// HasArguments reports Arguments presence.
	HasArguments bool
	// Promise is the awaited handle ("await-promise").
	Promise string
}

// Object renders the command in DSH field order.
func (c ClientRuntimeCommand) Object() *sessionformat.Object {
	switch c.Op {
	case "evaluate":
		object := sessionformat.NewObject("op", "evaluate", "expression", c.Expression)
		setOptionalString(object, "objectGroup", c.ObjectGroup)
		setOptionalBool(object, "includeCommandLineAPI", c.IncludeCommandLineAPI)
		setOptionalBool(object, "silent", c.Silent)
		setOptionalBool(object, "returnByValue", c.ReturnByValue)
		setOptionalBool(object, "generatePreview", c.GeneratePreview)
		setOptionalBool(object, "userGesture", c.UserGesture)
		setOptionalBool(object, "awaitPromise", c.AwaitPromise)
		setOptionalBool(object, "disableBreaks", c.DisableBreaks)
		setOptionalBool(object, "replMode", c.ReplMode)
		setOptionalBool(object, "allowUnsafeEvalBlockedByCSP", c.AllowUnsafeEvalBlockedByCSP)
		setOptionalNumber(object, "timeoutMs", c.TimeoutMs)
		return object
	case "get-properties":
		object := sessionformat.NewObject("op", "get-properties", "handle", c.Handle)
		setOptionalBool(object, "ownProperties", c.OwnProperties)
		setOptionalBool(object, "accessorPropertiesOnly", c.AccessorPropertiesOnly)
		setOptionalBool(object, "generatePreview", c.GeneratePreview)
		setOptionalBool(object, "nonIndexedPropertiesOnly", c.NonIndexedPropertiesOnly)
		return object
	case "call-function":
		object := sessionformat.NewObject("op", "call-function", "functionDeclaration", c.FunctionDeclaration)
		if c.Receiver != nil {
			object.Set("receiver", *c.Receiver)
		}
		if c.HasArguments {
			arguments := make([]sessionformat.Value, len(c.Arguments))
			for index, argument := range c.Arguments {
				arguments[index] = argument.Object()
			}
			object.Set("arguments", arguments)
		}
		setOptionalString(object, "objectGroup", c.ObjectGroup)
		setOptionalBool(object, "silent", c.Silent)
		setOptionalBool(object, "returnByValue", c.ReturnByValue)
		setOptionalBool(object, "generatePreview", c.GeneratePreview)
		setOptionalBool(object, "userGesture", c.UserGesture)
		setOptionalBool(object, "awaitPromise", c.AwaitPromise)
		return object
	case "await-promise":
		object := sessionformat.NewObject("op", "await-promise", "promise", c.Promise)
		setOptionalBool(object, "returnByValue", c.ReturnByValue)
		setOptionalBool(object, "generatePreview", c.GeneratePreview)
		return object
	case "release-object":
		return sessionformat.NewObject("op", "release-object", "handle", c.Handle)
	case "release-object-group":
		return sessionformat.NewObject("op", "release-object-group", "objectGroup", derefString(c.ObjectGroup))
	case "global-lexical-scope-names":
		return sessionformat.NewObject("op", "global-lexical-scope-names")
	default:
		panic(protocolError(fmt.Sprintf("inspector protocol: unknown Client Runtime command %s", quoteJSONString(c.Op))))
	}
}

// ClientRuntimeResult is one validated successful Client Runtime result.
type ClientRuntimeResult struct {
	// Op mirrors the command discriminant.
	Op string
	// Completion is set for evaluate, call-function and await-promise.
	Completion *RuntimeCompletion
	// Properties are the ordinary descriptors.
	Properties []RuntimePropertyDescriptor
	// InternalProperties are engine-owned descriptors.
	InternalProperties []RuntimeInternalPropertyDescriptor
	// HasInternalProperties reports InternalProperties presence.
	HasInternalProperties bool
	// ExceptionDetails reports a thrown exception.
	ExceptionDetails *RuntimeExceptionDetails
	// Names are the global lexical scope names.
	Names []string
}

// ClientRuntimeOutcome is the ok/error discriminant of one response.
type ClientRuntimeOutcome struct {
	// OK reports success.
	OK bool
	// Result is set when OK.
	Result *ClientRuntimeResult
	// Error is set when not OK.
	Error *ClientRuntimeError
}

// ClientRuntimeRequestFrame is one Worker request for a Client operation.
type ClientRuntimeRequestFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the active transport generation.
	Generation string
	// SessionID is the DevTools Runtime session.
	SessionID string
	// RequestID correlates the response.
	RequestID string
	// Command is the validated operation.
	Command ClientRuntimeCommand
}

// Object renders the request in DSH field order.
func (f ClientRuntimeRequestFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "client-runtime/request",
		"sourceId", f.SourceID,
		"generation", f.Generation,
		"sessionId", f.SessionID,
		"requestId", f.RequestID,
		"command", f.Command.Object(),
	)
}

// ClientRuntimeCancelFrame cancels one outstanding Client request.
type ClientRuntimeCancelFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the active transport generation.
	Generation string
	// SessionID is the DevTools Runtime session.
	SessionID string
	// RequestID identifies the cancelled request.
	RequestID string
}

// Object renders the cancellation in DSH field order.
func (f ClientRuntimeCancelFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "client-runtime/cancel",
		"sourceId", f.SourceID,
		"generation", f.Generation,
		"sessionId", f.SessionID,
		"requestId", f.RequestID,
	)
}

// ClientRuntimeResponseAcknowledgedFrame commits one successful response.
type ClientRuntimeResponseAcknowledgedFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the active transport generation.
	Generation string
	// SessionID is the DevTools Runtime session.
	SessionID string
	// RequestID identifies the acknowledged request.
	RequestID string
}

// Object renders the acknowledgement in DSH field order.
func (f ClientRuntimeResponseAcknowledgedFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "client-runtime/response-acknowledged",
		"sourceId", f.SourceID,
		"generation", f.Generation,
		"sessionId", f.SessionID,
		"requestId", f.RequestID,
	)
}

// ClientRuntimeSessionClosedFrame cleans up one closed DevTools session.
type ClientRuntimeSessionClosedFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the active transport generation.
	Generation string
	// SessionID is the closed DevTools Runtime session.
	SessionID string
}

// Object renders the cleanup frame in DSH field order.
func (f ClientRuntimeSessionClosedFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "client-runtime/session-closed",
		"sourceId", f.SourceID,
		"generation", f.Generation,
		"sessionId", f.SessionID,
	)
}

// ClientRuntimeResponseFrame is one Client response to a typed request.
type ClientRuntimeResponseFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the active transport generation.
	Generation string
	// SessionID is the DevTools Runtime session.
	SessionID string
	// RequestID correlates the request.
	RequestID string
	// Outcome is the ok/error discriminant.
	Outcome ClientRuntimeOutcome
	// Raw is the original decoded frame, used for byte accounting.
	Raw sessionformat.Value
}

// Object returns the original decoded frame.
func (f ClientRuntimeResponseFrame) Object() sessionformat.Value { return f.Raw }

// ClientConsoleEnableFrame starts Console observation for one session.
type ClientConsoleEnableFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the active transport generation.
	Generation string
	// SessionID is the DevTools Runtime session.
	SessionID string
}

// Object renders the enable frame in DSH field order.
func (f ClientConsoleEnableFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "client-console/enable",
		"sourceId", f.SourceID,
		"generation", f.Generation,
		"sessionId", f.SessionID,
	)
}

// ClientConsoleDisableFrame stops Console observation for one session.
type ClientConsoleDisableFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the active transport generation.
	Generation string
	// SessionID is the DevTools Runtime session.
	SessionID string
}

// Object renders the disable frame in DSH field order.
func (f ClientConsoleDisableFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "client-console/disable",
		"sourceId", f.SourceID,
		"generation", f.Generation,
		"sessionId", f.SessionID,
	)
}

// ClientConsoleEventFrame carries one Client Console event.
type ClientConsoleEventFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the active transport generation.
	Generation string
	// SessionID is the DevTools Runtime session.
	SessionID string
	// Event is the projected Console event.
	Event RuntimeConsoleBackendEvent
	// Raw is the original decoded frame, used for byte accounting.
	Raw sessionformat.Value
}

// clientConsoleEventValue returns the original decoded Console event frame.
func clientConsoleEventValue(frame *ClientConsoleEventFrame) sessionformat.Value { return frame.Raw }

// ParseClientRuntimeCapability decodes one Client Runtime capability.
func ParseClientRuntimeCapability(value sessionformat.Value) (ClientRuntimeCapability, error) {
	record, err := ExactObject(value, []string{"type", "origin"}, "Client Runtime capability")
	if err != nil {
		return ClientRuntimeCapability{}, err
	}
	typeName, _ := record.Get("type")
	origin, _ := record.Get("origin")
	originText, originOK := origin.(string)
	if typeName != "client-runtime" || !originOK || UTF16Length(originText) > 2_048 {
		return ClientRuntimeCapability{}, protocolError("inspector protocol: invalid Client Runtime capability")
	}
	return ClientRuntimeCapability{Origin: originText}, nil
}

// ParseClientConsoleCapability decodes the Client Console marker capability.
func ParseClientConsoleCapability(value sessionformat.Value) (ClientConsoleCapability, error) {
	record, err := ExactObject(value, []string{"type"}, "Client Console capability")
	if err != nil {
		return ClientConsoleCapability{}, err
	}
	if typeName, _ := record.Get("type"); typeName != "client-console" {
		return ClientConsoleCapability{}, protocolError("inspector protocol: invalid Client Console capability")
	}
	return ClientConsoleCapability{}, nil
}

// ParseClientSourcesCapability decodes the Client Sources marker capability.
func ParseClientSourcesCapability(value sessionformat.Value) (ClientSourcesCapability, error) {
	record, err := ExactObject(value, []string{"type"}, "Client Sources capability")
	if err != nil {
		return ClientSourcesCapability{}, err
	}
	if typeName, _ := record.Get("type"); typeName != "client-sources" {
		return ClientSourcesCapability{}, protocolError("inspector protocol: invalid Client Sources capability")
	}
	return ClientSourcesCapability{}, nil
}

// ParseClientRuntimeCommand parses one command before it enters the Client realm.
func ParseClientRuntimeCommand(value sessionformat.Value) (ClientRuntimeCommand, error) {
	record, ok := plainObject(value)
	if !ok {
		return ClientRuntimeCommand{}, protocolError("inspector protocol: Client Runtime command must have an op")
	}
	op, _ := record.Get("op")
	opText, opOK := op.(string)
	if !opOK {
		return ClientRuntimeCommand{}, protocolError("inspector protocol: Client Runtime command must have an op")
	}
	switch opText {
	case "evaluate":
		if err := ExactKeys(record, []string{
			"op", "expression", "objectGroup", "includeCommandLineAPI", "silent", "returnByValue",
			"generatePreview", "userGesture", "awaitPromise", "disableBreaks", "replMode",
			"allowUnsafeEvalBlockedByCSP", "timeoutMs",
		}, "evaluate command"); err != nil {
			return ClientRuntimeCommand{}, err
		}
		expression, _ := record.Get("expression")
		expressionText, expressionOK := expression.(string)
		if !expressionOK {
			return ClientRuntimeCommand{}, protocolError("inspector protocol: evaluate expression must be a string")
		}
		command := ClientRuntimeCommand{Op: opText, Expression: expressionText}
		var err error
		if command.ObjectGroup, err = optionalStringPtr(record, "objectGroup"); err != nil {
			return ClientRuntimeCommand{}, err
		}
		for _, target := range []struct {
			key   string
			field **bool
		}{
			{"includeCommandLineAPI", &command.IncludeCommandLineAPI},
			{"silent", &command.Silent},
			{"returnByValue", &command.ReturnByValue},
			{"generatePreview", &command.GeneratePreview},
			{"userGesture", &command.UserGesture},
			{"awaitPromise", &command.AwaitPromise},
			{"disableBreaks", &command.DisableBreaks},
			{"replMode", &command.ReplMode},
			{"allowUnsafeEvalBlockedByCSP", &command.AllowUnsafeEvalBlockedByCSP},
		} {
			parsed, ok, err := OptionalBoolean(record, target.key)
			if err != nil {
				return ClientRuntimeCommand{}, err
			}
			if ok {
				value := parsed
				*target.field = &value
			}
		}
		timeout, ok, err := OptionalNonNegativeNumber(record, "timeoutMs")
		if err != nil {
			return ClientRuntimeCommand{}, err
		}
		if ok {
			command.TimeoutMs = &timeout
		}
		return command, nil
	case "get-properties":
		if err := ExactKeys(record, []string{
			"op", "handle", "ownProperties", "accessorPropertiesOnly", "generatePreview", "nonIndexedPropertiesOnly",
		}, "get-properties command"); err != nil {
			return ClientRuntimeCommand{}, err
		}
		handle, err := WireID[struct{ Handle string }](record.At("handle"), "handle")
		if err != nil {
			return ClientRuntimeCommand{}, err
		}
		command := ClientRuntimeCommand{Op: opText, Handle: handle}
		if command.OwnProperties, err = optionalBool(record, "ownProperties"); err != nil {
			return ClientRuntimeCommand{}, err
		}
		if command.AccessorPropertiesOnly, err = optionalBool(record, "accessorPropertiesOnly"); err != nil {
			return ClientRuntimeCommand{}, err
		}
		if command.GeneratePreview, err = optionalBool(record, "generatePreview"); err != nil {
			return ClientRuntimeCommand{}, err
		}
		if command.NonIndexedPropertiesOnly, err = optionalBool(record, "nonIndexedPropertiesOnly"); err != nil {
			return ClientRuntimeCommand{}, err
		}
		return command, nil
	case "call-function":
		return parseClientCallFunction(record)
	case "await-promise":
		if err := ExactKeys(record, []string{"op", "promise", "returnByValue", "generatePreview"},
			"await-promise command"); err != nil {
			return ClientRuntimeCommand{}, err
		}
		promise, err := WireID[struct{ Promise string }](record.At("promise"), "promise")
		if err != nil {
			return ClientRuntimeCommand{}, err
		}
		command := ClientRuntimeCommand{Op: opText, Promise: promise}
		if command.ReturnByValue, err = optionalBool(record, "returnByValue"); err != nil {
			return ClientRuntimeCommand{}, err
		}
		if command.GeneratePreview, err = optionalBool(record, "generatePreview"); err != nil {
			return ClientRuntimeCommand{}, err
		}
		return command, nil
	case "release-object":
		if err := ExactKeys(record, []string{"op", "handle"}, "release-object command"); err != nil {
			return ClientRuntimeCommand{}, err
		}
		handle, err := WireID[struct{ Handle string }](record.At("handle"), "handle")
		if err != nil {
			return ClientRuntimeCommand{}, err
		}
		return ClientRuntimeCommand{Op: opText, Handle: handle}, nil
	case "release-object-group":
		if err := ExactKeys(record, []string{"op", "objectGroup"}, "release-object-group command"); err != nil {
			return ClientRuntimeCommand{}, err
		}
		group, _ := record.Get("objectGroup")
		groupText, groupOK := group.(string)
		if !groupOK {
			return ClientRuntimeCommand{}, protocolError("inspector protocol: objectGroup must be a string")
		}
		return ClientRuntimeCommand{Op: opText, ObjectGroup: &groupText}, nil
	case "global-lexical-scope-names":
		if err := ExactKeys(record, []string{"op"}, "global-lexical-scope-names command"); err != nil {
			return ClientRuntimeCommand{}, err
		}
		return ClientRuntimeCommand{Op: opText}, nil
	default:
		return ClientRuntimeCommand{}, protocolError(
			fmt.Sprintf("inspector protocol: unknown Client Runtime command %s", quoteJSONString(opText)))
	}
}

func parseClientCallFunction(record *sessionformat.Object) (ClientRuntimeCommand, error) {
	if err := ExactKeys(record, []string{
		"op", "functionDeclaration", "receiver", "arguments", "objectGroup", "silent", "returnByValue",
		"generatePreview", "userGesture", "awaitPromise",
	}, "call-function command"); err != nil {
		return ClientRuntimeCommand{}, err
	}
	declaration, _ := record.Get("functionDeclaration")
	declarationText, declarationOK := declaration.(string)
	if !declarationOK {
		return ClientRuntimeCommand{}, protocolError("inspector protocol: functionDeclaration must be a string")
	}
	command := ClientRuntimeCommand{Op: "call-function", FunctionDeclaration: declarationText}
	var err error
	if command.ObjectGroup, err = optionalStringPtr(record, "objectGroup"); err != nil {
		return ClientRuntimeCommand{}, err
	}
	for _, target := range []struct {
		key   string
		field **bool
	}{
		{"silent", &command.Silent},
		{"returnByValue", &command.ReturnByValue},
		{"generatePreview", &command.GeneratePreview},
		{"userGesture", &command.UserGesture},
		{"awaitPromise", &command.AwaitPromise},
	} {
		parsed, ok, err := OptionalBoolean(record, target.key)
		if err != nil {
			return ClientRuntimeCommand{}, err
		}
		if ok {
			value := parsed
			*target.field = &value
		}
	}
	receiver, ok := record.Get("receiver")
	if ok && receiver != nil {
		handle, err := WireID[struct{ Receiver string }](receiver, "receiver")
		if err != nil {
			return ClientRuntimeCommand{}, err
		}
		command.Receiver = &handle
	}
	arguments, hasArguments := record.Get("arguments")
	if hasArguments {
		items, ok := arguments.([]any)
		if !ok {
			return ClientRuntimeCommand{}, protocolError("inspector protocol: call arguments must be an array")
		}
		command.Arguments = make([]ClientCallArgument, len(items))
		for index, item := range items {
			parsed, err := parseClientCallArgument(item)
			if err != nil {
				return ClientRuntimeCommand{}, err
			}
			command.Arguments[index] = parsed
		}
		command.HasArguments = true
	}
	return command, nil
}

func parseClientCallArgument(value sessionformat.Value) (ClientCallArgument, error) {
	record, ok := plainObject(value)
	if !ok {
		return ClientCallArgument{}, protocolError("inspector protocol: invalid Client Runtime call argument")
	}
	kind, _ := record.Get("kind")
	kindText, kindOK := kind.(string)
	if !kindOK {
		return ClientCallArgument{}, protocolError("inspector protocol: invalid Client Runtime call argument")
	}
	switch kindText {
	case "value":
		if err := ExactKeys(record, []string{"kind", "value"}, "value call argument"); err != nil {
			return ClientCallArgument{}, err
		}
		payload, _ := record.Get("value")
		if !IsJSONValue(payload) {
			return ClientCallArgument{}, protocolError("inspector protocol: call argument value must be JSON")
		}
		return ClientCallArgument{Kind: "value", Value: payload}, nil
	case "unserializable":
		if err := ExactKeys(record, []string{"kind", "value"}, "unserializable call argument"); err != nil {
			return ClientCallArgument{}, err
		}
		payload, _ := record.Get("value")
		text, ok := payload.(string)
		if !ok {
			return ClientCallArgument{}, protocolError("inspector protocol: unserializable argument must be a string")
		}
		return ClientCallArgument{Kind: "unserializable", Value: text}, nil
	case "object":
		if err := ExactKeys(record, []string{"kind", "handle"}, "object call argument"); err != nil {
			return ClientCallArgument{}, err
		}
		handle, err := WireID[struct{ Handle string }](record.At("handle"), "handle")
		if err != nil {
			return ClientCallArgument{}, err
		}
		return ClientCallArgument{Kind: "object", Handle: handle}, nil
	case "undefined":
		if err := ExactKeys(record, []string{"kind"}, "undefined call argument"); err != nil {
			return ClientCallArgument{}, err
		}
		return ClientCallArgument{Kind: "undefined"}, nil
	default:
		return ClientCallArgument{}, protocolError(
			fmt.Sprintf("inspector protocol: unknown call argument %s", quoteJSONString(kindText)))
	}
}

// ParseClientRuntimeResult parses one successful Client Runtime result.
func ParseClientRuntimeResult(value sessionformat.Value) (ClientRuntimeResult, error) {
	record, ok := plainObject(value)
	if !ok {
		return ClientRuntimeResult{}, protocolError("inspector protocol: Client Runtime result must have an op")
	}
	op, _ := record.Get("op")
	opText, opOK := op.(string)
	if !opOK {
		return ClientRuntimeResult{}, protocolError("inspector protocol: Client Runtime result must have an op")
	}
	switch opText {
	case "evaluate", "call-function", "await-promise":
		if err := ExactKeys(record, []string{"op", "completion"}, opText+" result"); err != nil {
			return ClientRuntimeResult{}, err
		}
		completion, err := parseClientCompletion(record.At("completion"))
		if err != nil {
			return ClientRuntimeResult{}, err
		}
		return ClientRuntimeResult{Op: opText, Completion: &completion}, nil
	case "get-properties":
		if err := ExactKeys(record, []string{"op", "properties", "internalProperties", "exceptionDetails"},
			"get-properties result"); err != nil {
			return ClientRuntimeResult{}, err
		}
		properties, ok := record.At("properties").([]any)
		if !ok {
			return ClientRuntimeResult{}, protocolError("inspector protocol: properties must be an array")
		}
		result := ClientRuntimeResult{Op: opText, Properties: make([]RuntimePropertyDescriptor, len(properties))}
		for index, property := range properties {
			parsed, err := parseClientPropertyDescriptor(property)
			if err != nil {
				return ClientRuntimeResult{}, err
			}
			result.Properties[index] = parsed
		}
		if internal, has := record.Get("internalProperties"); has && internal != nil {
			items, ok := internal.([]any)
			if !ok {
				return ClientRuntimeResult{}, protocolError("inspector protocol: internalProperties must be an array")
			}
			result.InternalProperties = make([]RuntimeInternalPropertyDescriptor, len(items))
			for index, item := range items {
				parsed, err := parseClientInternalPropertyDescriptor(item)
				if err != nil {
					return ClientRuntimeResult{}, err
				}
				result.InternalProperties[index] = parsed
			}
			result.HasInternalProperties = true
		}
		if details, has := record.Get("exceptionDetails"); has && details != nil {
			parsed, err := ParseClientRuntimeExceptionDetails(details)
			if err != nil {
				return ClientRuntimeResult{}, err
			}
			result.ExceptionDetails = &parsed
		}
		return result, nil
	case "release-object", "release-object-group":
		if err := ExactKeys(record, []string{"op"}, opText+" result"); err != nil {
			return ClientRuntimeResult{}, err
		}
		return ClientRuntimeResult{Op: opText}, nil
	case "global-lexical-scope-names":
		if err := ExactKeys(record, []string{"op", "names"}, "global-lexical-scope-names result"); err != nil {
			return ClientRuntimeResult{}, err
		}
		names, ok := record.At("names").([]any)
		if !ok {
			return ClientRuntimeResult{}, protocolError("inspector protocol: lexical scope names must be strings")
		}
		result := ClientRuntimeResult{Op: opText, Names: make([]string, len(names))}
		for index, name := range names {
			text, ok := name.(string)
			if !ok {
				return ClientRuntimeResult{}, protocolError("inspector protocol: lexical scope names must be strings")
			}
			result.Names[index] = text
		}
		return result, nil
	default:
		return ClientRuntimeResult{}, protocolError(
			fmt.Sprintf("inspector protocol: unknown Client Runtime result %s", quoteJSONString(opText)))
	}
}

func parseClientCompletion(value sessionformat.Value) (RuntimeCompletion, error) {
	record, err := ExactObject(value, []string{"result", "exceptionDetails"}, "Client Runtime completion")
	if err != nil {
		return RuntimeCompletion{}, err
	}
	result, err := ParseClientRuntimeRemoteObject(record.At("result"))
	if err != nil {
		return RuntimeCompletion{}, err
	}
	completion := RuntimeCompletion{Result: result}
	if details, has := record.Get("exceptionDetails"); has && details != nil {
		parsed, err := ParseClientRuntimeExceptionDetails(details)
		if err != nil {
			return RuntimeCompletion{}, err
		}
		completion.ExceptionDetails = &parsed
	}
	return completion, nil
}

// ParseClientRuntimeRemoteObject decodes one Client Runtime object carrying an
// optional session-local handle.
func ParseClientRuntimeRemoteObject(value sessionformat.Value) (RuntimeRemoteObject, error) {
	record, err := ExactObject(value, []string{"descriptor", "object", "semanticReference"}, "Client Runtime object")
	if err != nil {
		return RuntimeRemoteObject{}, err
	}
	descriptor, err := parseClientRemoteObjectDescriptor(record.At("descriptor"))
	if err != nil {
		return RuntimeRemoteObject{}, err
	}
	remote := RuntimeRemoteObject{Descriptor: descriptor}
	if object, has := record.Get("object"); has && object != nil {
		reference, err := ExactObject(object, []string{"handle"}, "Client Runtime object reference")
		if err != nil {
			return RuntimeRemoteObject{}, err
		}
		handle, err := WireID[struct{ Handle string }](reference.At("handle"), "handle")
		if err != nil {
			return RuntimeRemoteObject{}, err
		}
		remote.Handle = handle
	}
	if semantic, has := record.Get("semanticReference"); has && semantic != nil {
		reference, err := ParseInspectorObjectReference(semantic)
		if err != nil {
			return RuntimeRemoteObject{}, err
		}
		remote.SemanticReference = &reference
	}
	if err := validateClientRemoteObject(remote); err != nil {
		return RuntimeRemoteObject{}, err
	}
	return remote, nil
}

func parseClientRemoteObjectDescriptor(value sessionformat.Value) (RuntimeRemoteObjectDescriptor, error) {
	record, err := ExactObject(value, []string{
		"type", "subtype", "className", "value", "unserializableValue", "description", "preview",
	}, "Runtime object descriptor")
	if err != nil {
		return RuntimeRemoteObjectDescriptor{}, err
	}
	typeName, _ := record.Get("type")
	typeText, typeOK := typeName.(string)
	if !typeOK {
		return RuntimeRemoteObjectDescriptor{}, protocolError("inspector protocol: invalid Client RemoteObject type")
	}
	if _, known := runtimeRemoteObjectTypes[typeText]; !known {
		return RuntimeRemoteObjectDescriptor{}, protocolError("inspector protocol: invalid Client RemoteObject type")
	}
	descriptor := RuntimeRemoteObjectDescriptor{Type: typeText}
	if subtype, has := record.Get("subtype"); has && subtype != nil {
		subtypeText, ok := subtype.(string)
		if !ok {
			return RuntimeRemoteObjectDescriptor{}, protocolError("inspector protocol: invalid Client RemoteObject subtype")
		}
		if _, known := runtimeRemoteObjectSubtypes[subtypeText]; !known {
			return RuntimeRemoteObjectDescriptor{}, protocolError("inspector protocol: invalid Client RemoteObject subtype")
		}
		descriptor.Subtype = &subtypeText
	}
	if payload, has := record.Get("value"); has {
		if !IsJSONValue(payload) {
			return RuntimeRemoteObjectDescriptor{}, protocolError("inspector protocol: Client RemoteObject value must be JSON")
		}
		descriptor.Value = payload
		descriptor.HasValue = true
	}
	if descriptor.ClassName, err = optionalStringPtr(record, "className"); err != nil {
		return RuntimeRemoteObjectDescriptor{}, err
	}
	if descriptor.UnserializableValue, err = optionalStringPtr(record, "unserializableValue"); err != nil {
		return RuntimeRemoteObjectDescriptor{}, err
	}
	if descriptor.Description, err = optionalStringPtr(record, "description"); err != nil {
		return RuntimeRemoteObjectDescriptor{}, err
	}
	if preview, has := record.Get("preview"); has && preview != nil {
		parsed, err := parseClientObjectPreview(preview)
		if err != nil {
			return RuntimeRemoteObjectDescriptor{}, err
		}
		descriptor.Preview = &parsed
	}
	return descriptor, nil
}

func parseClientObjectPreview(value sessionformat.Value) (RuntimeObjectPreview, error) {
	record, err := ExactObject(value, []string{"type", "subtype", "description", "overflow", "properties"},
		"object preview")
	if err != nil {
		return RuntimeObjectPreview{}, err
	}
	typeText, _ := record.Get("type")
	typeName, ok := typeText.(string)
	if !ok {
		return RuntimeObjectPreview{}, protocolError("inspector protocol: invalid object preview")
	}
	overflow, _ := record.Get("overflow")
	overflowValue, overflowOK := overflow.(bool)
	properties, propertiesOK := record.At("properties").([]any)
	if _, known := runtimeRemoteObjectTypes[typeName]; !known || !overflowOK || !propertiesOK {
		return RuntimeObjectPreview{}, protocolError("inspector protocol: invalid object preview")
	}
	preview := RuntimeObjectPreview{Type: typeName, Overflow: overflowValue, Properties: make([]RuntimePropertyPreview, len(properties))}
	if subtype, has := record.Get("subtype"); has && subtype != nil {
		subtypeText, ok := subtype.(string)
		if !ok {
			return RuntimeObjectPreview{}, protocolError("inspector protocol: invalid object preview")
		}
		if _, known := runtimeRemoteObjectSubtypes[subtypeText]; !known {
			return RuntimeObjectPreview{}, protocolError("inspector protocol: invalid object preview")
		}
		preview.Subtype = &subtypeText
	}
	if preview.Description, err = optionalStringPtr(record, "description"); err != nil {
		return RuntimeObjectPreview{}, err
	}
	for index, property := range properties {
		parsed, err := parseClientPropertyPreview(property)
		if err != nil {
			return RuntimeObjectPreview{}, err
		}
		preview.Properties[index] = parsed
	}
	return preview, nil
}

func parseClientPropertyPreview(value sessionformat.Value) (RuntimePropertyPreview, error) {
	record, err := ExactObject(value, []string{"name", "type", "value", "valuePreview", "subtype"},
		"property preview")
	if err != nil {
		return RuntimePropertyPreview{}, err
	}
	name, _ := record.Get("name")
	nameText, nameOK := name.(string)
	typeName, _ := record.Get("type")
	typeText, typeOK := typeName.(string)
	if !nameOK || !typeOK {
		return RuntimePropertyPreview{}, protocolError("inspector protocol: invalid property preview")
	}
	if typeText != RuntimeSubtypeAccessorPreview {
		if _, known := runtimeRemoteObjectTypes[typeText]; !known {
			return RuntimePropertyPreview{}, protocolError("inspector protocol: invalid property preview")
		}
	}
	preview := RuntimePropertyPreview{Name: nameText, Type: typeText}
	if subtype, has := record.Get("subtype"); has && subtype != nil {
		subtypeText, ok := subtype.(string)
		if !ok {
			return RuntimePropertyPreview{}, protocolError("inspector protocol: invalid property preview")
		}
		if _, known := runtimeRemoteObjectSubtypes[subtypeText]; !known {
			return RuntimePropertyPreview{}, protocolError("inspector protocol: invalid property preview")
		}
		preview.Subtype = &subtypeText
	}
	if preview.Value, err = optionalStringPtr(record, "value"); err != nil {
		return RuntimePropertyPreview{}, err
	}
	if nested, has := record.Get("valuePreview"); has && nested != nil {
		parsed, err := parseClientObjectPreview(nested)
		if err != nil {
			return RuntimePropertyPreview{}, err
		}
		preview.ValuePreview = &parsed
	}
	return preview, nil
}

func parseClientPropertyDescriptor(value sessionformat.Value) (RuntimePropertyDescriptor, error) {
	record, err := ExactObject(value, []string{
		"name", "value", "writable", "get", "set", "configurable", "enumerable", "wasThrown", "isOwn", "symbol",
	}, "property descriptor")
	if err != nil {
		return RuntimePropertyDescriptor{}, err
	}
	name, _ := record.Get("name")
	nameText, nameOK := name.(string)
	configurable, _ := record.Get("configurable")
	configurableValue, configurableOK := configurable.(bool)
	enumerable, _ := record.Get("enumerable")
	enumerableValue, enumerableOK := enumerable.(bool)
	if !nameOK || !configurableOK || !enumerableOK {
		return RuntimePropertyDescriptor{}, protocolError("inspector protocol: invalid property descriptor")
	}
	_, hasValue := record.Get("value")
	_, hasWritable := record.Get("writable")
	_, hasGet := record.Get("get")
	_, hasSet := record.Get("set")
	if (hasValue || hasWritable) && (hasGet || hasSet) {
		return RuntimePropertyDescriptor{}, protocolError(
			"inspector protocol: property descriptor mixes data and accessor fields")
	}
	descriptor := RuntimePropertyDescriptor{Name: nameText, Configurable: configurableValue, Enumerable: enumerableValue}
	if remote, has := record.Get("value"); has && remote != nil {
		parsed, err := ParseClientRuntimeRemoteObject(remote)
		if err != nil {
			return RuntimePropertyDescriptor{}, err
		}
		descriptor.Value = &parsed
	}
	if descriptor.Writable, err = optionalBool(record, "writable"); err != nil {
		return RuntimePropertyDescriptor{}, err
	}
	if remote, has := record.Get("get"); has && remote != nil {
		parsed, err := ParseClientRuntimeRemoteObject(remote)
		if err != nil {
			return RuntimePropertyDescriptor{}, err
		}
		descriptor.Get = &parsed
	}
	if remote, has := record.Get("set"); has && remote != nil {
		parsed, err := ParseClientRuntimeRemoteObject(remote)
		if err != nil {
			return RuntimePropertyDescriptor{}, err
		}
		descriptor.Set = &parsed
	}
	if descriptor.WasThrown, err = optionalBool(record, "wasThrown"); err != nil {
		return RuntimePropertyDescriptor{}, err
	}
	if descriptor.IsOwn, err = optionalBool(record, "isOwn"); err != nil {
		return RuntimePropertyDescriptor{}, err
	}
	if remote, has := record.Get("symbol"); has && remote != nil {
		parsed, err := ParseClientRuntimeRemoteObject(remote)
		if err != nil {
			return RuntimePropertyDescriptor{}, err
		}
		descriptor.Symbol = &parsed
	}
	return descriptor, nil
}

func parseClientInternalPropertyDescriptor(value sessionformat.Value) (RuntimeInternalPropertyDescriptor, error) {
	record, err := ExactObject(value, []string{"name", "value"}, "internal property descriptor")
	if err != nil {
		return RuntimeInternalPropertyDescriptor{}, err
	}
	name, _ := record.Get("name")
	nameText, nameOK := name.(string)
	if !nameOK {
		return RuntimeInternalPropertyDescriptor{}, protocolError(
			"inspector protocol: invalid internal property descriptor")
	}
	descriptor := RuntimeInternalPropertyDescriptor{Name: nameText}
	if remote, has := record.Get("value"); has && remote != nil {
		parsed, err := ParseClientRuntimeRemoteObject(remote)
		if err != nil {
			return RuntimeInternalPropertyDescriptor{}, err
		}
		descriptor.Value = &parsed
	}
	return descriptor, nil
}

// ParseClientRuntimeExceptionDetails decodes exception details used by results
// and events.
func ParseClientRuntimeExceptionDetails(value sessionformat.Value) (RuntimeExceptionDetails, error) {
	record, err := ExactObject(value, []string{
		"text", "lineNumber", "columnNumber", "url", "stackTrace", "exception",
	}, "exception details")
	if err != nil {
		return RuntimeExceptionDetails{}, err
	}
	text, _ := record.Get("text")
	textValue, textOK := text.(string)
	line, lineOK := safeInteger(record.At("lineNumber"))
	column, columnOK := safeInteger(record.At("columnNumber"))
	if !textOK || !lineOK || line < 0 || !columnOK || column < 0 {
		return RuntimeExceptionDetails{}, protocolError("inspector protocol: invalid exception details")
	}
	details := RuntimeExceptionDetails{Text: textValue, LineNumber: line, ColumnNumber: column}
	if details.URL, err = optionalStringPtr(record, "url"); err != nil {
		return RuntimeExceptionDetails{}, err
	}
	if stack, has := record.Get("stackTrace"); has && stack != nil {
		parsed, err := ParseClientRuntimeStackTrace(stack)
		if err != nil {
			return RuntimeExceptionDetails{}, err
		}
		details.StackTrace = &parsed
	}
	if remote, has := record.Get("exception"); has && remote != nil {
		parsed, err := ParseClientRuntimeRemoteObject(remote)
		if err != nil {
			return RuntimeExceptionDetails{}, err
		}
		details.Exception = &parsed
	}
	return details, nil
}

// ParseClientRuntimeStackTrace decodes a stack trace carried by a Client
// Runtime or Console frame.
func ParseClientRuntimeStackTrace(value sessionformat.Value) (RuntimeStackTrace, error) {
	record, err := ExactObject(value, []string{"description", "callFrames", "parent"}, "stack trace")
	if err != nil {
		return RuntimeStackTrace{}, err
	}
	frames, ok := record.At("callFrames").([]any)
	if !ok {
		return RuntimeStackTrace{}, protocolError("inspector protocol: stack callFrames must be an array")
	}
	stack := RuntimeStackTrace{CallFrames: make([]RuntimeCallFrame, len(frames))}
	if stack.Description, err = optionalStringPtr(record, "description"); err != nil {
		return RuntimeStackTrace{}, err
	}
	for index, frame := range frames {
		parsed, err := parseClientCallFrame(frame)
		if err != nil {
			return RuntimeStackTrace{}, err
		}
		stack.CallFrames[index] = parsed
	}
	if parent, has := record.Get("parent"); has && parent != nil {
		parsed, err := ParseClientRuntimeStackTrace(parent)
		if err != nil {
			return RuntimeStackTrace{}, err
		}
		stack.Parent = &parsed
	}
	return stack, nil
}

func parseClientCallFrame(value sessionformat.Value) (RuntimeCallFrame, error) {
	record, err := ExactObject(value, []string{"functionName", "scriptKey", "url", "lineNumber", "columnNumber"},
		"stack call frame")
	if err != nil {
		return RuntimeCallFrame{}, err
	}
	functionName, _ := record.Get("functionName")
	functionText, functionOK := functionName.(string)
	url, _ := record.Get("url")
	urlText, urlOK := url.(string)
	line, lineOK := safeInteger(record.At("lineNumber"))
	column, columnOK := safeInteger(record.At("columnNumber"))
	if !functionOK || !urlOK || !lineOK || !columnOK {
		return RuntimeCallFrame{}, protocolError("inspector protocol: invalid stack call frame")
	}
	frame := RuntimeCallFrame{
		FunctionName: functionText, URL: urlText, LineNumber: line, ColumnNumber: column,
	}
	if script, has := record.Get("scriptKey"); has && script != nil {
		key, err := WireID[struct{ ScriptKey string }](script, "scriptKey")
		if err != nil {
			return RuntimeCallFrame{}, err
		}
		frame.ScriptKey = &key
	}
	return frame, nil
}

func validateClientRemoteObject(value RuntimeRemoteObject) error {
	if value.SemanticReference != nil && value.Handle == "" {
		return protocolError("inspector protocol: semanticReference requires a retained Client object")
	}
	descriptor := value.Descriptor
	if descriptor.Subtype != nil && descriptor.Type != RuntimeTypeObject {
		return protocolError("inspector protocol: only object RemoteObjects may have a subtype")
	}
	if descriptor.Preview != nil && descriptor.Type != RuntimeTypeObject {
		return protocolError("inspector protocol: only object RemoteObjects may have a preview")
	}
	hasValue := descriptor.HasValue
	hasUnserializable := descriptor.UnserializableValue != nil
	hasObject := value.Handle != ""
	require := func(typeName string, expectedValue, expectedUnserializable, expectedObject bool) error {
		if hasValue != expectedValue || hasUnserializable != expectedUnserializable || hasObject != expectedObject {
			return protocolError(fmt.Sprintf(
				"inspector protocol: invalid %s RemoteObject representation", typeName))
		}
		return nil
	}
	switch descriptor.Type {
	case RuntimeTypeUndefined:
		return require(descriptor.Type, false, false, false)
	case RuntimeTypeString:
		_, isString := descriptor.Value.(string)
		return require(descriptor.Type, isString, false, false)
	case RuntimeTypeBoolean:
		_, isBoolean := descriptor.Value.(bool)
		return require(descriptor.Type, isBoolean, false, false)
	case RuntimeTypeNumber:
		number, isNumber := descriptor.Value.(float64)
		finite := isNumber && !isNotFinite(number) && !(number == 0 && !isNaN(number) && isNegativeZero(number))
		special := false
		if descriptor.UnserializableValue != nil {
			switch *descriptor.UnserializableValue {
			case "NaN", "Infinity", "-Infinity", "-0":
				special = true
			}
		}
		if hasObject || finite == special {
			return protocolError("inspector protocol: invalid number RemoteObject representation")
		}
		return nil
	case RuntimeTypeBigint:
		if hasValue || hasObject || !isBigintText(descriptor.UnserializableValue) {
			return protocolError("inspector protocol: invalid bigint RemoteObject representation")
		}
		return nil
	case RuntimeTypeSymbol, RuntimeTypeFunction:
		return require(descriptor.Type, false, false, true)
	default: // object
		if descriptor.Subtype != nil && *descriptor.Subtype == RuntimeSubtypeNull {
			isNull := descriptor.HasValue && descriptor.Value == nil
			if !isNull || hasObject || hasUnserializable {
				return protocolError("inspector protocol: invalid null RemoteObject representation")
			}
			return nil
		}
		if hasUnserializable || hasValue == hasObject {
			return protocolError("inspector protocol: object RemoteObject needs exactly one value or backend object")
		}
		return nil
	}
}

// ParseClientConsoleEventFrame parses one Client-to-Worker Console event.
func ParseClientConsoleEventFrame(value sessionformat.Value) (ClientConsoleEventFrame, error) {
	record, err := ExactObject(value, []string{"v", "t", "sourceId", "generation", "sessionId", "event"},
		"Client Console event frame")
	if err != nil {
		return ClientConsoleEventFrame{}, err
	}
	if version, _ := record.Get("v"); version != float64(InspectorProtocolVersion) {
		return ClientConsoleEventFrame{}, protocolError("inspector protocol: invalid Client Console event envelope")
	}
	if discriminant, _ := record.Get("t"); discriminant != "client-console/event" {
		return ClientConsoleEventFrame{}, protocolError("inspector protocol: invalid Client Console event envelope")
	}
	frame := ClientConsoleEventFrame{}
	if frame.SourceID, err = wireIDString(record.At("sourceId"), "sourceId"); err != nil {
		return ClientConsoleEventFrame{}, err
	}
	if frame.Generation, err = wireIDString(record.At("generation"), "generation"); err != nil {
		return ClientConsoleEventFrame{}, err
	}
	if frame.SessionID, err = wireIDString(record.At("sessionId"), "sessionId"); err != nil {
		return ClientConsoleEventFrame{}, err
	}
	frame.Event, err = parseClientConsoleEvent(record.At("event"))
	if err != nil {
		return ClientConsoleEventFrame{}, err
	}
	frame.Raw = value
	return frame, nil
}

func parseClientConsoleEvent(value sessionformat.Value) (RuntimeConsoleBackendEvent, error) {
	record, ok := plainObject(value)
	if !ok {
		return RuntimeConsoleBackendEvent{}, protocolError("inspector protocol: invalid Client Console event")
	}
	kind, _ := record.Get("type")
	kindText, kindOK := kind.(string)
	if !kindOK || (kindText != "console-api" && kindText != "exception") {
		return RuntimeConsoleBackendEvent{}, protocolError("inspector protocol: invalid Client Console event")
	}
	if kindText == "console-api" {
		if err := ExactKeys(record, []string{"type", "event"}, "Client Console API event"); err != nil {
			return RuntimeConsoleBackendEvent{}, err
		}
		event, err := ExactObject(record.At("event"),
			[]string{"type", "arguments", "timestamp", "contextId", "stackTrace"}, "Console API event")
		if err != nil {
			return RuntimeConsoleBackendEvent{}, err
		}
		typeText, _ := event.Get("type")
		typeName, typeOK := typeText.(string)
		arguments, argumentsOK := event.At("arguments").([]any)
		timestamp, _ := event.Get("timestamp")
		timestampValue, timestampOK := timestamp.(float64)
		if !typeOK || !argumentsOK || !timestampOK || isNotFinite(timestampValue) {
			return RuntimeConsoleBackendEvent{}, protocolError("inspector protocol: invalid Console API event")
		}
		if _, known := RuntimeConsoleTypes[typeName]; !known {
			return RuntimeConsoleBackendEvent{}, protocolError("inspector protocol: invalid Console API event")
		}
		consoleEvent := RuntimeConsoleEvent{
			Type: typeName, Timestamp: timestampValue,
			Arguments: make([]RuntimeRemoteObject, len(arguments)),
		}
		for index, argument := range arguments {
			parsed, err := ParseClientRuntimeRemoteObject(argument)
			if err != nil {
				return RuntimeConsoleBackendEvent{}, err
			}
			consoleEvent.Arguments[index] = parsed
		}
		if contextID, has := event.Get("contextId"); has && contextID != nil {
			id, ok := safeInteger(contextID)
			if !ok {
				return RuntimeConsoleBackendEvent{}, protocolError("inspector protocol: contextId must be an integer")
			}
			consoleEvent.ContextID = &id
		}
		if stack, has := event.Get("stackTrace"); has && stack != nil {
			parsed, err := ParseClientRuntimeStackTrace(stack)
			if err != nil {
				return RuntimeConsoleBackendEvent{}, err
			}
			consoleEvent.StackTrace = &parsed
		}
		return RuntimeConsoleBackendEvent{Type: "console-api", API: &consoleEvent}, nil
	}
	if err := ExactKeys(record, []string{"type", "event"}, "Client exception event"); err != nil {
		return RuntimeConsoleBackendEvent{}, err
	}
	event, err := ExactObject(record.At("event"), []string{"timestamp", "contextId", "details"},
		"Client exception event payload")
	if err != nil {
		return RuntimeConsoleBackendEvent{}, err
	}
	timestamp, _ := event.Get("timestamp")
	timestampValue, timestampOK := timestamp.(float64)
	if !timestampOK || isNotFinite(timestampValue) {
		return RuntimeConsoleBackendEvent{}, protocolError("inspector protocol: invalid Client exception timestamp")
	}
	details, err := ParseClientRuntimeExceptionDetails(event.At("details"))
	if err != nil {
		return RuntimeConsoleBackendEvent{}, err
	}
	exceptionEvent := RuntimeExceptionEvent{Timestamp: timestampValue, Details: details}
	if contextID, has := event.Get("contextId"); has && contextID != nil {
		id, ok := safeInteger(contextID)
		if !ok {
			return RuntimeConsoleBackendEvent{}, protocolError("inspector protocol: contextId must be an integer")
		}
		exceptionEvent.ContextID = &id
	}
	return RuntimeConsoleBackendEvent{Type: "exception", Exception: &exceptionEvent}, nil
}

// ParseClientRuntimeResponseFrame parses one Client-to-Worker Runtime response.
func ParseClientRuntimeResponseFrame(value sessionformat.Value) (ClientRuntimeResponseFrame, error) {
	record, err := ExactObject(value,
		[]string{"v", "t", "sourceId", "generation", "sessionId", "requestId", "outcome"},
		"Client Runtime response")
	if err != nil {
		return ClientRuntimeResponseFrame{}, err
	}
	if version, _ := record.Get("v"); version != float64(InspectorProtocolVersion) {
		return ClientRuntimeResponseFrame{}, protocolError(
			"inspector protocol: invalid Client Runtime response envelope")
	}
	if discriminant, _ := record.Get("t"); discriminant != "client-runtime/response" {
		return ClientRuntimeResponseFrame{}, protocolError(
			"inspector protocol: invalid Client Runtime response envelope")
	}
	frame := ClientRuntimeResponseFrame{}
	if frame.SourceID, err = wireIDString(record.At("sourceId"), "sourceId"); err != nil {
		return ClientRuntimeResponseFrame{}, err
	}
	if frame.Generation, err = wireIDString(record.At("generation"), "generation"); err != nil {
		return ClientRuntimeResponseFrame{}, err
	}
	if frame.SessionID, err = wireIDString(record.At("sessionId"), "sessionId"); err != nil {
		return ClientRuntimeResponseFrame{}, err
	}
	if frame.RequestID, err = wireIDString(record.At("requestId"), "requestId"); err != nil {
		return ClientRuntimeResponseFrame{}, err
	}
	frame.Outcome, err = parseClientRuntimeOutcome(record.At("outcome"))
	if err != nil {
		return ClientRuntimeResponseFrame{}, err
	}
	frame.Raw = value
	return frame, nil
}

func parseClientRuntimeOutcome(value sessionformat.Value) (ClientRuntimeOutcome, error) {
	record, ok := plainObject(value)
	if !ok {
		return ClientRuntimeOutcome{}, protocolError("inspector protocol: invalid Client Runtime outcome")
	}
	okValue, _ := record.Get("ok")
	success, isBoolean := okValue.(bool)
	if !isBoolean {
		return ClientRuntimeOutcome{}, protocolError("inspector protocol: invalid Client Runtime outcome")
	}
	if success {
		if err := ExactKeys(record, []string{"ok", "result"}, "successful Client Runtime outcome"); err != nil {
			return ClientRuntimeOutcome{}, err
		}
		result, err := ParseClientRuntimeResult(record.At("result"))
		if err != nil {
			return ClientRuntimeOutcome{}, err
		}
		return ClientRuntimeOutcome{OK: true, Result: &result}, nil
	}
	if err := ExactKeys(record, []string{"ok", "error"}, "failed Client Runtime outcome"); err != nil {
		return ClientRuntimeOutcome{}, err
	}
	errorRecord, err := ExactObject(record.At("error"), []string{"code", "message"}, "Client Runtime error")
	if err != nil {
		return ClientRuntimeOutcome{}, err
	}
	code, _ := errorRecord.Get("code")
	codeText, codeOK := code.(string)
	message, _ := errorRecord.Get("message")
	messageText, messageOK := message.(string)
	if _, known := ClientRuntimeErrorCodes[codeText]; !known || !codeOK || !messageOK {
		return ClientRuntimeOutcome{}, protocolError("inspector protocol: invalid Client Runtime error")
	}
	return ClientRuntimeOutcome{OK: false, Error: &ClientRuntimeError{Code: codeText, Message: messageText}}, nil
}

func optionalStringPtr(record *sessionformat.Object, key string) (*string, error) {
	value, ok, err := OptionalString(record, key)
	if err != nil || !ok {
		return nil, err
	}
	return &value, nil
}

func optionalBool(record *sessionformat.Object, key string) (*bool, error) {
	value, ok, err := OptionalBoolean(record, key)
	if err != nil || !ok {
		return nil, err
	}
	return &value, nil
}

func setOptionalString(object *sessionformat.Object, key string, value *string) {
	if value != nil {
		object.Set(key, *value)
	}
}

func setOptionalBool(object *sessionformat.Object, key string, value *bool) {
	if value != nil {
		object.Set(key, *value)
	}
}

func setOptionalNumber(object *sessionformat.Object, key string, value *float64) {
	if value != nil {
		object.Set(key, *value)
	}
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func wireIDString(value sessionformat.Value, label string) (string, error) {
	return WireID[struct{ Value string }](value, label)
}

func isBigintText(value *string) bool {
	if value == nil || *value == "" {
		return false
	}
	text := *value
	if text[0] == '-' {
		text = text[1:]
	}
	if len(text) < 2 || text[len(text)-1] != 'n' {
		return false
	}
	digits := text[:len(text)-1]
	if digits == "" || (len(digits) > 1 && digits[0] == '0') {
		return false
	}
	for index := 0; index < len(digits); index++ {
		if digits[index] < '0' || digits[index] > '9' {
			return false
		}
	}
	return true
}

func isNaN(value float64) bool { return value != value }

func isNegativeZero(value float64) bool {
	return value == 0 && math.Signbit(value)
}
