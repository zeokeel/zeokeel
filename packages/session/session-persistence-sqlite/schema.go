// Port of DSH packages/session/session-persistence-sqlite/src/schema.ts.
//
// Identity of the Segment store's current schema. The schema itself is SQL in
// resources/sql/schema/, one file per version; opening and upgrading a
// database belongs to migrations.go.

package sessionpersistencesqlite

// SchemaVersion is the Segment storage schema version, monotonic; each
// increase has a step in migrations.go.
const SchemaVersion = 3

// ApplicationID is the SQLite `application_id` of a Segment store.
const ApplicationID = 0x44535043

// Tables are the tables every current database holds; a database missing one
// is refused.
var Tables = []string{"events", "segment_paths", "segments", "sessions", "cold_segments"}
