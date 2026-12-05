// Port of DSH packages/acp/acp/tests/approval.spec.ts.
//
// The ACP machine permission policy: one-shot choices, fail-closed mapping, and
// delegation for requests the bridge does not own.

package acp

import (
	"context"
	"encoding/json"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// installApproval mounts the real approval service and returns it.
func installApproval(t *testing.T, h *acpHarness) *userapproval.ApprovalService {
	t.Helper()
	if _, err := h.root.Plugin(&userapproval.Plugin{}, nil); err != nil {
		t.Fatalf("mount user-approval: %v", err)
	}
	service, ok := cordis.Get(h.root, userapproval.Key)
	if !ok || service == nil {
		t.Fatal("the approval service is not mounted")
	}
	return service
}

// ownedApprovalRequest opens one session and appends the tool-call facts the
// permission question refers to (DSH `ownedRequest`).
func ownedApprovalRequest(t *testing.T, h *acpHarness) userapproval.ApprovalRequest {
	t.Helper()
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	agent := h.agent(id)
	for _, event := range []struct {
		kind string
		data any
	}{
		{"turn/start", session.TurnStartData{Turn: 1}},
		{"step/start", session.StepData{Turn: 1, Step: 1}},
		{"tool/call", session.ToolCallData{Turn: 1, Step: 1, CallID: llm.ToolCallID("call-9"), Name: "bash", Arguments: "{}"}},
	} {
		if _, err := agent.Session().Append(event.kind, event.data, nil); err != nil {
			t.Fatalf("append %s: %v", event.kind, err)
		}
	}
	return userapproval.ApprovalRequest{Agent: agent, ToolName: "bash", CallID: llm.ToolCallID("call-9")}
}

// TestApprovalMapsTheTwoAdvertisedOneShotChoices is DSH's `maps the two
// advertised one-shot choices`.
func TestApprovalMapsTheTwoAdvertisedOneShotChoices(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	service := installApproval(t, h)
	request := ownedApprovalRequest(t, h)

	// The bridge drains ordered updates before asking, so the client has already
	// seen the pending tool call when the permission request arrives.
	sawToolCall := false
	h.client.setPermission(func(params map[string]any) (any, error) {
		updates := h.client.snapshot()
		if len(updates) > 0 && updates[len(updates)-1].Update["sessionUpdate"] == UpdateToolCall &&
			updates[len(updates)-1].Update["toolCallId"] == "call-9" {
			sawToolCall = true
		}
		return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "allow-once"}}, nil
	})
	outcome, err := service.Request(request)
	if err != nil {
		t.Fatalf("approval request: %v", err)
	}
	if outcome != userapproval.OutcomeAllowedOnce {
		t.Fatalf("outcome = %q", outcome)
	}
	if !sawToolCall {
		t.Fatal("the client was asked before the pending tool call was delivered")
	}
	h.client.mu.Lock()
	asked := append([]map[string]any{}, h.client.permissionRequests...)
	h.client.mu.Unlock()
	if len(asked) != 1 {
		t.Fatalf("permission requests = %d", len(asked))
	}
	if asked[0]["sessionId"] != string(request.Agent.Session().ID()) {
		t.Fatalf("sessionId = %v", asked[0]["sessionId"])
	}
	toolCall, _ := asked[0]["toolCall"].(map[string]any)
	if toolCall["toolCallId"] != "call-9" {
		t.Fatalf("toolCall = %v", toolCall)
	}
	raw, err := json.Marshal(asked[0]["options"])
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"kind":"allow_once","name":"Allow once","optionId":"allow-once"},{"kind":"reject_once","name":"Reject","optionId":"reject-once"}]`
	if string(raw) != want {
		t.Fatalf("options = %s, want %s", raw, want)
	}

	h.client.setPermission(selectOption("reject-once"))
	outcome, err = service.Request(request)
	if err != nil {
		t.Fatalf("approval request: %v", err)
	}
	if outcome != userapproval.OutcomeRejected {
		t.Fatalf("outcome = %q", outcome)
	}
}

// TestApprovalMapsCancellationAndUnknownChoicesWithoutGranting is DSH's `maps
// cancellation and unknown choices without granting access`.
func TestApprovalMapsCancellationAndUnknownChoicesWithoutGranting(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	service := installApproval(t, h)
	request := ownedApprovalRequest(t, h)

	// The default client answer is `cancelled`.
	outcome, err := service.Request(request)
	if err != nil {
		t.Fatalf("approval request: %v", err)
	}
	if outcome != userapproval.OutcomeCancelled {
		t.Fatalf("outcome = %q", outcome)
	}
	h.client.setPermission(selectOption("unknown-grant"))
	outcome, err = service.Request(request)
	if err != nil {
		t.Fatalf("approval request: %v", err)
	}
	if outcome != userapproval.OutcomeRejected {
		t.Fatalf("unknown grant outcome = %q", outcome)
	}
}

// TestApprovalFailsClosedWhenTheClientErrors is DSH's `fails closed when the
// client errors the permission request`.
func TestApprovalFailsClosedWhenTheClientErrors(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	service := installApproval(t, h)
	request := ownedApprovalRequest(t, h)
	h.client.setPermission(func(map[string]any) (any, error) {
		return nil, &protocolRequestError{message: "client gone"}
	})
	outcome, err := service.Request(request)
	if err != nil {
		t.Fatalf("approval request: %v", err)
	}
	if outcome != userapproval.OutcomeUnavailable {
		t.Fatalf("outcome = %q", outcome)
	}
}

// protocolRequestError is one client-side handler failure.
type protocolRequestError struct{ message string }

func (e *protocolRequestError) Error() string { return e.message }

// foreignAgent is a same-id impostor: it reports a Session with the bridge's
// session id without being the Agent the bridge owns.
type foreignAgent struct {
	coreagent.Agent
	session *session.Session
}

// Session implements coreagent.Agent.
func (a foreignAgent) Session() *session.Session { return a.session }

// TestApprovalDelegatesASameIDForeignAgent is DSH's `delegates a same-id foreign
// agent`.
func TestApprovalDelegatesASameIDForeignAgent(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	service := installApproval(t, h)
	request := ownedApprovalRequest(t, h)

	outcome, err := service.Request(userapproval.ApprovalRequest{
		Agent:    foreignAgent{session: request.Agent.Session()},
		ToolName: "bash",
		CallID:   llm.ToolCallID("call"),
	})
	if err != nil {
		t.Fatalf("approval request: %v", err)
	}
	if outcome != userapproval.OutcomeUnavailable {
		t.Fatalf("outcome = %q", outcome)
	}
	h.client.mu.Lock()
	defer h.client.mu.Unlock()
	if len(h.client.permissionRequests) != 0 {
		t.Fatalf("permission requests = %d", len(h.client.permissionRequests))
	}
}

// TestApprovalDelegatesARequestWithoutAToolCallIdentity is DSH's `delegates
// requests that have no protocol tool-call identity`.
func TestApprovalDelegatesARequestWithoutAToolCallIdentity(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	service := installApproval(t, h)
	request := ownedApprovalRequest(t, h)

	outcome, err := service.Request(userapproval.ApprovalRequest{Agent: request.Agent, ToolName: request.ToolName})
	if err != nil {
		t.Fatalf("approval request: %v", err)
	}
	if outcome != userapproval.OutcomeUnavailable {
		t.Fatalf("outcome = %q", outcome)
	}
	h.client.mu.Lock()
	defer h.client.mu.Unlock()
	if len(h.client.permissionRequests) != 0 {
		t.Fatalf("permission requests = %d", len(h.client.permissionRequests))
	}
}

var _ = context.Background
