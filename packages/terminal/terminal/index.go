// Port of DSH packages/terminal/terminal/src/index.ts.
//
// Owner-scoped persistent PTY registry. Backends own terminal mechanics
// while this service owns ids, publication, authorization, and awaited
// cleanup.

package terminal

import (
	"context"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
)

// ServiceName is the Cordis service name (`ctx.terminals`).
const ServiceName = "terminals"

// Key is the typed handle of the `terminals` service.
var Key = cordis.NewServiceKey[*TerminalSessionService](ServiceName)

// closing is one in-flight close shared by its joiners.
type closing struct {
	done chan struct{}
	err  error
}

type sessionRecord struct {
	id      TerminalSessionID
	owner   coreagent.Agent
	name    *string
	typ     string
	session TerminalBackendSession
	active  TerminalSendOperation
	closing *closing
}

type pendingSpawn struct {
	owner         coreagent.Agent
	cancel        context.CancelCauseFunc
	settled       chan struct{}
	cleanupFailed bool
	cleanupError  error
}

// TerminalSessionService is the in-process registry for replaceable PTY
// backends and exact-Agent sessions.
type TerminalSessionService struct {
	ctx cordis.Context

	mu             sync.Mutex
	backends       map[string]*backendEntry
	backendOrder   []string
	sessions       map[TerminalSessionID]*sessionRecord
	sessionOrder   []TerminalSessionID
	reservedNames  map[coreagent.Agent]map[string]bool
	pendingSpawns  map[coreagent.Agent]map[*pendingSpawn]bool
	ownerCleanups  map[coreagent.Agent]*cordis.Disposer
	disposedOwners map[coreagent.Agent]bool
	nextID         int
	disposing      bool
}

// backendEntry gives one registration an identity (backend values need not
// be comparable).
type backendEntry struct{ backend TerminalBackend }

// Plugin is the Loader row `@deepseek-ai/dsh-terminal`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	service, err := New(ctx)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}

// New builds the service owned by ctx; ctx's disposal closes every session.
func New(ctx cordis.Context) (*TerminalSessionService, error) {
	s := &TerminalSessionService{ctx: ctx, backends: map[string]*backendEntry{}, sessions: map[TerminalSessionID]*sessionRecord{},
		reservedNames: map[coreagent.Agent]map[string]bool{}, pendingSpawns: map[coreagent.Agent]map[*pendingSpawn]bool{},
		ownerCleanups: map[coreagent.Agent]*cordis.Disposer{}, disposedOwners: map[coreagent.Agent]bool{}}
	if _, err := ctx.EffectLabeled("pty teardown", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			if err := s.disposeAll(); err != nil {
				ctx.Logger().Error(err.Error(), nil)
			}
		})}
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// RegisterBackend registers one backend type for the caller's (owner)
// effect scope; the disposer removes exactly this contribution.
func (s *TerminalSessionService) RegisterBackend(owner cordis.Context, backend TerminalBackend) (func(), error) {
	typ := backend.Type()
	if typ == "" {
		return nil, errors.New("pty backend type must be non-empty")
	}
	s.mu.Lock()
	_, taken := s.backends[typ]
	s.mu.Unlock()
	if taken {
		return nil, NewTerminalError(fmt.Sprintf(`a PTY backend named "%s" is already registered`, typ), DUPLICATE_BACKEND, nil)
	}
	disposer, err := owner.EffectLabeled("pty.registerBackend()", func() cordis.Effect {
		entry := &backendEntry{backend}
		s.mu.Lock()
		s.backends[typ] = entry
		s.backendOrder = append(s.backendOrder, typ)
		s.mu.Unlock()
		return cordis.Effect{cordis.CleanupOf(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.backends[typ] == entry {
				delete(s.backends, typ)
				s.backendOrder = remove(s.backendOrder, typ)
			}
		})}
	})
	if err != nil {
		return nil, err
	}
	return disposer.Dispose, nil
}

func remove[T comparable](list []T, value T) []T {
	for i, item := range list {
		if item == value {
			return append(list[:i:i], list[i+1:]...)
		}
	}
	return list
}

// ListBackends lists registered backend types in registration order.
func (s *TerminalSessionService) ListBackends() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, typ := range s.backendOrder {
		if _, ok := s.backends[typ]; ok {
			out = append(out, typ)
		}
	}
	return out
}

// Spawn creates and publishes one owner-scoped session after backend setup
// succeeds. signal (nil = none) cancels unpublished setup.
func (s *TerminalSessionService) Spawn(owner coreagent.Agent, request TerminalSpawnRequest, signal context.Context) (TerminalSpawnResult, error) {
	if signal == nil {
		signal = context.Background()
	}
	if err := s.assertActive(); err != nil {
		return TerminalSpawnResult{}, err
	}
	if err := context.Cause(signal); err != nil {
		return TerminalSpawnResult{}, err
	}
	if err := s.ensureOwnerCleanup(owner); err != nil {
		return TerminalSpawnResult{}, err
	}
	s.mu.Lock()
	entry := s.backends[request.Type]
	s.mu.Unlock()
	if entry == nil {
		return TerminalSpawnResult{}, NewTerminalError(fmt.Sprintf(`no PTY backend registered for "%s"`, request.Type), NO_BACKEND, nil)
	}
	if request.Name != nil && *request.Name == "" {
		return TerminalSpawnResult{}, errors.New("PTY session name must be non-empty")
	}
	releaseName, err := s.reserveName(owner, request.Name)
	if err != nil {
		return TerminalSpawnResult{}, err
	}
	defer releaseName()
	reservation, reservationSignal := s.reserveSpawn(owner)
	backendSignal, stop := context.WithCancelCause(signal)
	defer stop(nil)
	go func() {
		select {
		case <-reservationSignal.Done():
			stop(context.Cause(reservationSignal))
		case <-backendSignal.Done():
		}
	}()
	s.mu.Lock()
	s.nextID++
	sessionID := fmt.Sprintf("pty-%d", s.nextID)
	s.mu.Unlock()
	var cleanupFailure error
	cleanupFailed := false
	defer func() { s.releaseSpawn(reservation, cleanupFailed, cleanupFailure) }()

	session, err := entry.backend.Spawn(TerminalBackendSpawnSpec{TerminalSpawnRequest: request, SessionID: sessionID, Owner: owner, Signal: backendSignal})
	if err == nil {
		err = context.Cause(signal)
	}
	if err == nil {
		s.mu.Lock()
		disposing := s.disposing
		s.mu.Unlock()
		switch {
		case disposing:
			err = NewTerminalError("PTY service is disposing", SERVICE_DISPOSING, nil)
		case !s.isLiveOwner(owner):
			err = NewTerminalError("PTY owner is no longer live", OWNER_NOT_LIVE, nil)
		}
	}
	if err == nil {
		record := &sessionRecord{id: sessionID, owner: owner, name: request.Name, typ: request.Type, session: session}
		s.mu.Lock()
		s.sessions[sessionID] = record
		s.sessionOrder = append(s.sessionOrder, sessionID)
		s.mu.Unlock()
		return TerminalSpawnResult{TerminalSessionSnapshot: snapshot(record), Motd: session.Motd()}, nil
	}
	var cleanupError *TerminalBackendCleanupError
	if errors.As(err, &cleanupError) {
		cleanupFailed, cleanupFailure = true, cleanupError.CleanupError
	}
	var rollbackFailure error
	if session != nil {
		if closeErr := session.Close("PTY spawn rolled back"); closeErr != nil {
			rollbackFailure = closeErr
			cleanupFailed, cleanupFailure = true, closeErr
		}
	}
	failure := err
	if cause := context.Cause(signal); cause != nil {
		failure = cause
	} else if cause := context.Cause(reservationSignal); cause != nil {
		failure = cause
	}
	if rollbackFailure != nil && signal.Err() == nil {
		return TerminalSpawnResult{}, &AggregateError{Message: "PTY spawn and rollback both failed", Errors: []error{failure, rollbackFailure}}
	}
	return TerminalSpawnResult{}, failure
}

// HasOwnerActivity reports whether an exact owner has a published session
// or unpublished spawn, across the entire spawn-to-close interval.
func (s *TerminalSessionService) HasOwnerActivity(owner coreagent.Agent) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pendingSpawns[owner]) > 0 {
		return true
	}
	for _, record := range s.sessions {
		if record.owner == owner {
			return true
		}
	}
	return false
}

// StartSend starts one exclusive interactive send.
func (s *TerminalSessionService) StartSend(owner coreagent.Agent, id TerminalSessionID, request TerminalSendRequest) (TerminalSendOperation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.expectOwnedLocked(owner, id)
	if err != nil {
		return nil, err
	}
	if record.closing != nil {
		return nil, NewTerminalError(fmt.Sprintf("PTY session %s is closing", id), SESSION_CLOSING, nil)
	}
	if record.active != nil {
		return nil, NewTerminalError(fmt.Sprintf("PTY session %s already has an active send", id), SEND_ACTIVE, nil)
	}
	operation, err := record.session.StartSend(request)
	if err != nil {
		return nil, err
	}
	record.active = operation
	release := func() {
		s.mu.Lock()
		if record.active == operation {
			record.active = nil
		}
		s.mu.Unlock()
	}
	go func() {
		_, _ = operation.Done()
		release()
	}()
	return &releasingOperation{TerminalSendOperation: operation, release: release}, nil
}

// releasingOperation releases the session's send slot before Done returns,
// as DSH's `done.finally` continuation runs before the caller's await
// resumes; without it a caller's next send could race the release.
type releasingOperation struct {
	TerminalSendOperation
	release func()
}

// Done implements TerminalSendOperation.
func (o *releasingOperation) Done() (TerminalSendResult, error) {
	result, err := o.TerminalSendOperation.Done()
	o.release()
	return result, err
}

// Read reads one bounded scrollback page from an owned session.
func (s *TerminalSessionService) Read(owner coreagent.Agent, id TerminalSessionID, request TerminalReadRequest) (TerminalReadResult, error) {
	record, err := s.expectOwned(owner, id)
	if err != nil {
		return TerminalReadResult{}, err
	}
	if checked, ok := record.session.(TerminalBackendSessionReadChecker); ok {
		return checked.ReadChecked(request)
	}
	return record.session.Read(request), nil
}

// Signal delivers an allowed signal through an owned backend session.
func (s *TerminalSessionService) Signal(owner coreagent.Agent, id TerminalSessionID, signal TerminalSignal) (TerminalSignalResult, error) {
	record, err := s.expectOwned(owner, id)
	if err != nil {
		return TerminalSignalResult{}, err
	}
	return record.session.Signal(signal)
}

// Kill closes one owned session and removes it only after quiescent backend
// cleanup. reason "" is `model request`. Returns true for a newly closed
// session, false when the same close was already in flight.
func (s *TerminalSessionService) Kill(owner coreagent.Agent, id TerminalSessionID, reason string) (bool, error) {
	if reason == "" {
		reason = "model request"
	}
	s.mu.Lock()
	record, err := s.expectOwnedLocked(owner, id)
	if err != nil {
		s.mu.Unlock()
		return false, err
	}
	if existing := record.closing; existing != nil {
		s.mu.Unlock()
		<-existing.done
		return false, existing.err
	}
	op := &closing{done: make(chan struct{})}
	record.closing = op
	s.mu.Unlock()
	op.err = record.session.Close(reason)
	s.mu.Lock()
	if op.err == nil {
		s.deleteSessionLocked(id)
	} else {
		record.closing = nil
	}
	s.mu.Unlock()
	close(op.done)
	if op.err != nil {
		return false, op.err
	}
	return true, nil
}

// List lists fresh snapshots for exactly one owner, in publication order.
func (s *TerminalSessionService) List(owner coreagent.Agent) []TerminalSessionSnapshot {
	s.mu.Lock()
	var records []*sessionRecord
	for _, id := range s.sessionOrder {
		if record := s.sessions[id]; record != nil && record.owner == owner {
			records = append(records, record)
		}
	}
	s.mu.Unlock()
	out := []TerminalSessionSnapshot{}
	for _, record := range records {
		out = append(out, snapshot(record))
	}
	return out
}

func (s *TerminalSessionService) deleteSessionLocked(id TerminalSessionID) {
	delete(s.sessions, id)
	s.sessionOrder = remove(s.sessionOrder, id)
}

func (s *TerminalSessionService) assertActive() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.disposing {
		return NewTerminalError("PTY service is disposing", SERVICE_DISPOSING, nil)
	}
	return nil
}

func (s *TerminalSessionService) isLiveOwner(owner coreagent.Agent) bool {
	s.mu.Lock()
	disposed := s.disposedOwners[owner]
	s.mu.Unlock()
	if disposed {
		return false
	}
	agents, ok := s.ctx.Get(coreagent.Key)
	if !ok {
		return false
	}
	live, found := agents.Get(owner.ID())
	return found && live == owner
}

func (s *TerminalSessionService) ensureOwnerCleanup(owner coreagent.Agent) error {
	if !s.isLiveOwner(owner) {
		return NewTerminalError(fmt.Sprintf(`agent "%s" is not the registered PTY owner`, owner.ID()), OWNER_NOT_LIVE, nil)
	}
	s.mu.Lock()
	_, ok := s.ownerCleanups[owner]
	s.mu.Unlock()
	if ok {
		return nil
	}
	detach, err := owner.Ctx().EffectLabeled("pty.ownerCleanup()", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			s.mu.Lock()
			s.disposedOwners[owner] = true
			delete(s.ownerCleanups, owner)
			s.mu.Unlock()
			if err := s.disposeOwned(owner); err != nil {
				s.ctx.Logger().Error(err.Error(), nil)
			}
		})}
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.ownerCleanups[owner] = detach
	s.mu.Unlock()
	return nil
}

func (s *TerminalSessionService) reserveName(owner coreagent.Agent, name *string) (func(), error) {
	if name == nil {
		return func() {}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, record := range s.sessions {
		if record.owner == owner && record.name != nil && *record.name == *name {
			return nil, NewTerminalError(fmt.Sprintf(`PTY session name "%s" already exists for this owner`, *name), DUPLICATE_NAME, nil)
		}
	}
	reserved := s.reservedNames[owner]
	if reserved == nil {
		reserved = map[string]bool{}
	}
	if reserved[*name] {
		return nil, NewTerminalError(fmt.Sprintf(`PTY session name "%s" is already being created`, *name), DUPLICATE_NAME, nil)
	}
	reserved[*name] = true
	s.reservedNames[owner] = reserved
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(reserved, *name)
		if len(reserved) == 0 && s.reservedNames[owner] != nil && len(s.reservedNames[owner]) == 0 {
			delete(s.reservedNames, owner)
		}
	}, nil
}

func (s *TerminalSessionService) reserveSpawn(owner coreagent.Agent) (*pendingSpawn, context.Context) {
	signal, cancel := context.WithCancelCause(context.Background())
	pending := &pendingSpawn{owner: owner, cancel: cancel, settled: make(chan struct{})}
	s.mu.Lock()
	owned := s.pendingSpawns[owner]
	if owned == nil {
		owned = map[*pendingSpawn]bool{}
		s.pendingSpawns[owner] = owned
	}
	owned[pending] = true
	s.mu.Unlock()
	return pending, signal
}

func (s *TerminalSessionService) releaseSpawn(pending *pendingSpawn, failed bool, failure error) {
	s.mu.Lock()
	pending.cleanupFailed, pending.cleanupError = failed, failure
	if !failed {
		s.removePendingSpawnLocked(pending)
	}
	s.mu.Unlock()
	close(pending.settled)
}

func (s *TerminalSessionService) removePendingSpawnLocked(pending *pendingSpawn) {
	owned := s.pendingSpawns[pending.owner]
	if owned == nil {
		return
	}
	delete(owned, pending)
	if len(owned) == 0 {
		delete(s.pendingSpawns, pending.owner)
	}
}

func (s *TerminalSessionService) abortPendingSpawns(owner coreagent.Agent, reason error) error {
	s.mu.Lock()
	var pending []*pendingSpawn
	for candidate, owned := range s.pendingSpawns {
		if owner != nil && candidate != owner {
			continue
		}
		for spawn := range owned {
			pending = append(pending, spawn)
		}
	}
	s.mu.Unlock()
	for _, spawn := range pending {
		spawn.cancel(reason)
	}
	var failures []error
	for _, spawn := range pending {
		<-spawn.settled
	}
	s.mu.Lock()
	for _, spawn := range pending {
		if spawn.cleanupFailed {
			failures = append(failures, spawn.cleanupError)
		}
		s.removePendingSpawnLocked(spawn)
	}
	s.mu.Unlock()
	if len(failures) > 0 {
		return &AggregateError{Message: "failed to roll back unpublished PTY setup", Errors: failures}
	}
	return nil
}

func (s *TerminalSessionService) expectOwned(owner coreagent.Agent, id TerminalSessionID) (*sessionRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.expectOwnedLocked(owner, id)
}

func (s *TerminalSessionService) expectOwnedLocked(owner coreagent.Agent, id TerminalSessionID) (*sessionRecord, error) {
	record := s.sessions[id]
	if record == nil {
		return nil, NewTerminalError(fmt.Sprintf("unknown PTY session %s", id), NO_SESSION, nil)
	}
	if record.owner != owner {
		return nil, NewTerminalError(fmt.Sprintf("PTY session %s belongs to another agent", id), FOREIGN_SESSION, nil)
	}
	return record, nil
}

func snapshot(record *sessionRecord) TerminalSessionSnapshot {
	return TerminalSessionSnapshot{SessionID: record.id, Name: record.name, Type: record.typ, Pid: record.session.Pid(), Status: record.session.Status()}
}

func (s *TerminalSessionService) abortAndClose(owner coreagent.Agent, abortReason error, closeReason string) error {
	var failures []error
	if err := s.abortPendingSpawns(owner, abortReason); err != nil {
		failures = append(failures, err)
	}
	s.mu.Lock()
	var records []*sessionRecord
	for _, id := range s.sessionOrder {
		if record := s.sessions[id]; record != nil && (owner == nil || record.owner == owner) {
			records = append(records, record)
		}
	}
	s.mu.Unlock()
	if err := s.closeRecords(records, closeReason); err != nil {
		failures = append(failures, err)
	}
	if len(failures) > 0 {
		return &AggregateError{Message: "failed to clean up PTY lifecycle", Errors: failures}
	}
	return nil
}

func (s *TerminalSessionService) disposeOwned(owner coreagent.Agent) error {
	defer func() {
		s.mu.Lock()
		delete(s.reservedNames, owner)
		s.mu.Unlock()
	}()
	return s.abortAndClose(owner, NewTerminalError("PTY owner is no longer live", OWNER_NOT_LIVE, nil), "PTY owner disposed")
}

// disposeAll is best-effort: a close failure still clears registries and
// runs owner cleanups before the aggregated error propagates.
func (s *TerminalSessionService) disposeAll() error {
	s.mu.Lock()
	s.disposing = true
	s.mu.Unlock()
	err := s.abortAndClose(nil, NewTerminalError("PTY service is disposing", SERVICE_DISPOSING, nil), "PTY service disposed")
	s.mu.Lock()
	s.backends = map[string]*backendEntry{}
	s.backendOrder = nil
	s.reservedNames = map[coreagent.Agent]map[string]bool{}
	s.pendingSpawns = map[coreagent.Agent]map[*pendingSpawn]bool{}
	cleanups := make([]*cordis.Disposer, 0, len(s.ownerCleanups))
	for _, cleanup := range s.ownerCleanups {
		cleanups = append(cleanups, cleanup)
	}
	s.ownerCleanups = map[coreagent.Agent]*cordis.Disposer{}
	s.mu.Unlock()
	for _, cleanup := range cleanups {
		cleanup.Dispose()
	}
	return err
}

func (s *TerminalSessionService) closeRecords(records []*sessionRecord, reason string) error {
	errs := make([]error, len(records))
	var wg sync.WaitGroup
	for i, record := range records {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.mu.Lock()
			op := record.closing
			owner := op == nil
			if owner {
				op = &closing{done: make(chan struct{})}
				record.closing = op
			}
			s.mu.Unlock()
			if owner {
				op.err = record.session.Close(reason)
				close(op.done)
			} else {
				<-op.done
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if op.err != nil {
				// A concurrent retry may already own a newer fence; never clear it.
				if record.closing == op {
					record.closing = nil
				}
				errs[i] = op.err
				return
			}
			s.deleteSessionLocked(record.id)
		}()
	}
	wg.Wait()
	var failures []error
	for _, err := range errs {
		if err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) > 0 {
		return &AggregateError{Message: fmt.Sprintf("failed to close %d PTY session(s)", len(failures)), Errors: failures}
	}
	return nil
}
