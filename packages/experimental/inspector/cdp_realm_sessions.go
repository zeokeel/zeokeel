// Port of DSH packages/experimental/inspector/src/worker/cdp/realm-sessions.ts.
//
// Per-DevTools-connection sessions opened from the shared realm registry.

package inspector

import (
	"fmt"
	"sync"
)

// InspectorRealmSessionEventType enumerates connection-local realm sessions.
type InspectorRealmSessionEventType string

// Realm session lifecycle kinds.
const (
	// InspectorRealmSessionOpened reports a new session.
	InspectorRealmSessionOpened InspectorRealmSessionEventType = "opened"
	// InspectorRealmSessionClosed reports a closed session.
	InspectorRealmSessionClosed InspectorRealmSessionEventType = "closed"
)

// InspectorRealmSessionEvent is one connection-local session lifecycle event.
type InspectorRealmSessionEvent struct {
	// Type is the event kind.
	Type InspectorRealmSessionEventType
	// Session is the affected session.
	Session *InspectorRealmSession
}

// InspectorRealmSessionSet owns one backend session per visible realm for one
// DevTools connection.
type InspectorRealmSessionSet struct {
	// ConnectionID is the opaque identity shared by every domain and object
	// table on this DevTools connection.
	ConnectionID string

	realms       *InspectorRealmRegistry
	clientSource string
	hasClient    bool

	mutex       sync.Mutex
	sessions    map[string]*InspectorRealmSession
	order       []string
	listeners   []func(InspectorRealmSessionEvent)
	unsubscribe func()
	closed      bool
}

// NewInspectorRealmSessionSet opens sessions for every visible realm.
func NewInspectorRealmSessionSet(
	realms *InspectorRealmRegistry,
	clientSourceID string,
	hasClient bool,
) *InspectorRealmSessionSet {
	set := &InspectorRealmSessionSet{
		ConnectionID: RandomUUID(),
		realms:       realms,
		clientSource: clientSourceID,
		hasClient:    hasClient,
		sessions:     map[string]*InspectorRealmSession{},
	}
	for _, realm := range realms.Realms() {
		if set.includes(realm) {
			set.open(realm)
		}
	}
	set.unsubscribe = realms.Subscribe(func(event InspectorRealmEvent) { set.receiveRealm(event) })
	return set
}

// All returns active sessions in the registry's deterministic order.
func (s *InspectorRealmSessionSet) All() []*InspectorRealmSession {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	sessions := make([]*InspectorRealmSession, 0, len(s.order))
	for _, realmID := range s.order {
		if session, ok := s.sessions[realmID]; ok {
			sessions = append(sessions, session)
		}
	}
	return sessions
}

// Host returns the required Host session.
func (s *InspectorRealmSessionSet) Host() (*InspectorRealmSession, error) {
	host := s.realms.Host()
	if host == nil {
		return nil, fmt.Errorf("Host Inspector realm session is unavailable")
	}
	s.mutex.Lock()
	session, ok := s.sessions[host.Descriptor().RealmID]
	s.mutex.Unlock()
	if !ok {
		return nil, fmt.Errorf("Host Inspector realm session is unavailable")
	}
	return session, nil
}

// ByContextID resolves one synthetic Client context.
func (s *InspectorRealmSessionSet) ByContextID(contextID float64) *InspectorRealmSession {
	realm := s.realms.ByContextID(contextID)
	if realm == nil {
		return nil
	}
	s.mutex.Lock()
	session := s.sessions[realm.Descriptor().RealmID]
	s.mutex.Unlock()
	return session
}

// ByUniqueContextID resolves one globally unique Client context.
func (s *InspectorRealmSessionSet) ByUniqueContextID(uniqueID string) *InspectorRealmSession {
	realm := s.realms.ByUniqueContextID(uniqueID)
	if realm == nil {
		return nil
	}
	s.mutex.Lock()
	session := s.sessions[realm.Descriptor().RealmID]
	s.mutex.Unlock()
	return session
}

// BySource resolves one active source generation to this connection's session.
func (s *InspectorRealmSessionSet) BySource(source SourceDescriptor) *InspectorRealmSession {
	realm := s.realms.BySource(source)
	if realm == nil {
		return nil
	}
	s.mutex.Lock()
	session := s.sessions[realm.Descriptor().RealmID]
	s.mutex.Unlock()
	return session
}

// Subscribe observes connection-local realm session lifecycle.
func (s *InspectorRealmSessionSet) Subscribe(listener func(InspectorRealmSessionEvent)) func() {
	s.mutex.Lock()
	s.listeners = append(s.listeners, listener)
	index := len(s.listeners) - 1
	s.mutex.Unlock()
	return func() {
		s.mutex.Lock()
		defer s.mutex.Unlock()
		if index < len(s.listeners) {
			s.listeners = append(s.listeners[:index], s.listeners[index+1:]...)
		}
	}
}

// Close closes all realm sessions and stops tracking the registry.
func (s *InspectorRealmSessionSet) Close() {
	s.mutex.Lock()
	if s.closed {
		s.mutex.Unlock()
		return
	}
	s.closed = true
	unsubscribe := s.unsubscribe
	sessions := make([]*InspectorRealmSession, 0, len(s.sessions))
	for _, realmID := range s.order {
		if session, ok := s.sessions[realmID]; ok {
			sessions = append(sessions, session)
		}
	}
	s.sessions = map[string]*InspectorRealmSession{}
	s.order = nil
	s.listeners = nil
	s.mutex.Unlock()
	if unsubscribe != nil {
		unsubscribe()
	}
	for _, session := range sessions {
		if session.Close != nil {
			session.Close()
		}
	}
}

func (s *InspectorRealmSessionSet) receiveRealm(event InspectorRealmEvent) {
	if !s.includes(event.Realm) {
		return
	}
	if event.Type == InspectorRealmOpened {
		session := s.open(event.Realm)
		s.emit(InspectorRealmSessionEvent{Type: InspectorRealmSessionOpened, Session: session})
		return
	}
	s.mutex.Lock()
	session, ok := s.sessions[event.Realm.Descriptor().RealmID]
	if ok {
		delete(s.sessions, event.Realm.Descriptor().RealmID)
		s.order = removeString(s.order, event.Realm.Descriptor().RealmID)
	}
	s.mutex.Unlock()
	if !ok {
		return
	}
	if session.Close != nil {
		session.Close()
	}
	s.emit(InspectorRealmSessionEvent{Type: InspectorRealmSessionClosed, Session: session})
}

func (s *InspectorRealmSessionSet) includes(realm InspectorRealm) bool {
	if !s.hasClient {
		return true
	}
	return realm.Descriptor().Kind == SourceKindHost ||
		realm.Descriptor().SourceID == s.clientSource
}

func (s *InspectorRealmSessionSet) open(realm InspectorRealm) *InspectorRealmSession {
	session := realm.OpenSession()
	s.mutex.Lock()
	if _, exists := s.sessions[realm.Descriptor().RealmID]; !exists {
		s.order = append(s.order, realm.Descriptor().RealmID)
	}
	s.sessions[realm.Descriptor().RealmID] = session
	s.mutex.Unlock()
	return session
}

func (s *InspectorRealmSessionSet) emit(event InspectorRealmSessionEvent) {
	s.mutex.Lock()
	listeners := append([]func(InspectorRealmSessionEvent){}, s.listeners...)
	s.mutex.Unlock()
	for _, listener := range listeners {
		func() {
			defer func() { _ = recover() }()
			listener(event)
		}()
	}
}
