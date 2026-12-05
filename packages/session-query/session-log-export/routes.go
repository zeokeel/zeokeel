// Port of DSH packages/session-query/session-log-export/src/routes.ts: the
// absolute pathnames the Host registers the export routes under and the
// document-relative forms the browser addresses.

package sessionlogexport

// SessionLogExportPath is the absolute registration path for the ZIP
// download route.
const SessionLogExportPath = "/api/session.export"

// SessionLogExportRoute is the browser-relative form of SessionLogExportPath.
const SessionLogExportRoute = "api/session.export"

// SessionMarkdownExportPath is the absolute registration path for the
// Markdown copy route.
const SessionMarkdownExportPath = "/api/session.markdown"

// SessionMarkdownExportRoute is the browser-relative form of
// SessionMarkdownExportPath.
const SessionMarkdownExportRoute = "api/session.markdown"
