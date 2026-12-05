// Port of DSH packages/api/gateway/src/stream-protocol.ts.
//
// Wire messages for Gateway-owned Remote streams and event-result RPCs.

package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

// RemoteStreamMuxPath is the exact WebSocket route carrying every Remote
// stream.
const RemoteStreamMuxPath = "/api/remote.mux"

// RemoteEventStreamEndpoint is the Gateway-internal logical stream carrying
// application-selected Cordis events.
const RemoteEventStreamEndpoint = "$events"

// RemoteEventResultEndpoint is the Gateway-internal unary endpoint returning
// one Client Remote Event outcome.
const RemoteEventResultEndpoint = "$events/result"

// RemoteEventHostInfo holds stable Host facts published with every Client
// event generation.
type RemoteEventHostInfo struct {
	// Home is the Host account home, used only to abbreviate displayed paths.
	Home string `json:"home"`
}

// RemoteEventReadyFrame is the opening item that binds later HTTP results to
// this active event stream: `{type: 'ready', clientId, host}`.
type RemoteEventReadyFrame struct {
	Type     string              `json:"type"`
	ClientID string              `json:"clientId"`
	Host     RemoteEventHostInfo `json:"host"`
}

// RemoteEventEmitFrame is one Host notification: `{type: 'emit', event, args}`.
type RemoteEventEmitFrame struct {
	Type  string `json:"type"`
	Event string `json:"event"`
	Args  []any  `json:"args"`
}

// RemoteEventInvocationFrame is one pending Agent-scoped waterfall:
// `{type: 'waterfall', event, eventId, agentId, request}`.
type RemoteEventInvocationFrame struct {
	Type    string         `json:"type"`
	Event   string         `json:"event"`
	EventID string         `json:"eventId"`
	AgentID string         `json:"agentId"`
	Request map[string]any `json:"request"`
}

// RemoteEventCancellationFrame cancels a pending waterfall previously
// delivered under the same id: `{type: 'cancel', eventId}`.
type RemoteEventCancellationFrame struct {
	Type    string `json:"type"`
	EventID string `json:"eventId"`
}

// ProjectedRemoteEventRequest holds the JSON request fields plus the Host
// cancellation lifetime removed for transport.
type ProjectedRemoteEventRequest struct {
	Request map[string]any
	Signal  context.Context
}

// RemoteEventRejection holds the error fields retained when a Client
// listener rejects a Host waterfall.
type RemoteEventRejection struct {
	Name    string          `json:"name"`
	Message string          `json:"message"`
	Code    string          `json:"code,omitempty"`
	Details json.RawMessage `json:"details,omitempty"`
}

// RemoteEventResult is the Client response to one scoped Remote Event
// delivery. Outcome.Kind is "next", "result" (Value, HasValue) or "rejected"
// (Error).
type RemoteEventResult struct {
	ClientID string
	EventID  string
	Outcome  RemoteEventResultOutcome
}

// RemoteEventResultOutcome is one Client outcome.
type RemoteEventResultOutcome struct {
	Kind     string
	Value    json.RawMessage
	HasValue bool
	Error    RemoteEventRejection
}

var errInvalidRemoteEventResult = errors.New("api gateway: invalid Remote event result")

// ParseRemoteEventResult parses one result sent through the Client's
// `$events/result` HTTP RPC.
func ParseRemoteEventResult(value json.RawMessage) (RemoteEventResult, error) {
	fields, ok := jsonObject(value)
	if !ok || !exactKeys(fields, "clientId", "eventId", "outcome") {
		return RemoteEventResult{}, errInvalidRemoteEventResult
	}
	clientID, ok := nonEmptyString(fields["clientId"])
	eventID, ok2 := nonEmptyString(fields["eventId"])
	outcome, ok3 := jsonObject(fields["outcome"])
	if !ok || !ok2 || !ok3 {
		return RemoteEventResult{}, errInvalidRemoteEventResult
	}
	result := RemoteEventResult{ClientID: clientID, EventID: eventID}
	kind, _ := jsonStringValue(outcome["kind"])
	switch {
	case kind == "next" && exactKeys(outcome, "kind"):
		result.Outcome = RemoteEventResultOutcome{Kind: "next"}
		return result, nil
	case kind == "result" && (exactKeys(outcome, "kind") || exactKeys(outcome, "kind", "value")):
		raw, has := outcome["value"]
		if has && !protocol.IsRemoteJSONRaw(raw) {
			break
		}
		result.Outcome = RemoteEventResultOutcome{Kind: "result", Value: raw, HasValue: has}
		return result, nil
	case kind == "rejected" && exactKeys(outcome, "kind", "error"):
		rejection, err := parseRemoteEventRejection(outcome["error"])
		if err != nil {
			return RemoteEventResult{}, err
		}
		result.Outcome = RemoteEventResultOutcome{Kind: "rejected", Error: rejection}
		return result, nil
	}
	return RemoteEventResult{}, errInvalidRemoteEventResult
}

// ProjectRemoteEventRequest removes the direct Agent and cancellation fields
// from one waterfall request.
func ProjectRemoteEventRequest(value map[string]any, subject any) (ProjectedRemoteEventRequest, error) {
	agent, present := value["agent"]
	if value == nil || !present || agent != subject {
		return ProjectedRemoteEventRequest{}, &TypeError{"api gateway: Remote event request must carry its scoped Agent directly"}
	}
	projected := ProjectedRemoteEventRequest{Request: map[string]any{}}
	if signal, present := value["signal"]; present && signal != nil {
		ctx, ok := signal.(context.Context)
		if !ok {
			return ProjectedRemoteEventRequest{}, &TypeError{"api gateway: Remote event request signal must be an AbortSignal"}
		}
		projected.Signal = ctx
	}
	for key, item := range value {
		if key == "agent" || key == "signal" {
			continue
		}
		projected.Request[key] = item
	}
	if !IsRemoteJSONGoValue(projected.Request) {
		return ProjectedRemoteEventRequest{}, &TypeError{"api gateway: Remote event request is not lossless JSON data"}
	}
	return projected, nil
}

// RemoteEventRejectionError is the Error recreated from a Client rejection
// for the Host continuation, preserving name, code, and JSON details.
type RemoteEventRejectionError struct {
	Name    string
	Message string
	Code    string
	Details json.RawMessage
}

func (e *RemoteEventRejectionError) Error() string { return e.Message }

// RestoreRemoteEventRejection recreates a Client rejection for the Host
// continuation.
func RestoreRemoteEventRejection(rejection RemoteEventRejection) error {
	return &RemoteEventRejectionError{Name: rejection.Name, Message: rejection.Message, Code: rejection.Code, Details: rejection.Details}
}

// RemoteStreamClientMessage is one logical stream request sent from the
// browser: open, one uplink item, uplink half-close, or cancel.
type RemoteStreamClientMessage struct {
	Type     string
	StreamID string
	Endpoint string
	Payload  json.RawMessage
	// Value is the item value; nil when the frame carries none.
	Value json.RawMessage
}

// RemoteStreamFailure is the carrier-safe failure delivered by the Host.
type RemoteStreamFailure = connection.ConnectionRpcFailure

var errInvalidClientMessage = errors.New("api gateway: invalid Remote stream client message")

// ParseRemoteStreamClientMessage parses and validates one browser-to-Host
// text message.
func ParseRemoteStreamClientMessage(text []byte) (RemoteStreamClientMessage, error) {
	if !json.Valid(text) {
		return RemoteStreamClientMessage{}, errors.New("api gateway: Remote stream message is not JSON")
	}
	fields, ok := jsonObject(text)
	if !ok {
		return RemoteStreamClientMessage{}, errors.New("api gateway: Remote stream message must be an object")
	}
	kind, _ := jsonStringValue(fields["type"])
	streamID, validID := nonEmptyString(fields["streamId"])
	message := RemoteStreamClientMessage{Type: kind, StreamID: streamID}
	switch {
	case (kind == "cancel" || kind == "end") && exactKeys(fields, "type", "streamId") && validID:
		return message, nil
	case kind == "item" && (exactKeys(fields, "type", "streamId") || exactKeys(fields, "type", "streamId", "value")) && validID:
		if raw, has := fields["value"]; has {
			if !protocol.IsRemoteJSONRaw(raw) {
				break
			}
			message.Value = raw
		}
		return message, nil
	case kind == "open" && exactKeys(fields, "type", "streamId", "endpoint", "payload") && validID:
		endpoint, ok := nonEmptyString(fields["endpoint"])
		if !ok {
			break
		}
		message.Endpoint = endpoint
		message.Payload = fields["payload"]
		return message, nil
	}
	return RemoteStreamClientMessage{}, errInvalidClientMessage
}

// RemoteStreamServerMessage is one logical stream frame sent from the Host:
// `item` (Value, omitted when nil), `error` (Error) or `end`.
type RemoteStreamServerMessage struct {
	Type     string
	StreamID string
	Value    any
	Error    *RemoteStreamFailure
}

// MarshalJSON writes the frame in DSH's member order.
func (m RemoteStreamServerMessage) MarshalJSON() ([]byte, error) {
	switch m.Type {
	case "item":
		if m.Value == nil {
			return connection.MarshalJSValue(struct {
				Type     string `json:"type"`
				StreamID string `json:"streamId"`
			}{m.Type, m.StreamID})
		}
		return connection.MarshalJSValue(struct {
			Type     string `json:"type"`
			StreamID string `json:"streamId"`
			Value    any    `json:"value"`
		}{m.Type, m.StreamID, m.Value})
	case "error":
		failure := RemoteStreamFailure{}
		if m.Error != nil {
			failure = *m.Error
		}
		return connection.MarshalJSValue(struct {
			Type     string              `json:"type"`
			StreamID string              `json:"streamId"`
			Error    RemoteStreamFailure `json:"error"`
		}{m.Type, m.StreamID, failure})
	default:
		return connection.MarshalJSValue(struct {
			Type     string `json:"type"`
			StreamID string `json:"streamId"`
		}{m.Type, m.StreamID})
	}
}

func parseRemoteEventRejection(raw json.RawMessage) (RemoteEventRejection, error) {
	invalid := errors.New("api gateway: invalid Remote event rejection")
	fields, ok := jsonObject(raw)
	if !ok {
		return RemoteEventRejection{}, invalid
	}
	for key := range fields {
		if key != "name" && key != "message" && key != "code" && key != "details" {
			return RemoteEventRejection{}, invalid
		}
	}
	name, ok := nonEmptyString(fields["name"])
	message, ok2 := jsonStringValue(fields["message"])
	if !ok || !ok2 {
		return RemoteEventRejection{}, invalid
	}
	rejection := RemoteEventRejection{Name: name, Message: message}
	if raw, has := fields["code"]; has {
		code, ok := jsonStringValue(raw)
		if !ok {
			return RemoteEventRejection{}, invalid
		}
		rejection.Code = code
	}
	if raw, has := fields["details"]; has {
		if !protocol.IsRemoteJSONRaw(raw) {
			return RemoteEventRejection{}, invalid
		}
		rejection.Details = raw
	}
	return rejection, nil
}

// TypeError mirrors the JavaScript TypeError DSH throws.
type TypeError struct{ Message string }

func (e *TypeError) Error() string { return e.Message }

func jsonObject(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, false
	}
	return fields, true
}

func jsonStringValue(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var value string
	return value, json.Unmarshal(trimmed, &value) == nil
}

func nonEmptyString(raw json.RawMessage) (string, bool) {
	value, ok := jsonStringValue(raw)
	return value, ok && value != ""
}

func exactKeys(fields map[string]json.RawMessage, expected ...string) bool {
	if len(fields) != len(expected) {
		return false
	}
	for _, key := range expected {
		if _, ok := fields[key]; !ok {
			return false
		}
	}
	return true
}

// IsRemoteJSONGoValue reports whether a Go value marshals to lossless JSON
// data (DSH isRemoteJsonValue on a live value).
func IsRemoteJSONGoValue(value any) bool {
	encoded, err := connection.MarshalJSValue(value)
	return err == nil && protocol.IsRemoteJSONRaw(encoded)
}

func jsonQuote(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
