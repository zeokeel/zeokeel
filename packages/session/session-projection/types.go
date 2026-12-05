// Port of DSH packages/session/session-projection/src/types.ts.
//
// The DSH file is a pure-type outlet: the merge-extensible
// `SessionProjectionMap` (projection key → client view value) and the
// type-only `SessionProjectionSummaryExcluded` mark. Go has no declaration
// merging, so the map is untyped (keys are strings, values `any`); the only
// runtime fact the mark carries — summary membership — is
// `Wire.NoSummary` at registration (DSH `summary: false`).

package sessionprojection

// ProjectionKey is one `SessionProjectionMap` key (DSH
// `Extract<keyof SessionProjectionMap, string>`).
type ProjectionKey = string

// SessionProjectionValues is a (partial) `SessionProjectionMap`: whole wire
// values keyed by projection key.
type SessionProjectionValues = map[ProjectionKey]any
