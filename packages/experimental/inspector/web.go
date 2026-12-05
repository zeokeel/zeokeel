// Port of DSH packages/experimental/inspector/src/shared/web.ts.
//
// Authenticated browser bootstrap route; the debugging URL stays on the Host.

package inspector

import (
	"fmt"
	"net/url"
)

// InspectorBootstrapPath is the browser-source bootstrap route.
const InspectorBootstrapPath = "/api/experimental-inspector/bootstrap"

// InspectorBootstrapRoute is the document-relative bootstrap route.
var InspectorBootstrapRoute = InspectorBootstrapPath[1:]

// InspectorClientQuery selects the Client visible beside Host in one DevTools
// connection.
const InspectorClientQuery = "clientSourceId"

// ReadInspectorClientSelection reads an optional Client selection from a
// DevTools WebSocket URL.
func ReadInspectorClientSelection(target *url.URL) (string, bool, error) {
	values, present := target.Query()[InspectorClientQuery]
	if !present || len(values) == 0 {
		return "", false, nil
	}
	if len(values) != 1 {
		return "", false, fmt.Errorf("Inspector Client selection must occur once")
	}
	selected, err := InspectorIDOf[struct{ SourceID string }](values[0], InspectorClientQuery)
	if err != nil {
		return "", false, err
	}
	return selected, true, nil
}
