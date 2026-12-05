// Port of DSH packages/experimental/timeline/src/controls.ts.

package timeline

import "math"

// ControlWaitMs: an elapsed wait permits an explicit retry; it never proves
// success or failure.
const ControlWaitMs = 2 * 60000

func sameControlTarget(left, right AnnotationTarget) bool {
	return left.Kind == right.Kind && left.Kind != "report" && right.Kind != "report" &&
		left.Tree == right.Tree && (left.Kind != "task" || (right.Kind == "task" && left.Task == right.Task))
}

// latestControl finds the latest request for the exact tree or task.
func latestControl(annotations []Annotation, target AnnotationTarget) *Annotation {
	for index := len(annotations) - 1; index >= 0; index-- {
		if annotations[index].Control != nil && sameControlTarget(annotations[index].Target, target) {
			return &annotations[index]
		}
	}
	return nil
}

// controlTargetsOverlap checks whether two requests affect any shared branch.
func controlTargetsOverlap(left, right AnnotationTarget, trees []Tree) bool {
	if left.Kind == "report" || right.Kind == "report" || left.Tree != right.Tree {
		return false
	}
	if left.Kind == "tree" || right.Kind == "tree" {
		return true
	}
	var tree *Tree
	for index := range trees {
		if trees[index].ID == left.Tree {
			tree = &trees[index]
			break
		}
	}
	contains := func(parent, child string) bool {
		seen := map[string]bool{}
		id := child
		for id != "" && !seen[id] {
			if id == parent {
				return true
			}
			seen[id] = true
			next := ""
			if tree != nil {
				if index := taskIndex(tree.Tasks, id); index >= 0 {
					next = string(tree.Tasks[index].Parent)
				}
			}
			id = next
		}
		return false
	}
	return contains(left.Task, right.Task) || contains(right.Task, left.Task)
}

// pendingControl finds a request that is still within its confirmation period.
func pendingControl(annotations []Annotation, target AnnotationTarget, trees []Tree, now float64) *Annotation {
	for index := len(annotations) - 1; index >= 0; index-- {
		item := annotations[index]
		if item.Control != nil && item.Control.Outcome == nil && now-item.CreatedAt < ControlWaitMs &&
			controlTargetsOverlap(item.Target, target, trees) {
			return &annotations[index]
		}
	}
	return nil
}

// scopedLeaves derives the addressed leaves rather than treating an
// aggregate paused label as a stopped subtree; ok is false for an unknown task.
func scopedLeaves(tree Tree, target AnnotationTarget) ([]Task, bool) {
	if target.Kind == "task" {
		found := false
		for _, task := range tree.Tasks {
			found = found || (task.ID == target.Task && task.Status != "retired")
		}
		if !found {
			return nil, false
		}
	}
	ids := map[string]bool{}
	if target.Kind == "task" {
		ids[target.Task] = true
	}
	for size := -1; size != len(ids); {
		size = len(ids)
		for _, task := range tree.Tasks {
			if task.Parent != "" && ids[string(task.Parent)] {
				ids[task.ID] = true
			}
		}
	}
	parents := map[Ref]bool{}
	for _, task := range tree.Tasks {
		if task.Status != "retired" {
			parents[task.Parent] = true
		}
	}
	leaves := []Task{}
	for _, task := range tree.Tasks {
		if task.Status != "retired" && !parents[Ref(task.ID)] && (target.Kind == "tree" || ids[task.ID]) {
			leaves = append(leaves, task)
		}
	}
	return leaves, true
}

// reconcileControl: a receipt confirms recorded plan state, never the
// absence of external side effects.
func reconcileControl(annotation Annotation, trees []Tree, at float64) Annotation {
	control, target := annotation.Control, annotation.Target
	if control == nil || target.Kind == "report" || (control.Outcome != nil && control.Outcome.Status != "answered") {
		return annotation
	}
	var leaves []Task
	known := false
	for _, tree := range trees {
		if tree.ID == target.Tree {
			leaves, known = scopedLeaves(tree, target)
			break
		}
	}
	unfinished := []Task{}
	for _, task := range leaves {
		if task.Status != "done" {
			unfinished = append(unfinished, task)
		}
	}
	status := ""
	switch {
	case !known || len(leaves) == 0:
		status = "unavailable"
	case len(unfinished) == 0:
		status = "completed"
	case control.Action == "pause":
		all := true
		for _, task := range unfinished {
			all = all && (task.Status == "paused" || task.Status == "blocked")
		}
		if all {
			status = "applied"
		}
	default:
		for _, task := range unfinished {
			if task.Status == "active" {
				status = "applied"
			}
		}
	}
	if status == "" {
		return annotation
	}
	next := *control
	next.Outcome = &ControlOutcome{Status: status, At: math.Max(annotation.CreatedAt, at)}
	annotation.Control = &next
	return annotation
}
