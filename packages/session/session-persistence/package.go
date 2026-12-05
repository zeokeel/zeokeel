// Package sessionpersistence ports DSH packages/session/session-persistence
// (@deepseek-ai/dsh-session-persistence): the abstract `sessionPersistence`
// service definition, the per-session handle, the shared storage contract and
// the stable error vocabulary. It is a pure library (no plugin); backends such
// as session-persistence-jsonl provide Key.
package sessionpersistence

// PackageName is the DSH npm package this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-persistence"
