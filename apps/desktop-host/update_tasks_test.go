// Port of DSH apps/desktop-host/tests/quit-inspection.spec.ts (task rules) and
// the update-tasks spec: which work counts as interruptible, and what the
// admission lock does to new requests while it drains admitted ones.

package desktophost

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// inboxDouble is an agent inbox whose pending lists the test sets.
type inboxDouble struct {
	nextTurn []llm.Message
	nextStep []llm.Message
}

// NextTurn implements agent.Inbox.
func (i *inboxDouble) NextTurn() []llm.Message { return i.nextTurn }

// NextStep implements agent.Inbox.
func (i *inboxDouble) NextStep() []llm.Message { return i.nextStep }

// Clear implements agent.Inbox.
func (i *inboxDouble) Clear() error { i.nextTurn, i.nextStep = nil, nil; return nil }

// Append implements agent.Inbox.
func (i *inboxDouble) Append(agent.InboxTarget, llm.Message) error { return nil }

// Prepend implements agent.Inbox.
func (i *inboxDouble) Prepend(agent.InboxTarget, llm.Message) error { return nil }

// Replace implements agent.Inbox.
func (i *inboxDouble) Replace(llm.MessageID, llm.Message) (bool, error) { return false, nil }

// Remove implements agent.Inbox.
func (i *inboxDouble) Remove(llm.MessageID) (bool, error) { return false, nil }

// Splice implements agent.Inbox.
func (i *inboxDouble) Splice(agent.InboxTarget, int, int, []llm.Message) ([]llm.Message, error) {
	return nil, nil
}

// agentDouble is a stub agent with a settable inbox.
type agentDouble struct {
	*agenttest.Stub
	inbox *inboxDouble
}

// Inbox implements agent.Agent.
func (a *agentDouble) Inbox() agent.Inbox { return a.inbox }

// newAgent builds one stub agent with the given id and status.
func newAgent(id string, status agent.AgentStatus) *agentDouble {
	stub := agenttest.New(cordis.Root(), id, "")
	stub.SetStatus(status)
	return &agentDouble{Stub: stub, inbox: &inboxDouble{}}
}

// jobRegistryDouble serves a roster per caller.
type jobRegistryDouble struct {
	mu   sync.Mutex
	jobs map[session.SessionID][]jobs.JobStatus
}

// Events implements jobs.JobRegistry.
func (r *jobRegistryDouble) Events() jobs.JobEvents { return nil }

// Start implements jobs.JobRegistry.
func (r *jobRegistryDouble) Start(jobs.JobSpec) (jobs.JobID, error) {
	return "", errors.New("unsupported")
}

// List implements jobs.JobRegistry.
func (r *jobRegistryDouble) List(caller *session.SessionID) []jobs.JobView {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := session.SessionID("")
	if caller != nil {
		key = *caller
	}
	var views []jobs.JobView
	for index, status := range r.jobs[key] {
		views = append(views, jobs.JobView{ID: jobs.JobID("bash-" + string(rune('1'+index))), Kind: "bash", Label: "sleep 60", Status: status})
	}
	return views
}

// Get implements jobs.JobRegistry.
func (r *jobRegistryDouble) Get(jobs.JobID, *session.SessionID) (jobs.JobView, error) {
	return jobs.JobView{}, errors.New("unsupported")
}

// Read implements jobs.JobRegistry.
func (r *jobRegistryDouble) Read(jobs.JobID, *session.SessionID) (jobs.JobRead, error) {
	return jobs.JobRead{}, errors.New("unsupported")
}

// ReadAt implements jobs.JobRegistry.
func (r *jobRegistryDouble) ReadAt(jobs.JobID, int64, *session.SessionID) (jobs.JobOutputRead, error) {
	return jobs.JobOutputRead{}, errors.New("unsupported")
}

// Kill implements jobs.JobRegistry.
func (r *jobRegistryDouble) Kill(jobs.JobID, *session.SessionID, string) (string, error) {
	return "", errors.New("unsupported")
}

// Wait implements jobs.JobRegistry.
func (r *jobRegistryDouble) Wait(context.Context, jobs.JobID, float64, *session.SessionID) (jobs.JobView, error) {
	return jobs.JobView{}, errors.New("unsupported")
}

// Remove implements jobs.JobRegistry.
func (r *jobRegistryDouble) Remove(jobs.JobID, *session.SessionID) error {
	return errors.New("unsupported")
}

// AttachController implements jobs.JobRegistry.
func (r *jobRegistryDouble) AttachController(string) func() { return func() {} }

func TestHasDesktopActiveTasksCountsEveryFamily(t *testing.T) {
	cases := []struct {
		name  string
		build func() ([]agent.Agent, jobs.JobRegistry)
		want  bool
	}{
		{"idle", func() ([]agent.Agent, jobs.JobRegistry) {
			return []agent.Agent{newAgent("quiet", agent.StatusIdle)}, &jobRegistryDouble{jobs: map[session.SessionID][]jobs.JobStatus{}}
		}, false},
		{"running agent", func() ([]agent.Agent, jobs.JobRegistry) {
			return []agent.Agent{newAgent("busy", agent.StatusRunning)}, &jobRegistryDouble{jobs: map[session.SessionID][]jobs.JobStatus{}}
		}, true},
		{"queued next-turn message", func() ([]agent.Agent, jobs.JobRegistry) {
			live := newAgent("queued", agent.StatusIdle)
			live.inbox.nextTurn = []llm.Message{{}}
			return []agent.Agent{live}, &jobRegistryDouble{jobs: map[session.SessionID][]jobs.JobStatus{}}
		}, true},
		{"queued next-step message", func() ([]agent.Agent, jobs.JobRegistry) {
			live := newAgent("queued", agent.StatusIdle)
			live.inbox.nextStep = []llm.Message{{}}
			return []agent.Agent{live}, &jobRegistryDouble{jobs: map[session.SessionID][]jobs.JobStatus{}}
		}, true},
		{"stopping job owned by an agent", func() ([]agent.Agent, jobs.JobRegistry) {
			live := newAgent("owner", agent.StatusIdle)
			return []agent.Agent{live}, &jobRegistryDouble{jobs: map[session.SessionID][]jobs.JobStatus{"owner": {jobs.StatusStopping}}}
		}, true},
		{"running unowned job", func() ([]agent.Agent, jobs.JobRegistry) {
			return nil, &jobRegistryDouble{jobs: map[session.SessionID][]jobs.JobStatus{"": {jobs.StatusRunning}}}
		}, true},
		{"settled job", func() ([]agent.Agent, jobs.JobRegistry) {
			return nil, &jobRegistryDouble{jobs: map[session.SessionID][]jobs.JobStatus{"": {jobs.StatusCompleted}}}
		}, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			liveAgents, registry := testCase.build()
			if got := HasDesktopActiveTasks(liveAgents, registry); got != testCase.want {
				t.Fatalf("HasDesktopActiveTasks = %t; want %t", got, testCase.want)
			}
		})
	}
}

func TestQuitInspectionCountsTheScheduleFamilyOnly(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	activity := map[session.SessionID][]workspace.SessionActivity{
		"second":    {{Kind: ActivitySchedule, Items: []workspace.SessionActivityItem{{ID: "reminder-1", Label: "stand-up"}}}},
		"turn-only": {{Kind: "turn"}},
	}
	if _, err := workspace.OnSessionActivity(ctx, func(_ context.Context, request workspace.SessionActivityRequest, next func() ([]workspace.SessionActivity, error)) ([]workspace.SessionActivity, error) {
		rest, err := next()
		return append(append([]workspace.SessionActivity{}, activity[request.SessionID]...), rest...), err
	}); err != nil {
		t.Fatal(err)
	}
	agents := []agent.Agent{newAgent("first", agent.StatusIdle), newAgent("second", agent.StatusIdle), newAgent("third", agent.StatusIdle)}
	inspection, err := QuitInspection(ctx, context.Background(), agents, &jobRegistryDouble{jobs: map[session.SessionID][]jobs.JobStatus{}})
	if err != nil {
		t.Fatal(err)
	}
	if inspection.ActiveTasks || !inspection.ScheduledTasks {
		t.Fatalf("inspection = %+v; want only scheduledTasks", inspection)
	}

	turnOnly := []agent.Agent{newAgent("turn-only", agent.StatusIdle)}
	inspection, err = QuitInspection(ctx, context.Background(), turnOnly, &jobRegistryDouble{jobs: map[session.SessionID][]jobs.JobStatus{}})
	if err != nil {
		t.Fatal(err)
	}
	if inspection.ActiveTasks || inspection.ScheduledTasks {
		t.Fatalf("inspection = %+v; the turn family is not a reminder", inspection)
	}
}

func TestQuitInspectionReportsBothFamilies(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := workspace.OnSessionActivity(ctx, func(_ context.Context, request workspace.SessionActivityRequest, next func() ([]workspace.SessionActivity, error)) ([]workspace.SessionActivity, error) {
		rest, err := next()
		if request.SessionID == "both" {
			return append([]workspace.SessionActivity{{Kind: "job"}, {Kind: ActivitySchedule}}, rest...), err
		}
		return rest, err
	}); err != nil {
		t.Fatal(err)
	}
	inspection, err := QuitInspection(ctx, context.Background(), []agent.Agent{newAgent("both", agent.StatusRunning)},
		&jobRegistryDouble{jobs: map[session.SessionID][]jobs.JobStatus{}})
	if err != nil {
		t.Fatal(err)
	}
	if !inspection.ActiveTasks || !inspection.ScheduledTasks {
		t.Fatalf("inspection = %+v; want both", inspection)
	}
}

func TestInstallQuitInspectionRejectsMissingTaskServices(t *testing.T) {
	empty := cordis.Root()
	t.Cleanup(func() { _ = empty.DisposeAll() })
	inspect, err := InstallDesktopQuitInspection(empty)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inspect(context.Background()); err == nil || err.Error() != "desktop quit: task services are unavailable" {
		t.Fatalf("error = %v; want the unavailable-services failure", err)
	}
}

func TestInstallQuitInspectionRefusesAfterDisposal(t *testing.T) {
	ctx := cordis.Root()
	inspect, err := InstallDesktopQuitInspection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := ctx.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	if _, err := inspect(context.Background()); err == nil || err.Error() != "desktop quit: Host is stopping" {
		t.Fatalf("error = %v; want the stopping failure", err)
	}
}

func TestAdmissionLockRefusesNewRequestsAndDrainsAdmittedOnes(t *testing.T) {
	lock := NewAdmissionLock()
	entered := make(chan struct{})
	release := make(chan struct{})
	admitted := make(chan int, 1)
	go func() {
		recorder := httptest.NewRecorder()
		_ = lock.Middleware(recorder, httptest.NewRequest(http.MethodPost, "/api/session/write", nil), func() error {
			close(entered)
			<-release
			return nil
		})
		admitted <- recorder.Code
	}()
	<-entered

	inspected := make(chan struct{})
	go func() {
		defer close(inspected)
		active, err := lock.Apply(UpdateLock, context.Background(), func() bool { return true })
		if err != nil || !active {
			t.Errorf("Apply(lock) = %t, %v; want active work reported after the drain", active, err)
		}
	}()

	// While locked, a new request is answered 503 without reaching the API.
	// The lock engages on the inspector's goroutine, so probe until it does.
	deadline := time.Now().Add(5 * time.Second)
	for {
		refused := httptest.NewRecorder()
		called := false
		if err := lock.Middleware(refused, httptest.NewRequest(http.MethodGet, "/api/session/list", nil), func() error {
			called = true
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if refused.Code == http.StatusServiceUnavailable {
			if called {
				t.Fatal("a refused request reached the shared API")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the admission lock never engaged (last status %d)", refused.Code)
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-inspected:
		t.Fatal("the lock returned before the admitted request finished")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	<-inspected
	if code := <-admitted; code != http.StatusOK {
		t.Fatalf("admitted request status = %d; want 200", code)
	}
}

func TestAdmissionLockReportsStopping(t *testing.T) {
	t.Helper()
	lock := NewAdmissionLock()
	lock.Stop()
	if _, err := lock.Apply(UpdateInspect, context.Background(), func() bool { return false }); err == nil ||
		err.Error() != "desktop update: Host is stopping" {
		t.Fatalf("error = %v; want the stopping failure", err)
	}
}

func TestAdmissionLockUnlockReleasesAdmission(t *testing.T) {
	lock := NewAdmissionLock()
	if _, err := lock.Apply(UpdateLock, context.Background(), func() bool { return false }); err != nil {
		t.Fatal(err)
	}
	refused := httptest.NewRecorder()
	_ = lock.Middleware(refused, httptest.NewRequest(http.MethodGet, "/", nil), func() error { return nil })
	if refused.Code != http.StatusServiceUnavailable {
		t.Fatalf("status while locked = %d; want 503", refused.Code)
	}
	if _, err := lock.Apply(UpdateUnlock, context.Background(), func() bool { return false }); err != nil {
		t.Fatal(err)
	}
	allowed := httptest.NewRecorder()
	called := false
	_ = lock.Middleware(allowed, httptest.NewRequest(http.MethodGet, "/", nil), func() error {
		called = true
		return nil
	})
	if !called {
		t.Fatalf("status after unlock = %d; want the request admitted", allowed.Code)
	}
}
