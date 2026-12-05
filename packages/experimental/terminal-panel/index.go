// Port of DSH packages/experimental/terminal-panel/src/index.ts.
//
// Visible persistent terminals: a terminal registry backend whose sessions
// are Agent terminals in the Session's sidebar, read-only tools for terminals
// the user controls, and guidance for both.

package terminalpanel

import (
	"context"
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	terminalcontroller "github.com/zeokeel/zeokeel/packages/api/terminal-controller"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "terminal-panel"

// GUIDANCE is the system-prompt guidance on visible terminals.
const GUIDANCE = "Terminals you open with terminal_open appear in the user's side panel. The user can watch them and type into them; once the user types into one, you can only read it, and terminal_close then only removes it from your terminal list while its shell and processes keep running for the user. Use visible terminals for long-running processes the user should see, such as dev servers and watchers; keep using bash for short commands whose output you need now. Commands in these terminals run in the session sandbox and cannot request more access; when one is denied permission, run it with bash instead. Never type passwords or one-time codes; ask the user to enter them in the terminal."

// openFunc opens an Agent terminal (PanelBackendServices.Open).
type openFunc = func(agent coreagent.Agent, request terminalcontroller.AgentTerminalRequest, signal context.Context) (PanelTerminal, error)

// Plugin is the Loader row `@deepseek-ai/dsh-terminal-panel`.
type Plugin struct {
	// wrapOpen lets package tests intercept the controller's openForAgent
	// (DSH spies on the controller).
	wrapOpen func(openFunc) openFunc
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInject: terminal registry, sidebar
// terminals, sandbox policy, tool registry and prompt sections.
func (*Plugin) Inject() []string {
	return []string{terminal.ServiceName, terminalcontroller.ServiceName, sandboxpolicy.ServiceName, tools.ServiceName, systemprompt.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the sidebar terminal backend, its guidance and, when
// enabled, the user-terminal tools.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	return apply(ctx, config, p.wrapOpen)
}

// Apply is DSH `apply(ctx, config)` over a Schemastery-resolved config.
func Apply(ctx cordis.Context, config Config) error {
	return apply(ctx, config, nil)
}

func apply(ctx cordis.Context, config Config, wrapOpen func(openFunc) openFunc) error {
	if err := ValidateConfig(config); err != nil {
		return err
	}
	terminals, ok := cordis.Get(ctx, terminal.Key)
	controller, ok2 := cordis.Get(ctx, terminalcontroller.Key)
	policies, ok3 := cordis.Get(ctx, sandboxpolicy.Key)
	prompt, ok4 := cordis.Get(ctx, systemprompt.Key)
	if !ok || !ok2 || !ok3 || !ok4 || terminals == nil || controller == nil || policies == nil || prompt == nil {
		return errors.New("terminal-panel: required services are unavailable")
	}
	open := func(agent coreagent.Agent, request terminalcontroller.AgentTerminalRequest, signal context.Context) (PanelTerminal, error) {
		return controller.OpenForAgent(signal, agent, request)
	}
	if wrapOpen != nil {
		open = wrapOpen(open)
	}
	backend := NewPanelTerminalBackend(PanelBackendServices{
		Open: open,
		Policy: func(s *session.Session) (sandbox.SandboxExecutionPolicy, error) {
			return policies.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: s})
		},
	}, config)
	if _, err := terminals.RegisterBackend(ctx, backend); err != nil {
		return err
	}
	if _, err := prompt.Section(ctx, systemprompt.PromptSection{
		Name: "tool:pty-panel", Order: prompt.GetSectionOrder("TOOL_PTY_PANEL"), Text: GUIDANCE,
	}); err != nil {
		return err
	}
	if config.ReadUserTerminals {
		return RegisterUserTerminalTools(ctx, controller, config.MaxReadBytes)
	}
	return nil
}
