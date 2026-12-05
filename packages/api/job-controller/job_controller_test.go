// Go tests modeled on DSH tests/rows.host.spec.ts, tests/observe.host.spec.ts
// and tests/kill.host.spec.ts (selected cases), driven end to end through the
// real Gateway against an in-memory job registry.

package jobcontroller

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

type fakeJob struct {
	view   JobView
	chunks []JobChunk
}

type fakeRegistry struct {
	mu        sync.Mutex
	jobs      map[string]*fakeJob
	order     []string
	listeners map[int]jobs.JobEventListener
	next      int
	killed    []string
}

func newFakeRegistry() *fakeRegistry {
	return &fakeRegistry{jobs: map[string]*fakeJob{}, listeners: map[int]jobs.JobEventListener{}}
}

func (r *fakeRegistry) Events() jobs.JobEvents { return r }

func (r *fakeRegistry) Subscribe(filter jobs.JobEventFilter, listener jobs.JobEventListener) func() {
	if filter.Owners != "all" {
		panic("unexpected filter")
	}
	r.mu.Lock()
	id := r.next
	r.next++
	r.listeners[id] = listener
	r.mu.Unlock()
	return func() { r.mu.Lock(); delete(r.listeners, id); r.mu.Unlock() }
}

func (r *fakeRegistry) emit(event JobEvent) {
	r.mu.Lock()
	var listeners []jobs.JobEventListener
	for _, l := range r.listeners {
		listeners = append(listeners, l)
	}
	r.mu.Unlock()
	for _, l := range listeners {
		l(event)
	}
}

func (r *fakeRegistry) visible(job *fakeJob, caller *session.SessionID) bool {
	return job.view.Owner == nil || (caller != nil && *job.view.Owner == *caller)
}

func (r *fakeRegistry) List(caller *session.SessionID) []JobView {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []JobView
	for _, id := range r.order {
		if job := r.jobs[id]; r.visible(job, caller) {
			out = append(out, job.view)
		}
	}
	return out
}

func (r *fakeRegistry) Get(id string, caller *session.SessionID) (JobView, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	job := r.jobs[id]
	if job == nil {
		return JobView{}, dsherror.Named("JobError", "unknown job: "+id, "JOB_UNKNOWN", nil)
	}
	if !r.visible(job, caller) {
		return JobView{}, dsherror.Named("JobError", "job "+id+" belongs to another session", "JOB_NOT_OWNER", nil)
	}
	return job.view, nil
}

func (r *fakeRegistry) ReadAt(id string, from int64, caller *session.SessionID) (JobOutputRead, error) {
	if _, err := r.Get(id, caller); err != nil {
		return JobOutputRead{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	job := r.jobs[id]
	read := JobOutputRead{Next: job.view.Output.Total, Chunks: []JobChunk{}}
	for _, chunk := range job.chunks {
		if chunk.At+int64(len(chunk.Text)) > from {
			read.Chunks = append(read.Chunks, chunk)
		}
	}
	return read, nil
}

func (r *fakeRegistry) Kill(id string, caller *session.SessionID, reason string) (string, error) {
	if reason != "cancelled by the user" {
		return "", errors.New("reason")
	}
	r.mu.Lock()
	r.killed = append(r.killed, id)
	job := r.jobs[id]
	job.view.Status = "killed"
	view := job.view
	r.mu.Unlock()
	r.emit(JobEvent{Type: "settled", Job: &view})
	return "requested", nil
}

func (r *fakeRegistry) Start(jobs.JobSpec) (jobs.JobID, error) { return "", errors.New("unsupported") }
func (r *fakeRegistry) Read(id jobs.JobID, caller *session.SessionID) (jobs.JobRead, error) {
	view, err := r.Get(id, caller)
	return jobs.JobRead{Job: view}, err
}
func (r *fakeRegistry) Wait(_ context.Context, id jobs.JobID, _ float64, caller *session.SessionID) (JobView, error) {
	return r.Get(id, caller)
}
func (r *fakeRegistry) Remove(jobs.JobID, *session.SessionID) error { return nil }
func (r *fakeRegistry) AttachController(string) func()              { return func() {} }

func (r *fakeRegistry) add(view JobView) {
	r.mu.Lock()
	r.jobs[view.ID] = &fakeJob{view: view}
	r.order = append(r.order, view.ID)
	r.mu.Unlock()
	r.emit(JobEvent{Type: "registered", Job: &view})
}

func (r *fakeRegistry) append(id, text string) {
	r.mu.Lock()
	job := r.jobs[id]
	job.chunks = append(job.chunks, JobChunk{At: job.view.Output.Total, Text: text, Channel: "stdout"})
	job.view.Output.Total += int64(len(text))
	total := job.view.Output.Total
	r.mu.Unlock()
	r.emit(JobEvent{Type: "output", ID: id, Total: total})
}

func (r *fakeRegistry) settle(id string) {
	r.mu.Lock()
	job := r.jobs[id]
	job.view.Status = "completed"
	view := job.view
	r.mu.Unlock()
	r.emit(JobEvent{Type: "settled", Job: &view})
}

type jobsPlugin struct{ registry *fakeRegistry }

func (jobsPlugin) Name() string { return "fake-jobs" }
func (p jobsPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(JobsKey, JobRegistry(p.registry))
	return err
}

func str(s string) *session.SessionID { id := session.SessionID(s); return &id }

func TestOutputFrames(t *testing.T) {
	chunks := []JobChunk{{At: 0, Text: "aaaa"}, {At: 4, Text: "bb"}, {At: 6, Text: "c"}}
	frames := outputFrames(chunks, 7, true, 4)
	if len(frames) != 2 {
		t.Fatal(frames)
	}
	first, second := frames[0].(OutputFrame), frames[1].(OutputFrame)
	if len(first.Chunks) != 1 || first.Next != 4 || !first.Lossy || len(second.Chunks) != 2 || second.Next != 7 || second.Lossy {
		t.Fatalf("%+v %+v", first, second)
	}
	if frames := outputFrames(nil, 9, true, 4); len(frames) != 1 || frames[0].(OutputFrame).Next != 9 {
		t.Fatal(frames)
	}
}

func TestE2EJobNamespace(t *testing.T) {
	jobs := newFakeRegistry()
	jobs.add(JobView{ID: "bash-1", Kind: "bash", Label: "sleep", Owner: str("s1"), Status: "running", StartedAt: 1})
	jobs.add(JobView{ID: "bash-2", Kind: "bash", Label: "other", Owner: str("s2"), Status: "running", StartedAt: 2})
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: jobsPlugin{jobs}},
		gatewaytest.Step{Plugin: &Plugin{}, Config: map[string]any{"observeFlushMs": 1}},
	)
	mux := h.Dial(t)

	mux.Open("list", "job/list", `{"request":{"sessionId":"s1"}}`)
	if got := mux.Read(); got != `{"type":"item","streamId":"list","value":{"type":"rows","jobs":[{"id":"bash-1","kind":"bash","label":"sleep","owner":"s1","status":"running","startedAt":1,"output":{"total":0,"earliest":0}}]}}` {
		t.Fatal(got)
	}
	jobs.add(JobView{ID: "bash-3", Kind: "bash", Label: "unowned", Status: "running", StartedAt: 3})
	if got := mux.Read(); !strings.Contains(got, `"id":"bash-3"`) || strings.Contains(got, `"bash-2"`) {
		t.Fatal(got)
	}

	mux.Open("follow", "job/follow", `{"request":{"sessionId":"s1","jobId":"bash-1"}}`)
	if got := mux.Read(); got != `{"type":"item","streamId":"follow","value":{"type":"opened","job":{"id":"bash-1","kind":"bash","label":"sleep","owner":"s1","status":"running","startedAt":1,"output":{"total":0,"earliest":0}},"from":0}}` {
		t.Fatal(got)
	}
	jobs.append("bash-1", "hello\n")
	if got := mux.Read(); got != `{"type":"item","streamId":"follow","value":{"type":"output","chunks":[{"at":0,"text":"hello\n","channel":"stdout"}],"next":6}}` {
		t.Fatal(got)
	}
	jobs.settle("bash-1")
	var frames []string
	for len(frames) < 3 {
		frames = append(frames, mux.Read())
	}
	joined := strings.Join(frames, "\n")
	if !strings.Contains(joined, `{"type":"item","streamId":"follow","value":{"type":"status","job":{"id":"bash-1","kind":"bash","label":"sleep","owner":"s1","status":"completed","startedAt":1,"output":{"total":6,"earliest":0}}}}`) ||
		!strings.Contains(joined, `{"type":"end","streamId":"follow"}`) {
		t.Fatal(joined)
	}

	mux.Open("bad", "job/follow", `{"request":{"jobId":"bash-1","from":-1}}`)
	if got := mux.Read(); !strings.Contains(got, `"streamId":"bad"`) || !strings.Contains(got, "invalid observe offset: expected a non-negative safe integer, got -1") {
		t.Fatal(got)
	}

	if status, body := h.Call(t, "job/kill", `{"request":{"sessionId":"s1","jobId":"bash-2"}}`); status != 200 || body != `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":false,"error":{"code":"job/not-found","message":"JobError: job bash-2 belongs to another session","details":{"jobId":"bash-2","sessionId":"s1"}}}}` {
		t.Fatalf("%d %s", status, body)
	}
	if _, body := h.Call(t, "job/kill", `{"request":{"sessionId":"s1","jobId":"bash-3"}}`); body != gatewaytest.Value(`{"outcome":"requested"}`) {
		t.Fatal(body)
	}
}
