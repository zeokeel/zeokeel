// Port of DSH packages/experimental/timeline/src/periods.ts.

package timeline

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
)

var periodPolicy = zArray(zNum().Positive().Max(86400000)).Min(1).Max(5)

// mergeRanges unions recorded intervals without inventing activity across gaps.
func mergeRanges(ranges []TimeRange) []TimeRange {
	sorted := append([]TimeRange(nil), ranges...)
	sort.SliceStable(sorted, func(a, b int) bool { return sorted[a][0] < sorted[b][0] })
	result := []TimeRange{}
	for _, item := range sorted {
		start, end := item[0], item[1]
		if end <= start {
			continue
		}
		if last := len(result) - 1; last >= 0 && start <= result[last][1] {
			result[last][1] = math.Max(result[last][1], end)
		} else {
			result = append(result, TimeRange{start, end})
		}
	}
	return result
}

// activeRanges: public turn brackets are the timing authority; an open turn
// is clipped at the requested boundary.
func activeRanges(activity Activity, start, end float64) []TimeRange {
	ranges := append([]TimeRange(nil), activity.Ranges...)
	if activity.Open != nil {
		ranges = append(ranges, TimeRange{*activity.Open, end})
	}
	clipped := []TimeRange{}
	for _, item := range ranges {
		a, b := math.Max(item[0], start), math.Min(item[1], end)
		if b > a {
			clipped = append(clipped, TimeRange{a, b})
		}
	}
	return mergeRanges(clipped)
}

// reportRanges: captured report timing is immutable; old reports can use
// retained Session evidence. ok is false when unknown.
func reportRanges(report IntervalReport, activity *Activity) ([]TimeRange, bool) {
	if report.Ranges != nil {
		return *report.Ranges, true
	}
	if activity != nil && report.Start >= activity.Start {
		return activeRanges(*activity, report.Start, report.End), true
	}
	return nil, false
}

// savedPeriod: a saved report keeps its original nominal period when live
// settings change.
func savedPeriod(report IntervalReport) (float64, bool) {
	var raw any
	if err := json.Unmarshal([]byte(report.Policy), &raw); err != nil {
		return 0, false
	}
	values, err := zDecode[[]float64](periodPolicy, raw)
	if err != nil || report.Level >= len(values) {
		return 0, false
	}
	period := values[0]
	for _, factor := range values[1 : report.Level+1] {
		period = jsRound(period * factor)
	}
	return period, true
}

// reportPeriods returns each report level's minimum elapsed-time threshold.
func reportPeriods(intervalMs float64, rollupFactors []float64) []float64 {
	periods := []float64{intervalMs}
	period := intervalMs
	for _, factor := range rollupFactors {
		period = jsRound(period * factor)
		periods = append(periods, period)
	}
	return periods
}

// validReportPeriods checks that each report level is reachable before its
// child reports expire.
func validReportPeriods(periods []float64) bool {
	if len(periods) == 0 || periods[0] > 86400000 || len(periods) > 5 {
		return false
	}
	for index, period := range periods {
		previous := 0.0
		if index > 0 {
			previous = periods[index-1]
		}
		if period != math.Trunc(period) || math.Abs(period) > 1<<53-1 || period < MinuteMs || period > HistoryMs || period <= previous {
			return false
		}
	}
	return true
}

// formatPeriod formats a configured report period for display.
func formatPeriod(ms float64) string {
	unit, size := "s", 1000.0
	switch {
	case ms >= 86400000:
		unit, size = "d", 86400000
	case ms >= 3600000:
		unit, size = "h", 3600000
	case ms >= 60000:
		unit, size = "m", 60000
	}
	fixed, _ := strconv.ParseFloat(strconv.FormatFloat(ms/size, 'f', 2, 64), 64)
	return strconv.FormatFloat(fixed, 'f', -1, 64) + unit
}

// formatDuration is a stable human-readable elapsed time.
func formatDuration(ms float64) string {
	seconds := int64(math.Max(0, math.Floor(ms/1000)))
	if seconds < 60 {
		return strconv.FormatInt(seconds, 10) + "s"
	}
	if seconds < 3600 {
		return strconv.FormatInt(seconds/60, 10) + "m " + strconv.FormatInt(seconds%60, 10) + "s"
	}
	return strconv.FormatInt(seconds/3600, 10) + "h " + strconv.FormatInt(seconds%3600/60, 10) + "m"
}
