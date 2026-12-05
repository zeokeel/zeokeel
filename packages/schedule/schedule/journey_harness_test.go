// Fixtures for the Schedule delivery-journey specs (DSH
// packages/schedule/schedule/tests/harness.ts and the specs that mount real
// agents beside it).
//
// DSH's harness replaces `sessionController` and `sessionPersistence` with
// recorded stubs and builds structural Agents over real Sessions. Go service
// keys are typed, so the recorded stubs are the fakeController/fakePersistence
// types in harness_test.go, extended here with per-case overrides, and the
// structural Agent is stubAgent.

package schedule

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
)

// HarnessAgent is the structural Agent fixture of DSH's harness: the Session
// is real, while follow-up and inject entries stay recorded and never drive a
// model.
type HarnessAgent struct {
	mu          sync.Mutex
	id          session.SessionID
	session     *session.Session
	ctx         cordis.Context
	options     *coreagent.AgentOptions
	status      coreagent.AgentStatus
	inbox       coreagent.Inbox
	followups   []llm.Message
	injects     []llm.Message
	whenIdle    func(context.Context) error
	followupErr error
	injectErrs  []error
}

// newStubInbox builds an empty inbox whose lists are removable.
func newStubInbox() *stubInbox {
	return &stubInbox{}
}

// stubInbox is an in-memory Inbox fixture.
type stubInbox struct {
	mu       sync.Mutex
	nextTurn []llm.Message
	nextStep []llm.Message
}

// NextTurn implements Inbox.
func (i *stubInbox) NextTurn() []llm.Message {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]llm.Message{}, i.nextTurn...)
}

// NextStep implements Inbox.
func (i *stubInbox) NextStep() []llm.Message {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]llm.Message{}, i.nextStep...)
}

// Clear implements Inbox.
func (i *stubInbox) Clear() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.nextTurn, i.nextStep = nil, nil
	return nil
}

// Append implements Inbox.
func (i *stubInbox) Append(target coreagent.InboxTarget, message llm.Message) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if target == coreagent.NextStep {
		i.nextStep = append(i.nextStep, message)
	} else {
		i.nextTurn = append(i.nextTurn, message)
	}
	return nil
}

// Prepend implements Inbox.
func (i *stubInbox) Prepend(target coreagent.InboxTarget, message llm.Message) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if target == coreagent.NextStep {
		i.nextStep = append([]llm.Message{message}, i.nextStep...)
	} else {
		i.nextTurn = append([]llm.Message{message}, i.nextTurn...)
	}
	return nil
}

// Replace implements Inbox.
func (i *stubInbox) Replace(messageID llm.MessageID, newMessage llm.Message) (bool, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for index, message := range i.nextStep {
		if message.ID == messageID {
			i.nextStep[index] = newMessage
			return true, nil
		}
	}
	for index, message := range i.nextTurn {
		if message.ID == messageID {
			i.nextTurn[index] = newMessage
			return true, nil
		}
	}
	return false, nil
}

// Remove implements Inbox.
func (i *stubInbox) Remove(messageID llm.MessageID) (bool, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for index, message := range i.nextStep {
		if message.ID == messageID {
			i.nextStep = append(i.nextStep[:index], i.nextStep[index+1:]...)
			return true, nil
		}
	}
	for index, message := range i.nextTurn {
		if message.ID == messageID {
			i.nextTurn = append(i.nextTurn[:index], i.nextTurn[index+1:]...)
			return true, nil
		}
	}
	return false, nil
}

// Splice implements Inbox.
func (i *stubInbox) Splice(target coreagent.InboxTarget, start, deleteCount int, inserted []llm.Message) ([]llm.Message, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	list := &i.nextTurn
	if target == coreagent.NextStep {
		list = &i.nextStep
	}
	if start > len(*list) {
		start = len(*list)
	}
	end := start + deleteCount
	if end > len(*list) {
		end = len(*list)
	}
	removed := append([]llm.Message{}, (*list)[start:end]...)
	next := append([]llm.Message{}, (*list)[:start]...)
	next = append(next, inserted...)
	next = append(next, (*list)[end:]...)
	*list = next
	return removed, nil
}

// setInbox replaces the pending lists (DSH `Object.assign(agent, { inbox })`).
func (i *stubInbox) setLists(nextTurn, nextStep []llm.Message) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.nextTurn, i.nextStep = append([]llm.Message{}, nextTurn...), append([]llm.Message{}, nextStep...)
}

// ID implements coreagent.Agent.
func (a *HarnessAgent) ID() session.SessionID { return a.id }

// Options implements coreagent.Agent.
func (a *HarnessAgent) Options() *coreagent.AgentOptions { return a.options }

// Session implements coreagent.Agent.
func (a *HarnessAgent) Session() *session.Session { return a.session }

// Model implements coreagent.Agent.
func (a *HarnessAgent) Model() coreagent.Model { return unsupportedModel{} }

// Inbox implements coreagent.Agent.
func (a *HarnessAgent) Inbox() coreagent.Inbox {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.inbox
}

// Status implements coreagent.Agent.
func (a *HarnessAgent) Status() coreagent.AgentStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.status
}

// Ctx implements coreagent.Agent.
func (a *HarnessAgent) Ctx() cordis.Context { return a.ctx }

// Cancel implements coreagent.Agent.
func (a *HarnessAgent) Cancel(session.AgentCancelCause, *coreagent.CancelOptions) error { return nil }

// WhenIdle implements coreagent.Agent.
func (a *HarnessAgent) WhenIdle(c context.Context) error {
	a.mu.Lock()
	hook := a.whenIdle
	a.mu.Unlock()
	if hook != nil {
		return hook(c)
	}
	return nil
}

// RunMaintenance implements coreagent.Agent.
func (a *HarnessAgent) RunMaintenance(task func(context.Context) (any, error)) (any, error) {
	return task(context.Background())
}

// Send implements coreagent.Agent.
func (a *HarnessAgent) Send(message llm.Message, target coreagent.InboxTarget, wakeup bool) error {
	return a.Inbox().Append(target, message)
}

// Followup implements coreagent.Agent. The fixture records the message (DSH's
// spy) without enqueuing it: the inbox fixture is the case's own pending list.
func (a *HarnessAgent) Followup(message llm.Message) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.followupErr != nil {
		return a.followupErr
	}
	a.followups = append(a.followups, message)
	return nil
}

// setFollowupError makes every follow-up fail with err (nil restores delivery).
func (a *HarnessAgent) setFollowupError(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.followupErr = err
}

// Inject implements coreagent.Agent.
func (a *HarnessAgent) Inject(message llm.Message) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.injectErrs) > 0 {
		failure := a.injectErrs[0]
		a.injectErrs = a.injectErrs[1:]
		return failure
	}
	a.injects = append(a.injects, message)
	return nil
}

// pushInjectError makes the next injection fail (DSH `inject.mockImplementationOnce`).
func (a *HarnessAgent) pushInjectError(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.injectErrs = append(a.injectErrs, err)
}

// Steer implements coreagent.Agent.
func (a *HarnessAgent) Steer(message llm.Message) error { return nil }

// followupCount reports how many follow-ups the delivery wrote.
func (a *HarnessAgent) followupCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.followups)
}

// followupMessages lists the recorded follow-ups.
func (a *HarnessAgent) followupMessages() []llm.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]llm.Message{}, a.followups...)
}

// injectCount reports how many notices the Agent accepted.
func (a *HarnessAgent) injectCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.injects)
}

// clearNotices forgets the recorded injections.
func (a *HarnessAgent) clearNotices() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.injects = nil
}

// injectMessages lists the recorded injections (change notices).
func (a *HarnessAgent) injectMessages() []llm.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]llm.Message{}, a.injects...)
}

// setStatus replaces the reported lifecycle state.
func (a *HarnessAgent) setStatus(status coreagent.AgentStatus) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status = status
}

// setWhenIdle replaces the idleness observation.
func (a *HarnessAgent) setWhenIdle(hook func(context.Context) error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.whenIdle = hook
}

// setInbox replaces the inbox fixture.
func (a *HarnessAgent) setInbox(inbox coreagent.Inbox) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.inbox = inbox
}

// unsupportedModel is DSH's `unsupportedModel()` placeholder.
type unsupportedModel struct{}

// Current implements coreagent.Model.
func (unsupportedModel) Current() *coreagent.ModelSelection { panic(errors.New("unsupported model")) }

// Select implements coreagent.Model.
func (unsupportedModel) Select(coreagent.ModelSelection) error {
	panic(errors.New("unsupported model"))
}

// agentFor builds an unregistered structural Agent for a test-owned Session
// (DSH `agentFor`).
func agentFor(t *testing.T, ctx cordis.Context, id string, meta *session.SessionHeaderMeta) *HarnessAgent {
	t.Helper()
	store, ok := cordis.Get(ctx, session.Key)
	if !ok || store == nil {
		t.Fatal("session store missing")
	}
	created, err := store.Create(ctx, session.SessionID(id), &session.CreateSessionOptions{Meta: meta})
	if err != nil {
		t.Fatal(err)
	}
	return &HarnessAgent{
		id: session.SessionID(id), session: created, ctx: ctx, options: &coreagent.AgentOptions{},
		status: coreagent.StatusIdle, inbox: newStubInbox(),
	}
}

// storedSessionOf builds the header-only observation of a stored Session (DSH
// `storedSession`).
func storedSessionOf(id string, delegationDepth *int) *sessionpersistence.SessionPersistenceSnapshot {
	createdAt := int64(0)
	return &sessionpersistence.SessionPersistenceSnapshot{
		Header: session.SessionHeader{
			Version: session.SessionFormatVersion, ID: session.SessionID(id), CreatedAt: createdAt,
			DelegationDepth: delegationDepth,
		},
	}
}

// seedTasks stores tasks before the service opens its domain (DSH
// `seedTasks`).
func seedTasks(t *testing.T, ctx cordis.Context, tasks []ScheduleTask) {
	t.Helper()
	facility, ok := cordis.Get(ctx, storagedomain.Key)
	if !ok || facility == nil {
		t.Fatal("storage domain missing")
	}
	domain, err := facility.Open(ScheduleDomain)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = domain.Close() }()
	table, err := domain.Table("tasks")
	if err != nil {
		t.Fatal(err)
	}
	typed := storagedomain.TypedTable[ScheduleTask](table)
	for _, task := range tasks {
		if err := typed.Put(task.Record.ID, task); err != nil {
			t.Fatal(err)
		}
	}
}

// taskTable reads the task table that the running service holds open (DSH
// `taskTable`).
func taskTable(t *testing.T, h *scheduleHarness) storagedomain.Typed[ScheduleTask] {
	t.Helper()
	if h.service == nil || h.service.tasks.KvTable == nil {
		t.Fatal("Schedule domain not initialized")
	}
	return h.service.tasks
}

// taskEntries lists the stored task rows (DSH `[...taskTable(ctx).entries()]`).
func taskEntries(t *testing.T, h *scheduleHarness) []ScheduleTask {
	t.Helper()
	entries, err := taskTable(t, h).Entries()
	if err != nil {
		t.Fatal(err)
	}
	values := make([]ScheduleTask, 0, len(entries))
	for _, entry := range entries {
		value, _ := entry.Value.(ScheduleTask)
		values = append(values, value)
	}
	return values
}

// boundTask builds the stored value of a task targeting one existing Session
// (DSH `boundTask`).
func boundValue(t *testing.T, sessionID string, rule ScheduleRecord) ScheduleTask {
	t.Helper()
	return taskValue(t, rule, ScheduleTarget{Kind: TargetSession, SessionID: sessionID}, nil)
}

// seededTask builds the stored value of a task without delivery history (DSH
// `seededTask`).
func taskValue(t *testing.T, record ScheduleRecord, target ScheduleTarget, fields func(*ScheduleTask)) ScheduleTask {
	t.Helper()
	task := ScheduleTask{
		Record: record, Target: target, Status: StatusActive,
		CreatedAt: seedTime, UpdatedAt: seedTime,
		DeliveryHistory: ScheduleDeliveryHistory{Records: []ScheduleDeliveryRecord{}, EarlierRecordsUnavailable: false, EarlierRecordsPruned: false},
	}
	if target.Kind != TargetNew {
		task.InvolvedSessionIDs = []string{target.SessionID}
	}
	if fields != nil {
		fields(&task)
	}
	return task
}

// seedTime is the creation, change, and prompt-change time of seeded tasks,
// earlier than every test clock (DSH `SEED_TIME`).
const seedTime = "2000-01-01T00:00:00.000Z"

// errNoSessionController is the failure of a Host without the provider.
var errNoSessionController = errors.New("schedule: no Session creation provider")

// gatewayError builds one Remote error carrying a code and details.
func gatewayError(code, message string, details map[string]any) error {
	return gateway.NewRemoteError(code, message, details)
}

// notFoundError is the `session/not-found` refusal of a missing Session.
func notFoundError(id string) *gateway.RemoteError {
	return gateway.NewRemoteError("session/not-found", fmt.Sprintf("missing %s", id), map[string]any{"sessionId": id})
}

// sessioncontrollerResult wraps an agent as a resolution result.
func sessioncontrollerResult(agent coreagent.Agent) sessioncontroller.ApiSessionAgentResult {
	return sessioncontroller.ApiSessionAgentResult{Agent: agent}
}
