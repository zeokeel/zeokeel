// Port of DSH packages/sdk/server/tests/resume.spec.ts: session/resume
// restores a persisted Session, applies the initialized route, repairs an
// interrupted final turn, and cooperates with reminder restorations.
//
// The spec's `vi.spyOn` calls on live internals are replaced by the Go-only
// test seams on Server (snapshotOpenHook / resumeAgentHook); see PARITY.md.

package sdkserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/goal/goal"
	goalrounddriver "github.com/zeokeel/zeokeel/packages/goal/goal-round-driver"
	"github.com/zeokeel/zeokeel/packages/interaction/permission-presets"
	"github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/packages/schedule/schedule"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// resumeRuntime is one SDK runtime for the resume spec: the shared
// dependencies, the optional JSONL persistence owner, the production loop, the
// scripted model, and a recording transport.
type resumeRuntime struct {
	ctx       cordis.Context
	server    *Server
	adapter   *agentlooptestkit.MockAdapter
	transport *recordingTransport
}

// resumeBench boots DSH's `runtime(root, persistence, reasoning)`.
func resumeBench(t *testing.T, storage string, persist bool,
	reasoning *llm.LlmModelReasoningInfo, entries ...agentlooptestkit.ScriptEntry) *resumeRuntime {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	if persist {
		if _, err := root.Plugin(&sessionpersistencejsonl.Plugin{}, map[string]any{
			"root": storage, "compression": "none",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	adapter := agentlooptestkit.NewMockAdapter(entries...)
	adapter.Reasoning = reasoning
	runtime, ok := cordis.Get(root, llm.Key)
	if !ok || runtime == nil {
		t.Fatal("the llm service is missing")
	}
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	transport := newRecordingTransport()
	server, err := NewServer(root, transport, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Shutdown() })
	return &resumeRuntime{ctx: root, server: server, adapter: adapter, transport: transport}
}

// initialize runs `server.initialize({cwd: storage, provider: 'mock', model: 'mock'})`.
func (r *resumeRuntime) initialize(t *testing.T, storage string) {
	t.Helper()
	if _, err := r.server.Initialize(protocol.InitializeParams{CWD: storage, Provider: "mock", Model: "mock"}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
}

// unusedShell is DSH's `UnusedShell`: a shell executor that only reports the
// policy default and refuses to resolve or execute anything.
type unusedShell struct{ ctx cordis.Context }

// SandboxMode implements shell.ShellExecutor.
func (u unusedShell) SandboxMode() sandbox.SandboxMode {
	policy, ok := cordis.Get(u.ctx, sandboxpolicy.Key)
	if !ok || policy == nil {
		return sandbox.ModeReadOnly
	}
	return policy.DefaultMode
}

// Resolve implements shell.ShellExecutor.
func (unusedShell) Resolve(shell.ShellExecRequest) (shell.ShellExecSpec, error) {
	panic("Unexpected shell resolution")
}

// Execute implements shell.ShellExecutor.
func (unusedShell) Execute(shell.ShellExecSpec) (shell.ShellExecution, error) {
	panic("Unexpected shell execution")
}

// withPermissions mounts DSH's `withPermissions`: sandbox policy, the unused
// shell, the never-approval service, and the permission presets.
func (r *resumeRuntime) withPermissions(t *testing.T, storage string) *resumeRuntime {
	t.Helper()
	policyFiber, err := r.ctx.Plugin(&sandboxpolicy.Plugin{}, map[string]any{
		"mode": string(sandbox.ModeDangerFullAccess), "workspaceRoot": storage,
	})
	if err != nil || policyFiber.State() != cordis.Active {
		t.Fatalf("sandbox-policy: %v", err)
	}
	if _, err := r.ctx.Provide(shell.Key, shell.ShellExecutor(unusedShell{ctx: r.ctx})); err != nil {
		t.Fatal(err)
	}
	approvalFiber, err := r.ctx.Plugin(&userapproval.Plugin{}, map[string]any{"policy": "never"})
	if err != nil || approvalFiber.State() != cordis.Active {
		t.Fatalf("user-approval: %v", err)
	}
	presetsFiber, err := r.ctx.Plugin(&permissionpresets.Plugin{}, nil)
	if err != nil || presetsFiber.State() != cordis.Active {
		t.Fatalf("permission-presets: %v", err)
	}
	return r
}

// agentOf returns the live Agent of one SDK session.
func (r *resumeRuntime) agentOf(t *testing.T, sessionID string) coreagent.Agent {
	t.Helper()
	registry, ok := cordis.Get(r.ctx, coreagent.Key)
	if !ok || registry == nil {
		t.Fatal("the agents service is missing")
	}
	agent, live := registry.Get(session.SessionID(sessionID))
	if !live {
		t.Fatalf("no live agent for %q", sessionID)
	}
	return agent
}

// promptAndWait runs one prompt to quiescence.
func (r *resumeRuntime) promptAndWait(t *testing.T, sessionID, text string) protocol.SessionPromptResult {
	t.Helper()
	receipt, err := r.server.Prompt(protocol.SessionPromptParams{
		SessionID:     sessionID,
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock(text))},
	})
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if err := r.server.Wait(protocol.SessionWaitParams{SessionID: sessionID}); err != nil {
		t.Fatalf("wait: %v", err)
	}
	return receipt
}

// TestResumeAppliesPersistedOrExplicitPermissions is DSH's `applies persisted or
// explicit permissions before resumed execution`.
func TestResumeAppliesPersistedOrExplicitPermissions(t *testing.T) {
	for _, permissionMode := range []string{"", "danger-full-access"} {
		t.Run("mode="+permissionMode, func(t *testing.T) {
			storage := realTempDir(t)
			first := resumeBench(t, storage, true, nil).withPermissions(t, storage)
			first.initialize(t, storage)
			first.promptAndWait(t, "saved-permissions", "remember")
			presets, _ := cordis.Get(first.ctx, permissionpresets.Key)
			if err := presets.Set(first.agentOf(t, "saved-permissions").Session(), "workspace-write"); err != nil {
				t.Fatalf("set preset: %v", err)
			}
			if err := first.server.Shutdown(); err != nil {
				t.Fatalf("shutdown: %v", err)
			}
			if err := first.ctx.DisposeAll(); err != nil {
				t.Fatalf("dispose: %v", err)
			}

			second := resumeBench(t, storage, true, nil).withPermissions(t, storage)
			// A plugin can queue work while the restored Agent is being
			// published.
			if _, err := coreagent.OnCreated(second.ctx, func(_ context.Context, payload coreagent.CreatedPayload) error {
				return payload.Agent.Followup(llm.CreateUserMessage(
					[]llm.ContentBlock{llm.TextBlock("continue during publication")},
					llm.MessageSource{Kind: llm.SourceUser}))
			}); err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			var modes []string
			policy, _ := cordis.Get(second.ctx, sandboxpolicy.Key)
			if _, err := coreagent.OnPreStep(second.ctx, func(_ context.Context, payload coreagent.PreStepPayload,
				next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
				resolved, err := policy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: payload.Agent.Session()})
				if err != nil {
					return coreagent.PreStepDecision{}, err
				}
				mu.Lock()
				modes = append(modes, string(resolved.Mode))
				mu.Unlock()
				return next()
			}); err != nil {
				t.Fatal(err)
			}
			second.initialize(t, realTempDir(t))
			params := protocol.SessionResumeParams{SessionID: "saved-permissions"}
			if permissionMode != "" {
				mode := permissionMode
				params.PermissionMode = &mode
			}
			if _, err := second.server.HandleRequest(protocol.MethodSessionResume, mustJSON(t, resumeWire(params))); err != nil {
				t.Fatalf("resume: %v", err)
			}
			if err := second.server.Wait(protocol.SessionWaitParams{SessionID: "saved-permissions"}); err != nil {
				t.Fatalf("wait: %v", err)
			}
			expected := permissionMode
			if expected == "" {
				expected = "workspace-write"
			}
			mu.Lock()
			got := append([]string{}, modes...)
			mu.Unlock()
			if len(got) != 1 || got[0] != expected {
				t.Fatalf("pre-step modes = %v, want [%s]", got, expected)
			}
			sessionValue := second.agentOf(t, "saved-permissions").Session()
			if current, err := presets.Current(sessionValue); err != nil || current != expected {
				t.Fatalf("current preset = %q (%v), want %q", current, err, expected)
			}
			approval, _ := cordis.Get(second.ctx, userapproval.Key)
			policyOverride, hasOverride := approval.OverrideOf(sessionValue)
			wantApproval := userapproval.PolicyAsk
			if permissionMode != "" {
				wantApproval = userapproval.PolicyNever
			}
			if !hasOverride || policyOverride != wantApproval {
				t.Fatalf("approval override = %q/%v, want %q", policyOverride, hasOverride, wantApproval)
			}
			if requests := second.adapter.Requests(); len(requests) != 1 {
				t.Fatalf("model requests = %d, want 1", len(requests))
			}
			if err := second.server.Shutdown(); err != nil {
				t.Fatalf("shutdown: %v", err)
			}
			if err := second.ctx.DisposeAll(); err != nil {
				t.Fatalf("dispose: %v", err)
			}

			third := resumeBench(t, storage, true, nil).withPermissions(t, storage)
			third.initialize(t, realTempDir(t))
			if err := third.server.Resume(protocol.SessionResumeParams{SessionID: "saved-permissions"}); err != nil {
				t.Fatalf("resume: %v", err)
			}
			if current, err := presets.Current(third.agentOf(t, "saved-permissions").Session()); err != nil || current != expected {
				t.Fatalf("third current preset = %q (%v), want %q", current, err, expected)
			}
			thirdPolicy, _ := cordis.Get(third.ctx, sandboxpolicy.Key)
			if thirdPolicy.DefaultMode != sandbox.ModeDangerFullAccess {
				t.Fatalf("default mode = %q", thirdPolicy.DefaultMode)
			}
			if requests := third.adapter.Requests(); len(requests) != 0 {
				t.Fatalf("third model requests = %d, want 0", len(requests))
			}
		})
	}
}

// TestResumeRejectsUnsupportedPermissionOverridesBeforeOpeningHistory is DSH's
// `rejects unsupported permission overrides before opening history and permits
// retry`; the spec's `sessionPersistence.open` spy is the snapshotOpenHook seam.
func TestResumeRejectsUnsupportedPermissionOverridesBeforeOpeningHistory(t *testing.T) {
	storage := realTempDir(t)
	runtime := resumeBench(t, storage, true, nil)
	runtime.initialize(t, storage)
	var mu sync.Mutex
	opens := 0
	runtime.server.snapshotOpenHook = func(string) error {
		mu.Lock()
		opens++
		mu.Unlock()
		return nil
	}
	danger := "danger-full-access"
	if err := runtime.server.Resume(protocol.SessionResumeParams{
		SessionID: "saved", PermissionMode: &danger,
	}); err == nil || !strings.Contains(err.Error(), "requires the permission-presets service") {
		t.Fatalf("resume error = %v", err)
	}
	runtime.withPermissions(t, storage)
	unknown := "unknown"
	if err := runtime.server.Resume(protocol.SessionResumeParams{
		SessionID: "saved", PermissionMode: &unknown,
	}); err == nil || !strings.Contains(err.Error(), "unknown preset") {
		t.Fatalf("resume error = %v", err)
	}
	mu.Lock()
	if opens != 0 {
		mu.Unlock()
		t.Fatalf("history was opened %d times before the overrides were rejected", opens)
	}
	mu.Unlock()
	registry, _ := cordis.Get(runtime.ctx, coreagent.Key)
	if len(registry.List()) != 0 {
		t.Fatalf("agents = %d", len(registry.List()))
	}
	if err := runtime.server.Resume(protocol.SessionResumeParams{SessionID: "saved"}); err == nil {
		t.Fatal("resuming missing history must fail")
	}
	mu.Lock()
	defer mu.Unlock()
	if opens != 1 {
		t.Fatalf("opens = %d, want 1", opens)
	}
}

// TestResumeRejectsMalformedPermissionOverridesAtTheWireBoundary is DSH's
// `rejects malformed permission overrides at the wire boundary`.
func TestResumeRejectsMalformedPermissionOverridesAtTheWireBoundary(t *testing.T) {
	storage := realTempDir(t)
	runtime := resumeBench(t, storage, true, nil)
	runtime.initialize(t, storage)
	for _, permissionMode := range []string{`""`, `null`, `17`, `true`, `{}`} {
		_, err := runtime.server.HandleRequest(protocol.MethodSessionResume,
			[]byte(`{"sessionId":"saved","permissionMode":`+permissionMode+`}`))
		if err == nil || err.Error() != "session/resume permissionMode must be a non-empty string" {
			t.Fatalf("permissionMode %s error = %v", permissionMode, err)
		}
	}
}

// TestResumeRejectsUnknownResumeFieldsBeforeRestoring is DSH's `rejects unknown
// resume fields before restoring a session`.
func TestResumeRejectsUnknownResumeFieldsBeforeRestoring(t *testing.T) {
	storage := realTempDir(t)
	runtime := resumeBench(t, storage, true, nil)
	runtime.initialize(t, storage)
	opened := 0
	runtime.server.snapshotOpenHook = func(string) error { opened++; return nil }
	_, err := runtime.server.HandleRequest(protocol.MethodSessionResume,
		[]byte(`{"sessionId":"saved","permission_mode":"read-only"}`))
	if err == nil || !strings.Contains(err.Error(), "permission_mode") {
		t.Fatalf("resume error = %v", err)
	}
	if opened != 0 {
		t.Fatalf("the restore path ran %d times", opened)
	}
}

// TestResumeRejectsIndependentSubagentRestoration is DSH's `rejects independent
// subagent restoration before opening or repairing its log`.
func TestResumeRejectsIndependentSubagentRestoration(t *testing.T) {
	storage := realTempDir(t)
	runtime := resumeBench(t, storage, true, nil)
	runtime.initialize(t, storage)
	resumes := 0
	runtime.server.resumeAgentHook = func(string) error { resumes++; return nil }
	registry, _ := cordis.Get(runtime.ctx, coreagent.Key)
	handle, err := registry.Create(runtime.ctx, coreagent.CreateAgentOptions{
		SessionID: "saved-child",
		Meta: &coreagent.CreateAgentMeta{
			Origin: session.OriginSubagent, ParentSession: "creator", Cwd: storage,
		},
	})
	if err != nil {
		t.Fatalf("create child: %v", err)
	}
	if _, err := handle.Agent.Session().Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
		t.Fatalf("append turn/start: %v", err)
	}
	sessions, _ := cordis.Get(runtime.ctx, session.Key)
	if _, err := sessions.Flush(context.Background(), handle.Agent.Session()); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if err := handle.Dispose(); err != nil {
		t.Fatalf("dispose child: %v", err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		err := runtime.server.Resume(protocol.SessionResumeParams{SessionID: "saved-child"})
		if err == nil || !strings.Contains(err.Error(), "resume its root session instead") {
			t.Fatalf("resume error = %v", err)
		}
	}
	if resumes != 0 {
		t.Fatalf("the registry resumed %d times", resumes)
	}
	if _, live := registry.Get("saved-child"); live {
		t.Fatal("the refused subagent session was registered")
	}
	if err := runtime.server.Shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

// TestResumeAppliesTheInitializedRouteAndEffort is DSH's `applies the
// initialized route and effort on resume`.
func TestResumeAppliesTheInitializedRouteAndEffort(t *testing.T) {
	reasoning := &llm.LlmModelReasoningInfo{Efforts: []llm.LlmReasoningEffortInfo{
		{ID: "high", Name: "High"}, {ID: "low", Name: "Low"},
	}}
	for _, testCase := range []struct {
		model    string
		effort   llm.ReasoningEffortID
		expected llm.ReasoningEffortID
	}{
		{"mock", "", "high"},
		{"other", "", ""},
		{"mock", "low", "low"},
	} {
		t.Run(testCase.model+"/"+string(testCase.effort), func(t *testing.T) {
			storage := realTempDir(t)
			first := resumeBench(t, storage, true, reasoning, agentlooptestkit.ChunksEntry(
				agentlooptestkit.TextResponse("remembered")))
			first.initialize(t, storage)
			first.promptAndWait(t, "saved-effort", "remember")
			if err := first.agentOf(t, "saved-effort").Model().Select(coreagent.ModelSelection{
				Provider: "mock", Model: "mock", ReasoningEffort: "high",
			}); err != nil {
				t.Fatalf("select: %v", err)
			}
			if err := first.server.Shutdown(); err != nil {
				t.Fatalf("shutdown: %v", err)
			}
			if err := first.ctx.DisposeAll(); err != nil {
				t.Fatalf("dispose: %v", err)
			}

			second := resumeBench(t, storage, true, reasoning, agentlooptestkit.ChunksEntry(
				agentlooptestkit.TextResponse("remembered")))
			if _, err := second.server.Initialize(protocol.InitializeParams{
				CWD: storage, Provider: "mock", Model: testCase.model, ReasoningEffort: testCase.effort,
			}); err != nil {
				t.Fatalf("initialize: %v", err)
			}
			if err := second.server.Resume(protocol.SessionResumeParams{SessionID: "saved-effort"}); err != nil {
				t.Fatalf("resume: %v", err)
			}
			current := second.agentOf(t, "saved-effort").Model().Current()
			if current == nil || current.Provider != "mock" || current.Model != testCase.model ||
				current.ReasoningEffort != testCase.expected {
				t.Fatalf("selection = %+v, want provider mock model %s effort %q", current, testCase.model, testCase.expected)
			}
		})
	}
}

// TestResumeRestoresDueRemindersThroughTheSDKOwner is DSH's `restores due
// reminders through the SDK owner after initialization and shares client
// resume`; the spec's gated `sessionPersistence.open` spy is snapshotOpenHook.
func TestResumeRestoresDueRemindersThroughTheSDKOwner(t *testing.T) {
	storage := realTempDir(t)
	first := resumeBench(t, storage, true, nil, agentlooptestkit.ChunksEntry(
		agentlooptestkit.TextResponse("original")))
	first.initialize(t, storage)
	first.promptAndWait(t, "saved", "original")
	if err := first.server.Shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if err := first.ctx.DisposeAll(); err != nil {
		t.Fatalf("dispose: %v", err)
	}

	second := resumeBench(t, storage, true, nil, agentlooptestkit.ChunksEntry(
		agentlooptestkit.TextResponse("reminder answer")))
	fallbackCalls := 0
	fallback := func(context.Context, []cordis.Value) cordis.Value {
		fallbackCalls++
		return schedule.NewAgentResolution(nil, errTestUnexpectedFallback)
	}
	opened := make(chan struct{})
	gate := make(chan struct{})
	var once sync.Once
	second.server.snapshotOpenHook = func(string) error {
		once.Do(func() { close(opened) })
		<-gate
		return nil
	}
	releaseGate := func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	}
	defer releaseGate()
	if _, err := second.server.Initialize(protocol.InitializeParams{
		CWD: realTempDir(t), Provider: "mock", Model: "reminder-model", MaxTokens: intPtr(1234),
	}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	restored := make(chan schedule.AgentResolution, 1)
	go func() { restored <- dispatchReminder(t, second.ctx, "saved", fallback) }()
	<-opened
	danger := "danger-full-access"
	if err := second.server.Resume(protocol.SessionResumeParams{
		SessionID: "saved", PermissionMode: &danger,
	}); err == nil || !strings.Contains(err.Error(), "already restored by a reminder") {
		t.Fatalf("resume error = %v", err)
	}
	resuming := make(chan error, 1)
	go func() { resuming <- second.server.Resume(protocol.SessionResumeParams{SessionID: "saved"}) }()
	againCh := make(chan schedule.AgentResolution, 1)
	go func() { againCh <- dispatchReminder(t, second.ctx, "saved", fallback) }()
	releaseGate()
	again := <-againCh
	resolved := <-restored
	if resolved.Err != nil {
		t.Fatalf("reminder restore: %v", resolved.Err)
	}
	if again.Agent != resolved.Agent {
		t.Fatal("the second reminder resolved a different Agent")
	}
	if err := <-resuming; err != nil {
		t.Fatalf("resume: %v", err)
	}
	if fallbackCalls != 0 {
		t.Fatalf("the fallback provider was asked %d times", fallbackCalls)
	}
	if header := resolved.Agent.Session().Header(); header.Cwd != storage {
		t.Fatalf("restored cwd = %q, want %q", header.Cwd, storage)
	}
	second.promptAndWait(t, "saved", "scheduled reminder")
	requests := second.adapter.Requests()
	if len(requests) != 1 || requests[0].Model != "reminder-model" ||
		requests[0].MaxTokens == nil || *requests[0].MaxTokens != 1234 {
		t.Fatalf("model request = %+v", requests)
	}
	if err := second.server.Resume(protocol.SessionResumeParams{SessionID: "saved"}); err == nil ||
		!strings.Contains(err.Error(), "already open") {
		t.Fatalf("resume error = %v", err)
	}
	if err := second.server.Shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	registry, _ := cordis.Get(second.ctx, coreagent.Key)
	if len(registry.List()) != 0 {
		t.Fatalf("agents = %d after shutdown", len(registry.List()))
	}
}

// TestResumeReusesAnSDKOwnedSessionForReminders is DSH's `reuses an SDK-owned
// Session for reminders and releases failed reminder restoration for retry`.
func TestResumeReusesAnSDKOwnedSessionForReminders(t *testing.T) {
	storage := realTempDir(t)
	runtime := resumeBench(t, storage, true, nil, agentlooptestkit.ChunksEntry(
		agentlooptestkit.TextResponse("answer")))
	runtime.initialize(t, storage)
	fallbackCalls := 0
	fallback := func(context.Context, []cordis.Value) cordis.Value {
		fallbackCalls++
		return schedule.NewAgentResolution(nil, errTestUnexpectedFallback)
	}
	if resolved := dispatchReminder(t, runtime.ctx, "saved", fallback); resolved.Err == nil {
		t.Fatal("a reminder must not restore a Session that does not exist")
	}
	runtime.promptAndWait(t, "saved", "create after failed reminder")
	agent := runtime.agentOf(t, "saved")
	resolved := dispatchReminder(t, runtime.ctx, "saved", fallback)
	if resolved.Err != nil || resolved.Agent != agent {
		t.Fatalf("reminder resolution = %+v, want the live Agent", resolved)
	}
	if err := runtime.server.Resume(protocol.SessionResumeParams{SessionID: "saved"}); err == nil ||
		!strings.Contains(err.Error(), "already open") {
		t.Fatalf("resume error = %v", err)
	}
	if fallbackCalls != 0 {
		t.Fatalf("the fallback provider was asked %d times", fallbackCalls)
	}
}

// TestResumeReleasesAReminderWaitingForInitializationWhenShuttingDown is DSH's
// `releases a reminder waiting for initialization when the SDK shuts down`.
func TestResumeReleasesAReminderWaitingForInitializationWhenShuttingDown(t *testing.T) {
	storage := realTempDir(t)
	runtime := resumeBench(t, storage, true, nil)
	fallback := func(context.Context, []cordis.Value) cordis.Value {
		return schedule.NewAgentResolution(nil, errTestUnexpectedFallback)
	}
	entered := make(chan struct{})
	runtime.server.reminderEnteredHook = func(string) { close(entered) }
	resolved := make(chan schedule.AgentResolution, 1)
	go func() { resolved <- dispatchReminder(t, runtime.ctx, "saved", fallback) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the reminder never entered the listener")
	}
	if err := runtime.server.Shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	select {
	case result := <-resolved:
		if result.Err == nil || !strings.Contains(result.Err.Error(), "shutting down") {
			t.Fatalf("reminder resolution = %v, want a shutting-down error", result.Err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pending reminder was not released by shutdown")
	}
	registry, _ := cordis.Get(runtime.ctx, coreagent.Key)
	if len(registry.List()) != 0 {
		t.Fatalf("agents = %d", len(registry.List()))
	}
}

// TestResumeRestoresANonMainIdentity is DSH's `restores a non-main identity,
// preserves history and origin, and appends a new turn`.
func TestResumeRestoresANonMainIdentity(t *testing.T) {
	storage := realTempDir(t)
	first := resumeBench(t, storage, true, nil, agentlooptestkit.ChunksEntry(
		agentlooptestkit.TextResponse("remembered")))
	first.initialize(t, storage)
	first.promptAndWait(t, "saved-session", "remember kiwi")
	original := first.agentOf(t, "saved-session").Session().SnapshotEvents(0, -1)
	if err := first.server.Shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if err := first.ctx.DisposeAll(); err != nil {
		t.Fatalf("dispose: %v", err)
	}

	second := resumeBench(t, storage, true, nil, agentlooptestkit.ChunksEntry(
		agentlooptestkit.TextResponse("second answer")))
	if _, err := second.server.Initialize(protocol.InitializeParams{
		CWD: realTempDir(t), Provider: "mock", Model: "resumed-model", MaxTokens: intPtr(123),
	}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if _, err := second.server.HandleRequest(protocol.MethodSessionResume,
		[]byte(`{"sessionId":"saved-session"}`)); err != nil {
		t.Fatalf("resume: %v", err)
	}
	restored := second.agentOf(t, "saved-session").Session()
	if header := restored.Header(); header.Cwd != storage {
		t.Fatalf("restored cwd = %q", header.Cwd)
	}
	events := restored.SnapshotEvents(0, -1)
	if !sameEvents(events[:len(original)], original) {
		t.Fatal("the restored history prefix changed")
	}
	tail := events[len(original):]
	if len(tail) != 2 || tail[0].Type != session.EventEndSeed || tail[1].Type != coreagent.EventModelSelection {
		t.Fatalf("restored tail = %v", eventTypes(tail))
	}
	var selection struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
	}
	if err := tail[1].DecodeData(&selection); err != nil || selection.Provider != "mock" || selection.Model != "resumed-model" {
		t.Fatalf("model/selection = %+v (%v)", selection, err)
	}
	if requests := second.adapter.Requests(); len(requests) != 0 {
		t.Fatalf("resume model requests = %d", len(requests))
	}
	notifications := second.transport.Notifications(protocol.NotificationSessionEvent)
	if len(notifications) != 1 {
		t.Fatalf("resume notifications = %d", len(notifications))
	}
	var notification protocol.SessionEventNotification
	if err := json.Unmarshal(notifications[0], &notification); err != nil {
		t.Fatal(err)
	}
	if notification.Event.Type != coreagent.EventModelSelection || notification.Event.Seq != events[len(events)-1].Seq {
		t.Fatalf("resume notification = %+v", notification)
	}
	second.promptAndWait(t, "saved-session", "what did I say?")
	request := string(mustJSON(t, second.adapter.Requests()[0]))
	for _, needle := range []string{"remember kiwi", "remembered", "what did I say?"} {
		if !strings.Contains(request, needle) {
			t.Fatalf("model request does not contain %q: %s", needle, request)
		}
	}
	requests := second.adapter.Requests()
	if requests[0].Model != "resumed-model" || requests[0].MaxTokens == nil || *requests[0].MaxTokens != 123 {
		t.Fatalf("model request = %+v", requests[0])
	}
	after := restored.SnapshotEvents(0, -1)
	if !sameEvents(after[:len(original)], original) {
		t.Fatal("the restored history prefix changed after a new turn")
	}
	turnEnds := 0
	for _, event := range after {
		if event.Type == session.EventTurnEnd {
			turnEnds++
		}
	}
	if turnEnds != 2 {
		t.Fatalf("turn/end events = %d, want 2", turnEnds)
	}
	if err := second.server.Resume(protocol.SessionResumeParams{SessionID: "saved-session"}); err == nil ||
		!strings.Contains(err.Error(), "already open") {
		t.Fatalf("resume error = %v", err)
	}
}

// TestResumeRepairsAnInterruptedFinalTurn is DSH's `repairs an interrupted final
// turn before accepting new input`.
func TestResumeRepairsAnInterruptedFinalTurn(t *testing.T) {
	storage := realTempDir(t)
	first := resumeBench(t, storage, true, nil, agentlooptestkit.ChunksEntry(
		agentlooptestkit.TextResponse("first answer")))
	first.initialize(t, storage)
	first.promptAndWait(t, "interrupted", "first turn")
	if err := first.server.Shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	persistence, _ := cordis.Get(first.ctx, sessionpersistence.Key)
	handle, err := persistence.Open(context.Background(), "interrupted", sessionpersistence.AccessWrite)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	read, err := handle.Read(context.Background(), 0, sessionpersistence.ReadAll)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	last := read.Events[len(read.Events)-1]
	if err := handle.Append(context.Background(), []session.SessionEvent{
		{Type: session.EventTurnStart, Data: session.TurnStartData{Turn: 2}, Seq: last.Seq + 1, Time: last.Time + 1},
		{Type: session.EventStepStart, Data: session.StepData{Turn: 2, Step: 1}, Seq: last.Seq + 2, Time: last.Time + 2},
	}); err != nil {
		t.Fatalf("append: %v", err)
	}
	if err := handle.Flush(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if err := handle.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := first.ctx.DisposeAll(); err != nil {
		t.Fatalf("dispose: %v", err)
	}

	second := resumeBench(t, storage, true, nil, agentlooptestkit.ChunksEntry(
		agentlooptestkit.TextResponse("continued")))
	second.initialize(t, storage)
	if err := second.server.Resume(protocol.SessionResumeParams{SessionID: "interrupted"}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	restored := second.agentOf(t, "interrupted").Session()
	assertLastTurnEnd(t, restored, 2, "interrupted")
	second.promptAndWait(t, "interrupted", "continue")
	assertLastTurnEnd(t, restored, 3, "completed")
}

// TestResumeLeavesTheFirstPromptQueuedWhenAGoalRoundIsRejected is DSH's `leaves
// the first prompt queued when a resumed goal round is rejected`.
func TestResumeLeavesTheFirstPromptQueuedWhenAGoalRoundIsRejected(t *testing.T) {
	storage := realTempDir(t)
	runtime := resumeBench(t, storage, true, nil)
	runtime.initialize(t, storage)
	if _, err := runtime.ctx.Plugin(&goal.Plugin{}, nil); err != nil {
		t.Fatalf("goal: %v", err)
	}
	if _, err := runtime.ctx.Plugin(&goalrounddriver.Plugin{}, nil); err != nil {
		t.Fatalf("goal-round-driver: %v", err)
	}
	persistence, _ := cordis.Get(runtime.ctx, sessionpersistence.Key)
	sessions, _ := cordis.Get(runtime.ctx, session.Key)
	prepared, err := sessions.Prepare("interrupted-goal", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: storage}})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	handle, err := persistence.Create(context.Background(), prepared.Header(), nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	goalView := goal.GoalSnapshot{
		ID: "saved-goal", Revision: 1, Phase: goal.PhaseActive,
		Objective: "Finish the saved goal", MaxGoalRounds: 2,
	}
	change := goal.GoalChangeMeta{
		Operation: goal.OpCreate, Goal: goalView,
		RoundsStarted: 0, CreatedAt: 1, UpdatedAt: 1,
	}
	round := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Continue the saved goal")},
		llm.MessageSource{Kind: goal.SourceKind, Raw: mustJSON(t, goal.GoalMessageSource{
			Kind: goal.SourceKind, GoalID: goalView.ID, Revision: 1, Round: 1,
		})})
	if err := handle.Append(context.Background(), []session.SessionEvent{
		{Type: goal.EventGoalChange, Seq: 0, Time: 1, Data: change},
		{Type: coreagent.EventInboxSpliced, Seq: 1, Time: 2, Data: coreagent.InboxSplicedData{
			Target: coreagent.NextTurn, Start: 0, Inserted: []llm.Message{round}}},
		{Type: session.EventTurnStart, Seq: 2, Time: 3, Data: session.TurnStartData{Turn: 1}},
		{Type: coreagent.EventInboxSpliced, Seq: 3, Time: 4, Data: coreagent.InboxSplicedData{
			Target: coreagent.NextTurn, Start: 0, RemovedCount: intPtr(1), Inserted: []llm.Message{}}},
	}); err != nil {
		t.Fatalf("append: %v", err)
	}
	if err := handle.Flush(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if err := handle.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if err := runtime.server.Resume(protocol.SessionResumeParams{SessionID: "interrupted-goal"}); err != nil {
		t.Logf("log: %s", dumpLog(t, storage, "interrupted-goal"))
		t.Fatalf("resume: %v", err)
	}
	if requests := runtime.adapter.Requests(); len(requests) != 0 {
		t.Fatalf("resume model requests = %d", len(requests))
	}
	receipt, err := runtime.server.Prompt(protocol.SessionPromptParams{
		SessionID:     "interrupted-goal",
		ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("First prompt after resume"))},
	})
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if err := runtime.server.Wait(protocol.SessionWaitParams{SessionID: "interrupted-goal"}); err != nil {
		t.Fatalf("wait: %v", err)
	}
	agent := runtime.agentOf(t, "interrupted-goal")
	if requests := runtime.adapter.Requests(); len(requests) != 0 {
		t.Fatalf("model requests = %d", len(requests))
	}
	ids := make([]string, 0, len(agent.Inbox().NextTurn()))
	for _, message := range agent.Inbox().NextTurn() {
		ids = append(ids, string(message.ID))
	}
	if len(ids) != 1 || ids[0] != string(receipt.MessageID) {
		t.Fatalf("next-turn ids = %v, want [%s]", ids, receipt.MessageID)
	}
	assertLastTurnEnd(t, agent.Session(), 2, "blocked")
	goals, _ := cordis.Get(runtime.ctx, goal.Key)
	view, err := goals.Get(agent)
	if err != nil || view == nil {
		t.Fatalf("goal view = %+v (%v)", view, err)
	}
	if view.Activation != "disarmed" || view.RoundsStarted != 0 || view.ID != goalView.ID {
		t.Fatalf("goal view = %+v", view)
	}
}

// TestResumeRejectsMissingHistoryAndReleasesAFailedResume is DSH's `rejects
// missing history and releases a failed resume for retry`.
func TestResumeRejectsMissingHistoryAndReleasesAFailedResume(t *testing.T) {
	storage := realTempDir(t)
	runtime := resumeBench(t, storage, true, nil)
	runtime.initialize(t, storage)
	for attempt := 0; attempt < 2; attempt++ {
		if err := runtime.server.Resume(protocol.SessionResumeParams{SessionID: "missing"}); err == nil {
			t.Fatal("resuming missing history must fail")
		}
	}
	registry, _ := cordis.Get(runtime.ctx, coreagent.Key)
	if len(registry.List()) != 0 {
		t.Fatalf("agents = %d", len(registry.List()))
	}
	sessions, _ := cordis.Get(runtime.ctx, session.Key)
	if live, ok := sessions.Get("missing"); ok && live != nil {
		t.Fatal("the missing Session was registered")
	}
}

// TestResumeSharesPendingRestorationWithAPrompt is DSH's `shares pending
// restoration with a prompt and rejects duplicate resume`.
func TestResumeSharesPendingRestorationWithAPrompt(t *testing.T) {
	storage := realTempDir(t)
	first := resumeBench(t, storage, true, nil, agentlooptestkit.ChunksEntry(
		agentlooptestkit.TextResponse("original")))
	first.initialize(t, storage)
	first.promptAndWait(t, "saved", "original")
	if err := first.server.Shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if err := first.ctx.DisposeAll(); err != nil {
		t.Fatalf("dispose: %v", err)
	}

	second := resumeBench(t, storage, true, nil, agentlooptestkit.ChunksEntry(
		agentlooptestkit.TextResponse("followup answer")))
	second.initialize(t, storage)
	opened := make(chan struct{})
	gate := make(chan struct{})
	var once sync.Once
	opens := 0
	second.server.snapshotOpenHook = func(string) error {
		opens++
		once.Do(func() { close(opened) })
		<-gate
		return nil
	}
	releaseGate := func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	}
	defer releaseGate()
	restoring := make(chan error, 1)
	go func() { restoring <- second.server.Resume(protocol.SessionResumeParams{SessionID: "saved"}) }()
	<-opened
	if err := second.server.Resume(protocol.SessionResumeParams{SessionID: "saved"}); err == nil ||
		!strings.Contains(err.Error(), "already open or opening") {
		t.Fatalf("resume error = %v", err)
	}
	prompted := make(chan error, 1)
	go func() {
		_, err := second.server.Prompt(protocol.SessionPromptParams{
			SessionID:     "saved",
			ContentBlocks: []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock("followup"))},
		})
		prompted <- err
	}()
	releaseGate()
	if err := <-restoring; err != nil {
		t.Fatalf("resume: %v", err)
	}
	if err := <-prompted; err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if err := second.server.Wait(protocol.SessionWaitParams{SessionID: "saved"}); err != nil {
		t.Fatalf("wait: %v", err)
	}
	if opens != 1 {
		t.Fatalf("opens = %d, want 1", opens)
	}
	registry, _ := cordis.Get(second.ctx, coreagent.Key)
	if len(registry.List()) != 1 {
		t.Fatalf("agents = %d", len(registry.List()))
	}
	if err := second.server.Shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if len(registry.List()) != 0 {
		t.Fatalf("agents after shutdown = %d", len(registry.List()))
	}
	if err := second.server.Resume(protocol.SessionResumeParams{SessionID: "saved"}); err == nil ||
		!strings.Contains(err.Error(), "shutting down") {
		t.Fatalf("resume error = %v", err)
	}
}

// TestResumeWaitsForPendingRestorationDuringShutdown is DSH's `waits for pending
// restoration during shutdown and releases the restored Agent`.
func TestResumeWaitsForPendingRestorationDuringShutdown(t *testing.T) {
	storage := realTempDir(t)
	first := resumeBench(t, storage, true, nil, agentlooptestkit.ChunksEntry(
		agentlooptestkit.TextResponse("original")))
	first.initialize(t, storage)
	first.promptAndWait(t, "saved", "original")
	if err := first.server.Shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if err := first.ctx.DisposeAll(); err != nil {
		t.Fatalf("dispose: %v", err)
	}

	second := resumeBench(t, storage, true, nil)
	second.initialize(t, storage)
	opened := make(chan struct{})
	gate := make(chan struct{})
	var once sync.Once
	second.server.snapshotOpenHook = func(string) error {
		once.Do(func() { close(opened) })
		<-gate
		return nil
	}
	releaseGate := func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	}
	defer releaseGate()
	restoring := make(chan error, 1)
	go func() { restoring <- second.server.Resume(protocol.SessionResumeParams{SessionID: "saved"}) }()
	<-opened
	shutdown := make(chan error, 1)
	go func() { shutdown <- second.server.Shutdown() }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		second.server.mu.Lock()
		shuttingDown := second.server.shuttingDown
		second.server.mu.Unlock()
		if shuttingDown {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("shutdown did not begin")
		}
		time.Sleep(time.Millisecond)
	}
	if err := second.server.Resume(protocol.SessionResumeParams{SessionID: "another"}); err == nil ||
		!strings.Contains(err.Error(), "shutting down") {
		t.Fatalf("resume error = %v", err)
	}
	releaseGate()
	if err := <-restoring; err != nil {
		t.Fatalf("resume: %v", err)
	}
	if err := <-shutdown; err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	registry, _ := cordis.Get(second.ctx, coreagent.Key)
	if len(registry.List()) != 0 {
		t.Fatalf("agents = %d", len(registry.List()))
	}
}

// TestResumeRejectsRestorationWithoutPersistenceBackend is DSH's `rejects
// restoration when the profile has no persistence backend`.
func TestResumeRejectsRestorationWithoutPersistenceBackend(t *testing.T) {
	storage := realTempDir(t)
	runtime := resumeBench(t, storage, false, nil)
	runtime.initialize(t, storage)
	if err := runtime.server.Resume(protocol.SessionResumeParams{SessionID: "saved"}); err == nil ||
		!strings.Contains(err.Error(), "session persistence is not configured") {
		t.Fatalf("resume error = %v", err)
	}
	registry, _ := cordis.Get(runtime.ctx, coreagent.Key)
	if len(registry.List()) != 0 {
		t.Fatalf("agents = %d", len(registry.List()))
	}
}

// TestResumeValidatesTheWireIdentityAndRequiresInitialization is DSH's
// `validates the wire identity and requires initialization`.
func TestResumeValidatesTheWireIdentityAndRequiresInitialization(t *testing.T) {
	storage := realTempDir(t)
	runtime := resumeBench(t, storage, true, nil)
	for _, params := range []string{`{}`, `{"sessionId":""}`, `{"sessionId":17}`} {
		_, err := runtime.server.HandleRequest(protocol.MethodSessionResume, []byte(params))
		if err == nil || !strings.Contains(err.Error(), "non-empty sessionId") {
			t.Fatalf("session/resume %s error = %v", params, err)
		}
	}
	if err := runtime.server.Resume(protocol.SessionResumeParams{SessionID: "saved"}); err == nil ||
		!strings.Contains(err.Error(), "not initialized") {
		t.Fatalf("resume error = %v", err)
	}
}

// dumpLog reads a stored session log for failure diagnosis.
func dumpLog(t *testing.T, storage, sessionID string) string {
	t.Helper()
	dirs, _ := os.ReadDir(storage)
	var out string
	for _, dir := range dirs {
		path := filepath.Join(storage, dir.Name(), "interrupted-goal", "session.v4.jsonl")
		if content, err := os.ReadFile(path); err == nil {
			out += path + ":\n" + string(content) + "\n"
		}
	}
	return out
}

// sfPayload parses one JSON-shaped payload into the session format's value
// model, which the durable writer requires (a Go struct is not a JSON value).
func sfPayload(t *testing.T, value any) any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	parsed, err := sessionformat.ParseJSON(encoded)
	if err != nil {
		t.Fatalf("parse payload: %v", err)
	}
	return parsed
}

// errTestUnexpectedFallback is DSH's fallback rejection inside reminder specs.
var errTestUnexpectedFallback = &unexpectedFallbackError{}

type unexpectedFallbackError struct{}

func (*unexpectedFallbackError) Error() string { return "unexpected fallback" }

// dispatchReminder runs one `schedule/resolve-agent` waterfall with the given
// terminal.
func dispatchReminder(t *testing.T, ctx cordis.Context, sessionID string,
	terminal func(context.Context, []cordis.Value) cordis.Value) schedule.AgentResolution {
	t.Helper()
	raw := ctx.WaterfallAsync(context.Background(), schedule.EvResolveAgent, []cordis.Value{sessionID}, terminal)
	result, ok := raw.(schedule.AgentResolution)
	if !ok {
		t.Fatalf("resolve-agent returned %T", raw)
	}
	return result
}

// resumeWire renders the wire params of one resume request.
func resumeWire(params protocol.SessionResumeParams) map[string]any {
	wire := map[string]any{"sessionId": string(params.SessionID)}
	if params.PermissionMode != nil {
		wire["permissionMode"] = *params.PermissionMode
	}
	return wire
}

// assertLastTurnEnd checks the last turn/end event's turn and reason kind.
func assertLastTurnEnd(t *testing.T, sess *session.Session, turn int, kind string) {
	t.Helper()
	events := sess.SnapshotEvents(0, -1)
	for index := len(events) - 1; index >= 0; index-- {
		if events[index].Type != session.EventTurnEnd {
			continue
		}
		var data session.TurnEndData
		if err := events[index].DecodeData(&data); err != nil {
			t.Fatalf("decode turn/end: %v", err)
		}
		if data.Turn != turn || data.Reason.Kind != kind {
			t.Fatalf("last turn/end = turn %d %q, want turn %d %q", data.Turn, data.Reason.Kind, turn, kind)
		}
		return
	}
	t.Fatal("no turn/end event")
}

// eventTypes renders event types for failure messages.
func eventTypes(events []session.SessionEvent) []string {
	out := make([]string, 0, len(events))
	for _, event := range events {
		out = append(out, event.Type)
	}
	return out
}

// sameEvents compares two event slices by type, seq, and encoded data.
func sameEvents(left, right []session.SessionEvent) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index].Type != right[index].Type || left[index].Seq != right[index].Seq ||
			left[index].Time != right[index].Time ||
			string(mustJSONValue(left[index].Data)) != string(mustJSONValue(right[index].Data)) {
			return false
		}
	}
	return true
}

// mustJSON marshals a value or fails the test.
func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return encoded
}

// mustJSONValue marshals a payload, reporting "null" on failure.
func mustJSONValue(value any) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		return []byte("null")
	}
	return encoded
}

// intPtr returns a pointer to an int literal.
func intPtr(value int) *int { return &value }
