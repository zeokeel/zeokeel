// Port of DSH packages/experimental/inspector/src/worker/cdp/domains/runtime/
// {cdp-params,object-table,session}.ts.
//
// Per-DevTools-session Runtime routing across uniform Host and Client realms.

package inspector

import (
	"fmt"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// cdpExecutionContextSelector is a numeric or globally unique context selector.
type cdpExecutionContextSelector struct {
	// ContextID is `Runtime.evaluate`'s numeric selector.
	ContextID *float64
	// ExecutionContextID is `Runtime.callFunctionOn`'s numeric selector.
	ExecutionContextID *float64
	// UniqueContextID is the globally unique selector.
	UniqueContextID *string
}

// parsedEvaluate is one validated `Runtime.evaluate` request.
type parsedEvaluate struct {
	cdpExecutionContextSelector
	request RuntimeEvaluateRequest
}

// cdpCallArgument is a Client-independent call argument before object-id
// routing.
type cdpCallArgument struct {
	// Kind is "value", "unserializable", "object" or "undefined".
	Kind string
	// Value is the JSON value or text.
	Value sessionformat.Value
	// ObjectID is the CDP object id.
	ObjectID string
}

// parsedCallFunction is one validated `Runtime.callFunctionOn` request.
type parsedCallFunction struct {
	cdpExecutionContextSelector
	ObjectID  *string
	Arguments []cdpCallArgument
	request   RuntimeCallFunctionRequest
}

// parseCdpEvaluate parses realm-routed `Runtime.evaluate` parameters.
func parseCdpEvaluate(params *sessionformat.Object) (parsedEvaluate, error) {
	if err := ExactKeys(params, []string{
		"expression", "objectGroup", "includeCommandLineAPI", "silent", "contextId", "returnByValue",
		"generatePreview", "userGesture", "awaitPromise", "throwOnSideEffect", "timeout", "disableBreaks",
		"replMode", "allowUnsafeEvalBlockedByCSP", "uniqueContextId", "serializationOptions",
	}, "Runtime.evaluate params"); err != nil {
		return parsedEvaluate{}, err
	}
	expression, _ := params.Get("expression")
	expressionText, expressionOK := expression.(string)
	if !expressionOK {
		return parsedEvaluate{}, fmt.Errorf("Runtime.evaluate expression must be a string")
	}
	selector, err := parseCdpContextSelector(params, "contextId")
	if err != nil {
		return parsedEvaluate{}, err
	}
	request := RuntimeEvaluateRequest{Expression: expressionText}
	if timeout, has := params.Get("timeout"); has && timeout != nil {
		number, ok := timeout.(float64)
		if !ok || isNotFinite(number) || number < 0 {
			return parsedEvaluate{}, fmt.Errorf("Runtime.evaluate timeout must be a non-negative finite number")
		}
		request.TimeoutMs = &number
	}
	if request.ObjectGroup, err = optionalStringPtr(params, "objectGroup"); err != nil {
		return parsedEvaluate{}, err
	}
	for _, target := range []struct {
		key   string
		field **bool
	}{
		{"includeCommandLineAPI", &request.IncludeCommandLineAPI},
		{"silent", &request.Silent},
		{"returnByValue", &request.ReturnByValue},
		{"generatePreview", &request.GeneratePreview},
		{"userGesture", &request.UserGesture},
		{"awaitPromise", &request.AwaitPromise},
		{"disableBreaks", &request.DisableBreaks},
		{"replMode", &request.ReplMode},
		{"allowUnsafeEvalBlockedByCSP", &request.AllowUnsafeEvalBlockedByCSP},
		{"throwOnSideEffect", &request.ThrowOnSideEffect},
	} {
		parsed, ok, err := OptionalBoolean(params, target.key)
		if err != nil {
			return parsedEvaluate{}, err
		}
		if ok {
			value := parsed
			*target.field = &value
		}
	}
	if serialization, has := params.Get("serializationOptions"); has && serialization != nil {
		if _, ok := plainObject(serialization); !ok || !IsJSONValue(serialization) {
			return parsedEvaluate{}, fmt.Errorf("Runtime serializationOptions must be a JSON object")
		}
		request.SerializationOptions = serialization
		request.HasSerializationOptions = true
	}
	return parsedEvaluate{cdpExecutionContextSelector: selector, request: request}, nil
}

// parseCdpGetProperties parses realm-routed `Runtime.getProperties` parameters.
func parseCdpGetProperties(params *sessionformat.Object) (string, RuntimeGetPropertiesRequest, error) {
	if err := ExactKeys(params, []string{
		"objectId", "ownProperties", "accessorPropertiesOnly", "generatePreview", "nonIndexedPropertiesOnly",
	}, "Runtime.getProperties params"); err != nil {
		return "", RuntimeGetPropertiesRequest{}, err
	}
	objectID, _ := params.Get("objectId")
	objectText, objectOK := objectID.(string)
	if !objectOK {
		return "", RuntimeGetPropertiesRequest{}, fmt.Errorf("Runtime.getProperties objectId must be a string")
	}
	request := RuntimeGetPropertiesRequest{Handle: objectText}
	var err error
	if request.OwnProperties, err = optionalBool(params, "ownProperties"); err != nil {
		return "", RuntimeGetPropertiesRequest{}, err
	}
	if request.AccessorPropertiesOnly, err = optionalBool(params, "accessorPropertiesOnly"); err != nil {
		return "", RuntimeGetPropertiesRequest{}, err
	}
	if request.GeneratePreview, err = optionalBool(params, "generatePreview"); err != nil {
		return "", RuntimeGetPropertiesRequest{}, err
	}
	if request.NonIndexedPropertiesOnly, err = optionalBool(params, "nonIndexedPropertiesOnly"); err != nil {
		return "", RuntimeGetPropertiesRequest{}, err
	}
	return objectText, request, nil
}

// parseCdpCallFunction parses Client-routed `Runtime.callFunctionOn` parameters.
func parseCdpCallFunction(params *sessionformat.Object) (parsedCallFunction, error) {
	if err := ExactKeys(params, []string{
		"functionDeclaration", "objectId", "arguments", "silent", "returnByValue", "generatePreview", "userGesture",
		"awaitPromise", "executionContextId", "objectGroup", "throwOnSideEffect", "uniqueContextId", "serializationOptions",
	}, "Runtime.callFunctionOn params"); err != nil {
		return parsedCallFunction{}, err
	}
	declaration, _ := params.Get("functionDeclaration")
	declarationText, declarationOK := declaration.(string)
	if !declarationOK {
		return parsedCallFunction{}, fmt.Errorf("Runtime.callFunctionOn functionDeclaration must be a string")
	}
	selector, err := parseCdpContextSelector(params, "executionContextId")
	if err != nil {
		return parsedCallFunction{}, err
	}
	objectID, err := optionalObjectIDParam(params, "objectId", "Runtime.callFunctionOn objectId")
	if err != nil {
		return parsedCallFunction{}, err
	}
	if objectID == nil && selector.ExecutionContextID == nil && selector.UniqueContextID == nil {
		return parsedCallFunction{}, fmt.Errorf("Runtime.callFunctionOn requires objectId or an execution context")
	}
	if objectID != nil && (selector.ExecutionContextID != nil || selector.UniqueContextID != nil) {
		return parsedCallFunction{}, fmt.Errorf("Runtime.callFunctionOn objectId and execution context are mutually exclusive")
	}
	parsed := parsedCallFunction{cdpExecutionContextSelector: selector, ObjectID: objectID}
	if arguments, has := params.Get("arguments"); has {
		items, ok := arguments.([]any)
		if !ok {
			return parsedCallFunction{}, fmt.Errorf("Runtime.callFunctionOn arguments must be an array")
		}
		parsed.Arguments = make([]cdpCallArgument, len(items))
		for index, item := range items {
			argument, err := parseCdpCallArgument(item)
			if err != nil {
				return parsedCallFunction{}, err
			}
			parsed.Arguments[index] = argument
		}
	}
	request := RuntimeCallFunctionRequest{FunctionDeclaration: declarationText}
	if request.ObjectGroup, err = optionalStringPtr(params, "objectGroup"); err != nil {
		return parsedCallFunction{}, err
	}
	for _, target := range []struct {
		key   string
		field **bool
	}{
		{"silent", &request.Silent},
		{"returnByValue", &request.ReturnByValue},
		{"generatePreview", &request.GeneratePreview},
		{"userGesture", &request.UserGesture},
		{"awaitPromise", &request.AwaitPromise},
		{"throwOnSideEffect", &request.ThrowOnSideEffect},
	} {
		parsed, ok, err := OptionalBoolean(params, target.key)
		if err != nil {
			return parsedCallFunction{}, err
		}
		if ok {
			value := parsed
			*target.field = &value
		}
	}
	if serialization, has := params.Get("serializationOptions"); has && serialization != nil {
		if _, ok := plainObject(serialization); !ok || !IsJSONValue(serialization) {
			return parsedCallFunction{}, fmt.Errorf("Runtime serializationOptions must be a JSON object")
		}
		request.SerializationOptions = serialization
		request.HasSerializationOptions = true
	}
	parsed.request = request
	return parsed, nil
}

// parseCdpAwaitPromise parses Client-routed `Runtime.awaitPromise` parameters.
func parseCdpAwaitPromise(params *sessionformat.Object) (string, RuntimeAwaitPromiseRequest, error) {
	if err := ExactKeys(params, []string{"promiseObjectId", "returnByValue", "generatePreview"},
		"Runtime.awaitPromise params"); err != nil {
		return "", RuntimeAwaitPromiseRequest{}, err
	}
	promise, _ := params.Get("promiseObjectId")
	promiseText, promiseOK := promise.(string)
	if !promiseOK {
		return "", RuntimeAwaitPromiseRequest{}, fmt.Errorf("Runtime.awaitPromise promiseObjectId must be a string")
	}
	request := RuntimeAwaitPromiseRequest{Promise: promiseText}
	var err error
	if request.ReturnByValue, err = optionalBool(params, "returnByValue"); err != nil {
		return "", RuntimeAwaitPromiseRequest{}, err
	}
	if request.GeneratePreview, err = optionalBool(params, "generatePreview"); err != nil {
		return "", RuntimeAwaitPromiseRequest{}, err
	}
	return promiseText, request, nil
}

// parseCdpReleaseObject parses one required object id.
func parseCdpReleaseObject(params *sessionformat.Object) (string, error) {
	if err := ExactKeys(params, []string{"objectId"}, "Runtime.releaseObject params"); err != nil {
		return "", err
	}
	objectID, _ := params.Get("objectId")
	text, ok := objectID.(string)
	if !ok {
		return "", fmt.Errorf("Runtime.releaseObject objectId must be a string")
	}
	return text, nil
}

// parseCdpReleaseObjectGroup parses one required object-group name.
func parseCdpReleaseObjectGroup(params *sessionformat.Object) (string, error) {
	if err := ExactKeys(params, []string{"objectGroup"}, "Runtime.releaseObjectGroup params"); err != nil {
		return "", err
	}
	group, _ := params.Get("objectGroup")
	text, ok := group.(string)
	if !ok {
		return "", fmt.Errorf("Runtime.releaseObjectGroup objectGroup must be a string")
	}
	return text, nil
}

// parseCdpGlobalLexicalScopeNames parses `Runtime.globalLexicalScopeNames` context
// selection.
func parseCdpGlobalLexicalScopeNames(params *sessionformat.Object) (cdpExecutionContextSelector, error) {
	if err := ExactKeys(params, []string{"executionContextId"}, "Runtime.globalLexicalScopeNames params"); err != nil {
		return cdpExecutionContextSelector{}, err
	}
	return parseCdpContextSelector(params, "executionContextId")
}

func parseCdpCallArgument(value sessionformat.Value) (cdpCallArgument, error) {
	record, ok := plainObject(value)
	if !ok {
		return cdpCallArgument{}, fmt.Errorf("Runtime.callFunctionOn argument must be an object")
	}
	if err := ExactKeys(record, []string{"value", "unserializableValue", "objectId"},
		"Runtime.callFunctionOn argument"); err != nil {
		return cdpCallArgument{}, err
	}
	present := make([]string, 0, 3)
	for _, key := range []string{"value", "unserializableValue", "objectId"} {
		if _, ok := record.Get(key); ok {
			present = append(present, key)
		}
	}
	if len(present) > 1 {
		return cdpCallArgument{}, fmt.Errorf("Runtime.callFunctionOn argument has multiple value representations")
	}
	if len(present) == 0 {
		return cdpCallArgument{Kind: "undefined"}, nil
	}
	switch present[0] {
	case "value":
		payload, _ := record.Get("value")
		if !IsJSONValue(payload) {
			return cdpCallArgument{}, fmt.Errorf("Runtime.callFunctionOn argument value must be JSON")
		}
		return cdpCallArgument{Kind: "value", Value: payload}, nil
	case "unserializableValue":
		payload, _ := record.Get("unserializableValue")
		text, ok := payload.(string)
		if !ok {
			return cdpCallArgument{}, fmt.Errorf("Runtime.callFunctionOn unserializableValue must be a string")
		}
		return cdpCallArgument{Kind: "unserializable", Value: text}, nil
	default:
		payload, _ := record.Get("objectId")
		text, ok := payload.(string)
		if !ok {
			return cdpCallArgument{}, fmt.Errorf("Runtime.callFunctionOn argument objectId must be a string")
		}
		return cdpCallArgument{Kind: "object", ObjectID: text}, nil
	}
}

func parseCdpContextSelector(
	params *sessionformat.Object,
	numericKey string,
) (cdpExecutionContextSelector, error) {
	selector := cdpExecutionContextSelector{}
	if numeric, has := params.Get(numericKey); has && numeric != nil {
		value, ok := safeInteger(numeric)
		if !ok {
			return cdpExecutionContextSelector{}, fmt.Errorf("Runtime %s must be an integer", numericKey)
		}
		number := float64(value)
		if numericKey == "contextId" {
			selector.ContextID = &number
		} else {
			selector.ExecutionContextID = &number
		}
	}
	if unique, has := params.Get("uniqueContextId"); has && unique != nil {
		text, ok := unique.(string)
		if !ok {
			return cdpExecutionContextSelector{}, fmt.Errorf("Runtime uniqueContextId must be a string")
		}
		selector.UniqueContextID = &text
	}
	if selector.ContextID != nil || selector.ExecutionContextID != nil {
		if selector.UniqueContextID != nil {
			return cdpExecutionContextSelector{}, fmt.Errorf("Runtime context selectors are mutually exclusive")
		}
	}
	return selector, nil
}

func optionalObjectIDParam(params *sessionformat.Object, key string, label string) (*string, error) {
	value, has := params.Get(key)
	if !has || value == nil {
		return nil, nil
	}
	text, ok := value.(string)
	if !ok {
		return nil, fmt.Errorf("%s must be a string", label)
	}
	return &text, nil
}

// RuntimeObjectRoute is one object retained behind a connection-local CDP
// object id.
type RuntimeObjectRoute struct {
	// Realm is the realm session that owns the handle.
	Realm *InspectorRealmSession
	// Handle is the backend-owned handle.
	Handle string
	// Group is the DevTools object group.
	Group *string
}

// RuntimeObjectObserver maps a semantic reference to node presentation.
type RuntimeObjectObserver func(
	objectID string,
	realm InspectorRealmDescriptor,
	reference InspectorObjectReference,
	group *string,
) *RuntimeObjectPresentation

// RuntimeObjectTable maps every realm's backend handles to object ids scoped to
// one CDP connection.
type RuntimeObjectTable struct {
	ConnectionID string
	mutex        chan struct{}
	routes       map[string]*RuntimeObjectRoute
	order        []string
	nextObjectID int64
	nextExceptID int64
	observer     RuntimeObjectObserver
}

// NewRuntimeObjectTable creates the table for one DevTools connection.
func NewRuntimeObjectTable(connectionID string) *RuntimeObjectTable {
	lock := make(chan struct{}, 1)
	lock <- struct{}{}
	return &RuntimeObjectTable{ConnectionID: connectionID, mutex: lock, routes: map[string]*RuntimeObjectRoute{}}
}

// SetObserver installs Cordis object recognition.
func (t *RuntimeObjectTable) SetObserver(observer RuntimeObjectObserver) { t.observer = observer }

// Resolve resolves one connection-local object id.
func (t *RuntimeObjectTable) Resolve(objectID string) *RuntimeObjectRoute {
	if _, err := CdpStringID(objectID, "objectId"); err != nil {
		return nil
	}
	<-t.mutex
	defer func() { t.mutex <- struct{}{} }()
	return t.routes[objectID]
}

// Completion converts a realm completion to CDP fields.
func (t *RuntimeObjectTable) Completion(
	realm *InspectorRealmSession,
	value RuntimeCompletion,
	group *string,
) *sessionformat.Object {
	object := sessionformat.NewObject("result", t.Remote(realm, value.Result, group))
	if value.ExceptionDetails != nil {
		object.Set("exceptionDetails", t.exception(realm, *value.ExceptionDetails, group))
	}
	return object
}

// Properties converts realm property descriptors to CDP fields.
func (t *RuntimeObjectTable) Properties(
	realm *InspectorRealmSession,
	value RuntimeProperties,
	group *string,
) *sessionformat.Object {
	remote := func(item RuntimeRemoteObject) *sessionformat.Object { return t.Remote(realm, item, group) }
	properties := make([]sessionformat.Value, len(value.Properties))
	for index, property := range value.Properties {
		properties[index] = CdpPropertyDescriptor(property, remote)
	}
	object := sessionformat.NewObject("result", properties)
	if len(value.InternalProperties) > 0 {
		internal := make([]sessionformat.Value, len(value.InternalProperties))
		for index, property := range value.InternalProperties {
			internal[index] = CdpInternalPropertyDescriptor(property, remote)
		}
		object.Set("internalProperties", internal)
	}
	if len(value.PrivateProperties) > 0 {
		private := make([]sessionformat.Value, len(value.PrivateProperties))
		for index, property := range value.PrivateProperties {
			private[index] = CdpPrivatePropertyDescriptor(property, remote)
		}
		object.Set("privateProperties", private)
	}
	if value.ExceptionDetails != nil {
		object.Set("exceptionDetails", t.exception(realm, *value.ExceptionDetails, group))
	}
	return object
}

// ConsoleEvent projects one realm Console event to a CDP Runtime notification.
func (t *RuntimeObjectTable) ConsoleEvent(realm *InspectorRealmSession, value RuntimeConsoleBackendEvent) *sessionformat.Object {
	contextID := int64(realm.Context.ID)
	hasSynthetic := realm.Context.Kind == "synthetic"
	if value.Type == "console-api" && value.API != nil {
		event := value.API
		arguments := make([]sessionformat.Value, len(event.Arguments))
		for index, argument := range event.Arguments {
			arguments[index] = t.Remote(realm, argument, strPtrValue("console"))
		}
		params := sessionformat.NewObject(
			"type", event.Type,
			"args", arguments,
			"timestamp", event.Timestamp,
		)
		if event.ContextID != nil {
			params.Set("executionContextId", float64(*event.ContextID))
		} else if hasSynthetic {
			params.Set("executionContextId", float64(contextID))
		}
		if event.StackTrace != nil {
			params.Set("stackTrace", CdpStackTrace(*event.StackTrace))
		}
		return sessionformat.NewObject("method", "Runtime.consoleAPICalled", "params", params)
	}
	event := value.Exception
	details := sessionformat.NewObject()
	if event != nil {
		details = CdpRuntimeExceptionDetails(event.Details, t.nextExceptionIDValue(), nil,
			func(remote RuntimeRemoteObject) *sessionformat.Object {
				return t.Remote(realm, remote, strPtrValue("console"))
			})
		if event.ContextID != nil {
			details.Set("executionContextId", float64(*event.ContextID))
		} else if hasSynthetic {
			details.Set("executionContextId", float64(contextID))
		}
	}
	timestamp := 0.0
	if event != nil {
		timestamp = event.Timestamp
	}
	return sessionformat.NewObject(
		"method", "Runtime.exceptionThrown",
		"params", sessionformat.NewObject("timestamp", timestamp, "exceptionDetails", details),
	)
}

// RealmsInGroup lists realm sessions retaining at least one object in a group.
func (t *RuntimeObjectTable) RealmsInGroup(group string) []*InspectorRealmSession {
	<-t.mutex
	defer func() { t.mutex <- struct{}{} }()
	seen := map[*InspectorRealmSession]struct{}{}
	realms := make([]*InspectorRealmSession, 0)
	for _, route := range t.routes {
		if route.Group == nil || *route.Group != group {
			continue
		}
		if _, ok := seen[route.Realm]; ok {
			continue
		}
		seen[route.Realm] = struct{}{}
		realms = append(realms, route.Realm)
	}
	return realms
}

// Release forgets one externally visible object id.
func (t *RuntimeObjectTable) Release(objectID string) {
	if _, err := CdpStringID(objectID, "objectId"); err != nil {
		return
	}
	<-t.mutex
	delete(t.routes, objectID)
	t.order = removeString(t.order, objectID)
	t.mutex <- struct{}{}
}

// ReleaseGroup forgets all ids retained under one object group.
func (t *RuntimeObjectTable) ReleaseGroup(group string) {
	<-t.mutex
	for objectID, route := range t.routes {
		if route.Group != nil && *route.Group == group {
			delete(t.routes, objectID)
			t.order = removeString(t.order, objectID)
		}
	}
	t.mutex <- struct{}{}
}

// ReleaseRealm forgets every object owned by one closed realm session.
func (t *RuntimeObjectTable) ReleaseRealm(realm *InspectorRealmSession) {
	<-t.mutex
	for objectID, route := range t.routes {
		if route.Realm == realm {
			delete(t.routes, objectID)
			t.order = removeString(t.order, objectID)
		}
	}
	t.mutex <- struct{}{}
}

// Clear forgets every object exposed on this DevTools connection.
func (t *RuntimeObjectTable) Clear() {
	<-t.mutex
	t.routes = map[string]*RuntimeObjectRoute{}
	t.order = nil
	t.mutex <- struct{}{}
}

// Remote projects one common Runtime value and retains its backend handle.
func (t *RuntimeObjectTable) Remote(
	realm *InspectorRealmSession,
	value RuntimeRemoteObject,
	group *string,
) *sessionformat.Object {
	objectID := ""
	if value.Handle != "" {
		objectID = t.expose(realm, value.Handle, group)
	}
	present := func(id string) *RuntimeObjectPresentation {
		if t.observer == nil {
			return nil
		}
		return t.observer(id, realm.Descriptor, *value.SemanticReference, group)
	}
	return CdpRemoteObject(value, func(string) string { return objectID }, present)
}

func (t *RuntimeObjectTable) exception(
	realm *InspectorRealmSession,
	details RuntimeExceptionDetails,
	group *string,
) *sessionformat.Object {
	var executionContextID *int64
	if realm.Context.Kind == "synthetic" {
		id := int64(realm.Context.ID)
		executionContextID = &id
	}
	return CdpRuntimeExceptionDetails(details, t.nextExceptionIDValue(), executionContextID,
		func(remote RuntimeRemoteObject) *sessionformat.Object { return t.Remote(realm, remote, group) })
}

func (t *RuntimeObjectTable) nextExceptionIDValue() int64 {
	<-t.mutex
	value := t.nextExceptID
	t.nextExceptID++
	t.mutex <- struct{}{}
	return value + 1
}

func (t *RuntimeObjectTable) expose(realm *InspectorRealmSession, handle string, group *string) string {
	<-t.mutex
	t.nextObjectID++
	objectID := fmt.Sprintf("runtime:%s:%d", t.ConnectionID, t.nextObjectID)
	t.routes[objectID] = &RuntimeObjectRoute{Realm: realm, Handle: handle, Group: group}
	t.order = append(t.order, objectID)
	t.mutex <- struct{}{}
	return objectID
}

func strPtrValue(value string) *string { return &value }

// RuntimeDomainSession is the Runtime router layered over the common
// per-connection realm sessions.
type RuntimeDomainSession struct {
	transport    CdpTransport
	realms       *InspectorRealmSessionSet
	objects      *RuntimeObjectTable
	announced    map[float64]struct{}
	consoleDisps map[string]func()
	unsubscribe  func()
	enabled      bool
	closed       bool
	mutex        chan struct{}
}

// NewRuntimeDomainSession creates the Runtime router for one connection.
func NewRuntimeDomainSession(transport CdpTransport, realms *InspectorRealmSessionSet) *RuntimeDomainSession {
	lock := make(chan struct{}, 1)
	lock <- struct{}{}
	session := &RuntimeDomainSession{
		transport: transport, realms: realms,
		objects:      NewRuntimeObjectTable(realms.ConnectionID),
		announced:    map[float64]struct{}{},
		consoleDisps: map[string]func(){},
		mutex:        lock,
	}
	session.unsubscribe = realms.Subscribe(func(event InspectorRealmSessionEvent) {
		session.receiveRealm(event)
	})
	return session
}

// Handle handles methods that require cross-realm Runtime coordination.
func (s *RuntimeDomainSession) Handle(request CdpRequest) bool {
	switch request.Method {
	case "Runtime.enable":
		s.respond(request, s.enable)
		return true
	case "Runtime.disable":
		s.respond(request, s.disable)
		return true
	case "Runtime.evaluate":
		s.respond(request, func() (*sessionformat.Object, error) { return s.evaluate(request.Params) })
		return true
	case "Runtime.getProperties":
		return s.getProperties(request)
	case "Runtime.callFunctionOn":
		return s.callFunction(request)
	case "Runtime.awaitPromise":
		return s.awaitPromise(request)
	case "Runtime.releaseObject":
		return s.releaseObject(request)
	case "Runtime.releaseObjectGroup":
		s.respond(request, func() (*sessionformat.Object, error) { return s.releaseObjectGroup(request.Params) })
		return true
	case "Runtime.globalLexicalScopeNames":
		s.respond(request, func() (*sessionformat.Object, error) {
			return s.globalLexicalScopeNames(request.Params)
		})
		return true
	case "Runtime.discardConsoleEntries":
		s.respond(request, func() (*sessionformat.Object, error) { return s.discardConsoleEntries() })
		return true
	default:
		if domainMethod, ok := splitCdpDomain(request.Method); ok && domainMethod.domain == "Runtime" {
			if reason := s.unsupportedNativeRoute(request.Params); reason != "" {
				s.sendError(request, reason)
				return true
			}
		}
		return false
	}
}

// Close releases this connection's object routes and realm subscription.
func (s *RuntimeDomainSession) Close() {
	<-s.mutex
	if s.closed {
		s.mutex <- struct{}{}
		return
	}
	s.closed = true
	unsubscribe := s.unsubscribe
	disposers := make([]func(), 0, len(s.consoleDisps))
	for _, dispose := range s.consoleDisps {
		disposers = append(disposers, dispose)
	}
	s.consoleDisps = map[string]func(){}
	s.announced = map[float64]struct{}{}
	s.mutex <- struct{}{}
	if unsubscribe != nil {
		unsubscribe()
	}
	for _, dispose := range disposers {
		dispose()
	}
	s.objects.Clear()
}

// SetObjectObserver installs semantic object recognition shared with the DOM
// adapter.
func (s *RuntimeDomainSession) SetObjectObserver(observer RuntimeObjectObserver) {
	s.objects.SetObserver(observer)
}

// ObjectRoute resolves a connection-local CDP object id for another domain.
func (s *RuntimeDomainSession) ObjectRoute(objectID string) *RuntimeObjectRoute {
	return s.objects.Resolve(objectID)
}

// ProjectCompletion projects a completion produced by another domain.
func (s *RuntimeDomainSession) ProjectCompletion(
	realm *InspectorRealmSession,
	completion RuntimeCompletion,
	group *string,
) *sessionformat.Object {
	return s.objects.Completion(realm, completion, group)
}

// ProjectRemoteObject projects one Runtime value produced by another domain.
func (s *RuntimeDomainSession) ProjectRemoteObject(
	realm *InspectorRealmSession,
	value RuntimeRemoteObject,
	group *string,
) *sessionformat.Object {
	return s.objects.Remote(realm, value, group)
}

// ReleaseProjectedGroup forgets connection-local ids for another domain's group.
func (s *RuntimeDomainSession) ReleaseProjectedGroup(group string) {
	s.objects.ReleaseGroup(group)
}

// NativeParameters replaces common object ids with native backend handles in a
// Host-only request.
func (s *RuntimeDomainSession) NativeParameters(params *sessionformat.Object) (*sessionformat.Object, error) {
	var visit func(value sessionformat.Value, key string) (sessionformat.Value, error)
	visit = func(value sessionformat.Value, key string) (sessionformat.Value, error) {
		if (key == "objectId" || hasObjectIDSuffix(key)) && value != nil {
			if text, ok := value.(string); ok {
				if route := s.objects.Resolve(text); route != nil {
					if route.Realm.NativeDomains.State == "unsupported" {
						return nil, fmt.Errorf("%s", route.Realm.NativeDomains.Reason)
					}
					return route.Handle, nil
				}
			}
			return value, nil
		}
		switch typed := value.(type) {
		case []any:
			items := make([]sessionformat.Value, len(typed))
			for index, item := range typed {
				parsed, err := visit(item, "")
				if err != nil {
					return nil, err
				}
				items[index] = parsed
			}
			return items, nil
		case *sessionformat.Object:
			object := sessionformat.NewObject()
			for _, name := range typed.Keys() {
				item, _ := typed.Get(name)
				parsed, err := visit(item, name)
				if err != nil {
					return nil, err
				}
				object.Set(name, parsed)
			}
			return object, nil
		}
		return value, nil
	}
	parsed, err := visit(params, "")
	if err != nil {
		return nil, err
	}
	object, ok := plainObject(parsed)
	if !ok {
		return nil, fmt.Errorf("Runtime params must be an object")
	}
	return object, nil
}

// ResolveObject resolves one realm-registry expression to a connection-local
// object id.
func (s *RuntimeDomainSession) ResolveObject(
	source SourceDescriptor,
	expression string,
	objectGroup *string,
) (*sessionformat.Object, error) {
	realm := s.realms.BySource(source)
	if realm == nil {
		return nil, fmt.Errorf("Cordis realm is no longer connected")
	}
	if realm.Runtime.State == "unsupported" {
		return nil, fmt.Errorf("%s", realm.Runtime.Reason)
	}
	generatePreview := true
	completion, err := realm.Runtime.Backend.Evaluate(RuntimeEvaluateRequest{
		Expression: expression, GeneratePreview: &generatePreview, ObjectGroup: objectGroup,
	})
	if err != nil {
		return nil, err
	}
	if completion.ExceptionDetails != nil {
		return nil, fmt.Errorf("Cordis object lookup failed")
	}
	projected, _ := s.objects.Completion(realm, completion, objectGroup).Get("result")
	object, ok := plainObject(projected)
	if !ok {
		return nil, fmt.Errorf("Cordis object lookup returned no RemoteObjectId")
	}
	return object, nil
}

func (s *RuntimeDomainSession) enable() (*sessionformat.Object, error) {
	<-s.mutex
	s.enabled = true
	s.mutex <- struct{}{}
	// The Go Host realm has no JavaScript engine, so its Runtime capability is
	// unsupported and is skipped here. DSH's Host realm is always supported, so
	// the loop never skips in the reference implementation (PARITY 未移植 C 类).
	for _, realm := range s.realms.All() {
		if realm.Runtime.State != "supported" || realm.Runtime.Backend == nil {
			continue
		}
		if err := realm.Runtime.Backend.Enable(); err != nil {
			s.resetEnabled()
			for _, other := range s.realms.All() {
				if other.Runtime.State == "supported" && other.Runtime.Backend != nil {
					_ = other.Runtime.Backend.Disable()
				}
			}
			return nil, err
		}
	}
	for _, realm := range s.realms.All() {
		s.attachConsole(realm)
		s.announce(realm)
	}
	return sessionformat.NewObject(), nil
}

func (s *RuntimeDomainSession) resetEnabled() {
	<-s.mutex
	s.enabled = false
	disposers := make([]func(), 0, len(s.consoleDisps))
	for _, dispose := range s.consoleDisps {
		disposers = append(disposers, dispose)
	}
	s.consoleDisps = map[string]func(){}
	s.announced = map[float64]struct{}{}
	s.mutex <- struct{}{}
	for _, dispose := range disposers {
		dispose()
	}
}

func (s *RuntimeDomainSession) disable() (*sessionformat.Object, error) {
	<-s.mutex
	disposers := make([]func(), 0, len(s.consoleDisps))
	for _, dispose := range s.consoleDisps {
		disposers = append(disposers, dispose)
	}
	s.consoleDisps = map[string]func(){}
	s.mutex <- struct{}{}
	for _, dispose := range disposers {
		dispose()
	}
	var firstErr error
	for _, realm := range s.realms.All() {
		if realm.Runtime.State != "supported" || realm.Runtime.Backend == nil {
			continue
		}
		if err := realm.Runtime.Backend.Disable(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	<-s.mutex
	s.enabled = false
	s.announced = map[float64]struct{}{}
	s.mutex <- struct{}{}
	s.objects.Clear()
	if firstErr != nil {
		return nil, firstErr
	}
	return sessionformat.NewObject(), nil
}

func (s *RuntimeDomainSession) evaluate(params *sessionformat.Object) (*sessionformat.Object, error) {
	parsed, err := parseCdpEvaluate(params)
	if err != nil {
		return nil, err
	}
	realm, err := s.realmFromSelector(parsed.cdpExecutionContextSelector, "contextId")
	if err != nil {
		return nil, err
	}
	backend, err := runtimeBackend(realm)
	if err != nil {
		return nil, err
	}
	request := parsed.request
	if context := backendContext(realm, parsed.cdpExecutionContextSelector, "contextId"); context != nil {
		request.Context = context
	}
	completion, err := backend.Evaluate(request)
	if err != nil {
		return nil, err
	}
	return s.objects.Completion(realm, completion, parsed.request.ObjectGroup), nil
}

func (s *RuntimeDomainSession) getProperties(request CdpRequest) bool {
	objectID, _ := request.Params.Get("objectId")
	text, ok := objectID.(string)
	if !ok {
		return false
	}
	route := s.objects.Resolve(text)
	if route == nil {
		return false
	}
	s.respond(request, func() (*sessionformat.Object, error) {
		_, parsed, err := parseCdpGetProperties(request.Params)
		if err != nil {
			return nil, err
		}
		backend, err := runtimeBackend(route.Realm)
		if err != nil {
			return nil, err
		}
		parsed.Handle = route.Handle
		properties, err := backend.GetProperties(parsed)
		if err != nil {
			return nil, err
		}
		return s.objects.Properties(route.Realm, properties, route.Group), nil
	})
	return true
}

func (s *RuntimeDomainSession) callFunction(request CdpRequest) bool {
	var objectID *string
	if raw, has := request.Params.Get("objectId"); has {
		if text, ok := raw.(string); ok {
			objectID = &text
		}
	}
	var receiver *RuntimeObjectRoute
	if objectID != nil {
		receiver = s.objects.Resolve(*objectID)
	}
	selectorParams, err := parseCdpContextSelector(request.Params, "executionContextId")
	var selected *InspectorRealmSession
	if err == nil {
		selected, err = s.realmFromOptionalSelector(selectorParams, "executionContextId")
		if err != nil {
			s.sendError(request, err.Error())
			return true
		}
	}
	if receiver == nil && selected == nil && objectID != nil {
		return false
	}
	var realm *InspectorRealmSession
	switch {
	case receiver != nil:
		realm = receiver.Realm
	case selected != nil:
		realm = selected
	default:
		host, hostErr := s.realms.Host()
		if hostErr != nil {
			s.sendError(request, hostErr.Error())
			return true
		}
		realm = host
	}
	if receiver != nil && selected != nil && receiver.Realm != selected {
		s.sendError(request, "Runtime.callFunctionOn receiver and execution context belong to different realms")
		return true
	}
	s.respond(request, func() (*sessionformat.Object, error) {
		parsed, err := parseCdpCallFunction(request.Params)
		if err != nil {
			return nil, err
		}
		backend, err := runtimeBackend(realm)
		if err != nil {
			return nil, err
		}
		group := parsed.request.ObjectGroup
		if group == nil && receiver != nil {
			group = receiver.Group
		}
		arguments := make([]RuntimeCallArgument, len(parsed.Arguments))
		for index, argument := range parsed.Arguments {
			routed, err := s.routeArgument(realm, argument)
			if err != nil {
				return nil, err
			}
			arguments[index] = routed
		}
		callRequest := parsed.request
		callRequest.Arguments = arguments
		if receiver != nil {
			handle := receiver.Handle
			callRequest.Receiver = &handle
		}
		if context := backendContext(realm, parsed.cdpExecutionContextSelector, "executionContextId"); context != nil {
			callRequest.Context = context
		}
		completion, err := backend.CallFunction(callRequest)
		if err != nil {
			return nil, err
		}
		return s.objects.Completion(realm, completion, group), nil
	})
	return true
}

func (s *RuntimeDomainSession) awaitPromise(request CdpRequest) bool {
	promise, _ := request.Params.Get("promiseObjectId")
	text, ok := promise.(string)
	if !ok {
		return false
	}
	route := s.objects.Resolve(text)
	if route == nil {
		return false
	}
	s.respond(request, func() (*sessionformat.Object, error) {
		_, parsed, err := parseCdpAwaitPromise(request.Params)
		if err != nil {
			return nil, err
		}
		backend, err := runtimeBackend(route.Realm)
		if err != nil {
			return nil, err
		}
		parsed.Promise = route.Handle
		completion, err := backend.AwaitPromise(parsed)
		if err != nil {
			return nil, err
		}
		return s.objects.Completion(route.Realm, completion, route.Group), nil
	})
	return true
}

func (s *RuntimeDomainSession) releaseObject(request CdpRequest) bool {
	objectID, _ := request.Params.Get("objectId")
	text, ok := objectID.(string)
	if !ok {
		return false
	}
	route := s.objects.Resolve(text)
	if route == nil {
		return false
	}
	s.respond(request, func() (*sessionformat.Object, error) {
		if _, err := parseCdpReleaseObject(request.Params); err != nil {
			return nil, err
		}
		backend, err := runtimeBackend(route.Realm)
		if err != nil {
			return nil, err
		}
		if err := backend.ReleaseObject(route.Handle); err != nil {
			return nil, err
		}
		s.objects.Release(text)
		return sessionformat.NewObject(), nil
	})
	return true
}

func (s *RuntimeDomainSession) releaseObjectGroup(params *sessionformat.Object) (*sessionformat.Object, error) {
	group, err := parseCdpReleaseObjectGroup(params)
	if err != nil {
		return nil, err
	}
	realms := s.objects.RealmsInGroup(group)
	var firstErr error
	for _, realm := range realms {
		if realm.Runtime.State != "supported" || realm.Runtime.Backend == nil {
			continue
		}
		if err := realm.Runtime.Backend.ReleaseObjectGroup(group); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	s.objects.ReleaseGroup(group)
	if firstErr != nil {
		return nil, firstErr
	}
	return sessionformat.NewObject(), nil
}

func (s *RuntimeDomainSession) globalLexicalScopeNames(params *sessionformat.Object) (*sessionformat.Object, error) {
	parsed, err := parseCdpGlobalLexicalScopeNames(params)
	if err != nil {
		return nil, err
	}
	realm, err := s.realmFromSelector(parsed, "executionContextId")
	if err != nil {
		return nil, err
	}
	backend, err := runtimeBackend(realm)
	if err != nil {
		return nil, err
	}
	names, err := backend.GlobalLexicalScopeNames(backendContext(realm, parsed, "executionContextId"))
	if err != nil {
		return nil, err
	}
	values := make([]sessionformat.Value, len(names))
	for index, name := range names {
		values[index] = name
	}
	return sessionformat.NewObject("names", values), nil
}

func (s *RuntimeDomainSession) discardConsoleEntries() (*sessionformat.Object, error) {
	var firstErr error
	for _, realm := range s.realms.All() {
		if realm.Console.State == "supported" && realm.Console.Backend != nil {
			if err := realm.Console.Backend.Clear(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if realm.Runtime.State == "supported" && realm.Runtime.Backend != nil {
			if err := realm.Runtime.Backend.ReleaseObjectGroup("console"); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	s.objects.ReleaseGroup("console")
	if firstErr != nil {
		return nil, firstErr
	}
	return sessionformat.NewObject(), nil
}

func (s *RuntimeDomainSession) realmFromSelector(
	params cdpExecutionContextSelector,
	numericKey string,
) (*InspectorRealmSession, error) {
	realm, err := s.realmFromOptionalSelector(params, numericKey)
	if err != nil {
		return nil, err
	}
	if realm != nil {
		return realm, nil
	}
	return s.realms.Host()
}

func (s *RuntimeDomainSession) realmFromOptionalSelector(
	params cdpExecutionContextSelector,
	numericKey string,
) (*InspectorRealmSession, error) {
	numeric := params.ContextID
	if numericKey == "executionContextId" {
		numeric = params.ExecutionContextID
	}
	if numeric != nil {
		realm := s.realms.ByContextID(*numeric)
		if realm != nil {
			return realm, nil
		}
		if *numeric < 0 {
			return nil, fmt.Errorf("Client execution context is no longer available")
		}
		return s.realms.Host()
	}
	if params.UniqueContextID != nil {
		unique := *params.UniqueContextID
		if realm := s.realms.ByUniqueContextID(unique); realm != nil {
			return realm, nil
		}
		if len(unique) >= 11 && unique[:11] == "dsh-client:" {
			return nil, fmt.Errorf("Client execution context is no longer available")
		}
		return s.realms.Host()
	}
	return nil, nil
}

func backendContext(
	realm *InspectorRealmSession,
	params cdpExecutionContextSelector,
	numericKey string,
) *RuntimeExecutionContext {
	if realm.Context.Kind != "native" {
		return nil
	}
	numeric := params.ContextID
	if numericKey == "executionContextId" {
		numeric = params.ExecutionContextID
	}
	if numeric != nil {
		return &RuntimeExecutionContext{Kind: "numeric", NumericID: *numeric}
	}
	if params.UniqueContextID != nil {
		return &RuntimeExecutionContext{Kind: "unique", UniqueID: *params.UniqueContextID}
	}
	return nil
}

func (s *RuntimeDomainSession) routeArgument(
	realm *InspectorRealmSession,
	argument cdpCallArgument,
) (RuntimeCallArgument, error) {
	if argument.Kind != "object" {
		return RuntimeCallArgument{Kind: argument.Kind, Value: argument.Value}, nil
	}
	route := s.objects.Resolve(argument.ObjectID)
	if route == nil || route.Realm != realm {
		return RuntimeCallArgument{}, fmt.Errorf("Runtime.callFunctionOn cannot pass an object between realms")
	}
	return RuntimeCallArgument{Kind: "object", Handle: route.Handle}, nil
}

func (s *RuntimeDomainSession) unsupportedNativeRoute(params *sessionformat.Object) string {
	for _, key := range []string{"contextId", "executionContextId"} {
		raw, has := params.Get(key)
		if !has {
			continue
		}
		number, ok := safeInteger(raw)
		if !ok {
			continue
		}
		realm := s.realms.ByContextID(float64(number))
		if realm != nil && realm.NativeDomains.State == "unsupported" {
			return realm.NativeDomains.Reason
		}
		if number < 0 && realm == nil {
			return "Client execution context is no longer available"
		}
	}
	if raw, has := params.Get("uniqueContextId"); has {
		if unique, ok := raw.(string); ok {
			realm := s.realms.ByUniqueContextID(unique)
			if realm != nil && realm.NativeDomains.State == "unsupported" {
				return realm.NativeDomains.Reason
			}
			if len(unique) >= 11 && unique[:11] == "dsh-client:" && realm == nil {
				return "Client execution context is no longer available"
			}
		}
	}
	for _, key := range params.Keys() {
		if key != "objectId" && !hasObjectIDSuffix(key) {
			continue
		}
		raw, _ := params.Get(key)
		text, ok := raw.(string)
		if !ok {
			continue
		}
		if route := s.objects.Resolve(text); route != nil && route.Realm.NativeDomains.State == "unsupported" {
			return route.Realm.NativeDomains.Reason
		}
	}
	return ""
}

func (s *RuntimeDomainSession) receiveRealm(event InspectorRealmSessionEvent) {
	if event.Type == InspectorRealmSessionOpened {
		<-s.mutex
		enabled := s.enabled
		closed := s.closed
		s.mutex <- struct{}{}
		if !enabled || closed {
			return
		}
		go func() {
			if event.Session.Runtime.State != "supported" || event.Session.Runtime.Backend == nil {
				return
			}
			if err := event.Session.Runtime.Backend.Enable(); err != nil {
				if event.Session.Close != nil {
					event.Session.Close()
				}
				return
			}
			<-s.mutex
			active := s.enabled && !s.closed && containsSession(s.realms.All(), event.Session)
			s.mutex <- struct{}{}
			if !active {
				return
			}
			s.attachConsole(event.Session)
			s.announce(event.Session)
		}()
		return
	}
	<-s.mutex
	dispose, hasDispose := s.consoleDisps[event.Session.Descriptor.RealmID]
	delete(s.consoleDisps, event.Session.Descriptor.RealmID)
	s.mutex <- struct{}{}
	if hasDispose {
		dispose()
	}
	s.objects.ReleaseRealm(event.Session)
	s.destroy(event.Session)
}

func containsSession(sessions []*InspectorRealmSession, target *InspectorRealmSession) bool {
	for _, session := range sessions {
		if session == target {
			return true
		}
	}
	return false
}

func (s *RuntimeDomainSession) attachConsole(realm *InspectorRealmSession) {
	if realm.Console.State != "supported" || realm.Console.Backend == nil {
		return
	}
	<-s.mutex
	if _, exists := s.consoleDisps[realm.Descriptor.RealmID]; exists {
		s.mutex <- struct{}{}
		return
	}
	s.mutex <- struct{}{}
	dispose := realm.Console.Backend.Subscribe(func(event RuntimeConsoleBackendEvent) {
		<-s.mutex
		enabled := s.enabled
		s.mutex <- struct{}{}
		if !enabled {
			return
		}
		s.transport.Send(s.objects.ConsoleEvent(realm, event))
	})
	<-s.mutex
	s.consoleDisps[realm.Descriptor.RealmID] = dispose
	s.mutex <- struct{}{}
}

func (s *RuntimeDomainSession) announce(realm *InspectorRealmSession) {
	if realm.Context.Kind != "synthetic" {
		return
	}
	<-s.mutex
	if !s.enabled {
		s.mutex <- struct{}{}
		return
	}
	if _, announced := s.announced[realm.Context.ID]; announced {
		s.mutex <- struct{}{}
		return
	}
	s.announced[realm.Context.ID] = struct{}{}
	s.mutex <- struct{}{}
	s.transport.Send(sessionformat.NewObject(
		"method", "Runtime.executionContextCreated",
		"params", sessionformat.NewObject("context", sessionformat.NewObject(
			"id", realm.Context.ID,
			"uniqueId", realm.Context.UniqueID,
			"origin", realm.Context.Origin,
			"name", "Client — "+realm.Descriptor.Label,
			"auxData", sessionformat.NewObject(
				"isDefault", false,
				"type", "dsh-client",
				"sourceId", realm.Descriptor.SourceID,
			),
		)),
	))
}

func (s *RuntimeDomainSession) destroy(realm *InspectorRealmSession) {
	if realm.Context.Kind != "synthetic" {
		return
	}
	<-s.mutex
	_, announced := s.announced[realm.Context.ID]
	delete(s.announced, realm.Context.ID)
	s.mutex <- struct{}{}
	if !announced {
		return
	}
	s.transport.Send(sessionformat.NewObject(
		"method", "Runtime.executionContextDestroyed",
		"params", sessionformat.NewObject(
			"executionContextId", realm.Context.ID,
			"executionContextUniqueId", realm.Context.UniqueID,
		),
	))
}

func (s *RuntimeDomainSession) respond(request CdpRequest, operation func() (*sessionformat.Object, error)) {
	RespondToCdpRequest(s.transport, request, operation)
}

func (s *RuntimeDomainSession) sendError(request CdpRequest, message string) {
	s.transport.Send(CdpError(request.ID, -32000, message))
}

func runtimeBackend(realm *InspectorRealmSession) (RuntimeBackend, error) {
	if realm.Runtime.State == "unsupported" || realm.Runtime.Backend == nil {
		return nil, fmt.Errorf("%s", realm.Runtime.Reason)
	}
	return realm.Runtime.Backend, nil
}

func hasObjectIDSuffix(key string) bool {
	const suffix = "ObjectId"
	return len(key) > len(suffix)-1 && key[len(key)-len(suffix):] == suffix
}
