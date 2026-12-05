// Port of DSH packages/experimental/timeline/tests/tools.spec.ts ("agent
// tools in the production loop"): every case dispatches through the real
// tool pipeline (DSH tests/execute-tool.ts) or a real model turn.

package timeline

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// tl2Exec dispatches one call through the full tool pipeline; agent nil is a
// standalone call and id "" assigns a fresh call id.
func tl2Exec(f *timelineFixture, agent coreagent.Agent, name string, args any, id string) tools.ToolExecutionResult {
	f.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		f.t.Fatal(err)
	}
	if id == "" {
		id = "tl2-" + itoa(int(f.sequence.Add(1)))
	}
	batch, err := f.tools.Execute(tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{llm.ToolCallBlock(llm.ToolCallID(id), name, string(raw))},
		Signal: context.Background(), Agent: agent,
	})
	if err != nil {
		f.t.Fatalf("execute %s: %v", name, err)
	}
	if len(batch.Results) == 0 {
		f.t.Fatal("Missing fixture tool result")
	}
	return batch.Results[0].Result
}

// tl2Call runs one tool as the caller Agent.
func tl2Call(f *timelineFixture, name string, args any) tools.ToolExecutionResult {
	f.t.Helper()
	return tl2Exec(f, f.agent, name, args, "")
}

// tl2Content is the JSON text of a result's content blocks.
func tl2Content(t *testing.T, result tools.ToolExecutionResult) string {
	t.Helper()
	raw, err := json.Marshal(result.Content)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// tl2JSON parses a result's text block as JSON.
func tl2JSON(t *testing.T, result tools.ToolExecutionResult) map[string]any {
	t.Helper()
	if result.IsError {
		t.Fatalf("unexpected failure: %s", delResultText(result))
	}
	out := map[string]any{}
	if err := json.Unmarshal([]byte(delResultText(result)), &out); err != nil {
		t.Fatalf("result text %q: %v", delResultText(result), err)
	}
	return out
}

// tl2Receipt reads the `{ timeline: receipt | null }` presentation meta.
func tl2Receipt(t *testing.T, result tools.ToolExecutionResult) *TaskReceipt {
	t.Helper()
	var meta struct {
		Timeline *TaskReceipt `json:"timeline"`
	}
	if err := json.Unmarshal(result.Meta, &meta); err != nil {
		t.Fatalf("meta %s: %v", result.Meta, err)
	}
	return meta.Timeline
}

// tl2Refresh emits the loader's live-setting notification.
func tl2Refresh(f *timelineFixture) { f.storage().ctx.Emit("loader/volatile-update") }

// tl2Schema projects one visible tool's model schema.
func tl2Schemas(t *testing.T, f *timelineFixture, agent coreagent.Agent) []llm.ToolSchema {
	t.Helper()
	all, err := f.tools.GetAll(agent)
	if err != nil {
		t.Fatal(err)
	}
	out := []llm.ToolSchema{}
	for _, definition := range all {
		schema, err := tools.ProjectToolSchema(definition, true)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, schema)
	}
	return out
}

func tl2Find(schemas []llm.ToolSchema, name string) *llm.ToolSchema {
	for index := range schemas {
		if schemas[index].Name == name {
			return &schemas[index]
		}
	}
	return nil
}

func tl2Annotate(t *testing.T, f *timelineFixture, id string, target AnnotationTarget) {
	t.Helper()
	if _, err := f.edit(UserEdit{Action: "annotate", SessionID: string(f.agent.Session().ID()), ID: id, Target: &target, Text: "What remains?"}); err != nil {
		t.Fatal(err)
	}
}

// tl2ToolResults reads the tool/result messages recorded for the caller Session.
func tl2ToolResults(t *testing.T, f *timelineFixture) []map[string]any {
	t.Helper()
	out := []map[string]any{}
	for _, event := range remEvents(f, "tool/result") {
		raw, err := json.Marshal(event.Data)
		if err != nil {
			t.Fatal(err)
		}
		var data struct {
			Message map[string]any `json:"message"`
		}
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatal(err)
		}
		out = append(out, data.Message)
	}
	return out
}

func tl2MessageText(message map[string]any) string {
	content, _ := message["content"].([]any)
	for _, block := range content {
		if item, ok := block.(map[string]any); ok && item["type"] == "text" {
			text, _ := item["text"].(string)
			return text
		}
	}
	return ""
}

func TestToolsReportOnlyOpenDiscussionsAndExposeSavedReportFailures(t *testing.T) {
	f := setupTimeline(t, nil)
	if result := tl2Call(f, ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "missing", "title": "Missing"}}}); !result.IsError {
		t.Fatal("tasks without a tree succeeded")
	}
	tl2Call(f, ToolTree, map[string]any{"action": "start", "title": "Review plan"})
	tl2Call(f, ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "one", "title": "Verify restore", "status": "active"},
		map[string]any{"id": "two", "title": "Verify permissions"},
	}})
	tree := string(f.view().ActiveTreeID)
	tl2Annotate(t, f, "note-0000000000000001", AnnotationTarget{Kind: "task", Tree: tree, Task: "one"})
	tl2Annotate(t, f, "note-0000000000000002", AnnotationTarget{Kind: "task", Tree: tree, Task: "two"})
	tl2Annotate(t, f, "note-0000000000000003", AnnotationTarget{Kind: "tree", Tree: tree})
	tl2Call(f, ToolReply, map[string]any{"id": "note-0000000000000002", "text": "Needs a test account."})
	if text := delResultText(tl2Call(f, ToolRead, map[string]any{"status": "active"})); !strings.Contains(text, `"openAnnotations":1`) {
		t.Fatalf("status query = %s", text)
	}
	s := f.agent.Session()
	if err := f.storage().Append(s, RecordFailure, func(*TimelineState) (any, error) {
		return FailureRecord{Version: 1, SessionID: string(s.ID()), ID: "report-failed", Message: "Report timed out."}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if content := tl2Content(t, tl2Call(f, ToolPull, map[string]any{})); !strings.Contains(content, "Report timed out.") {
		t.Fatalf("pull = %s", content)
	}
}

func TestToolsKeepReadsUsefulWhenARestoredViewLacksATargetOrParent(t *testing.T) {
	f := setupTimeline(t, nil)
	tl2Call(f, ToolTree, map[string]any{"action": "start", "title": "Review recovery"})
	tl2Call(f, ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "restore", "title": "Verify restore", "status": "done"}}})
	tree := string(f.view().ActiveTreeID)
	id := "note-0000000000000001"
	tl2Annotate(t, f, id, AnnotationTarget{Kind: "tree", Tree: tree})
	saved := f.state()
	storage := f.storage()
	once := func(state *TimelineState) {
		storage.stateHook = func(*session.Session) *TimelineState {
			storage.stateHook = nil
			return state
		}
	}
	defer func() { storage.stateHook = nil }()
	view := *saved.View
	view.Trees = []Tree{}
	once(saved.withView(view))
	annotation := tl2Call(f, ToolRead, map[string]any{"annotation": id})
	if annotation.IsError || !strings.Contains(tl2Content(t, annotation), id) {
		t.Fatalf("annotation read = %#v", annotation)
	}
	view = *saved.View
	view.Trees = []Tree{}
	for _, item := range saved.View.Trees {
		copied := item
		copied.Tasks = []Task{}
		for _, task := range item.Tasks {
			task.Parent = "missing-parent"
			copied.Tasks = append(copied.Tasks, task)
		}
		view.Trees = append(view.Trees, copied)
	}
	once(saved.withView(view))
	missingParent := tl2Call(f, ToolRead, map[string]any{"tree": tree})
	if missingParent.IsError || !strings.Contains(delResultText(missingParent), `"status":"done","progress":1`) {
		t.Fatalf("tree read = %s", delResultText(missingParent))
	}
}

func TestToolsReportAnUnexpectedTaskValidationFailureWithoutSaving(t *testing.T) {
	f := setupTimeline(t, nil)
	tl2Call(f, ToolTree, map[string]any{"action": "start", "title": "Review recovery"})
	previous := patchTasksHook
	patchTasksHook = func([]Task, []TaskPatch, float64, int, string) ([]Task, error) {
		patchTasksHook = previous
		// DSH throws a non-Error value; an error without a message is its Go analogue.
		return nil, errors.New("")
	}
	defer func() { patchTasksHook = previous }()
	result := tl2Call(f, ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "restore", "title": "Verify restore"}}})
	if !result.IsError || !strings.Contains(tl2Content(t, result), "Invalid task update") {
		t.Fatalf("result = %s", tl2Content(t, result))
	}
	if tasks := f.view().Trees[0].Tasks; len(tasks) != 0 {
		t.Fatalf("tasks = %#v", tasks)
	}
}

func TestToolsRequireAnAgentAndProvideCompactCallLabels(t *testing.T) {
	f := setupTimeline(t, nil)
	for _, test := range []struct {
		name  string
		args  map[string]any
		title string
	}{
		{ToolTree, map[string]any{"action": "start", "title": "Plan"}, "Timeline task tree"},
		{ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "check", "title": "Check"}}}, "Update Timeline tasks"},
		{ToolPull, map[string]any{}, "Check next work"},
		{ToolRead, map[string]any{}, "Read Timeline"},
		{ToolReply, map[string]any{"id": "note-0000000000000001", "text": "Checked."}, "Reply to Timeline annotation"},
	} {
		definition, err := f.tools.Get(test.name, f.agent)
		if err != nil || definition == nil || definition.PresentCall == nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		raw, _ := json.Marshal(test.args)
		view, ok := definition.PresentCall(raw).(tools.GenericCallView)
		if !ok || view.Title != test.title {
			t.Fatalf("%s call view = %#v", test.name, definition.PresentCall(raw))
		}
		rejected := tl2Exec(f, nil, test.name, test.args, "no-agent-"+test.name)
		if !rejected.IsError || !strings.Contains(tl2Content(t, rejected), "requires an agent session") {
			t.Fatalf("%s without an agent = %s", test.name, tl2Content(t, rejected))
		}
	}
	definition, _ := f.tools.Get(ToolTree, f.agent)
	view, _ := definition.PresentCall(json.RawMessage(`{"action":"select","id":"plan"}`)).(tools.GenericCallView)
	if view.RawInput != "plan" {
		t.Fatalf("select call view = %#v", view)
	}
}

func TestToolsSelectExistingTreesBoundNewTreesAndValidateReadTargets(t *testing.T) {
	f := setupTimeline(t, map[string]any{"maxTrees": float64(2)})
	start := func(title string) tools.ToolExecutionResult {
		return tl2Call(f, ToolTree, map[string]any{"action": "start", "title": title})
	}
	if content := tl2Content(t, tl2Call(f, ToolRead, map[string]any{"limit": 1})); !strings.Contains(content, "null") {
		t.Fatalf("empty read = %s", content)
	}
	for _, limit := range []int{0, 51} {
		invalid := tl2Call(f, ToolRead, map[string]any{"limit": limit})
		if !invalid.IsError || invalid.Error == nil || invalid.Error.Info == nil || invalid.Error.Info.Code != CodeInvalidArgument ||
			!strings.Contains(tl2Content(t, invalid), "limit") {
			t.Fatalf("limit %d = %#v", limit, invalid)
		}
	}
	if start("First").IsError {
		t.Fatal("first start failed")
	}
	first := string(f.view().ActiveTreeID)
	if start("Second").IsError || string(f.view().ActiveTreeID) == first {
		t.Fatal("second start did not select a new tree")
	}
	if !start("Third").IsError {
		t.Fatal("a third tree was accepted")
	}
	for _, args := range []map[string]any{
		{"action": "start", "id": "custom", "title": "Forbidden"},
		{"action": "select", "id": first, "description": "Forbidden"},
		{"action": "select", "id": "missing"},
	} {
		if !tl2Call(f, ToolTree, args).IsError {
			t.Fatalf("%v was accepted", args)
		}
	}
	selection := map[string]any{"action": "select", "id": first}
	for range 2 {
		if result := tl2Exec(f, f.agent, ToolTree, selection, "select-first"); result.IsError {
			t.Fatalf("select = %s", tl2Content(t, result))
		}
	}
	if string(f.view().ActiveTreeID) != first {
		t.Fatal("the selection did not apply")
	}
	for _, args := range []map[string]any{{"annotation": "missing"}, {"report": "missing"}, {"tree": "missing"}, {"task": "missing"}} {
		if !tl2Call(f, ToolRead, args).IsError {
			t.Fatalf("read %v succeeded", args)
		}
	}
	missing := tl2Call(f, ToolTasks, map[string]any{"tree": "missing", "tasks": []any{map[string]any{"id": "check", "title": "Check"}}})
	if !missing.IsError || !strings.Contains(tl2Content(t, missing), "Unknown task tree") {
		t.Fatalf("missing tree = %s", tl2Content(t, missing))
	}
	storage := f.storage()
	defer func() { storage.flushHook = nil }()
	for _, call := range []struct {
		name string
		args any
	}{
		{ToolTree, map[string]any{"action": "start", "title": "Unavailable"}},
		{ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "check", "title": "Check"}}}},
		{ToolReply, map[string]any{"id": "missing", "text": "Answer"}},
	} {
		storage.flushHook = func(*session.Session) (bool, error) {
			storage.flushHook = nil
			return false, nil
		}
		failure := tl2Call(f, call.name, call.args)
		if !failure.IsError || !strings.Contains(tl2Content(t, failure), "durable session persistence") {
			t.Fatalf("%s with an unacknowledged flush = %s", call.name, tl2Content(t, failure))
		}
	}
}

func TestToolsSaveStableCardMetadataAndReturnTheOriginalReceiptOnRetry(t *testing.T) {
	f := setupTimeline(t, nil)
	call := func(id, name string, args any) tools.ToolExecutionResult { return tl2Exec(f, f.agent, name, args, id) }
	call("card-tree", ToolTree, map[string]any{"action": "start", "title": "Save and recover work"})
	first := call("card-first", ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "save", "title": "Save work"},
		map[string]any{"id": "recover", "title": "Recover work"},
	}})
	firstReceipt := tl2Receipt(t, first)
	if firstReceipt == nil || firstReceipt.PreviousAt != nil {
		t.Fatalf("first receipt = %#v", firstReceipt)
	}
	args := map[string]any{"tasks": []any{map[string]any{"id": "save", "status": "done", "note": "Saved work survives reopening."}}}
	second := call("card-second", ToolTasks, args)
	secondReceipt := tl2Receipt(t, second)
	if secondReceipt == nil || secondReceipt.Before != 0 || secondReceipt.After != 0.5 || secondReceipt.PreviousAt == nil || *secondReceipt.PreviousAt != firstReceipt.At {
		t.Fatalf("second receipt = %#v", secondReceipt)
	}
	modelText := delResultText(second)
	keys := []string{}
	for key := range tl2JSON(t, second) {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if !reflect.DeepEqual(keys, []string{"priorities", "progress", "tree"}) || strings.Contains(modelText, "receipt") {
		t.Fatalf("model text = %s", modelText)
	}
	call("card-third", ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "recover", "status": "done", "note": "Recovery preserves the saved work."}}})
	if retried := tl2Receipt(t, call("card-second", ToolTasks, args)); !reflect.DeepEqual(retried, secondReceipt) {
		t.Fatalf("retried receipt = %#v", retried)
	}
	before := f.view().Trees[0].LastTaskUpdate
	if receipt := tl2Receipt(t, call("card-no-op", ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "save", "title": "Save work"}}})); receipt != nil {
		t.Fatalf("no-op receipt = %#v", receipt)
	}
	if after := f.view().Trees[0].LastTaskUpdate; !reflect.DeepEqual(after, before) {
		t.Fatalf("lastTaskUpdate %v → %v", before, after)
	}
	failed := call("card-invalid", ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "save", "done": []any{9, 1}}}})
	if !failed.IsError || failed.Meta != nil {
		t.Fatalf("failed = %#v", failed)
	}
}

func TestToolsSerializeConcurrentCardBaselinesWithAcknowledgedWrites(t *testing.T) {
	f := setupTimeline(t, nil)
	tl2Call(f, ToolTree, map[string]any{"action": "start", "title": "Parallel save checks"})
	tl2Call(f, ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "a", "title": "Save changes"},
		map[string]any{"id": "b", "title": "Recover changes"},
	}})
	results := make([]tools.ToolExecutionResult, 2)
	var wait sync.WaitGroup
	for index, task := range []string{"a", "b"} {
		wait.Add(1)
		go func() {
			defer wait.Done()
			results[index] = tl2Exec(f, f.agent, ToolTasks, map[string]any{"tasks": []any{
				map[string]any{"id": task, "status": "done", "note": task + " passed its check."},
			}}, "concurrent-card-"+task)
		}()
	}
	wait.Wait()
	receipts := []*TaskReceipt{}
	for _, result := range results {
		receipt := tl2Receipt(t, result)
		if receipt == nil {
			t.Fatalf("missing receipt: %s", tl2Content(t, result))
		}
		receipts = append(receipts, receipt)
	}
	sort.Slice(receipts, func(a, b int) bool { return receipts[a].After < receipts[b].After })
	if receipts[0].Before != 0 || receipts[0].After != 0.5 || receipts[1].Before != 0.5 || receipts[1].After != 1 {
		t.Fatalf("receipts = %#v, %#v", receipts[0], receipts[1])
	}
	if receipts[1].PreviousAt == nil || *receipts[1].PreviousAt != receipts[0].At {
		t.Fatalf("second baseline = %#v", receipts[1].PreviousAt)
	}
}

func TestToolsSupplyLiveTaskGuidanceOnceInTheWritingToolDescription(t *testing.T) {
	f := setupTimeline(t, map[string]any{"taskPrompt": "Explain what recovery checks prove."})
	guidanceOf := func(result tools.ToolExecutionResult) any { return tl2JSON(t, result)["guidance"] }
	sectionsOf := func() string {
		raw, _ := json.Marshal(delAssemble(f, f.agent, nil).Sections)
		return string(raw)
	}
	system := sectionsOf()
	schemas := tl2Schemas(t, f, f.agent)
	if strings.Contains(system, "Explain what recovery checks prove.") {
		t.Fatal("task guidance reached the system prompt")
	}
	writing := func() string { return tl2Find(tl2Schemas(t, f, f.agent), ToolTasks).Description }
	if !strings.Contains(writing(), "Explain what recovery checks prove.") {
		t.Fatalf("writing description = %q", writing())
	}
	count := 0
	for _, schema := range schemas {
		if strings.Contains(schema.Description, "Explain what recovery checks prove.") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("guidance appears in %d tool descriptions", count)
	}
	if guidance := guidanceOf(tl2Call(f, ToolTree, map[string]any{"action": "start", "title": "Recover saved plans"})); guidance != nil {
		t.Fatalf("tree guidance = %v", guidance)
	}
	input := f.storage().config.input
	delSetVolatile(t, input.TaskPrompt, "Explain limits and decided next steps.")
	tl2Refresh(f)
	if sectionsOf() != system {
		t.Fatal("a task prompt change altered the system prefix")
	}
	if description := writing(); !strings.Contains(description, "Explain limits and decided next steps.") || strings.Contains(description, "Explain what recovery checks prove.") {
		t.Fatalf("writing description = %q", description)
	}
	others := func(list []llm.ToolSchema) []llm.ToolSchema {
		out := []llm.ToolSchema{}
		for _, schema := range list {
			if schema.Name != ToolTasks {
				out = append(out, schema)
			}
		}
		return out
	}
	if !reflect.DeepEqual(others(tl2Schemas(t, f, f.agent)), others(schemas)) {
		t.Fatal("other tool schemas changed")
	}
	for _, args := range []map[string]any{{}, {"status": "unfinished"}} {
		if guidance := guidanceOf(tl2Call(f, ToolRead, args)); guidance != nil {
			t.Fatalf("read guidance = %v", guidance)
		}
	}
	delSetVolatile(t, input.TaskPrompt, "")
	if strings.Contains(writing(), "Task writing guidance:") {
		t.Fatalf("empty guidance still described: %q", writing())
	}
	if guidance := guidanceOf(tl2Call(f, ToolRead, map[string]any{})); guidance != nil {
		t.Fatalf("read guidance = %v", guidance)
	}
}

func TestToolsRejectRemovedEstimateArgumentsAtomically(t *testing.T) {
	f := setupTimeline(t, nil)
	tl2Call(f, ToolTree, map[string]any{"action": "start", "title": "Check model contracts"})
	raw, _ := json.Marshal(tl2Find(tl2Schemas(t, f, f.agent), ToolTasks))
	schema := string(raw)
	for _, test := range []struct {
		name  string
		value any
	}{{"remaining", 5}, {"mode", "parallel"}, {"timeShare", 2}} {
		if strings.Contains(schema, `"`+test.name+`":`) {
			t.Fatalf("schema advertises %s", test.name)
		}
		result := tl2Call(f, ToolTasks, map[string]any{"tasks": []any{
			map[string]any{"id": "valid", "title": "Should remain unsaved"},
			map[string]any{"id": "obsolete", "title": "Obsolete input", test.name: test.value},
		}})
		if !result.IsError {
			t.Fatalf("%s was accepted", test.name)
		}
		if tasks := f.view().Trees[0].Tasks; len(tasks) != 0 {
			t.Fatalf("tasks after rejected %s = %#v", test.name, tasks)
		}
	}
}

func TestToolsDistinguishTheReportCountFromTheRecentSample(t *testing.T) {
	f := setupTimeline(t, nil)
	s := f.agent.Session()
	created := float64(s.Header().CreatedAt)
	for index := range 4 {
		report := mustReport(t, map[string]any{
			"id": newID("report", ""), "level": 0, "start": created + float64(index*60000), "end": created + float64((index+1)*60000),
			"policy": "[60000]", "children": []any{}, "source": "no-activity", "toolCount": 0, "covered": 0, "contextSeq": 0,
			"summary": map[string]any{"progress": []any{"No activity."}, "uncertainties": []any{}, "userActions": []any{}},
		})
		if err := f.storage().Append(s, RecordReport, func(*TimelineState) (any, error) {
			return ReportRecord{Version: 1, SessionID: string(s.ID()), Report: report}, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	value := tl2JSON(t, tl2Exec(f, f.agent, ToolRead, map[string]any{}, "report-count"))
	reports, _ := value["reports"].(map[string]any)
	recent, _ := reports["recent"].([]any)
	if reports["total"] != float64(4) || len(recent) != 3 {
		t.Fatalf("reports = %v", reports)
	}
}

func TestToolsReturnOneShortTreeIdentityForRepeatedStarts(t *testing.T) {
	f := setupTimeline(t, nil)
	args := map[string]any{"action": "start", "title": "Recovery checks"}
	first := tl2Exec(f, f.agent, ToolTree, args, "retry-tree")
	if second := tl2Exec(f, f.agent, ToolTree, args, "retry-tree"); !reflect.DeepEqual(second.Content, first.Content) || second.IsError != first.IsError || string(second.Meta) != string(first.Meta) {
		t.Fatalf("retry = %#v, first %#v", second, first)
	}
	trees := f.view().Trees
	if len(trees) != 1 || !regexp.MustCompile(`^tree-[0-9a-f]{16}$`).MatchString(trees[0].ID) {
		t.Fatalf("trees = %#v", trees)
	}
	tree := trees[0].ID
	if update := tl2Exec(f, f.agent, ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "check", "title": "Check"}}}, "retry-tree"); update.IsError {
		t.Fatalf("legacy call = %s", tl2Content(t, update))
	}
	if tasks := f.view().Trees[0].Tasks; len(tasks) != 0 {
		t.Fatalf("tasks = %#v", tasks)
	}
	s := f.agent.Session()
	for index := range 64 {
		callID := "select-" + itoa(index)
		if err := f.storage().Append(s, RecordSelect, func(*TimelineState) (any, error) {
			return SelectionRecord{Version: 1, SessionID: string(s.ID()), CallID: callID, TreeID: tree}, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if again := tl2Exec(f, f.agent, ToolTree, args, "retry-tree"); !reflect.DeepEqual(again.Content, first.Content) {
		t.Fatalf("late retry = %s", tl2Content(t, again))
	}
	if len(f.view().Trees) != 1 {
		t.Fatalf("trees = %d", len(f.view().Trees))
	}
	tasks := map[string]any{"tasks": []any{map[string]any{"id": "review", "title": "Review restart"}}}
	if result := tl2Exec(f, f.agent, ToolTasks, tasks, "edit-before-remove"); result.IsError {
		t.Fatalf("edit = %s", tl2Content(t, result))
	}
	if _, err := f.edit(UserEdit{Action: "remove", SessionID: string(s.ID()), Tree: tree}); err != nil {
		t.Fatal(err)
	}
	retry := tl2Exec(f, f.agent, ToolTasks, tasks, "edit-before-remove")
	if retry.IsError || !strings.Contains(tl2Content(t, retry), "progress") {
		t.Fatalf("retry after removal = %s", tl2Content(t, retry))
	}
	if len(f.view().Trees) != 0 {
		t.Fatalf("trees = %#v", f.view().Trees)
	}
}

// tl2Preset mints a preset scope above the caller Agent with an inherited todo_write.
func tl2Preset(t *testing.T, f *timelineFixture, writes *int) (*struct{ name string }, *scope.Scope) {
	t.Helper()
	parent := &struct{ name string }{"preset"}
	preset, err := scope.CreateScope(f.ctx, parent, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = preset.Dispose() })
	if _, err := scope.BindScopeParent(f.agent, parent); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tools.Register(preset.Ctx, delTool(t, "todo_write", "Original Todo", func() string {
		if writes != nil {
			*writes++
		}
		return "Updated"
	})); err != nil {
		t.Fatal(err)
	}
	return parent, preset
}

func tl2Visible(t *testing.T, f *timelineFixture, name string, viewing scope.ScopeKey) bool {
	t.Helper()
	definition, err := f.tools.Get(name, viewing)
	if err != nil {
		t.Fatal(err)
	}
	return definition != nil
}

func TestToolsToggleOnlyTimelineOwnedTodoRestrictionsThroughLiveSettings(t *testing.T) {
	f := setupTimeline(t, nil)
	writes := 0
	parent, _ := tl2Preset(t, f, &writes)
	set := func(allow bool) {
		delSetVolatile(t, f.storage().config.input.AllowTodo, allow)
		tl2Refresh(f)
	}
	if tl2Visible(t, f, "todo_write", f.agent) {
		t.Fatal("Todo is visible while Timeline owns planning")
	}
	set(true)
	if !tl2Visible(t, f, "todo_write", f.agent) || tl2Find(tl2Schemas(t, f, f.agent), "todo_write") == nil {
		t.Fatal("allowTodo did not restore Todo")
	}
	tl2Exec(f, f.agent, "todo_write", map[string]any{}, "allowed-todo")
	if writes != 1 {
		t.Fatalf("writes = %d", writes)
	}
	external, err := f.tools.Restrict(f.agent.Ctx(), tools.ToolRestriction{Deny: []string{"todo_write"}})
	if err != nil {
		t.Fatal(err)
	}
	set(false)
	set(true)
	if tl2Visible(t, f, "todo_write", f.agent) {
		t.Fatal("Timeline removed an external restriction")
	}
	external.Dispose()
	if !tl2Visible(t, f, "todo_write", f.agent) {
		t.Fatal("Todo stayed hidden after the external restriction ended")
	}
	set(false)
	if tl2Visible(t, f, "todo_write", f.agent) || !tl2Visible(t, f, "todo_write", parent) {
		t.Fatal("the Timeline mask changed the preset or missed the agent")
	}
	tl2Exec(f, f.agent, "todo_write", map[string]any{}, "disabled-todo")
	if writes != 1 {
		t.Fatalf("writes after disabling = %d", writes)
	}
}

func TestToolsAdvertiseFloatingPointWeightsAndKeepFractionalValues(t *testing.T) {
	f := setupTimeline(t, nil)
	schema := tl2Find(tl2Schemas(t, f, f.agent), ToolTasks)
	var parameters struct {
		Properties struct {
			Tasks struct {
				Items struct {
					Properties struct {
						Weight struct {
							Type string `json:"type"`
						} `json:"weight"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"tasks"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(schema.Parameters, &parameters); err != nil || parameters.Properties.Tasks.Items.Properties.Weight.Type != "number" {
		t.Fatalf("weight schema = %s (%v)", schema.Parameters, err)
	}
	script := remNewScript(f, 1)
	script.set(0, func(*llm.GenerateOptions) []remCall {
		return []remCall{{ToolTree, map[string]any{"action": "start", "title": "Fractional work"}}}
	})
	script.set(1, func(*llm.GenerateOptions) []remCall {
		return []remCall{{ToolTasks, map[string]any{"tasks": []any{
			map[string]any{"id": "small", "title": "Check result", "weight": 0.12345, "status": "active"},
		}}}}
	})
	remStart(f)
	script.waitReady(t)
	if share := f.view().Trees[0].Tasks[0].TimeShare; share != 0.12345 {
		t.Fatalf("timeShare = %v", share)
	}
	for _, message := range tl2ToolResults(t, f) {
		if message["isError"] == true {
			t.Fatalf("tool result failed: %v", message)
		}
	}
}

func TestToolsUpdateTheFixedLanguageRuleInTheNextPromptAssembly(t *testing.T) {
	f := setupTimeline(t, map[string]any{"language": "en"})
	planning := func() string {
		text, _ := delSection(delAssemble(f, f.agent, nil), "timeline:planning")
		return text
	}
	if text := planning(); !strings.Contains(text, "discussion replies in English. Follow the user's language instructions for all other work and conversation.") {
		t.Fatalf("planning = %q", text)
	}
	delSetVolatile(t, f.storage().config.input.Language, "zh-CN")
	text := planning()
	for _, want := range []string{"For Timeline task-tree content only", "discussion replies in 简体中文.", "reuse the goal's tree",
		"Group work by deliverable and split large steps into checkable child tasks."} {
		if !strings.Contains(text, want) {
			t.Fatalf("planning lacks %q: %q", want, text)
		}
	}
	for _, unwanted := range []string{"All titles, descriptions, user-facing texts must", "weight", "timeline_reply"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("planning contains %q", unwanted)
		}
	}
}

func TestToolsAddNoLanguageRuleWhenFollowingTheChat(t *testing.T) {
	f := setupTimeline(t, map[string]any{"language": "chat"})
	text, _ := delSection(delAssemble(f, f.agent, nil), "timeline:planning")
	if !strings.Contains(text, "reuse the goal's tree") || !strings.HasSuffix(text, "Keep replies focused on the user's work.") {
		t.Fatalf("planning = %q", text)
	}
}

func TestToolsDenyAnAgentLocalTodoOverrideWithoutBreakingRegistration(t *testing.T) {
	f := setupTimeline(t, nil)
	writes := 0
	if _, err := f.tools.Register(f.agent.Ctx(), delTool(t, "todo_write", "Agent-local Todo", func() string { writes++; return "Todo updated" })); err != nil {
		t.Fatal(err)
	}
	denied := tl2Exec(f, f.agent, "todo_write", map[string]any{}, "stale-todo")
	if !denied.IsError || !strings.Contains(tl2Content(t, denied), "Timeline replaces Todo") || writes != 0 {
		t.Fatalf("denied = %s, writes %d", tl2Content(t, denied), writes)
	}
	delDisposePlugin(f)
	if restored := tl2Exec(f, f.agent, "todo_write", map[string]any{}, "restored-todo"); restored.IsError || writes != 1 {
		t.Fatalf("restored = %s, writes %d", tl2Content(t, restored), writes)
	}
}

func TestToolsReplaceInheritedPresetTodoAndRestoreItWhenUnloaded(t *testing.T) {
	f := setupTimeline(t, nil)
	parent, _ := tl2Preset(t, f, nil)
	if !tl2Visible(t, f, "todo_write", parent) || tl2Visible(t, f, "todo_write", f.agent) || tl2Find(tl2Schemas(t, f, f.agent), "todo_write") != nil {
		t.Fatal("the inherited Todo is not replaced")
	}
	registry, _ := cordis.Get(f.ctx, coreagent.Key)
	handle, err := registry.Create(f.ctx, coreagent.CreateAgentOptions{
		SessionID: "timeline-new-preset-agent", AgentOptions: &coreagent.AgentOptions{Provider: "fixture", Model: "timeline"},
		Setup: func(_ cordis.Context, created coreagent.Agent) (coreagent.AgentSetupCommit, error) {
			_, err := scope.BindScopeParent(created, parent)
			return nil, err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	next := handle.Agent
	if tl2Visible(t, f, "todo_write", next) {
		t.Fatal("a new preset agent sees Todo")
	}
	storage := f.storage()
	storage.availableHook = func(*session.Session) bool { return false }
	tl2Refresh(f)
	if !tl2Visible(t, f, "todo_write", f.agent) {
		t.Fatal("Todo stays hidden while Timeline is unavailable")
	}
	storage.availableHook = nil
	tl2Refresh(f)
	if tl2Visible(t, f, "todo_write", f.agent) {
		t.Fatal("Todo is visible after Timeline became available again")
	}
	guidance, _ := delSection(delAssemble(f, f.agent, nil), "timeline:planning")
	if !strings.Contains(guidance, "Before substantive multi-step work") || strings.Contains(guidance, "Todo") {
		t.Fatalf("planning = %q", guidance)
	}
	delDisposePlugin(f)
	if !tl2Visible(t, f, "todo_write", f.agent) || !tl2Visible(t, f, "todo_write", next) {
		t.Fatal("unloading Timeline did not restore Todo")
	}
	if _, ok := delSection(delAssemble(f, f.agent, nil), "timeline:planning"); ok {
		t.Fatal("the planning section survived unload")
	}
}

func TestToolsCreateAndUpdateANamedTreeThroughRealModelToolCalls(t *testing.T) {
	f := setupTimeline(t, nil)
	script := remNewScript(f, 1)
	for step, call := range []remCall{
		{ToolTree, map[string]any{"action": "start", "title": "Recover sessions"}},
		{ToolTasks, map[string]any{"tasks": []any{
			map[string]any{"id": "group", "title": "Verify recovery"},
			map[string]any{"id": "read", "parent": "group", "title": "Read saved state", "status": "active", "done": []any{1, 2}},
			map[string]any{"id": "check", "parent": "group", "title": "Check restart", "status": "pending"},
		}}},
		{ToolTasks, map[string]any{"tasks": []any{
			map[string]any{"id": "read", "status": "done", "note": "Saved state restores correctly."},
			map[string]any{"id": "check", "status": "active", "note": "Checking restart next."},
		}}},
		{ToolRead, map[string]any{}},
	} {
		script.set(step, func(*llm.GenerateOptions) []remCall { return []remCall{call} })
	}
	remStart(f)
	script.waitReady(t)
	view := f.view()
	statuses := []string{}
	for _, task := range view.Trees[0].Tasks {
		statuses = append(statuses, task.Status)
	}
	if view.Trees[0].Title != "Recover sessions" || !reflect.DeepEqual(statuses, []string{"active", "done", "active"}) || string(view.ActiveTreeID) != view.Trees[0].ID {
		t.Fatalf("view = %#v", view.Trees)
	}
	if f.agent.Status() != coreagent.StatusRunning {
		t.Fatalf("status = %v", f.agent.Status())
	}
	results := tl2ToolResults(t, f)
	for _, message := range results {
		if message["isError"] == true {
			t.Fatalf("tool result failed: %v", message)
		}
	}
	text := tl2MessageText(results[len(results)-1])
	var result struct {
		Tree struct {
			Tasks []map[string]any `json:"tasks"`
		} `json:"tree"`
	}
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatalf("read result %q: %v", text, err)
	}
	var group map[string]any
	for _, task := range result.Tree.Tasks {
		if task["id"] == "group" {
			group = task
		}
	}
	if group == nil || group["kind"] != "group" || group["status"] != "active" || group["progress"] != 0.5 {
		t.Fatalf("group = %v", group)
	}
	if _, ok := group["done"]; ok || strings.Contains(text, `"remaining":`) {
		t.Fatalf("read result = %s", text)
	}
}

func TestToolsUpdateAnAddressedTreeAndReturnWeightsWithoutETAInputs(t *testing.T) {
	f := setupTimeline(t, nil)
	first, _ := tl2JSON(t, tl2Call(f, ToolTree, map[string]any{"action": "start", "title": "Main goal"}))["activeTree"].(string)
	if first == "" {
		t.Fatal("start returned no activeTree")
	}
	tl2JSON(t, tl2Call(f, ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "group", "title": "Implementation"},
		map[string]any{"id": "read", "parent": "group", "title": "Read", "status": "done", "weight": 2},
		map[string]any{"id": "verify", "parent": "group", "title": "Verify", "done": []any{1, 4}, "weight": 8},
	}}))
	tl2JSON(t, tl2Call(f, ToolTree, map[string]any{"action": "start", "title": "Independent follow-up"}))
	tl2JSON(t, tl2Call(f, ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "read", "title": "Different task with the same local ID"}}}))
	group, _ := tl2JSON(t, tl2Call(f, ToolRead, map[string]any{"tree": first, "task": "group"}))["task"].(map[string]any)
	if group["progress"] != 0.4 || group["kind"] != "group" {
		t.Fatalf("group = %v", group)
	}
	leaf, _ := tl2JSON(t, tl2Call(f, ToolRead, map[string]any{"tree": first, "task": "verify"}))["task"].(map[string]any)
	if !reflect.DeepEqual(leaf["done"], []any{float64(1), float64(4)}) || leaf["weight"] != float64(8) {
		t.Fatalf("leaf = %v", leaf)
	}
	tl2JSON(t, tl2Call(f, ToolTasks, map[string]any{"tree": first, "tasks": []any{
		map[string]any{"id": "verify", "weight": 4, "note": "Verification requires less work than expected."},
	}}))
	view := f.view()
	if len(view.Trees) != 2 || view.Trees[0].ID != first || string(view.ActiveTreeID) != first {
		t.Fatalf("view = %#v", view)
	}
	for _, task := range view.Trees[0].Tasks {
		if task.ID == "verify" && task.TimeShare != 4 {
			t.Fatalf("verify timeShare = %v", task.TimeShare)
		}
	}
}

func TestToolsReturnBoundedLeafStatusQueriesWithoutChangingSelection(t *testing.T) {
	f := setupTimeline(t, nil)
	type query struct {
		Tree struct {
			ID string `json:"id"`
		} `json:"tree"`
		Tasks []struct {
			ID     string    `json:"id"`
			Status string    `json:"status"`
			Done   []float64 `json:"done"`
		} `json:"tasks"`
		Total   int  `json:"total"`
		HasMore bool `json:"hasMore"`
	}
	read := func(args map[string]any) query {
		t.Helper()
		result := tl2Call(f, ToolRead, args)
		if result.IsError {
			t.Fatalf("read %v = %s", args, tl2Content(t, result))
		}
		text := delResultText(result)
		if strings.Contains(text, `"reports"`) {
			t.Fatalf("status query includes reports: %s", text)
		}
		var out query
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatal(err)
		}
		if out.Tasks == nil {
			t.Fatalf("status query has no tasks: %s", text)
		}
		return out
	}
	tl2Call(f, ToolTree, map[string]any{"action": "start", "title": "Status query"})
	tasks := []any{
		map[string]any{"id": "group", "title": "Review"},
		map[string]any{"id": "done", "parent": "group", "title": "Done", "status": "done"},
		map[string]any{"id": "active", "parent": "group", "title": "Active", "status": "active", "done": []any{1, 4}},
		map[string]any{"id": "blocked", "parent": "group", "title": "Blocked", "status": "blocked", "note": "Needs access."},
		map[string]any{"id": "paused", "parent": "group", "title": "Paused", "status": "paused", "note": "Deferred by user."},
	}
	for index := range 14 {
		tasks = append(tasks, map[string]any{"id": "pending-" + itoa(index), "title": "Check " + itoa(index)})
	}
	tasks = append(tasks, map[string]any{"id": "retired", "title": "Retired", "status": "retired", "note": "No longer needed."})
	if result := tl2Call(f, ToolTasks, map[string]any{"tasks": tasks}); result.IsError {
		t.Fatal(tl2Content(t, result))
	}
	tree := string(f.view().ActiveTreeID)
	limited := read(map[string]any{"status": "unfinished", "limit": 2})
	if len(limited.Tasks) != 2 || limited.Tasks[0].ID != "active" || limited.Tasks[0].Status != "active" ||
		!reflect.DeepEqual(limited.Tasks[0].Done, []float64{1, 4}) || limited.Tasks[1].ID != "blocked" ||
		limited.Tasks[1].Status != "blocked" || limited.Total != 17 || !limited.HasMore {
		t.Fatalf("limited = %+v", limited)
	}
	if got := read(map[string]any{"status": "unfinished"}); len(got.Tasks) != 12 {
		t.Fatalf("default unfinished = %d", len(got.Tasks))
	}
	if got := read(map[string]any{"limit": 50}); got.Total != 17 || got.HasMore {
		t.Fatalf("limit 50 = %+v", got)
	}
	tl2Call(f, ToolTree, map[string]any{"action": "start", "title": "Another plan"})
	selected := f.view().ActiveTreeID
	blocked := read(map[string]any{"tree": tree, "status": "blocked"})
	if blocked.Tree.ID != tree || len(blocked.Tasks) != 1 || blocked.Tasks[0].ID != "blocked" || blocked.Total != 1 || blocked.HasMore {
		t.Fatalf("blocked = %+v", blocked)
	}
	if f.view().ActiveTreeID != selected {
		t.Fatal("a status query changed the selection")
	}
	for _, args := range []map[string]any{
		{"tree": tree, "task": "active", "status": "active"},
		{"tree": tree, "limit": 0},
		{"tree": tree, "limit": 51},
		{"tree": tree, "limit": 1.5},
	} {
		if !tl2Call(f, ToolRead, args).IsError {
			t.Fatalf("read %v succeeded", args)
		}
	}
}
