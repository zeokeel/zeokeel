// Port of DSH packages/experimental/timeline/src/checkpoint.ts.

package timeline

import (
	"encoding/json"
	"errors"
	"math"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// CheckpointBytes is the maximum encoded size of an imported task tree.
const CheckpointBytes = 2 * 1024 * 1024

var (
	checkpointTaskSchema = zObject(
		zF("id", taskIDSchema),
		zF("parent", zOptional(zNullable(taskIDSchema))),
		zF("title", zStr().Trim().Min(1).Max(120)),
		zF("description", zOptional(zStr().Max(320))),
		zF("status", zOptional(zEnum(Statuses...))),
		zF("done", zOptional(zTuple(zNum().Nonnegative(), zNum().Positive()))),
		zF("weight", zOptional(zNum().Positive())),
		zF("note", zOptional(zStr().Max(400))),
		zF("details", zOptional(zStr().Max(4000))),
		zF("priority", zOptional(prioritySchema)),
		zF("history", zOptional(zArray(taskRevisionSchema))),
	).Strict()
	checkpointDiscussionSchema = zObject(
		zF("task", zOptional(taskIDSchema)),
		zF("text", annotationTextSchema),
		zF("createdAt", zOptional(timestampSchema)),
		zF("reply", zOptional(zObject(zF("text", annotationTextSchema), zF("createdAt", zOptional(timestampSchema))).Strict())),
	).Strict()
	checkpointSchema = zObject(
		zF("format", zLiteral("dsh-timeline-tree")),
		zF("version", zLiteral(float64(1))),
		zF("title", zStr().Trim().Min(1).Max(120)),
		zF("description", zOptional(zStr().Max(320))),
		zF("elapsedMs", zOptional(zNum().Nonnegative().Max(1<<53-1))),
		zF("tasks", zArray(checkpointTaskSchema).Max(1000)),
		zF("discussions", zOptional(zArray(checkpointDiscussionSchema).Max(10000))),
		zF("metadata", zOptional(zRecord(zJSON()))),
	).Strict()
)

// CheckpointReply is a saved reply in a portable discussion.
type CheckpointReply struct {
	Text      string   `json:"text"`
	CreatedAt *float64 `json:"createdAt,omitempty"`
}

// CheckpointDiscussion is one portable discussion.
type CheckpointDiscussion struct {
	Task      string           `json:"task,omitempty"`
	Text      string           `json:"text"`
	CreatedAt *float64         `json:"createdAt,omitempty"`
	Reply     *CheckpointReply `json:"reply,omitempty"`
}

// CheckpointTask is one task in canonical portable form.
type CheckpointTask struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Parent      string         `json:"parent,omitempty"`
	Description string         `json:"description,omitempty"`
	Status      string         `json:"status,omitempty"`
	Done        *[2]float64    `json:"done,omitempty"`
	Weight      *float64       `json:"weight,omitempty"`
	Note        string         `json:"note,omitempty"`
	Details     string         `json:"details,omitempty"`
	Priority    string         `json:"priority,omitempty"`
	History     []TaskRevision `json:"history,omitempty"`
}

// CheckpointJSON is the canonical readable checkpoint.
type CheckpointJSON struct {
	Format      string                 `json:"format"`
	Version     int                    `json:"version"`
	Title       string                 `json:"title"`
	Description string                 `json:"description,omitempty"`
	ElapsedMs   float64                `json:"elapsedMs,omitempty"`
	Tasks       []CheckpointTask       `json:"tasks"`
	Discussions []CheckpointDiscussion `json:"discussions,omitempty"`
	Metadata    *sf.Object             `json:"metadata,omitempty"`
}

type checkpointData struct {
	Title       string
	Description *string
	ElapsedMs   *float64
	Discussions []CheckpointDiscussion
	Metadata    *sf.Object
}

// Checkpoint is portable version-one plan data, independent of Session
// storage and plugin versions.
type Checkpoint struct {
	data  checkpointData
	Tasks []Task
}

var errCheckpointSize = errors.New("Timeline checkpoint exceeds 2 MiB")

// CheckpointFromString validates a UTF-8-sized JSON file and its complete task
// graph before any write.
func CheckpointFromString(text string) (*Checkpoint, error) {
	if len(text) > CheckpointBytes {
		return nil, errCheckpointSize
	}
	value, err := sf.ParseJSON([]byte(text))
	if err != nil {
		return nil, err
	}
	return CheckpointFromJSON(value)
}

type parsedCheckpointTask struct {
	ID          string          `json:"id"`
	Parent      Maybe[Ref]      `json:"parent,omitzero"`
	Title       string          `json:"title"`
	Description *string         `json:"description,omitempty"`
	Status      *string         `json:"status,omitempty"`
	Done        *[2]float64     `json:"done,omitempty"`
	Weight      *float64        `json:"weight,omitempty"`
	Note        *string         `json:"note,omitempty"`
	Details     *string         `json:"details,omitempty"`
	Priority    Maybe[Ref]      `json:"priority,omitzero"`
	History     *[]TaskRevision `json:"history,omitempty"`
}

// CheckpointFromJSON normalizes file values through the same graph and
// progress checks as task edits.
func CheckpointFromJSON(input any) (*Checkpoint, error) {
	parsed, err := zParse(checkpointSchema, input)
	if err != nil {
		detail := ""
		if issue, ok := err.(*zIssue); ok {
			if len(issue.Path) > 0 {
				detail = " (" + zPath(issue.Path) + ")"
			}
			detail += ": " + issue.Message
		}
		return nil, errors.New("Invalid Timeline checkpoint" + detail)
	}
	object := parsed.(*sf.Object)
	var decoded struct {
		Title       string                 `json:"title"`
		Description *string                `json:"description"`
		ElapsedMs   *float64               `json:"elapsedMs"`
		Tasks       []parsedCheckpointTask `json:"tasks"`
		Discussions []CheckpointDiscussion `json:"discussions"`
	}
	raw, err := sf.MarshalJS(object)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, err
	}
	data := checkpointData{Title: decoded.Title, Description: decoded.Description, ElapsedMs: decoded.ElapsedMs, Discussions: decoded.Discussions}
	if metadata, ok := sf.AsObject(object.At("metadata")); ok {
		data.Metadata = metadata
	}
	type meta struct {
		priority Ref
		history  []TaskRevision
	}
	metadata := map[string]meta{}
	patches := make([]TaskPatch, len(decoded.Tasks))
	for index, task := range decoded.Tasks {
		history := []TaskRevision{}
		if task.History != nil {
			history = *task.History
		}
		metadata[task.ID] = meta{priority: task.Priority.V, history: history}
		patches[index] = TaskPatch{
			ID: task.ID, Parent: task.Parent, Title: &task.Title, Description: task.Description, Status: task.Status,
			Done: task.Done, TimeShare: task.Weight, Note: task.Note, Details: task.Details,
		}
	}
	tasks := []Task{}
	if len(decoded.Tasks) > 0 {
		patched, err := patchTasks(nil, patches, 0, 1000, "checkpoint")
		if err != nil {
			return nil, err
		}
		for _, task := range patched {
			saved := metadata[task.ID]
			task.Priority, task.History = saved.priority, saved.history
			tasks = append(tasks, task)
		}
	}
	for _, note := range data.Discussions {
		if note.Task != "" && taskIndex(tasks, note.Task) < 0 {
			return nil, errors.New("Timeline checkpoint discussion refers to an unknown task")
		}
	}
	return &Checkpoint{data: data, Tasks: tasks}, nil
}

// CheckpointFromTree exports one acknowledged tree and its ordinary user
// discussions without live requests. pluginVersion "" is unknown.
func CheckpointFromTree(tree Tree, annotations []Annotation, now float64, sessionID, pluginVersion string) *Checkpoint {
	done := true
	last := tree.CreatedAt
	for _, task := range tree.Tasks {
		done = done && (task.Status == "done" || task.Status == "retired")
		last = math.Max(last, task.UpdatedAt)
	}
	end := now
	if done {
		end = last
	}
	data := checkpointData{Title: tree.Title, ElapsedMs: ptr(math.Max(0, end-tree.CreatedAt)), Discussions: []CheckpointDiscussion{}}
	if tree.Description != "" {
		data.Description = ptr(tree.Description)
	}
	metadata := sf.NewObject("plugin", PackageName)
	if pluginVersion != "" {
		metadata.Set("pluginVersion", pluginVersion)
	}
	metadata.Set("exportedAt", isoString(now))
	metadata.Set("sourceSessionId", sessionID)
	metadata.Set("sourceTreeId", tree.ID)
	metadata.Set("treeCreatedAt", isoString(tree.CreatedAt))
	metadata.Set("lastTaskUpdatedAt", isoString(last))
	data.Metadata = metadata
	for _, note := range annotations {
		if note.Control != nil || note.Target.Kind == "report" || note.Target.Tree != tree.ID {
			continue
		}
		discussion := CheckpointDiscussion{Text: note.Text, CreatedAt: ptr(note.CreatedAt)}
		if note.Target.Kind == "task" {
			discussion.Task = note.Target.Task
		}
		if note.Reply != nil {
			discussion.Reply = &CheckpointReply{Text: note.Reply.Text, CreatedAt: ptr(note.Reply.CreatedAt)}
		}
		data.Discussions = append(data.Discussions, discussion)
	}
	tasks := make([]Task, len(tree.Tasks))
	for index, task := range tree.Tasks {
		task.History = append([]TaskRevision{}, task.History...)
		tasks[index] = task
	}
	return &Checkpoint{data: data, Tasks: tasks}
}

// ToJSON returns canonical readable fields; empty text, default values and
// inert metadata are omitted.
func (c *Checkpoint) ToJSON() CheckpointJSON {
	parents := map[Ref]bool{}
	for _, task := range c.Tasks {
		if task.Status != "retired" {
			parents[task.Parent] = true
		}
	}
	out := CheckpointJSON{Format: "dsh-timeline-tree", Version: 1, Title: c.data.Title, Tasks: []CheckpointTask{}}
	if c.data.Description != nil {
		out.Description = *c.data.Description
	}
	if c.data.ElapsedMs != nil {
		out.ElapsedMs = *c.data.ElapsedMs
	}
	for _, task := range c.Tasks {
		item := CheckpointTask{
			ID: task.ID, Title: task.Title, Parent: string(task.Parent), Description: task.Description,
			Note: task.Note, Details: task.Details, Priority: string(task.Priority), History: task.History,
		}
		group := parents[Ref(task.ID)]
		if !group && task.Status != "pending" {
			item.Status = task.Status
		}
		if !group && !(task.Done[0] == 0 && task.Done[1] == 1) {
			item.Done = ptr(task.Done)
		}
		if task.TimeShare != 1 {
			item.Weight = ptr(task.TimeShare)
		}
		out.Tasks = append(out.Tasks, item)
	}
	if len(c.data.Discussions) > 0 {
		out.Discussions = c.data.Discussions
	}
	return out
}

// String encodes a checkpoint that the same bounded reader can import.
func (c *Checkpoint) String() (string, error) {
	value := c.ToJSON()
	value.Metadata = c.data.Metadata
	text := stringifyIndent(value) + "\n"
	if len(text) > CheckpointBytes {
		return "", errCheckpointSize
	}
	return text, nil
}

// RestoredCheckpoint is the restored tree, notes, and unfinished work.
type RestoredCheckpoint struct {
	Tree        Tree
	Annotations []Annotation
	Resume      []string
}

// Restore creates detached local identities; imported active leaves wait for
// an explicit continuation.
func (c *Checkpoint) Restore(id string, now float64) (RestoredCheckpoint, error) {
	saved := cloneTasks(c.Tasks)
	parents := map[Ref]bool{}
	for _, task := range c.Tasks {
		if task.Status != "retired" {
			parents[task.Parent] = true
		}
	}
	active := []Task{}
	for _, task := range c.Tasks {
		if !parents[Ref(task.ID)] && task.Status == "active" {
			active = append(active, task)
		}
	}
	paused := saved
	if len(active) > 0 {
		patches := make([]TaskPatch, len(active))
		for index, task := range active {
			note := task.Note
			if note == "" {
				note = "Imported checkpoint; awaiting continuation."
			}
			patches[index] = TaskPatch{ID: task.ID, Status: ptr("paused"), Note: ptr(note)}
		}
		var err error
		if paused, err = patchTasks(saved, patches, now, 1000, ""); err != nil {
			return RestoredCheckpoint{}, err
		}
	}
	tasks := recordTaskHistory(saved, paused, now)
	for index := range tasks {
		tasks[index].CreatedAt, tasks[index].UpdatedAt = now, now
	}
	selected, err := zParse(treeIDSchema, id)
	if err != nil {
		return RestoredCheckpoint{}, err
	}
	treeID := selected.(string)
	description := ""
	if c.data.Description != nil {
		description = *c.data.Description
	}
	elapsed := 0.0
	if c.data.ElapsedMs != nil {
		elapsed = *c.data.ElapsedMs
	}
	restored := RestoredCheckpoint{
		Tree:        Tree{ID: treeID, Title: c.data.Title, Description: description, Tasks: tasks, CreatedAt: math.Max(0, now-elapsed)},
		Annotations: []Annotation{},
		Resume:      []string{},
	}
	for _, note := range c.data.Discussions {
		annotation := Annotation{ID: newID("note", ""), Target: AnnotationTarget{Kind: "tree", Tree: treeID}, Text: note.Text, CreatedAt: now}
		if note.Task != "" {
			annotation.Target = AnnotationTarget{Kind: "task", Tree: treeID, Task: note.Task}
		}
		if note.CreatedAt != nil {
			annotation.CreatedAt = *note.CreatedAt
		}
		if note.Reply != nil {
			annotation.Reply = &Reply{Text: note.Reply.Text, CreatedAt: now}
			if note.Reply.CreatedAt != nil {
				annotation.Reply.CreatedAt = *note.Reply.CreatedAt
			}
		}
		restored.Annotations = append(restored.Annotations, annotation)
	}
	for _, task := range active {
		restored.Resume = append(restored.Resume, task.ID)
	}
	return restored, nil
}

func cloneTasks(tasks []Task) []Task {
	out := make([]Task, len(tasks))
	for index, task := range tasks {
		task.History = append([]TaskRevision{}, task.History...)
		if task.Remaining != nil {
			task.Remaining = ptr(*task.Remaining)
		}
		out[index] = task
	}
	return out
}
