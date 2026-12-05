// Port of DSH packages/goal/command-goal/tests/command-goal.spec.ts. The
// attachment cases drive the registered handler with admitted attachment
// blocks directly (the executor's admission store is commands' concern).

package commandgoal

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/goal/goal"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

// followAgent records Followup.
type followAgent struct {
	*agenttest.Stub
	followups []llm.Message
}

func (a *followAgent) Followup(message llm.Message) error {
	a.followups = append(a.followups, message)
	return nil
}

type harness struct {
	t       *testing.T
	root    cordis.Context
	agent   *followAgent
	session *session.Session
	goals   *goal.GoalService
	runtime *commands.CommandRuntime
	fiber   *cordis.Fiber
}

var counter int

func newHarness(t *testing.T) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	must(root.Plugin(session.Plugin{}, nil))
	must(root.Plugin(sessionprojection.Plugin{}, nil))
	must(root.Plugin(&commands.Plugin{}, nil))
	must(root.Plugin(&coreagent.Plugin{}, nil))
	must(root.Plugin(&goal.Plugin{}, nil))
	h := &harness{t: t, root: root, fiber: must(root.Plugin(&Plugin{}, nil))}
	if h.fiber.State() != cordis.Active {
		t.Fatal(h.fiber.Error())
	}
	sessions, _ := root.Get(session.Key)
	counter++
	h.session = must(sessions.Create(root, session.SessionID("command-goal-"+string(rune('a'+counter))), nil))
	h.agent = &followAgent{Stub: agenttest.WithSession(root, h.session)}
	agents, _ := root.Get(coreagent.Key)
	must(agents.Register(root, h.agent))
	h.goals, _ = root.Get(goal.Key)
	h.runtime, _ = root.Get(commands.Key)
	return h
}

func (h *harness) run(suffix string) commands.CommandResult {
	return must(h.runtime.Execute(context.Background(), h.agent, "/goal"+suffix, nil)).Result
}

func (h *harness) current() *goal.GoalView { return must(h.goals.Get(h.agent)) }

// domainEvents is the log without executor-owned command bookkeeping.
func (h *harness) domainEvents() []string {
	var out []string
	for _, event := range h.session.SnapshotEvents(0, -1) {
		if event.Type != "command/run" && event.Type != "command/done" {
			out = append(out, event.Type)
		}
	}
	return out
}

func text(r commands.CommandResult) string {
	if r.Text == nil {
		return r.Kind
	}
	return *r.Text
}

func expect(t *testing.T, r commands.CommandResult, kind, fragment string) {
	t.Helper()
	if r.Kind != kind || !strings.Contains(text(r), fragment) {
		t.Fatalf("%s %q, want %s containing %q", r.Kind, text(r), kind, fragment)
	}
}

func TestRegistersOneGlobalCommandAndDisposesIt(t *testing.T) {
	h := newHarness(t)
	want := commands.CommandDescriptor{
		DefinitionID: "@deepseek-ai/dsh-command-goal", Name: "goal", Description: "Set or view the goal for a long-running task",
		Input: &commands.CommandInputDescriptor{Hint: "[<objective>|clear|edit <objective>|pause|resume]", Attachments: true},
	}
	found := false
	for _, descriptor := range h.runtime.List(h.agent) {
		found = found || reflect.DeepEqual(descriptor, want)
	}
	if !found {
		t.Fatal(h.runtime.List(h.agent))
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.runtime.Find(h.agent, "goal"); ok {
		t.Fatal("command survives dispose")
	}
}

func TestShowsEmptyStatus(t *testing.T) {
	h := newHarness(t)
	if got := h.run(""); got.Kind != "success" || text(got) != "No goal is currently set.\nUsage: /goal [<objective>|clear|edit <objective>|pause|resume]" {
		t.Fatal(text(got))
	}
	if len(h.domainEvents()) != 0 {
		t.Fatal(h.domainEvents())
	}
}

func TestCreatesTrimmedObjectiveAndRefusesReplacement(t *testing.T) {
	h := newHarness(t)
	created := h.run("\n  finish the release  ")
	for _, fragment := range []string{"Goal created\nStatus: active", "Objective: finish the release", "Rounds: 0/256", "Activation: armed"} {
		expect(t, created, "success", fragment)
	}
	if h.current().Objective != "finish the release" || !reflect.DeepEqual(h.domainEvents(), []string{"goal/change"}) {
		t.Fatal(h.domainEvents())
	}
	refused := h.run(" replacement")
	if refused.Kind != "error" || text(refused) != "A goal is already active. Use /goal edit <objective> to change it or /goal clear before replacing it." {
		t.Fatal(text(refused))
	}
	if len(h.domainEvents()) != 1 {
		t.Fatal(h.domainEvents())
	}
}

func TestOnlyExactControlWords(t *testing.T) {
	h := newHarness(t)
	h.run(" pause everything only after verification")
	if h.current().Objective != "pause everything only after verification" {
		t.Fatal(h.current())
	}
}

func TestEdits(t *testing.T) {
	empty := newHarness(t)
	expect(t, empty.run(" edit"), "error", "requires a replacement objective")
	expect(t, empty.run(" edit replacement"), "error", "/goal edit requires one")

	h := newHarness(t)
	h.run(" first")
	first := h.current()
	expect(t, h.run(" EDIT\n  second  "), "success", "Goal updated")
	if got := h.current(); got.ID != first.ID || got.Objective != "second" || got.Revision != 2 {
		t.Fatal(got)
	}
	must(h.goals.Complete(h.agent, h.current().Ref()))
	expect(t, h.run(" edit third"), "success", "Goal created")
	if got := h.current(); got.Objective != "third" || got.Revision != 1 || got.ID == first.ID {
		t.Fatal(got)
	}
}

func TestMissingStateResults(t *testing.T) {
	h := newHarness(t)
	expect(t, h.run(" pause"), "error", "/goal pause requires one")
	expect(t, h.run(" resume"), "error", "/goal resume requires one")
	if got := h.run(" clear"); got.Kind != "success" || text(got) != "No goal to clear." {
		t.Fatal(text(got))
	}
}

func TestPauseResumeClearAndRejections(t *testing.T) {
	h := newHarness(t)
	h.run(" work")
	if got := h.run(" RESUME"); got.Kind != "error" || text(got) != "The goal command is not valid for the current state. Run /goal to view available commands." {
		t.Fatal(text(got))
	}
	expect(t, h.run(" PAUSE"), "success", "Goal paused")
	if got := h.current(); got.Phase != goal.PhasePaused || got.Activation != goal.Disarmed {
		t.Fatal(got)
	}
	expect(t, h.run(" resume"), "success", "Goal resumed")
	if got := h.current(); got.Phase != goal.PhaseActive || got.Activation != goal.Armed {
		t.Fatal(got)
	}
	if got := h.run(" clear"); text(got) != "Goal cleared." || h.current() != nil {
		t.Fatal(text(got))
	}
}

func TestShowsEveryPhase(t *testing.T) {
	h := newHarness(t)
	rounds := int64(1)
	must(h.goals.Create(h.agent, goal.CreateGoalRequest{Objective: "state matrix", MaxGoalRounds: &rounds}))
	must(h.goals.Disarm(h.agent))
	expect(t, h.run(""), "success", "Status: active\nObjective: state matrix\nRounds: 0/1\nActivation: disarmed")
	expect(t, h.run(""), "success", "/goal resume")
	view := must(h.goals.Resume(h.agent, h.current().Ref()))
	view = must(h.goals.Pause(h.agent, view.Ref()))
	expect(t, h.run(""), "success", "Status: paused")
	view = must(h.goals.Resume(h.agent, view.Ref()))
	view = must(h.goals.Block(h.agent, view.Ref(), goal.GoalBlockReason{Code: "upstream-unavailable", Message: "Provider unavailable"}))
	blocked := h.run("")
	expect(t, blocked, "success", "Status: blocked")
	expect(t, blocked, "success", "Blocker: upstream-unavailable: Provider unavailable")
	view = must(h.goals.Resume(h.agent, view.Ref()))
	must(h.goals.Complete(h.agent, view.Ref()))
	complete := h.run("")
	expect(t, complete, "success", "Status: complete")
	expect(t, complete, "success", "Commands: /goal <objective>, /goal clear")
}

// failingGet makes the next Get fail (DSH `vi.spyOn(goals, 'get')`).
type failingGet struct {
	*goal.GoalService
	err error
}

func (f failingGet) Get(coreagent.Agent) (*goal.GoalView, error) { return nil, f.err }

func TestUnexpectedAndCorruptFailuresEscape(t *testing.T) {
	h := newHarness(t)
	invocation := commands.CommandInvocation{Agent: h.agent}
	unexpected := errors.New("unexpected failure")
	if _, err := executeGoalCommand(failingGet{h.goals, unexpected}, invocation); err != unexpected {
		t.Fatal(err)
	}
	corrupt := goal.NewGoalError("goal replay failed at session event 3: invalid goal stream", goal.GOAL_STATE_CORRUPT)
	if _, err := executeGoalCommand(failingGet{h.goals, corrupt}, invocation); err != error(corrupt) {
		t.Fatal(err)
	}
}

func (h *harness) invoke(raw string, attachments []llm.ContentBlock) commands.CommandResult {
	return must(executeGoalCommand(h.goals, commands.CommandInvocation{Agent: h.agent, RawInput: raw, Attachments: attachments}))
}

func attachments() []llm.ContentBlock {
	name := "notes.txt"
	return []llm.ContentBlock{
		llm.ImageBlock(llm.ImageAttachmentRef{AttachmentID: "att-1", MediaType: "image/png", Bytes: 3, Width: 1, Height: 1}),
		llm.FileBlock(llm.FileAttachmentRef{AttachmentID: "file-notes", Bytes: 5, Name: name}),
	}
}

func TestAttachmentsFollowObjective(t *testing.T) {
	h := newHarness(t)
	expect(t, h.invoke(" rebuild the cathedral", attachments()), "success", "Goal created")
	if len(h.agent.followups) != 1 {
		t.Fatal(h.agent.followups)
	}
	message := h.agent.followups[0]
	var kinds []string
	for _, block := range message.Content {
		kinds = append(kinds, block.Type)
	}
	if message.Source.Kind != "user" || !reflect.DeepEqual(kinds, []string{"image", "file", "text"}) ||
		message.Content[2].Text != "Reference attachments for the goal objective." {
		t.Fatal(message)
	}

	edit := newHarness(t)
	must(edit.goals.Create(edit.agent, goal.CreateGoalRequest{Objective: "initial objective"}))
	expect(t, edit.invoke(" edit refined objective", attachments()), "success", "Goal updated")
	if len(edit.agent.followups) != 1 {
		t.Fatal(edit.agent.followups)
	}
}

func TestAttachmentsRejectedOnControls(t *testing.T) {
	h := newHarness(t)
	must(h.goals.Create(h.agent, goal.CreateGoalRequest{Objective: "active objective"}))
	for _, suffix := range []string{" pause", "", " clear"} {
		if got := h.invoke(suffix, attachments()[:1]); got.Kind != "error" || text(got) != "Attachments only accompany a goal objective: /goal <objective> or /goal edit <objective>." {
			t.Fatal(text(got))
		}
	}
	expect(t, h.invoke(" replacement objective", attachments()), "error", "already active")
	if len(h.agent.followups) != 0 || h.current().Phase != goal.PhaseActive {
		t.Fatal(h.agent.followups)
	}
}
