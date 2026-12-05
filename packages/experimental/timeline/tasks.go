// Port of DSH packages/experimental/timeline/src/tasks.ts (task semantics
// adapted from DeepSeek Harness, MIT).

package timeline

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
)

// ProgressStates are the four categories shown on a segmented progress bar.
var ProgressStates = []string{"done", "active", "pending", "blocked"}

// ProgressPart is one status's weighted share and leaf count.
type ProgressPart struct {
	Fraction float64  `json:"fraction"`
	Leaves   int      `json:"leaves"`
	Titles   []string `json:"titles"`
}

// ProgressParts are weighted shares and leaf counts by displayed status.
type ProgressParts map[string]*ProgressPart

// Measure is weighted completion and an optional visual breakdown.
type Measure struct {
	Progress  float64
	Remaining *float64
	Status    string
	Parts     ProgressParts
}

func emptyParts() ProgressParts {
	parts := ProgressParts{}
	for _, state := range ProgressStates {
		parts[state] = &ProgressPart{Titles: []string{}}
	}
	return parts
}

func remainderState(status string) string {
	if status == "active" || status == "blocked" {
		return status
	}
	return "pending"
}

func taskIndex(tasks []Task, id string) int {
	for index := range tasks {
		if tasks[index].ID == id {
			return index
		}
	}
	return -1
}

// orderedTasks is an insertion-ordered Map<Task['id'], Task>.
type orderedTasks struct {
	order []string
	byID  map[string]Task
}

func newOrderedTasks(tasks []Task) *orderedTasks {
	m := &orderedTasks{byID: map[string]Task{}}
	for _, task := range tasks {
		m.set(task)
	}
	return m
}

func (m *orderedTasks) set(task Task) {
	if _, ok := m.byID[task.ID]; !ok {
		m.order = append(m.order, task.ID)
	}
	m.byID[task.ID] = task
}

func (m *orderedTasks) values() []Task {
	out := make([]Task, len(m.order))
	for index, id := range m.order {
		out[index] = m.byID[id]
	}
	return out
}

// patchTasks applies an atomic patch batch; unknown parents, cycles, and
// invalid groups fail without changing input. source is "edit" or "checkpoint".
func patchTasks(previous []Task, input []TaskPatch, at float64, limit int, source string) ([]Task, error) {
	if source == "" {
		source = "edit"
	}
	patches, err := zDecode[[]TaskPatch](zArray(patchSchema).Min(1).Max(limit), input)
	if err != nil {
		return nil, err
	}
	tasks := newOrderedTasks(previous)
	seen := map[string]bool{}
	for _, patch := range patches {
		if patch.Subtree != nil && *patch.Subtree && (patch.Status == nil || *patch.Status != "retired") {
			return nil, errors.New(`subtree:true requires status:"retired" and a note to retire the branch`)
		}
		if seen[patch.ID] {
			return nil, fmt.Errorf("Duplicate task %s", patch.ID)
		}
		seen[patch.ID] = true
		before, exists := tasks.byID[patch.ID]
		done := [2]float64{0, 1}
		if patch.Done != nil {
			done = *patch.Done
		} else if exists {
			done = before.Done
		}
		if done[0] > done[1] {
			return nil, errors.New("Completed units cannot exceed total units")
		}
		var status string
		switch {
		case patch.Status != nil:
			status = *patch.Status
		case patch.Done == nil:
			status = "pending"
			if exists {
				status = before.Status
			}
		case done[0] == done[1]:
			status = "done"
		case done[0] > 0:
			status = "active"
		default:
			status = "pending"
		}
		note := ""
		if patch.Note != nil {
			note = trimJS(*patch.Note)
		}
		if exists && (patch.Status != nil || patch.Done != nil || patch.Parent.Set || patch.TimeShare != nil || patch.Remaining.Set) && note == "" {
			return nil, fmt.Errorf("Task %s needs a note explaining its change", patch.ID)
		}
		if source == "edit" && (status == "blocked" || status == "paused" || status == "retired") && note == "" && (!exists || before.Status != status) {
			return nil, fmt.Errorf("Task %s needs a reason", patch.ID)
		}
		if exists && before.Status == "retired" && patch.Status == nil {
			return nil, errors.New("Restoring a task needs an explicit status")
		}
		candidate := map[string]any{"id": patch.ID}
		candidate["parent"] = nil
		if patch.Parent.Set {
			candidate["parent"] = refValue(patch.Parent.V)
		} else if exists {
			candidate["parent"] = refValue(before.Parent)
		}
		if patch.Title != nil {
			candidate["title"] = *patch.Title
		} else if exists {
			candidate["title"] = before.Title
		}
		candidate["description"] = pick(patch.Description, exists, before.Description, "")
		candidate["status"] = status
		if status == "done" {
			candidate["done"] = []any{done[1], done[1]}
		} else {
			candidate["done"] = []any{done[0], done[1]}
		}
		switch {
		case patch.TimeShare != nil:
			candidate["timeShare"] = *patch.TimeShare
		case exists:
			candidate["timeShare"] = before.TimeShare
		default:
			candidate["timeShare"] = float64(1)
		}
		switch {
		case status == "done":
			candidate["remaining"] = float64(0)
		case patch.Remaining.Set:
			candidate["remaining"] = floatOrNil(patch.Remaining.V)
		case exists:
			candidate["remaining"] = floatOrNil(before.Remaining)
		default:
			candidate["remaining"] = nil
		}
		candidate["mode"] = pick(patch.Mode, exists, before.Mode, "serial")
		candidate["note"] = pick(patch.Note, exists, before.Note, "")
		candidate["details"] = pick(patch.Details, exists, before.Details, "")
		candidate["priority"] = nil
		candidate["history"] = []TaskRevision{}
		candidate["createdAt"] = at
		if exists {
			candidate["priority"] = refValue(before.Priority)
			candidate["history"] = before.History
			candidate["createdAt"] = before.CreatedAt
		}
		candidate["updatedAt"] = at
		task, err := zDecode[Task](taskSchema, candidate)
		if err != nil {
			return nil, err
		}
		if task.History == nil {
			task.History = []TaskRevision{}
		}
		if status == "pending" && task.Done[0] != 0 {
			return nil, errors.New("Pending tasks cannot have completed units")
		}
		if status == "done" && patch.Remaining.Set && (patch.Remaining.V == nil || *patch.Remaining.V != 0) {
			return nil, errors.New("Done tasks have no remaining work")
		}
		tasks.set(task)
	}
	if len(tasks.order) > limit {
		return nil, fmt.Errorf("At most %d tasks per tree", limit)
	}
	parentOf := func(id string) (Ref, error) {
		ancestor, ok := tasks.byID[id]
		if !ok {
			return "", fmt.Errorf("Unknown parent %s", id)
		}
		return ancestor.Parent, nil
	}
	for _, task := range tasks.values() {
		ancestors := map[string]bool{task.ID: true}
		parent := task.Parent
		for parent != "" {
			if ancestors[string(parent)] {
				return nil, errors.New("Task tree contains a cycle")
			}
			ancestors[string(parent)] = true
			if parent, err = parentOf(string(parent)); err != nil {
				return nil, err
			}
		}
	}
	for _, patch := range patches {
		if patch.Status == nil || *patch.Status != "retired" || patch.Subtree == nil || !*patch.Subtree {
			continue
		}
		for _, task := range tasks.values() {
			parent := task.Parent
			for parent != "" {
				if string(parent) == patch.ID {
					task.Status = "retired"
					task.UpdatedAt = at
					tasks.set(task)
					break
				}
				if parent, err = parentOf(string(parent)); err != nil {
					return nil, err
				}
			}
		}
	}
	for _, id := range tasks.order {
		task := tasks.byID[id]
		if task.Status == "retired" {
			continue
		}
		if task.Parent != "" {
			if parent, ok := tasks.byID[string(task.Parent)]; ok && parent.Status == "retired" {
				return nil, errors.New("Retire the subtree or move its children")
			}
		}
		hasChildren := false
		for _, child := range tasks.values() {
			if string(child.Parent) == task.ID && child.Status != "retired" {
				hasChildren = true
				break
			}
		}
		if !hasChildren {
			continue
		}
		for _, patch := range patches {
			if patch.ID == task.ID {
				if patch.Done != nil || patch.Remaining.Set || patch.Status != nil {
					return nil, fmt.Errorf("Group %s derives progress and status from children. Keep the group; retry with state changes only on its leaves.", task.ID)
				}
				break
			}
		}
		task.Done = [2]float64{0, 1}
		task.Remaining = nil
		tasks.set(task)
	}
	result := tasks.values()
	measures := measureAll(result, false)
	for index, task := range result {
		if measure, ok := measures[task.ID]; ok && measure.Status != task.Status {
			result[index].Status = measure.Status
		}
	}
	return result, nil
}

func refValue(ref Ref) any {
	if ref == "" {
		return nil
	}
	return string(ref)
}

func floatOrNil(value *float64) any {
	if value == nil {
		return nil
	}
	return *value
}

func pick(value *string, exists bool, before, fallback string) string {
	if value != nil {
		return *value
	}
	if exists {
		return before
	}
	return fallback
}

// revisionSnapshot is the comparable part of a revision.
type revisionSnapshot struct {
	Parent      Ref        `json:"parent"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Status      string     `json:"status"`
	Progress    float64    `json:"progress"`
	Done        [2]float64 `json:"done"`
	Weight      float64    `json:"weight"`
	Note        string     `json:"note"`
	Details     string     `json:"details"`
	Priority    Ref        `json:"priority"`
}

// recordTaskHistory captures semantic edits, including derived group progress,
// in the same durable task write.
func recordTaskHistory(previous, tasks []Task, at float64) []Task {
	before := map[string]Task{}
	for _, task := range previous {
		before[task.ID] = task
	}
	oldMeasures := measureAll(previous, false)
	measures := measureAll(tasks, false)
	snapshot := func(task Task, measure *Measure) revisionSnapshot {
		status := task.Status
		progress := task.Done[0] / task.Done[1]
		if measure != nil {
			progress = measure.Progress
			if task.Status != "retired" {
				status = measure.Status
			}
		}
		return revisionSnapshot{
			Parent: task.Parent, Title: task.Title, Description: task.Description, Status: status,
			Progress: progress, Done: task.Done, Weight: task.TimeShare, Note: task.Note, Priority: task.Priority,
		}
	}
	out := make([]Task, len(tasks))
	for index, task := range tasks {
		old, hasOld := before[task.ID]
		current := snapshot(task, measures[task.ID])
		history := task.History
		oldDetails := ""
		var prior *revisionSnapshot
		if hasOld {
			history = old.History
			oldDetails = old.Details
			value := snapshot(old, oldMeasures[old.ID])
			prior = &value
		}
		detailsChanged := task.Details != oldDetails
		if !detailsChanged && prior != nil && stringify(current) == stringify(*prior) {
			task.History = history
			out[index] = task
			continue
		}
		details := ""
		if detailsChanged {
			details = jsSlice(task.Details, 400)
		}
		var previousProgress *float64
		if prior != nil {
			previousProgress = ptr(prior.Progress)
		}
		next := make([]TaskRevision, 0, len(history)+1)
		next = append(next, history...)
		next = append(next, TaskRevision{
			Parent: current.Parent, Title: current.Title, Description: current.Description, Status: current.Status,
			Progress: current.Progress, Done: current.Done, Weight: current.Weight, Note: current.Note,
			Details: details, Priority: current.Priority, At: at, PreviousProgress: previousProgress,
		})
		task.History = next
		out[index] = task
	}
	return out
}

// prioritiesOf: user priority applies to a subtree; an explicit child priority
// overrides its parent.
func prioritiesOf(tasks []Task) map[string]Ref {
	byID := map[string]Task{}
	for _, task := range tasks {
		byID[task.ID] = task
	}
	result := map[string]Ref{}
	var visit func(task Task) Ref
	visit = func(task Task) Ref {
		if priority, ok := result[task.ID]; ok {
			return priority
		}
		priority := task.Priority
		if priority == "" {
			if parent, ok := byID[string(task.Parent)]; ok && task.Parent != "" {
				priority = visit(parent)
			}
		}
		result[task.ID] = priority
		return priority
	}
	for _, task := range tasks {
		visit(task)
	}
	return result
}

// PrioritizedTask is one eligible leaf in the next-work queue.
type PrioritizedTask struct {
	Tree     string `json:"tree"`
	Task     string `json:"task"`
	Title    string `json:"title"`
	Priority string `json:"priority"`
	Status   string `json:"status"`
}

// prioritizedTasks keeps the next-work queue short and excludes completed or
// deliberately unavailable work. limit 0 is the default 12.
func prioritizedTasks(trees []Tree, limit int) []PrioritizedTask {
	if limit == 0 {
		limit = 12
	}
	result := []PrioritizedTask{}
	for _, tree := range trees {
		priorities := prioritiesOf(tree.Tasks)
		parents := map[Ref]bool{}
		for _, task := range tree.Tasks {
			if task.Status != "retired" {
				parents[task.Parent] = true
			}
		}
		for _, task := range tree.Tasks {
			if parents[Ref(task.ID)] || (task.Status != "active" && task.Status != "pending") {
				continue
			}
			priority := priorities[task.ID]
			if priority == "" {
				continue
			}
			result = append(result, PrioritizedTask{Tree: tree.ID, Task: task.ID, Title: task.Title, Priority: string(priority), Status: task.Status})
		}
	}
	sort.SliceStable(result, func(a, b int) bool { return strings.Compare(result[a].Priority, result[b].Priority) < 0 })
	if len(result) > limit {
		result = result[:limit]
	}
	return result
}

// measureAll measures each leaf and group once, including the virtual root at "".
func measureAll(tasks []Task, withParts bool) map[string]*Measure {
	children := map[Ref][]Task{}
	for _, task := range tasks {
		if task.Status == "retired" {
			continue
		}
		children[task.Parent] = append(children[task.Parent], task)
	}
	result := map[string]*Measure{}
	var visit func(id Ref, mode string) *Measure
	visit = func(id Ref, mode string) *Measure {
		rows, ok := children[id]
		if !ok {
			return nil
		}
		type entry struct {
			task  Task
			value *Measure
		}
		values := make([]entry, len(rows))
		for index, task := range rows {
			value := visit(Ref(task.ID), task.Mode)
			if value == nil {
				value = &Measure{Status: task.Status}
				if task.Status == "done" {
					value.Progress = 1
					value.Remaining = ptr(0.0)
				} else {
					value.Progress = task.Done[0] / task.Done[1]
					value.Remaining = task.Remaining
				}
			}
			if withParts && value.Parts == nil {
				value.Parts = emptyParts()
				value.Parts["done"].Fraction = value.Progress
				value.Parts[remainderState(value.Status)].Fraction = 1 - value.Progress
				state := remainderState(value.Status)
				if value.Status == "done" {
					state = "done"
				}
				value.Parts[state].Leaves = 1
				value.Parts[state].Titles = []string{task.Title}
			}
			result[task.ID] = value
			values[index] = entry{task: task, value: value}
		}
		largest := math.Inf(-1)
		for _, task := range rows {
			largest = math.Max(largest, task.TimeShare)
		}
		total := 0.0
		for _, item := range values {
			total += item.task.TimeShare / largest
		}
		has := func(state string) bool {
			for _, item := range values {
				if item.value.Status == state {
					return true
				}
			}
			return false
		}
		allDone := true
		for _, item := range values {
			allDone = allDone && item.value.Status == "done"
		}
		status := "pending"
		switch {
		case allDone:
			status = "done"
		case has("active"):
			status = "active"
		case has("blocked"):
			status = "blocked"
		case has("paused"):
			status = "paused"
		}
		value := &Measure{Status: status}
		if status == "done" {
			value.Progress = 1
		} else {
			sum := 0.0
			for _, item := range values {
				sum += item.task.TimeShare / largest * item.value.Progress
			}
			value.Progress = math.Min(0.9999, sum/total)
		}
		unknown := false
		durations := make([]float64, len(values))
		for index, item := range values {
			if item.value.Remaining == nil {
				unknown = true
			} else {
				durations[index] = *item.value.Remaining
			}
		}
		if !unknown {
			if mode == "parallel" {
				largestDuration := math.Inf(-1)
				for _, duration := range durations {
					largestDuration = math.Max(largestDuration, duration)
				}
				value.Remaining = ptr(largestDuration)
			} else {
				sum := 0.0
				for _, duration := range durations {
					sum += duration
				}
				value.Remaining = ptr(sum)
			}
		}
		if withParts {
			parts := emptyParts()
			for _, item := range values {
				for _, state := range ProgressStates {
					part := item.value.Parts[state]
					parts[state].Fraction += item.task.TimeShare / largest / total * part.Fraction
					parts[state].Leaves += part.Leaves
					room := 6 - len(parts[state].Titles)
					if room > len(part.Titles) {
						room = len(part.Titles)
					}
					if room > 0 {
						parts[state].Titles = append(parts[state].Titles, part.Titles[:room]...)
					}
				}
			}
			parts["done"].Fraction = value.Progress
			rest := parts["active"].Fraction + parts["pending"].Fraction + parts["blocked"].Fraction
			for _, state := range []string{"active", "pending", "blocked"} {
				if rest == 0 {
					parts[state].Fraction = 0
				} else {
					parts[state].Fraction = parts[state].Fraction / rest * (1 - value.Progress)
				}
			}
			if rest == 0 {
				parts[remainderState(status)].Fraction = 1 - value.Progress
			}
			value.Parts = parts
		}
		result[string(id)] = value
		return value
	}
	visit("", "serial")
	return result
}

// sameJSON is `JSON.stringify(a) === JSON.stringify(b)`.
func sameJSON(a, b any) bool {
	if reflect.DeepEqual(a, b) {
		return true
	}
	return stringify(a) == stringify(b)
}
