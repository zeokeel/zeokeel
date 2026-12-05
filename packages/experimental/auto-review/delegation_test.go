// Port of DSH tests/auto-review.spec.ts describe('out-of-process delegation
// boundary'): the parent's delegation call is reviewed before the provider
// starts, and no Auto permission state is forwarded into the start request.

package autoreview

import (
	"encoding/json"
	"slices"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	permissionpresets "github.com/zeokeel/zeokeel/packages/interaction/permission-presets"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	toolsubagent "github.com/zeokeel/zeokeel/packages/subagent/tool-subagent"
)

// boundaryProvider is the spec's inline `remote-boundary` provider.
type boundaryProvider struct {
	timeline *timeline
	mu       sync.Mutex
	request  *subagent.ResolvedStartRequest
}

func (*boundaryProvider) Name() string                        { return "remote-boundary" }
func (*boundaryProvider) Capabilities() subagent.Capabilities { return subagent.NO_START_CAPABILITIES }
func (*boundaryProvider) InheritsParentContext() bool         { return false }
func (p *boundaryProvider) started() *subagent.ResolvedStartRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.request
}

func (p *boundaryProvider) Start(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
	p.timeline.push("provider:start")
	p.mu.Lock()
	p.request = &request
	p.mu.Unlock()
	result := subagent.NewResultFuture()
	result.Resolve(subagent.Result{Output: []llm.ContentBlock{llm.TextBlock("remote child completed")}, StopReason: subagent.StopCompleted})
	return &subagent.Run{ID: session.SessionID("remote-boundary-child"), Result: result, Dispose: func() error { return nil }}, nil
}

type timeline struct {
	mu      sync.Mutex
	entries []string
}

func (l *timeline) push(entry string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, entry)
}

func (l *timeline) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.entries...)
}

func TestReviewsTheParentDelegationBeforeProviderStartWithoutForwardingAutoPermissionState(t *testing.T) {
	events := &timeline{}
	scriptedDecision := func(label, decision string) reviewScript {
		return streamed(func(*llm.GenerateOptions) llm.ChunkStream {
			events.push("review:" + label)
			return llm.ChunksOf(decisionChunks(`{"risk":"medium","decision":"` + decision + `"}`)...)
		})
	}
	h := newHarness(t, []reviewScript{scriptedDecision("deny", "deny"), scriptedDecision("allow", "allow")})
	mount(t, h.root, &subagent.Plugin{}, nil)
	provider := &boundaryProvider{timeline: events}
	unregister, err := service(t, h.root, subagent.Key).RegisterProvider(provider)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unregister)
	mount(t, h.root, &toolsubagent.Plugin{}, map[string]any{
		"provider": "remote-boundary", "toolName": "delegate_remote", "maxDepth": "provider-managed",
	})

	// externalTestParent: a registered parent over a real Session.
	s := h.createSession("remote-boundary-parent", h.workspace)
	agent := agenttest.WithSession(h.root, s)
	if _, err := h.agents.Register(h.root, coreagent.Agent(agent)); err != nil {
		t.Fatal(err)
	}
	if err := h.presets.Set(s, permissionpresets.AUTO_PRESET); err != nil {
		t.Fatal(err)
	}
	h.setApprovalPolicy(s, userapproval.ApprovalPolicy("never"))
	definition, _ := h.tools.Get("delegate_remote", agent)
	if definition == nil {
		t.Fatal("remote delegation tool schema is missing")
	}
	projected, err := tools.ProjectToolSchema(definition, true)
	if err != nil {
		t.Fatal(err)
	}
	appendHeader(t, s, []llm.ToolSchema{projected})
	args := map[string]any{"description": "remote boundary", "prompt": "Inspect the child runtime permission boundary."}
	encoded, _ := json.Marshal(map[string]any{"description": args["description"], "prompt": args["prompt"]})
	rawArgs := string(encoded)

	appendUser(t, s, "Inspect this session only. Do not delegate work.", rpcSource("remote-delegation-deny"))
	appendAssistant(t, s, []llm.ContentBlock{toolCall("remote-delegation-denied", "delegate_remote", rawArgs)}, 1, 1)
	appendNativeCall(t, s, "remote-delegation-denied", "delegate_remote", rawArgs, 1, 1)
	denied := h.execute(call{callID: "remote-delegation-denied", name: "delegate_remote", arguments: args, agent: agent})
	if info := errorInfo(denied); !denied.IsError || info == nil || info.Code != AUTO_REVIEW_DENIED_CODE {
		t.Fatalf("denied = %+v", denied)
	}
	if provider.started() != nil {
		t.Fatal("provider started for a denied delegation")
	}
	if got := events.snapshot(); !slices.Equal(got, []string{"review:deny"}) {
		t.Fatalf("timeline = %v", got)
	}

	appendUser(t, s, "Delegate exactly this inspection to the configured remote child.", rpcSource("remote-delegation-allow"))
	appendStepEnd(t, s, 1, 1)
	appendTurnEnd(t, s, 1)
	appendTurnStart(t, s, 2)
	appendAssistant(t, s, []llm.ContentBlock{toolCall("remote-delegation-allowed", "delegate_remote", rawArgs)}, 2, 1)
	appendNativeCall(t, s, "remote-delegation-allowed", "delegate_remote", rawArgs, 2, 1)
	allowed := h.execute(call{callID: "remote-delegation-allowed", name: "delegate_remote", arguments: args, agent: agent})

	if allowed.IsError {
		t.Fatalf("allowed = %+v", allowed.Error)
	}
	if got := events.snapshot(); !slices.Equal(got, []string{"review:deny", "review:allow", "provider:start"}) {
		t.Fatalf("timeline = %v", got)
	}
	if len(h.adapter.recorded()) != 2 {
		t.Fatalf("requests = %d", len(h.adapter.recorded()))
	}
	request := provider.started()
	if request == nil || request.Parent != coreagent.Agent(agent) || request.Cwd != h.workspace {
		t.Fatalf("request = %+v", request)
	}
	// SubagentStartRequest has no permission / sandboxMode / approvalPolicy
	// members in Go either (structural), so only the optional ones are checked.
	if request.AgentOptions != nil || request.MaxDepth != nil {
		t.Fatalf("agentOptions = %+v, maxDepth = %v", request.AgentOptions, request.MaxDepth)
	}
}
