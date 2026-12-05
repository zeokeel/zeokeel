// Port of DSH packages/experimental/timeline/tests/feedback.spec.ts:
// user-owned Timeline feedback (notes, replies, priorities, P0 notices).

package timeline

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	stdtime "time"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// fbBase is the DSH `base` edit identity of the feedback cases.
type fbBase struct {
	sessionID string
	tree      string
	task      string
}

// fbSetup starts the shared plan of the feedback cases.
func fbSetup(f *timelineFixture) fbBase {
	f.t.Helper()
	f.mustTool(ToolTree, map[string]any{"action": "start", "title": "Review recovery"})
	f.mustTool(ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "group", "title": "Review"},
		map[string]any{"id": "leaf", "parent": "group", "title": "Check restart", "status": "active", "done": []any{1, 4}},
		map[string]any{"id": "waiting", "parent": "group", "title": "Check permissions", "status": "blocked", "note": "Needs access."},
	}})
	tree := string(f.view().ActiveTreeID)
	if tree == "" {
		f.t.Fatal("Missing plan")
	}
	return fbBase{sessionID: string(f.agent.Session().ID()), tree: tree, task: "leaf"}
}

// fbPriority is one owner priority edit; priority "" clears it.
func fbPriority(f *timelineFixture, base fbBase, task, priority string) {
	f.t.Helper()
	if task == "" {
		task = base.task
	}
	if _, err := f.edit(UserEdit{
		Action: "priority", SessionID: base.sessionID, Tree: base.tree, Task: task, Priority: Some(Ref(priority)),
	}); err != nil {
		f.t.Fatalf("priority %q: %v", priority, err)
	}
}

// fbAnnotate is one task note edit.
func fbAnnotate(base fbBase, text string) UserEdit {
	return UserEdit{
		Action: "annotate", SessionID: base.sessionID, ID: randomUUID(),
		Target: &AnnotationTarget{Kind: "task", Tree: base.tree, Task: base.task}, Text: text,
	}
}

// fbNotices lists pending P0 notices in the next-step inbox.
func fbNotices(f *timelineFixture) []llm.Message {
	notices := []llm.Message{}
	for _, message := range f.agent.Inbox().NextStep() {
		if message.Source.Kind == SourcePriority {
			notices = append(notices, message)
		}
	}
	return notices
}

// fbNextStepText is the joined text of every next-step message.
func fbNextStepText(f *timelineFixture) string {
	text := ""
	for _, message := range f.agent.Inbox().NextStep() {
		for _, block := range message.Content {
			text += block.Text + "\n"
		}
	}
	return text
}

const fbUrgentText = `"priority":"P0"`

func TestFeedbackAcknowledgesASavedNoteRetryAfterItsTaskRetires(t *testing.T) {
	f := setupTimeline(t, nil)
	base := fbSetup(f)
	request := fbAnnotate(base, "Explain why this check was replaced.")
	if _, err := f.edit(request); err != nil {
		t.Fatal(err)
	}
	saved := ctlJSON(t, f.view().Annotations)
	ctlUpdate(f, map[string]any{"id": "leaf", "status": "retired", "note": "Replaced by a broader restart check."})
	result, err := f.edit(request)
	if err != nil {
		t.Fatal(err)
	}
	annotated, ok := result.(*AnnotateResult)
	if !ok || annotated.Action != "annotate" {
		t.Fatalf("result = %#v", result)
	}
	if context, ok := annotated.Context.(TaskContext); !ok || context.Status != "retired" {
		t.Fatalf("context = %#v", annotated.Context)
	}
	fresh := request
	fresh.ID = randomUUID()
	if _, err := f.edit(fresh); err == nil || !strings.Contains(err.Error(), "Unknown available Timeline task") {
		t.Fatalf("new note = %v", err)
	}
	if ctlJSON(t, f.view().Annotations) != saved {
		t.Fatal("annotations changed")
	}
}

func TestFeedbackPreservesUserPrioritiesAndImmutableNotePairs(t *testing.T) {
	f := setupTimeline(t, nil)
	base := fbSetup(f)
	request := fbAnnotate(base, "Explain what remains after restart.")
	var wait sync.WaitGroup
	failures := make([]error, 3)
	for index, run := range []func() error{
		func() error { _, err := f.edit(request); return err },
		func() error {
			_, err := f.edit(UserEdit{Action: "priority", SessionID: base.sessionID, Tree: base.tree, Task: "leaf", Priority: Some(Ref("P0"))})
			return err
		},
		func() error {
			_, err := f.tool(ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "leaf", "done": []any{2, 4}, "note": "Half of the checks passed."}}})
			return err
		},
	} {
		wait.Add(1)
		go func() {
			defer wait.Done()
			failures[index] = run()
		}()
	}
	wait.Wait()
	for index, err := range failures {
		if err != nil {
			t.Fatalf("concurrent edit %d: %v", index, err)
		}
	}
	tasks := f.view().Trees[0].Tasks
	if leaf := tasks[taskIndex(tasks, "leaf")]; leaf.Priority != "P0" || leaf.Done != [2]float64{2, 4} {
		t.Fatalf("leaf = %#v", leaf)
	}
	if len(f.view().Annotations) != 1 {
		t.Fatalf("annotations = %d", len(f.view().Annotations))
	}
	saved := ctlJSON(t, f.view().Annotations)
	if _, err := f.edit(request); err != nil {
		t.Fatal(err)
	}
	if ctlJSON(t, f.view().Annotations) != saved {
		t.Fatal("a retried note changed the saved note")
	}
	changed := request
	changed.Text = "Replacement text"
	if _, err := f.edit(changed); err == nil || !strings.Contains(err.Error(), "identity") {
		t.Fatalf("changed note = %v", err)
	}
	for _, patch := range []map[string]any{{"id": "leaf", "priority": "P3"}, {"id": "leaf", "annotations": []any{}}} {
		if _, err := f.tool(ToolTasks, map[string]any{"tasks": []any{patch}}); err == nil {
			t.Fatalf("patch %v was accepted", patch)
		}
	}
	if _, err := f.tool(ToolReply, map[string]any{"id": randomUUID(), "text": "Invented reply"}); err == nil {
		t.Fatal("an invented reply was accepted")
	}
	f.mustTool(ToolReply, map[string]any{"id": request.ID, "text": "Two restart checks remain."})
	paired := f.view().Annotations[0]
	if paired.Text != request.Text || paired.Reply == nil || paired.Reply.Text != "Two restart checks remain." {
		t.Fatalf("paired = %#v", paired)
	}
	f.tool(ToolReply, map[string]any{"id": request.ID, "text": "Two restart checks remain."})
	if ctlJSON(t, f.view().Annotations[0]) != ctlJSON(t, paired) {
		t.Fatal("a repeated reply changed the pair")
	}
	if _, err := f.tool(ToolReply, map[string]any{"id": request.ID, "text": "Changed reply"}); err == nil {
		t.Fatal("a changed reply was accepted")
	}
	if text := ctlJSON(t, f.mustTool(ToolRead, map[string]any{"task": "leaf"})); !strings.Contains(text, "Two restart checks remain.") {
		t.Fatalf("read = %s", text)
	}
	savedView := ctlJSON(t, f.view())
	ctlReload(f)
	if ctlJSON(t, f.view()) != savedView {
		t.Fatalf("reloaded view = %s\nwant %s", ctlJSON(t, f.view()), savedView)
	}
}

func TestFeedbackLinksReportDiscussionToHistoricalContentAndRetainsDraftsAfterFailedWrites(t *testing.T) {
	f := setupTimeline(t, nil)
	base := fbSetup(f)
	report := IntervalReport{
		ID: "history", Level: 0, Start: 1000, End: 61000, Policy: "[60000,5,3]", Children: []string{},
		Source: "model", ToolCount: 1, Covered: 1, ContextSeq: 1,
		Summary: Summary{Progress: []string{"Restart checks passed."}, Uncertainties: []string{}, UserActions: []string{}},
	}
	if err := f.storage().Append(f.agent.Session(), RecordReport, func(*TimelineState) (any, error) {
		return ReportRecord{Version: 1, SessionID: base.sessionID, Report: report}, nil
	}); err != nil {
		t.Fatal(err)
	}
	request := UserEdit{
		Action: "annotate", SessionID: base.sessionID, ID: randomUUID(),
		Target: &AnnotationTarget{Kind: "report", Report: report.ID}, Text: "Which checks were still missing at that time?",
	}
	storage := f.storage()
	storage.flushHook = func(*session.Session) (bool, error) {
		storage.flushHook = nil
		return false, errors.New("Write failed")
	}
	if _, err := f.edit(request); err == nil || !strings.Contains(err.Error(), "Write failed") {
		t.Fatalf("failed write = %v", err)
	}
	if len(f.view().Annotations) != 0 {
		t.Fatal("a failed write saved the note")
	}
	ctlReload(f)
	result, err := f.edit(request)
	if err != nil {
		t.Fatal(err)
	}
	annotated := result.(*AnnotateResult)
	context, ok := annotated.Context.(ReportContext)
	if !ok || annotated.Action != "annotate" || context.Report != "history" || context.Start != isoString(1000) ||
		context.End != isoString(61000) || ctlJSON(t, context.Summary) != ctlJSON(t, report.Summary) {
		t.Fatalf("result = %#v", annotated)
	}
	f.mustTool(ToolReply, map[string]any{"id": request.ID, "text": "The permission checks still needed a test account."})
	if text := ctlJSON(t, f.mustTool(ToolRead, map[string]any{"report": "history"})); !strings.Contains(text, "permission checks") {
		t.Fatalf("read = %s", text)
	}
	if ctlJSON(t, f.view().Reports) != ctlJSON(t, []IntervalReport{report}) {
		t.Fatalf("reports = %s", ctlJSON(t, f.view().Reports))
	}
	if _, err := f.tool(ToolRead, map[string]any{"annotation": request.ID, "task": "leaf"}); err == nil {
		t.Fatal("mixed read was accepted")
	}
	f.mustTool(ToolRead, map[string]any{"annotation": request.ID})
}

// DSH also makes the first `agent.inject` throw (vi.spyOn) and checks the turn
// keeps running; the Go Agent interface has no spy seam, so this port keeps
// the expiry half: a notice whose turn ended is not admitted.
func TestFeedbackDoesNotSendAnExpiredPriorityNotice(t *testing.T) {
	f, clock, _ := reportFixture(t, nil)
	base := fbSetup(f)
	f.startTurn()
	fbPriority(f, base, "", "P0")
	clock.AdvanceTo(clock.Now() + priorityDebounceMs)
	if len(fbNotices(f)) != 1 || f.agent.Status() != coreagent.StatusRunning {
		t.Fatalf("notices = %d, status = %v", len(fbNotices(f)), f.agent.Status())
	}
	fbPriority(f, base, "", "")
	closeRelease(f.adapter)
	waitCtx, cancel := context.WithTimeout(context.Background(), 5*stdtime.Second)
	defer cancel()
	if err := f.agent.WhenIdle(waitCtx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*stdtime.Second, func() bool { return f.agent.Status() == coreagent.StatusIdle })
	clock.AdvanceTo(clock.Now() + priorityDebounceMs)
	if len(fbNotices(f)) != 0 {
		t.Fatalf("an expired notice was admitted: %d", len(fbNotices(f)))
	}
	for _, message := range f.agent.Inbox().NextTurn() {
		if message.Source.Kind == SourcePriority {
			t.Fatal("an expired notice opened a turn")
		}
	}
}

func TestFeedbackInheritsPriorityAndCoalescesOnlyP0NoticesForRunningWork(t *testing.T) {
	f, clock, _ := reportFixture(t, nil)
	base := fbSetup(f)
	fbPriority(f, base, "group", "P1")
	if prioritiesOf(f.view().Trees[0].Tasks)["leaf"] != "P1" {
		t.Fatal("leaf does not inherit P1")
	}
	if len(f.agent.Inbox().NextStep()) != 0 {
		t.Fatal("an idle agent received a notice")
	}
	f.startTurn()
	fbPriority(f, base, "", "P2")
	clock.AdvanceTo(clock.Now() + 1000)
	if len(fbNotices(f)) != 0 {
		t.Fatal("a non-urgent change sent a notice")
	}
	for _, priority := range []string{"P0", "", "P0"} {
		fbPriority(f, base, "", priority)
	}
	// DSH advances 749 ms; the manual clock follows real time, so a small
	// margin keeps this check below the 750 ms debounce.
	clock.AdvanceTo(clock.Now() + 700)
	if len(fbNotices(f)) != 0 {
		t.Fatal("the notice was not debounced")
	}
	clock.AdvanceTo(clock.Now() + 100)
	if len(fbNotices(f)) != 1 {
		t.Fatalf("notices = %d", len(fbNotices(f)))
	}
	fbPriority(f, base, "", "")
	clock.AdvanceTo(clock.Now() + priorityDebounceMs)
	if len(fbNotices(f)) != 1 {
		t.Fatalf("notices = %d", len(fbNotices(f)))
	}
	if strings.Contains(fbNextStepText(f), fbUrgentText) {
		t.Fatal("the replacement notice still lists P0 work")
	}
	fbPriority(f, base, "group", "P0")
	clock.AdvanceTo(clock.Now() + priorityDebounceMs)
	if !strings.Contains(fbNextStepText(f), fbUrgentText) {
		t.Fatalf("next step = %s", fbNextStepText(f))
	}
	fbPriority(f, base, "", "P3")
	clock.AdvanceTo(clock.Now() + priorityDebounceMs)
	if strings.Contains(fbNextStepText(f), fbUrgentText) {
		t.Fatal("an overridden P0 is still listed")
	}
	tasks := f.view().Trees[0].Tasks
	if tasks[taskIndex(tasks, "leaf")].Done != [2]float64{1, 4} {
		t.Fatal("priority changed completion")
	}
	ctlUnload(f)
	if len(fbNotices(f)) != 0 {
		t.Fatal("unloading kept a pending notice")
	}
}

// DSH provides a fake `settings` service whose locale preference is `ja`; the
// Go settings service is a concrete type, so this port sets the same app
// language through the owner Client's `locale` report (the next source the
// live language reads).
func TestFeedbackSummarizesAP0NoticeInTheAppLanguageWhenFollowingTheChat(t *testing.T) {
	f, clock, _ := reportFixture(t, map[string]any{"language": "chat"})
	base := fbSetup(f)
	f.storage().setBrowserLanguage("ja")
	f.startTurn()
	fbPriority(f, base, "", "P0")
	clock.AdvanceTo(clock.Now() + priorityDebounceMs)
	notices := fbNotices(f)
	if len(notices) != 1 {
		t.Fatalf("notices = %d", len(notices))
	}
	if raw := string(notices[0].Source.Raw); !strings.Contains(raw, ctlJSON(t, languageText["ja"].Priority)) {
		t.Fatalf("source = %s", raw)
	}
}
