// Port of DSH packages/experimental/timeline/src/records.ts: shared durable
// data and legacy Session record readers.
//
// Go structs list their members in the order DSH writes them, so a record
// marshals to the same JSON bytes DSH appends to the Session log.

package timeline

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func idSchema() *zString { return zStr().Trim().Min(1).Max(80) }

var (
	// taskIDSchema validates an agent-assigned identifier within a tree.
	taskIDSchema = idSchema()
	// treeIDSchema validates a host-assigned task tree identifier.
	treeIDSchema = idSchema()
	// reportIDSchema validates a report identifier.
	reportIDSchema = idSchema()
)

// Statuses are the status values accepted in saved task data.
var Statuses = []string{"pending", "active", "paused", "blocked", "done", "retired"}

// Priorities are the priority values the user can choose.
var Priorities = []string{"P0", "P1", "P2", "P3"}

var (
	prioritySchema      = zNullable(zEnum(Priorities...))
	treeTargetSchema    = zObject(zF("kind", zLiteral("tree")), zF("tree", treeIDSchema)).Strict()
	taskTargetSchema    = zObject(zF("kind", zLiteral("task")), zF("tree", treeIDSchema), zF("task", taskIDSchema)).Strict()
	reportTargetSchema  = zObject(zF("kind", zLiteral("report")), zF("report", reportIDSchema)).Strict()
	controlTargetSchema = zDiscriminated("kind", treeTargetSchema, taskTargetSchema)
	// annotationTargetSchema validates the tree, task, or report linked to a note.
	annotationTargetSchema = zDiscriminated("kind", treeTargetSchema, taskTargetSchema, reportTargetSchema)
	// annotationIDSchema validates current and historical note identifiers.
	annotationIDSchema = zUnion(zUUID(), zStr().Regex(regexp.MustCompile(`^note-[0-9a-f]{16}$`)))
	// annotationTextSchema validates the body of a user note or agent reply.
	annotationTextSchema = zStr().Trim().Min(1).Max(4000)
	// timestampSchema validates a wall clock timestamp in milliseconds.
	timestampSchema       = zNum().Nonnegative().Max(8640000000000000)
	controlActionSchema   = zEnum("pause", "resume")
	controlDeliverySchema = zEnum("sending", "accepted", "unknown")
	controlSchema         = zObject(
		zF("action", controlActionSchema),
		zF("delivery", controlDeliverySchema),
		zF("outcome", zNullable(zObject(
			zF("status", zEnum("applied", "completed", "unavailable", "answered", "superseded")),
			zF("at", zNum().Nonnegative()),
		).Strict())),
	).Strict()
	// annotationSchema validates a saved discussion and its optional work request.
	annotationSchema = zObject(
		zF("id", annotationIDSchema),
		zF("target", annotationTargetSchema),
		zF("text", annotationTextSchema),
		zF("createdAt", timestampSchema),
		zF("reply", zNullable(zObject(zF("text", annotationTextSchema), zF("createdAt", timestampSchema)).Strict())),
		zF("control", zOptional(controlSchema)),
	).Strict().Refine(func(annotation *sf.Object) bool {
		if !annotation.Has("control") {
			return true
		}
		target, _ := sf.AsObject(annotation.At("target"))
		return target.At("kind") != "report"
	}, "Control requests address a task or tree")

	taskStateSchema = zObject(
		zF("id", taskIDSchema),
		zF("parent", zNullable(taskIDSchema)),
		zF("title", zStr().Trim().Min(1).Max(120)),
		zF("description", zStr().Max(320)),
		zF("status", zEnum(Statuses...)),
		zF("done", zTuple(zNum().Nonnegative(), zNum().Positive())),
		zF("timeShare", zNum().Positive()),
		zF("remaining", zNullable(zNum().Nonnegative())),
		zF("mode", zEnum("serial", "parallel")),
		zF("note", zStr().Max(400)),
		zF("details", zStr().Max(4000)),
		zF("priority", zDefault(prioritySchema, func() any { return nil })),
		zF("createdAt", zNum()),
		zF("updatedAt", zNum()),
	).Strict()
	// taskRevisionSchema validates one entry in a task's edit history.
	taskRevisionSchema = taskStateSchema.
				Omit("id", "createdAt", "updatedAt", "timeShare", "remaining", "mode").
				Extend(
			zF("at", timestampSchema),
			zF("progress", zNum().Min(0).Max(1)),
			zF("previousProgress", zNullable(zNum().Min(0).Max(1))),
			zF("weight", zNum().Positive()),
		)
	// taskSchema validates one task in the saved plan.
	taskSchema = taskStateSchema.Extend(zF("history", zDefault(zArray(taskRevisionSchema), func() any { return []any{} })))
	// patchSchema validates partial updates to one task.
	patchSchema = taskSchema.Omit("createdAt", "updatedAt", "priority", "history").Partial().
			Extend(zF("id", taskIDSchema), zF("subtree", zOptional(zBool()))).Strict()
	// treeSchema validates a tree and its task records.
	treeSchema = zObject(
		zF("id", treeIDSchema),
		zF("title", zStr().Trim().Min(1).Max(120)),
		zF("description", zStr().Max(320)),
		zF("tasks", zArray(taskSchema)),
		zF("createdAt", zNum()),
		zF("lastTaskUpdate", zOptional(timestampSchema)),
	).Strict()
	// taskReceiptSchema: bounded, replayable UI data.
	taskReceiptSchema = zObject(
		zF("version", zLiteral(float64(1))),
		zF("tree", treeIDSchema),
		zF("title", zStr().Min(1).Max(120)),
		zF("branch", zNullable(zStr().Max(120))),
		zF("at", timestampSchema),
		zF("previousAt", zNullable(timestampSchema)),
		zF("before", zNum().Min(0).Max(1)),
		zF("after", zNum().Min(0).Max(1)),
		zF("total", zNum().Int().Positive().Max(1000)),
		zF("tasks", zArray(zObject(
			zF("id", taskIDSchema),
			zF("title", zStr().Min(1).Max(120)),
			zF("note", zStr().Max(400)),
			zF("status", zEnum(Statuses...)),
			zF("before", zNum().Min(0).Max(1)),
			zF("after", zNum().Min(0).Max(1)),
		).Strict()).Min(1).Max(6)),
	).Strict().Refine(func(receipt *sf.Object) bool {
		total, _ := sf.AsNumber(receipt.At("total"))
		tasks, _ := sf.AsArray(receipt.At("tasks"))
		return total >= float64(len(tasks))
	}, "Invalid input")
	summaryItemSchema = zStr().Trim().Min(1).Max(600)
	// summarySchema: compact progress-check-style content.
	summarySchema = zObject(
		zF("progress", zArray(summaryItemSchema).Min(1).Max(4)),
		zF("uncertainties", zArray(summaryItemSchema).Max(5)),
		zF("userActions", zArray(summaryItemSchema).Max(5)),
	).Strict()
	timeRangeSchema = zTuple(zNum(), zNum()).Refine(func(items []any) bool {
		return items[1].(float64) > items[0].(float64)
	})
	// activitySchema: host-only turn timing retained for report generation.
	activitySchema = zObject(
		zF("start", zNum()),
		zF("olderWorkMs", zNum().Nonnegative()),
		zF("ranges", zArray(timeRangeSchema)),
		zF("open", zNullable(zNum())),
	)
	// reportSchema validates a saved interval or rollup report.
	reportSchema = zObject(
		zF("id", reportIDSchema),
		zF("level", zNum().Int().Min(0).Max(4)),
		zF("start", timestampSchema),
		zF("end", timestampSchema),
		zF("createdAt", zOptional(timestampSchema)),
		zF("policy", zStr()),
		zF("children", zArray(reportIDSchema)),
		zF("source", zEnum("model", "no-activity")),
		zF("toolCount", zNum().Int().Nonnegative()),
		zF("covered", zNum().Int().Nonnegative()),
		zF("contextSeq", zNum().Int().Nonnegative()),
		zF("workMs", zOptional(zNum().Nonnegative())),
		zF("ranges", zOptional(zArray(timeRangeSchema))),
		zF("summary", summarySchema),
	).Strict().Refine(func(report *sf.Object) bool {
		ranges, ok := sf.AsArray(report.At("ranges"))
		if !ok {
			return true
		}
		start, _ := sf.AsNumber(report.At("start"))
		end, _ := sf.AsNumber(report.At("end"))
		for _, item := range ranges {
			pair := item.([]any)
			if pair[0].(float64) < start || pair[1].(float64) > end {
				return false
			}
		}
		return true
	}, "Work ranges must stay inside report coverage")
	// viewSchema validates Timeline state sent to the client.
	viewSchema = zObject(
		zF("trees", zArray(treeSchema)),
		zF("annotations", zDefault(zArray(annotationSchema), func() any { return []any{} })),
		zF("activeTreeId", zNullable(treeIDSchema)),
		zF("reports", zArray(reportSchema)),
		zF("error", zNullable(zStr())),
	)
	// importContinuationSchema: import continuation admitted through the normal user inbox.
	importContinuationSchema = zObject(zF("id", zUUID()), zF("text", zStr().Min(1)))
	// treeRecordSchema validates a saved task tree update.
	treeRecordSchema = zObject(
		zF("version", zLiteral(float64(1))),
		zF("sessionId", zStr()),
		zF("callId", zStr()),
		zF("tree", treeSchema),
		zF("receipt", zOptional(zNullable(taskReceiptSchema))),
	)
	// importRecordSchema validates an imported tree and its discussions.
	importRecordSchema = treeRecordSchema.Extend(
		zF("annotations", zArray(annotationSchema)),
		zF("prepared", zOptional(zLiteral(true))),
		zF("continuation", zOptional(importContinuationSchema)),
	)
	importReadySchema = zObject(
		zF("version", zLiteral(float64(1))),
		zF("sessionId", zStr()),
		zF("callId", zStr()),
	)
	removalRecordSchema   = zObject(zF("version", zLiteral(float64(1))), zF("sessionId", zStr()), zF("treeId", treeIDSchema))
	selectionRecordSchema = zObject(
		zF("version", zLiteral(float64(1))), zF("sessionId", zStr()), zF("callId", zStr()), zF("treeId", treeIDSchema),
	)
	annotationRecordSchema = zObject(
		zF("version", zLiteral(float64(1))), zF("sessionId", zStr()), zF("annotation", annotationSchema),
	)
	replyRecordSchema = zObject(
		zF("version", zLiteral(float64(1))), zF("sessionId", zStr()), zF("id", annotationIDSchema),
		zF("text", annotationTextSchema), zF("createdAt", zNum().Nonnegative()),
	)
	deliveryRecordSchema = zObject(
		zF("version", zLiteral(float64(1))), zF("sessionId", zStr()), zF("id", annotationIDSchema),
		zF("delivery", controlDeliverySchema.Exclude("sending")),
	)
	priorityRecordSchema = zObject(
		zF("version", zLiteral(float64(1))), zF("sessionId", zStr()), zF("treeId", treeIDSchema),
		zF("taskId", taskIDSchema), zF("priority", prioritySchema), zF("createdAt", zNum().Nonnegative()),
	)
	reportRecordSchema = zObject(
		zF("version", zLiteral(float64(1))), zF("sessionId", zStr()), zF("report", reportSchema),
	)
	failureRecordSchema = zObject(
		zF("version", zLiteral(float64(1))), zF("sessionId", zStr()), zF("id", reportIDSchema), zF("message", zStr()),
	)
	requestRecordSchema = zObject(
		zF("version", zLiteral(float64(1))), zF("sessionId", zStr()), zF("id", reportIDSchema),
		zF("contextSeq", zNum().Int().Nonnegative()), zF("prefixLength", zNum().Int().Nonnegative()),
		zF("request", zJSON()),
	)
)

// Task is one task or group in a plan.
type Task struct {
	ID          string         `json:"id"`
	Parent      Ref            `json:"parent"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Status      string         `json:"status"`
	Done        [2]float64     `json:"done"`
	TimeShare   float64        `json:"timeShare"`
	Remaining   *float64       `json:"remaining"`
	Mode        string         `json:"mode"`
	Note        string         `json:"note"`
	Details     string         `json:"details"`
	Priority    Ref            `json:"priority"`
	CreatedAt   float64        `json:"createdAt"`
	UpdatedAt   float64        `json:"updatedAt"`
	History     []TaskRevision `json:"history"`
}

// TaskRevision is a saved task edit shown in the task history, in the order
// recordTaskHistory builds it.
type TaskRevision struct {
	Parent           Ref        `json:"parent"`
	Title            string     `json:"title"`
	Description      string     `json:"description"`
	Status           string     `json:"status"`
	Progress         float64    `json:"progress"`
	Done             [2]float64 `json:"done"`
	Weight           float64    `json:"weight"`
	Note             string     `json:"note"`
	Details          string     `json:"details"`
	Priority         Ref        `json:"priority"`
	At               float64    `json:"at"`
	PreviousProgress *float64   `json:"previousProgress"`
}

// TaskPatch is a partial change to a task record.
type TaskPatch struct {
	ID          string          `json:"id"`
	Parent      Maybe[Ref]      `json:"parent,omitzero"`
	Title       *string         `json:"title,omitempty"`
	Description *string         `json:"description,omitempty"`
	Status      *string         `json:"status,omitempty"`
	Done        *[2]float64     `json:"done,omitempty"`
	TimeShare   *float64        `json:"timeShare,omitempty"`
	Remaining   Maybe[*float64] `json:"remaining,omitzero"`
	Mode        *string         `json:"mode,omitempty"`
	Note        *string         `json:"note,omitempty"`
	Details     *string         `json:"details,omitempty"`
	Subtree     *bool           `json:"subtree,omitempty"`
}

// Tree is the tasks and identifying details for one goal.
type Tree struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Tasks          []Task   `json:"tasks"`
	CreatedAt      float64  `json:"createdAt"`
	LastTaskUpdate *float64 `json:"lastTaskUpdate,omitempty"`
}

// ReceiptTask is one changed task shown in a receipt.
type ReceiptTask struct {
	ID     string  `json:"id"`
	Title  string  `json:"title"`
	Note   string  `json:"note"`
	Status string  `json:"status"`
	Before float64 `json:"before"`
	After  float64 `json:"after"`
}

// TaskReceipt is the changes shown in a conversation card after a task update.
type TaskReceipt struct {
	Version    int           `json:"version"`
	Tree       string        `json:"tree"`
	Title      string        `json:"title"`
	Branch     *string       `json:"branch"`
	At         float64       `json:"at"`
	PreviousAt *float64      `json:"previousAt"`
	Before     float64       `json:"before"`
	After      float64       `json:"after"`
	Total      int           `json:"total"`
	Tasks      []ReceiptTask `json:"tasks"`
}

// Summary is report text grouped by progress, questions, and user actions.
type Summary struct {
	Progress      []string `json:"progress"`
	Uncertainties []string `json:"uncertainties"`
	UserActions   []string `json:"userActions"`
}

// TimeRange is a start and end time in milliseconds.
type TimeRange = [2]float64

// Activity is the observed intervals during which the session ran.
type Activity struct {
	Start       float64     `json:"start"`
	OlderWorkMs float64     `json:"olderWorkMs"`
	Ranges      []TimeRange `json:"ranges"`
	Open        *float64    `json:"open"`
}

// IntervalReport is a saved progress summary for a time interval.
type IntervalReport struct {
	ID         string       `json:"id"`
	Level      int          `json:"level"`
	Start      float64      `json:"start"`
	End        float64      `json:"end"`
	CreatedAt  *float64     `json:"createdAt,omitempty"`
	Policy     string       `json:"policy"`
	Children   []string     `json:"children"`
	Source     string       `json:"source"`
	ToolCount  int          `json:"toolCount"`
	Covered    int          `json:"covered"`
	ContextSeq int          `json:"contextSeq"`
	WorkMs     *float64     `json:"workMs,omitempty"`
	Ranges     *[]TimeRange `json:"ranges,omitempty"`
	Summary    Summary      `json:"summary"`
}

// AnnotationTarget is the task tree, task, or report referenced by a note.
type AnnotationTarget struct {
	Kind   string `json:"kind"`
	Tree   string `json:"tree,omitempty"`
	Task   string `json:"task,omitempty"`
	Report string `json:"report,omitempty"`
}

// Reply is the agent's saved answer.
type Reply struct {
	Text      string  `json:"text"`
	CreatedAt float64 `json:"createdAt"`
}

// ControlOutcome is the observed result of a work request.
type ControlOutcome struct {
	Status string  `json:"status"`
	At     float64 `json:"at"`
}

// Control is a pause or continue request and its admission state.
type Control struct {
	Action   string          `json:"action"`
	Delivery string          `json:"delivery"`
	Outcome  *ControlOutcome `json:"outcome"`
}

// Annotation is a user note with an optional reply or request state.
type Annotation struct {
	ID        string           `json:"id"`
	Target    AnnotationTarget `json:"target"`
	Text      string           `json:"text"`
	CreatedAt float64          `json:"createdAt"`
	Reply     *Reply           `json:"reply"`
	Control   *Control         `json:"control,omitempty"`
}

// TimelineView is the task trees, reports, and discussions shown for a session.
type TimelineView struct {
	Trees        []Tree           `json:"trees"`
	Annotations  []Annotation     `json:"annotations"`
	ActiveTreeID Ref              `json:"activeTreeId"`
	Reports      []IntervalReport `json:"reports"`
	Error        *string          `json:"error"`
}

// ImportContinuation is the import continuation admitted through the user inbox.
type ImportContinuation struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// TreeRecord is `plugin:timeline/tree` (and the base of an import).
type TreeRecord struct {
	Version   int                 `json:"version"`
	SessionID string              `json:"sessionId"`
	CallID    string              `json:"callId"`
	Tree      Tree                `json:"tree"`
	Receipt   Maybe[*TaskReceipt] `json:"receipt,omitzero"`
}

// ImportRecord is `plugin:timeline/import`.
type ImportRecord struct {
	Version      int                 `json:"version"`
	SessionID    string              `json:"sessionId"`
	CallID       string              `json:"callId"`
	Tree         Tree                `json:"tree"`
	Receipt      Maybe[*TaskReceipt] `json:"receipt,omitzero"`
	Annotations  []Annotation        `json:"annotations"`
	Prepared     *bool               `json:"prepared,omitempty"`
	Continuation *ImportContinuation `json:"continuation,omitempty"`
}

// ImportReadyRecord is `plugin:timeline/import-ready`.
type ImportReadyRecord struct {
	Version   int    `json:"version"`
	SessionID string `json:"sessionId"`
	CallID    string `json:"callId"`
}

// RemovalRecord is `plugin:timeline/remove`.
type RemovalRecord struct {
	Version   int    `json:"version"`
	SessionID string `json:"sessionId"`
	TreeID    string `json:"treeId"`
}

// SelectionRecord is `plugin:timeline/select`.
type SelectionRecord struct {
	Version   int    `json:"version"`
	SessionID string `json:"sessionId"`
	CallID    string `json:"callId"`
	TreeID    string `json:"treeId"`
}

// ReportRecord is `plugin:timeline/report`.
type ReportRecord struct {
	Version   int            `json:"version"`
	SessionID string         `json:"sessionId"`
	Report    IntervalReport `json:"report"`
}

// AnnotationRecord is `plugin:timeline/annotation`.
type AnnotationRecord struct {
	Version    int        `json:"version"`
	SessionID  string     `json:"sessionId"`
	Annotation Annotation `json:"annotation"`
}

// ReplyRecord is `plugin:timeline/reply`.
type ReplyRecord struct {
	Version   int     `json:"version"`
	SessionID string  `json:"sessionId"`
	ID        string  `json:"id"`
	Text      string  `json:"text"`
	CreatedAt float64 `json:"createdAt"`
}

// DeliveryRecord is `plugin:timeline/delivery`.
type DeliveryRecord struct {
	Version   int    `json:"version"`
	SessionID string `json:"sessionId"`
	ID        string `json:"id"`
	Delivery  string `json:"delivery"`
}

// PriorityRecord is `plugin:timeline/priority`.
type PriorityRecord struct {
	Version   int     `json:"version"`
	SessionID string  `json:"sessionId"`
	TreeID    string  `json:"treeId"`
	TaskID    string  `json:"taskId"`
	Priority  Ref     `json:"priority"`
	CreatedAt float64 `json:"createdAt"`
}

// RequestRecord is `plugin:timeline/request`.
type RequestRecord struct {
	Version      int    `json:"version"`
	SessionID    string `json:"sessionId"`
	ID           string `json:"id"`
	ContextSeq   int    `json:"contextSeq"`
	PrefixLength int    `json:"prefixLength"`
	Request      any    `json:"request"`
}

// FailureRecord is `plugin:timeline/failure`.
type FailureRecord struct {
	Version   int    `json:"version"`
	SessionID string `json:"sessionId"`
	ID        string `json:"id"`
	Message   string `json:"message"`
}

// Timeline Session record types.
const (
	RecordImport      = "plugin:timeline/import"
	RecordImportReady = "plugin:timeline/import-ready"
	RecordRemove      = "plugin:timeline/remove"
	RecordTree        = "plugin:timeline/tree"
	RecordSelect      = "plugin:timeline/select"
	RecordReport      = "plugin:timeline/report"
	RecordAnnotation  = "plugin:timeline/annotation"
	RecordReply       = "plugin:timeline/reply"
	RecordDelivery    = "plugin:timeline/delivery"
	RecordPriority    = "plugin:timeline/priority"
	RecordRequest     = "plugin:timeline/request"
	RecordFailure     = "plugin:timeline/failure"
)

// newId matches Harness Job-style IDs; a supplied digest keeps new-tree retries repeatable.
func newID(kind, digest string) string {
	if digest == "" {
		var buffer [16]byte
		_, _ = rand.Read(buffer[:])
		digest = hex.EncodeToString(buffer[:])
	}
	if len(digest) > 16 {
		digest = digest[:16]
	}
	return kind + "-" + digest
}

// randomUUID is `crypto.randomUUID()`.
func randomUUID() string {
	var buffer [16]byte
	_, _ = rand.Read(buffer[:])
	buffer[6] = buffer[6]&0x0f | 0x40
	buffer[8] = buffer[8]&0x3f | 0x80
	text := hex.EncodeToString(buffer[:])
	return text[:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:]
}
