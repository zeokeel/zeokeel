// Port of DSH packages/subagent/subagent/src/catalog.ts.
//
// Parent-owned durable subagent catalog events and their chunked projection.

package subagent

import (
	"encoding/json"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	chunkedlist "github.com/zeokeel/zeokeel/packages/util/chunked-list"
)

// EventCatalog is the `subagent/catalog` Session event type: a direct child's
// identity and available discovery fields, versioned and parent-owned.
const EventCatalog = "subagent/catalog"

// SUBAGENT_CATALOG_VERSION is the catalog payload version emitted by local and
// external child creation.
const SUBAGENT_CATALOG_VERSION = 3

// Catalog modes (the `mode` of a `subagent/catalog` payload).
const (
	// CatalogOneShot is a terminal one-shot child.
	CatalogOneShot = "one-shot"
	// CatalogContinuable is a resumable conversation.
	CatalogContinuable = "continuable"
	// CatalogExternal is an external execution without a local child Session.
	CatalogExternal = "external"
	// CatalogUnknown is a child recorded by a newer producer (v1+).
	CatalogUnknown = "unknown"
)

// CatalogEvent is the versioned parent-owned catalog entry (DSH
// `SubagentCatalogEvent`). Name and Label are "" on historical entries.
type CatalogEvent struct {
	Version        int    `json:"version"`
	ChildID        string `json:"childId"`
	ChildCreatedAt int64  `json:"childCreatedAt"`
	Mode           string `json:"mode"`
	Label          string `json:"label,omitempty"`
	Name           string `json:"name,omitempty"`
}

// CatalogState is the host fold state for one parent catalog.
type CatalogState struct {
	// InheritedEventCount is the fork-inherited prefix length; catalog facts
	// at or below it belong to an ancestor.
	InheritedEventCount session.SessionLogOffset
	// Head is the chunked catalog.
	Head *chunkedlist.ChunkedList[CatalogEvent]
}

// CatalogProjectionKey is the `subagentCatalog` projection key.
const CatalogProjectionKey = "subagentCatalog"

// decodeCatalogEvent validates one persisted catalog payload. The accepted
// shapes are the versions the projection has emitted: v0/v1 local modes, v1
// unknown children, v2 external executions, and v3 named children.
func decodeCatalogEvent(raw json.RawMessage) (CatalogEvent, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return CatalogEvent{}, err
	}
	var event CatalogEvent
	if err := json.Unmarshal(raw, &event); err != nil {
		return CatalogEvent{}, err
	}
	known := func(allowed ...string) error {
		allow := map[string]bool{"version": true, "childId": true, "childCreatedAt": true, "mode": true, "label": true}
		for _, name := range allowed {
			allow[name] = true
		}
		for key := range fields {
			if !allow[key] {
				return fmt.Errorf("subagent catalog payload has unknown field %q", key)
			}
		}
		return nil
	}
	if event.ChildCreatedAt < 0 {
		return CatalogEvent{}, fmt.Errorf("subagent catalog childCreatedAt must be a non-negative integer")
	}
	switch event.Version {
	case 0, 1:
		if err := known(); err != nil {
			return CatalogEvent{}, err
		}
		switch event.Mode {
		case CatalogOneShot:
		case CatalogUnknown:
			// `unknown` children first appear in version 1; version 0 only
			// records the two known local modes.
			if event.Version == 0 {
				return CatalogEvent{}, fmt.Errorf("subagent catalog mode is not supported for version 0")
			}
		case CatalogContinuable:
			if raw, ok := fields["label"]; !ok || len(raw) == 0 {
				return CatalogEvent{}, fmt.Errorf("subagent catalog label must be a string")
			}
		default:
			if event.Version == 0 {
				return CatalogEvent{}, fmt.Errorf("subagent catalog mode is not supported for version 0")
			}
			return CatalogEvent{}, fmt.Errorf("subagent catalog mode is not supported")
		}
	case 2:
		if err := known(); err != nil {
			return CatalogEvent{}, err
		}
		if event.Mode != CatalogExternal {
			return CatalogEvent{}, fmt.Errorf("subagent catalog mode must be \"external\" for version 2")
		}
	case 3:
		if err := known("name"); err != nil {
			return CatalogEvent{}, err
		}
		if event.Mode != CatalogContinuable && event.Mode != CatalogExternal {
			return CatalogEvent{}, fmt.Errorf("subagent catalog mode must be \"continuable\" or \"external\" for version 3")
		}
		if !IsAgentName(event.Name) {
			return CatalogEvent{}, fmt.Errorf("invalid agent name")
		}
		if event.Mode == CatalogContinuable {
			if _, ok := fields["label"]; !ok {
				return CatalogEvent{}, fmt.Errorf("subagent catalog label must be a string")
			}
		}
	default:
		return CatalogEvent{}, fmt.Errorf("subagent catalog version %d is not supported", event.Version)
	}
	return event, nil
}

// validateCatalogEventFields re-checks one already-decoded catalog fact. It is
// the checkpoint-restore face of decodeCatalogEvent: a persisted state whose
// chunked head carries a fact no producer could emit is refused.
func validateCatalogEventFields(event CatalogEvent) error {
	if event.ChildCreatedAt < 0 {
		return fmt.Errorf("subagent catalog childCreatedAt must be a non-negative integer")
	}
	switch event.Version {
	case 0:
		if event.Mode != CatalogOneShot && event.Mode != CatalogContinuable {
			return fmt.Errorf("subagent catalog mode is not supported for version 0")
		}
	case 1:
		switch event.Mode {
		case CatalogOneShot, CatalogContinuable, CatalogUnknown:
		default:
			return fmt.Errorf("subagent catalog mode is not supported")
		}
	case 2:
		if event.Mode != CatalogExternal {
			return fmt.Errorf("subagent catalog mode must be \"external\" for version 2")
		}
	case 3:
		if event.Mode != CatalogContinuable && event.Mode != CatalogExternal {
			return fmt.Errorf("subagent catalog mode must be \"continuable\" or \"external\" for version 3")
		}
		if !IsAgentName(event.Name) {
			return fmt.Errorf("invalid agent name")
		}
	default:
		return fmt.Errorf("subagent catalog version %d is not supported", event.Version)
	}
	return nil
}

// subagentCatalogEntries materializes complete and unknown-mode child
// identities from parent catalog events.
func subagentCatalogEntries(state *CatalogState) []CatalogEntry {
	entries := []CatalogEntry{}
	if state == nil {
		return entries
	}
	for data := range chunkedlist.IterateChunkedList(state.Head) {
		entry := CatalogEntry{ID: session.SessionID(data.ChildID), CreatedAt: data.ChildCreatedAt, Mode: data.Mode}
		switch data.Mode {
		case CatalogOneShot, CatalogUnknown:
			entry.Label = data.Label
		case CatalogContinuable:
			entry.Label = data.Label
			entry.Name = data.Name
		case CatalogExternal:
			entry.Label = data.Label
			entry.Name = data.Name
		}
		entries = append(entries, entry)
	}
	return entries
}

// SubagentCatalogProjectionDefinition is the parent-owned catalog projection;
// invalid own facts reject restoration.
func SubagentCatalogProjectionDefinition() sessionprojection.ProjectionDefinition[*CatalogState] {
	return sessionprojection.ProjectionDefinition[*CatalogState]{
		Key: CatalogProjectionKey,
		StateSchema: func(raw json.RawMessage) (*CatalogState, error) {
			var row struct {
				InheritedEventCount *int            `json:"inheritedEventCount"`
				Head                json.RawMessage `json:"head"`
			}
			if err := json.Unmarshal(raw, &row); err != nil {
				return nil, err
			}
			if row.InheritedEventCount == nil {
				return nil, fmt.Errorf("subagentCatalog state requires inheritedEventCount")
			}
			state := &CatalogState{InheritedEventCount: session.SessionLogOffset(*row.InheritedEventCount)}
			if len(row.Head) > 0 && string(row.Head) != "null" {
				head, err := chunkedlist.ParseChunkedList(row.Head, chunkedlist.StrictJSON[CatalogEvent])
				if err != nil {
					return nil, err
				}
				// A checkpoint carrying an unsupported fact is refused as a
				// whole (DSH re-parses every entry through eventDataSchema).
				for data := range chunkedlist.IterateChunkedList(head) {
					if err := validateCatalogEventFields(data); err != nil {
						return nil, err
					}
				}
				state.Head = head
			}
			return state, nil
		},
		Init: func(_ session.SessionHeader, inheritedEventCount session.SessionLogOffset) *CatalogState {
			return &CatalogState{InheritedEventCount: inheritedEventCount}
		},
		Apply: func(state *CatalogState, event session.SessionEvent) *CatalogState {
			if event.Type != EventCatalog || event.Seq < session.SessionSeq(state.InheritedEventCount) {
				return state
			}
			// DSH parses the payload through eventDataSchema inside apply, so
			// an invalid own fact rejects the whole fold (the registry turns
			// the throw into a restore error) instead of being skipped.
			encoded, err := json.Marshal(event.Data)
			if err != nil {
				panic(err)
			}
			data, err := decodeCatalogEvent(encoded)
			if err != nil {
				panic(err)
			}
			return &CatalogState{InheritedEventCount: state.InheritedEventCount, Head: chunkedlist.AppendChunkedList(state.Head, data)}
		},
		StateVersion: 6,
		Wire: &sessionprojection.Wire[*CatalogState]{
			View: func(state *CatalogState) any { return subagentCatalogEntries(state) },
		},
	}
}

// EstablishCatalogChild appends a complete direct-child discovery fact to its
// parent Session.
func EstablishCatalogChild(
	parent *session.Session,
	child session.SessionHeader,
	descriptor ContinuableSubagentDescriptorData,
	name string,
) error {
	_, err := parent.Append(EventCatalog, CatalogEvent{
		Version:        SUBAGENT_CATALOG_VERSION,
		ChildID:        string(child.ID),
		ChildCreatedAt: child.CreatedAt,
		Mode:           descriptor.Mode,
		Label:          descriptor.Label,
		Name:           name,
	}, nil)
	return err
}

// EstablishExternalCatalogChild records an external execution without a local
// child Session.
func EstablishExternalCatalogChild(
	parent *session.Session,
	childID session.SessionID,
	label string,
	name string,
	createdAt int64,
) error {
	_, err := parent.Append(EventCatalog, CatalogEvent{
		Version:        SUBAGENT_CATALOG_VERSION,
		ChildID:        string(childID),
		ChildCreatedAt: createdAt,
		Mode:           CatalogExternal,
		Label:          label,
		Name:           name,
	}, nil)
	return err
}

// CatalogNames collects the names recorded in one parent's catalog.
func CatalogNames(entries []CatalogEntry) map[string]struct{} {
	names := map[string]struct{}{}
	for _, entry := range entries {
		if entry.Name != "" {
			names[entry.Name] = struct{}{}
		}
	}
	return names
}
