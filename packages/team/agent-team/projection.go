// Port of DSH packages/team/agent-team/src/projection.ts.
//
// Team state projected incrementally from committed Session events, with a
// durable-only client view.

package agentteam

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"sync"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// ProjectionKey is the projection key owned by this package.
const ProjectionKey sessionprojection.ProjectionKey = "agentTeam"

// ProjectionStateVersion is the `agentTeam` persisted-cache version.
const ProjectionStateVersion = 7

// maxSafeInteger is JavaScript's Number.MAX_SAFE_INTEGER.
const maxSafeInteger = int64(1)<<53 - 1

// numericTaskIDPattern matches the numeric task id form `task-<digits>`.
var numericTaskIDPattern = regexp.MustCompile(`^task-([0-9]+)$`)

// TeamState is the task board and saved mode selected by durable Team
// identity. Mode changes preserve the task collection reference.
type TeamState struct {
	// Enabled is the saved selection; EnabledSet is false until an explicit
	// selection or historical task (DSH optional `enabled`).
	Enabled    bool
	EnabledSet bool
	ID         TeamID
	Tasks      []TeamTaskSnapshot
	// NextTaskNumber is the next numeric task id suffix.
	NextTaskNumber int64
}

// TeamProjectionState is the checkpoint-safe state for the Team owned by the
// projected Session.
type TeamProjectionState struct {
	TeamState
	InheritedEventCount session.SessionLogOffset
	Failure             string
	// viewCache keeps the client view identity stable while the task
	// collection and mode stay unchanged (DSH's WeakMap keyed by `tasks`).
	viewCache *projectionViewCache
}

// projectionViewCache memoizes one state's client view.
type projectionViewCache struct {
	mu      sync.Mutex
	length  int
	data    uintptr
	enabled bool
	view    *TeamProjection
}

// MarshalJSON writes the persisted `agentTeam` row in DSH's member order
// (enabled only once a selection or historical task set it).
func (s *TeamProjectionState) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(`{"inheritedEventCount":`)
	buf.WriteString(strconv.FormatInt(int64(s.InheritedEventCount), 10))
	buf.WriteString(`,"id":`)
	encodedID, err := json.Marshal(string(s.ID))
	if err != nil {
		return nil, err
	}
	buf.Write(encodedID)
	buf.WriteString(`,"tasks":`)
	encodedTasks, err := json.Marshal(s.Tasks)
	if err != nil {
		return nil, err
	}
	buf.Write(encodedTasks)
	buf.WriteString(`,"nextTaskNumber":`)
	buf.WriteString(strconv.FormatInt(s.NextTaskNumber, 10))
	if s.EnabledSet {
		buf.WriteString(`,"enabled":`)
		if s.Enabled {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	}
	if s.Failure != "" {
		buf.WriteString(`,"failure":`)
		encodedFailure, err := json.Marshal(s.Failure)
		if err != nil {
			return nil, err
		}
		buf.Write(encodedFailure)
	}
	buf.WriteString("}")
	return buf.Bytes(), nil
}

// EmptyTeamState constructs empty state for one Team identity.
func EmptyTeamState(rootID session.SessionID, inheritedEventCount session.SessionLogOffset) *TeamProjectionState {
	return &TeamProjectionState{
		TeamState:           TeamState{ID: NewTeamID(rootID), Tasks: []TeamTaskSnapshot{}, NextTaskNumber: 1},
		InheritedEventCount: inheritedEventCount,
	}
}

// strictObject decodes one object and rejects unknown members (zod
// `.strict()`).
func strictObject(raw json.RawMessage, allowed map[string]bool) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for key := range fields {
		if !allowed[key] {
			return nil, fmt.Errorf("unrecognized key %q", key)
		}
	}
	return fields, nil
}

// requiredField reads one required member.
func requiredField(fields map[string]json.RawMessage, key string) (json.RawMessage, error) {
	value, ok := fields[key]
	if !ok {
		return nil, fmt.Errorf("missing required field %q", key)
	}
	return value, nil
}

// decodeSafeInteger decodes one integral number within [min, max].
func decodeSafeInteger(raw json.RawMessage, min, maxValue int64) (int64, error) {
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		return 0, err
	}
	value, err := number.Int64()
	if err != nil {
		return 0, err
	}
	if value < min || value > maxValue {
		return 0, fmt.Errorf("number %d is outside [%d, %d]", value, min, maxValue)
	}
	return value, nil
}

// decodeString decodes one required non-empty-or-any string.
func decodeString(raw json.RawMessage, nonEmpty bool) (string, error) {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return "", err
	}
	if nonEmpty && text == "" {
		return "", fmt.Errorf("string must contain at least 1 character")
	}
	return text, nil
}

// decodeTeamTaskID decodes one branded task id and validates its numeric
// suffix.
func decodeTeamTaskID(raw json.RawMessage) (TeamTaskID, error) {
	text, err := decodeString(raw, true)
	if err != nil {
		return "", err
	}
	if match := numericTaskIDPattern.FindStringSubmatch(text); match != nil {
		number, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil || number > maxSafeInteger || number < 0 {
			return "", fmt.Errorf("numeric task id suffix must be a safe integer")
		}
	}
	return NewTeamTaskID(text), nil
}

// decodeTeamTaskSnapshot decodes one strict durable task snapshot.
func decodeTeamTaskSnapshot(raw json.RawMessage) (TeamTaskSnapshot, error) {
	fields, err := strictObject(raw, map[string]bool{
		"id": true, "revision": true, "subject": true, "description": true, "status": true,
		"ownerId": true, "ownerName": true, "blockedBy": true, "writeScopes": true,
	})
	if err != nil {
		return TeamTaskSnapshot{}, err
	}
	var task TeamTaskSnapshot
	idRaw, err := requiredField(fields, "id")
	if err != nil {
		return TeamTaskSnapshot{}, err
	}
	if task.ID, err = decodeTeamTaskID(idRaw); err != nil {
		return TeamTaskSnapshot{}, err
	}
	revisionRaw, err := requiredField(fields, "revision")
	if err != nil {
		return TeamTaskSnapshot{}, err
	}
	if task.Revision, err = decodeSafeInteger(revisionRaw, 1, maxSafeInteger); err != nil {
		return TeamTaskSnapshot{}, err
	}
	subjectRaw, err := requiredField(fields, "subject")
	if err != nil {
		return TeamTaskSnapshot{}, err
	}
	if task.Subject, err = decodeString(subjectRaw, false); err != nil {
		return TeamTaskSnapshot{}, err
	}
	descriptionRaw, err := requiredField(fields, "description")
	if err != nil {
		return TeamTaskSnapshot{}, err
	}
	if task.Description, err = decodeString(descriptionRaw, false); err != nil {
		return TeamTaskSnapshot{}, err
	}
	statusRaw, err := requiredField(fields, "status")
	if err != nil {
		return TeamTaskSnapshot{}, err
	}
	status, err := decodeString(statusRaw, false)
	if err != nil {
		return TeamTaskSnapshot{}, err
	}
	switch status {
	case TaskPending, TaskInProgress, TaskCompleted, TaskDeleted:
		task.Status = status
	default:
		return TeamTaskSnapshot{}, fmt.Errorf("invalid status %q", status)
	}
	if ownerRaw, ok := fields["ownerId"]; ok {
		if task.OwnerID, err = decodeString(ownerRaw, true); err != nil {
			return TeamTaskSnapshot{}, err
		}
	}
	if nameRaw, ok := fields["ownerName"]; ok {
		if task.OwnerName, err = decodeString(nameRaw, true); err != nil {
			return TeamTaskSnapshot{}, err
		}
		if task.OwnerID == "" {
			return TeamTaskSnapshot{}, fmt.Errorf("task ownerName requires ownerId")
		}
	}
	blockedRaw, err := requiredField(fields, "blockedBy")
	if err != nil {
		return TeamTaskSnapshot{}, err
	}
	var blocked []json.RawMessage
	if err := json.Unmarshal(blockedRaw, &blocked); err != nil {
		return TeamTaskSnapshot{}, err
	}
	task.BlockedBy = make([]TeamTaskID, 0, len(blocked))
	for _, item := range blocked {
		blocker, err := decodeTeamTaskID(item)
		if err != nil {
			return TeamTaskSnapshot{}, err
		}
		task.BlockedBy = append(task.BlockedBy, blocker)
	}
	scopesRaw, err := requiredField(fields, "writeScopes")
	if err != nil {
		return TeamTaskSnapshot{}, err
	}
	if err := json.Unmarshal(scopesRaw, &task.WriteScopes); err != nil {
		return TeamTaskSnapshot{}, err
	}
	if task.WriteScopes == nil {
		task.WriteScopes = []string{}
	}
	return task, nil
}

// decodeTeamProjectionState decodes a persisted Team projection row strictly.
func decodeTeamProjectionState(raw json.RawMessage) (*TeamProjectionState, error) {
	fields, err := strictObject(raw, map[string]bool{
		"inheritedEventCount": true, "enabled": true, "id": true, "tasks": true,
		"nextTaskNumber": true, "failure": true,
	})
	if err != nil {
		return nil, err
	}
	state := &TeamProjectionState{}
	inheritedRaw, err := requiredField(fields, "inheritedEventCount")
	if err != nil {
		return nil, err
	}
	inherited, err := decodeSafeInteger(inheritedRaw, 0, maxSafeInteger)
	if err != nil {
		return nil, err
	}
	state.InheritedEventCount = session.SessionLogOffset(inherited)
	idRaw, err := requiredField(fields, "id")
	if err != nil {
		return nil, err
	}
	id, err := decodeString(idRaw, true)
	if err != nil {
		return nil, err
	}
	state.ID = TeamID(id)
	if enabledRaw, ok := fields["enabled"]; ok {
		if err := json.Unmarshal(enabledRaw, &state.Enabled); err != nil {
			return nil, err
		}
		state.EnabledSet = true
	}
	tasksRaw, err := requiredField(fields, "tasks")
	if err != nil {
		return nil, err
	}
	var tasks []json.RawMessage
	if err := json.Unmarshal(tasksRaw, &tasks); err != nil {
		return nil, err
	}
	state.Tasks = make([]TeamTaskSnapshot, 0, len(tasks))
	for _, item := range tasks {
		task, err := decodeTeamTaskSnapshot(item)
		if err != nil {
			return nil, err
		}
		state.Tasks = append(state.Tasks, task)
	}
	nextRaw, err := requiredField(fields, "nextTaskNumber")
	if err != nil {
		return nil, err
	}
	if state.NextTaskNumber, err = decodeSafeInteger(nextRaw, 1, maxSafeInteger); err != nil {
		return nil, err
	}
	if failureRaw, ok := fields["failure"]; ok {
		if state.Failure, err = decodeString(failureRaw, false); err != nil {
			return nil, err
		}
	}
	return state, nil
}

// applyProjectionEvent folds one committed event and records the first
// rejected persisted record as the state's failure.
func applyProjectionEvent(state *TeamProjectionState, event session.SessionEvent) *TeamProjectionState {
	next, err := applyProjectionEventUnchecked(state, event)
	if err != nil {
		return &TeamProjectionState{
			TeamState:           state.TeamState,
			InheritedEventCount: state.InheritedEventCount,
			Failure:             firstFailure(state.Failure, err.Error()),
		}
	}
	if next == nil {
		return state
	}
	return next
}

// firstFailure keeps the already recorded failure.
func firstFailure(existing, fresh string) string {
	if existing != "" {
		return existing
	}
	return fresh
}

// applyProjectionEventUnchecked is the pure transition; a nil result with no
// error means the event is not the unit's.
func applyProjectionEventUnchecked(state *TeamProjectionState, event session.SessionEvent) (*TeamProjectionState, error) {
	switch event.Type {
	case EventMode:
		if event.Seq < session.SessionSeq(state.InheritedEventCount) {
			return nil, nil
		}
		raw, err := marshalEventData(event.Data)
		if err != nil {
			return nil, err
		}
		fields, err := strictObject(raw, map[string]bool{"enabled": true})
		if err != nil {
			return nil, fmt.Errorf("persisted Agent Teams %s payload is invalid", EventMode)
		}
		enabledRaw, err := requiredField(fields, "enabled")
		if err != nil {
			return nil, fmt.Errorf("persisted Agent Teams %s payload is invalid", EventMode)
		}
		var enabled bool
		if err := json.Unmarshal(enabledRaw, &enabled); err != nil {
			return nil, fmt.Errorf("persisted Agent Teams %s payload is invalid", EventMode)
		}
		next := *state
		next.Enabled = enabled
		next.EnabledSet = true
		return &next, nil
	case EventTask:
	default:
		return nil, nil
	}
	if state.Failure != "" {
		return nil, nil
	}
	raw, err := marshalEventData(event.Data)
	if err != nil {
		return nil, fmt.Errorf("persisted Agent Teams %s payload is invalid", EventTask)
	}
	selector, err := strictObject(raw, map[string]bool{"version": true, "teamId": true})
	if err != nil {
		// The selector schema is `.loose()`: unknown members are ignored, so
		// only a malformed envelope fails here.
		selector, err = looseObject(raw)
		if err != nil {
			return nil, fmt.Errorf("persisted Agent Teams %s payload is invalid", EventTask)
		}
	}
	versionRaw, err := requiredField(selector, "version")
	if err != nil {
		return nil, fmt.Errorf("persisted Agent Teams %s payload is invalid", EventTask)
	}
	version, err := decodeSafeInteger(versionRaw, 0, maxSafeInteger)
	if err != nil {
		return nil, fmt.Errorf("persisted Agent Teams %s payload is invalid", EventTask)
	}
	teamIDRaw, err := requiredField(selector, "teamId")
	if err != nil {
		return nil, fmt.Errorf("persisted Agent Teams %s payload is invalid", EventTask)
	}
	teamID, err := decodeString(teamIDRaw, true)
	if err != nil {
		return nil, fmt.Errorf("persisted Agent Teams %s payload is invalid", EventTask)
	}
	if TeamID(teamID) != state.ID {
		return nil, nil
	}
	if version != 2 {
		return nil, fmt.Errorf("unsupported Agent Teams event version %d", version)
	}
	task, err := decodeTeamTaskEvent(raw)
	if err != nil {
		return nil, fmt.Errorf("persisted Agent Teams %s payload is invalid", EventTask)
	}
	return applyTask(state, task)
}

// looseObject decodes one JSON object without rejecting unknown members.
func looseObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	return fields, nil
}

// decodeTeamTaskEvent decodes one strict version-2 task event.
func decodeTeamTaskEvent(raw json.RawMessage) (TeamTaskSnapshot, error) {
	fields, err := strictObject(raw, map[string]bool{"version": true, "teamId": true, "task": true})
	if err != nil {
		return TeamTaskSnapshot{}, err
	}
	versionRaw, err := requiredField(fields, "version")
	if err != nil {
		return TeamTaskSnapshot{}, err
	}
	version, err := decodeSafeInteger(versionRaw, 2, 2)
	if err != nil || version != 2 {
		return TeamTaskSnapshot{}, fmt.Errorf("version must be 2")
	}
	if _, err := requiredField(fields, "teamId"); err != nil {
		return TeamTaskSnapshot{}, err
	}
	taskRaw, err := requiredField(fields, "task")
	if err != nil {
		return TeamTaskSnapshot{}, err
	}
	return decodeTeamTaskSnapshot(taskRaw)
}

// replaceAt replaces the item at index, appending when index < 0.
func replaceAt(items []TeamTaskSnapshot, index int, item TeamTaskSnapshot) []TeamTaskSnapshot {
	next := make([]TeamTaskSnapshot, len(items), len(items)+1)
	copy(next, items)
	if index < 0 {
		return append(next, item)
	}
	next[index] = item
	return next
}

// applyTask folds one committed task revision.
func applyTask(state *TeamProjectionState, task TeamTaskSnapshot) (*TeamProjectionState, error) {
	index := -1
	var prior *TeamTaskSnapshot
	for i := range state.Tasks {
		if state.Tasks[i].ID == task.ID {
			index = i
			prior = &state.Tasks[i]
			break
		}
	}
	if prior == nil && task.Revision != 1 {
		return nil, fmt.Errorf(`team task "%s" must begin at revision 1`, task.ID)
	}
	if prior != nil && task.Revision != prior.Revision+1 {
		return nil, fmt.Errorf(`team task "%s" revision is not contiguous`, task.ID)
	}
	if err := AssertTaskGraphCandidate(state.Tasks, task); err != nil {
		return nil, err
	}
	nextTaskNumber := state.NextTaskNumber
	if match := numericTaskIDPattern.FindStringSubmatch(task.ID); match != nil {
		number, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil || number > maxSafeInteger {
			number = maxSafeInteger
		}
		if number == maxSafeInteger {
			nextTaskNumber = max(nextTaskNumber, maxSafeInteger)
		} else {
			nextTaskNumber = max(nextTaskNumber, number+1)
		}
	}
	next := *state
	next.Tasks = replaceAt(state.Tasks, index, task)
	next.NextTaskNumber = nextTaskNumber
	if !state.EnabledSet {
		next.Enabled = true
		next.EnabledSet = true
	}
	return &next, nil
}

// buildTeamProjection constructs the client view.
func buildTeamProjection(state *TeamProjectionState) *TeamProjection {
	view := &TeamProjection{Enabled: state.EnabledSet && state.Enabled, Tasks: []TeamTaskView{}, Failure: state.Failure}
	for _, task := range state.Tasks {
		if task.Status == TaskDeleted {
			continue
		}
		view.Tasks = append(view.Tasks, ProjectTaskView(&state.TeamState, task))
	}
	return view
}

// TeamProjectionView derives the durable client view of one Team state,
// reused while tasks and mode remain unchanged.
func TeamProjectionView(state *TeamProjectionState) *TeamProjection {
	if state.Failure == "" {
		cache := state.viewCache
		if cache != nil {
			data, length := sliceIdentity(state.Tasks)
			cache.mu.Lock()
			enabled := state.EnabledSet && state.Enabled
			if cache.view != nil && cache.enabled == enabled && cache.length == length && cache.data == data {
				view := cache.view
				cache.mu.Unlock()
				return view
			}
			cache.mu.Unlock()
		} else {
			cache = &projectionViewCache{}
		}
		view := buildTeamProjection(state)
		data, length := sliceIdentity(state.Tasks)
		cache.mu.Lock()
		cache.data, cache.length, cache.enabled, cache.view = data, length, state.EnabledSet && state.Enabled, view
		cache.mu.Unlock()
		if state.viewCache == nil {
			state.viewCache = cache
		}
		return view
	}
	return buildTeamProjection(state)
}

// sliceIdentity reports the data pointer and length of one slice (DSH
// compares the array reference).
func sliceIdentity(items []TeamTaskSnapshot) (uintptr, int) {
	if len(items) == 0 {
		return 0, 0
	}
	return reflect.ValueOf(items).Pointer(), len(items)
}

// TeamProjectionDefinition is the Team projection selected by the projected
// Session identity; the wire view carries the selection and task board.
// Current subagents are supplied separately by the `subagentCatalog`
// projection. Version-7 checkpoints without owner names remain usable
// without backfilling.
func TeamProjectionDefinition() sessionprojection.ProjectionDefinition[*TeamProjectionState] {
	return sessionprojection.ProjectionDefinition[*TeamProjectionState]{
		Key:          ProjectionKey,
		StateVersion: ProjectionStateVersion,
		StateSchema:  decodeTeamProjectionState,
		Init: func(header session.SessionHeader, inherited session.SessionLogOffset) *TeamProjectionState {
			return EmptyTeamState(header.ID, inherited)
		},
		Apply: applyProjectionEvent,
		Wire: &sessionprojection.Wire[*TeamProjectionState]{
			ViewSchema: validateTeamProjectionView,
			View: func(state *TeamProjectionState) any {
				return TeamProjectionView(state)
			},
		},
	}
}

// validateTeamProjectionView checks the wire payload before it leaves the
// host (zod `teamProjectionSchema.parse`).
func validateTeamProjectionView(view any) error {
	projection, ok := view.(*TeamProjection)
	if !ok {
		if view == nil {
			return nil
		}
		return fmt.Errorf("agentTeam view has an unexpected type %T", view)
	}
	for _, task := range projection.Tasks {
		if task.ID == "" || task.Revision < 1 || task.Revision > maxSafeInteger {
			return fmt.Errorf("agentTeam task id or revision is invalid")
		}
		switch task.Status {
		case TaskPending, TaskInProgress, TaskCompleted, TaskDeleted:
		default:
			return fmt.Errorf("agentTeam task status %q is invalid", task.Status)
		}
		if task.OwnerName != "" && task.OwnerID == "" {
			return fmt.Errorf("agentTeam task ownerName requires ownerId")
		}
		if task.BlockedBy == nil || task.WriteScopes == nil || task.WriteScopeWarnings == nil {
			return fmt.Errorf("agentTeam task collections must be arrays")
		}
	}
	return nil
}

// NormalizeWriteScope is the exported workspace-relative write-scope
// normalizer (Go test and reuse surface; DSH `writeScope`).
func NormalizeWriteScope(value string) (string, error) { return writeScope(value) }

// NormalizeRequiredText is the exported text normalizer (DSH `requiredText`).
func NormalizeRequiredText(value, field string, maxLength int) (string, error) {
	return requiredText(value, field, maxLength)
}

// DecodeTeamProjectionState decodes one persisted `agentTeam` row strictly
// (DSH `teamProjectionEntrySchema.parse`).
func DecodeTeamProjectionState(raw []byte) (*TeamProjectionState, error) {
	return decodeTeamProjectionState(raw)
}
