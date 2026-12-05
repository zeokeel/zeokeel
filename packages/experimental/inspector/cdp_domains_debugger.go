// Port of DSH packages/experimental/inspector/src/worker/cdp/domains/debugger/
// {cdp-params,projector,script-registry,session}.ts.
//
// Per-DevTools Debugger and source routing across Host and Client realms. The
// Go host has no native V8 debugger transport, so Host scripts are never
// announced and every native fallback reports the Host capability reason.

package inspector

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// parseDebuggerCallFrameEvaluation parses Debugger.evaluateOnCallFrame without
// silently accepting unsupported options.
func parseDebuggerCallFrameEvaluation(params *sessionformat.Object) (RuntimeCallFrameEvaluationRequest, error) {
	if err := ExactKeys(params, []string{
		"callFrameId", "expression", "objectGroup", "includeCommandLineAPI", "silent", "returnByValue",
		"generatePreview", "throwOnSideEffect", "timeout",
	}, "Debugger.evaluateOnCallFrame parameters"); err != nil {
		return RuntimeCallFrameEvaluationRequest{}, err
	}
	callFrameID, _ := params.Get("callFrameId")
	callFrameText, callFrameOK := callFrameID.(string)
	expression, _ := params.Get("expression")
	expressionText, expressionOK := expression.(string)
	if !callFrameOK || !expressionOK {
		return RuntimeCallFrameEvaluationRequest{}, fmt.Errorf(
			"Debugger.evaluateOnCallFrame requires callFrameId and expression")
	}
	request := RuntimeCallFrameEvaluationRequest{CallFrameID: callFrameText, Expression: expressionText}
	if timeout, has := params.Get("timeout"); has && timeout != nil {
		number, ok := timeout.(float64)
		if !ok || isNotFinite(number) || number < 0 {
			return RuntimeCallFrameEvaluationRequest{}, fmt.Errorf(
				"Debugger.evaluateOnCallFrame timeout must be a non-negative number")
		}
		request.TimeoutMs = &number
	}
	var err error
	if request.ObjectGroup, err = optionalStringPtr(params, "objectGroup"); err != nil {
		return RuntimeCallFrameEvaluationRequest{}, err
	}
	for _, target := range []struct {
		key   string
		field **bool
	}{
		{"includeCommandLineAPI", &request.IncludeCommandLineAPI},
		{"silent", &request.Silent},
		{"returnByValue", &request.ReturnByValue},
		{"generatePreview", &request.GeneratePreview},
		{"throwOnSideEffect", &request.ThrowOnSideEffect},
	} {
		parsed, ok, err := OptionalBoolean(params, target.key)
		if err != nil {
			return RuntimeCallFrameEvaluationRequest{}, err
		}
		if ok {
			value := parsed
			*target.field = &value
		}
	}
	return request, nil
}

// requestScriptID finds a ScriptId carried directly or by a Debugger location
// parameter.
func requestScriptID(params *sessionformat.Object) string {
	if raw, has := params.Get("scriptId"); has {
		if text, ok := raw.(string); ok {
			return text
		}
	}
	for _, key := range []string{"location", "start", "end"} {
		raw, has := params.Get(key)
		if !has || raw == nil {
			continue
		}
		location, ok := plainObject(raw)
		if !ok {
			continue
		}
		if value, has := location.Get("scriptId"); has {
			if text, ok := value.(string); ok {
				return text
			}
		}
	}
	return ""
}

// DebuggerScriptRoute is one script and the realm source backend that owns its
// content.
type DebuggerScriptRoute struct {
	// Realm is the owning realm session.
	Realm *InspectorRealmSession
	// Source is the source catalog backend.
	Source SourceBackend
	// Script is the realm-neutral descriptor.
	Script RuntimeScript
}

// DebuggerScriptRegistry tracks active and retired scripts without exposing
// source transport ids.
type DebuggerScriptRegistry struct {
	mutex              sync.Mutex
	routes             map[string]*DebuggerScriptRoute
	order              []string
	retiredUnsupported map[string]struct{}
}

// NewDebuggerScriptRegistry creates an empty registry.
func NewDebuggerScriptRegistry() *DebuggerScriptRegistry {
	return &DebuggerScriptRegistry{
		routes: map[string]*DebuggerScriptRoute{}, retiredUnsupported: map[string]struct{}{},
	}
}

// Register registers one realm script under its globally unique script key.
func (r *DebuggerScriptRegistry) Register(route DebuggerScriptRoute) (string, bool, error) {
	scriptID, err := CdpStringID(route.Script.ScriptKey, "scriptId")
	if err != nil {
		return "", false, err
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	current, exists := r.routes[scriptID]
	if exists && current.Realm != route.Realm {
		return "", false, fmt.Errorf("Inspector realms produced the same script key %s", scriptID)
	}
	stored := route
	r.routes[scriptID] = &stored
	if !exists {
		r.order = append(r.order, scriptID)
	}
	return scriptID, !exists, nil
}

// Resolve resolves an active CDP ScriptId.
func (r *DebuggerScriptRegistry) Resolve(scriptID string) *DebuggerScriptRoute {
	if _, err := CdpStringID(scriptID, "scriptId"); err != nil {
		return nil
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.routes[scriptID]
}

// ByURL resolves a script by its exact URL.
func (r *DebuggerScriptRegistry) ByURL(url string) *DebuggerScriptRoute {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for _, scriptID := range r.order {
		route := r.routes[scriptID]
		if route != nil && route.Script.URL == url {
			return route
		}
	}
	return nil
}

// ByHash resolves a script by its exact content hash.
func (r *DebuggerScriptRegistry) ByHash(hash string) *DebuggerScriptRoute {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for _, scriptID := range r.order {
		route := r.routes[scriptID]
		if route != nil && route.Script.Hash == hash {
			return route
		}
	}
	return nil
}

// ByURLPattern resolves the first script whose URL matches a regular
// expression.
func (r *DebuggerScriptRegistry) ByURLPattern(pattern string) *DebuggerScriptRoute {
	expression, err := regexp.Compile(pattern)
	if err != nil {
		return nil
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for _, scriptID := range r.order {
		route := r.routes[scriptID]
		if route != nil && expression.MatchString(route.Script.URL) {
			return route
		}
	}
	return nil
}

// WasUnsupported tests whether a disconnected script belonged to a realm
// without active debugging.
func (r *DebuggerScriptRegistry) WasUnsupported(scriptID string) bool {
	if _, err := CdpStringID(scriptID, "scriptId"); err != nil {
		return false
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	_, retired := r.retiredUnsupported[scriptID]
	return retired
}

// RemoveRealm forgets scripts for one closed realm while retaining their
// unsupported identity.
func (r *DebuggerScriptRegistry) RemoveRealm(realm *InspectorRealmSession) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for _, scriptID := range append([]string{}, r.order...) {
		route := r.routes[scriptID]
		if route == nil || route.Realm != realm {
			continue
		}
		delete(r.routes, scriptID)
		r.order = removeString(r.order, scriptID)
		if realm.Debugger.State == "unsupported" {
			r.retiredUnsupported[scriptID] = struct{}{}
		}
	}
}

// Clear forgets all active and retired script routes.
func (r *DebuggerScriptRegistry) Clear() {
	r.mutex.Lock()
	r.routes = map[string]*DebuggerScriptRoute{}
	r.order = nil
	r.retiredUnsupported = map[string]struct{}{}
	r.mutex.Unlock()
}

// DebuggerDomainSession owns Debugger lifecycle, shared script projection, and
// the Host-native fallback.
type DebuggerDomainSession struct {
	transport    CdpTransport
	realms       *InspectorRealmSessionSet
	runtime      *RuntimeDomainSession
	scripts      *DebuggerScriptRegistry
	sourceDisps  map[string]func()
	debuggerDisp map[string]func()
	callFrames   map[string]*InspectorRealmSession
	unsubscribe  func()
	native       *HostNativeDomainSession
	enableReq    RuntimeDebuggerEnableRequest
	enabled      bool
	closed       bool
	mutex        sync.Mutex
}

// NewDebuggerDomainSession creates the Debugger adapter for one connection.
func NewDebuggerDomainSession(
	transport CdpTransport,
	realms *InspectorRealmSessionSet,
	runtime *RuntimeDomainSession,
) *DebuggerDomainSession {
	session := &DebuggerDomainSession{
		transport: transport, realms: realms, runtime: runtime,
		scripts:      NewDebuggerScriptRegistry(),
		sourceDisps:  map[string]func(){},
		debuggerDisp: map[string]func(){},
		callFrames:   map[string]*InspectorRealmSession{},
	}
	// DSH throws when no realm exposes a native debugger transport. The Go
	// host has no V8 at all, so the native fallback answers with the Host
	// capability reason instead of refusing the whole connection (PARITY
	// 未移植 C 类).
	native, err := realms.Host()
	if err == nil {
		session.native = NewHostNativeDomainSession(transport, native.NativeDomains)
	} else {
		session.native = NewHostNativeDomainSession(transport,
			UnsupportedCapability[NativeDomainBackend]("Host Inspector realm session is unavailable"))
	}
	session.unsubscribe = realms.Subscribe(func(event InspectorRealmSessionEvent) {
		session.receiveRealm(event)
	})
	return session
}

// Handle handles one Debugger request.
func (s *DebuggerDomainSession) Handle(request CdpRequest) bool {
	if !strings.HasPrefix(request.Method, "Debugger.") {
		return false
	}
	switch request.Method {
	case "Debugger.enable":
		s.respond(request, func() (*sessionformat.Object, error) { return s.enable(request.Params) })
		return true
	case "Debugger.disable":
		if err := ExactKeys(request.Params, []string{}, "Debugger.disable parameters"); err != nil {
			s.respond(request, func() (*sessionformat.Object, error) { return nil, err })
			return true
		}
		s.respond(request, s.disable)
		return true
	case "Debugger.getScriptSource":
		s.respond(request, func() (*sessionformat.Object, error) { return s.getScriptSource(request.Params) })
		return true
	case "Debugger.searchInContent":
		s.respond(request, func() (*sessionformat.Object, error) { return s.searchInContent(request.Params) })
		return true
	case "Debugger.evaluateOnCallFrame":
		s.respond(request, func() (*sessionformat.Object, error) {
			return s.evaluateOnCallFrame(request.Params)
		})
		return true
	case "Debugger.pause":
		if err := ExactKeys(request.Params, []string{}, "Debugger.pause parameters"); err != nil {
			s.respond(request, func() (*sessionformat.Object, error) { return nil, err })
			return true
		}
		s.respond(request, s.pause)
		return true
	case "Debugger.resume":
		s.respond(request, func() (*sessionformat.Object, error) { return s.resume(request.Params) })
		return true
	default:
		s.forwardNative(request)
		return true
	}
}

// Close releases source and debugger subscriptions.
func (s *DebuggerDomainSession) Close() {
	s.mutex.Lock()
	if s.closed {
		s.mutex.Unlock()
		return
	}
	s.closed = true
	unsubscribe := s.unsubscribe
	detach := s.detachCapabilitiesLocked()
	s.callFrames = map[string]*InspectorRealmSession{}
	s.mutex.Unlock()
	if unsubscribe != nil {
		unsubscribe()
	}
	detach()
	s.scripts.Clear()
	if s.native != nil {
		s.native.Close()
	}
	s.runtime.ReleaseProjectedGroup("backtrace")
}

func (s *DebuggerDomainSession) enable(params *sessionformat.Object) (*sessionformat.Object, error) {
	if err := ExactKeys(params, []string{"maxScriptsCacheSize"}, "Debugger.enable parameters"); err != nil {
		return nil, err
	}
	s.mutex.Lock()
	alreadyEnabled := s.enabled
	s.mutex.Unlock()
	if alreadyEnabled {
		return sessionformat.NewObject(), nil
	}
	enableRequest := RuntimeDebuggerEnableRequest{}
	if raw, has := params.Get("maxScriptsCacheSize"); has && raw != nil {
		number, ok := raw.(float64)
		if !ok || isNotFinite(number) || number < 0 {
			return nil, fmt.Errorf("Debugger.enable maxScriptsCacheSize must be a non-negative number")
		}
		enableRequest.MaxScriptsCacheSize = &number
	}
	s.mutex.Lock()
	s.enableReq = enableRequest
	s.enabled = true
	s.mutex.Unlock()
	for _, realm := range s.realms.All() {
		s.attachCapabilities(realm)
	}
	for _, realm := range s.realms.All() {
		if realm.Debugger.State == "supported" && realm.Debugger.Backend != nil {
			if _, err := realm.Debugger.Backend.Enable(enableRequest); err != nil {
				s.mutex.Lock()
				s.enabled = false
				s.enableReq = RuntimeDebuggerEnableRequest{}
				s.mutex.Unlock()
				for _, other := range s.realms.All() {
					if other.Debugger.State == "supported" && other.Debugger.Backend != nil {
						_, _ = other.Debugger.Backend.Disable()
					}
				}
				return nil, err
			}
		}
	}
	for _, realm := range s.realms.All() {
		if err := s.publishCatalog(realm); err != nil {
			return nil, err
		}
	}
	return sessionformat.NewObject(), nil
}

func (s *DebuggerDomainSession) disable() (*sessionformat.Object, error) {
	s.mutex.Lock()
	s.enabled = false
	s.enableReq = RuntimeDebuggerEnableRequest{}
	detach := s.detachCapabilitiesLocked()
	s.callFrames = map[string]*InspectorRealmSession{}
	s.mutex.Unlock()
	detach()
	s.scripts.Clear()
	s.runtime.ReleaseProjectedGroup("backtrace")
	var firstErr error
	for _, realm := range s.realms.All() {
		if realm.Debugger.State == "supported" && realm.Debugger.Backend != nil {
			if _, err := realm.Debugger.Backend.Disable(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return sessionformat.NewObject(), nil
}

func (s *DebuggerDomainSession) getScriptSource(params *sessionformat.Object) (*sessionformat.Object, error) {
	if err := ExactKeys(params, []string{"scriptId"}, "Debugger.getScriptSource parameters"); err != nil {
		return nil, err
	}
	scriptID, _ := params.Get("scriptId")
	text, ok := scriptID.(string)
	if !ok {
		return nil, fmt.Errorf("Debugger.getScriptSource requires scriptId")
	}
	if route := s.scripts.Resolve(text); route != nil {
		source, err := route.Source.GetScriptSource(route.Script.ScriptKey)
		if err != nil {
			return nil, err
		}
		return sessionformat.NewObject("scriptSource", source), nil
	}
	if s.scripts.WasUnsupported(text) || strings.HasPrefix(text, "client:") {
		return nil, fmt.Errorf("Client script is no longer available")
	}
	return s.nativeRequest("Debugger.getScriptSource", params)
}

func (s *DebuggerDomainSession) searchInContent(params *sessionformat.Object) (*sessionformat.Object, error) {
	if err := ExactKeys(params, []string{"scriptId", "query", "caseSensitive", "isRegex"},
		"Debugger.searchInContent parameters"); err != nil {
		return nil, err
	}
	scriptID, _ := params.Get("scriptId")
	scriptText, scriptOK := scriptID.(string)
	query, _ := params.Get("query")
	queryText, queryOK := query.(string)
	if !scriptOK || !queryOK {
		return nil, fmt.Errorf("Debugger.searchInContent requires scriptId and query")
	}
	caseSensitive := false
	if raw, has := params.Get("caseSensitive"); has && raw != nil {
		value, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("Debugger.searchInContent caseSensitive must be a boolean")
		}
		caseSensitive = value
	}
	isRegex := false
	if raw, has := params.Get("isRegex"); has && raw != nil {
		value, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("Debugger.searchInContent isRegex must be a boolean")
		}
		isRegex = value
	}
	route := s.scripts.Resolve(scriptText)
	if route == nil {
		if s.scripts.WasUnsupported(scriptText) || strings.HasPrefix(scriptText, "client:") {
			return nil, fmt.Errorf("Client script is no longer available")
		}
		return s.nativeRequest("Debugger.searchInContent", params)
	}
	source, err := route.Source.GetScriptSource(route.Script.ScriptKey)
	if err != nil {
		return nil, err
	}
	matches, err := debuggerSearchLines(source, queryText, caseSensitive, isRegex)
	if err != nil {
		return nil, err
	}
	return sessionformat.NewObject("result", matches), nil
}

func (s *DebuggerDomainSession) evaluateOnCallFrame(params *sessionformat.Object) (*sessionformat.Object, error) {
	parsed, err := parseDebuggerCallFrameEvaluation(params)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(parsed.CallFrameID, "client:") {
		return nil, fmt.Errorf("Client native debugging is unavailable")
	}
	s.mutex.Lock()
	realm := s.callFrames[parsed.CallFrameID]
	s.mutex.Unlock()
	if realm == nil {
		realm, err = s.supportedDebugger()
		if err != nil {
			return nil, err
		}
	}
	if realm.Debugger.State == "unsupported" || realm.Debugger.Backend == nil {
		return nil, fmt.Errorf("%s", realm.Debugger.Reason)
	}
	objectGroup := "backtrace"
	if parsed.ObjectGroup != nil {
		objectGroup = *parsed.ObjectGroup
	}
	parsed.ObjectGroup = &objectGroup
	completion, err := realm.Debugger.Backend.EvaluateOnCallFrame(parsed)
	if err != nil {
		return nil, err
	}
	return s.runtime.ProjectCompletion(realm, completion, &objectGroup), nil
}

func (s *DebuggerDomainSession) pause() (*sessionformat.Object, error) {
	supported := s.supportedRealms()
	if len(supported) == 0 {
		return nil, fmt.Errorf("Debugger.pause is unsupported by every active realm")
	}
	merged := sessionformat.NewObject()
	for _, realm := range supported {
		result, err := realm.Debugger.Backend.Pause()
		if err != nil {
			return nil, err
		}
		mergeObjects(merged, result)
	}
	return merged, nil
}

func (s *DebuggerDomainSession) resume(params *sessionformat.Object) (*sessionformat.Object, error) {
	if err := ExactKeys(params, []string{"terminateOnResume"}, "Debugger.resume parameters"); err != nil {
		return nil, err
	}
	request := RuntimeDebuggerResumeRequest{}
	if parsed, ok, err := OptionalBoolean(params, "terminateOnResume"); err != nil {
		return nil, err
	} else if ok {
		request.TerminateOnResume = &parsed
	}
	supported := s.supportedRealms()
	if len(supported) == 0 {
		return nil, fmt.Errorf("Debugger.resume is unsupported by every active realm")
	}
	merged := sessionformat.NewObject()
	for _, realm := range supported {
		result, err := realm.Debugger.Backend.Resume(request)
		if err != nil {
			return nil, err
		}
		mergeObjects(merged, result)
	}
	return merged, nil
}

func (s *DebuggerDomainSession) forwardNative(request CdpRequest) {
	unsupported := s.unsupportedRoute(request.Params)
	if unsupported != "" {
		SendCdpFailure(s.transport, request, fmt.Errorf("%s", unsupported))
		return
	}
	params, err := s.runtime.NativeParameters(request.Params)
	if err != nil {
		SendCdpFailure(s.transport, request, err)
		return
	}
	RespondToCdpRequest(s.transport, request, func() (*sessionformat.Object, error) {
		return s.nativeRequest(request.Method, params)
	})
}

func (s *DebuggerDomainSession) nativeRequest(method string, params *sessionformat.Object) (*sessionformat.Object, error) {
	if s.native == nil || s.native.target == nil {
		reason := "Host Inspector realm session is unavailable"
		if s.native != nil {
			reason = s.native.unsupported
		}
		return nil, fmt.Errorf("%s", reason)
	}
	return s.native.target.Request(method, params)
}

func (s *DebuggerDomainSession) unsupportedRoute(params *sessionformat.Object) string {
	if scriptID := requestScriptID(params); scriptID != "" {
		route := s.scripts.Resolve(scriptID)
		if route != nil && route.Realm.Debugger.State == "unsupported" {
			return route.Realm.Debugger.Reason
		}
		if route == nil && s.scripts.WasUnsupported(scriptID) {
			return "Client script is no longer available"
		}
	}
	if raw, has := params.Get("url"); has {
		if url, ok := raw.(string); ok {
			if route := s.scripts.ByURL(url); route != nil && route.Realm.Debugger.State == "unsupported" {
				return route.Realm.Debugger.Reason
			}
		}
	}
	if raw, has := params.Get("urlRegex"); has {
		if pattern, ok := raw.(string); ok {
			if route := s.scripts.ByURLPattern(pattern); route != nil &&
				route.Realm.Debugger.State == "unsupported" {
				return route.Realm.Debugger.Reason
			}
		}
	}
	if raw, has := params.Get("scriptHash"); has {
		if hash, ok := raw.(string); ok {
			if route := s.scripts.ByHash(hash); route != nil && route.Realm.Debugger.State == "unsupported" {
				return route.Realm.Debugger.Reason
			}
		}
	}
	if raw, has := params.Get("objectId"); has {
		if objectID, ok := raw.(string); ok {
			if route := s.runtime.ObjectRoute(objectID); route != nil &&
				route.Realm.Debugger.State == "unsupported" {
				return route.Realm.Debugger.Reason
			}
		}
	}
	return ""
}

func (s *DebuggerDomainSession) receiveRealm(event InspectorRealmSessionEvent) {
	if event.Type == InspectorRealmSessionOpened {
		s.mutex.Lock()
		enabled := s.enabled
		s.mutex.Unlock()
		if enabled {
			_ = s.enableRealm(event.Session)
		}
		return
	}
	s.mutex.Lock()
	sourceDispose := s.sourceDisps[event.Session.Descriptor.RealmID]
	delete(s.sourceDisps, event.Session.Descriptor.RealmID)
	debuggerDispose := s.debuggerDisp[event.Session.Descriptor.RealmID]
	delete(s.debuggerDisp, event.Session.Descriptor.RealmID)
	for callFrameID, realm := range s.callFrames {
		if realm == event.Session {
			delete(s.callFrames, callFrameID)
		}
	}
	s.mutex.Unlock()
	if sourceDispose != nil {
		sourceDispose()
	}
	if debuggerDispose != nil {
		debuggerDispose()
	}
	s.scripts.RemoveRealm(event.Session)
}

func (s *DebuggerDomainSession) enableRealm(realm *InspectorRealmSession) error {
	s.attachCapabilities(realm)
	if realm.Debugger.State == "supported" && realm.Debugger.Backend != nil {
		s.mutex.Lock()
		request := s.enableReq
		s.mutex.Unlock()
		if _, err := realm.Debugger.Backend.Enable(request); err != nil {
			return err
		}
	}
	return s.publishCatalog(realm)
}

func (s *DebuggerDomainSession) attachCapabilities(realm *InspectorRealmSession) {
	s.mutex.Lock()
	_, hasSource := s.sourceDisps[realm.Descriptor.RealmID]
	_, hasDebugger := s.debuggerDisp[realm.Descriptor.RealmID]
	s.mutex.Unlock()
	if realm.Sources.State == "supported" && realm.Sources.Backend != nil && !hasSource {
		source := realm.Sources.Backend
		dispose := source.Subscribe(func(script RuntimeScript) {
			s.publishScript(realm, source, script)
		})
		s.mutex.Lock()
		s.sourceDisps[realm.Descriptor.RealmID] = dispose
		s.mutex.Unlock()
	}
	if realm.Debugger.State == "supported" && realm.Debugger.Backend != nil && !hasDebugger {
		dispose := realm.Debugger.Backend.Subscribe(func(event RuntimeDebuggerEvent) {
			s.publishDebuggerEvent(realm, event)
		})
		s.mutex.Lock()
		s.debuggerDisp[realm.Descriptor.RealmID] = dispose
		s.mutex.Unlock()
	}
}

func (s *DebuggerDomainSession) publishCatalog(realm *InspectorRealmSession) error {
	s.mutex.Lock()
	enabled := s.enabled
	s.mutex.Unlock()
	if !enabled || realm.Sources.State != "supported" || realm.Sources.Backend == nil {
		return nil
	}
	scripts, err := realm.Sources.Backend.ListScripts()
	if err != nil {
		return err
	}
	for _, script := range scripts {
		s.publishScript(realm, realm.Sources.Backend, script)
	}
	return nil
}

func (s *DebuggerDomainSession) publishScript(
	realm *InspectorRealmSession,
	source SourceBackend,
	script RuntimeScript,
) {
	s.mutex.Lock()
	closed := s.closed
	enabled := s.enabled
	s.mutex.Unlock()
	if closed || !enabled || !containsSession(s.realms.All(), realm) {
		return
	}
	_, fresh, err := s.scripts.Register(DebuggerScriptRoute{Realm: realm, Source: source, Script: script})
	if err != nil {
		return
	}
	if fresh {
		s.transport.Send(CdpScriptParsed(*realm, script))
	}
}

func (s *DebuggerDomainSession) publishDebuggerEvent(realm *InspectorRealmSession, event RuntimeDebuggerEvent) {
	s.mutex.Lock()
	enabled := s.enabled
	if event.Type == "paused" {
		for _, frame := range event.CallFrames {
			s.callFrames[frame.CallFrameID] = realm
		}
	} else if event.Type == "resumed" {
		for callFrameID, owner := range s.callFrames {
			if owner == realm {
				delete(s.callFrames, callFrameID)
			}
		}
	}
	s.mutex.Unlock()
	if !enabled {
		return
	}
	s.transport.Send(CdpDebuggerEvent(*realm, event, func(value RuntimeRemoteObject, group string) *sessionformat.Object {
		groupValue := group
		return s.runtime.ProjectRemoteObject(realm, value, &groupValue)
	}))
	if event.Type == "resumed" {
		s.runtime.ReleaseProjectedGroup("backtrace")
	}
}

func (s *DebuggerDomainSession) supportedRealms() []*InspectorRealmSession {
	realms := make([]*InspectorRealmSession, 0)
	for _, realm := range s.realms.All() {
		if realm.Debugger.State == "supported" && realm.Debugger.Backend != nil {
			realms = append(realms, realm)
		}
	}
	return realms
}

func (s *DebuggerDomainSession) supportedDebugger() (*InspectorRealmSession, error) {
	for _, realm := range s.realms.All() {
		if realm.Debugger.State == "supported" && realm.Debugger.Backend != nil {
			return realm, nil
		}
	}
	return nil, fmt.Errorf("No active realm supports call-frame evaluation")
}

func (s *DebuggerDomainSession) detachCapabilitiesLocked() func() {
	sources := make([]func(), 0, len(s.sourceDisps))
	for _, dispose := range s.sourceDisps {
		sources = append(sources, dispose)
	}
	s.sourceDisps = map[string]func(){}
	debuggers := make([]func(), 0, len(s.debuggerDisp))
	for _, dispose := range s.debuggerDisp {
		debuggers = append(debuggers, dispose)
	}
	s.debuggerDisp = map[string]func(){}
	return func() {
		for _, dispose := range sources {
			dispose()
		}
		for _, dispose := range debuggers {
			dispose()
		}
	}
}

func (s *DebuggerDomainSession) respond(request CdpRequest, operation func() (*sessionformat.Object, error)) {
	RespondToCdpRequest(s.transport, request, operation)
}

func mergeObjects(target *sessionformat.Object, source *sessionformat.Object) {
	if source == nil {
		return
	}
	for _, key := range source.Keys() {
		value, _ := source.Get(key)
		target.Set(key, value)
	}
}

func debuggerSearchLines(
	source string,
	query string,
	caseSensitive bool,
	isRegex bool,
) ([]sessionformat.Value, error) {
	var expression *regexp.Regexp
	if isRegex {
		pattern := query
		if !caseSensitive {
			pattern = "(?i)" + pattern
		}
		compiled, err := regexp.Compile(pattern)
		if err != nil {
			return nil, err
		}
		expression = compiled
	}
	expected := query
	if !caseSensitive {
		expected = strings.ToLower(query)
	}
	result := []sessionformat.Value{}
	for index, line := range strings.Split(source, "\n") {
		matches := false
		if expression != nil {
			matches = expression.MatchString(line)
		} else if caseSensitive {
			matches = strings.Contains(line, expected)
		} else {
			matches = strings.Contains(strings.ToLower(line), expected)
		}
		if matches {
			result = append(result, sessionformat.NewObject(
				"lineNumber", float64(index), "lineContent", line,
			))
		}
	}
	return result, nil
}
