// Port of DSH src/index.ts.

package tmuxcontext

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name used by loader diagnostics.
const Name = "tmux-context"

// ProjectionKey is the projection key this plugin owns.
const ProjectionKey = "tmuxContext"

const maxSafeInteger = 1<<53 - 1

// Inject is the agent registry that owns pre-step processing plus the
// projection registry (DSH `inject`). `shell` is read per step and optional.
var Inject = []string{coreagent.ServiceName, sessionprojection.ServiceName}

// Config is the schemastery validation for PluginConfig.
var Config = schemastery.Object(
	schemastery.Field("refreshIntervalMs", schemastery.Number()),
)

// PluginConfig is per-turn tmux-location scheduling. Invalid values fail
// plugin load.
type PluginConfig struct {
	// RefreshIntervalMs is the minimum milliseconds between durable
	// injections in one session. Nil or 0 injects on every eligible change.
	RefreshIntervalMs *float64 `json:"refreshIntervalMs"`
}

// tmuxFields are the tab-separated tmux format fields, in query order.
// Pane/window pixel sizes are intentionally excluded.
var tmuxFields = []string{
	"#{session_name}",
	"#{window_index}",
	"#{window_name}",
	"#{pane_index}",
	"#{pane_id}",
	"#{window_active}",
	"#{pane_active}",
	"#{window_layout}",
}

// readingPrefix marks the volatile turn preamble line of a rendered reading.
const readingPrefix = "tmux location (turn "

// fieldSep is the literal two-character `\t`: tmux does not interpret C
// escapes in a format, so it is emitted verbatim and split back out here.
const fieldSep = `\t`

// TmuxLocation is the structured tmux location parsed from one
// `display-message` reading.
type TmuxLocation struct {
	SessionName  string
	WindowIndex  string
	WindowName   string
	PaneIndex    string
	PaneID       string
	WindowActive string
	PaneActive   string
	WindowLayout string
}

// TmuxCommand is the read-only query: it emits fields only when this
// process's controlling tty is the tty of the pane `$TMUX_PANE` names, so an
// inherited tmux environment reads as "not in tmux".
func TmuxCommand(processID int) string {
	format := strings.Join(tmuxFields, fieldSep)
	return strings.Join([]string{
		`[ -n "$TMUX_PANE" ] || exit 1`,
		"self_tty=$(ps -o tty= -p " + strconv.Itoa(processID) + " | tr -d ' ')",
		`[ -n "$self_tty" ] || exit 1`,
		`pane_tty=$(tmux display-message -t "$TMUX_PANE" -p '#{pane_tty}') || exit 1`,
		`[ "$pane_tty" = "/dev/$self_tty" ] || exit 1`,
		`exec tmux display-message -t "$TMUX_PANE" -p '` + format + `'`,
	}, "\n")
}

// queryTmuxLocation reads this process's tmux location through the shell
// seam, or nil when this process is not genuinely inside a tmux pane or the
// query fails. An executor rejection is contained and logged as a warning.
func queryTmuxLocation(executor shell.ShellExecutor, logger *cordis.Logger, processID int, signal context.Context) *TmuxLocation {
	result, err := run(executor, TmuxCommand(processID), signal)
	if err != nil {
		logger.Warn(fmt.Sprintf("tmux location query failed: %s; injecting no location this turn", err.Error()), nil)
		return nil
	}
	if result.ExitCode == nil || *result.ExitCode != 0 {
		return nil
	}
	line, _, _ := strings.Cut(result.Stdout.Text, "\n")
	parts := strings.Split(line, fieldSep)
	if len(parts) != len(tmuxFields) {
		return nil
	}
	if parts[4] == "" {
		return nil
	}
	return &TmuxLocation{
		SessionName:  parts[0],
		WindowIndex:  parts[1],
		WindowName:   parts[2],
		PaneIndex:    parts[3],
		PaneID:       parts[4],
		WindowActive: parts[5],
		PaneActive:   parts[6],
		WindowLayout: parts[7],
	}
}

func run(executor shell.ShellExecutor, command string, signal context.Context) (shell.ShellRunResult, error) {
	spec, err := executor.Resolve(shell.ShellExecRequest{Command: command, Signal: signal})
	if err != nil {
		return shell.ShellRunResult{}, err
	}
	execution, err := executor.Execute(spec)
	if err != nil {
		return shell.ShellRunResult{}, err
	}
	if execution == nil {
		return shell.ShellRunResult{}, errors.New("shell executor returned no execution")
	}
	return execution.Result()
}

// renderState renders the stable tmux state block compared for change
// suppression; it excludes the turn preamble.
func renderState(location *TmuxLocation) string {
	return "session " + location.SessionName + ", " +
		"window " + location.WindowIndex + " " + jsonString(location.WindowName) + ", " +
		"pane " + location.PaneIndex + " " + location.PaneID + "\n" +
		"window active=" + location.WindowActive + ", pane active=" + location.PaneActive + ", " +
		"layout " + location.WindowLayout
}

// renderReading renders the full durable reading.
func renderReading(location *TmuxLocation, turn int) string {
	return readingPrefix + strconv.Itoa(turn) + "):\n" + renderState(location)
}

// validateRefreshInterval rejects refresh intervals that cannot represent an
// exact elapsed-millisecond threshold.
func validateRefreshInterval(value *float64) error {
	if value == nil {
		return nil
	}
	v := *value
	if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) || math.Abs(v) > maxSafeInteger || v < 0 {
		return &TypeError{Message: "tmux-context: refreshIntervalMs must be a non-negative safe integer, got " + strconv.FormatFloat(v, 'g', -1, 64)}
	}
	return nil
}

// TypeError is a JS `TypeError` refusal.
type TypeError struct{ Message string }

func (e *TypeError) Error() string { return e.Message }

// ErrorName answers the JS constructor name.
func (e *TypeError) ErrorName() string { return "TypeError" }

// Reading is the projection state: the stable state block of this plugin's
// latest durable injection and its time; nil when the session has none.
type Reading struct {
	State string `json:"state"`
	Time  int64  `json:"time"`
}

func decodeReading(raw json.RawMessage) (*Reading, error) {
	if string(bytes.TrimSpace(raw)) == "null" {
		return nil, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if _, ok := fields["state"]; !ok {
		return nil, errors.New("tmux-context state: missing state")
	}
	if _, ok := fields["time"]; !ok {
		return nil, errors.New("tmux-context state: missing time")
	}
	var reading Reading
	if err := json.Unmarshal(raw, &reading); err != nil {
		return nil, err
	}
	return &reading, nil
}

// FoldReading is the projection transition (DSH `apply`). Scanning durable
// events keeps the schedule across compaction and resumed processes.
func FoldReading(state *Reading, event session.SessionEvent) *Reading {
	if event.Type != session.EventUserMessage {
		return state
	}
	message, err := session.DecodeData[llm.Message](event)
	if err != nil || message.Source.Kind != Name {
		return state
	}
	if len(message.Content) == 0 || message.Content[0].Type != llm.BlockText {
		return state
	}
	text := message.Content[0].Text
	stable := ""
	if _, rest, ok := strings.Cut(text, "\n"); ok {
		stable = rest
	}
	return &Reading{State: stable, Time: event.Time}
}

// Projection is the host-only projection unit.
func Projection() sessionprojection.ProjectionDefinition[*Reading] {
	return sessionprojection.ProjectionDefinition[*Reading]{
		Key:          ProjectionKey,
		StateVersion: 1,
		StateSchema:  decodeReading,
		Init:         func(session.SessionHeader, session.SessionLogOffset) *Reading { return nil },
		Apply:        FoldReading,
	}
}

// now is Date.now(); tests may replace it.
var now = func() int64 { return stdtime.Now().UnixMilli() }

// Plugin registers the projection and a pre-step listener.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.Plugin (DSH `inject`).
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin (DSH `apply`). It fails when the
// refresh interval is invalid.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config PluginConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	if err := validateRefreshInterval(config.RefreshIntervalMs); err != nil {
		return err
	}
	var interval int64
	if config.RefreshIntervalMs != nil {
		interval = int64(*config.RefreshIntervalMs)
	}
	handle, err := sessionprojection.Register(ctx, Projection())
	if err != nil {
		return err
	}
	// DSH registers this listener with `prepend: true`.
	_, err = coreagent.OnPreStepPrepend(ctx, func(c context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil || decision.Kind == coreagent.DecisionReject || c.Err() != nil || payload.Step != 1 {
			return decision, err
		}
		executor, ok := cordis.Get(ctx, shell.Key)
		if !ok || executor == nil {
			return decision, nil
		}
		previous := handle.StateOf(payload.Agent.Session())
		if interval > 0 && previous != nil {
			current := now()
			if current >= previous.Time && current-previous.Time < interval {
				return decision, nil
			}
		}
		location := queryTmuxLocation(executor, ctx.Logger(), os.Getpid(), c)
		if location == nil {
			return decision, nil
		}
		state := renderState(location)
		if previous != nil && previous.State == state {
			return decision, nil
		}
		text := renderReading(location, payload.Turn)
		source := `{"kind":` + jsonString(Name) + `,"form":"snapshot","sections":[{"name":` + jsonString(Name) + `,"text":` + jsonString(text) + `}]}`
		message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: Name, Raw: json.RawMessage(source)})
		decision.Messages = append([]llm.Message{message}, slices.Clone(decision.Messages)...)
		return decision, nil
	})
	return err
}

// jsonString is JSON.stringify of one string (no HTML escaping).
func jsonString(value string) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return strings.TrimSuffix(buffer.String(), "\n")
}
