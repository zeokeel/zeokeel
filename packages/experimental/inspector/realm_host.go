// Host realm for the Go build.
//
// DSH packages/experimental/inspector/src/worker/realms/host/** opens a
// connection-local `node:inspector` session, so every Host backend is a thin V8
// adapter. The Go host has no JavaScript engine: the semantic Host surfaces
// that do not need one (Cordis DOM, Network store) live in their own domains,
// and every V8-backed capability reports an explicit unsupported reason instead
// of hanging the frontend (PARITY 未移植 C 类).

package inspector

// HostV8UnavailablePrefix is the shared reason prefix for Host capabilities
// that require the Node inspector session DSH opens in its worker thread.
const HostV8UnavailablePrefix = "inspector CDP: the "

// NewHostInspectorRealm creates the Host realm definition.
func NewHostInspectorRealm(label string) *HostInspectorRealm {
	return &HostInspectorRealm{
		descriptor: InspectorRealmDescriptor{
			RealmID:    RandomUUID(),
			SourceID:   "host-runtime",
			Generation: RandomUUID(),
			Kind:       SourceKindHost,
			Label:      label,
		},
		context: InspectorRealmContext{Kind: "native"},
	}
}

// HostInspectorRealm is the Host realm definition. DSH opens one native V8
// session per DevTools connection here; the Go host has no V8, so OpenSession
// reports the unsupported capabilities.
type HostInspectorRealm struct {
	descriptor InspectorRealmDescriptor
	context    InspectorRealmContext
}

// Descriptor describes the realm generation.
func (r *HostInspectorRealm) Descriptor() InspectorRealmDescriptor { return r.descriptor }

// Context is the realm execution-context ownership.
func (r *HostInspectorRealm) Context() InspectorRealmContext { return r.context }

// Capabilities is the declared operation set. The Go host declares no V8-backed
// operation while keeping DSH's realm shape.
func (r *HostInspectorRealm) Capabilities() InspectorRealmCapabilities {
	return InspectorRealmCapabilities{
		Runtime: []string{}, Console: []string{}, Sources: []string{}, Debugger: []string{},
	}
}

// OpenSession opens the Host capability set for one DevTools connection.
func (r *HostInspectorRealm) OpenSession() *InspectorRealmSession {
	return &InspectorRealmSession{
		Descriptor: r.descriptor,
		Context:    r.context,
		Runtime: UnsupportedCapability[RuntimeBackend](
			HostV8UnavailablePrefix + "Runtime domain is not available in this build"),
		Console: UnsupportedCapability[ConsoleBackend](
			HostV8UnavailablePrefix + "Console domain is not available in this build"),
		Sources: UnsupportedCapability[SourceBackend](
			HostV8UnavailablePrefix + "Sources domain is not available in this build"),
		Debugger: UnsupportedCapability[DebuggerBackend](
			HostV8UnavailablePrefix + "Debugger domain is not available in this build"),
		NativeDomains: UnsupportedCapability[NativeDomainBackend](
			HostV8UnavailablePrefix + "Host native CDP transport is not available in this build"),
		Close: func() {},
	}
}
