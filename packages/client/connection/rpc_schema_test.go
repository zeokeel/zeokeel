// Port of DSH packages/client/connection/tests/rpc-schema.host.spec.ts.

package connection

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestRpcSchemaTransportError(t *testing.T) {
	got, _ := json.Marshal(TransportError(errors.New("wire down")))
	if string(got) != `{"ok":false,"error":{"code":"gateway/internal","message":"wire down","details":{}}}` {
		t.Fatalf("got %s", got)
	}
	raw := TransportError("raw")
	if raw.OK || raw.Error.Code != "gateway/internal" || raw.Error.Message != "raw" {
		t.Fatalf("got %+v", raw.Error)
	}
}

func TestRpcSchemaFailures(t *testing.T) {
	failure, issues := ParseRpcFailure(json.RawMessage(`{"code":"domain-failure","message":"failed","details":{"id":"x"}}`))
	if issues != nil || failure.Code != "domain-failure" || failure.Message != "failed" {
		t.Fatalf("got %+v %v", failure, issues)
	}
	encoded, _ := json.Marshal(failure)
	if string(encoded) != `{"code":"domain-failure","message":"failed","details":{"id":"x"}}` {
		t.Fatalf("encoded %s", encoded)
	}
	for _, bad := range []string{`{"code":1,"message":"failed","details":{}}`, `{"code":"failed","message":"failed","details":[]}`} {
		if _, issues := ParseRpcFailure(json.RawMessage(bad)); issues == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestRpcSchemaEnvelopes(t *testing.T) {
	request, issues := ParseClientRequest(json.RawMessage(`{"type":"client-request","rpcId":"r1","method":"settings/describe","payload":{"args":{}}}`))
	if issues != nil || request.Method != "settings/describe" || string(request.Payload) != `{"args":{}}` {
		t.Fatalf("request %+v %v", request, issues)
	}
	response, issues := ParseServerResponse(json.RawMessage(`{"type":"server-response","rpcId":"r1","result":{"ok":true,"value":1}}`))
	if issues != nil || response.RpcID != "r1" {
		t.Fatalf("response %+v %v", response, issues)
	}
	if _, issues := ParseClientRequest(json.RawMessage(`{"type":"other","rpcId":"x"}`)); issues == nil {
		t.Error("other type accepted as request")
	}
	if _, issues := ParseServerResponse(json.RawMessage(`{"type":"other","rpcId":"x"}`)); issues == nil {
		t.Error("other type accepted as response")
	}
	if _, issues := ParseClientRequest(json.RawMessage(`{"type":"client-request","rpcId":"r1"}`)); issues == nil {
		t.Error("method-less request accepted")
	}
	for _, bad := range []string{`{"type":"server-response","rpcId":"r1"}`, `{"type":"server-response","rpcId":"r1","result":{}}`} {
		if _, issues := ParseServerResponse(json.RawMessage(bad)); issues == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if response, issues := ParseServerResponse(json.RawMessage(`{"type":"server-response","rpcId":"r1","result":{"ok":true}}`)); issues != nil || response.RpcID != "r1" || response.Result.Value != nil {
		t.Fatalf("valueless %+v %v", response, issues)
	}
	if _, issues := ParseClientRequest(json.RawMessage(`{"type":"client-request","rpcId":42,"method":"x"}`)); issues == nil {
		t.Error("numeric rpcId accepted")
	}
	if request, issues := ParseClientRequest(json.RawMessage(`{"type":"client-request","rpcId":"","method":"x"}`)); issues != nil || request.RpcID != "" {
		t.Error("empty rpcId refused")
	}
}
