// Port of DSH packages/client/ui-session-status/src/index.ts.
//
// Host-authoritative Session reading records, kept in memory, and their
// Remote service.

package uisessionstatus

import (
	"context"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
)

// ServiceName is the Cordis service key (`ctx.sessionStatus`) and the Remote
// namespace.
const ServiceName = "sessionStatus"

// Key resolves the service.
var Key = cordis.NewServiceKey[*SessionStatusService](ServiceName)

// Service names injected by DSH.
const (
	SessionsServiceName           = "sessions"
	SessionPersistenceServiceName = "sessionPersistence"
	// EventSessionEvent is `session/event` (session, event).
	EventSessionEvent = "session/event"
)

// Plugin is the Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return "SessionStatusService" }

// Inject is DSH `static inject`.
func (Plugin) Inject() []string {
	return []string{gateway.RemoteAccessServiceName, SessionsServiceName, SessionPersistenceServiceName, registry.ServiceName}
}

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	service, err := New(ctx)
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, service); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, sessionStatusMethods...)
	return err
}

type markArgs struct {
	SessionID string            `remote:"sessionId"`
	Action    SessionReadAction `remote:"action"`
}

var emptyRecord = SessionReadRecord{}

// SessionStatusService holds the shared owner reading records; no reading
// operation changes model history.
type SessionStatusService struct {
	ctx cordis.Context

	mu        sync.Mutex
	records   map[string]SessionReadRecord
	order     []string
	closing   bool
	followers map[*SessionReadFollower]bool
}

// New creates the service owned by ctx (DSH constructor + `Service.init`).
func New(ctx cordis.Context) (*SessionStatusService, error) {
	s := &SessionStatusService{ctx: ctx, records: map[string]SessionReadRecord{}, followers: map[*SessionReadFollower]bool{}}
	if _, err := ctx.EffectLabeled("session-status: close followers and discard records", func() cordis.Effect {
		return cordis.Effect{func() {
			s.mu.Lock()
			s.closing = true
			followers := s.followers
			s.followers = map[*SessionReadFollower]bool{}
			s.records = map[string]SessionReadRecord{}
			s.order = nil
			s.mu.Unlock()
			for follower := range followers {
				follower.Close(nil)
			}
		}}
	}); err != nil {
		return nil, err
	}
	// History recorded before this service started is read: only a turn that
	// ends while it runs can raise a reminder.
	if _, err := session.OnEvent(ctx, func(current *session.Session, event session.SessionEvent) {
		if turn, failed, ok := turnEnd(event); ok {
			s.complete(string(current.ID()), turn, failed)
		}
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// Mark updates one Session; read positions advance only through
// Client-observed completions. It fails with `session-status/unavailable`
// when closing or when metadata cannot be read, and with
// `session-status/not-found` when the Session does not exist.
func (s *SessionStatusService) Mark(signal context.Context, sessionID string, action SessionReadAction) error {
	if err := s.assertOpen(); err != nil {
		return err
	}
	if signal == nil {
		signal = context.Background()
	}
	if !s.liveSession(sessionID) {
		exists, err := s.storedSession(signal, sessionID)
		if err != nil {
			return s.unavailable(err)
		}
		if err := s.assertOpen(); err != nil {
			return err
		}
		if !exists {
			return protocol.NewRemoteError(CodeNotFound, "Session no longer exists", map[string]any{"sessionId": sessionID})
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return s.unavailable(errors.New("Session status service is closing"))
	}
	record, ok := s.records[sessionID]
	if !ok {
		record = emptyRecord
	}
	next := record
	if action.Type != "acknowledge" {
		next.ManualUnread = action.Type == "unread"
	}
	if action.Type != "unread" {
		next.ReadTurn = max(record.ReadTurn, min(action.ThroughTurn, record.CompletedTurn))
	}
	s.setLocked(sessionID, next)
	s.publishLocked(sessionID, next)
	return nil
}

func (s *SessionStatusService) setLocked(id string, record SessionReadRecord) {
	if _, ok := s.records[id]; !ok {
		s.order = append(s.order, id)
	}
	s.records[id] = record
}

// Follow follows accessible reading records; every connection starts with a
// complete baseline, then whole-record changes, filtered by Session access.
func (s *SessionStatusService) Follow(inv *gateway.Invocation, yield func(SessionReadFrame) error) error {
	if err := s.assertOpen(); err != nil {
		return err
	}
	signal := context.Background()
	if inv != nil && inv.Signal != nil {
		signal = inv.Signal
	}
	if err := context.Cause(signal); err != nil {
		return err
	}
	allowed := func(id string) bool { return s.allows(inv, gateway.RemoteAccessResource{Kind: "session", ID: id}) }
	follower := NewSessionReadFollower()
	accessSignal, stopAccess := context.WithCancel(signal)
	go func() {
		select {
		case <-follower.Done():
			stopAccess()
		case <-accessSignal.Done():
		}
	}()
	accessDone := make(chan struct{})
	go func() {
		defer close(accessDone)
		s.followAccess(inv, follower, accessSignal)
	}()
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		stopAccess()
		<-accessDone
		return s.unavailable(errors.New("Session status service is closing"))
	}
	s.followers[follower] = true
	items := []SessionReadState{}
	for _, id := range s.order {
		items = append(items, view(id, s.records[id]))
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.followers, follower)
		s.mu.Unlock()
		follower.Close(nil)
		stopAccess()
		<-accessDone
	}()
	visible := []SessionReadState{}
	for _, item := range items {
		if allowed(item.SessionID) {
			visible = append(visible, item)
		}
	}
	if err := yield(SessionReadFrame{Type: "baseline", Items: visible}); err != nil {
		return err
	}
	return follower.Read(signal, func(frame SessionReadFrame) error {
		if frame.State != nil && allowed(frame.State.SessionID) {
			return yield(frame)
		}
		return nil
	})
}

// accessFollower is the access snapshot stream of the remote-access port.
type accessFollower interface {
	Follow(invocation *gateway.Invocation, yield func(remoteaccess.RemoteAccessFrame) error) error
}

// accessAllower filters one item inside a Remote method.
type accessAllower interface {
	Allows(invocation *gateway.Invocation, resource gateway.RemoteAccessResource) bool
}

var errAccessChanged = errors.New("access changed")

// followAccess ends the follower's generation at the first access change
// after the baseline, so the Client reconnects and receives a new baseline.
func (s *SessionStatusService) followAccess(inv *gateway.Invocation, follower *SessionReadFollower, signal context.Context) {
	defer follower.Close(nil)
	service, ok := s.ctx.GetNamed(gateway.RemoteAccessServiceName)
	if !ok {
		return
	}
	followerService, ok := service.(accessFollower)
	if !ok {
		<-signal.Done()
		return
	}
	scoped := &gateway.Invocation{Signal: signal}
	if inv != nil {
		scoped = &gateway.Invocation{Request: inv.Request, Service: inv.Service, Peer: inv.Peer, Signal: signal, Ctx: inv.Ctx}
	}
	err := followerService.Follow(scoped, func(frame remoteaccess.RemoteAccessFrame) error {
		switch frame.(type) {
		case remoteaccess.OwnerBaseline, *remoteaccess.OwnerBaseline, remoteaccess.Baseline, *remoteaccess.Baseline:
			return nil
		}
		return errAccessChanged
	})
	if err != nil && !errors.Is(err, errAccessChanged) && signal.Err() == nil {
		follower.Close(s.unavailable(err))
	}
}

// allows is DSH `ctx.remoteAccess.allows(resource)` for the invocation:
// true for the owner and outside a Remote call.
func (s *SessionStatusService) allows(inv *gateway.Invocation, resource gateway.RemoteAccessResource) bool {
	service, ok := s.ctx.GetNamed(gateway.RemoteAccessServiceName)
	if !ok {
		return false
	}
	if allower, ok := service.(accessAllower); ok {
		return allower.Allows(inv, resource)
	}
	principal := protocol.PrincipalOf(inv)
	if inv == nil || principal == nil || principal.Kind == protocol.PrincipalOwner {
		return true
	}
	policy, ok := service.(gateway.RemoteAccess)
	if !ok {
		return false
	}
	decision := policy.Decide(gateway.AccessRequest{
		Principal: *principal, Action: inv.Request.Namespace + "/" + inv.Request.Method,
		Resources: []gateway.RemoteAccessResource{resource},
	})
	return decision.Kind == "allow"
}

func (s *SessionStatusService) assertOpen() error {
	s.mu.Lock()
	closing := s.closing
	s.mu.Unlock()
	if closing {
		return s.unavailable(errors.New("Session status service is closing"))
	}
	return nil
}

func (s *SessionStatusService) complete(id string, turn float64, failed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return
	}
	record, ok := s.records[id]
	if !ok {
		record = emptyRecord
	}
	record.CompletedTurn = turn
	record.Failed = failed
	s.setLocked(id, record)
	s.publishLocked(id, record)
}

func view(id string, record SessionReadRecord) SessionReadState {
	return SessionReadState{SessionID: id, CompletedTurn: record.CompletedTurn, Failed: record.Failed, ReadTurn: record.ReadTurn, ManualUnread: record.ManualUnread}
}

func (s *SessionStatusService) publishLocked(id string, record SessionReadRecord) {
	state := view(id, record)
	for follower := range s.followers {
		follower.Push(SessionReadFrame{Type: "changed", State: &state})
	}
}

// unavailable builds `session-status/unavailable` (DSH `String(cause)`
// renders an Error as `Error: <message>`).
func (s *SessionStatusService) unavailable(cause error) *protocol.RemoteError {
	err := protocol.NewRemoteError(CodeUnavailable, fmt.Sprintf("Reading state could not be updated: %s. Try the operation again; reload the page if synchronization is unavailable.", errorString(cause)), map[string]any{})
	err.Cause = cause
	return err
}

func errorString(err error) string {
	if remote := protocol.RemoteErrorOf(err); remote != nil {
		return "RemoteError: " + remote.Message
	}
	return "Error: " + err.Error()
}

// sessionStatusOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func sessionStatusOf(inv *gateway.Invocation) *SessionStatusService {
	return gateway.MustReceiver[*SessionStatusService](inv)
}

// sessionStatusMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var sessionStatusMethods = []gateway.Method{
	gateway.Unary(ServiceName, "mark", func(inv *gateway.Invocation, args markArgs) (gateway.Void, error) {
		return gateway.Void{}, sessionStatusOf(inv).Mark(inv.Signal, args.SessionID, args.Action)
	}, gateway.WithService(ServiceName)),
	gateway.Stream(ServiceName, "follow", func(inv *gateway.Invocation, _ struct{}, yield func(SessionReadFrame) error) error {
		return sessionStatusOf(inv).Follow(inv, yield)
	}, gateway.WithService(ServiceName), gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, sessionStatusMethods...) }
