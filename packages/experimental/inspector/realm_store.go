// Port of DSH packages/experimental/inspector/src/worker/cdp/ids.ts and
// src/worker/inspection/realm-store.ts.

package inspector

import (
	"fmt"
	"sync"
)

// CdpStringID validates one CDP identifier string.
func CdpStringID(value string, label string) (string, error) {
	if length := UTF16Length(value); length == 0 || length > 16_384 {
		return "", fmt.Errorf("inspector CDP: %s must contain 1 to 16384 characters", label)
	}
	return value, nil
}

// CdpNumericID validates one positive numeric CDP identifier.
func CdpNumericID(value int64, label string) (int64, error) {
	if value < 1 {
		return 0, fmt.Errorf("inspector CDP: %s must be a positive integer", label)
	}
	return value, nil
}

// InspectorRealmEventType enumerates realm admission and removal.
type InspectorRealmEventType string

// Realm lifecycle event kinds.
const (
	// InspectorRealmOpened reports a newly executable realm.
	InspectorRealmOpened InspectorRealmEventType = "opened"
	// InspectorRealmClosed reports a removed realm.
	InspectorRealmClosed InspectorRealmEventType = "closed"
)

// InspectorRealmEvent is one realm admission or removal.
type InspectorRealmEvent struct {
	// Type is the event kind.
	Type InspectorRealmEventType
	// Realm is the affected realm.
	Realm InspectorRealm
}

// InspectorRealmRegistry is the authoritative collection of executable realms.
type InspectorRealmRegistry struct {
	host RealmHost

	mutex       sync.Mutex
	clientsByID map[string]InspectorRealm
	order       []string
	listeners   []func(InspectorRealmEvent)
	unsubscribe func()
	closed      bool
}

// RealmHost is the Host realm plus the Client target source it follows.
type RealmHost struct {
	// Realm is the always-present Host realm.
	Realm InspectorRealm
	// Clients is the Worker Client context router.
	Clients *ClientRuntimeRouter
	// Sources is the Worker Client source catalog router.
	Sources *ClientSourceRouter
}

// NewInspectorRealmRegistry creates the registry over the Host realm and the
// Client routers.
func NewInspectorRealmRegistry(host RealmHost) *InspectorRealmRegistry {
	registry := &InspectorRealmRegistry{host: host, clientsByID: map[string]InspectorRealm{}}
	if host.Clients != nil {
		for _, target := range host.Clients.Targets() {
			registry.openClient(target)
		}
		registry.unsubscribe = host.Clients.Subscribe(func(event ClientRuntimeTargetEvent) {
			registry.receiveClient(event)
		})
	}
	return registry
}

// Host returns the always-present Host realm.
func (r *InspectorRealmRegistry) Host() InspectorRealm { return r.host.Realm }

// Realms returns Host followed by active Clients in admission order.
func (r *InspectorRealmRegistry) Realms() []InspectorRealm {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	realms := make([]InspectorRealm, 0, len(r.order)+1)
	realms = append(realms, r.host.Realm)
	for _, sourceID := range r.order {
		if realm, ok := r.clientsByID[sourceID]; ok {
			realms = append(realms, realm)
		}
	}
	return realms
}

// ByContextID resolves one synthetic Client execution context.
func (r *InspectorRealmRegistry) ByContextID(contextID float64) InspectorRealm {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for _, sourceID := range r.order {
		realm, ok := r.clientsByID[sourceID]
		if !ok {
			continue
		}
		context := realm.Context()
		if context.Kind == "synthetic" && context.ID == contextID {
			return realm
		}
	}
	return nil
}

// ByUniqueContextID resolves one globally unique Client execution context.
func (r *InspectorRealmRegistry) ByUniqueContextID(uniqueID string) InspectorRealm {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for _, sourceID := range r.order {
		realm, ok := r.clientsByID[sourceID]
		if !ok {
			continue
		}
		context := realm.Context()
		if context.Kind == "synthetic" && context.UniqueID == uniqueID {
			return realm
		}
	}
	return nil
}

// BySource resolves the realm for one active source generation.
func (r *InspectorRealmRegistry) BySource(source SourceDescriptor) InspectorRealm {
	if source.Kind == SourceKindHost {
		return r.host.Realm
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	realm, ok := r.clientsByID[source.SourceID]
	if !ok || realm.Descriptor().Generation != source.Generation {
		return nil
	}
	return realm
}

// Subscribe observes realm admission and removal.
func (r *InspectorRealmRegistry) Subscribe(listener func(InspectorRealmEvent)) func() {
	r.mutex.Lock()
	r.listeners = append(r.listeners, listener)
	index := len(r.listeners) - 1
	r.mutex.Unlock()
	return func() {
		r.mutex.Lock()
		defer r.mutex.Unlock()
		if index < len(r.listeners) {
			r.listeners = append(r.listeners[:index], r.listeners[index+1:]...)
		}
	}
}

// Close stops observing Client targets and clears listeners.
func (r *InspectorRealmRegistry) Close() {
	r.mutex.Lock()
	if r.closed {
		r.mutex.Unlock()
		return
	}
	r.closed = true
	unsubscribe := r.unsubscribe
	r.clientsByID = map[string]InspectorRealm{}
	r.order = nil
	r.listeners = nil
	r.mutex.Unlock()
	if unsubscribe != nil {
		unsubscribe()
	}
}

func (r *InspectorRealmRegistry) receiveClient(event ClientRuntimeTargetEvent) {
	if event.Type == "opened" {
		realm := r.openClient(event.Target)
		r.emit(InspectorRealmEvent{Type: InspectorRealmOpened, Realm: realm})
		return
	}
	r.mutex.Lock()
	realm, ok := r.clientsByID[event.Target.Source.SourceID]
	clientRealm, isClient := realm.(*ClientInspectorRealm)
	if !ok || !isClient || clientRealm.Target() != event.Target {
		r.mutex.Unlock()
		return
	}
	delete(r.clientsByID, event.Target.Source.SourceID)
	r.order = removeString(r.order, event.Target.Source.SourceID)
	r.mutex.Unlock()
	r.emit(InspectorRealmEvent{Type: InspectorRealmClosed, Realm: realm})
}

func (r *InspectorRealmRegistry) openClient(target *ClientRuntimeTarget) *ClientInspectorRealm {
	realm := NewClientInspectorRealm(target, r.host.Clients, r.host.Sources)
	r.mutex.Lock()
	if _, exists := r.clientsByID[target.Source.SourceID]; !exists {
		r.order = append(r.order, target.Source.SourceID)
	}
	r.clientsByID[target.Source.SourceID] = realm
	r.mutex.Unlock()
	return realm
}

func (r *InspectorRealmRegistry) emit(event InspectorRealmEvent) {
	r.mutex.Lock()
	listeners := append([]func(InspectorRealmEvent){}, r.listeners...)
	r.mutex.Unlock()
	for _, listener := range listeners {
		func() {
			defer func() { _ = recover() }()
			listener(event)
		}()
	}
}
