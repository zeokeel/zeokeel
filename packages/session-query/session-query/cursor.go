// Port of DSH packages/session-query/session-query/src/cursor.ts: opaque
// cursor identity for session-search pagination.

package sessionquery

// SessionSearchCursor is a provider-owned opaque continuation token returned
// by session search.
type SessionSearchCursor string
