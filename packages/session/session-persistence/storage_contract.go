// Port of DSH packages/session/session-persistence/src/storage-contract.ts.
//
// Backend-shared storage validation: the version gate, the fail-closed event
// vocabulary, append-batch materialization, and contiguity — one place so
// every backend refuses the same inputs identically.

package sessionpersistence

import (
	"errors"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// unsupported builds a format refusal that points at the raw artifact when the
// backend has one.
func unsupported(reason string, location *SessionLocation) *SessionFormatUnsupportedError {
	if location == nil {
		return &SessionFormatUnsupportedError{Message: reason}
	}
	loc := *location
	return &SessionFormatUnsupportedError{Message: fmt.Sprintf("%s (raw log: %s)", reason, loc.Path), Location: &loc}
}

// AssertStoredID refuses stored metadata that is not bound to the requested
// session id.
func AssertStoredID(id session.SessionID, meta session.SessionHeader) error {
	if meta.ID != id {
		return fmt.Errorf(`stored session identity mismatch: requested "%s", header contains "%s"`, string(id), string(meta.ID))
	}
	return nil
}

// AssertVersion refuses a header that has not been restored to the current
// logical format. location may be nil.
func AssertVersion(id session.SessionID, version int, location *SessionLocation) error {
	if version != session.SessionFormatVersion {
		return unsupported(SessionFormatVersionRefusal(string(id), version), location)
	}
	return nil
}

// ValidateStoredEvents validates one exclusively owned stored event slice in
// place: adopt each record and refuse any event type this build does not
// know, unless its writer marked it ignorable. Unknown required types and
// retired pre-release shapes refuse here; this validator performs no
// migration.
func ValidateStoredEvents(meta session.SessionHeader, events []session.SessionEvent, location *SessionLocation) ([]session.SessionEvent, error) {
	for _, event := range events {
		if !session.KnownSessionEventTypes[event.Type] && !event.Ignorable {
			return nil, unsupported(fmt.Sprintf(`session "%s" contains event type "%s" (seq %d) unknown to this harness and not marked ignorable; refusing to interpret the log — it was likely written by a newer harness`, string(meta.ID), event.Type, event.Seq), location)
		}
		// The one retired shape hiding under a known type: the removed delta
		// codec's full-header "fallback" reason.
		if event.Type == session.EventRequestHeader {
			if o, ok := event.Data.(*sf.Object); ok && o != nil {
				if reason, ok := o.At("reason").(string); ok && reason == "fallback" {
					return nil, unsupported(fmt.Sprintf(`session "%s" contains a request/header event (seq %d) with the unsupported legacy reason "fallback"; refusing to interpret the log — it was written by a retired pre-release harness`, string(meta.ID), event.Seq), location)
				}
			}
		}
	}
	for index, event := range events {
		adopted, err := session.AdoptSessionEvent(event)
		if err != nil {
			var refusal *SessionFormatUnsupportedError
			if errors.As(err, &refusal) {
				return nil, err
			}
			return nil, &SessionPersistenceCorruptionError{
				Message: fmt.Sprintf(`stored session "%s" failed validation: %s`, string(meta.ID), jsErrorString(err)),
				Cause:   err,
			}
		}
		events[index] = adopted
	}
	return events, nil
}

// jsErrorString mirrors JS String(error) for an Error: "Error: <message>".
func jsErrorString(err error) string {
	return "Error: " + err.Error()
}

// MaterializeCreateHeader validates and detaches a header passed to create.
func MaterializeCreateHeader(header session.SessionHeader) (session.SessionHeader, error) {
	if header.CreatedAt < 0 || header.CreatedAt > session.MaxSafeInteger {
		return session.SessionHeader{}, errors.New("session metadata createdAt must be a non-negative safe integer")
	}
	if header.DelegationDepth != nil {
		depth := *header.DelegationDepth
		header.DelegationDepth = &depth
	}
	return header, nil
}

// MaterializeAppendBatch validates and deep-snapshots one append batch in a
// single traversal, so the checked value is exactly the value persisted.
func MaterializeAppendBatch(events []session.SessionEvent) ([]session.SessionEvent, error) {
	batch := make([]session.SessionEvent, len(events))
	for i, event := range events {
		data, ok := session.ToJSONValue(event.Data)
		if !ok {
			return nil, errors.New("session event batch is not losslessly JSON-serializable because it contains non-JSON-serializable data")
		}
		event.Data = data
		if event.SourceEventSeqs != nil {
			event.SourceEventSeqs = append([]session.SessionSeq(nil), event.SourceEventSeqs...)
		}
		if event.SurfaceOp != nil {
			op := *event.SurfaceOp
			event.SurfaceOp = &op
		}
		batch[i] = event
	}
	return batch, nil
}

// AssertContiguous refuses a batch that does not contiguously continue the
// stored log at cursor.
func AssertContiguous(id session.SessionID, events []session.SessionEvent, cursor int) error {
	for index, event := range events {
		if int(event.Seq) != cursor+index {
			return fmt.Errorf(`append seq mismatch for "%s": expected %d at index %d, got %d`, string(id), cursor+index, index, int(event.Seq))
		}
	}
	return nil
}
