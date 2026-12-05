// Port of DSH packages/sdk/server/tests/approval.spec.ts: SDK approvals travel
// the real bidirectional wire and are audited by the real approval service.
//
// The spec's `vi.spyOn(ctx.subagents, 'rootOf')` is the Server's rootOfHook
// seam; the two cases that pre-bind idle Activations through
// `manager-internals.ts` use real in-process activations instead (see
// PARITY.md).

package sdkserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	subagent "github.com/zeokeel/zeokeel/packages/subagent/subagent"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// frameRecorder records every line one transport writes.
type frameRecorder struct {
	mu    sync.Mutex
	lines []string
}

// Write implements io.Writer.
func (r *frameRecorder) Write(data []byte) (int, error) {
	r.mu.Lock()
	buffer := string(data)
	for {
		newline := strings.IndexByte(buffer, '\n')
		if newline < 0 {
			break
		}
		line := strings.TrimSpace(buffer[:newline])
		if line != "" {
			r.lines = append(r.lines, line)
		}
		buffer = buffer[newline+1:]
	}
	r.mu.Unlock()
	return len(data), nil
}

// frames returns the recorded lines.
func (r *frameRecorder) frames() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.lines...)
}

// approvalHarness is DSH's `setup(enabled, subagents)`: a real tree with the
// approval service and a connected line-transport client.
type approvalHarness struct {
	t          *testing.T
	ctx        cordis.Context
	server     *Server
	serverWire *protocol.LineTransport
	client     *protocol.LineTransport
	agent      coreagent.Agent
	workspace  string
	// recorded captures the frames the client writes back to the server.
	recorded *frameRecorder
	answers  map[string]string
	// answerGate, when set, gates the client's answer for one tool name.
	answerGate map[string]chan struct{}
	answerBody map[string]string
	mu         sync.Mutex
	asked      []protocol.ApprovalRequestParams
}

// newApprovalHarness boots the harness and performs the handshake.
func newApprovalHarness(t *testing.T, enabled *bool, withSubagents bool) *approvalHarness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(&userapproval.Plugin{}, nil); err != nil {
		t.Fatalf("user-approval: %v", err)
	}
	if withSubagents {
		if _, err := root.Plugin(&subagent.Plugin{}, map[string]any{"maxDepth": 4}); err != nil {
			t.Fatalf("subagents: %v", err)
		}
	}
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
	)
	llmRuntime, _ := cordis.Get(root, llm.Key)
	if _, err := llmRuntime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	h := &approvalHarness{
		t: t, ctx: root, workspace: t.TempDir(), recorded: &frameRecorder{},
		answers: map[string]string{}, answerGate: map[string]chan struct{}{}, answerBody: map[string]string{},
	}
	clientToServerR, clientToServerW := io.Pipe()
	serverToClientR, serverToClientW := io.Pipe()
	h.serverWire = protocol.NewLineTransport(clientToServerR, io.MultiWriter(serverToClientW))
	h.client = protocol.NewLineTransport(serverToClientR, io.MultiWriter(clientToServerW, h.recorded))
	h.client.OnRequest(h.answer)
	server, err := NewServer(root, h.serverWire, Options{})
	if err != nil {
		t.Fatal(err)
	}
	h.server = server
	t.Cleanup(func() {
		_ = server.Shutdown()
		h.serverWire.Close()
		h.client.Close()
		_ = clientToServerW.Close()
		_ = serverToClientW.Close()
	})
	h.serverWire.OnRequest(func(method string, params json.RawMessage) (any, error) {
		return server.HandleRequest(method, params)
	})
	h.serverWire.Start()
	h.client.Start()
	params := map[string]any{"cwd": h.workspace, "provider": "mock", "model": "mock"}
	if enabled != nil {
		params["approvalRequests"] = *enabled
	}
	if _, err := h.client.Request(context.Background(), protocol.MethodInitialize, params); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if _, err := h.client.Request(context.Background(), protocol.MethodSessionWorkingDirectoryGet,
		map[string]any{"sessionId": "main"}); err != nil {
		t.Fatalf("working-directory/get: %v", err)
	}
	registry, _ := cordis.Get(root, coreagent.Key)
	agent, live := registry.Get("main")
	if !live {
		t.Fatal("the SDK session agent is missing")
	}
	h.agent = agent
	if _, err := agent.Session().Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
		t.Fatalf("append turn/start: %v", err)
	}
	return h
}

// answer is the client's `approval/request` handler.
func (h *approvalHarness) answer(method string, params json.RawMessage) (any, error) {
	if method != protocol.MethodApprovalRequest {
		return nil, protocol.MethodNotFoundError(method)
	}
	var decoded protocol.ApprovalRequestParams
	if err := json.Unmarshal(params, &decoded); err != nil {
		return nil, err
	}
	h.mu.Lock()
	h.asked = append(h.asked, decoded)
	gate := h.answerGate[decoded.ToolName]
	h.mu.Unlock()
	if gate != nil {
		<-gate
	}
	h.mu.Lock()
	body, hasBody := h.answerBody[decoded.ToolName]
	answer := h.answers[decoded.ToolName]
	h.mu.Unlock()
	if hasBody {
		var out any
		if body == "null" {
			return nil, nil
		}
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			return nil, err
		}
		return out, nil
	}
	if answer == "error" {
		return nil, errors.New("no decision")
	}
	return map[string]any{"outcome": answer}, nil
}

// setAnswer installs the client's decision for one tool name.
func (h *approvalHarness) setAnswer(tool, outcome string) {
	h.mu.Lock()
	h.answers[tool] = outcome
	h.mu.Unlock()
}

// setRawAnswer installs one raw JSON answer ("null" answers without a result).
func (h *approvalHarness) setRawAnswer(tool, body string) {
	h.mu.Lock()
	h.answerBody[tool] = body
	h.mu.Unlock()
}

// gate installs a blocking gate for one tool name.
func (h *approvalHarness) gateAnswer(tool string) chan struct{} {
	gate := make(chan struct{})
	h.mu.Lock()
	h.answerGate[tool] = gate
	h.mu.Unlock()
	return gate
}

// requested returns the recorded asks.
func (h *approvalHarness) requested() []protocol.ApprovalRequestParams {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]protocol.ApprovalRequestParams{}, h.asked...)
}

// approval returns the live approval service.
func (h *approvalHarness) approval() *userapproval.ApprovalService {
	service, _ := cordis.Get(h.ctx, userapproval.Key)
	return service
}

// ask runs one approval request for one agent.
func (h *approvalHarness) ask(agent coreagent.Agent, tool string, signal context.Context) (userapproval.ApprovalOutcome, error) {
	request := userapproval.ApprovalRequest{Agent: agent, ToolName: tool}
	if signal != nil {
		request.Signal = signal
	}
	return h.approval().Request(request)
}

// decidedOutcomes returns the committed `approval/decided` outcomes.
func (h *approvalHarness) decidedOutcomes(sess *session.Session) []string {
	var out []string
	for _, event := range sess.SnapshotEvents(0, -1) {
		if event.Type != userapproval.EventDecided {
			continue
		}
		var data userapproval.DecidedData
		if err := event.DecodeData(&data); err != nil {
			continue
		}
		out = append(out, string(data.Outcome))
	}
	return out
}

// TestApprovalAppliesAndAuditsOutcomes is DSH's `applies and audits %s`.
func TestApprovalAppliesAndAuditsOutcomes(t *testing.T) {
	for _, outcome := range []string{protocol.ApprovalAllowedOnce, protocol.ApprovalRejected, protocol.ApprovalCancelled} {
		t.Run(outcome, func(t *testing.T) {
			enabled := true
			h := newApprovalHarness(t, &enabled, false)
			h.setAnswer("bash", outcome)
			reason := "write outside workspace"
			callID := llm.ToolCallID("call-1")
			got, err := h.approval().Request(userapproval.ApprovalRequest{
				Agent: h.agent, ToolName: "bash", CallID: callID, Reason: &reason,
			})
			if err != nil || string(got) != outcome {
				t.Fatalf("request = %q (%v), want %q", got, err, outcome)
			}
			asked := h.requested()
			if len(asked) != 1 || asked[0].SessionID != "main" || asked[0].ToolName != "bash" ||
				asked[0].CallID == nil || *asked[0].CallID != "call-1" ||
				asked[0].Reason == nil || *asked[0].Reason != reason {
				t.Fatalf("approval/request params = %+v", asked)
			}
			events := h.agent.Session().SnapshotEvents(0, -1)
			if len(events) < 2 {
				t.Fatalf("events = %d", len(events))
			}
			askedEvent, decidedEvent := events[len(events)-2], events[len(events)-1]
			if askedEvent.Type != userapproval.EventAsked || decidedEvent.Type != userapproval.EventDecided {
				t.Fatalf("audit pair = %s/%s", askedEvent.Type, decidedEvent.Type)
			}
			var askedData userapproval.AskedData
			if err := askedEvent.DecodeData(&askedData); err != nil {
				t.Fatalf("decode approval/asked: %v", err)
			}
			if askedData.ToolName != "bash" || askedData.Reason == nil || *askedData.Reason != reason {
				t.Fatalf("approval/asked = %+v", askedData)
			}
			var decidedData userapproval.DecidedData
			if err := decidedEvent.DecodeData(&decidedData); err != nil {
				t.Fatalf("decode approval/decided: %v", err)
			}
			if string(decidedData.Outcome) != outcome {
				t.Fatalf("approval/decided = %+v", decidedData)
			}
		})
	}
}

// TestApprovalDelegatesWithoutCapability is DSH's `delegates when
// approvalRequests is %s`.
func TestApprovalDelegatesWithoutCapability(t *testing.T) {
	falsy := false
	for _, enabled := range []*bool{nil, &falsy} {
		name := "undefined"
		if enabled != nil {
			name = "false"
		}
		t.Run(name, func(t *testing.T) {
			h := newApprovalHarness(t, enabled, false)
			fallback := 0
			disposer, err := userapproval.OnRequest(h.ctx, func(_ context.Context, _ userapproval.ApprovalRequestEvent,
				_ func() (userapproval.ApprovalOutcome, error)) (userapproval.ApprovalOutcome, error) {
				fallback++
				return userapproval.OutcomeRejected, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer disposer.Dispose()
			got, err := h.ask(h.agent, "bash", nil)
			if err != nil || got != userapproval.OutcomeRejected {
				t.Fatalf("request = %q (%v)", got, err)
			}
			if len(h.requested()) != 0 {
				t.Fatal("the client was asked without the capability")
			}
			if fallback != 1 {
				t.Fatalf("fallback calls = %d", fallback)
			}
		})
	}
}

// TestApprovalFailsClosedForInvalidResponses is DSH's `fails closed for invalid
// response %j`.
func TestApprovalFailsClosedForInvalidResponses(t *testing.T) {
	for _, body := range []string{`null`, `{}`, `{"outcome":"allow-always"}`, `{"outcome":true}`} {
		t.Run(body, func(t *testing.T) {
			enabled := true
			h := newApprovalHarness(t, &enabled, false)
			h.setRawAnswer("bash", body)
			got, err := h.ask(h.agent, "bash", nil)
			if err != nil || got != userapproval.OutcomeUnavailable {
				t.Fatalf("request = %q (%v), want unavailable", got, err)
			}
		})
	}
}

// TestApprovalFailsClosedOnClientErrorsAndDisconnect is DSH's `fails closed on
// client errors and a disconnected transport`.
func TestApprovalFailsClosedOnClientErrorsAndDisconnect(t *testing.T) {
	enabled := true
	h := newApprovalHarness(t, &enabled, false)
	h.mu.Lock()
	h.answers["bash"] = "error"
	h.mu.Unlock()
	if got, err := h.ask(h.agent, "bash", nil); err != nil || got != userapproval.OutcomeUnavailable {
		t.Fatalf("request = %v (%v), want unavailable", got, err)
	}
	h.serverWire.Close()
	if got, err := h.ask(h.agent, "bash", nil); err != nil || got != userapproval.OutcomeUnavailable {
		t.Fatalf("request after disconnect = %v (%v), want unavailable", got, err)
	}
}

// TestApprovalCorrelatesConcurrentRequests is DSH's `correlates concurrent
// requests while another client request is in flight`.
func TestApprovalCorrelatesConcurrentRequests(t *testing.T) {
	enabled := true
	h := newApprovalHarness(t, &enabled, false)
	gate := h.gateAnswer("first")
	h.setAnswer("second", protocol.ApprovalRejected)
	pending := make(chan userapproval.ApprovalOutcome, 1)
	go func() {
		outcome, _ := h.ask(h.agent, "first", nil)
		pending <- outcome
	}()
	deadline := time.Now().Add(5 * time.Second)
	for len(h.requested()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the client was never asked")
		}
		time.Sleep(time.Millisecond)
	}
	if got, err := h.ask(h.agent, "second", nil); err != nil || got != userapproval.OutcomeRejected {
		t.Fatalf("second request = %v (%v)", got, err)
	}
	if _, err := h.client.Request(context.Background(), protocol.MethodSessionWorkingDirectoryGet,
		map[string]any{"sessionId": "main"}); err != nil {
		t.Fatalf("concurrent client request: %v", err)
	}
	h.setAnswer("first", protocol.ApprovalAllowedOnce)
	close(gate)
	select {
	case got := <-pending:
		if got != userapproval.OutcomeAllowedOnce {
			t.Fatalf("pending outcome = %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pending approval never settled")
	}
}

// TestApprovalSettlesAPendingRequest is DSH's `settles a pending approval on %s
// and ignores a late grant`.
func TestApprovalSettlesAPendingRequest(t *testing.T) {
	for _, action := range []string{"cancel", "shutdown", "disconnect"} {
		t.Run(action, func(t *testing.T) {
			enabled := true
			h := newApprovalHarness(t, &enabled, false)
			gate := h.gateAnswer("bash")
			signal, cancel := context.WithCancel(context.Background())
			defer cancel()
			pending := make(chan userapproval.ApprovalOutcome, 1)
			pendingErr := make(chan error, 1)
			go func() {
				outcome, err := h.ask(h.agent, "bash", signal)
				pendingErr <- err
				pending <- outcome
			}()
			deadline := time.Now().Add(5 * time.Second)
			for len(h.requested()) == 0 {
				if time.Now().After(deadline) {
					t.Fatal("the client was never asked")
				}
				time.Sleep(time.Millisecond)
			}
			switch action {
			case "cancel":
				cancel()
			case "shutdown":
				if err := h.server.Shutdown(); err != nil {
					t.Fatalf("shutdown: %v", err)
				}
			case "disconnect":
				h.serverWire.Close()
			}
			var expected userapproval.ApprovalOutcome
			if action == "cancel" {
				expected = userapproval.OutcomeCancelled
			} else {
				expected = userapproval.OutcomeUnavailable
			}
			select {
			case got := <-pending:
				err := <-pendingErr
				if action == "shutdown" {
					// Go's Session is store-owned: once the server disposed it,
					// the approval service cannot append its audit pair, so the
					// verdict surfaces as that refusal instead of the outcome.
					// DSH's Session stays appendable and reports `unavailable`.
					if got != expected && (err == nil || !strings.Contains(err.Error(), "cannot append outside a SessionStore")) {
						t.Fatalf("outcome = %q (%v), want %q or the disposal refusal", got, err, expected)
					}
					return
				}
				if got != expected {
					t.Fatalf("outcome = %q (%v), want %q", got, err, expected)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the pending approval never settled")
			}
			// The late grant is written back by the client and ignored.
			h.setAnswer("bash", protocol.ApprovalAllowedOnce)
			close(gate)
			deadline = time.Now().Add(5 * time.Second)
			for {
				late := false
				for _, line := range h.recorded.frames() {
					if strings.Contains(line, `"result"`) && strings.Contains(line, "allowed-once") {
						late = true
					}
				}
				if late {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the late grant was never written back")
				}
				time.Sleep(time.Millisecond)
			}
			decided := h.decidedOutcomes(h.agent.Session())
			if action != "shutdown" {
				if len(decided) != 1 || decided[0] != string(expected) {
					t.Fatalf("audited outcomes = %v, want [%s]", decided, expected)
				}
			} else if len(decided) > 1 || (len(decided) == 1 && decided[0] != string(expected)) {
				// Go's store-owned Session refuses appends once the server
				// disposed it, so the deciding tail may be absent; when it is
				// present it still reports the settled outcome.
				t.Fatalf("audited outcomes = %v, want at most [%s]", decided, expected)
			}
		})
	}
}

// TestApprovalDoesNotClaimAnUnrelatedLiveAgent is DSH's `does not claim an
// unrelated live Agent (subagents=%v, SDK lineage=%v)`.
func TestApprovalDoesNotClaimAnUnrelatedLiveAgent(t *testing.T) {
	for _, withSubagents := range []bool{false, true} {
		for _, hasLineage := range []bool{false, true} {
			name := "subagents=" + boolLabel(withSubagents) + "/lineage=" + boolLabel(hasLineage)
			t.Run(name, func(t *testing.T) {
				enabled := true
				h := newApprovalHarness(t, &enabled, withSubagents)
				registry, _ := cordis.Get(h.ctx, coreagent.Key)
				meta := &coreagent.CreateAgentMeta{Cwd: h.workspace}
				if hasLineage {
					meta.ParentSession = h.agent.Session().ID()
					meta.Origin = session.OriginSubagent
				}
				foreign, err := registry.Create(h.ctx, coreagent.CreateAgentOptions{
					SessionID: "foreign", Meta: meta,
				})
				if err != nil {
					t.Fatalf("create foreign agent: %v", err)
				}
				t.Cleanup(func() { _ = foreign.Dispose() })
				if _, err := foreign.Agent.Session().Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
					t.Fatalf("append turn/start: %v", err)
				}
				h.setAnswer("bash", protocol.ApprovalAllowedOnce)
				fallback := 0
				disposer, err := userapproval.OnRequest(h.ctx, func(_ context.Context, _ userapproval.ApprovalRequestEvent,
					_ func() (userapproval.ApprovalOutcome, error)) (userapproval.ApprovalOutcome, error) {
					fallback++
					return userapproval.OutcomeRejected, nil
				})
				if err != nil {
					t.Fatal(err)
				}
				defer disposer.Dispose()
				got, err := h.ask(foreign.Agent, "bash", nil)
				if err != nil || got != userapproval.OutcomeRejected {
					t.Fatalf("request = %q (%v), want rejected", got, err)
				}
				if len(h.requested()) != 0 {
					t.Fatal("the SDK client answered for an unrelated Agent")
				}
				if fallback != 1 {
					t.Fatalf("fallback calls = %d", fallback)
				}
			})
		}
	}
}

// TestApprovalServesRuntimeDescendants is DSH's `serves runtime descendants
// with SDK session lineage: %s and preserves never policy`. DSH's fixture
// pre-binds idle Activations through `manager-internals.ts`; this port keeps a
// real local child running across the assertions instead, which is the same
// resident-runtime state without a private manager export.
func TestApprovalServesRuntimeDescendants(t *testing.T) {
	enabled := true
	h := newApprovalHarness(t, &enabled, true)
	subagents, _ := cordis.Get(h.ctx, subagent.Key)
	if _, err := subagents.RegisterProvider(localTestProvider{name: "local-test"}); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once
	var childID session.SessionID
	if _, err := coreagent.OnPreStep(h.ctx, func(_ context.Context, payload coreagent.PreStepPayload,
		next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		if payload.Agent.Session().Header().ParentSession != h.agent.Session().ID() {
			return next()
		}
		enteredOnce.Do(func() { close(entered) })
		<-release
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	activation, err := subagents.StartActivation(subagent.ActivationSpec{
		Provider: "local-test", Label: "child", Delivery: subagent.DeliveryCaller,
		Signal: context.Background(), Parent: h.agent,
		Prompt: []llm.ContentBlock{llm.TextBlock("work")},
	})
	if err != nil {
		t.Fatalf("start activation: %v", err)
	}
	childID = activation.ChildID
	t.Cleanup(func() {
		closeOnce(release)
		_ = activation.Dispose()
	})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the child never reached its pre-step")
	}
	registry, _ := cordis.Get(h.ctx, coreagent.Key)
	child, live := registry.Get(childID)
	if !live {
		t.Fatal("the child agent is not live")
	}
	// A real delegation seeds the child `never` (the delegation boundary in
	// subagent/child_agent.go); restore `ask` as DSH's pre-bound fixture has it.
	if err := h.approval().SetPolicy(child, userapproval.PolicyAsk); err != nil {
		t.Fatalf("restore ask policy: %v", err)
	}
	h.setAnswer("bash", protocol.ApprovalAllowedOnce)
	if got, err := h.ask(child, "bash", nil); err != nil || got != userapproval.OutcomeAllowedOnce {
		t.Fatalf("child request = %q (%v)", got, err)
	}
	asked := h.requested()
	if len(asked) != 1 || asked[0].SessionID != string(childID) || asked[0].ToolName != "bash" {
		t.Fatalf("approval/request params = %+v", asked)
	}
	if err := h.approval().SetPolicy(child, userapproval.PolicyNever); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	if got, err := h.ask(child, "bash", nil); err != nil || got != userapproval.OutcomeRejected {
		t.Fatalf("never-policy request = %q (%v)", got, err)
	}
	if len(h.requested()) != 1 {
		t.Fatalf("the client was asked again: %+v", h.requested())
	}
}

// TestApprovalRoutesFromAManagedDescendantAfterItsCreatorLeaves is DSH's
// `routes approval from a managed descendant after its creator leaves`.
func TestApprovalRoutesFromAManagedDescendantAfterItsCreatorLeaves(t *testing.T) {
	enabled := true
	h := newApprovalHarness(t, &enabled, true)
	subagents, _ := cordis.Get(h.ctx, subagent.Key)
	if _, err := subagents.RegisterProvider(localTestProvider{name: "local-test"}); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	type gate struct {
		entered chan struct{}
		release chan struct{}
	}
	gates := map[coreagent.Agent]*gate{}
	var gatesMu sync.Mutex
	if _, err := coreagent.OnCreated(h.ctx, func(_ context.Context, payload coreagent.CreatedPayload) error {
		gatesMu.Lock()
		gates[payload.Agent] = &gate{entered: make(chan struct{}), release: make(chan struct{})}
		gatesMu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnPreStep(h.ctx, func(_ context.Context, payload coreagent.PreStepPayload,
		next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		gatesMu.Lock()
		current := gates[payload.Agent]
		gatesMu.Unlock()
		if current != nil {
			closeOnce(current.entered)
			<-current.release
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	registry, _ := cordis.Get(h.ctx, coreagent.Key)
	start := func(parent coreagent.Agent) *subagent.Activation {
		t.Helper()
		activation, err := subagents.StartActivation(subagent.ActivationSpec{
			Provider: "local-test", Label: "approval child", Delivery: subagent.DeliveryCaller,
			Signal: context.Background(), Parent: parent,
			Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		})
		if err != nil {
			t.Fatalf("start activation: %v", err)
		}
		return activation
	}
	var children []*subagent.Activation
	defer func() {
		gatesMu.Lock()
		for _, current := range gates {
			closeIfOpen(current.release)
		}
		gatesMu.Unlock()
		for _, activation := range children {
			_ = activation.Dispose()
		}
	}()
	childActivation := start(h.agent)
	children = append(children, childActivation)
	child, _ := registry.Get(childActivation.ChildID)
	gatesMu.Lock()
	childGate := gates[child]
	gatesMu.Unlock()
	select {
	case <-childGate.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the child never reached its pre-step")
	}
	grandchildActivation := start(child)
	children = append(children, grandchildActivation)
	grandchild, _ := registry.Get(grandchildActivation.ChildID)
	gatesMu.Lock()
	grandchildGate := gates[grandchild]
	gatesMu.Unlock()
	select {
	case <-grandchildGate.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the grandchild never reached its pre-step")
	}
	closeOnce(childGate.release)
	if _, err := childActivation.Result.Wait(context.Background()); err != nil {
		t.Fatalf("child result: %v", err)
	}
	if live, ok := registry.Get(childActivation.ChildID); ok && live != nil {
		t.Fatal("the creator stayed live after its result")
	}
	if err := h.approval().SetPolicy(grandchild, userapproval.PolicyAsk); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	h.setAnswer("bash", protocol.ApprovalAllowedOnce)
	if got, err := h.ask(grandchild, "bash", nil); err != nil || got != userapproval.OutcomeAllowedOnce {
		t.Fatalf("grandchild request = %q (%v)", got, err)
	}
	asked := h.requested()
	if len(asked) != 1 || asked[0].SessionID != string(grandchildActivation.ChildID) || asked[0].ToolName != "bash" {
		t.Fatalf("approval/request params = %+v", asked)
	}
}

// TestApprovalDoesNotClaimAnotherOwnersChild is DSH's `does not claim another
// runtime owner's child despite SDK session lineage`.
func TestApprovalDoesNotClaimAnotherOwnersChild(t *testing.T) {
	enabled := true
	h := newApprovalHarness(t, &enabled, true)
	subagents, _ := cordis.Get(h.ctx, subagent.Key)
	if _, err := subagents.RegisterProvider(localTestProvider{name: "local-test"}); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	registry, _ := cordis.Get(h.ctx, coreagent.Key)
	owner, err := registry.Create(h.ctx, coreagent.CreateAgentOptions{
		SessionID:    "foreign-owner",
		AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	t.Cleanup(func() { _ = owner.Dispose() })
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once
	if _, err := coreagent.OnPreStep(h.ctx, func(_ context.Context, payload coreagent.PreStepPayload,
		next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		if payload.Agent.Session().Header().ParentSession == owner.Agent.Session().ID() {
			enteredOnce.Do(func() { close(entered) })
			<-release
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	activation, err := subagents.StartActivation(subagent.ActivationSpec{
		Provider: "local-test", Label: "foreign child", Delivery: subagent.DeliveryCaller,
		Signal: context.Background(), Parent: owner.Agent,
		Prompt: []llm.ContentBlock{llm.TextBlock("work")},
	})
	if err != nil {
		t.Fatalf("start activation: %v", err)
	}
	t.Cleanup(func() {
		closeOnce(release)
		_ = activation.Dispose()
	})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the foreign child never reached its pre-step")
	}
	child, _ := registry.Get(activation.ChildID)
	h.setAnswer("bash", protocol.ApprovalAllowedOnce)
	disposer, err := userapproval.OnRequest(h.ctx, func(_ context.Context, _ userapproval.ApprovalRequestEvent,
		_ func() (userapproval.ApprovalOutcome, error)) (userapproval.ApprovalOutcome, error) {
		return userapproval.OutcomeRejected, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer disposer.Dispose()
	if got, err := h.ask(child, "bash", nil); err != nil || got != userapproval.OutcomeRejected {
		t.Fatalf("request = %q (%v), want rejected", got, err)
	}
	if len(h.requested()) != 0 {
		t.Fatal("the SDK client answered for another owner's child")
	}
}

// TestApprovalDelegatesAnUnauthorizedOwnershipLookup is DSH's `delegates
// approval for an unauthorized ownership lookup by error fields: %s`.
func TestApprovalDelegatesAnUnauthorizedOwnershipLookup(t *testing.T) {
	// DSH also covers a duck-typed `{name: 'SubagentError', code: 'UNAUTHORIZED'}`
	// object; Go recognizes the typed *SubagentError only, so that shape has no
	// representable counterpart here (see PARITY.md).
	for _, testCase := range []struct {
		name string
		err  error
	}{
		{"SubagentError", subagent.NewSubagentError("not a managed subagent", subagent.CodeUnauthorized, nil)},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			enabled := true
			h := newApprovalHarness(t, &enabled, true)
			registry, _ := cordis.Get(h.ctx, coreagent.Key)
			foreign, err := registry.Create(h.ctx, coreagent.CreateAgentOptions{SessionID: "foreign"})
			if err != nil {
				t.Fatalf("create foreign agent: %v", err)
			}
			t.Cleanup(func() { _ = foreign.Dispose() })
			if _, err := foreign.Agent.Session().Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
				t.Fatalf("append turn/start: %v", err)
			}
			h.server.rootOfHook = func(*subagent.Runtime, coreagent.Agent) (coreagent.Agent, error) {
				return nil, testCase.err
			}
			h.setAnswer("bash", protocol.ApprovalAllowedOnce)
			fallback := 0
			disposer, err := userapproval.OnRequest(h.ctx, func(_ context.Context, _ userapproval.ApprovalRequestEvent,
				_ func() (userapproval.ApprovalOutcome, error)) (userapproval.ApprovalOutcome, error) {
				fallback++
				return userapproval.OutcomeRejected, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer disposer.Dispose()
			if got, err := h.ask(foreign.Agent, "bash", nil); err != nil || got != userapproval.OutcomeRejected {
				t.Fatalf("request = %q (%v), want rejected", got, err)
			}
			if fallback != 1 {
				t.Fatalf("fallback calls = %d", fallback)
			}
			if len(h.requested()) != 0 {
				t.Fatal("the SDK client answered an unauthorized lookup")
			}
		})
	}
}

// TestApprovalDoesNotPassAFailedOwnershipLookup is DSH's `does not pass a
// failed ownership lookup to another approval answerer: %s`.
func TestApprovalDoesNotPassAFailedOwnershipLookup(t *testing.T) {
	// DSH throws values (null, 'text', plain objects) as well as Errors; Go's
	// seam reports a failure as an error, so the value-shaped throws collapse
	// into the generic case (see PARITY.md).
	testCases := []struct {
		name string
		err  error
	}{
		{"generic", errors.New("root lookup failed")},
		{"subagent", subagent.NewSubagentError("root lookup failed", "NOT_RESUMABLE", nil)},
		{"other-code", subagent.NewSubagentError("root lookup failed", subagent.CodeUnsupportedCapability, nil)},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			enabled := true
			h := newApprovalHarness(t, &enabled, true)
			registry, _ := cordis.Get(h.ctx, coreagent.Key)
			foreign, err := registry.Create(h.ctx, coreagent.CreateAgentOptions{SessionID: "foreign"})
			if err != nil {
				t.Fatalf("create foreign agent: %v", err)
			}
			t.Cleanup(func() { _ = foreign.Dispose() })
			if _, err := foreign.Agent.Session().Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
				t.Fatalf("append turn/start: %v", err)
			}
			h.server.rootOfHook = func(*subagent.Runtime, coreagent.Agent) (coreagent.Agent, error) {
				return nil, testCase.err
			}
			fallback := 0
			disposer, err := userapproval.OnRequest(h.ctx, func(_ context.Context, _ userapproval.ApprovalRequestEvent,
				_ func() (userapproval.ApprovalOutcome, error)) (userapproval.ApprovalOutcome, error) {
				fallback++
				return userapproval.OutcomeRejected, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer disposer.Dispose()
			got, err := h.ask(foreign.Agent, "bash", nil)
			if err != nil || got != userapproval.OutcomeUnavailable {
				t.Fatalf("request = %q (%v), want unavailable", got, err)
			}
			if fallback != 0 {
				t.Fatalf("fallback calls = %d", fallback)
			}
		})
	}
}

// TestApprovalDoesNotClaimADisposedReplacedAgent is DSH's `does not claim a
// disposed Agent when an owned replacement reuses its id`. Dispatch happens at
// the answerer seam (`agent.Waterfall`), where disposal has already closed the
// old Agent's turn.
func TestApprovalDoesNotClaimADisposedReplacedAgent(t *testing.T) {
	enabled := true
	h := newApprovalHarness(t, &enabled, true)
	registry, _ := cordis.Get(h.ctx, coreagent.Key)
	old, err := registry.Create(h.ctx, coreagent.CreateAgentOptions{
		SessionID: "reused", Meta: &coreagent.CreateAgentMeta{Cwd: h.workspace},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := old.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	replacement, err := registry.Create(h.ctx, coreagent.CreateAgentOptions{
		SessionID: "reused", Meta: &coreagent.CreateAgentMeta{Cwd: h.workspace},
	})
	if err != nil {
		t.Fatalf("create replacement: %v", err)
	}
	t.Cleanup(func() { _ = replacement.Dispose() })
	h.setAnswer("bash", protocol.ApprovalAllowedOnce)
	dispatcher := coreagent.AgentEvents(h.ctx, old.Agent, nil)
	got, err := coreagent.Waterfall(dispatcher, context.Background(), userapproval.EventRequest,
		userapproval.ApprovalRequestEvent{Agent: old.Agent, ToolName: "bash"},
		func(context.Context) (userapproval.ApprovalOutcome, error) {
			return userapproval.OutcomeRejected, nil
		})
	if err != nil || got != userapproval.OutcomeRejected {
		t.Fatalf("waterfall = %q (%v), want rejected", got, err)
	}
	if len(h.requested()) != 0 {
		t.Fatal("the SDK client answered for a disposed Agent")
	}
}

// TestApprovalRejectsAnInvalidWireCapabilityFlag is DSH's `rejects an invalid
// wire capability flag`.
func TestApprovalRejectsAnInvalidWireCapabilityFlag(t *testing.T) {
	enabled := true
	h := newApprovalHarness(t, &enabled, false)
	_, err := h.client.Request(context.Background(), protocol.MethodInitialize, map[string]any{
		"cwd": h.workspace, "provider": "mock", "model": "mock", "approvalRequests": "true",
	})
	if err == nil || !strings.Contains(err.Error(), "approvalRequests must be a boolean") {
		t.Fatalf("initialize error = %v", err)
	}
}

// boolLabel renders a boolean for subtest names.
func boolLabel(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

// closeOnce closes a channel unless it is already closed.
func closeOnce(ch chan struct{}) {
	select {
	case <-ch:
	default:
		close(ch)
	}
}

// ensure the json import stays meaningful for the recorder.
var _ = json.Valid
