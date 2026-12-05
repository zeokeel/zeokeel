// Port of DSH packages/experimental/liveshare/src/viewer-channel.ts.
//
// Viewer read channel: one request the Relay forwards unread and the owner's
// answer to it. The viewer page speaks this channel instead of the owner's HTTP
// API, so the Relay stays ignorant of DSH endpoints and payloads.

package liveshare

import "encoding/json"

// LiveshareViewerGlobal is the page global the Relay's carrier installs on a
// viewer page.
const LiveshareViewerGlobal = "__DSH_LIVESHARE_VIEWER__"

// ViewerRequest is one request the viewer sends through the Relay.
type ViewerRequest struct {
	// Op is "call", "stream-open", "stream-next", "stream-cancel", or "asset".
	Op string
	// Path is the absolute Connection channel path of a call.
	Path string
	// Body is the client request envelope a call carries.
	Body any
	// ID is the viewer-minted stream identity.
	ID int64
	// Endpoint is the canonical Remote endpoint of a stream open.
	Endpoint string
	// Payload is the decoded carrier payload of a stream open.
	Payload any
	// AssetPath is the page-relative path of an asset read.
	AssetPath string
}

// ViewerStreamValue is one value of an open stream, or its end.
type ViewerStreamValue struct {
	// Values are the values one answer carries, in stream order.
	Values []any `json:"values,omitempty"`
	// Value is the single value a one-at-a-time answer carries.
	Value any `json:"value,omitempty"`
	// End is true when the stream finished.
	End bool `json:"end,omitempty"`
	// Pending reports a retryable wait.
	Pending bool `json:"pending,omitempty"`
	// Failure is the stable failure that ended the stream.
	Failure *ViewerStreamFailure `json:"failure,omitempty"`
}

// ViewerStreamFailure is one stream's stable failure fields.
type ViewerStreamFailure struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details"`
}

// ViewerReadOnlyCode is the refusal code for an endpoint a share reader may not
// call.
const ViewerReadOnlyCode = "liveshare/read-only"

// ViewerReadOnlyAnswer builds the owner's refusal answer for one request the
// reader handler refuses itself.
func ViewerReadOnlyAnswer(endpoint string) ViewerAnswer {
	return ViewerAnswer{Status: 403, Body: map[string]any{
		"ok": false,
		"error": map[string]any{
			"code":    ViewerReadOnlyCode,
			"message": "liveshare: " + endpoint + " is not readable through a share",
			"details": map[string]any{},
		},
	}}
}

// ParseViewerRequest validates one decoded viewer request.
func ParseViewerRequest(value any) (ViewerRequest, bool) {
	record, ok := asRecordValue(value)
	if !ok {
		return ViewerRequest{}, false
	}
	op, _ := record["op"].(string)
	switch op {
	case "call":
		path, _ := record["path"].(string)
		body, present := record["body"]
		if path == "" || path[0] != '/' || !present {
			return ViewerRequest{}, false
		}
		return ViewerRequest{Op: "call", Path: path, Body: body}, true
	case "stream-open":
		id, ok := streamID(record["id"])
		if !ok {
			return ViewerRequest{}, false
		}
		endpoint, _ := record["endpoint"].(string)
		payload, present := record["payload"]
		if endpoint == "" || !present {
			return ViewerRequest{}, false
		}
		return ViewerRequest{Op: "stream-open", ID: id, Endpoint: endpoint, Payload: payload}, true
	case "stream-next":
		id, ok := streamID(record["id"])
		return ViewerRequest{Op: "stream-next", ID: id}, ok
	case "stream-cancel":
		id, ok := streamID(record["id"])
		return ViewerRequest{Op: "stream-cancel", ID: id}, ok
	case "asset":
		path, ok := record["path"].(string)
		return ViewerRequest{Op: "asset", AssetPath: path}, ok
	}
	return ViewerRequest{}, false
}

// streamID reads one stream identity: a positive safe integer.
func streamID(value any) (int64, bool) {
	number, ok := safeIntegerValue(value)
	if !ok || number <= 0 {
		return 0, false
	}
	return number, true
}

// ViewerRequestTarget reads the request object one envelope addresses.
func ViewerRequestTarget(envelope any) (map[string]any, bool) {
	outer, ok := asRecordValue(envelope)
	if !ok {
		return nil, false
	}
	payload, ok := asRecordValue(outer["payload"])
	if !ok {
		payload = outer
	}
	if args, ok := asRecordValue(payload["args"]); ok {
		if request, ok := asRecordValue(args["request"]); ok {
			return request, true
		}
	}
	return payload, true
}

// viewerAnswerFromJSON decodes one owner answer body from a raw JSON value.
func viewerAnswerFromJSON(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil
	}
	return value
}
