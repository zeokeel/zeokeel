package queue

import "sort"

// sortClaimed 按 priority DESC, run_at 排序（与领取语句的顺序一致）。
func sortClaimed(js []*Job) {
	sort.SliceStable(js, func(a, b int) bool {
		if js[a].Priority != js[b].Priority {
			return js[a].Priority > js[b].Priority
		}
		return js[a].RunAt.Before(js[b].RunAt)
	})
}
