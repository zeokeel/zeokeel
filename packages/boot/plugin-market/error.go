// Port of DSH packages/boot/plugin-market/src/error.ts.
//
// Typed `plugin_market` tool failures converted from the market service's
// Remote failures.

package pluginmarket

import (
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// PluginMarketErrorCode is one PluginMarketError code.
type PluginMarketErrorCode = string

// Every PluginMarketError code (DSH PLUGIN_MARKET_ERROR_CODES).
const (
	// CodeIndexNotFound: the URL is not a configured index source; call
	// `list_indexes`.
	CodeIndexNotFound PluginMarketErrorCode = "PLUGIN_MARKET_INDEX_NOT_FOUND"
	// CodeToolInvalidIndexURL: a configured index URL is invalid; only the
	// user can fix the source.
	CodeToolInvalidIndexURL PluginMarketErrorCode = "PLUGIN_MARKET_INVALID_INDEX_URL"
	// CodeToolFetchFailed: the index could not be fetched (network, timeout,
	// redirect, status, or size).
	CodeToolFetchFailed PluginMarketErrorCode = "PLUGIN_MARKET_FETCH_FAILED"
	// CodeToolInvalidIndex: the fetched index document is invalid.
	CodeToolInvalidIndex PluginMarketErrorCode = "PLUGIN_MARKET_INVALID_INDEX"
	// CodePluginNotFound: the index lists no plugin with the requested name.
	CodePluginNotFound PluginMarketErrorCode = "PLUGIN_MARKET_PLUGIN_NOT_FOUND"
	// CodeFailed: any other market failure; the cause is the original error.
	CodeFailed PluginMarketErrorCode = "PLUGIN_MARKET_FAILED"
)

// PluginMarketErrorCodes lists every code in DSH order.
var PluginMarketErrorCodes = []PluginMarketErrorCode{
	CodeIndexNotFound, CodeToolInvalidIndexURL, CodeToolFetchFailed, CodeToolInvalidIndex, CodePluginNotFound, CodeFailed,
}

// PluginMarketError is a typed `plugin_market` failure.
type PluginMarketError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *PluginMarketError) Unwrap() error { return e.HarnessError }

// NewPluginMarketError builds a PluginMarketError.
func NewPluginMarketError(message string, code PluginMarketErrorCode, cause error) *PluginMarketError {
	return &PluginMarketError{dsherror.Named("PluginMarketError", message, code, cause)}
}

// remoteCodes is the tool code for each Remote failure code the tool's market
// reads can reject with; `invalid-query` cannot occur because the tool checks
// the same page bounds first.
var remoteCodes = map[string]PluginMarketErrorCode{
	CodeUnknownIndex:    CodeIndexNotFound,
	CodeInvalidIndexURL: CodeToolInvalidIndexURL,
	CodeFetchFailed:     CodeToolFetchFailed,
	CodeInvalidIndex:    CodeToolInvalidIndex,
}

// PluginMarketToolError converts a market failure for the tool registry. A
// market RemoteError with one of the codes `search` and `entry` reject with
// keeps its message and becomes the matching code with the Remote failure as
// cause; any other HarnessError keeps its identity; anything else is
// PLUGIN_MARKET_FAILED.
//
// DSH's RemoteError is a HarnessError; protocol.RemoteError is not, so another
// RemoteError keeps its name and code in a HarnessError whose cause is the
// RemoteError.
func PluginMarketToolError(err error) error {
	if remote, ok := err.(*gateway.RemoteError); ok {
		if code, ok := remoteCodes[remote.Code]; ok {
			return NewPluginMarketError(remote.Message, code, remote)
		}
		return dsherror.Named("RemoteError", remote.Message, remote.Code, remote)
	}
	if _, ok := err.(dsherror.Coded); ok {
		return err
	}
	return NewPluginMarketError(err.Error(), CodeFailed, err)
}
