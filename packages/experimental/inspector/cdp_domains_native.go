// Port of DSH packages/experimental/inspector/src/worker/cdp/domains/native.ts.

package inspector

import (
	"fmt"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// NativeDomains are the CDP domains an explicit Host-native adapter owns.
var NativeDomains = map[string]struct{}{
	"Runtime": {}, "Profiler": {}, "HeapProfiler": {}, "Schema": {},
}

// HostNativeDomainSession forwards one explicit Host-native domain through a
// transport-neutral engine session.
type HostNativeDomainSession struct {
	transport   CdpTransport
	target      NativeDomainBackend
	unsupported string
	unsubscribe func()
}

// NewHostNativeDomainSession creates the adapter for one capability.
func NewHostNativeDomainSession(transport CdpTransport, capability RealmCapability[NativeDomainBackend]) *HostNativeDomainSession {
	session := &HostNativeDomainSession{transport: transport, target: capability.Backend, unsupported: capability.Reason}
	if capability.State == "supported" && capability.Backend != nil {
		session.unsubscribe = capability.Backend.Subscribe(func(message NativeProtocolNotification) {
			if !session.Owns(message.Method) ||
				message.Method == "Runtime.consoleAPICalled" ||
				message.Method == "Runtime.exceptionThrown" {
				return
			}
			if message.Method == "Runtime.executionContextCreated" {
				if message.Params == nil {
					return
				}
				context, ok := plainObject(message.Params.At("context"))
				if !ok {
					return
				}
				auxData, ok := plainObject(context.At("auxData"))
				if !ok {
					return
				}
				if isDefault, _ := auxData.Get("isDefault"); isDefault != true {
					return
				}
			}
			session.transport.Send(sessionformat.NewObject("method", message.Method, "params", message.Params))
		})
	}
	return session
}

// Handle executes one Host-native CDP request and sends its correlated result.
func (s *HostNativeDomainSession) Handle(request CdpRequest) bool {
	if !s.Owns(request.Method) {
		return false
	}
	if s.target == nil {
		SendCdpFailure(s.transport, request, fmt.Errorf("%s", s.unsupported))
		return true
	}
	RespondToCdpRequest(s.transport, request, func() (*sessionformat.Object, error) {
		return s.target.Request(request.Method, request.Params)
	})
	return true
}

// Owns reports whether a CDP method belongs to an explicit Host-native domain.
func (s *HostNativeDomainSession) Owns(method string) bool {
	if domainMethod, ok := splitCdpDomain(method); ok {
		_, owns := NativeDomains[domainMethod.domain]
		return owns
	}
	return false
}

// Close stops forwarding native notifications to this DevTools connection.
func (s *HostNativeDomainSession) Close() {
	if s.unsubscribe != nil {
		s.unsubscribe()
	}
}
