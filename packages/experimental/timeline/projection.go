// Port of DSH packages/experimental/timeline/src/projection.ts.

package timeline

import (
	"encoding/json"
	"math"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// ProjectionKey is the Session projection key.
const ProjectionKey = "timeline"

// Call is one recent tool call or import that changed the plan.
type Call struct {
	ID           string              `json:"id"`
	Tree         string              `json:"tree"`
	Receipt      Maybe[*TaskReceipt] `json:"receipt,omitzero"`
	Continuation *ImportContinuation `json:"continuation,omitempty"`
	Notified     bool                `json:"notified,omitempty"`
}

// TimelineState is Session recovery facts and the current Timeline view.
type TimelineState struct {
	SessionID      string        `json:"sessionId"`
	Inherited      int           `json:"inherited"`
	HasTurn        bool          `json:"hasTurn"`
	ToolCount      int           `json:"toolCount"`
	Covered        int           `json:"covered"`
	LastReportEnd  float64       `json:"lastReportEnd"`
	Activity       Activity      `json:"activity"`
	PreparedImport *ImportRecord `json:"preparedImport"`
	Calls          []Call        `json:"calls"`
	View           *TimelineView `json:"view"`
}

// stateSchema validates the private recovery state and its user view.
var stateSchema = zObject(
	zF("sessionId", zStr()),
	zF("inherited", zNum().Int().Nonnegative()),
	zF("hasTurn", zDefault(zBool(), func() any { return false })),
	zF("toolCount", zNum().Int().Nonnegative()),
	zF("covered", zNum().Int().Nonnegative()),
	zF("lastReportEnd", zNum()),
	zF("activity", activitySchema),
	zF("preparedImport", zNullable(importRecordSchema)),
	zF("calls", zDefault(zArray(zObject(
		zF("id", zStr()),
		zF("tree", treeIDSchema),
		zF("receipt", zOptional(zNullable(taskReceiptSchema))),
		zF("continuation", zOptional(importContinuationSchema)),
		zF("notified", zOptional(zLiteral(true))),
	)).Max(64), func() any { return []any{} })),
	zF("view", viewSchema),
)

// TimelineReader is the internal reader shared by tools and the scheduler.
type TimelineReader interface {
	StateOf(s *session.Session) *TimelineState
}

type projectionReader struct {
	handle *sessionprojection.ProjectionHandle[*TimelineState]
}

func (r projectionReader) StateOf(s *session.Session) *TimelineState { return r.handle.StateOf(s) }

// registerProjection registers the session projection before exposing a
// synchronous reader.
func registerProjection(ctx cordis.Context) (TimelineReader, error) {
	handle, err := sessionprojection.Register(ctx, createProjection())
	if err != nil {
		return nil, err
	}
	return projectionReader{handle: handle}, nil
}

func retainActivity(activity Activity, time, coveredUntil float64, baseSaved bool) Activity {
	start := math.Max(activity.Start, time-HistoryMs)
	olderWorkMs := activity.OlderWorkMs
	if baseSaved {
		olderWorkMs = 0
	}
	ranges := []TimeRange{}
	for _, item := range activity.Ranges {
		olderWorkMs += math.Max(0, math.Min(item[1], start)-math.Max(item[0], coveredUntil))
		if item[1] > start {
			ranges = append(ranges, TimeRange{math.Max(item[0], start), item[1]})
		}
	}
	activity.Start, activity.OlderWorkMs, activity.Ranges = start, olderWorkMs, ranges
	return activity
}

func (s *TimelineState) clone() *TimelineState {
	next := *s
	return &next
}

func (s *TimelineState) withView(view TimelineView) *TimelineState {
	next := s.clone()
	next.View = &view
	return next
}

func decodeState(raw json.RawMessage) (*TimelineState, error) {
	value, err := sf.ParseJSON(raw)
	if err != nil {
		return nil, err
	}
	state, err := zDecode[TimelineState](stateSchema, value)
	if err != nil {
		return nil, err
	}
	normalizeState(&state)
	return &state, nil
}

func normalizeState(state *TimelineState) {
	if state.Calls == nil {
		state.Calls = []Call{}
	}
	if state.Activity.Ranges == nil {
		state.Activity.Ranges = []TimeRange{}
	}
	if state.View == nil {
		state.View = &TimelineView{}
	}
	normalizeView(state.View)
}

func normalizeView(view *TimelineView) {
	if view.Trees == nil {
		view.Trees = []Tree{}
	}
	if view.Annotations == nil {
		view.Annotations = []Annotation{}
	}
	if view.Reports == nil {
		view.Reports = []IntervalReport{}
	}
	for index := range view.Trees {
		if view.Trees[index].Tasks == nil {
			view.Trees[index].Tasks = []Task{}
		}
		for task := range view.Trees[index].Tasks {
			if view.Trees[index].Tasks[task].History == nil {
				view.Trees[index].Tasks[task].History = []TaskRevision{}
			}
		}
	}
}

// createProjection replays Timeline records and inherits the plan at the fork point.
func createProjection() sessionprojection.ProjectionDefinition[*TimelineState] {
	return sessionprojection.ProjectionDefinition[*TimelineState]{
		Key:          ProjectionKey,
		StateVersion: 9,
		StateSchema:  decodeState,
		Wire: &sessionprojection.Wire[*TimelineState]{
			ViewSchema: func(view any) error {
				_, err := zParse(viewSchema, view)
				return err
			},
			View:      func(state *TimelineState) any { return state.View },
			NoSummary: true,
		},
		Init: func(header session.SessionHeader, inherited session.SessionLogOffset) *TimelineState {
			created := float64(header.CreatedAt)
			return &TimelineState{
				SessionID: string(header.ID), Inherited: int(inherited), HasTurn: inherited > 0 || header.IsSeeded,
				LastReportEnd: created,
				Activity:      Activity{Start: created, Ranges: []TimeRange{}},
				Calls:         []Call{},
				View:          &TimelineView{Trees: []Tree{}, Annotations: []Annotation{}, Reports: []IntervalReport{}},
			}
		},
		Apply: applyEvent,
	}
}

func applyEvent(state *TimelineState, event session.SessionEvent) *TimelineState {
	// Each fork cut ends the previous branch's pending requests and retry scope.
	if event.Type == session.EventEndSeed {
		if object, ok := sf.AsObject(event.Data); ok && object.At("inherited") == true {
			annotations := []Annotation{}
			for _, note := range state.View.Annotations {
				if note.Control == nil || (note.Control.Outcome != nil && note.Control.Outcome.Status != "answered") {
					annotations = append(annotations, note)
				}
			}
			view := *state.View
			view.Annotations = annotations
			next := state.withView(view)
			next.Calls, next.PreparedImport = []Call{}, nil
			return next
		}
	}
	if int(event.Seq) < state.Inherited {
		record, ok := session.PluginRecordOf(event)
		if !ok || !strings.HasPrefix(record.Type, "plugin:timeline/") || record.Type == RecordReport || record.Type == RecordFailure {
			return state
		}
		data, ok := sf.AsObject(record.Data)
		if !ok || data == nil {
			return state
		}
		return foldRecord(state, record.Type, data.With("sessionId", state.SessionID))
	}
	activity := state.Activity
	time := float64(event.Time)
	switch event.Type {
	case session.EventTurnStart:
		next := state.clone()
		next.HasTurn = true
		next.Activity.Open = ptr(time)
		return next
	case session.EventTurnEnd:
		if activity.Open != nil {
			activity.Ranges = mergeRanges(append(append([]TimeRange{}, activity.Ranges...), TimeRange{*activity.Open, time}))
			activity.Open = nil
			next := state.clone()
			next.Activity = retainActivity(activity, time, state.LastReportEnd, false)
			return next
		}
	case session.EventToolCall:
		next := state.clone()
		next.ToolCount++
		return next
	case "agent/inbox/spliced":
		ids := insertedIDs(event.Data)
		if len(ids) > 0 {
			matches := false
			for _, call := range state.Calls {
				matches = matches || (call.Continuation != nil && !call.Notified && ids[call.Continuation.ID])
			}
			if matches {
				next := state.clone()
				next.Calls = make([]Call, len(state.Calls))
				for index, call := range state.Calls {
					if call.Continuation != nil && ids[call.Continuation.ID] {
						call.Notified = true
					}
					next.Calls[index] = call
				}
				return next
			}
		}
	}
	record, ok := session.PluginRecordOf(event)
	if !ok {
		return state
	}
	return foldRecord(state, record.Type, record.Data)
}

func insertedIDs(data sf.Value) map[string]bool {
	object, ok := sf.AsObject(data)
	if !ok {
		return nil
	}
	inserted, _ := sf.AsArray(object.At("inserted"))
	ids := map[string]bool{}
	for _, item := range inserted {
		if message, ok := sf.AsObject(item); ok {
			if id, ok := message.At("id").(string); ok {
				ids[id] = true
			}
		}
	}
	return ids
}

// foldRecord applies one validated change; it returns the same state for an
// invalid change.
func foldRecord(state *TimelineState, recordType string, data any) *TimelineState {
	view := state.View
	switch recordType {
	case RecordImport, RecordImportReady:
		var record *ImportRecord
		if recordType == RecordImportReady {
			marker, err := zDecode[ImportReadyRecord](importReadySchema, data)
			if err != nil || marker.SessionID != state.SessionID || state.PreparedImport == nil || state.PreparedImport.CallID != marker.CallID {
				return state
			}
			record = state.PreparedImport
		} else {
			decoded, err := zDecode[ImportRecord](importRecordSchema, data)
			if err != nil {
				return state
			}
			normalizeImport(&decoded)
			record = &decoded
		}
		if record.SessionID != state.SessionID || len(view.Annotations)+len(record.Annotations) > MaxAnnotations {
			return state
		}
		ids := map[string]bool{}
		for _, note := range view.Annotations {
			ids[note.ID] = true
		}
		for _, note := range record.Annotations {
			target := note.Target
			if ids[note.ID] || note.Control != nil || target.Kind == "report" || target.Tree != record.Tree.ID ||
				(target.Kind == "task" && taskIndex(record.Tree.Tasks, target.Task) < 0) {
				return state
			}
			ids[note.ID] = true
		}
		if recordType == RecordImport && record.Prepared != nil && *record.Prepared {
			next := state.clone()
			next.PreparedImport = record
			return next
		}
		next := applyTree(state, TreeRecord{Version: 1, SessionID: record.SessionID, CallID: record.CallID, Tree: record.Tree, Receipt: record.Receipt}, record)
		if recordType == RecordImportReady {
			next.PreparedImport = nil
		}
		nextView := *next.View
		nextView.Annotations = append(append([]Annotation{}, next.View.Annotations...), record.Annotations...)
		next.View = &nextView
		return next
	case RecordRemove:
		record, err := zDecode[RemovalRecord](removalRecordSchema, data)
		if err != nil || record.SessionID != state.SessionID {
			return state
		}
		index := -1
		for position, tree := range view.Trees {
			if tree.ID == record.TreeID {
				index = position
			}
		}
		if index < 0 {
			return state
		}
		trees := []Tree{}
		for _, tree := range view.Trees {
			if tree.ID != record.TreeID {
				trees = append(trees, tree)
			}
		}
		nextView := *view
		nextView.Trees = trees
		if view.ActiveTreeID == Ref(record.TreeID) {
			switch {
			case index < len(trees):
				nextView.ActiveTreeID = Ref(trees[index].ID)
			case len(trees) > 0:
				nextView.ActiveTreeID = Ref(trees[len(trees)-1].ID)
			default:
				nextView.ActiveTreeID = ""
			}
		}
		nextView.Annotations = []Annotation{}
		for _, note := range view.Annotations {
			if note.Target.Kind == "report" || note.Target.Tree != record.TreeID {
				nextView.Annotations = append(nextView.Annotations, note)
			}
		}
		return state.withView(nextView)
	case RecordAnnotation:
		record, err := zDecode[AnnotationRecord](annotationRecordSchema, data)
		if err != nil || record.SessionID != state.SessionID || record.Annotation.Reply != nil {
			return state
		}
		annotation := record.Annotation
		if annotation.Control != nil && (annotation.Control.Delivery != "sending" || annotation.Control.Outcome != nil) {
			return state
		}
		target := annotation.Target
		exists := false
		if target.Kind == "report" {
			for _, report := range view.Reports {
				exists = exists || report.ID == target.Report
			}
		} else {
			for _, tree := range view.Trees {
				if tree.ID != target.Tree {
					continue
				}
				if target.Kind == "tree" {
					exists = true
				}
				for _, task := range tree.Tasks {
					exists = exists || (task.ID == target.Task && task.Status != "retired")
				}
			}
		}
		if !exists || len(view.Annotations) >= MaxAnnotations {
			return state
		}
		for _, item := range view.Annotations {
			if item.ID == annotation.ID {
				return state
			}
		}
		annotation = reconcileControl(annotation, view.Trees, annotation.CreatedAt)
		annotations := make([]Annotation, 0, len(view.Annotations)+1)
		for _, item := range view.Annotations {
			if annotation.Control != nil && item.Control != nil &&
				(item.Control.Outcome == nil || item.Control.Outcome.Status == "answered") &&
				controlTargetsOverlap(item.Target, annotation.Target, view.Trees) {
				control := *item.Control
				control.Outcome = &ControlOutcome{Status: "superseded", At: annotation.CreatedAt}
				item.Control = &control
			}
			annotations = append(annotations, item)
		}
		nextView := *view
		nextView.Annotations = append(annotations, annotation)
		return state.withView(nextView)
	case RecordDelivery:
		record, err := zDecode[DeliveryRecord](deliveryRecordSchema, data)
		if err != nil || record.SessionID != state.SessionID {
			return state
		}
		found := false
		for _, item := range view.Annotations {
			if item.ID == record.ID {
				found = item.Control != nil && item.Control.Delivery == "sending"
				break
			}
		}
		if !found {
			return state
		}
		nextView := *view
		nextView.Annotations = make([]Annotation, len(view.Annotations))
		for index, item := range view.Annotations {
			if item.ID == record.ID && item.Control != nil {
				control := *item.Control
				control.Delivery = record.Delivery
				item.Control = &control
			}
			nextView.Annotations[index] = item
		}
		return state.withView(nextView)
	case RecordReply:
		record, err := zDecode[ReplyRecord](replyRecordSchema, data)
		if err != nil || record.SessionID != state.SessionID {
			return state
		}
		found := false
		for _, item := range view.Annotations {
			if item.ID == record.ID {
				found = item.Reply == nil
				break
			}
		}
		if !found {
			return state
		}
		nextView := *view
		nextView.Annotations = make([]Annotation, len(view.Annotations))
		for index, item := range view.Annotations {
			if item.ID == record.ID {
				item.Reply = &Reply{Text: record.Text, CreatedAt: record.CreatedAt}
				if item.Control != nil {
					control := *item.Control
					if control.Outcome == nil {
						control.Outcome = &ControlOutcome{Status: "answered", At: record.CreatedAt}
					}
					item.Control = &control
				}
				item = reconcileControl(item, view.Trees, record.CreatedAt)
			}
			nextView.Annotations[index] = item
		}
		return state.withView(nextView)
	case RecordPriority:
		record, err := zDecode[PriorityRecord](priorityRecordSchema, data)
		if err != nil || record.SessionID != state.SessionID {
			return state
		}
		treeIndex := -1
		for index, tree := range view.Trees {
			if tree.ID == record.TreeID {
				treeIndex = index
				break
			}
		}
		if treeIndex < 0 {
			return state
		}
		tree := view.Trees[treeIndex]
		position := taskIndex(tree.Tasks, record.TaskID)
		if position < 0 || tree.Tasks[position].Status == "retired" {
			return state
		}
		tasks := append([]Task{}, tree.Tasks...)
		tasks[position].Priority = record.Priority
		tasks[position].UpdatedAt = record.CreatedAt
		tree.Tasks = recordTaskHistory(tree.Tasks, tasks, record.CreatedAt)
		nextView := *view
		nextView.Trees = append([]Tree{}, view.Trees...)
		nextView.Trees[treeIndex] = tree
		return state.withView(nextView)
	case RecordTree:
		record, err := zDecode[TreeRecord](treeRecordSchema, data)
		if err != nil || record.SessionID != state.SessionID {
			return state
		}
		normalizeTree(&record.Tree)
		return applyTree(state, record, nil)
	case RecordSelect:
		record, err := zDecode[SelectionRecord](selectionRecordSchema, data)
		if err != nil || record.SessionID != state.SessionID {
			return state
		}
		exists := false
		for _, tree := range view.Trees {
			exists = exists || tree.ID == record.TreeID
		}
		if !exists {
			return state
		}
		next := state.clone()
		next.Calls = appendCall(state.Calls, Call{ID: record.CallID, Tree: record.TreeID})
		nextView := *view
		nextView.ActiveTreeID = Ref(record.TreeID)
		next.View = &nextView
		return next
	case RecordReport:
		record, err := zDecode[ReportRecord](reportRecordSchema, data)
		if err != nil || record.SessionID != state.SessionID || record.Report.End < record.Report.Start {
			return state
		}
		report := record.Report
		normalizeReport(&report)
		newestEnd := math.Max(state.LastReportEnd, report.End)
		cutoff := newestEnd - HistoryMs
		lastReportEnd := state.LastReportEnd
		if report.Level == 0 {
			lastReportEnd = newestEnd
		}
		limit := 5 * int(math.Ceil(HistoryMs/MinuteMs))
		previous := view.Reports
		reports := []IntervalReport{}
		for _, item := range previous {
			if item.ID != report.ID && item.End >= cutoff {
				reports = append(reports, item)
			}
		}
		reports = append(reports, report)
		if len(reports) > limit {
			reports = reports[len(reports)-limit:]
		}
		annotations := view.Annotations
		hasReportNotes := false
		for _, note := range annotations {
			hasReportNotes = hasReportNotes || note.Target.Kind == "report"
		}
		if len(reports) <= len(previous) && hasReportNotes {
			ids := map[string]bool{}
			for _, item := range reports {
				ids[item.ID] = true
			}
			kept := []Annotation{}
			for _, note := range annotations {
				if note.Target.Kind != "report" || ids[note.Target.Report] {
					kept = append(kept, note)
				}
			}
			annotations = kept
		}
		next := state.clone()
		if report.Level == 0 {
			next.Covered = max(state.Covered, min(state.ToolCount, report.Covered))
		}
		next.LastReportEnd = lastReportEnd
		next.Activity = retainActivity(state.Activity, newestEnd, lastReportEnd, report.Level == 0 && report.End >= state.Activity.Start)
		nextView := *view
		nextView.Error = nil
		nextView.Reports = reports
		nextView.Annotations = annotations
		next.View = &nextView
		return next
	case RecordFailure:
		record, err := zDecode[FailureRecord](failureRecordSchema, data)
		if err != nil || record.SessionID != state.SessionID {
			return state
		}
		nextView := *view
		nextView.Error = ptr(record.Message)
		return state.withView(nextView)
	}
	return state
}

func normalizeTree(tree *Tree) {
	if tree.Tasks == nil {
		tree.Tasks = []Task{}
	}
	for index := range tree.Tasks {
		if tree.Tasks[index].History == nil {
			tree.Tasks[index].History = []TaskRevision{}
		}
	}
}

func normalizeImport(record *ImportRecord) {
	normalizeTree(&record.Tree)
	if record.Annotations == nil {
		record.Annotations = []Annotation{}
	}
}

func normalizeReport(report *IntervalReport) {
	if report.Children == nil {
		report.Children = []string{}
	}
	if report.Summary.Uncertainties == nil {
		report.Summary.Uncertainties = []string{}
	}
	if report.Summary.UserActions == nil {
		report.Summary.UserActions = []string{}
	}
}

func appendCall(calls []Call, call Call) []Call {
	next := []Call{}
	for _, item := range calls {
		if item.ID != call.ID {
			next = append(next, item)
		}
	}
	next = append(next, call)
	if len(next) > 64 {
		next = next[len(next)-64:]
	}
	return next
}

func applyTree(state *TimelineState, record TreeRecord, imported *ImportRecord) *TimelineState {
	view := state.View
	beforeIndex := -1
	for index, tree := range view.Trees {
		if tree.ID == record.Tree.ID {
			beforeIndex = index
			break
		}
	}
	at := record.Tree.CreatedAt
	for _, task := range record.Tree.Tasks {
		at = math.Max(at, task.UpdatedAt)
	}
	var tree Tree
	switch {
	case imported == nil:
		tree = record.Tree
		var before []Task
		if beforeIndex >= 0 {
			before = view.Trees[beforeIndex].Tasks
		}
		tree.Tasks = recordTaskHistory(before, record.Tree.Tasks, at)
	case beforeIndex >= 0:
		tree = view.Trees[beforeIndex]
	default:
		tree = record.Tree
	}
	trees := append([]Tree{}, view.Trees...)
	if beforeIndex < 0 {
		trees = append(trees, tree)
	} else {
		trees[beforeIndex] = tree
	}
	call := Call{ID: record.CallID, Tree: record.Tree.ID, Receipt: record.Receipt}
	if imported != nil && imported.Continuation != nil {
		call.Continuation = imported.Continuation
	}
	next := state.clone()
	next.Calls = appendCall(state.Calls, call)
	nextView := *view
	nextView.ActiveTreeID = Ref(record.Tree.ID)
	nextView.Trees = trees
	nextView.Annotations = make([]Annotation, len(view.Annotations))
	for index, item := range view.Annotations {
		if item.Target.Kind != "report" && item.Target.Tree == record.Tree.ID {
			item = reconcileControl(item, trees, at)
		}
		nextView.Annotations[index] = item
	}
	next.View = &nextView
	return next
}
