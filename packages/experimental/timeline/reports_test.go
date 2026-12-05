// Port of DSH packages/experimental/timeline/tests/reports.spec.ts (the
// scheduled-report behaviors): a real AgentLoop turn with a scripted adapter,
// a manual clock, and the auxiliary summary request.

package timeline

import (
	"strings"
	"testing"
	stdtime "time"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// reportFixture composes a host whose clock the test advances by hand.
func reportFixture(t *testing.T, overrides map[string]any) (*timelineFixture, *manualClock, func()) {
	t.Helper()
	clock := &manualClock{}
	restore := SetClock(clock)
	f := setupTimeline(t, overrides)
	f.adapter.mainStarted = make(chan struct{})
	f.adapter.secondStarted = make(chan struct{})
	f.adapter.mainRelease = make(chan struct{})
	f.adapter.mainStep = func(*llm.GenerateOptions) []llm.StreamChunk {
		f.adapter.mu.Lock()
		f.adapter.mainCalls++
		call := f.adapter.mainCalls
		f.adapter.mu.Unlock()
		if call == 1 {
			return agentlooptestkit.ToolCallResponse("fixture-echo-1", "echo", map[string]any{}, "")
		}
		return textChunksOf("Main task finished.")
	}
	t.Cleanup(func() {
		closeRelease(f.adapter)
		restore()
	})
	return f, clock, restore
}

// closeRelease releases a held main request exactly once.
func closeRelease(adapter *timelineAdapter) {
	adapter.mu.Lock()
	release := adapter.mainRelease
	adapter.mainRelease = nil
	adapter.mu.Unlock()
	if release != nil {
		select {
		case <-release:
		default:
			close(release)
		}
	}
}

// startTurn begins one real turn, lets it run the scripted tool call, and
// waits until its second model request (the in-flight turn).
func (f *timelineFixture) startTurn() {
	f.t.Helper()
	if err := f.agent.Followup(userTextMessage("Fix session recovery.")); err != nil {
		f.t.Fatalf("followup: %v", err)
	}
	select {
	case <-f.adapter.secondStarted:
	case <-stdtime.After(5 * stdtime.Second):
		f.adapter.mu.Lock()
		calls := len(f.adapter.main)
		f.adapter.mu.Unlock()
		types := []string{}
		for _, event := range f.agent.Session().Events() {
			types = append(types, event.Type)
		}
		f.t.Fatalf("the main request did not start: calls=%d status=%v events=%v", calls, f.agent.Status(), types)
	}
}

func TestGeneratesABaseReportWithTheSessionModel(t *testing.T) {
	f, clock, _ := reportFixture(t, map[string]any{"intervalMs": float64(60000), "rollupFactors": []any{}})
	f.startTurn()
	open := *f.state().Activity.Open
	clock.AdvanceTo(open + 60000)
	if !waitReport(t, f, 5*stdtime.Second) {
		return
	}

	report := f.view().Reports[0]
	if report.Level != 0 || report.Source != "model" || report.Policy != "[60000]" {
		t.Fatalf("report = %#v", report)
	}
	if report.WorkMs == nil || *report.WorkMs < 59000 || *report.WorkMs > 90000 {
		t.Fatalf("work = %#v", report.WorkMs)
	}
	if report.Ranges == nil || len(*report.Ranges) == 0 {
		t.Fatalf("ranges = %#v", report.Ranges)
	}
	if ranges := *report.Ranges; ranges[len(ranges)-1][1] < open+59000 || ranges[len(ranges)-1][1] > open+90000 {
		t.Fatalf("ranges = %v", ranges)
	}
	if len(report.Summary.Progress) != 1 || report.Summary.Progress[0] != "The session recovery fix is in place." {
		t.Fatalf("summary = %#v", report.Summary)
	}
	if f.view().Error != nil {
		t.Fatalf("view error = %v", *f.view().Error)
	}

	adapter := f.adapter
	adapter.mu.Lock()
	checkCount := len(adapter.checks)
	var purpose string
	var provider, model string
	if checkCount > 0 {
		purpose = adapter.checks[0].Purpose
		provider, model = adapter.checks[0].Provider, adapter.checks[0].Model
	}
	adapter.mu.Unlock()
	if checkCount != 1 || purpose != ReportPurpose || provider != "fixture" || model != "timeline" {
		t.Fatalf("checks = %d, %q, %q/%q", checkCount, purpose, provider, model)
	}

	f.flush()
	records := storedPluginRecords(t, f.root, string(f.agent.Session().ID()))
	var request string
	for _, record := range records {
		if record.recordType == RecordRequest {
			request = record.json
		}
	}
	if request == "" {
		t.Fatalf("records = %#v", records)
	}
	if !strings.Contains(request, `"purpose":"timeline-report"`) || !strings.Contains(request, `"provider":"fixture"`) ||
		!strings.Contains(request, `"prefixLength":`) {
		t.Fatalf("request record = %s", request)
	}
}

func TestRecordsAFailedSummaryAndRetriesAfterOneMinute(t *testing.T) {
	f, clock, _ := reportFixture(t, map[string]any{"intervalMs": float64(60000), "rollupFactors": []any{}})
	f.adapter.mu.Lock()
	f.adapter.fail = true
	f.adapter.mu.Unlock()
	f.startTurn()
	open := *f.state().Activity.Open
	clock.AdvanceTo(open + 60000)
	deadline := stdtime.Now().Add(5 * stdtime.Second)
	for stdtime.Now().Before(deadline) {
		if f.view().Error != nil {
			break
		}
		stdtime.Sleep(2 * stdtime.Millisecond)
	}
	if f.view().Error == nil {
		t.Fatalf("no failure: reports=%d checks=%d", len(f.view().Reports), len(f.adapter.checks))
	}
	if !strings.Contains(*f.view().Error, "Fixture summary failure") {
		t.Fatalf("failure text = %q", *f.view().Error)
	}
	f.flush()
	failures := 0
	for _, record := range storedPluginRecords(t, f.root, string(f.agent.Session().ID())) {
		if record.recordType == RecordFailure {
			failures++
			if !strings.Contains(record.json, "Timeline summary failed") && !strings.Contains(record.json, "Fixture summary failure") {
				t.Fatalf("failure record = %s", record.json)
			}
		}
	}
	if failures != 1 {
		t.Fatalf("failure records = %d", failures)
	}
	f.adapter.mu.Lock()
	f.adapter.fail = false
	f.adapter.answers = []string{`{"progress":["Recovery is verified."],"uncertainties":[],"userActions":[]}`}
	f.adapter.mu.Unlock()
	clock.AdvanceTo(clock.Now() + 63000)
	waitFor(t, 5*stdtime.Second, func() bool { return len(f.view().Reports) == 1 })
	if got := f.view().Reports[0].Summary.Progress[0]; got != "Recovery is verified." {
		t.Fatalf("retried summary = %q", got)
	}
}

func TestDisabledReportsStayOff(t *testing.T) {
	f, clock, _ := reportFixture(t, map[string]any{
		"intervalMs": float64(60000), "rollupFactors": []any{}, "reportsEnabled": false,
	})
	f.startTurn()
	open := *f.state().Activity.Open
	clock.AdvanceTo(open + 180000)
	stdtime.Sleep(80 * stdtime.Millisecond)
	if len(f.view().Reports) != 0 {
		t.Fatalf("reports = %#v", f.view().Reports)
	}
	f.adapter.mu.Lock()
	checks := len(f.adapter.checks)
	f.adapter.mu.Unlock()
	if checks != 0 {
		t.Fatalf("checks = %d", checks)
	}
}

func TestRollupBatchCombinesUnconsumedChildrenAtTheLevelPeriod(t *testing.T) {
	policy := reportPolicy(60000, []float64{5})
	build := func(id string, level int, start, end float64, source string) IntervalReport {
		return mustReport(t, map[string]any{
			"id": id, "level": float64(level), "start": start, "end": end, "policy": policy,
			"children": []any{}, "source": source, "toolCount": float64(0), "covered": float64(0), "contextSeq": float64(0),
			"summary": map[string]any{"progress": []any{"Done."}, "uncertainties": []any{}, "userActions": []any{}},
		})
	}
	first := build("first", 0, 0, 60000, "model")
	second := build("second", 0, 60000, 120000, "model")
	reports := []IntervalReport{first, second}
	if got := rollupBatch(reports, 1, 300000, policy, 200000); len(got) != 0 {
		t.Fatalf("early rollup = %#v", got)
	}
	if got := rollupBatch(reports, 1, 300000, policy, 500000); len(got) != 2 {
		t.Fatalf("rollup = %#v", got)
	}
	parent := build("parent", 1, 0, 120000, "model")
	parent.Children = []string{"first", "second"}
	if got := rollupBatch(append(reports, parent), 1, 300000, policy, 900000); len(got) != 0 {
		t.Fatalf("consumed children were combined: %#v", got)
	}
	other := build("other", 0, 120000, 180000, "model")
	other.Policy = "legacy"
	if got := rollupBatch(append(reports, other), 1, 300000, policy, 900000); len(got) != 2 {
		t.Fatalf("mismatched policy children = %#v", got)
	}
}

// waitReport waits for the first report and reports the observed state.
func waitReport(t *testing.T, f *timelineFixture, budget stdtime.Duration) bool {
	t.Helper()
	deadline := stdtime.Now().Add(budget)
	for stdtime.Now().Before(deadline) {
		if len(f.view().Reports) == 1 {
			return true
		}
		stdtime.Sleep(2 * stdtime.Millisecond)
	}
	state := f.state()
	f.adapter.mu.Lock()
	checks := len(f.adapter.checks)
	f.adapter.mu.Unlock()
	errorText := "<nil>"
	if state.View.Error != nil {
		errorText = *state.View.Error
	}
	t.Fatalf("no report: reports=%d error=%s toolCount=%d covered=%d open=%v checks=%d", len(state.View.Reports), errorText, state.ToolCount, state.Covered, state.Activity.Open, checks)
	return false
}

func TestReportPolicySerializesConfiguredPeriods(t *testing.T) {
	if got := reportPolicy(900000, []float64{4, 4}); got != "[900000,4,4]" {
		t.Fatalf("policy = %q", got)
	}
	if got := reportPolicy(60000, nil); got != "[60000]" {
		t.Fatalf("policy = %q", got)
	}
	if periods := reportPeriods(60000, []float64{5, 5}); periods[2] != 1500000 {
		t.Fatalf("periods = %v", periods)
	}
}
