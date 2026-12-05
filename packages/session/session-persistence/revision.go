// Port of DSH packages/session/session-persistence/src/revision.ts.

package sessionpersistence

// SessionPersistenceRevision is a backend-owned token that identifies both one
// storage source and one revision of a persisted session log. Comparable only
// against revisions from the same service instance and session id.
type SessionPersistenceRevision string
