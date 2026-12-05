// Port of DSH packages/experimental/timeline/tests/reminders.spec.ts:
// turn-start plan context and stale task-tree reminders through the
// production AgentLoop with a scripted adapter (DSH fixture `Adapter` with
// `steps`, `mainActions`, `ready` and `release`).

package timeline

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	stdtime "time"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// remCall is one scripted tool call.
type remCall struct {
	name string
	args any
}

// remScript reproduces DSH's fixture Adapter main-turn behavior: each Session
// step answers with its scripted action, otherwise `echo` while step < steps,
// and the final request holds until release (or its signal ends).
type remScript struct {
	mu        sync.Mutex
	steps     int
	actions   map[int]func(*llm.GenerateOptions) []remCall
	counts    map[string]int
	ready     chan struct{}
	readyOnce sync.Once
	release   chan struct{}
	relOnce   sync.Once
}

// remNewScript installs a script as the fixture adapter's main step.
func remNewScript(f *timelineFixture, steps int) *remScript {
	s := &remScript{
		steps: steps, actions: map[int]func(*llm.GenerateOptions) []remCall{}, counts: map[string]int{},
		ready: make(chan struct{}), release: make(chan struct{}),
	}
	f.adapter.mu.Lock()
	f.adapter.mainStep = s.step
	f.adapter.mu.Unlock()
	f.t.Cleanup(s.releaseAll)
	return s
}

func (s *remScript) step(options *llm.GenerateOptions) []llm.StreamChunk {
	s.mu.Lock()
	id := options.SessionID
	step := s.counts[id]
	s.counts[id] = step + 1
	action := s.actions[step]
	steps := s.steps
	s.mu.Unlock()
	if action != nil || step < steps {
		calls := []remCall{{name: "echo", args: map[string]any{}}}
		if action != nil {
			calls = action(options)
		}
		chunks := []llm.StreamChunk{}
		for index, call := range calls {
			raw, _ := json.Marshal(call.args)
			chunks = append(chunks, llm.BlockEndChunk(index, llm.ToolCallBlock(
				llm.ToolCallID(id+"-"+itoa(step)+"-"+itoa(index)), call.name, string(raw))))
		}
		return append(chunks, llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil))
	}
	s.readyOnce.Do(func() { close(s.ready) })
	if options.Signal != nil {
		select {
		case <-s.release:
		case <-options.Signal.Done():
		}
	} else {
		<-s.release
	}
	return textChunksOf("Main task finished.")
}

func (s *remScript) set(step int, action func(*llm.GenerateOptions) []remCall) {
	s.mu.Lock()
	s.actions[step] = action
	s.mu.Unlock()
}

func (s *remScript) waitReady(t *testing.T) {
	t.Helper()
	select {
	case <-s.ready:
	case <-stdtime.After(20 * stdtime.Second):
		t.Fatal("the main turn never reached its final request")
	}
}

func (s *remScript) releaseAll() { s.relOnce.Do(func() { close(s.release) }) }

// remMain snapshots the recorded main requests.
func remMain(f *timelineFixture) []*llm.GenerateOptions {
	f.adapter.mu.Lock()
	defer f.adapter.mu.Unlock()
	return append([]*llm.GenerateOptions(nil), f.adapter.main...)
}

// remReminders counts reminder occurrences in a request's messages.
func remReminders(options *llm.GenerateOptions) int {
	count := 0
	for _, message := range options.Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				count += strings.Count(block.Text, "Task progress checkpoint")
			}
		}
	}
	return count
}

// remCheckpoint reports whether the latest runtime context carries the reminder.
func remCheckpoint(options *llm.GenerateOptions) bool {
	for index := len(options.Messages) - 1; index >= 0; index-- {
		message := options.Messages[index]
		if message.Role != llm.RoleUser || message.Source.Kind != "runtime-context" {
			continue
		}
		for _, block := range message.Content {
			if block.Type == llm.BlockText && strings.Contains(block.Text, "Task progress checkpoint") {
				return true
			}
		}
		return false
	}
	return false
}

func remStart(f *timelineFixture) {
	f.t.Helper()
	if err := f.agent.Followup(userTextMessage("Fix session recovery.")); err != nil {
		f.t.Fatal(err)
	}
}

func remWhenIdle(f *timelineFixture) {
	f.t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 20*stdtime.Second)
	defer cancel()
	if err := f.agent.WhenIdle(c); err != nil {
		f.t.Fatalf("whenIdle: %v", err)
	}
}

func remInboxEmpty(f *timelineFixture) {
	f.t.Helper()
	if pending := len(f.agent.Inbox().NextTurn()) + len(f.agent.Inbox().NextStep()); pending != 0 {
		f.t.Fatalf("inbox holds %d messages", pending)
	}
}

func remEvents(f *timelineFixture, kind string) []session.SessionEvent {
	out := []session.SessionEvent{}
	for _, event := range f.agent.Session().Events() {
		if event.Type == kind {
			out = append(out, event)
		}
	}
	return out
}

func remMaintenance(f *timelineFixture) string {
	text, _ := delContext(delAssemble(f, f.agent, nil), "timeline:maintenance")
	return text
}

// TestUnavailableStorageKeepsThatContextStableWithinTheTurn (guidance_test.go)
// ports "reports unavailable persistence and keeps that context stable within
// the turn".

func TestRemindersKeepOneSavedPlanSnapshotPerTurnAndRefreshItOnTheNextTurn(t *testing.T) {
	f := setupTimeline(t, nil)
	script := remNewScript(f, 0)
	delExec(f, f.agent, ToolTree, map[string]any{"action": "start", "title": "Previous release"})
	delExec(f, f.agent, ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "archive", "title": "Archive the previous release"}}})
	delExec(f, f.agent, ToolTree, map[string]any{"action": "start", "title": "Recover the study planner"})
	delExec(f, f.agent, ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "goal", "title": "Release acceptance"},
		map[string]any{"id": "group", "parent": "goal", "title": "Application review"},
		map[string]any{"id": "review", "parent": "group", "title": "Review timer recovery", "status": "paused", "done": []any{1, 4}, "note": "User requested a checkpoint."},
		map[string]any{"id": "permission", "parent": "group", "title": "Verify permissions", "status": "blocked", "note": "Waiting for a test account."},
	}})
	remStart(f)
	script.waitReady(t)
	first := remMain(f)[0]
	captured := requestText(first)
	for _, part := range []string{
		"Current Timeline plan (turn-start state, not a new request)", "Review timer recovery", "Application review",
		"Release acceptance", "Previous release", "groups", "Waiting for a test account.",
	} {
		if !strings.Contains(captured, part) {
			t.Fatalf("captured request is missing %q", part)
		}
	}
	if strings.Contains(captured, "Archive the previous release") {
		t.Fatal("captured request lists another tree's task")
	}
	var review Task
	for _, tree := range f.view().Trees {
		if Ref(tree.ID) == f.view().ActiveTreeID {
			for _, task := range tree.Tasks {
				if task.ID == "review" {
					review = task
				}
			}
		}
	}
	if review.Status != "paused" || review.Done != [2]float64{1, 4} {
		t.Fatalf("review = %#v", review)
	}
	delExec(f, f.agent, ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "review", "status": "active", "note": "The user asked to continue timer recovery."},
	}})
	if first.Signal == nil {
		t.Fatal("The main request must carry its turn signal")
	}
	text, _ := delContext(delAssemble(f, f.agent, first.Signal), "timeline:state")
	if !strings.Contains(text, `"status":"paused","done":[1,4]`) || strings.Contains(text, `"status":"active","done":[1,4]`) ||
		!strings.Contains(text, `"status":"blocked"`) {
		t.Fatalf("same-turn context = %s", text)
	}
	script.releaseAll()
	remWhenIdle(f)
	remStart(f)
	waitFor(t, 20*stdtime.Second, func() bool { return len(remMain(f)) >= 2 })
	remWhenIdle(f)
	contexts := []string{}
	for _, event := range remEvents(f, "user/message") {
		if data := sf.Stringify(event.Data); strings.Contains(data, "Current Timeline plan") {
			contexts = append(contexts, data)
		}
	}
	if len(contexts) != 2 || !strings.Contains(contexts[1], "The user asked to continue timer recovery.") {
		t.Fatalf("plan contexts = %d", len(contexts))
	}
	delDisposePlugin(f)
	if _, ok := delContext(delAssemble(f, f.agent, nil), "timeline:state"); ok {
		t.Fatal("the plan context outlived the plugin")
	}
}

func TestRemindersShowAnEmptySavedPlanAsPending(t *testing.T) {
	f := setupTimeline(t, nil)
	delExec(f, f.agent, ToolTree, map[string]any{"action": "start", "title": "Plan the release"})
	state, _ := delContext(delAssemble(f, f.agent, nil), "timeline:state")
	if !strings.Contains(state, `"title":"Plan the release","status":"pending","tasks":[]`) {
		t.Fatalf("state = %s", state)
	}
}

func TestRemindersAddDiscussionHandlingOnlyWhileAnAnnotationIsOpen(t *testing.T) {
	f := setupTimeline(t, nil)
	contextText := func() string {
		signal, cancel := context.WithCancel(context.Background())
		defer cancel()
		text, _ := delContext(delAssemble(f, f.agent, signal), "timeline:state")
		return text
	}
	delExec(f, f.agent, ToolTree, map[string]any{"action": "start", "title": "Verify recovery"})
	delExec(f, f.agent, ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "check", "title": "Verify saved work"}}})
	if strings.Contains(contextText(), "timeline_reply") {
		t.Fatal("guidance appeared without a discussion")
	}
	tree := string(f.view().ActiveTreeID)
	id := newID("note", "")
	if _, err := f.edit(UserEdit{
		Action: "annotate", SessionID: string(f.agent.Session().ID()), ID: id,
		Target: &AnnotationTarget{Kind: "task", Tree: tree, Task: "check"}, Text: "Explain which recovery cases were checked.",
	}); err != nil {
		t.Fatal(err)
	}
	pending := contextText()
	if !containsAll(pending, "Address open discussions at a safe checkpoint", "Use timeline_read with annotation set to the ID", id) ||
		strings.Contains(pending, "Explain which recovery cases were checked.") {
		t.Fatalf("pending = %s", pending)
	}
	if result := delExec(f, f.agent, ToolReply, map[string]any{"id": id, "text": "Both save and restore cases were checked."}); result.IsError {
		t.Fatal(delResultText(result))
	}
	if after := contextText(); strings.Contains(after, "timeline_reply") || strings.Contains(after, "openAnnotations") {
		t.Fatalf("after reply = %s", after)
	}
}

func TestRemindersCountRepeatedAdmissionForTheSameStepOnce(t *testing.T) {
	f := setupTimeline(t, map[string]any{"reminderIterations": float64(2)})
	dispatch := coreagent.AgentEvents(f.agent.Ctx(), f.agent, nil)
	admit := func(step int) {
		if _, err := coreagent.Waterfall(dispatch, context.Background(), coreagent.EventRequest,
			coreagent.RequestPayload{Turn: 1, Step: step},
			func(context.Context) (llm.LlmCallConfig, error) {
				return llm.LlmCallConfig{Provider: "fixture", Model: "timeline"}, nil
			}); err != nil {
			t.Fatal(err)
		}
	}
	admit(0)
	admit(0)
	if text := remMaintenance(f); text != "" {
		t.Fatalf("after one step = %q", text)
	}
	admit(1)
	if text := remMaintenance(f); !strings.Contains(text, "Task progress checkpoint") {
		t.Fatalf("after two steps = %q", text)
	}
}

func TestRemindersUseLiveSettingsAndRestartTheCountAfterASuccessfulUpdate(t *testing.T) {
	f := setupTimeline(t, map[string]any{"reminderIterations": float64(7)})
	script := remNewScript(f, 8)
	script.set(0, func(*llm.GenerateOptions) []remCall {
		storage := f.storage()
		delSetVolatile(t, storage.config.input.ReminderIterations, float64(3))
		storage.ctx.Emit("loader/volatile-update", []any{[]any{"reminderIterations"}})
		return []remCall{{ToolTree, map[string]any{"action": "start", "title": "Review"}}}
	})
	script.set(3, func(*llm.GenerateOptions) []remCall {
		return []remCall{{ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "work", "title": "Review code", "status": "active"}}}}}
	})
	remStart(f)
	script.waitReady(t)
	main := remMain(f)
	if got := []any{remReminders(main[1]), remReminders(main[2]), remCheckpoint(main[4]), remReminders(main[5]), remReminders(main[6])}; got[0] != 0 || got[1] != 1 || got[2] != false || got[3] != 1 || got[4] != 2 {
		t.Fatalf("reminders = %v", got)
	}
}

func TestRemindersDoNotReopenAResponseWhenSavedWorkIsUnfinished(t *testing.T) {
	for _, status := range []string{"active", "pending", "paused", "blocked"} {
		t.Run(status, func(t *testing.T) {
			f := setupTimeline(t, nil)
			script := remNewScript(f, 0)
			delExec(f, f.agent, ToolTree, map[string]any{"action": "start", "title": "Saved goal"})
			delExec(f, f.agent, ToolTasks, map[string]any{"tasks": []any{
				map[string]any{"id": "work", "title": "Review code", "status": status, "note": "Saved work state."},
			}})
			remStart(f)
			script.waitReady(t)
			script.releaseAll()
			remWhenIdle(f)
			for _, event := range f.agent.Session().Events() {
				if strings.Contains(sf.Stringify(event.Data), "Timeline finish reminder") {
					t.Fatal("a finish reminder was recorded")
				}
			}
			if f.agent.Status() != coreagent.StatusIdle {
				t.Fatalf("status = %v", f.agent.Status())
			}
			if got := f.view().Trees[0].Tasks[0].Status; got != status {
				t.Fatalf("task status = %s", got)
			}
			if count := len(remMain(f)); count != 1 {
				t.Fatalf("main requests = %d", count)
			}
			if count := len(remEvents(f, "assistant/message")); count != 1 {
				t.Fatalf("assistant messages = %d", count)
			}
			remInboxEmpty(f)
		})
	}
}

func TestRemindersKeepOneCheckpointAfter24IterationsUntilAnUpdate(t *testing.T) {
	f := setupTimeline(t, nil)
	script := remNewScript(f, 49)
	script.set(23, func(*llm.GenerateOptions) []remCall { return []remCall{{ToolRead, map[string]any{}}} })
	remStart(f)
	script.waitReady(t)
	main := remMain(f)
	got := []int{remReminders(main[22]), remReminders(main[23]), remReminders(main[24]), remReminders(main[47]), remReminders(main[48])}
	if got[0] != 0 || got[1] != 1 || got[2] != 1 || got[3] != 1 || got[4] != 1 {
		t.Fatalf("reminders = %v", got)
	}
	remInboxEmpty(f)
	if registry := f.storage().agents(); len(registry.List()) != 1 {
		t.Fatalf("agents = %d", len(registry.List()))
	}
}

func TestRemindersClearTheCheckpointAfterAnUpdateAndRemoveTheProviderOnUnload(t *testing.T) {
	f := setupTimeline(t, nil)
	script := remNewScript(f, 47)
	script.set(0, func(*llm.GenerateOptions) []remCall {
		return []remCall{{ToolTree, map[string]any{"action": "start", "title": "Plan"}}}
	})
	script.set(23, func(*llm.GenerateOptions) []remCall {
		return []remCall{{ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "work", "title": "Ongoing work", "status": "active"}}}}}
	})
	remStart(f)
	script.waitReady(t)
	main := remMain(f)
	if got := []bool{remCheckpoint(main[23]), remCheckpoint(main[24]), remCheckpoint(main[46]), remCheckpoint(main[47])}; !got[0] || got[1] || got[2] || !got[3] {
		t.Fatalf("checkpoints = %v", got)
	}
	remInboxEmpty(f)
	delDisposePlugin(f)
	if _, ok := delContext(delAssemble(f, f.agent, nil), "timeline:maintenance"); ok {
		t.Fatal("the maintenance provider outlived the plugin")
	}
}

func TestRemindersDoNotExtendAClosingResponseAtTheThreshold(t *testing.T) {
	f := setupTimeline(t, nil)
	script := remNewScript(f, 23)
	remStart(f)
	script.waitReady(t)
	if !remCheckpoint(remMain(f)[23]) {
		t.Fatal("the threshold request has no checkpoint")
	}
	script.releaseAll()
	remWhenIdle(f)
	if count := len(remMain(f)); count != 24 {
		t.Fatalf("main requests = %d", count)
	}
	remStart(f)
	waitFor(t, 20*stdtime.Second, func() bool { return len(remMain(f)) >= 25 })
	remWhenIdle(f)
	main := remMain(f)
	if len(main) != 25 || remCheckpoint(main[24]) {
		t.Fatalf("main = %d, checkpoint = %v", len(main), remCheckpoint(main[len(main)-1]))
	}
	texts := 0
	for _, event := range remEvents(f, "assistant/message") {
		if strings.Contains(sf.Stringify(event.Data), `"type":"text"`) {
			texts++
		}
	}
	if texts != 2 {
		t.Fatalf("text replies = %d", texts)
	}
	remInboxEmpty(f)
}

func TestRemindersDoNotResetOnFailedUpdatesOrOverlookNewWork(t *testing.T) {
	for _, completed := range []bool{false, true} {
		t.Run(map[bool]string{false: "fresh", true: "completed-older-tree"}[completed], func(t *testing.T) {
			f := setupTimeline(t, nil)
			script := remNewScript(f, 26)
			script.set(23, func(*llm.GenerateOptions) []remCall {
				return []remCall{{ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "missing"}}}}}
			})
			if completed {
				delExec(f, f.agent, ToolTree, map[string]any{"action": "start", "title": "Completed work"})
				delExec(f, f.agent, ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "done", "title": "Finished", "status": "done"}}})
			}
			remStart(f)
			script.waitReady(t)
			if got := remReminders(remMain(f)[24]); got != 1 {
				t.Fatalf("reminders = %d", got)
			}
		})
	}
}
