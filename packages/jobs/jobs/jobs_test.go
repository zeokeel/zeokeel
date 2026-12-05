// Port of DSH packages/jobs/jobs/tests/{error,archive-admission,service}.spec.ts.

package jobs

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

func TestJobErrorCodes(t *testing.T) {
	for _, code := range JOB_ERROR_CODES {
		cause := errors.New("registry detail")
		err := NewJobError("job operation failed", code, cause)
		var harness *dsherror.HarnessError
		if !errors.As(err, &harness) || harness.Name != "JobError" || harness.Code != code || err.Error() != "job operation failed" || !errors.Is(err, cause) {
			t.Fatalf("%s: %+v", code, harness)
		}
	}
}

type row struct {
	id, label string
	owner     *session.SessionID
	status    JobStatus
}

type kill struct {
	id     JobID
	caller session.SessionID
	reason string
}

// scriptedRegistry is a registry whose listing the test scripts.
type scriptedRegistry struct {
	mu       sync.Mutex
	rows     []*row
	kills    []kill
	refusing string
}

func (r *scriptedRegistry) Events() JobEvents { return noEvents{} }

type noEvents struct{}

func (noEvents) Subscribe(JobEventFilter, JobEventListener) func() { return func() {} }

func (r *scriptedRegistry) Start(JobSpec) (JobID, error) { return "", errors.New("not scripted") }

func (r *scriptedRegistry) view(row *row) JobView {
	return JobView{ID: row.id, Kind: KindBash, Label: row.label, Owner: row.owner, Status: row.status}
}

func (r *scriptedRegistry) List(caller *session.SessionID) []JobView {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []JobView
	for _, row := range r.rows {
		if row.owner == nil || (caller != nil && *row.owner == *caller) {
			out = append(out, r.view(row))
		}
	}
	return out
}

func (r *scriptedRegistry) Get(id JobID, _ *session.SessionID) (JobView, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range r.rows {
		if row.id == id {
			return r.view(row), nil
		}
	}
	return JobView{}, errors.New("unknown job " + id)
}

func (r *scriptedRegistry) Read(id JobID, caller *session.SessionID) (JobRead, error) {
	job, err := r.Get(id, caller)
	return JobRead{Job: job}, err
}

func (r *scriptedRegistry) ReadAt(_ JobID, from int64, _ *session.SessionID) (JobOutputRead, error) {
	return JobOutputRead{Next: from}, nil
}

func (r *scriptedRegistry) Kill(id JobID, caller *session.SessionID, reason string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id == r.refusing {
		return "", errors.New("producer refuses cancel")
	}
	r.kills = append(r.kills, kill{id, *caller, reason})
	for _, row := range r.rows {
		if row.id == id {
			row.status = StatusStopping
		}
	}
	return KillRequested, nil
}

func (r *scriptedRegistry) Wait(_ context.Context, id JobID, _ float64, caller *session.SessionID) (JobView, error) {
	return r.Get(id, caller)
}

func (r *scriptedRegistry) Remove(JobID, *session.SessionID) error { return nil }
func (r *scriptedRegistry) AttachController(string) func()         { return func() {} }

type registryPlugin struct{ registry *scriptedRegistry }

func (registryPlugin) Name() string { return "scripted-jobs" }
func (p registryPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := Provide(ctx, p.registry)
	return err
}

// seen records the full activity result; its listener is registered first,
// so it is the outermost waterfall participant.
var seen struct {
	sync.Mutex
	activity []workspace.SessionActivity
}

func harness(t *testing.T) (cordis.Context, *cordis.Fiber, *scriptedRegistry) {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := workspace.OnSessionActivity(ctx, func(_ context.Context, _ workspace.SessionActivityRequest, next func() ([]workspace.SessionActivity, error)) ([]workspace.SessionActivity, error) {
		rest, err := next()
		seen.Lock()
		seen.activity = rest
		seen.Unlock()
		return rest, err
	}); err != nil {
		t.Fatal(err)
	}
	registry := &scriptedRegistry{}
	fiber, err := ctx.Plugin(registryPlugin{registry}, nil)
	if err != nil || fiber.State() != cordis.Active {
		t.Fatal(err, fiber.Error())
	}
	return ctx, fiber, registry
}

// ask dispatches `workspace/session-activity` and returns the result.
func ask(ctx cordis.Context, id session.SessionID) []workspace.SessionActivity {
	ctx.WaterfallAsync(context.Background(), workspace.EventSessionActivity, []cordis.Value{workspace.SessionActivityRequest{SessionID: id}},
		func(context.Context, []cordis.Value) cordis.Value { return nil })
	seen.Lock()
	defer seen.Unlock()
	return seen.activity
}

func sid(s string) *session.SessionID { id := session.SessionID(s); return &id }

func TestArchiveAdmissionReportsOwnedLiveJobs(t *testing.T) {
	ctx, _, jobs := harness(t)
	owner, other := sid("owner"), sid("other")
	jobs.rows = []*row{
		{"bash-1", "pnpm run build", owner, StatusRunning},
		{"bash-2", "pnpm test", owner, StatusStopping},
		{"bash-3", "done", owner, StatusCompleted},
		{"bash-4", "theirs", other, StatusRunning},
		{"bash-5", "unowned", nil, StatusRunning},
	}
	got := ask(ctx, "owner")
	want := []workspace.SessionActivity{{Kind: "job", Items: []workspace.SessionActivityItem{{ID: "bash-1", Label: "pnpm run build"}, {ID: "bash-2", Label: "pnpm test"}}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if got := ask(ctx, "nobody"); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestArchiveStopKillsOwnedJobsAndContainsRefusals(t *testing.T) {
	ctx, _, jobs := harness(t)
	owner, other := sid("owner"), sid("other")
	jobs.rows = []*row{
		{"bash-1", "stubborn", owner, StatusRunning},
		{"bash-2", "quiet", owner, StatusRunning},
		{"bash-3", "theirs", other, StatusRunning},
	}
	jobs.refusing = "bash-1"
	stopJobs(ctx, jobs, "owner")
	if !reflect.DeepEqual(jobs.kills, []kill{{"bash-2", "owner", "session archived"}}) {
		t.Fatalf("%+v", jobs.kills)
	}
	if view, _ := jobs.Get("bash-3", nil); view.Status != StatusRunning {
		t.Fatal(view)
	}
	// A second stop finds the survivor already stopping and asks it again.
	stopJobs(ctx, jobs, "owner")
	if len(jobs.kills) != 2 {
		t.Fatalf("%+v", jobs.kills)
	}
}

func TestArchiveAdmissionEndsWithTheRegistryFiber(t *testing.T) {
	ctx, fiber, jobs := harness(t)
	jobs.rows = []*row{{"bash-1", "pnpm run build", sid("owner"), StatusRunning}}
	if got := ask(ctx, "owner"); len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := ask(ctx, "owner"); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	if _, ok := ctx.Get(Key); ok {
		t.Fatal("jobs still provided")
	}
}

func TestSecondImplementationFails(t *testing.T) {
	ctx, _, _ := harness(t)
	fiber, err := ctx.Plugin(registryPlugin{&scriptedRegistry{}}, nil)
	if err == nil && fiber.State() == cordis.Active {
		t.Fatal("second jobs service accepted")
	}
	if err == nil {
		err = fiber.Error()
	}
	if err == nil || !strings.Contains(err.Error(), "jobs") {
		t.Fatal(err)
	}
}
