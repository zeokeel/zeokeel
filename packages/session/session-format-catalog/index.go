// Port of DSH packages/session/session-format-catalog/src/index.ts.
//
// Exports SessionFormatCatalog (generated.go),
// CreateSessionFormatCatalogWithChildren (children.go),
// HistoricalSessionFormatCatalog (historical.go), and re-exports
// SessionFormatUnsupportedMigrationError.

package sessionformatcatalog

import sf "github.com/zeokeel/zeokeel/packages/session/session-format"

// SessionFormatUnsupportedMigrationError re-exports the session-format class.
type SessionFormatUnsupportedMigrationError = sf.UnsupportedMigrationError
