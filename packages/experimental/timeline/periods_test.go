// Port of DSH packages/experimental/timeline/tests/periods.spec.ts: recorded
// work periods, report ranges, and saved policy periods.

package timeline

import (
	"reflect"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func mustReport(t *testing.T, raw map[string]any) IntervalReport {
	t.Helper()
	report, err := zDecode[IntervalReport](reportSchema, raw)
	if err != nil {
		t.Fatalf("report: %v", err)
	}
	return report
}

func baseReport(t *testing.T) IntervalReport {
	return mustReport(t, map[string]any{
		"id": "saved", "level": 0, "start": 0, "end": 3660000, "policy": "[60000,5,3]",
		"children": []any{}, "source": "model", "toolCount": 1, "covered": 1, "contextSeq": 1,
		"summary": map[string]any{"progress": []any{"Recovery is verified."}, "uncertainties": []any{}, "userActions": []any{}},
	})
}

func TestKeepsClosedActivitySeparateFromTheConfiguredPeriod(t *testing.T) {
	activity := Activity{Start: 0, OlderWorkMs: 0, Ranges: []TimeRange{{0, 24000}}, Open: ptr(3624000.0)}
	closed := activity
	closed.Open = nil
	if got := activeRanges(closed, 1000, 60000); !reflect.DeepEqual(got, []TimeRange{{1000, 24000}}) {
		t.Fatalf("closed ranges = %v", got)
	}
	report := baseReport(t)
	report.Level = 2
	if period, ok := savedPeriod(report); !ok || period != 900000 {
		t.Fatalf("level 2 period = %v, %v", period, ok)
	}
	report.Level = 3
	if period, ok := savedPeriod(report); ok {
		t.Fatalf("level 3 period = %v, expected none", period)
	}
	legacy := baseReport(t)
	legacy.Level = 2
	legacy.Policy = "legacy-policy"
	if period, ok := savedPeriod(legacy); ok {
		t.Fatalf("legacy period = %v, expected none", period)
	}
	if got := reportPeriods(60001, []float64{2.5, 2}); !reflect.DeepEqual(got, []float64{60001, 150003, 300006}) {
		t.Fatalf("periods = %v", got)
	}
}

func TestKeepsAnHourLongPauseOutOfAOneMinuteReport(t *testing.T) {
	report := baseReport(t)
	activity := Activity{Start: 0, OlderWorkMs: 0, Ranges: []TimeRange{{0, 24000}}, Open: ptr(3624000.0)}
	got, ok := reportRanges(report, &activity)
	if !ok || !reflect.DeepEqual(got, []TimeRange{{0, 24000}, {3624000, 3660000}}) {
		t.Fatalf("ranges = %v, %v", got, ok)
	}
	if report.Ranges != nil {
		t.Fatal("the saved report was mutated")
	}
	if !reflect.DeepEqual(report.Summary.Progress, []string{"Recovery is verified."}) {
		t.Fatalf("summary = %v", report.Summary)
	}
}

func TestRetainsCapturedWorkWhenRecoveryClosesATurn(t *testing.T) {
	saved := baseReport(t)
	saved.Ranges = &[]TimeRange{{0, 60000}}
	recovered := Activity{Start: 0, OlderWorkMs: 0, Ranges: []TimeRange{{0, 1000}}, Open: nil}
	got, ok := reportRanges(saved, &recovered)
	if !ok || !reflect.DeepEqual(got, []TimeRange{{0, 60000}}) {
		t.Fatalf("ranges = %v, %v", got, ok)
	}
	invalid := saved
	invalid.Ranges = &[]TimeRange{{0, saved.End + 1}}
	if _, err := zParse(reportSchema, reportJSON(t, invalid)); err == nil {
		t.Fatal("a range past the report end was accepted")
	}
}

func TestDoesNotInventIdleTimeOrIncludeWorkBeforeCreation(t *testing.T) {
	report := baseReport(t)
	if _, ok := reportRanges(report, nil); ok {
		t.Fatal("ranges were invented without evidence")
	}
	live := Activity{
		Start: 10000, OlderWorkMs: 0,
		Ranges: []TimeRange{{20000, 30000}, {30000, 40000}}, Open: ptr(50000.0),
	}
	if got := activeRanges(live, 25000, 60000); !reflect.DeepEqual(got, []TimeRange{{25000, 40000}, {50000, 60000}}) {
		t.Fatalf("live ranges = %v", got)
	}
}

// reportJSON re-encodes a report for schema validation.
func reportJSON(t *testing.T, report IntervalReport) any {
	t.Helper()
	value, err := toJSONValue(struct {
		IntervalReport
	}{report})
	if err != nil {
		t.Fatal(err)
	}
	object, _ := sf.AsObject(value)
	return object
}
