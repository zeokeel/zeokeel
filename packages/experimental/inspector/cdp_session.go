// Port of DSH packages/experimental/inspector/src/worker/cdp/session.ts.
//
// One DevTools connection: explicit local-domain routing, the realm-local CDP
// domains, and the diagnostic `DSHInspector` domain.

package inspector

import (
	"fmt"
	"sync"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// CdpSession is one DevTools connection's dispatcher.
type CdpSession struct {
	transport   CdpTransport
	target      CdpTargetDescriptor
	sources     *SourceRegistry
	network     *NetworkDomain
	realms      *InspectorRealmSessionSet
	domBackend  *CordisDomBackend
	dom         *CordisDomSession
	scopedDom   *CordisDomBackend
	scoped      *CordisDomSession
	cordisTrees CordisRuntimeTreeReader
	clientSrc   string
	hasClient   bool

	nativeDomains      *HostNativeDomainSession
	runtime            *RuntimeDomainSession
	debugger           *DebuggerDomainSession
	diagnosticsEnabled bool
	unsubscribeSources func()
	mutex              chan struct{}
	// closeOnce makes Close idempotent: the endpoint's shutdown and the
	// connection handler's exit may both close the same session.
	closeOnce sync.Once
}

// NewCdpSession creates one connection dispatcher.
func NewCdpSession(
	transport CdpTransport,
	target CdpTargetDescriptor,
	sources *SourceRegistry,
	network *NetworkDomain,
	realmRegistry *InspectorRealmRegistry,
	domBackend *CordisDomBackend,
	cordisTrees CordisRuntimeTreeReader,
	clientSourceID string,
	hasClient bool,
) (*CdpSession, error) {
	lock := make(chan struct{}, 1)
	lock <- struct{}{}
	session := &CdpSession{
		transport: transport, target: target, sources: sources, network: network,
		domBackend: domBackend, cordisTrees: cordisTrees,
		clientSrc: clientSourceID, hasClient: hasClient, mutex: lock,
	}
	session.realms = NewInspectorRealmSessionSet(realmRegistry, clientSourceID, hasClient)
	host, err := session.realms.Host()
	if err != nil {
		session.realms.Close()
		return nil, err
	}
	session.nativeDomains = NewHostNativeDomainSession(transport, host.NativeDomains)
	session.runtime = NewRuntimeDomainSession(transport, session.realms)
	session.debugger = NewDebuggerDomainSession(transport, session.realms, session.runtime)
	if hasClient {
		session.scopedDom = domBackend.ForClient(clientSourceID)
		session.scoped = NewCordisDomSession(transport, session.scopedDom, session.runtime)
	}
	session.dom = NewCordisDomSession(transport, domBackend, session.runtime)
	session.runtime.SetObjectObserver(func(
		objectID string,
		realm InspectorRealmDescriptor,
		reference InspectorObjectReference,
		group *string,
	) *RuntimeObjectPresentation {
		return session.dom.BindObject(objectID, realm, reference, group)
	})
	session.unsubscribeSources = sources.SubscribeStatus(func() {
		<-session.mutex
		enabled := session.diagnosticsEnabled
		session.mutex <- struct{}{}
		if enabled {
			session.SendEvent("DSHInspector.sourcesChanged", sessionformat.NewObject("sources", session.visibleSources()))
		}
	})
	return session, nil
}

// Receive parses and dispatches one raw CDP request. Invalid frames close this
// client only.
func (s *CdpSession) Receive(value sessionformat.Value) {
	request, err := ParseCdpRequest(value)
	if err != nil {
		s.transport.Close()
		return
	}
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				if failure, ok := recovered.(error); ok {
					s.transport.Send(CdpError(request.ID, -32000, failure.Error()))
					return
				}
				s.transport.Send(CdpError(request.ID, -32000, fmt.Sprintf("%v", recovered)))
			}
		}()
		if request.Method == "Runtime.releaseObject" {
			s.dom.ReleaseObject(request.Params.At("objectId"))
		}
		if request.Method == "Runtime.releaseObjectGroup" {
			s.dom.ReleaseObjectGroup(request.Params.At("objectGroup"))
		}
		if s.dom.Handle(request) {
			return
		}
		if s.runtime.Handle(request) {
			return
		}
		if s.debugger.Handle(request) {
			return
		}
		if s.nativeDomains.Owns(request.Method) {
			params, err := s.runtime.NativeParameters(request.Params)
			if err != nil {
				SendCdpFailure(s.transport, request, err)
				return
			}
			s.nativeDomains.Handle(CdpRequest{ID: request.ID, Method: request.Method, Params: params})
			return
		}
		if domainMethod, ok := splitCdpDomain(request.Method); ok && domainMethod.domain == "Network" {
			result, err := s.network.Handle(request.Method, request.Params, s)
			if err != nil {
				SendCdpFailure(s.transport, request, err)
				return
			}
			s.transport.Send(sessionformat.NewObject("id", float64(request.ID), "result", result))
			return
		}
		if domainMethod, ok := splitCdpDomain(request.Method); ok && domainMethod.domain == "DSHInspector" {
			s.dispatchDiagnostics(request, domainMethod.method)
			return
		}
		if result, handled := HandleScaffold(request, s.target); handled {
			s.transport.Send(sessionformat.NewObject("id", float64(request.ID), "result", result))
			return
		}
		s.transport.Send(CdpError(request.ID, -32601, fmt.Sprintf("Method not found: %s", request.Method)))
	}()
}

func (s *CdpSession) dispatchDiagnostics(request CdpRequest, method string) {
	switch method {
	case "enable":
		<-s.mutex
		s.diagnosticsEnabled = true
		s.mutex <- struct{}{}
		s.transport.Send(sessionformat.NewObject(
			"id", float64(request.ID),
			"result", sessionformat.NewObject("sources", s.visibleSources()),
		))
	case "disable":
		<-s.mutex
		s.diagnosticsEnabled = false
		s.mutex <- struct{}{}
		s.transport.Send(sessionformat.NewObject(
			"id", float64(request.ID), "result", sessionformat.NewObject(),
		))
	case "getSources":
		s.transport.Send(sessionformat.NewObject(
			"id", float64(request.ID),
			"result", sessionformat.NewObject("sources", s.visibleSources()),
		))
	case "getCordisTree":
		tree, err := s.cordisTrees.GetTree()
		if err != nil {
			s.transport.Send(CdpError(request.ID, -32000, err.Error()))
			return
		}
		s.transport.Send(sessionformat.NewObject(
			"id", float64(request.ID),
			"result", sessionformat.NewObject("tree", s.visibleTree(tree).Object()),
		))
	default:
		s.transport.Send(CdpError(request.ID, -32601, fmt.Sprintf("Method not found: %s", request.Method)))
	}
}

func (s *CdpSession) visibleSources() []sessionformat.Value {
	views := s.sources.Describe()
	items := make([]sessionformat.Value, 0, len(views))
	for _, view := range views {
		if s.hasClient && view.Kind != SourceKindHost && view.SourceID != s.clientSrc {
			continue
		}
		items = append(items, view.Object())
	}
	return items
}

func (s *CdpSession) visibleTree(tree CordisRuntimeTree) CordisRuntimeTree {
	if !s.hasClient {
		return tree
	}
	filtered := CordisRuntimeTree{Host: tree.Host}
	for _, client := range tree.Clients {
		if client.Source.SourceID == s.clientSrc {
			filtered.Clients = append(filtered.Clients, client)
		}
	}
	return filtered
}

// SendEvent pushes one CDP event.
func (s *CdpSession) SendEvent(method string, params *sessionformat.Object) {
	s.transport.Send(sessionformat.NewObject("method", method, "params", params))
}

// Close releases every connection-owned resource. It is safe to call
// concurrently and more than once.
func (s *CdpSession) Close() { s.closeOnce.Do(s.close) }

func (s *CdpSession) close() {
	if s.unsubscribeSources != nil {
		s.unsubscribeSources()
		s.unsubscribeSources = nil
	}
	if s.network != nil {
		s.network.Detach(s)
	}
	if s.dom != nil {
		s.dom.Close()
	}
	if s.scoped != nil {
		s.scoped.Close()
	}
	if s.scopedDom != nil {
		s.scopedDom.Close()
	}
	if s.runtime != nil {
		s.runtime.Close()
	}
	if s.debugger != nil {
		s.debugger.Close()
	}
	if s.nativeDomains != nil {
		s.nativeDomains.Close()
	}
	if s.realms != nil {
		s.realms.Close()
	}
}

type cdpDomainMethod struct {
	domain string
	method string
}

func splitCdpDomain(method string) (cdpDomainMethod, bool) {
	for index := 0; index < len(method); index++ {
		if method[index] == '.' {
			if index == 0 || index == len(method)-1 {
				return cdpDomainMethod{}, false
			}
			return cdpDomainMethod{domain: method[:index], method: method[index+1:]}, true
		}
	}
	return cdpDomainMethod{}, false
}
