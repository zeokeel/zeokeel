// Port of DSH packages/experimental/browser-use-stagehand-native/src/error.ts:
// machine-routable Stagehand browser failures, shared by the host and its
// browser Worker.

package browserusestagehandnative

import (
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// Stagehand failure codes (`STAGEHAND_ERROR_CODES`):
//   - STAGEHAND_ACT_FAILED — Stagehand reported that a natural-language action
//     did not succeed; inspect the page and rephrase or retry.
//   - STAGEHAND_TAB_NOT_FOUND — the requested tab, or an active tab, is
//     unavailable; list tabs and select a current pageId.
//   - STAGEHAND_OPERATION_FAILED — the Stagehand SDK or browser failed the
//     operation in a way this provider does not classify; the message carries
//     the SDK's text.
//   - STAGEHAND_WORKER_FAILED — the browser Worker exited, closed, or broke
//     its message protocol; a later call reconnects.
//   - STAGEHAND_CLEANUP_FAILED — SDK requests did not drain before the Worker
//     terminated; the connection is not reused.
const (
	CodeActFailed       = "STAGEHAND_ACT_FAILED"
	CodeTabNotFound     = "STAGEHAND_TAB_NOT_FOUND"
	CodeOperationFailed = "STAGEHAND_OPERATION_FAILED"
	CodeWorkerFailed    = "STAGEHAND_WORKER_FAILED"
	CodeCleanupFailed   = "STAGEHAND_CLEANUP_FAILED"
)

// ErrorName is DSH's `error.name` for StagehandError.
const ErrorName = "StagehandError"

// DrainErrorName is DSH's `error.name` for StagehandDrainError.
const DrainErrorName = "StagehandDrainError"

// Codes lists every stagehand failure code in DSH's declared order
// (`STAGEHAND_ERROR_CODES`).
var Codes = []string{
	CodeActFailed,
	CodeTabNotFound,
	CodeOperationFailed,
	CodeWorkerFailed,
	CodeCleanupFailed,
}

// IsStagehandErrorCode narrows a code received across the Worker boundary
// (DSH `isStagehandErrorCode`): whether the code is one of Codes.
func IsStagehandErrorCode(code string) bool {
	for _, known := range Codes {
		if known == code {
			return true
		}
	}
	return false
}

// StagehandError is a Stagehand browser failure carrying a stable code
// (DSH `class StagehandError extends HarnessError`).
type StagehandError struct {
	*dsherror.HarnessError
}

// NewStagehandError builds one failure (DSH
// `new StagehandError(message, code, { cause })`).
func NewStagehandError(message, code string, cause error) *StagehandError {
	return &StagehandError{HarnessError: dsherror.Named(ErrorName, message, code, cause)}
}

// StagehandDrainError reports SDK requests that did not drain before their
// connection Worker terminated; code `STAGEHAND_CLEANUP_FAILED` (DSH
// `class StagehandDrainError extends StagehandError`).
type StagehandDrainError struct {
	*StagehandError
}

// NewStagehandDrainError builds one drain failure.
func NewStagehandDrainError(message string, cause error) *StagehandDrainError {
	return &StagehandDrainError{StagehandError: &StagehandError{
		HarnessError: dsherror.Named(DrainErrorName, message, CodeCleanupFailed, cause),
	}}
}
