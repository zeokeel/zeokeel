// Port of DSH packages/session/session-projection-cache/src/spec.ts.
//
// The projection-cache domain declaration: one `sessions` table keyed by
// SessionId, each record the full projection checkpoint for one session.

package sessionprojectioncache

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"

	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
)

// CheckpointIdentity is the stored-log identity a record is bound to. The
// format and lineage fields are optional because records admitted through
// compatibleVersions predate them. JSON member order matches DSH identityOf.
type CheckpointIdentity struct {
	FormatVersion       *int    `json:"formatVersion,omitempty"`
	CreatedAt           int64   `json:"createdAt"`
	Cwd                 *string `json:"cwd,omitempty"`
	IsSeeded            *bool   `json:"isSeeded,omitempty"`
	InheritedEventCount *int    `json:"inheritedEventCount,omitempty"`
}

// CheckpointRecord is one session's stored record: the log identity it was
// folded from plus its checkpoint rows keyed by projection key.
type CheckpointRecord struct {
	Identity CheckpointIdentity      `json:"identity"`
	Rows     sp.ProjectionCheckpoint `json:"rows"`
	// rowOrder is the member order of `rows` on disk: registration order
	// for written checkpoints (DSH builds the object by iterating its
	// registrations), the document's own order for decoded records. Keys
	// missing from it follow in sorted order.
	rowOrder []sp.ProjectionKey
}

// MarshalJSON writes `{identity, rows}` with rows in DSH member order.
func (record CheckpointRecord) MarshalJSON() ([]byte, error) {
	identity, err := json.Marshal(record.Identity)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString(`{"identity":`)
	buf.Write(identity)
	buf.WriteString(`,"rows":`)
	if record.Rows == nil {
		buf.WriteString("null}")
		return buf.Bytes(), nil
	}
	buf.WriteByte('{')
	first := true
	emit := func(key sp.ProjectionKey) error {
		row, err := json.Marshal(record.Rows[key])
		if err != nil {
			return err
		}
		name, err := json.Marshal(key)
		if err != nil {
			return err
		}
		if !first {
			buf.WriteByte(',')
		}
		first = false
		buf.Write(name)
		buf.WriteByte(':')
		buf.Write(row)
		return nil
	}
	seen := make(map[sp.ProjectionKey]bool, len(record.Rows))
	for _, key := range record.rowOrder {
		if _, ok := record.Rows[key]; ok && !seen[key] {
			seen[key] = true
			if err := emit(key); err != nil {
				return nil, err
			}
		}
	}
	rest := make([]sp.ProjectionKey, 0, len(record.Rows)-len(seen))
	for key := range record.Rows {
		if !seen[key] {
			rest = append(rest, key)
		}
	}
	slices.Sort(rest)
	for _, key := range rest {
		if err := emit(key); err != nil {
			return nil, err
		}
	}
	buf.WriteString("}}")
	return buf.Bytes(), nil
}

// UnmarshalJSON reads a record, remembering the document's row order.
func (record *CheckpointRecord) UnmarshalJSON(data []byte) error {
	var wire struct {
		Identity CheckpointIdentity      `json:"identity"`
		Rows     sp.ProjectionCheckpoint `json:"rows"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	order, err := rowKeyOrder(data)
	if err != nil {
		return err
	}
	*record = CheckpointRecord{Identity: wire.Identity, Rows: wire.Rows, rowOrder: order}
	return nil
}

// rowKeyOrder lists the member names of the record's `rows` object in
// document order (the last duplicate wins in the map; its first position is
// kept, as for a JS object literal).
func rowKeyOrder(data []byte) ([]sp.ProjectionKey, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	raw, ok := fields["rows"]
	if !ok {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := token.(json.Delim); !ok || delim != '{' {
		return nil, nil
	}
	var order []sp.ProjectionKey
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, _ := token.(string)
		if !slices.Contains(order, key) {
			order = append(order, key)
		}
		var skip json.RawMessage
		if err := decoder.Decode(&skip); err != nil {
			return nil, err
		}
	}
	return order, nil
}

func validateRecord(record CheckpointRecord) error {
	id := record.Identity
	if id.CreatedAt < 0 || (id.FormatVersion != nil && *id.FormatVersion < 0) || (id.InheritedEventCount != nil && *id.InheritedEventCount < 0) {
		return errors.New("invalid checkpoint identity")
	}
	if record.Rows == nil {
		return errors.New("checkpoint rows must be an object")
	}
	for _, row := range record.Rows {
		if row.Ver < 0 || row.Seq < -1 {
			return errors.New("invalid checkpoint row")
		}
		if len(row.Val) == 0 || !json.Valid(row.Val) {
			return errors.New("checkpoint state must be losslessly JSON-serializable")
		}
	}
	return nil
}

// ProjectionCacheDomainSpec is the session-projcache domain spec (per-record
// layout, backup-and-skip for invalid records).
var ProjectionCacheDomainSpec = storagedomain.MustDefineDomain(storagedomain.DomainSpec{
	Name:               "session_projcache",
	Version:            7,
	CompatibleVersions: []int{3, 4, 5, 6},
	InvalidRecords:     storagedomain.InvalidRecordsBackupAndSkip,
	Layout:             "per-record",
	Tables:             []storagedomain.TableSpec{{Name: "sessions", ValueSchema: storagedomain.JSONSchema(validateRecord)}},
})
