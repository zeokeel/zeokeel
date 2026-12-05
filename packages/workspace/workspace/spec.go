// Port of DSH packages/workspace/workspace/src/spec.ts.
//
// The workspace domain declaration: record schema and the domain spec the
// registry opens. DSH validates the shipped format with zod at the
// durability boundary; Go validates the same shape by hand and keeps the
// JavaScript own-key order of the global state so the stored bytes match
// what DSH writes.

package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/zeokeel/zeokeel/packages/core/session"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
)

// WorkspaceRecord is the durable shape of one workspace record. Path is the
// realpath canon stamped at create; SessionIDs is the ordered ownership
// account; timestamps are ISO-8601 strings.
type WorkspaceRecord struct {
	Path       string              `json:"path"`
	Title      string              `json:"title"`
	SessionIDs []session.SessionID `json:"sessionIds"`
	CreatedAt  string              `json:"createdAt"`
	UpdatedAt  string              `json:"updatedAt"`
}

// MarshalJSON keeps `sessionIds` an array when empty.
func (r WorkspaceRecord) MarshalJSON() ([]byte, error) {
	type plain WorkspaceRecord
	if r.SessionIDs == nil {
		r.SessionIDs = []session.SessionID{}
	}
	return json.Marshal(plain(r))
}

// Pending mutation operations.
const (
	OperationCreate = "create"
	OperationDelete = "delete"
)

// PendingMutation is the recoverable two-write mutation marker.
type PendingMutation struct {
	Operation   string      `json:"operation"`
	WorkspaceID WorkspaceID `json:"workspaceId"`
}

// State keys in schema order.
const (
	keyInitialized        = "initialized"
	keyDefaultWorkspaceID = "defaultWorkspaceId"
	keyWorkspaceIDs       = "workspaceIds"
	keyArchivedSessionIDs = "archivedSessionIds"
	keyPinnedSessionIDs   = "pinnedSessionIds"
	keyPendingMutation    = "pendingMutation"
)

var schemaKeys = []string{keyInitialized, keyDefaultWorkspaceID, keyWorkspaceIDs, keyArchivedSessionIDs, keyPinnedSessionIDs, keyPendingMutation}

// WorkspaceDomainState is the durable registry state. Initialized
// distinguishes a valid empty registry from one that still needs the
// header-only history bootstrap; WorkspaceIDs is the authoritative display
// order; ArchivedSessionIDs and PinnedSessionIDs are the registry-global
// session sets. An empty DefaultWorkspaceID and a nil PendingMutation are
// absent (`undefined`).
type WorkspaceDomainState struct {
	Initialized        bool
	DefaultWorkspaceID WorkspaceID
	WorkspaceIDs       []WorkspaceID
	ArchivedSessionIDs []session.SessionID
	PinnedSessionIDs   []session.SessionID
	PendingMutation    *PendingMutation

	// keys is the JavaScript own-key order of the object DSH holds,
	// including keys whose value is undefined (they keep their position
	// when a later spread defines them again). Empty means schema order.
	keys []string
}

// initialState is the spec's `initial` value (served before the first write).
func initialState() WorkspaceDomainState {
	return WorkspaceDomainState{
		WorkspaceIDs:       []WorkspaceID{},
		ArchivedSessionIDs: []session.SessionID{},
		PinnedSessionIDs:   []session.SessionID{},
		keys:               []string{keyInitialized, keyWorkspaceIDs, keyArchivedSessionIDs, keyPinnedSessionIDs},
	}
}

// with is `{ ...state, <keys>: … }`: a copy whose key order appends the
// named keys that are not own keys yet. The caller assigns the values.
func (s WorkspaceDomainState) with(keys ...string) WorkspaceDomainState {
	out := s
	out.keys = slices.Clone(s.order())
	for _, key := range keys {
		if !slices.Contains(out.keys, key) {
			out.keys = append(out.keys, key)
		}
	}
	return out
}

func (s WorkspaceDomainState) order() []string {
	if len(s.keys) == 0 {
		return schemaKeys
	}
	return s.keys
}

func idsOrEmpty[T any](ids []T) []T {
	if ids == nil {
		return []T{}
	}
	return ids
}

// MarshalJSON writes the defined members in JavaScript own-key order
// (`JSON.stringify` drops undefined members).
func (s WorkspaceDomainState) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	first := true
	write := func(key string, value any) error {
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if !first {
			buf.WriteByte(',')
		}
		first = false
		name, _ := json.Marshal(key)
		buf.Write(name)
		buf.WriteByte(':')
		buf.Write(encoded)
		return nil
	}
	for _, key := range s.order() {
		var err error
		switch key {
		case keyInitialized:
			err = write(key, s.Initialized)
		case keyDefaultWorkspaceID:
			if s.DefaultWorkspaceID != "" {
				err = write(key, s.DefaultWorkspaceID)
			}
		case keyWorkspaceIDs:
			err = write(key, idsOrEmpty(s.WorkspaceIDs))
		case keyArchivedSessionIDs:
			err = write(key, idsOrEmpty(s.ArchivedSessionIDs))
		case keyPinnedSessionIDs:
			err = write(key, idsOrEmpty(s.PinnedSessionIDs))
		case keyPendingMutation:
			if s.PendingMutation != nil {
				err = write(key, s.PendingMutation)
			}
		}
		if err != nil {
			return nil, err
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func parseStrings[T ~string](raw json.RawMessage, path string) ([]T, error) {
	var values []json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil || values == nil {
		return nil, fmt.Errorf("%s: expected array", path)
	}
	out := make([]T, len(values))
	for i, value := range values {
		var text string
		if err := json.Unmarshal(value, &text); err != nil || string(value) == "null" {
			return nil, fmt.Errorf("%s[%d]: expected string", path, i)
		}
		out[i] = T(text)
	}
	return out, nil
}

func parseString(raw json.RawMessage, path string) (string, error) {
	var text string
	if string(raw) == "null" || json.Unmarshal(raw, &text) != nil {
		return "", fmt.Errorf("%s: expected string", path)
	}
	return text, nil
}

func parseObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, errors.New("expected object")
	}
	return fields, nil
}

// ParseWorkspaceRecord validates one stored record (zod `workspaceRecord`).
func ParseWorkspaceRecord(raw json.RawMessage) (WorkspaceRecord, error) {
	fields, err := parseObject(raw)
	if err != nil {
		return WorkspaceRecord{}, err
	}
	var record WorkspaceRecord
	for _, field := range []struct {
		key    string
		target *string
	}{{"path", &record.Path}, {"title", &record.Title}} {
		if *field.target, err = parseString(fields[field.key], field.key); err != nil {
			return WorkspaceRecord{}, err
		}
	}
	if record.SessionIDs, err = parseStrings[session.SessionID](fields["sessionIds"], "sessionIds"); err != nil {
		return WorkspaceRecord{}, err
	}
	if record.CreatedAt, err = parseString(fields["createdAt"], "createdAt"); err != nil {
		return WorkspaceRecord{}, err
	}
	if record.UpdatedAt, err = parseString(fields["updatedAt"], "updatedAt"); err != nil {
		return WorkspaceRecord{}, err
	}
	return record, nil
}

// ParseWorkspaceDomainState validates the stored registry state (zod
// `workspaceDomainState`): the parsed value's key order is schema order, and
// the session sets default to empty for media written before the fields.
func ParseWorkspaceDomainState(raw json.RawMessage) (WorkspaceDomainState, error) {
	fields, err := parseObject(raw)
	if err != nil {
		return WorkspaceDomainState{}, err
	}
	var state WorkspaceDomainState
	if value, ok := fields[keyInitialized]; !ok || json.Unmarshal(value, &state.Initialized) != nil || string(value) == "null" {
		return WorkspaceDomainState{}, errors.New("initialized: expected boolean")
	}
	state.keys = []string{keyInitialized}
	if value, ok := fields[keyDefaultWorkspaceID]; ok {
		text, err := parseString(value, keyDefaultWorkspaceID)
		if err != nil {
			return WorkspaceDomainState{}, err
		}
		state.DefaultWorkspaceID = WorkspaceID(text)
		state.keys = append(state.keys, keyDefaultWorkspaceID)
	}
	if state.WorkspaceIDs, err = parseStrings[WorkspaceID](fields[keyWorkspaceIDs], keyWorkspaceIDs); err != nil {
		return WorkspaceDomainState{}, err
	}
	state.ArchivedSessionIDs = []session.SessionID{}
	if value, ok := fields[keyArchivedSessionIDs]; ok {
		if state.ArchivedSessionIDs, err = parseStrings[session.SessionID](value, keyArchivedSessionIDs); err != nil {
			return WorkspaceDomainState{}, err
		}
	}
	state.PinnedSessionIDs = []session.SessionID{}
	if value, ok := fields[keyPinnedSessionIDs]; ok {
		if state.PinnedSessionIDs, err = parseStrings[session.SessionID](value, keyPinnedSessionIDs); err != nil {
			return WorkspaceDomainState{}, err
		}
	}
	state.keys = append(state.keys, keyWorkspaceIDs, keyArchivedSessionIDs, keyPinnedSessionIDs)
	if value, ok := fields[keyPendingMutation]; ok {
		pending, err := parseObject(value)
		if err != nil {
			return WorkspaceDomainState{}, fmt.Errorf("%s: %w", keyPendingMutation, err)
		}
		operation, err := parseString(pending["operation"], "pendingMutation.operation")
		if err != nil || (operation != OperationCreate && operation != OperationDelete) {
			return WorkspaceDomainState{}, errors.New("pendingMutation.operation: invalid discriminator value")
		}
		id, err := parseString(pending["workspaceId"], "pendingMutation.workspaceId")
		if err != nil {
			return WorkspaceDomainState{}, err
		}
		state.PendingMutation = &PendingMutation{Operation: operation, WorkspaceID: WorkspaceID(id)}
		state.keys = append(state.keys, keyPendingMutation)
	}
	return state, nil
}

// DomainVersion is the workspace domain format version.
const DomainVersion = 2

// WorkspaceDomainSpec is the workspace domain spec: one `workspaces` table
// keyed by WorkspaceID plus the bootstrap/order singleton.
var WorkspaceDomainSpec = storagedomain.MustDefineDomain(storagedomain.DomainSpec{
	Name:    "workspace",
	Version: DomainVersion,
	Global: &storagedomain.GlobalSpec{
		Schema:  storagedomain.SchemaFunc(func(raw json.RawMessage) (any, error) { return ParseWorkspaceDomainState(raw) }),
		Initial: initialState(),
	},
	Tables: []storagedomain.TableSpec{{
		Name:        "workspaces",
		ValueSchema: storagedomain.SchemaFunc(func(raw json.RawMessage) (any, error) { return ParseWorkspaceRecord(raw) }),
	}},
})
