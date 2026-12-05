// Port of DSH packages/experimental/terminal-panel/src/backend.ts.
//
// Terminal registry backend whose sessions are Agent terminals in the
// Session's sidebar.

package terminalpanel

import (
	"context"
	"errors"
	"fmt"
	"math"

	terminalcontroller "github.com/zeokeel/zeokeel/packages/api/terminal-controller"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
)

// SUBAGENT_REFUSAL is the refusal for subagents, whose terminals would not
// appear where the user is looking.
const SUBAGENT_REFUSAL = "Subagents cannot open terminals because the user cannot see them; use bash for shell commands instead."

// PanelBackendServices are the services the backend reaches for each new
// terminal.
type PanelBackendServices struct {
	// Open opens an Agent terminal through the Session's terminal controller.
	Open func(agent coreagent.Agent, request terminalcontroller.AgentTerminalRequest, signal context.Context) (PanelTerminal, error)
	// Policy resolves the Session's sandbox policy, as the bash tool does.
	Policy func(session *session.Session) (sandbox.SandboxExecutionPolicy, error)
}

// StartupOptions are the startup thresholds and the bound of the returned
// startup screen.
type StartupOptions struct {
	StartupSilenceMs int64
	StartupTimeoutMs int64
	ProbeIntervalMs  int64
	MaxReadBytes     int
}

// wholeScreen reads every retained line of the screen within maxBytes.
func wholeScreen(maxBytes int) terminalcontroller.TerminalScreenRequest {
	return terminalcontroller.TerminalScreenRequest{Offset: 0, Count: int(maxSafeInteger), MaxBytes: maxBytes}
}

// Startup waits until the shell has printed, gone silent and owns the
// foreground, then renders the screen.
func Startup(t PanelTerminal, options StartupOptions, signal context.Context) (string, error) {
	if signal == nil {
		signal = context.Background()
	}
	clock := startStopwatch()
	startedAt := clock.now()
	silenceMs, probeMs := float64(options.StartupSilenceMs), float64(options.ProbeIntervalMs)
	deadline := startedAt + float64(options.StartupTimeoutMs)
	revision := t.Revision()
	// A screen printed before startup began counts as output; the revision
	// alone also advances on attachment state.
	page, err := t.Read(wholeScreen(options.MaxReadBytes))
	if err != nil {
		return "", err
	}
	changedOnce := page.Text != ""
	lastChange := startedAt
	lastProbe := math.Inf(-1)
	for {
		if signal.Err() != nil {
			return "", context.Cause(signal)
		}
		if t.Info().State != "running" {
			return "", errors.New("The terminal shell exited during startup")
		}
		current := clock.now()
		if current >= deadline {
			return "", fmt.Errorf("The terminal shell did not reach its prompt within %d ms", options.StartupTimeoutMs)
		}
		if changedOnce && current-lastChange >= silenceMs && current-lastProbe >= probeMs {
			lastProbe = current
			foreground := inspect(t)
			if t.Revision() != revision {
				revision = t.Revision()
				lastChange = clock.now()
				continue
			}
			// An unobservable foreground leaves silence as the only evidence
			// that startup files finished.
			if foreground == nil || WaitsForInput(t, foreground) {
				break
			}
			continue
		}
		wake := deadline
		if changedOnce {
			wake = math.Min(deadline, math.Max(lastChange+silenceMs, lastProbe+probeMs))
		}
		changed, err := ChangedWithin(t, revision, wake-clock.now(), signal)
		if err != nil {
			return "", err
		}
		if changed {
			revision = t.Revision()
			changedOnce = true
			lastChange = clock.now()
		}
	}
	t.Drain()
	page, err = t.Read(wholeScreen(options.MaxReadBytes))
	if err != nil {
		return "", err
	}
	return page.Text, nil
}

// closeUnpublished closes a terminal whose startup failed, unless the person
// already took it over.
func closeUnpublished(t PanelTerminal) error {
	if err := t.Close(); err != nil && !isAgentTerminalError(err, terminalcontroller.AgentTerminalUserControl) {
		return err
	}
	return nil
}

// PanelTerminalBackend opens each registry session as a sidebar terminal
// under the Session's sandbox policy.
type PanelTerminalBackend struct {
	services PanelBackendServices
	config   Config
}

// NewPanelTerminalBackend builds the backend over its services and validated
// configuration.
func NewPanelTerminalBackend(services PanelBackendServices, config Config) *PanelTerminalBackend {
	return &PanelTerminalBackend{services: services, config: config}
}

// Type implements terminal.TerminalBackend.
func (b *PanelTerminalBackend) Type() string { return b.config.BackendType }

// Spawn implements terminal.TerminalBackend.
func (b *PanelTerminalBackend) Spawn(spec terminal.TerminalBackendSpawnSpec) (terminal.TerminalBackendSession, error) {
	signal := spec.Signal
	if signal == nil {
		signal = context.Background()
	}
	if signal.Err() != nil {
		return nil, context.Cause(signal)
	}
	if spec.Owner.Session().Header().Origin == session.OriginSubagent {
		return nil, errors.New(SUBAGENT_REFUSAL)
	}
	config, services := b.config, b.services
	policy, err := services.Policy(spec.Owner.Session())
	if err != nil {
		return nil, err
	}
	title := spec.SessionID
	if spec.Name != nil {
		title = *spec.Name
	}
	request := terminalcontroller.AgentTerminalRequest{
		Title: title, Cols: config.Cols, Rows: config.Rows, Policy: policy,
		PreferredShells: config.PreferredShells, Env: config.Environment,
	}
	if spec.Cwd != nil {
		request.Cwd = *spec.Cwd
	}
	opened, err := services.Open(spec.Owner, request, signal)
	if err != nil {
		return nil, err
	}
	motd, err := Startup(opened, StartupOptions{
		StartupSilenceMs: config.StartupSilenceMs, StartupTimeoutMs: config.StartupTimeoutMs,
		ProbeIntervalMs: config.ProbeIntervalMs, MaxReadBytes: config.MaxReadBytes,
	}, signal)
	if err != nil {
		if cleanupErr := closeUnpublished(opened); cleanupErr != nil {
			return nil, terminal.NewTerminalBackendCleanupError(err, cleanupErr)
		}
		return nil, err
	}
	owner := spec.Owner
	current := func() (sandbox.SandboxExecutionPolicy, error) { return services.Policy(owner.Session()) }
	return NewPanelTerminalSession(opened, motd, sendOptions(config), PanelTerminalPolicy{Launched: policy, Current: current}), nil
}
