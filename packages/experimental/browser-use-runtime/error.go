// Port of DSH
// packages/experimental/browser-use-runtime/src/error.ts: machine-routable
// browser ownership failures.

package browseruseruntime

import (
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// Browser ownership failure codes (`BROWSER_SESSION_ERROR_CODES`):
//   - BROWSER_FOREIGN_SESSION — the browser tool or resource belongs to
//     another Session's browser; this activation cannot use it.
//   - BROWSER_LOCKED — another live Session reserves the attached browser;
//     wait for its release or use a new activation later.
//   - BROWSER_OWNER_NOT_LIVE — the calling Agent is no longer the live owner,
//     or the provider is disposing; stop using the browser.
//   - BROWSER_CLOSED — the Session's browser closed while the operation was
//     admitted; a later call acquires a new browser.
//   - BROWSER_CLEANUP_FAILED — closing one or more browsers failed; the cause
//     lists each failure and ownership is retained.
const (
	CodeBrowserForeignSession = "BROWSER_FOREIGN_SESSION"
	CodeBrowserLocked         = "BROWSER_LOCKED"
	CodeBrowserOwnerNotLive   = "BROWSER_OWNER_NOT_LIVE"
	CodeBrowserClosed         = "BROWSER_CLOSED"
	CodeBrowserCleanupFailed  = "BROWSER_CLEANUP_FAILED"
	// ErrorName is DSH's `error.name` for this class.
	ErrorName = "BrowserSessionError"
)

// BrowserSessionError is a browser ownership failure carrying a stable code.
type BrowserSessionError struct {
	*dsherror.HarnessError
}

// NewBrowserSessionError builds one failure (DSH
// `new BrowserSessionError(message, code, { cause })`).
func NewBrowserSessionError(message, code string, cause error) *BrowserSessionError {
	return &BrowserSessionError{HarnessError: dsherror.Named(ErrorName, message, code, cause)}
}
