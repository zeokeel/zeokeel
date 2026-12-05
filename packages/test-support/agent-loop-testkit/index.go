// Port of DSH packages/test-support/agent-loop-testkit/src/index.ts.
//
// Shared service mounting, real AgentLoop drivers, and structural Agent stubs
// for agent-loop tests. Callers retain ownership of their contexts, adapters,
// optional plugins, agents, and teardown.

package agentlooptestkit

import (
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	toolregistryptc "github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

// DependenciesOptions configures the prerequisite service plugins.
type DependenciesOptions struct {
	// WorkingDirectory mounts the real directory owner and a local filesystem
	// for directory-aware tests. A filesystem already active in ctx is kept.
	WorkingDirectory bool
	// SystemPrompt is the forwarded system-prompt registry configuration
	// (a JSON-shaped map; nil uses the service defaults).
	SystemPrompt map[string]any
	// Tools selects the mounted tool root registry and its options.
	Tools *ToolsOptions
}

// ToolsOptions selects the tool root registry mounted by MountDependencies.
type ToolsOptions struct {
	// Mode is "native" (the default) or "ptc".
	Mode string
	// MaxParallelSubCalls is the PTC program concurrency limit (nil = the
	// registry default).
	MaxParallelSubCalls *int
}

// Tool root registry modes.
const (
	// ModeNative mounts @deepseek-ai/dsh-tool-registry-native.
	ModeNative = "native"
	// ModePTC mounts @deepseek-ai/dsh-tool-registry-ptc (needs ctx.ptcRuntime).
	ModePTC = "ptc"
)

// mount activates one prerequisite plugin and reports a failed activation.
func mount(ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) error {
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil {
		return fmt.Errorf("%s: %w", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		return fmt.Errorf("%s: %v (%v)", plugin.Name(), fiber.State(), fiber.Error())
	}
	return nil
}

// MountDependencies mounts the standard prerequisite services for an
// AgentLoop test in DSH's fixed dependency order: LLM, session,
// session-projection registry, system-prompt registry, the optional working
// directory owner and local filesystem, the tool runtime, the selected tool
// root registry, then the agent registry.
//
// It deliberately does not mount AgentLoop or register an adapter, so tests
// retain control of load order and the topology under test. The context owns
// every mounted service and remains responsible for disposal. A plugin-load
// failure returns the error; services activated earlier in the sequence
// remain context-owned and unwind with that context.
func MountDependencies(ctx cordis.Context, options *DependenciesOptions) error {
	if options == nil {
		options = &DependenciesOptions{}
	}
	// DSH always passes `options.systemPrompt ?? {}`; a typed nil map would
	// reach schemastery as a non-object value, so build the object explicitly.
	promptConfig := map[string]any{}
	for key, value := range options.SystemPrompt {
		promptConfig[key] = value
	}
	for _, entry := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{llm.Plugin{}, nil},
		{session.Plugin{}, nil},
		{sessionprojection.Plugin{}, nil},
		{&systemprompt.Plugin{}, promptConfig},
	} {
		if err := mount(ctx, entry.plugin, entry.config); err != nil {
			return err
		}
	}
	if options.WorkingDirectory {
		if _, ok := cordis.Get(ctx, fs.Key); !ok {
			if err := mount(ctx, fslocal.Plugin{}, nil); err != nil {
				return err
			}
		}
		if err := mount(ctx, &workingdirectory.Plugin{}, nil); err != nil {
			return err
		}
	}
	if err := mount(ctx, &tools.Plugin{}, nil); err != nil {
		return err
	}
	if options.Tools != nil && options.Tools.Mode == ModePTC {
		config := map[string]any{}
		if options.Tools.MaxParallelSubCalls != nil {
			config["maxParallelSubCalls"] = *options.Tools.MaxParallelSubCalls
		}
		if err := mount(ctx, &toolregistryptc.Plugin{}, config); err != nil {
			return err
		}
	} else {
		if err := mount(ctx, toolregistrynative.Plugin{}, nil); err != nil {
			return err
		}
	}
	return mount(ctx, &coreagent.Plugin{}, nil)
}

// driverInbox is the production driver's claim operation, which the public
// Agent interface does not expose (DSH `DriverInbox`).
type driverInbox interface {
	Claim(target coreagent.InboxTarget, turn int) ([]llm.Message, error)
}

// Harness is a test driver for production Agents created by a mounted
// AgentLoop.
type Harness struct {
	loop *agentloop.AgentLoop
}

// MountHarness mounts the production AgentLoop and exposes its narrow
// test-driver operations. Mount MountDependencies and any load-order-sensitive
// consumers before calling this helper. The context owns the loop and every
// Agent returned by the harness.
func MountHarness(ctx cordis.Context) (*Harness, error) {
	if err := mount(ctx, &agentloop.Plugin{}, map[string]any{"agents": []any{}}); err != nil {
		return nil, err
	}
	loop, ok := cordis.Get(ctx, agentloop.Key)
	if !ok || loop == nil {
		return nil, fmt.Errorf("agent-loop-testkit: %s service missing", agentloop.ServiceName)
	}
	return &Harness{loop: loop}, nil
}

// Create creates a production Agent and fresh Session owned by the harness
// context. meta supplies optional fresh-session workspace metadata.
func (h *Harness) Create(id session.SessionID, options *coreagent.AgentOptions, meta *session.SessionHeaderMeta) (coreagent.Agent, error) {
	return h.loop.Create(id, options, meta)
}

// Claim admits pending messages through the production loop driver's claim
// operation. target is the boundary whose pending input is admitted and turn
// the turn that owns the admitted messages. It returns next-step messages
// followed by one next-turn message when requested.
func (h *Harness) Claim(a coreagent.Agent, target coreagent.InboxTarget, turn int) ([]llm.Message, error) {
	inbox, ok := a.Inbox().(driverInbox)
	if !ok {
		return nil, fmt.Errorf("agent-loop-testkit: agent %q has no production driver inbox", a.ID())
	}
	return inbox.Claim(target, turn)
}
