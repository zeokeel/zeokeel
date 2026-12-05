// Port of DSH packages/experimental/timeline/src/receipts.ts.

package timeline

// taskReceipt snapshots one semantic task batch without reading conversation
// history or model output; nil for a no-op.
func taskReceipt(tree Tree, tasks []Task, patches []TaskPatch, at float64) *TaskReceipt {
	before := map[string]Task{}
	for _, task := range tree.Tasks {
		before[task.ID] = task
	}
	edited := map[string]bool{}
	for _, patch := range patches {
		edited[patch.ID] = true
	}
	changes := []Task{}
	for _, task := range tasks {
		previous, existed := before[task.ID]
		if !edited[task.ID] && !(task.Status == "retired" && (!existed || previous.Status != "retired")) {
			continue
		}
		if !existed || task.Parent != previous.Parent || task.Title != previous.Title ||
			task.Description != previous.Description || task.Status != previous.Status || task.Done != previous.Done ||
			task.TimeShare != previous.TimeShare || stringify(task.Remaining) != stringify(previous.Remaining) ||
			task.Mode != previous.Mode || task.Note != previous.Note || task.Details != previous.Details {
			changes = append(changes, task)
		}
	}
	if len(changes) == 0 {
		return nil
	}
	oldMeasures := measureAll(tree.Tasks, false)
	measures := measureAll(tasks, false)
	parent := changes[0].Parent
	var branch *string
	sameParent := parent != ""
	for _, task := range changes {
		sameParent = sameParent && task.Parent == parent
	}
	if sameParent {
		if index := taskIndex(tasks, string(parent)); index >= 0 {
			branch = ptr(tasks[index].Title)
		}
	}
	receipt := &TaskReceipt{
		Version: 1, Tree: tree.ID, Title: tree.Title, Branch: branch, At: at, PreviousAt: tree.LastTaskUpdate,
		Total: len(changes),
	}
	if root := oldMeasures[""]; root != nil {
		receipt.Before = root.Progress
	}
	if root := measures[""]; root != nil {
		receipt.After = root.Progress
	}
	shown := changes
	if len(shown) > 6 {
		shown = shown[:6]
	}
	for _, task := range shown {
		note := task.Note
		if note == "" {
			note = task.Description
		}
		status := task.Status
		if task.Status != "retired" {
			if measure := measures[task.ID]; measure != nil {
				status = measure.Status
			}
		}
		item := ReceiptTask{ID: task.ID, Title: task.Title, Note: note, Status: status}
		if measure := oldMeasures[task.ID]; measure != nil {
			item.Before = measure.Progress
		}
		if measure := measures[task.ID]; measure != nil {
			item.After = measure.Progress
		} else {
			item.After = task.Done[0] / task.Done[1]
		}
		receipt.Tasks = append(receipt.Tasks, item)
	}
	return receipt
}
