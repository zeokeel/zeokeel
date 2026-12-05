// Port of DSH packages/llm/llm-deepseek-account/tests/account-tasks.spec.ts.

package llmdeepseekaccount

import (
	"reflect"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

type agentList struct{ agents []agent.Agent }

func (l *agentList) List() []agent.Agent { return l.agents }

type reporterStub struct {
	mu      sync.Mutex
	reports map[int]func() bool
	next    int
}

func (r *reporterStub) RegisterRunningTaskReport(report func() bool) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.reports == nil {
		r.reports = map[int]func() bool{}
	}
	id := r.next
	r.next++
	r.reports[id] = report
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.reports, id)
	}
}

func (r *reporterStub) results() []bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []bool{}
	for _, report := range r.reports {
		out = append(out, report())
	}
	return out
}

// task builds a stub Agent whose latest logged request used provider ("" =
// none logged).
func task(t *testing.T, ctx cordis.Context, id string, status agent.AgentStatus, provider string) *agenttest.Stub {
	t.Helper()
	stub := agenttest.New(ctx, id, "")
	stub.SetStatus(status)
	if provider != "" {
		if _, err := stub.Session().Append(session.EventRequestContext, session.RequestContext{Provider: provider, Model: "m"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	return stub
}

type pluginFunc func(ctx cordis.Context) error

func (pluginFunc) Name() string                                        { return "owner" }
func (f pluginFunc) Activate(ctx cordis.Context, _ cordis.Value) error { return f(ctx) }

func TestCancelsRunningAccountTasksAndDetachesWithOwner(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	account := task(t, ctx, "account", agent.StatusRunning, Provider)
	other := task(t, ctx, "other", agent.StatusRunning, "deepseek-official")
	idle := task(t, ctx, "idle", agent.StatusIdle, Provider)
	unbound := task(t, ctx, "unbound", agent.StatusRunning, "")
	if _, err := ctx.Provide(agentsKey, AgentLister(&agentList{agents: []agent.Agent{account, other, idle, unbound}})); err != nil {
		t.Fatal(err)
	}
	reports := &reporterStub{}
	if _, err := ctx.Provide(reporterKey, RunningTaskReporter(reports)); err != nil {
		t.Fatal(err)
	}
	owner, err := ctx.Plugin(pluginFunc(func(scope cordis.Context) error { return InstallAccountTaskCancellation(scope, Provider) }), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx.WhenIdle()
	if got := reports.results(); !reflect.DeepEqual(got, []bool{true}) {
		t.Fatal(got)
	}
	account.SetStatus(agent.StatusIdle)
	if got := reports.results(); !reflect.DeepEqual(got, []bool{false}) {
		t.Fatal(got)
	}
	account.SetStatus(agent.StatusRunning)
	ctx.Emit(deepseekaccount.EventSignedOut)
	want := []agenttest.CancelCall{{Cause: session.AgentCancelCause{Kind: "hook", Reason: "deepseek-account/signed-out"}, Options: &agent.CancelOptions{KeepInbox: true}}}
	if got := account.Cancels(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if len(other.Cancels()) != 0 || len(idle.Cancels()) != 0 || len(unbound.Cancels()) != 0 {
		t.Fatal("cancelled a task of another route or state")
	}
	notices := 0
	var mu sync.Mutex
	if _, err := ctx.On(deepseekaccount.EventModelSignInRequired, func([]cordis.Value) cordis.EventResult {
		mu.Lock()
		notices++
		mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return notices }
	report := func(err error) {
		agent.EmitAgentEvent(ctx, account, agent.EventError, agent.ErrorPayload{Error: err})
	}
	report(errString("offline"))
	report(llm.LlmErrorFromFailure(llm.LlmFailure{Message: "API key invalid", Code: "INVALID_API_KEY"}, nil))
	if count() != 0 {
		t.Fatal(count())
	}
	report(llm.NewLlmError("Sign in required", "ACCOUNT_SIGN_IN_REQUIRED", nil))
	if count() != 1 {
		t.Fatal(count())
	}
	if err := owner.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := reports.results(); len(got) != 0 {
		t.Fatal(got)
	}
	report(llm.NewLlmError("Sign in required", "ACCOUNT_SIGN_IN_REQUIRED", nil))
	if count() != 1 {
		t.Fatal(count())
	}
	ctx.Emit(deepseekaccount.EventSignedOut)
	if len(account.Cancels()) != 1 {
		t.Fatal(account.Cancels())
	}
}

type errString string

func (e errString) Error() string { return string(e) }
