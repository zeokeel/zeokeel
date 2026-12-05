// Port of DSH packages/experimental/worktree/src/projection.ts: the `worktree`
// projection — every checkout this service recorded creating for a Session,
// which of them the Session created itself, and the existing checkouts it
// entered.

package worktree

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// CreatedRecord is the plugin record type of a checkout this service created
// for the Session, written after the Session entered it.
const CreatedRecord = "plugin:worktree/created"

// EnteredRecord is the plugin record type of an existing checkout the Session
// entered, written after the Session entered it.
const EnteredRecord = "plugin:worktree/entered"

// ProjectionKey is the `worktree` projection key: checkouts recorded in the
// Session's log, in creation order.
const ProjectionKey = "worktree"

// WorktreeProjectionState is the host state of the `worktree` unit: creations
// so far, the fork boundary that decides ownership, and the entered
// checkouts, one entry per directory.
type WorktreeProjectionState struct {
	Created             []WorktreeCreation       `json:"created"`
	Entered             []EnteredWorktree        `json:"entered"`
	InheritedEventCount session.SessionLogOffset `json:"inheritedEventCount"`
}

// strictFields decodes a JSON object and checks it holds exactly the allowed
// keys, every required one among them (zod `.strict()`).
func strictFields(raw []byte, required, optional []string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, errors.New("expected an object")
	}
	allowed := map[string]bool{}
	for _, key := range required {
		allowed[key] = true
		if _, ok := fields[key]; !ok {
			return nil, fmt.Errorf("missing %q", key)
		}
	}
	for _, key := range optional {
		allowed[key] = true
	}
	for key := range fields {
		if !allowed[key] {
			return nil, fmt.Errorf("unrecognized key %q", key)
		}
	}
	return fields, nil
}

// nonEmptyString is zod `z.string().min(1)`.
func nonEmptyString(raw json.RawMessage, key string) (string, error) {
	var value string
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte(`"`)) || json.Unmarshal(raw, &value) != nil {
		return "", fmt.Errorf("%q must be a string", key)
	}
	if value == "" {
		return "", fmt.Errorf("%q must not be empty", key)
	}
	return value, nil
}

// ParseCreatedWorktree is DSH `createdWorktreeSchema.parse`: validates a
// `plugin:worktree/created` payload; a reader of the record applies it before
// trusting the data.
func ParseCreatedWorktree(raw []byte) (CreatedWorktree, error) {
	fields, err := strictFields(raw, []string{"path", "branch", "baseCommit", "repositoryRoot"}, nil)
	if err != nil {
		return CreatedWorktree{}, err
	}
	var created CreatedWorktree
	for key, target := range map[string]*string{
		"path": &created.Path, "branch": &created.Branch, "baseCommit": &created.BaseCommit, "repositoryRoot": &created.RepositoryRoot,
	} {
		if *target, err = nonEmptyString(fields[key], key); err != nil {
			return CreatedWorktree{}, err
		}
	}
	return created, nil
}

// parseEnteredWorktree validates a `plugin:worktree/entered` payload before
// the fold trusts it.
func parseEnteredWorktree(raw []byte) (EnteredWorktree, error) {
	fields, err := strictFields(raw, []string{"path", "repositoryRoot"}, []string{"branch"})
	if err != nil {
		return EnteredWorktree{}, err
	}
	var entered EnteredWorktree
	if entered.Path, err = nonEmptyString(fields["path"], "path"); err != nil {
		return EnteredWorktree{}, err
	}
	if entered.RepositoryRoot, err = nonEmptyString(fields["repositoryRoot"], "repositoryRoot"); err != nil {
		return EnteredWorktree{}, err
	}
	if raw, ok := fields["branch"]; ok {
		branch, err := nonEmptyString(raw, "branch")
		if err != nil {
			return EnteredWorktree{}, err
		}
		entered.Branch = &branch
	}
	return entered, nil
}

func parseCreation(raw []byte) (WorktreeCreation, error) {
	fields, err := strictFields(raw, []string{"worktree", "owned"}, nil)
	if err != nil {
		return WorktreeCreation{}, err
	}
	worktree, err := ParseCreatedWorktree(fields["worktree"])
	if err != nil {
		return WorktreeCreation{}, err
	}
	var owned bool
	if trimmed := string(bytes.TrimSpace(fields["owned"])); trimmed != "true" && trimmed != "false" {
		return WorktreeCreation{}, errors.New(`"owned" must be a boolean`)
	}
	_ = json.Unmarshal(fields["owned"], &owned)
	return WorktreeCreation{Worktree: worktree, Owned: owned}, nil
}

func parseArray[T any](raw []byte, parse func([]byte) (T, error)) ([]T, error) {
	var items []json.RawMessage
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) || json.Unmarshal(raw, &items) != nil {
		return nil, errors.New("expected an array")
	}
	out := make([]T, 0, len(items))
	for _, item := range items {
		parsed, err := parse(item)
		if err != nil {
			return nil, err
		}
		out = append(out, parsed)
	}
	return out, nil
}

// parseState is the strict persisted state schema.
func parseState(raw json.RawMessage) (WorktreeProjectionState, error) {
	fields, err := strictFields(raw, []string{"created", "entered", "inheritedEventCount"}, nil)
	if err != nil {
		return WorktreeProjectionState{}, fmt.Errorf("worktree projection state: %w", err)
	}
	created, err := parseArray(fields["created"], parseCreation)
	if err != nil {
		return WorktreeProjectionState{}, fmt.Errorf("worktree projection state: %w", err)
	}
	entered, err := parseArray(fields["entered"], parseEnteredWorktree)
	if err != nil {
		return WorktreeProjectionState{}, fmt.Errorf("worktree projection state: %w", err)
	}
	var count float64
	if err := json.Unmarshal(fields["inheritedEventCount"], &count); err != nil || count < 0 || count != float64(int64(count)) {
		return WorktreeProjectionState{}, errors.New("worktree projection state: inheritedEventCount must be a non-negative integer")
	}
	return WorktreeProjectionState{Created: created, Entered: entered, InheritedEventCount: session.SessionLogOffset(count)}, nil
}

// recordPayload is the committed JSON of a plugin record's data.
func recordPayload(record session.PluginRecord) ([]byte, bool) {
	raw, err := json.Marshal(record.Data)
	return raw, err == nil
}

// applyWorktree folds `plugin:worktree/created` and `plugin:worktree/entered`
// records; a record whose payload fails validation is skipped, as a restored
// record carries whatever an earlier build wrote. A creation whose seq lies
// inside the fork-inherited prefix is a reference the fork carries, not a
// checkout it created, so `owned` is false there and true for the Session's
// own records. A later entry of one directory replaces the earlier one, so
// the entered list grows with the directories entered, not with the entries.
func applyWorktree(state WorktreeProjectionState, event session.SessionEvent) WorktreeProjectionState {
	record, ok := session.PluginRecordOf(event)
	if !ok || (record.Type != EnteredRecord && record.Type != CreatedRecord) {
		return state
	}
	raw, ok := recordPayload(record)
	if !ok {
		return state
	}
	if record.Type == EnteredRecord {
		parsed, err := parseEnteredWorktree(raw)
		if err != nil {
			return state
		}
		entered := make([]EnteredWorktree, 0, len(state.Entered)+1)
		for _, existing := range state.Entered {
			if existing.Path != parsed.Path {
				entered = append(entered, existing)
			}
		}
		return WorktreeProjectionState{Created: state.Created, Entered: append(entered, parsed), InheritedEventCount: state.InheritedEventCount}
	}
	parsed, err := ParseCreatedWorktree(raw)
	if err != nil {
		return state
	}
	created := append(append(make([]WorktreeCreation, 0, len(state.Created)+1), state.Created...),
		WorktreeCreation{Worktree: parsed, Owned: int(record.Seq) >= int(state.InheritedEventCount)})
	return WorktreeProjectionState{Created: created, Entered: state.Entered, InheritedEventCount: state.InheritedEventCount}
}

// WorktreeProjection is DSH `worktreeProjection`; its wire view is the
// creation list.
func WorktreeProjection() sessionprojection.ProjectionDefinition[WorktreeProjectionState] {
	return sessionprojection.ProjectionDefinition[WorktreeProjectionState]{
		Key:          ProjectionKey,
		StateVersion: 2,
		StateSchema:  parseState,
		Init: func(_ session.SessionHeader, inheritedEventCount session.SessionLogOffset) WorktreeProjectionState {
			return WorktreeProjectionState{Created: []WorktreeCreation{}, Entered: []EnteredWorktree{}, InheritedEventCount: inheritedEventCount}
		},
		Apply: applyWorktree,
		Wire: &sessionprojection.Wire[WorktreeProjectionState]{
			ViewSchema: func(view any) error {
				raw, err := json.Marshal(view)
				if err != nil {
					return err
				}
				_, err = parseArray(raw, parseCreation)
				return err
			},
			View: func(state WorktreeProjectionState) any { return state.Created },
		},
	}
}
