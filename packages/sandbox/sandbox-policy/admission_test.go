// Port of DSH packages/sandbox/sandbox-policy/tests/admission.spec.ts.
//
// Actual request admission follows directory and permission changes made after
// assembly: the case runs the real loop twice per optional flag, changing the
// working directory, the sandbox mode and the approval policy either in
// `agent/pre-step` or inside the adapter's `prepareCall`.
//
// Go has no `Object.isFrozen`, so the DSH assertion that the request messages
// are frozen is not expressible; the substantive half — that the streamed
// request carries exactly the session's derived messages — is asserted instead.

package sandboxpolicy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	approval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

// runtimeContextText joins the runtime-context snapshot messages of one request
// (DSH's `snapshots.flatMap(...).join(”)`).
func runtimeContextText(request *llm.GenerateOptions) (string, int) {
	parts := []string{}
	count := 0
	for _, message := range request.Messages {
		if message.Role != llm.RoleUser || message.Source.Kind != "runtime-context" {
			continue
		}
		count++
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				parts = append(parts, block.Text)
			}
		}
	}
	return strings.Join(parts, ""), count
}

// jsonString renders a path the way DSH's JSON.stringify does.
func jsonString(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// TestAdmitsTheCurrentDirectoryAndPermissionsAfterAssembly is DSH's
// `describe.each(['pre-step', 'prepareCall'])` × `it.each([false, true])(
// 'admits current directory and permissions with optional context=%s')`.
func TestAdmitsTheCurrentDirectoryAndPermissionsAfterAssembly(t *testing.T) {
	for _, phase := range []string{"pre-step", "prepareCall"} {
		for _, optional := range []bool{false, true} {
			t.Run(phase+"-optional-"+boolLabel(optional), func(t *testing.T) {
				// DSH: realpath(mkdtemp(tmpdir())) — on macOS the temp dir sits
				// behind the /var → /private/var symlink.
				root, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				selected := filepath.Join(root, "selected")
				if err := mkdirAll(selected); err != nil {
					t.Fatal(err)
				}

				ctx := cordis.Root()
				t.Cleanup(func() { _ = ctx.DisposeAll() })
				// DSH's `mountAgentLoopTestDependencies({ workingDirectory: true,
				// systemPrompt: {...} })`, mounted here directly: this package is
				// imported by tool-registry-ptc, so the shared testkit (which
				// imports that package) would be an import cycle.
				for _, entry := range []struct {
					plugin cordis.Plugin
					config cordis.Value
				}{
					{llm.Plugin{}, nil},
					{session.Plugin{}, nil},
					{sessionprojection.Plugin{}, nil},
					{&systemprompt.Plugin{}, map[string]any{
						"includeRuntimeContext":  optional,
						"includeHarnessIdentity": false,
					}},
					{fslocal.Plugin{}, nil},
					{&workingdirectory.Plugin{}, nil},
					{&tools.Plugin{}, nil},
					{toolregistrynative.Plugin{}, nil},
					{&coreagent.Plugin{}, nil},
				} {
					must(t, ctx, entry.plugin, entry.config)
				}
				must(t, ctx, &Plugin{}, map[string]any{"mode": "read-only", "workspaceRoot": root})
				must(t, ctx, &approval.Plugin{}, map[string]any{"policy": "never"})

				adapter := newScriptedAdapter("first reply", "notice received")
				runtime, _ := cordis.Get(ctx, llm.Key)
				if _, err := runtime.RegisterAdapter(ctx, []string{"mock"}, adapter); err != nil {
					t.Fatal(err)
				}
				must(t, ctx, &agentloop.Plugin{}, map[string]any{"agents": []any{}})
				loop, _ := cordis.Get(ctx, agentloop.Key)
				if loop == nil {
					t.Fatal("agentLoop service missing")
				}
				agent, err := loop.Create(session.SessionID("directory-admission-"+phase+"-"+boolLabel(optional)),
					&coreagent.AgentOptions{Provider: "mock", Model: "mock"},
					&session.SessionHeaderMeta{Cwd: root})
				if err != nil {
					t.Fatal(err)
				}

				directories, _ := cordis.Get(ctx, workingdirectory.Key)
				policy, _ := cordis.Get(ctx, Key)
				approvals, _ := cordis.Get(ctx, approval.Key)
				changed := false
				change := func() error {
					if changed {
						return nil
					}
					changed = true
					if _, err := directories.Set(context.Background(), agent, selected); err != nil {
						return err
					}
					if err := SetSandboxMode(agent.Session(), sandbox.ModeDangerFullAccess); err != nil {
						return err
					}
					return approvals.SetPolicy(agent, approval.PolicyAsk)
				}
				if phase == "pre-step" {
					if _, err := coreagent.OnPreStep(ctx, func(c context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
						if err := change(); err != nil {
							return coreagent.PreStepDecision{}, err
						}
						return next()
					}); err != nil {
						t.Fatal(err)
					}
				} else {
					adapter.BeforePrepare = func() { _ = change() }
				}

				checked := 0
				if _, err := ctx.OnWaterfall(llm.EventStream, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
					if len(args) > 0 {
						if request, ok := args[0].(*llm.GenerateOptions); ok {
							derived, err := agent.Session().DeriveMessages()
							if err != nil {
								t.Errorf("derive messages: %v", err)
								return next.Next()
							}
							left, err := json.Marshal(request.Messages)
							if err != nil {
								t.Errorf("marshal request: %v", err)
								return next.Next()
							}
							right, err := json.Marshal(derived)
							if err != nil {
								t.Errorf("marshal derived: %v", err)
								return next.Next()
							}
							if string(left) != string(right) {
								t.Errorf("streamed request messages differ from the derived messages:\n%s\n%s", left, right)
							}
							checked++
						}
					}
					return next.Next()
				}); err != nil {
					t.Fatal(err)
				}

				if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Read the active project.")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
					t.Fatal(err)
				}
				waitCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				if err := agent.WhenIdle(waitCtx); err != nil {
					t.Fatalf("agent did not become idle: %v", err)
				}
				if checked == 0 {
					t.Fatal("the llm/stream listener never saw a request")
				}

				requests := adapter.Requests()
				if len(requests) == 0 {
					t.Fatal("no request")
				}
				body, snapshots := runtimeContextText(requests[0])
				if snapshots != 1 {
					t.Fatalf("runtime-context snapshots = %d", snapshots)
				}
				if !strings.Contains(body, "Current working directory: "+jsonString(selected)+".") {
					t.Fatalf("body lacks the selected directory: %q", body)
				}
				if strings.Contains(body, "Current working directory: "+jsonString(root)+".") {
					t.Fatalf("body still names the original directory: %q", body)
				}
				hasPolicy := strings.Contains(body, "Current DSH file policy: danger-full-access")
				hasApproval := strings.Contains(body, "Approval prompts are enabled in this session")
				if hasPolicy != optional || hasApproval != optional {
					t.Fatalf("optional=%v: policy=%v approval=%v (%q)", optional, hasPolicy, hasApproval, body)
				}
				if strings.Contains(body, "Current DSH file policy: read-only") || strings.Contains(body, "Approval prompts are disabled") {
					t.Fatalf("body kept the stale policy: %q", body)
				}
				if got := directories.Get(agent.Session()); got != selected {
					t.Fatalf("working directory = %q", got)
				}
				if got := agent.Session().Header().Cwd; got != root {
					t.Fatalf("session header cwd = %q", got)
				}
				userMessages := 0
				for _, event := range agent.Session().SnapshotEvents(0, -1) {
					if event.Type != session.EventUserMessage {
						continue
					}
					message, err := session.DecodeData[llm.Message](event)
					if err != nil {
						t.Fatal(err)
					}
					if message.Source.Kind == llm.SourceUser {
						userMessages++
					}
				}
				if userMessages != 1 {
					t.Fatalf("user messages = %d", userMessages)
				}
				ends := []session.SessionEvent{}
				for _, event := range agent.Session().SnapshotEvents(0, -1) {
					if event.Type == session.EventTurnEnd {
						ends = append(ends, event)
					}
				}
				if len(ends) == 0 {
					t.Fatal("no turn/end")
				}
				end, err := session.DecodeData[session.TurnEndData](ends[len(ends)-1])
				if err != nil {
					t.Fatal(err)
				}
				if end.Reason.Kind != "completed" {
					t.Fatalf("turn end = %+v", end.Reason)
				}
				_ = policy
			})
		}
	}
}

// boolLabel renders a boolean as a test-name suffix.
func boolLabel(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

// scriptedAdapter replies one scripted text per model call and records every
// request; BeforePrepare fires inside PrepareCall (DSH spies on
// `adapter.prepareCall` for the same window).
type scriptedAdapter struct {
	script        []string
	requests      []*llm.GenerateOptions
	BeforePrepare func()
}

// newScriptedAdapter replies the given texts in order.
func newScriptedAdapter(texts ...string) *scriptedAdapter {
	return &scriptedAdapter{script: append([]string{}, texts...)}
}

// RequestCount reports how many model calls were served.
func (a *scriptedAdapter) RequestCount() int { return len(a.requests) }

// Requests returns the recorded requests.
func (a *scriptedAdapter) Requests() []*llm.GenerateOptions { return a.requests }

// Stream implements llm.LlmAdapter.
func (a *scriptedAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		a.requests = append(a.requests, options)
		if len(a.script) == 0 {
			yield(llm.StreamChunk{}, context.Canceled)
			return
		}
		text := a.script[0]
		a.script = a.script[1:]
		chunks := []llm.StreamChunk{
			llm.BlockStartChunk(0, llm.BlockText),
			llm.TextDeltaChunk(0, text),
			llm.BlockEndChunk(0, llm.TextBlock(text)),
			llm.UsageChunk(llm.TokenUsage{InputTokens: 10, OutputTokens: len([]rune(text))}),
			llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
		}
		for _, chunk := range chunks {
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

// PrepareCall implements llm.CallPreparerAdapter so the test can change state
// after assembly and before dispatch.
func (a *scriptedAdapter) PrepareCall(signal context.Context, provider, model string) (llm.PreparedAdapterCall, error) {
	if a.BeforePrepare != nil {
		a.BeforePrepare()
	}
	// The default prepared call, inlined: llm.AdapterPrepareCall would call
	// this method again (the adapter is a CallPreparerAdapter itself).
	info, err := llm.AdapterResolveModel(a, signal, provider, model)
	if err != nil {
		return llm.PreparedAdapterCall{}, err
	}
	return llm.PreparedAdapterCall{Model: info, Stream: a.Stream}, nil
}

// ResolveModel implements llm.ModelResolverAdapter.
func (a *scriptedAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model}}, nil
}

// mkdirAll creates a directory and its parents.
func mkdirAll(path string) error { return os.MkdirAll(path, 0o755) }
