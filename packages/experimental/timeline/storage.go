// Port of DSH packages/experimental/timeline/src/storage.ts: coordinate
// Timeline edits through the live Session writer.

package timeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ServiceName is the Cordis service name (`ctx.timeline`).
const ServiceName = "timeline"

// Key resolves the Timeline storage service.
var Key = cordis.NewServiceKey[*TimelineStorage](ServiceName)

// EventPriority (`timeline/priority`, emit) reports that a saved user edit
// entered or left P0; its argument is the *session.Session.
const EventPriority = "timeline/priority"

func changesUrgentPriority(previous, next *TimelineState, change PriorityRecord) bool {
	find := func(state *TimelineState) *Tree {
		for index := range state.View.Trees {
			if state.View.Trees[index].ID == change.TreeID {
				return &state.View.Trees[index]
			}
		}
		return nil
	}
	before, after := find(previous), find(next)
	if before == nil || after == nil {
		return false
	}
	if change.Priority == "P0" {
		return true
	}
	if index := taskIndex(before.Tasks, change.TaskID); index >= 0 && before.Tasks[index].Priority == "P0" {
		return true
	}
	return (prioritiesOf(before.Tasks)[change.TaskID] == "P0") != (prioritiesOf(after.Tasks)[change.TaskID] == "P0")
}

type sessionQueue struct {
	lock chan struct{}
	refs int
}

// TimelineStorage coordinates Timeline edits through the live Session writer.
type TimelineStorage struct {
	ctx                cordis.Context
	projection         TimelineReader
	config             *Config
	setBrowserLanguage func(string)

	mu        sync.Mutex
	queues    map[string]*sessionQueue
	unflushed map[*session.Session]bool
	closed    bool
	pending   sync.WaitGroup

	// Test seams (DSH tests replace these methods with vi.spyOn).
	flushHook     func(s *session.Session) (bool, error)
	stateHook     func(s *session.Session) *TimelineState
	availableHook func(s *session.Session) bool
	editHook      func(input UserEdit) (any, error)
	appendHook    func(s *session.Session, recordType string, change func(*TimelineState) (any, error)) error
	// liveAgentHook replaces the live registry lookup (DSH spies
	// `ctx.agents.get`); controllerHook stands in for `ctx.sessionController`.
	liveAgentHook  func(id string) (coreagent.Agent, bool)
	controllerHook func(id string) (coreagent.Agent, error)
	// reports is the report scheduler (Go-only test reach: tests wait for
	// its admitted checks the way vitest drains microtasks).
	reports *reportScheduler
}

func newTimelineStorage(ctx cordis.Context, projection TimelineReader, config *Config, setBrowserLanguage func(string)) (*TimelineStorage, error) {
	storage := &TimelineStorage{
		ctx: ctx, projection: projection, config: config, setBrowserLanguage: setBrowserLanguage,
		queues: map[string]*sessionQueue{}, unflushed: map[*session.Session]bool{},
	}
	if _, err := ctx.EffectLabeled("timeline: pending session writes", func() cordis.Effect {
		return cordis.Effect{func() {
			storage.mu.Lock()
			storage.closed = true
			storage.mu.Unlock()
			storage.pending.Wait()
		}}
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.Inject([]string{connection.ServiceName, "webServer"}, func(scope cordis.Context) error {
		service, ok := cordis.Get(scope, connection.Key)
		if !ok || service == nil {
			return errors.New("timeline: the connection service is not available")
		}
		remove, err := service.HandleRPC(scope, TimelineChannel, storage.handleRPC)
		if err != nil {
			return err
		}
		_, err = scope.Effect(func() cordis.Effect { return cordis.Effect{remove} })
		return err
	}); err != nil {
		return nil, err
	}
	return storage, nil
}

func (t *TimelineStorage) handleRPC(method string, payload json.RawMessage, signal context.Context, peer connection.PeerScope) (connection.ConnectionRpcHandlerResult, error) {
	if peer == nil || peer.Principal().Kind != connection.PrincipalOwner || (method != TimelineEdit && method != TimelineLocale) {
		return connection.Failure(connection.ConnectionRpcFailure{
			Code: "timeline/forbidden", Message: "Timeline requests require owner access.", Details: map[string]any{},
		}), nil
	}
	result, err := func() (any, error) {
		if err := signal.Err(); err != nil {
			return nil, context.Cause(signal)
		}
		var value any = nil
		if len(payload) > 0 {
			parsed, err := sf.ParseJSON(payload)
			if err != nil {
				return nil, err
			}
			value = parsed
		}
		if method == TimelineLocale {
			language, err := zParse(browserLanguageSchema, value)
			if err != nil {
				return nil, err
			}
			t.setBrowserLanguage(language.(string))
			return nil, nil
		}
		request, err := parseUserEdit(value)
		if err != nil {
			return nil, err
		}
		return t.Edit(request)
	}()
	if err != nil {
		if signal.Err() != nil {
			return connection.ConnectionRpcHandlerResult{}, err
		}
		message := "Timeline request failed"
		if err.Error() != "" {
			message = err.Error()
		}
		return connection.Failure(connection.ConnectionRpcFailure{
			Code: "timeline/request-failed", Message: message, Details: map[string]any{},
		}), nil
	}
	return connection.Success(result), nil
}

func (t *TimelineStorage) sessions() *session.SessionStore {
	store, _ := cordis.Get(t.ctx, session.Key)
	return store
}

func (t *TimelineStorage) agents() *coreagent.AgentRegistry {
	registry, _ := cordis.Get(t.ctx, coreagent.Key)
	return registry
}

func (t *TimelineStorage) flush(s *session.Session) (bool, error) {
	if t.flushHook != nil {
		return t.flushHook(s)
	}
	store := t.sessions()
	if store == nil {
		return false, errors.New("timeline: the sessions service is not available")
	}
	return store.Flush(context.Background(), s)
}

// Available checks whether the live Session can own new Timeline records.
func (t *TimelineStorage) Available(s *session.Session) bool {
	if t.availableHook != nil {
		return t.availableHook(s)
	}
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed || s == nil {
		return false
	}
	store := t.sessions()
	if store == nil {
		return false
	}
	live, ok := store.Get(s.ID())
	if !ok || live != s {
		return false
	}
	_, ok = t.ctx.GetNamed("sessionPersistence")
	return ok
}

func (t *TimelineStorage) enqueue(sessionID string, operation func() error) error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return NewTimelineError("Timeline storage is closed", CodePersistence, nil)
	}
	queue := t.queues[sessionID]
	if queue == nil {
		queue = &sessionQueue{lock: make(chan struct{}, 1)}
		t.queues[sessionID] = queue
	}
	queue.refs++
	t.pending.Add(1)
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		queue.refs--
		if queue.refs == 0 && t.queues[sessionID] == queue {
			delete(t.queues, sessionID)
		}
		t.mu.Unlock()
		t.pending.Done()
	}()
	queue.lock <- struct{}{}
	defer func() { <-queue.lock }()
	return operation()
}

// StateOf reads task, report, and activity state from the Session projection.
func (t *TimelineStorage) StateOf(s *session.Session) *TimelineState {
	if t.stateHook != nil {
		if state := t.stateHook(s); state != nil {
			return state
		}
	}
	return t.projection.StateOf(s)
}

// Append serializes changes to one live Session and flushes its append-only
// log. change derives the record from the latest state; a nil record is a no-op.
func (t *TimelineStorage) Append(s *session.Session, recordType string, change func(state *TimelineState) (any, error)) error {
	if t.appendHook != nil {
		return t.appendHook(s, recordType, change)
	}
	return t.append(s, recordType, change)
}

func (t *TimelineStorage) append(s *session.Session, recordType string, change func(state *TimelineState) (any, error)) error {
	return t.enqueue(string(s.ID()), func() error {
		if !t.Available(s) {
			return NewTimelineError("Timeline requires a live session with durable persistence", CodePersistence, nil)
		}
		previous := t.StateOf(s)
		data, err := change(previous)
		if err != nil {
			return err
		}
		if data != nil {
			encoded, err := toJSONValue(data)
			if err != nil {
				return err
			}
			object, _ := sf.AsObject(encoded)
			if object == nil || object.At("sessionId") != string(s.ID()) {
				return NewTimelineError("Timeline update belongs to another session", "", nil)
			}
			annotations, _ := sf.AsArray(object.At("annotations"))
			if (recordType == RecordAnnotation && len(previous.View.Annotations) >= MaxAnnotations) ||
				(recordType == RecordImport && len(previous.View.Annotations)+len(annotations) > MaxAnnotations) {
				return NewTimelineError(fmt.Sprintf("Timeline can hold up to %d discussions per Session", MaxAnnotations), "", nil)
			}
			if recordType == RecordTree && len(stringify(data)) > CheckpointBytes {
				return NewTimelineError("Task tree updates can save up to 2 MiB. Shorten task details or split work across trees.", "", nil)
			}
			next := previous
			if recordType == RecordRequest {
				if _, err := zParse(requestRecordSchema, encoded); err != nil {
					return err
				}
			} else {
				next = foldRecord(previous, recordType, encoded)
				if next == previous {
					return NewTimelineError("Invalid Timeline update", "", nil)
				}
			}
			t.mu.Lock()
			urgent := t.unflushed[s]
			t.mu.Unlock()
			if change, ok := data.(PriorityRecord); ok {
				urgent = urgent || changesUrgentPriority(previous, next, change)
			}
			if _, err := session.AppendPluginRecord(s, recordType, encoded); err != nil {
				return err
			}
			t.mu.Lock()
			t.unflushed[s] = urgent
			t.mu.Unlock()
		}
		// A no-op can see a buffered record left by an unsuccessful flush.
		t.mu.Lock()
		urgent, buffered := t.unflushed[s]
		t.mu.Unlock()
		if !buffered {
			return nil
		}
		ok, err := t.flush(s)
		if err == nil && !ok {
			err = errors.New("No Session persistence listener")
		}
		if err != nil {
			return NewTimelineError("Timeline could not save the Session. Check storage and retry.", CodePersistence, err)
		}
		t.mu.Lock()
		delete(t.unflushed, s)
		t.mu.Unlock()
		if urgent {
			t.ctx.Emit(EventPriority, s)
		}
		return nil
	})
}

func (t *TimelineStorage) resolveAgent(id string) (coreagent.Agent, error) {
	if t.liveAgentHook != nil {
		if agent, ok := t.liveAgentHook(id); ok && agent != nil {
			return agent, nil
		}
	} else if registry := t.agents(); registry != nil {
		if agent, ok := registry.Get(session.SessionID(id)); ok && agent != nil {
			return agent, nil
		}
	}
	if t.controllerHook != nil {
		return t.controllerHook(id)
	}
	if controller, ok := cordis.Get(t.ctx, sessioncontroller.Key); ok && controller != nil {
		restored := controller.ResolveAgent(session.SessionID(id))
		if restored.Error != nil {
			return nil, restored.Error
		}
		if restored.Agent != nil {
			return restored.Agent, nil
		}
	}
	return nil, errors.New("Open the conversation before editing Timeline")
}

// Edit applies one owner edit. Only the owner Client can create feedback or
// set priority; model tools have narrower operations.
func (t *TimelineStorage) Edit(input UserEdit) (any, error) {
	if t.editHook != nil {
		return t.editHook(input)
	}
	request, err := parseUserEdit(input)
	if err != nil {
		return nil, err
	}
	agent, err := t.resolveAgent(request.SessionID)
	if err != nil {
		return nil, err
	}
	s := agent.Session()
	if ok, err := t.flush(s); err != nil {
		return nil, err
	} else if !ok {
		return nil, errors.New("Timeline requires durable session persistence")
	}
	switch request.Action {
	case "import", "remove":
		var transferred transferResult
		_, err := agent.RunMaintenance(func(signal context.Context) (any, error) {
			var err error
			transferred, err = t.transfer(agent, request, signal)
			return nil, err
		})
		if err != nil {
			return nil, err
		}
		if transferred.notice != nil {
			err := func() error {
				// Wake the agent after maintenance releases. Persist the admission receipt before acknowledging it.
				if err := agent.Followup(*transferred.notice); err != nil {
					return err
				}
				if request.Action == "import" {
					if ok, err := t.flush(s); err != nil {
						return err
					} else if !ok {
						return errors.New("Timeline continuation requires durable session persistence")
					}
				}
				return nil
			}()
			if err != nil {
				t.ctx.Logger().Warn("Timeline tree change saved, but its notification failed", map[string]any{"error": err.Error()})
			} else if result, ok := transferred.result.(*ImportResult); ok {
				result.Notified = true
			} else if result, ok := transferred.result.(*RemoveResult); ok {
				result.Notified = true
			}
		}
		return transferred.result, nil
	case "delivery":
		err := t.Append(s, RecordDelivery, func(state *TimelineState) (any, error) {
			for _, item := range state.View.Annotations {
				if item.ID != request.ID {
					continue
				}
				if item.Control == nil {
					break
				}
				if item.Control.Delivery != "sending" {
					return nil, nil
				}
				return DeliveryRecord{Version: 1, SessionID: string(s.ID()), ID: request.ID, Delivery: request.Delivery}, nil
			}
			return nil, errors.New("Unknown Timeline control request")
		})
		if err != nil {
			return nil, err
		}
		return &ActionResult{Action: "delivery"}, nil
	case "control":
		return t.control(s, request)
	case "priority":
		err := t.Append(s, RecordPriority, func(state *TimelineState) (any, error) {
			var task *Task
			for _, tree := range state.View.Trees {
				if tree.ID == request.Tree {
					if index := taskIndex(tree.Tasks, request.Task); index >= 0 {
						task = &tree.Tasks[index]
					}
				}
			}
			if task == nil || task.Status == "retired" {
				return nil, errors.New("Unknown available Timeline task")
			}
			if task.Priority == request.Priority.V {
				return nil, nil
			}
			return PriorityRecord{
				Version: 1, SessionID: string(s.ID()), TreeID: request.Tree, TaskID: task.ID,
				Priority: request.Priority.V, CreatedAt: now(),
			}, nil
		})
		if err != nil {
			return nil, err
		}
		return &ActionResult{Action: "priority"}, nil
	}
	var saved *Annotation
	var annotateContext any
	err = t.Append(s, RecordAnnotation, func(state *TimelineState) (any, error) {
		var existing *Annotation
		for index := range state.View.Annotations {
			if state.View.Annotations[index].ID == request.ID {
				existing = &state.View.Annotations[index]
			}
		}
		if existing != nil && (existing.Control != nil || existing.Text != request.Text || stringify(existing.Target) != stringify(*request.Target)) {
			return nil, errors.New("An annotation identity cannot be reused for different content")
		}
		target := *request.Target
		if target.Kind == "report" {
			var report *IntervalReport
			for index := range state.View.Reports {
				if state.View.Reports[index].ID == target.Report {
					report = &state.View.Reports[index]
				}
			}
			if report == nil {
				return nil, errors.New("Unknown Timeline report")
			}
			annotateContext = ReportContext{
				Kind: "report", Report: report.ID, Start: isoString(report.Start), End: isoString(report.End),
				Level: report.Level, Summary: report.Summary,
			}
		} else {
			var tree *Tree
			for index := range state.View.Trees {
				if state.View.Trees[index].ID == target.Tree {
					tree = &state.View.Trees[index]
				}
			}
			var task *Task
			if target.Kind == "task" && tree != nil {
				if index := taskIndex(tree.Tasks, target.Task); index >= 0 {
					task = &tree.Tasks[index]
				}
			}
			if tree == nil || (target.Kind == "task" && (task == nil || (task.Status == "retired" && existing == nil))) {
				return nil, errors.New("Unknown available Timeline task")
			}
			value := TaskContext{Kind: target.Kind, Tree: tree.ID, TreeTitle: tree.Title, Description: tree.Description}
			if task != nil {
				value.Task, value.TaskTitle, value.Status = Ref(task.ID), ptr(task.Title), Ref(task.Status)
				if measure := measureAll(tree.Tasks, false)[task.ID]; measure != nil {
					value.Progress = &ProgressValue{Progress: measure.Progress, Status: measure.Status}
				}
				value.Description, value.Note, value.Priority, value.Details = task.Description, task.Note, task.Priority, task.Details
			}
			annotateContext = value
		}
		if existing != nil {
			copied := *existing
			saved = &copied
			return nil, nil
		}
		saved = &Annotation{ID: request.ID, Target: target, Text: request.Text, CreatedAt: now()}
		return AnnotationRecord{Version: 1, SessionID: string(s.ID()), Annotation: *saved}, nil
	})
	if err != nil {
		return nil, err
	}
	if saved == nil || annotateContext == nil {
		return nil, errors.New("Timeline annotation was not saved")
	}
	return &AnnotateResult{Action: "annotate", Annotation: *saved, Context: annotateContext}, nil
}

type transferResult struct {
	result any
	notice *llm.Message
}

func userTextMessage(text string) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: "user"})
}

func digestHex(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func (t *TimelineStorage) transfer(agent coreagent.Agent, request UserEdit, signal context.Context) (transferResult, error) {
	s := agent.Session()
	aborted := func() error {
		if signal != nil && signal.Err() != nil {
			return context.Cause(signal)
		}
		return nil
	}
	var out transferResult
	if request.Action == "import" {
		checkpoint, err := CheckpointFromString(request.Content)
		if err != nil {
			return out, err
		}
		digest := digestHex(stringify(checkpoint.ToJSON()))
		if request.Copy {
			digest = digestHex(request.ID)
		}
		id := newID("tree", digest)
		reused := false
		err = t.Append(s, RecordImport, func(state *TimelineState) (any, error) {
			if err := aborted(); err != nil {
				return nil, err
			}
			for _, call := range state.Calls {
				if call.ID != request.ID {
					continue
				}
				if call.Tree != id {
					return nil, errors.New("Import request identity was already used for another checkpoint")
				}
				found := false
				for _, tree := range state.View.Trees {
					found = found || tree.ID == id
				}
				if !found {
					return nil, errors.New("This import was removed. Start a new import to restore it.")
				}
				reused = true
				return nil, nil
			}
			if prepared := state.PreparedImport; prepared != nil && prepared.CallID == request.ID {
				if prepared.Tree.ID != id {
					return nil, errors.New("Import request identity was already used for another checkpoint")
				}
				reused = true
				return nil, nil
			}
			var existing *Tree
			for index := range state.View.Trees {
				if state.View.Trees[index].ID == id {
					existing = &state.View.Trees[index]
				}
			}
			if existing == nil && len(state.View.Trees) >= t.config.MaxTrees() {
				return nil, fmt.Errorf("At most %d task trees; remove an unused tree first", t.config.MaxTrees())
			}
			if len(checkpoint.Tasks) > t.config.MaxTasks() {
				return nil, fmt.Errorf("At most %d tasks per tree", t.config.MaxTasks())
			}
			restored, err := checkpoint.Restore(id, now())
			if err != nil {
				return nil, err
			}
			tree := restored.Tree
			if existing != nil {
				tree = *existing
			}
			reused = existing != nil
			resume := "none"
			if len(restored.Resume) > 0 {
				resume = joinComma(restored.Resume)
			}
			noticeText := fmt.Sprintf("Continue task tree %s (%s) from its saved progress. Tasks active at the checkpoint: %s. Preserve other user pauses and recheck blockers.", stringify(tree.Title), tree.ID, resume)
			record := ImportRecord{
				Version: 1, SessionID: string(s.ID()), CallID: request.ID, Tree: tree,
				Annotations: []Annotation{}, Prepared: ptr(true),
			}
			if existing == nil {
				record.Annotations = restored.Annotations
			}
			if request.Continue {
				notice := userTextMessage(noticeText)
				record.Continuation = &ImportContinuation{ID: string(notice.ID), Text: noticeText}
			}
			return record, nil
		})
		if err != nil {
			return out, err
		}
		err = t.Append(s, RecordImportReady, func(state *TimelineState) (any, error) {
			if state.PreparedImport == nil || state.PreparedImport.CallID != request.ID {
				return nil, nil
			}
			if err := aborted(); err != nil {
				return nil, err
			}
			return ImportReadyRecord{Version: 1, SessionID: string(s.ID()), CallID: request.ID}, nil
		})
		if err != nil {
			return out, err
		}
		state := t.StateOf(s)
		var call *Call
		for index := range state.Calls {
			if state.Calls[index].ID == request.ID {
				call = &state.Calls[index]
			}
		}
		found := false
		for _, tree := range state.View.Trees {
			found = found || tree.ID == id
		}
		if call == nil || !found {
			return out, errors.New("Timeline import was not published")
		}
		notified := false
		if request.Continue && call.Continuation != nil {
			continuation := call.Continuation
			if call.Notified {
				// A cold Session can still have this request in its queue. Leave that occurrence intact.
				notified = true
				for _, message := range agent.Inbox().NextTurn() {
					if string(message.ID) == continuation.ID {
						notified = false
					}
				}
			} else {
				message := userTextMessage(continuation.Text)
				message.ID = llm.MessageID(continuation.ID)
				out.notice = &message
			}
		}
		out.result = &ImportResult{Action: "import", Tree: id, Reused: reused, Notified: notified}
	} else {
		removed, draft := false, false
		err := t.Append(s, RecordRemove, func(state *TimelineState) (any, error) {
			if err := aborted(); err != nil {
				return nil, err
			}
			if request.Draft != nil && *request.Draft && state.HasTurn {
				return nil, errors.New("This conversation has started. Remove the task tree from its menu instead.")
			}
			var tree *Tree
			for index := range state.View.Trees {
				if state.View.Trees[index].ID == request.Tree {
					tree = &state.View.Trees[index]
				}
			}
			if tree == nil {
				return nil, nil
			}
			removed = true
			draft = !state.HasTurn
			if !draft {
				notice := userTextMessage(fmt.Sprintf("User removed task tree %s (%s) from this session. Leave it removed unless the user requests it again.", stringify(tree.Title), tree.ID))
				out.notice = &notice
			}
			return RemovalRecord{Version: 1, SessionID: string(s.ID()), TreeID: tree.ID}, nil
		})
		if err != nil {
			return out, err
		}
		out.result = &RemoveResult{Action: "remove", Removed: removed, Draft: draft}
	}
	if err := aborted(); err != nil {
		return out, err
	}
	return out, nil
}

func joinComma(items []string) string {
	text := ""
	for index, item := range items {
		if index > 0 {
			text += ", "
		}
		text += item
	}
	return text
}

// control saves before admission. The write queue arbitrates duplicate
// requests from every Client.
func (t *TimelineStorage) control(s *session.Session, request UserEdit) (any, error) {
	var saved *Annotation
	dispatch := false
	var controlContext any
	err := t.Append(s, RecordAnnotation, func(state *TimelineState) (any, error) {
		var existing *Annotation
		for index := range state.View.Annotations {
			if state.View.Annotations[index].ID == request.ID {
				existing = &state.View.Annotations[index]
			}
		}
		if existing != nil && (existing.Control == nil || existing.Control.Action != request.Intent || existing.Text != request.Text ||
			stringify(existing.Target) != stringify(*request.Target)) {
			return nil, errors.New("A request identity cannot be reused for different content")
		}
		// A timeout is permission for an explicit new attempt, not an automatic retry or a failure.
		found := existing
		if found == nil {
			found = pendingControl(state.View.Annotations, *request.Target, state.View.Trees, now())
		}
		if found != nil {
			copied := *found
			saved = &copied
			controlContext = ControlContext{Target: found.Target}
			return nil, nil
		}
		target := *request.Target
		var tree *Tree
		for index := range state.View.Trees {
			if state.View.Trees[index].ID == target.Tree {
				tree = &state.View.Trees[index]
			}
		}
		var task *Task
		if target.Kind == "task" && tree != nil {
			if index := taskIndex(tree.Tasks, target.Task); index >= 0 {
				task = &tree.Tasks[index]
			}
		}
		if tree == nil || (target.Kind == "task" && (task == nil || task.Status == "retired")) {
			return nil, errors.New("Unknown available Timeline task")
		}
		value := ControlContext{Target: target, TreeTitle: ptr(tree.Title), full: true}
		if task != nil {
			value.TaskTitle = ptr(task.Title)
		}
		controlContext = value
		saved = &Annotation{
			ID: request.ID, Target: target, Text: request.Text, CreatedAt: now(),
			Control: &Control{Action: request.Intent, Delivery: "sending"},
		}
		dispatch = true
		return AnnotationRecord{Version: 1, SessionID: string(s.ID()), Annotation: *saved}, nil
	})
	if err != nil {
		return nil, err
	}
	if saved == nil {
		return nil, errors.New("Timeline request was not saved")
	}
	// The reducer can observe that the requested plan state has already been reached.
	annotation := *saved
	var current *Annotation
	for _, item := range t.StateOf(s).View.Annotations {
		if item.ID == saved.ID {
			copied := item
			current = &copied
		}
	}
	if current != nil {
		annotation = *current
	}
	return &ControlResult{
		Action: "control", Annotation: annotation,
		Dispatch: dispatch && current != nil && current.Control != nil && current.Control.Outcome == nil,
		Context:  controlContext,
	}, nil
}
