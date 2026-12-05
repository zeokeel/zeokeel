// Port of DSH packages/client/connection/src/rpc-schema.ts.
//
// Runtime validation for Connection RPC envelopes. DSH validates with zod;
// the issues reported here follow zod 4's issue shape (code, path, message)
// for the checks the envelope schemas make (see PARITY.md).

package connection

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// RpcIssue is one zod-style validation issue.
type RpcIssue struct {
	Code     string `json:"code"`
	Expected string `json:"expected,omitempty"`
	Values   []any  `json:"values,omitempty"`
	Path     []any  `json:"path"`
	Message  string `json:"message"`
}

func jsType(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "undefined"
	}
	switch trimmed[0] {
	case '{':
		return "object"
	case '[':
		return "array"
	case '"':
		return "string"
	case 't', 'f':
		return "boolean"
	case 'n':
		return "null"
	default:
		return "number"
	}
}

func invalidType(expected string, path []any, raw json.RawMessage) RpcIssue {
	return RpcIssue{
		Code: "invalid_type", Expected: expected, Path: path,
		Message: fmt.Sprintf("Invalid input: expected %s, received %s", expected, jsType(raw)),
	}
}

func decodeObject(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	if jsType(raw) != "object" {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, false
	}
	return fields, true
}

func decodeString(raw json.RawMessage) (string, bool) {
	if jsType(raw) != "string" {
		return "", false
	}
	var value string
	return value, json.Unmarshal(raw, &value) == nil
}

// ParseClientRequest is clientRequestSchema.safeParse: a `client-request`
// envelope with string rpcId and method and any payload (unknown keys are
// stripped, payload may be absent).
func ParseClientRequest(body json.RawMessage) (ClientRequest, []RpcIssue) {
	fields, ok := decodeObject(body)
	if !ok {
		return ClientRequest{}, []RpcIssue{invalidType("object", []any{}, body)}
	}
	var issues []RpcIssue
	request := ClientRequest{Type: "client-request"}
	if kind, ok := decodeString(fields["type"]); !ok || kind != "client-request" {
		issues = append(issues, RpcIssue{
			Code: "invalid_value", Values: []any{"client-request"}, Path: []any{"type"},
			Message: `Invalid input: expected "client-request"`,
		})
	}
	if id, ok := decodeString(fields["rpcId"]); ok {
		request.RpcID = id
	} else {
		issues = append(issues, invalidType("string", []any{"rpcId"}, fields["rpcId"]))
	}
	if method, ok := decodeString(fields["method"]); ok {
		request.Method = method
	} else {
		issues = append(issues, invalidType("string", []any{"method"}, fields["method"]))
	}
	if payload, present := fields["payload"]; present {
		request.Payload = payload
	}
	if len(issues) > 0 {
		return ClientRequest{}, issues
	}
	return request, nil
}

// ParseRpcFailure is rpcErrorSchema.parse: `{code: string, message: string,
// details: record}`.
func ParseRpcFailure(raw json.RawMessage) (ConnectionRpcFailure, []RpcIssue) {
	fields, ok := decodeObject(raw)
	if !ok {
		return ConnectionRpcFailure{}, []RpcIssue{invalidType("object", []any{}, raw)}
	}
	var issues []RpcIssue
	code, ok := decodeString(fields["code"])
	if !ok {
		issues = append(issues, invalidType("string", []any{"code"}, fields["code"]))
	}
	message, ok := decodeString(fields["message"])
	if !ok {
		issues = append(issues, invalidType("string", []any{"message"}, fields["message"]))
	}
	details, ok := decodeObject(fields["details"])
	if !ok {
		issues = append(issues, invalidType("record", []any{"details"}, fields["details"]))
	}
	if len(issues) > 0 {
		return ConnectionRpcFailure{}, issues
	}
	return ConnectionRpcFailure{Code: code, Message: message, Details: details}, nil
}

// ParseServerResponse is serverResponseSchema.safeParse: a `server-response`
// envelope with a string rpcId and either result branch (`value` optional).
func ParseServerResponse(body json.RawMessage) (ServerResponse, []RpcIssue) {
	fields, ok := decodeObject(body)
	if !ok {
		return ServerResponse{}, []RpcIssue{invalidType("object", []any{}, body)}
	}
	var issues []RpcIssue
	response := ServerResponse{Type: "server-response"}
	if kind, ok := decodeString(fields["type"]); !ok || kind != "server-response" {
		issues = append(issues, RpcIssue{
			Code: "invalid_value", Values: []any{"server-response"}, Path: []any{"type"},
			Message: `Invalid input: expected "server-response"`,
		})
	}
	if id, ok := decodeString(fields["rpcId"]); ok {
		response.RpcID = id
	} else {
		issues = append(issues, invalidType("string", []any{"rpcId"}, fields["rpcId"]))
	}
	result, ok := decodeObject(fields["result"])
	switch {
	case !ok:
		issues = append(issues, invalidType("object", []any{"result"}, fields["result"]))
	case string(bytes.TrimSpace(result["ok"])) == "true":
		response.Result = ConnectionRpcResult{OK: true}
		if value, present := result["value"]; present {
			response.Result.Value = value
		}
	case string(bytes.TrimSpace(result["ok"])) == "false":
		failure, failureIssues := ParseRpcFailure(result["error"])
		if failureIssues != nil {
			issues = append(issues, RpcIssue{Code: "invalid_union", Path: []any{"result"}, Message: "Invalid input"})
		} else {
			response.Result = ConnectionRpcResult{Error: &failure}
		}
	default:
		issues = append(issues, RpcIssue{Code: "invalid_union", Path: []any{"result"}, Message: "Invalid input"})
	}
	if len(issues) > 0 {
		return ServerResponse{}, issues
	}
	return response, nil
}
