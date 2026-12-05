// Port of DSH packages/terminal/terminal-bash/src/index.ts
// (`ensureSandboxModeFence` and its `sandboxModeFences` module state).
//
// The fence vetoes a `sandbox/mode` session event while the owning agent has a
// persistent terminal session open or being created: tightening the mode must
// not leave a PTY — or the persistent `bash` tool's reused shell — running with
// the looser confinement it was spawned under. DSH expresses the veto as a
// throwing global `internal/dispatch` listener; here it is a pre-commit veto on
// the Session (packages/core/session/append_veto.go), which runs at the same
// point: after the candidate is built and validated, before it enters the log.

package terminalbash

import (
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
)

// sandboxModeFenceState is one owner's live fence: the services the veto
// consults, refreshed on every new spawn, and the veto's disposer.
type sandboxModeFenceState struct {
	pty           *terminal.TerminalSessionService
	sandboxPolicy *sandboxpolicy.SandboxPolicyService
	remove        func()
}

// sandboxModeFences replaces DSH's `WeakMap<Agent, SandboxModeFenceState>`.
// The map is module state so an owner's fence outlives the provider lifetime,
// exactly like DSH's: a mode change stays fenced while a terminal session
// created by an earlier provider instance is still open.
var sandboxModeFences = struct {
	sync.Mutex
	owners map[coreagent.Agent]*sandboxModeFenceState
}{owners: map[coreagent.Agent]*sandboxModeFenceState{}}

// ensureSandboxModeFence installs (or refreshes) the owner's fence.
func (b *BashTerminalBackend) ensureSandboxModeFence(owner coreagent.Agent) error {
	// Both services are declared injects, so a correct composition always has
	// them; a unit test may mount the backend alone. Without them there is no
	// owner activity to fence and no mode to compare, so the spawn proceeds
	// unfenced rather than failing a call DSH would serve.
	pty, ok := cordis.Get(b.ctx, terminal.Key)
	if !ok || pty == nil {
		return nil
	}
	policy, ok := cordis.Get(b.ctx, sandboxpolicy.Key)
	if !ok || policy == nil {
		return nil
	}
	sandboxModeFences.Lock()
	defer sandboxModeFences.Unlock()
	fence := sandboxModeFences.owners[owner]
	if fence == nil {
		fence = &sandboxModeFenceState{pty: pty, sandboxPolicy: policy}
		fence.remove = owner.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
			return checkSandboxModeFence(fence, owner, event)
		})
		sandboxModeFences.owners[owner] = fence
		// DSH's WeakMap stops tracking an Agent once nothing else references it.
		// Go's map keeps the owner alive, so the fence is released at the same
		// moment the Agent's own context unwinds — the owner-lifetime scope the
		// WeakMap approximates, and a no-op for an agent that never disposes.
		if _, err := owner.Ctx().Effect(func() cordis.Effect {
			return cordis.Effect{func() { dropSandboxModeFence(owner) }}
		}); err != nil {
			// The owner's context is already unwinding: release immediately
			// rather than leak the fence (a closed context must not hold it).
			releaseFenceLocked(owner)
		}
		return nil
	}
	fence.pty = pty
	fence.sandboxPolicy = policy
	return nil
}

// checkSandboxModeFence is the veto body: DSH's `internal/dispatch` listener.
func checkSandboxModeFence(fence *sandboxModeFenceState, owner coreagent.Agent, event session.SessionEvent) error {
	if event.Type != sandboxpolicy.EventMode {
		return nil
	}
	data, err := session.DecodeData[sandboxpolicy.ModeData](event)
	if err != nil {
		return nil
	}
	sandboxModeFences.Lock()
	pty, policy := fence.pty, fence.sandboxPolicy
	sandboxModeFences.Unlock()
	if pty == nil || policy == nil {
		return nil
	}
	currentMode := policy.DefaultMode
	if folded, ok := policy.OverrideOf(owner.Session()); ok {
		currentMode = folded
	}
	if data.Mode == currentMode || !pty.HasOwnerActivity(owner) {
		return nil
	}
	return fmt.Errorf(
		`cannot change sandbox mode from %q to %q while persistent terminal sessions are open or being created; wait for creation to settle and close them first`,
		currentMode, data.Mode,
	)
}

// dropSandboxModeFence removes an owner's fence. DSH relies on its WeakMap
// being collected with the Agent; Go keeps the owner alive in a plain map, so
// owner teardown (and tests) release it here.
func dropSandboxModeFence(owner coreagent.Agent) {
	sandboxModeFences.Lock()
	defer sandboxModeFences.Unlock()
	releaseFenceLocked(owner)
}

// releaseFenceLocked removes one owner's fence; the caller holds the map lock.
func releaseFenceLocked(owner coreagent.Agent) {
	if fence := sandboxModeFences.owners[owner]; fence != nil {
		if fence.remove != nil {
			fence.remove()
		}
		delete(sandboxModeFences.owners, owner)
	}
}
