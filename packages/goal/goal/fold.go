// Port of DSH packages/goal/goal/src/fold.ts.
//
// Pure replay fold and strict decoder for durable goal changes.

package goal

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

var snapshotOperations = map[GoalOperation]bool{OpCreate: true, OpEdit: true, OpPause: true, OpResume: true, OpComplete: true, OpBlock: true}

var phases = map[GoalPhase]bool{PhaseActive: true, PhasePaused: true, PhaseBlocked: true, PhaseComplete: true}

var kebabCode = regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`)

// GoalFoldState is the mutable accumulator kept private to the pure fold.
type GoalFoldState struct {
	Goal          *GoalSnapshot
	RoundsStarted int64
	CreatedAt     *int64
	UpdatedAt     *int64
	LastRef       *GoalRef
	SeenGoalIDs   map[GoalID]bool
	// seenOrder keeps SeenGoalIDs in insertion order (JS Set order).
	seenOrder []GoalID
}

// EmptyGoalFoldState builds an empty replay accumulator.
func EmptyGoalFoldState() *GoalFoldState {
	return &GoalFoldState{SeenGoalIDs: map[GoalID]bool{}}
}

func (s *GoalFoldState) addSeen(id GoalID) {
	if !s.SeenGoalIDs[id] {
		s.SeenGoalIDs[id] = true
		s.seenOrder = append(s.seenOrder, id)
	}
}

func sortedKeys(object *sf.Object) string {
	keys := slices.Clone(object.Keys())
	slices.Sort(keys)
	return strings.Join(keys, ",")
}

func positiveInteger(value sf.Value, field string) (int64, error) {
	n, ok := sf.AsNumber(value)
	if !ok || !sf.IsSafeInteger(value) || n < 1 {
		return 0, fmt.Errorf("goal change %s must be a positive safe integer", field)
	}
	return int64(n), nil
}

func nonNegativeInteger(value sf.Value, field string) (int64, error) {
	n, ok := sf.AsNumber(value)
	if !ok || !sf.IsSafeInteger(value) || n < 0 {
		return 0, fmt.Errorf("goal change %s must be a non-negative safe integer", field)
	}
	return int64(n), nil
}

func decodeBlockReason(value sf.Value) (*GoalBlockReason, error) {
	object, ok := sf.AsObject(value)
	if !ok || sortedKeys(object) != "code,message" {
		return nil, errors.New("goal change goal.blockedReason must have exactly code and message fields")
	}
	code, ok := sf.AsString(object.At("code"))
	if !ok || !kebabCode.MatchString(code) {
		return nil, errors.New("goal change goal.blockedReason.code must be lower-kebab-case")
	}
	message, ok := sf.AsString(object.At("message"))
	if !ok || strings.TrimSpace(message) == "" || message != jsTrim(message) {
		return nil, errors.New("goal change goal.blockedReason.message must be non-empty and normalized")
	}
	return &GoalBlockReason{Code: code, Message: message}, nil
}

func decodeSnapshot(value sf.Value) (GoalSnapshot, error) {
	object, ok := sf.AsObject(value)
	if !ok {
		return GoalSnapshot{}, errors.New("goal change goal must be a record")
	}
	id, ok := sf.AsString(object.At("id"))
	if !ok || id == "" {
		return GoalSnapshot{}, errors.New("goal change goal.id must be a non-empty string")
	}
	objective, ok := sf.AsString(object.At("objective"))
	if !ok || jsTrim(objective) == "" || objective != jsTrim(objective) {
		return GoalSnapshot{}, errors.New("goal change goal.objective must be non-empty and normalized")
	}
	phase, ok := sf.AsString(object.At("phase"))
	if !ok || !phases[phase] {
		return GoalSnapshot{}, errors.New("goal change goal.phase is invalid")
	}
	expected := "id,maxGoalRounds,objective,phase,revision"
	if phase == PhaseBlocked {
		expected = "blockedReason,id,maxGoalRounds,objective,phase,revision"
	}
	if sortedKeys(object) != expected {
		return GoalSnapshot{}, fmt.Errorf("goal change goal for phase %s must have exactly %s fields", phase, expected)
	}
	revision, err := positiveInteger(object.At("revision"), "goal.revision")
	if err != nil {
		return GoalSnapshot{}, err
	}
	maxRounds, err := positiveInteger(object.At("maxGoalRounds"), "goal.maxGoalRounds")
	if err != nil {
		return GoalSnapshot{}, err
	}
	snapshot := GoalSnapshot{ID: id, Revision: revision, Objective: objective, Phase: phase, MaxGoalRounds: maxRounds}
	if phase == PhaseBlocked {
		reason, err := decodeBlockReason(object.At("blockedReason"))
		if err != nil {
			return GoalSnapshot{}, err
		}
		snapshot.BlockedReason = reason
	}
	return snapshot, nil
}

func decodeRef(value sf.Value) (GoalRef, error) {
	object, ok := sf.AsObject(value)
	if !ok || sortedKeys(object) != "id,revision" {
		return GoalRef{}, errors.New("goal clear tombstone must have exactly id and revision fields")
	}
	id, ok := sf.AsString(object.At("id"))
	if !ok || id == "" {
		return GoalRef{}, errors.New("goal clear tombstone id must be a non-empty string")
	}
	revision, err := positiveInteger(object.At("revision"), "cleared.revision")
	if err != nil {
		return GoalRef{}, err
	}
	return GoalRef{ID: id, Revision: revision}, nil
}

// DecodeGoalChange decodes a value that declares itself as a goal change.
// Unrelated values return (nil, nil); malformed goal changes fail replay
// loudly.
func DecodeGoalChange(value sf.Value) (*GoalChangeMeta, error) {
	object, ok := sf.AsObject(value)
	if !ok {
		return nil, nil
	}
	if kind, _ := sf.AsString(object.At("kind")); kind != EventGoalChange {
		return nil, nil
	}
	if version, ok := sf.AsNumber(object.At("version")); !ok || version != GOAL_CHANGE_VERSION {
		return nil, fmt.Errorf("unsupported goal change version %s", jsString(object.At("version")))
	}
	operation, isString := sf.AsString(object.At("operation"))
	if isString && operation == OpClear {
		allowed := "cleared,clearedAt,kind,operation,version"
		if sortedKeys(object) != allowed {
			return nil, fmt.Errorf("goal clear change must have exactly %s fields", allowed)
		}
		cleared, err := decodeRef(object.At("cleared"))
		if err != nil {
			return nil, err
		}
		clearedAt, err := nonNegativeInteger(object.At("clearedAt"), "clearedAt")
		if err != nil {
			return nil, err
		}
		return &GoalChangeMeta{Operation: OpClear, Cleared: cleared, ClearedAt: clearedAt}, nil
	}
	if !isString || !snapshotOperations[operation] {
		return nil, errors.New("goal change operation is invalid")
	}
	allowed := "createdAt,goal,kind,operation,roundsStarted,updatedAt,version"
	if sortedKeys(object) != allowed {
		return nil, fmt.Errorf("goal snapshot change must have exactly %s fields", allowed)
	}
	createdAt, err := nonNegativeInteger(object.At("createdAt"), "createdAt")
	if err != nil {
		return nil, err
	}
	updatedAt, err := nonNegativeInteger(object.At("updatedAt"), "updatedAt")
	if err != nil {
		return nil, err
	}
	if updatedAt < createdAt {
		return nil, errors.New("goal change updatedAt cannot precede createdAt")
	}
	goal, err := decodeSnapshot(object.At("goal"))
	if err != nil {
		return nil, err
	}
	rounds, err := nonNegativeInteger(object.At("roundsStarted"), "roundsStarted")
	if err != nil {
		return nil, err
	}
	return &GoalChangeMeta{Operation: operation, Goal: goal, RoundsStarted: rounds, CreatedAt: createdAt, UpdatedAt: updatedAt}, nil
}

// goalSource narrows model attribution to a valid goal source; nil for
// another source kind.
func goalSource(source sf.Value) (*GoalMessageSource, error) {
	object, ok := sf.AsObject(source)
	if !ok {
		return nil, nil
	}
	if kind, _ := sf.AsString(object.At("kind")); kind != SourceKind {
		return nil, nil
	}
	id, idOK := sf.AsString(object.At("goalId"))
	revision, revisionOK := sf.AsNumber(object.At("revision"))
	round, roundOK := sf.AsNumber(object.At("round"))
	if !idOK || id == "" || !revisionOK || !sf.IsSafeInteger(revision) || revision < 1 || !roundOK || !sf.IsSafeInteger(round) || round < 1 {
		return nil, errors.New("goal message source is invalid")
	}
	return &GoalMessageSource{Kind: SourceKind, GoalID: id, Revision: int64(revision), Round: int64(round)}, nil
}

func requireSameDefinition(current, next GoalSnapshot, operation GoalOperation) error {
	if next.Objective != current.Objective || next.MaxGoalRounds != current.MaxGoalRounds {
		return fmt.Errorf("goal %s cannot change objective or maxGoalRounds", operation)
	}
	return nil
}

func requireNextRevision(current GoalSnapshot, next GoalRef, operation GoalOperation) error {
	if next.ID != current.ID || next.Revision != current.Revision+1 {
		return fmt.Errorf("goal %s must advance the current goal by one revision", operation)
	}
	return nil
}

func sameBlockReason(a, b *GoalBlockReason) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func validateSnapshotTransition(state *GoalFoldState, change *GoalChangeMeta, current GoalSnapshot) error {
	next := change.Goal
	if err := requireNextRevision(current, next.Ref(), change.Operation); err != nil {
		return err
	}
	if state.UpdatedAt == nil {
		return errors.New("current goal fold lacks updatedAt")
	}
	if state.CreatedAt == nil || change.CreatedAt != *state.CreatedAt || change.UpdatedAt < *state.UpdatedAt || change.RoundsStarted != state.RoundsStarted {
		return fmt.Errorf("goal %s does not preserve the current counters and timestamps", change.Operation)
	}
	switch change.Operation {
	case OpEdit:
		if next.Phase != current.Phase || !sameBlockReason(next.BlockedReason, current.BlockedReason) {
			return errors.New("goal edit cannot change phase or blocked reason")
		}
	case OpPause:
		if err := requireSameDefinition(current, next, change.Operation); err != nil {
			return err
		}
		if current.Phase != PhaseActive || next.Phase != PhasePaused {
			return errors.New("goal pause has an invalid phase transition")
		}
	case OpResume:
		if err := requireSameDefinition(current, next, change.Operation); err != nil {
			return err
		}
		resumable := current.Phase == PhaseActive || current.Phase == PhasePaused || current.Phase == PhaseBlocked
		if !resumable || next.Phase != PhaseActive || state.RoundsStarted >= next.MaxGoalRounds {
			return errors.New("goal resume has an invalid phase transition or exhausted round budget")
		}
	case OpComplete:
		if err := requireSameDefinition(current, next, change.Operation); err != nil {
			return err
		}
		if current.Phase == PhaseComplete || next.Phase != PhaseComplete {
			return errors.New("goal complete has an invalid phase transition")
		}
	case OpBlock:
		if err := requireSameDefinition(current, next, change.Operation); err != nil {
			return err
		}
		if current.Phase != PhaseActive || next.Phase != PhaseBlocked {
			return errors.New("goal block has an invalid phase transition")
		}
	case OpCreate:
		return errors.New("goal create cannot be validated as a current-goal transition")
	default:
		return errors.New("unknown goal snapshot operation")
	}
	return nil
}

// GoalChangeRef returns the revision identity carried by a snapshot or
// tombstone.
func GoalChangeRef(change *GoalChangeMeta) GoalRef {
	if change.Operation == OpClear {
		return change.Cleared
	}
	return change.Goal.Ref()
}

func int64Ptr(v int64) *int64 { return &v }

// ApplyGoalChange validates and applies one decoded change to a mutable
// accumulator.
func ApplyGoalChange(state *GoalFoldState, change *GoalChangeMeta) error {
	ref := GoalChangeRef(change)
	if change.Operation == OpClear {
		current := state.Goal
		if current == nil {
			return errors.New("goal clear requires a current goal")
		}
		if err := requireNextRevision(*current, change.Cleared, change.Operation); err != nil {
			return err
		}
		if state.UpdatedAt == nil {
			return errors.New("current goal fold lacks updatedAt")
		}
		if change.ClearedAt < *state.UpdatedAt {
			return errors.New("goal clear timestamp cannot precede the current goal update")
		}
		state.Goal, state.RoundsStarted, state.CreatedAt, state.UpdatedAt, state.LastRef = nil, 0, nil, nil, &ref
		return nil
	}
	if change.Operation == OpCreate {
		if change.Goal.Revision != 1 || change.Goal.Phase != PhaseActive || change.RoundsStarted != 0 ||
			(state.Goal != nil && state.Goal.Phase != PhaseComplete) || state.SeenGoalIDs[change.Goal.ID] {
			return errors.New("goal create requires a fresh active revision-one goal with zero rounds")
		}
		state.addSeen(change.Goal.ID)
	} else {
		if state.Goal == nil {
			return fmt.Errorf("goal %s requires a current goal", change.Operation)
		}
		if err := validateSnapshotTransition(state, change, *state.Goal); err != nil {
			return err
		}
	}
	goal := change.Goal
	state.Goal = &goal
	state.RoundsStarted = change.RoundsStarted
	state.CreatedAt = int64Ptr(change.CreatedAt)
	state.UpdatedAt = int64Ptr(change.UpdatedAt)
	state.LastRef = &ref
	return nil
}

// ApplyGoalEvent applies one session event to the strict durable goal fold.
func ApplyGoalEvent(state *GoalFoldState, event session.SessionEvent) error {
	switch event.Type {
	case EventGoalChange:
		change, err := DecodeGoalChange(event.Data)
		if err != nil {
			return err
		}
		if change == nil {
			return fmt.Errorf("goal change at session event %d has an invalid kind", event.Seq)
		}
		return ApplyGoalChange(state, change)
	case session.EventUserMessage:
		var sourceValue sf.Value
		if message, ok := sf.AsObject(event.Data); ok {
			sourceValue = message.At("source")
		}
		source, err := goalSource(sourceValue)
		if err != nil || source == nil {
			return err
		}
		current := state.Goal
		if current == nil || current.Phase != PhaseActive || source.GoalID != current.ID ||
			source.Revision != current.Revision || source.Round != state.RoundsStarted+1 || source.Round > current.MaxGoalRounds {
			return fmt.Errorf("goal round at session event %d is not the next admitted round of the active goal", event.Seq)
		}
		state.RoundsStarted = source.Round
	}
	return nil
}

// FoldGoal folds current goal state from a contiguous session event log.
// Activation is deliberately absent.
func FoldGoal(events []session.SessionEvent) (FoldedGoal, error) {
	state := EmptyGoalFoldState()
	for _, event := range events {
		if err := ApplyGoalEvent(state, event); err != nil {
			return FoldedGoal{}, err
		}
	}
	folded := FoldedGoal{RoundsStarted: state.RoundsStarted, CreatedAt: state.CreatedAt, UpdatedAt: state.UpdatedAt, LastRef: state.LastRef}
	if state.Goal != nil {
		goal := *state.Goal
		folded.Goal = &goal
	}
	return folded, nil
}

// isGoalSourceMessage reports whether a user/message event's source kind is
// `goal` (DSH `event.data.source.kind !== 'goal'`).
func isGoalSourceMessage(event session.SessionEvent) bool {
	message, ok := sf.AsObject(event.Data)
	if !ok {
		return false
	}
	source, ok := sf.AsObject(message.At("source"))
	if !ok {
		return false
	}
	kind, _ := sf.AsString(source.At("kind"))
	return kind == SourceKind
}

// jsTrim is JavaScript String.prototype.trim (Unicode White_Space plus line
// terminators and BOM).
func jsTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
			return true
		}
		return r >= 0x2000 && r <= 0x200a
	})
}

// jsString renders a JSON value like JavaScript String(value).
func jsString(value sf.Value) string {
	if sf.IsUndefined(value) {
		return "undefined"
	}
	if s, ok := sf.AsString(value); ok {
		return s
	}
	if n, ok := sf.AsNumber(value); ok {
		return sf.FormatNumber(n)
	}
	if value == nil {
		return "null"
	}
	if b, ok := sf.AsBool(value); ok {
		if b {
			return "true"
		}
		return "false"
	}
	if _, ok := sf.AsObject(value); ok {
		return "[object Object]"
	}
	return sf.Stringify(value)
}
