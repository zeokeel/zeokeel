// Port of DSH packages/document/tool-document/src/error.ts.
//
// Typed Office tool failures.

package tooldocument

import (
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// OfficeToolErrorCode is one Office tool failure code.
type OfficeToolErrorCode = string

// Every Office tool failure this package classifies itself.
const (
	CodeUnavailable              OfficeToolErrorCode = "OFFICE_UNAVAILABLE"
	CodeBusy                     OfficeToolErrorCode = "OFFICE_BUSY"
	CodeInputTooLarge            OfficeToolErrorCode = "OFFICE_INPUT_TOO_LARGE"
	CodeOutputTooLarge           OfficeToolErrorCode = "OFFICE_OUTPUT_TOO_LARGE"
	CodeInvalidDocument          OfficeToolErrorCode = "OFFICE_INVALID_DOCUMENT"
	CodeUnsupportedFormat        OfficeToolErrorCode = "OFFICE_UNSUPPORTED_FORMAT"
	CodeInvalidRequest           OfficeToolErrorCode = "OFFICE_INVALID_REQUEST"
	CodeInvalidOutput            OfficeToolErrorCode = "OFFICE_INVALID_OUTPUT"
	CodeTimeout                  OfficeToolErrorCode = "OFFICE_TIMEOUT"
	CodeSourceChanged            OfficeToolErrorCode = "OFFICE_SOURCE_CHANGED"
	CodeConversionFailed         OfficeToolErrorCode = "OFFICE_CONVERSION_FAILED"
	CodeUnsupportedRemoteWorkspc OfficeToolErrorCode = "OFFICE_UNSUPPORTED_REMOTE_WORKSPACE"
	CodeModelDoesNotSupportImage OfficeToolErrorCode = "MODEL_DOES_NOT_SUPPORT_IMAGES"
)

// OfficeKitFailureCodes maps each Office service failure code to its tool
// failure code; the `*officekit.OfficeKitError` stays the cause.
var OfficeKitFailureCodes = map[string]OfficeToolErrorCode{
	"unavailable":        CodeUnavailable,
	"busy":               CodeBusy,
	"input-too-large":    CodeInputTooLarge,
	"output-too-large":   CodeOutputTooLarge,
	"invalid-document":   CodeInvalidDocument,
	"unsupported-format": CodeUnsupportedFormat,
	"invalid-request":    CodeInvalidRequest,
	"invalid-output":     CodeInvalidOutput,
	"timeout":            CodeTimeout,
	"source-changed":     CodeSourceChanged,
	"failed":             CodeConversionFailed,
}

// OfficeToolError is a typed Office tool failure.
type OfficeToolError struct {
	*dsherror.HarnessError
}

// NewOfficeToolError builds the failure for one operation, code and cause.
func NewOfficeToolError(message string, code OfficeToolErrorCode, cause error) *OfficeToolError {
	return &OfficeToolError{dsherror.Named("OfficeToolError", message, code, cause)}
}
