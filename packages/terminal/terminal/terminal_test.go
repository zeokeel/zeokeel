// Go tests modeled on DSH tests/service.spec.ts (selected cases).

package terminal

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

type stubSession struct {
	mu          sync.Mutex
	closed      []string
	status      TerminalSessionStatus
	pid         *int
	rejectSend  bool
	rejectClose bool
	op          *stubOperation
}

func newStubSession() *stubSession {
	pid := 123
	return &stubSession{status: Running, pid: &pid}
}

type stubOperation struct {
	once   sync.Once
	done   chan struct{}
	err    error
	status func() TerminalSessionStatus
}

func (o *stubOperation) Done() (TerminalSendResult, error) {
	<-o.done
	if o.err != nil {
		return TerminalSendResult{}, o.err
	}
	return TerminalSendResult{Viewport: "done", WaitReason: WaitStdinRead, SessionStatus: o.status()}, nil
}
func (o *stubOperation) ReadOutput() TerminalSendRead { return TerminalSendRead{Delta: "delta"} }
func (o *stubOperation) Cancel() bool {
	settled := false
	o.once.Do(func() { settled = true; close(o.done) })
	return settled
}

func (s *stubSession) Motd() string { return "stub ready" }
func (s *stubSession) Pid() *int    { return s.pid }
func (s *stubSession) StartSend(TerminalSendRequest) (TerminalSendOperation, error) {
	op := &stubOperation{done: make(chan struct{}), status: s.Status}
	if s.rejectSend {
		op.err = errors.New("send failed")
		op.Cancel()
	}
	s.mu.Lock()
	s.op = op
	s.mu.Unlock()
	return op, nil
}
func (s *stubSession) Read(r TerminalReadRequest) TerminalReadResult {
	return TerminalReadResult{Text: "read", TotalLines: 1, LineEnd: 1}
}
func (s *stubSession) Signal(signal TerminalSignal) (TerminalSignalResult, error) {
	return TerminalSignalResult{Delivered: true, TargetPgid: 12}, nil
}
func (s *stubSession) Status() TerminalSessionStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}
func (s *stubSession) Close(reason string) error {
	s.mu.Lock()
	s.closed = append(s.closed, reason)
	reject, op := s.rejectClose, s.op
	if !reject {
		code := 0
		s.status = TerminalSessionStatus{Kind: "exited", ExitCode: &code}
	}
	s.mu.Unlock()
	if reject {
		return errors.New("close failed")
	}
	if op != nil {
		op.Cancel()
	}
	return nil
}
func (s *stubSession) closedReasons() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.closed...)
}

type funcBackend struct {
	typ   string
	spawn func(TerminalBackendSpawnSpec) (TerminalBackendSession, error)
}

func (b funcBackend) Type() string { return b.typ }
func (b funcBackend) Spawn(spec TerminalBackendSpawnSpec) (TerminalBackendSession, error) {
	return b.spawn(spec)
}

func stubBackend(typ string) (funcBackend, *[]*stubSession) {
	var sessions []*stubSession
	return funcBackend{typ: typ, spawn: func(TerminalBackendSpawnSpec) (TerminalBackendSession, error) {
		s := newStubSession()
		sessions = append(sessions, s)
		return s, nil
	}}, &sessions
}

type scopePlugin struct{}

func (scopePlugin) Name() string                                { return "agent-scope" }
func (scopePlugin) Activate(cordis.Context, cordis.Value) error { return nil }

type world struct {
	ctx     cordis.Context
	fiber   *cordis.Fiber
	service *TerminalSessionService
	agents  *coreagent.AgentRegistry
	scopes  map[coreagent.Agent]*cordis.Fiber
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func harness(t *testing.T) *world {
	t.Helper()
	ctx := cordis.Root()
	must(ctx.Plugin(session.Plugin{}, nil))
	must(ctx.Plugin(sessionprojection.Plugin{}, nil))
	must(ctx.Plugin(&coreagent.Plugin{}, nil))
	fiber := must(ctx.Plugin(&Plugin{}, nil))
	service, _ := ctx.Get(Key)
	agents, _ := ctx.Get(coreagent.Key)
	return &world{ctx: ctx, fiber: fiber, service: service, agents: agents, scopes: map[coreagent.Agent]*cordis.Fiber{}}
}

func (w *world) agent(id string, register bool) coreagent.Agent {
	scope := must(w.ctx.Plugin(scopePlugin{}, nil))
	scopeCtx, _ := scope.Context()
	agent := agenttest.New(scopeCtx, id, "")
	w.scopes[agent] = scope
	if register {
		must(w.agents.Register(w.ctx, agent))
	}
	return agent
}

func codeOf(err error) TerminalErrorCode {
	code, _ := dsherror.CodeOf(err)
	return TerminalErrorCode(code)
}

func name(s string) *string { return &s }

func TestBackendRegistry(t *testing.T) {
	w := harness(t)
	first, _ := stubBackend("stub")
	dispose := must(w.service.RegisterBackend(w.ctx, first))
	if got := w.service.ListBackends(); strings.Join(got, ",") != "stub" {
		t.Fatal(got)
	}
	second, _ := stubBackend("stub")
	if _, err := w.service.RegisterBackend(w.ctx, second); codeOf(err) != DUPLICATE_BACKEND {
		t.Fatal(err)
	}
	dispose()
	if got := w.service.ListBackends(); len(got) != 0 {
		t.Fatal(got)
	}
	empty, _ := stubBackend("")
	if _, err := w.service.RegisterBackend(w.ctx, empty); err == nil || !strings.Contains(err.Error(), "must be non-empty") {
		t.Fatal(err)
	}
}

func TestOwnershipFencing(t *testing.T) {
	w := harness(t)
	b, _ := stubBackend("stub")
	must(w.service.RegisterBackend(w.ctx, b))
	owner, foreign := w.agent("owner", true), w.agent("foreign", true)
	created, err := w.service.Spawn(owner, TerminalSpawnRequest{Type: "stub", Name: name("main"), Cwd: name("/tmp")}, nil)
	if err != nil || created.SessionID != "pty-1" || *created.Name != "main" || *created.Pid != 123 || created.Motd != "stub ready" || created.Status.Kind != "running" {
		t.Fatal(created, err)
	}
	if !w.service.HasOwnerActivity(owner) || len(w.service.List(owner)) != 1 || len(w.service.List(foreign)) != 0 {
		t.Fatal("ownership listing")
	}
	if _, err := w.service.Read(foreign, created.SessionID, TerminalReadRequest{}); codeOf(err) != FOREIGN_SESSION || !strings.Contains(err.Error(), "belongs to another agent") {
		t.Fatal(err)
	}
	if _, err := w.service.Signal(foreign, created.SessionID, "SIGINT"); codeOf(err) != FOREIGN_SESSION {
		t.Fatal(err)
	}
	if _, err := w.service.Kill(foreign, created.SessionID, ""); codeOf(err) != FOREIGN_SESSION {
		t.Fatal(err)
	}
	if _, err := w.service.Read(owner, "pty-9", TerminalReadRequest{}); codeOf(err) != NO_SESSION || err.Error() != "unknown PTY session pty-9" {
		t.Fatal(err)
	}
}

func TestRejectionsAndActiveSends(t *testing.T) {
	w := harness(t)
	owner := w.agent("owner", false)
	if _, err := w.service.Spawn(owner, TerminalSpawnRequest{Type: "missing"}, nil); codeOf(err) != OWNER_NOT_LIVE {
		t.Fatal(err)
	}
	must(w.agents.Register(w.ctx, owner))
	if _, err := w.service.Spawn(owner, TerminalSpawnRequest{Type: "missing"}, nil); codeOf(err) != NO_BACKEND {
		t.Fatal(err)
	}
	b, sessions := stubBackend("stub")
	must(w.service.RegisterBackend(w.ctx, b))
	created := must(w.service.Spawn(owner, TerminalSpawnRequest{Type: "stub", Name: name("main")}, nil))
	if _, err := w.service.Spawn(owner, TerminalSpawnRequest{Type: "stub", Name: name("")}, nil); err == nil || !strings.Contains(err.Error(), "must be non-empty") {
		t.Fatal(err)
	}
	aborted, abort := context.WithCancelCause(context.Background())
	reason := errors.New("spawn aborted")
	abort(reason)
	if _, err := w.service.Spawn(owner, TerminalSpawnRequest{Type: "stub"}, aborted); err != reason {
		t.Fatal(err)
	}
	if _, err := w.service.Spawn(owner, TerminalSpawnRequest{Type: "stub", Name: name("main")}, nil); codeOf(err) != DUPLICATE_NAME {
		t.Fatal(err)
	}
	operation := must(w.service.StartSend(owner, created.SessionID, TerminalSendRequest{Text: "echo hi", Submit: true}))
	_, err := w.service.StartSend(owner, created.SessionID, TerminalSendRequest{Text: "pwd", Submit: true})
	var terminalErr *TerminalError
	if !errors.As(err, &terminalErr) || terminalErr.Name != "TerminalError" || codeOf(err) != SEND_ACTIVE {
		t.Fatal(err)
	}
	cleanup := NewTerminalBackendCleanupError(errors.New("setup failed"), errors.New("cleanup failed"))
	if cleanup.Name != "TerminalBackendCleanupError" || codeOf(cleanup) != CLEANUP_FAILED {
		t.Fatal(cleanup)
	}
	if got := operation.ReadOutput(); got.Delta != "delta" {
		t.Fatal(got)
	}
	if !operation.Cancel() {
		t.Fatal("cancel")
	}
	_, _ = operation.Done()
	waitFor(t, func() bool {
		next, err := w.service.StartSend(owner, created.SessionID, TerminalSendRequest{Text: "pwd"})
		if err != nil {
			return false
		}
		next.Cancel()
		_, _ = next.Done()
		return true
	})
	(*sessions)[0].rejectSend = true
	waitFor(t, func() bool {
		bad, err := w.service.StartSend(owner, created.SessionID, TerminalSendRequest{Text: "bad"})
		if err != nil {
			return false
		}
		if _, err := bad.Done(); err == nil || err.Error() != "send failed" {
			t.Fatal(err)
		}
		return true
	})
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}

func gatedBackend(typ string) (funcBackend, chan TerminalBackendSession, chan context.Context) {
	gate := make(chan TerminalBackendSession, 1)
	started := make(chan context.Context, 1)
	return funcBackend{typ: typ, spawn: func(spec TerminalBackendSpawnSpec) (TerminalBackendSession, error) {
		started <- spec.Signal
		return <-gate, nil
	}}, gate, started
}

func TestOwnerDisappearsDuringSpawn(t *testing.T) {
	w := harness(t)
	b, gate, started := gatedBackend("slow")
	must(w.service.RegisterBackend(w.ctx, b))
	owner := w.agent("owner", true)
	result := make(chan error, 1)
	go func() {
		_, err := w.service.Spawn(owner, TerminalSpawnRequest{Type: "slow", Name: name("main")}, nil)
		result <- err
	}()
	signal := <-started
	if _, err := w.service.Spawn(owner, TerminalSpawnRequest{Type: "slow", Name: name("main")}, nil); codeOf(err) != DUPLICATE_NAME {
		t.Fatal(err)
	}
	disposed := make(chan error, 1)
	go func() { disposed <- w.scopes[owner].Dispose() }()
	<-signal.Done()
	if codeOf(context.Cause(signal)) != OWNER_NOT_LIVE {
		t.Fatal(context.Cause(signal))
	}
	select {
	case <-disposed:
		t.Fatal("owner disposal settled before unpublished setup")
	case <-time.After(20 * time.Millisecond):
	}
	session := newStubSession()
	gate <- session
	if err := <-result; codeOf(err) != OWNER_NOT_LIVE {
		t.Fatal(err)
	}
	<-disposed
	if got := session.closedReasons(); strings.Join(got, ",") != "PTY spawn rolled back" {
		t.Fatal(got)
	}
	if _, err := w.service.Spawn(owner, TerminalSpawnRequest{Type: "slow"}, nil); codeOf(err) != OWNER_NOT_LIVE {
		t.Fatal(err)
	}
}

func TestCallerCancellationWins(t *testing.T) {
	for _, rejectClose := range []bool{false, true} {
		w := harness(t)
		b, gate, started := gatedBackend("slow")
		must(w.service.RegisterBackend(w.ctx, b))
		owner := w.agent("owner", true)
		signal, cancel := context.WithCancelCause(context.Background())
		reason := errors.New("cancelled by caller")
		result := make(chan error, 1)
		go func() {
			_, err := w.service.Spawn(owner, TerminalSpawnRequest{Type: "slow"}, signal)
			result <- err
		}()
		<-started
		cancel(reason)
		session := newStubSession()
		session.rejectClose = rejectClose
		gate <- session
		if err := <-result; err != reason {
			t.Fatal(err)
		}
		if got := session.closedReasons(); strings.Join(got, ",") != "PTY spawn rolled back" {
			t.Fatal(got)
		}
		if w.service.HasOwnerActivity(owner) != rejectClose {
			t.Fatal("retained rollback failure", rejectClose)
		}
		err := w.service.disposeAll()
		if rejectClose != (err != nil) || (err != nil && err.Error() != "failed to clean up PTY lifecycle") {
			t.Fatal(err)
		}
		if w.service.HasOwnerActivity(owner) {
			t.Fatal("activity after disposal")
		}
	}
}

func TestDisposalRetainsBackendCleanupFailure(t *testing.T) {
	for _, scope := range []string{"owner", "service"} {
		w := harness(t)
		cleanupFailure := errors.New("backend cleanup failed")
		started := make(chan struct{})
		var abortReason error
		must(w.service.RegisterBackend(w.ctx, funcBackend{typ: "cleanup-failing", spawn: func(spec TerminalBackendSpawnSpec) (TerminalBackendSession, error) {
			close(started)
			<-spec.Signal.Done()
			abortReason = context.Cause(spec.Signal)
			return nil, NewTerminalBackendCleanupError(abortReason, cleanupFailure)
		}}))
		owner := w.agent("owner", true)
		result := make(chan error, 1)
		go func() {
			_, err := w.service.Spawn(owner, TerminalSpawnRequest{Type: "cleanup-failing"}, nil)
			result <- err
		}()
		<-started
		var disposal error
		want := SERVICE_DISPOSING
		if scope == "owner" {
			want = OWNER_NOT_LIVE
			disposal = w.service.disposeOwned(owner)
		} else {
			disposal = w.service.disposeAll()
		}
		pending := <-result
		if pending != abortReason || codeOf(pending) != want {
			t.Fatal(scope, pending)
		}
		var aggregate *AggregateError
		if !errors.As(disposal, &aggregate) || aggregate.Message != "failed to clean up PTY lifecycle" {
			t.Fatal(disposal)
		}
		var rollback *AggregateError
		if !errors.As(aggregate.Errors[0], &rollback) || len(rollback.Errors) != 1 || rollback.Errors[0] != cleanupFailure {
			t.Fatal(aggregate.Errors)
		}
	}
}

func TestRollbackFailureDuringServiceDisposal(t *testing.T) {
	w := harness(t)
	b, gate, started := gatedBackend("slow")
	must(w.service.RegisterBackend(w.ctx, b))
	owner := w.agent("owner", true)
	result := make(chan error, 1)
	go func() {
		_, err := w.service.Spawn(owner, TerminalSpawnRequest{Type: "slow"}, nil)
		result <- err
	}()
	signal := <-started
	disposal := make(chan error, 1)
	go func() { disposal <- w.service.disposeAll() }()
	<-signal.Done()
	session := newStubSession()
	session.rejectClose = true
	gate <- session
	if err := <-result; err == nil || err.Error() != "PTY spawn and rollback both failed" {
		t.Fatal(err)
	}
	if err := <-disposal; err == nil || err.Error() != "failed to clean up PTY lifecycle" {
		t.Fatal(err)
	}
}

func TestKillJoinsAndServiceDisposalClosesAll(t *testing.T) {
	w := harness(t)
	b, sessions := stubBackend("stub")
	must(w.service.RegisterBackend(w.ctx, b))
	owner := w.agent("owner", true)
	first := must(w.service.Spawn(owner, TerminalSpawnRequest{Type: "stub"}, nil))
	if closed, err := w.service.Kill(owner, first.SessionID, ""); !closed || err != nil {
		t.Fatal(closed, err)
	}
	if got := (*sessions)[0].closedReasons(); strings.Join(got, ",") != "model request" {
		t.Fatal(got)
	}
	if _, err := w.service.Kill(owner, first.SessionID, ""); codeOf(err) != NO_SESSION {
		t.Fatal(err)
	}
	failing := must(w.service.Spawn(owner, TerminalSpawnRequest{Type: "stub"}, nil))
	(*sessions)[1].rejectClose = true
	if _, err := w.service.Kill(owner, failing.SessionID, "x"); err == nil || err.Error() != "close failed" {
		t.Fatal(err)
	}
	if len(w.service.List(owner)) != 1 {
		t.Fatal("failed close must keep the session published")
	}
	(*sessions)[1].rejectClose = false
	other := w.agent("other", true)
	must(w.service.Spawn(other, TerminalSpawnRequest{Type: "stub"}, nil))
	if err := w.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := (*sessions)[2].closedReasons(); strings.Join(got, ",") != "PTY service disposed" {
		t.Fatal(got)
	}
	if got := (*sessions)[1].closedReasons(); strings.Join(got, ",") != "x,PTY service disposed" {
		t.Fatal(got)
	}
	if _, err := w.service.Spawn(owner, TerminalSpawnRequest{Type: "stub"}, nil); codeOf(err) != SERVICE_DISPOSING {
		t.Fatal(err)
	}
}

func TestOwnerDisposalClosesOwnedSessions(t *testing.T) {
	w := harness(t)
	b, sessions := stubBackend("stub")
	must(w.service.RegisterBackend(w.ctx, b))
	owner, other := w.agent("owner", true), w.agent("other", true)
	must(w.service.Spawn(owner, TerminalSpawnRequest{Type: "stub"}, nil))
	must(w.service.Spawn(other, TerminalSpawnRequest{Type: "stub"}, nil))
	if err := w.scopes[owner].Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := (*sessions)[0].closedReasons(); strings.Join(got, ",") != "PTY owner disposed" {
		t.Fatal(got)
	}
	if len((*sessions)[1].closedReasons()) != 0 || len(w.service.List(other)) != 1 || w.service.HasOwnerActivity(owner) {
		t.Fatal("owner disposal leaked across owners")
	}
}
