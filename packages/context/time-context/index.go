// Port of DSH src/index.ts: the plugin, its projection, and the pre-step
// listener that appends a durable time reading.

package timecontext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	utiltime "github.com/zeokeel/zeokeel/packages/util/time"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name used by loader diagnostics.
const Name = "time-context"

// ProjectionKey is the projection key this plugin owns.
const ProjectionKey = "timeContext"

// DefaultRefreshIntervalMs is the default minimum milliseconds between
// durable injections in one session (10 minutes).
const DefaultRefreshIntervalMs = 600_000

const maxSafeInteger = 1<<53 - 1

// Inject is the agent registry that owns pre-step processing plus the
// projection registry (DSH `inject`).
var Inject = []string{coreagent.ServiceName, sessionprojection.ServiceName}

// Config is the schemastery validation for PluginConfig.
var Config = schemastery.Object(
	schemastery.Field("timeZone", schemastery.String()),
	schemastery.Field("refreshIntervalMs", schemastery.Number()),
)

// PluginConfig is request-preparation clock formatting and append
// scheduling. Invalid values fail plugin load.
type PluginConfig struct {
	// TimeZone is the fallback display zone when the open turn has no unique
	// browser zone. Nil uses the process zone.
	TimeZone *string `json:"timeZone"`
	// RefreshIntervalMs is the minimum milliseconds between durable
	// injections in one session; nil means DefaultRefreshIntervalMs, 0
	// injects at every eligible step.
	RefreshIntervalMs *float64 `json:"refreshIntervalMs"`
}

// State is the projection state.
type State struct {
	// LastMessageTime is the time of the latest model-visible event
	// (user/assistant message, tool result), or nil.
	LastMessageTime *int64 `json:"lastMessageTime"`
	// LastInjectionTime is the time of this plugin's latest durable
	// injection, or nil.
	LastInjectionTime *int64 `json:"lastInjectionTime"`
	// LastTurnInjectionTime is the latest injection time in the open turn,
	// or nil before that turn receives one.
	LastTurnInjectionTime *int64 `json:"lastTurnInjectionTime"`
	// BrowserTurn is the latest entered turn; nil before any turn/start.
	BrowserTurn *int `json:"browserTurn"`
	// BrowserTimeZones is the distinct reported zones in encounter order;
	// validation remains request-time.
	BrowserTimeZones []string `json:"browserTimeZones"`
}

// decodeState is the zod state schema: every key present, nullable numbers,
// and a string array.
func decodeState(raw json.RawMessage) (State, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return State{}, err
	}
	for _, key := range []string{"lastMessageTime", "lastInjectionTime", "lastTurnInjectionTime", "browserTurn", "browserTimeZones"} {
		if _, ok := fields[key]; !ok {
			return State{}, fmt.Errorf("time-context state: missing %s", key)
		}
	}
	var state State
	if err := json.Unmarshal(raw, &state); err != nil {
		return State{}, err
	}
	if state.BrowserTimeZones == nil {
		return State{}, errors.New("time-context state: browserTimeZones must be an array")
	}
	return state, nil
}

func int64Ptr(value int64) *int64 { return &value }

// FoldState is the projection transition (DSH `apply`).
func FoldState(state State, event session.SessionEvent) State {
	switch event.Type {
	case session.EventTurnStart:
		data, err := session.DecodeData[session.TurnStartData](event)
		if err != nil {
			return state
		}
		turn := data.Turn
		state.LastTurnInjectionTime = nil
		state.BrowserTurn = &turn
		state.BrowserTimeZones = []string{}
		return state
	case session.EventTurnEnd:
		state.LastTurnInjectionTime = nil
		return state
	case session.EventUserMessage:
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			return state
		}
		state.LastMessageTime = int64Ptr(event.Time)
		if zone, ok := ReportedBrowserTimeZone(message); ok && state.BrowserTurn != nil && !slices.Contains(state.BrowserTimeZones, zone) {
			state.BrowserTimeZones = append(slices.Clone(state.BrowserTimeZones), zone)
		}
		if message.Source.Kind != Name {
			return state
		}
		state.LastInjectionTime = int64Ptr(event.Time)
		state.LastTurnInjectionTime = int64Ptr(event.Time)
		return state
	case session.EventAssistantMessage, session.EventToolResult:
		state.LastMessageTime = int64Ptr(event.Time)
		return state
	}
	return state
}

// Projection is the host-only projection unit.
func Projection() sessionprojection.ProjectionDefinition[State] {
	return sessionprojection.ProjectionDefinition[State]{
		Key:          ProjectionKey,
		StateVersion: 3,
		StateSchema:  decodeState,
		Init: func(session.SessionHeader, session.SessionLogOffset) State {
			return State{BrowserTimeZones: []string{}}
		},
		Apply: FoldState,
	}
}

// formatDuration formats a non-negative elapsed millisecond count as compact
// whole-second units; a backward wall-clock reading clamps to zero.
func formatDuration(elapsedMs int64) string {
	span, err := utiltime.DurationFromMilliseconds(float64(max(0, elapsedMs)))
	if err != nil {
		return "0s"
	}
	parts, err := span.Decompose()
	if err != nil {
		return "0s"
	}
	var out []string
	if parts.Days > 0 {
		out = append(out, strconv.FormatFloat(parts.Days, 'f', -1, 64)+"d")
	}
	if parts.Hours > 0 {
		out = append(out, strconv.FormatFloat(parts.Hours, 'f', -1, 64)+"h")
	}
	if parts.Minutes > 0 {
		out = append(out, strconv.FormatFloat(parts.Minutes, 'f', -1, 64)+"m")
	}
	out = append(out, strconv.FormatFloat(parts.Seconds, 'f', -1, 64)+"s")
	return strings.Join(out, " ")
}

func renderText(now int64, turn, step int, previous *int64, formatter *TimestampFormatter, timeZone string, browser BrowserTimeZoneContext) string {
	elapsed := "unavailable"
	if previous != nil {
		elapsed = formatDuration(now - *previous)
	}
	baseline := "step context"
	if step == 1 {
		baseline = "model-visible message"
	}
	return fmt.Sprintf("Time sampled while preparing turn %d, step %d: %s\n", turn, step, FormatTimestamp(now, formatter, timeZone)) +
		RenderBrowserTimeZoneContext(browser) + "\n" +
		"Elapsed since the preceding " + baseline + ": " + elapsed + "."
}

// validateRefreshInterval rejects refresh intervals that cannot represent an
// exact elapsed-millisecond threshold.
func validateRefreshInterval(value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) || math.Abs(value) > maxSafeInteger || value < 0 {
		return &TypeError{Message: "time-context: refreshIntervalMs must be a non-negative safe integer, got " + strconv.FormatFloat(value, 'g', -1, 64)}
	}
	return nil
}

// now is Date.now(); tests may replace it.
var now = func() int64 { return stdtime.Now().UnixMilli() }

// lookupEnv and readLink are the process-zone inputs; tests may replace them.
var (
	lookupEnv = os.LookupEnv
	readLink  = os.Readlink
)

// processTimeZone is the zone Intl resolves without an explicit one: ICU
// reads `TZ`, then the `/etc/localtime` link, and falls back to UTC.
func processTimeZone() string {
	if value, ok := lookupEnv("TZ"); ok {
		value = strings.TrimPrefix(value, ":")
		if value == "" {
			return "UTC"
		}
		if zone, ok := zoneFromPath(value); ok {
			return zone
		}
		if resolved := utiltime.CanonicalizeTimeZone(value); resolved.Kind == utiltime.KindAccepted {
			return resolved.TimeZone
		}
		if _, err := stdtime.LoadLocation(value); err == nil {
			return value
		}
		return "UTC"
	}
	if target, err := readLink("/etc/localtime"); err == nil {
		if zone, ok := zoneFromPath(target); ok {
			return zone
		}
	}
	return "UTC"
}

// zoneFromPath reads the zone name after a `zoneinfo/` path segment.
func zoneFromPath(path string) (string, bool) {
	path = filepath.ToSlash(path)
	index := strings.LastIndex(path, "zoneinfo/")
	if index < 0 {
		return "", false
	}
	name := path[index+len("zoneinfo/"):]
	if resolved := utiltime.CanonicalizeTimeZone(name); resolved.Kind == utiltime.KindAccepted {
		return resolved.TimeZone, true
	}
	return "", false
}

// resolveTimeZone resolves an explicit zone the way Intl accepts it: the
// canonical IANA name, else any zone the platform loads under its own name.
func resolveTimeZone(value string) (string, *stdtime.Location, error) {
	name := value
	if resolved := utiltime.CanonicalizeTimeZone(value); resolved.Kind == utiltime.KindAccepted {
		name = resolved.TimeZone
	} else if resolved.Reason == utiltime.TimeZoneUnsupported {
		return "", nil, resolved.Cause
	}
	location, err := stdtime.LoadLocation(name)
	if err != nil || name == "" || name == "Local" {
		if err == nil {
			err = errors.New("Invalid time zone specified: " + value)
		}
		return "", nil, err
	}
	return name, location, nil
}

// Plugin registers the projection and a pre-step listener.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.Plugin (DSH `inject`).
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin (DSH `apply`). It fails when the
// refresh interval is invalid or the configured time zone cannot be
// resolved.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config PluginConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	refreshIntervalMs := float64(DefaultRefreshIntervalMs)
	if config.RefreshIntervalMs != nil {
		refreshIntervalMs = *config.RefreshIntervalMs
	}
	if err := validateRefreshInterval(refreshIntervalMs); err != nil {
		return err
	}
	var requested string
	if config.TimeZone != nil {
		requested = *config.TimeZone
	} else {
		requested = processTimeZone()
	}
	fallbackTimeZone, fallbackLocation, err := resolveTimeZone(requested)
	if err != nil {
		message := "time-context: failed to resolve the system time zone"
		if config.TimeZone != nil {
			message = "time-context: invalid IANA timeZone " + jsonString(*config.TimeZone)
		}
		return fmt.Errorf("%s: %w", message, err)
	}
	var mu sync.Mutex
	formatters := map[string]*TimestampFormatter{fallbackTimeZone: {location: fallbackLocation}}
	formatterFor := func(zone string) (*TimestampFormatter, error) {
		mu.Lock()
		defer mu.Unlock()
		if existing, ok := formatters[zone]; ok {
			return existing, nil
		}
		location, err := stdtime.LoadLocation(zone)
		if err != nil {
			return nil, err
		}
		created := &TimestampFormatter{location: location}
		formatters[zone] = created
		return created, nil
	}

	handle, err := sessionprojection.Register(ctx, Projection())
	if err != nil {
		return err
	}
	interval := int64(refreshIntervalMs)
	// DSH registers this listener with `prepend: true`.
	_, err = coreagent.OnPreStepPrepend(ctx, func(c context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil || decision.Kind == coreagent.DecisionReject || c.Err() != nil {
			return decision, err
		}
		current := now()
		state := handle.StateOf(payload.Agent.Session())
		if interval > 0 {
			if last := state.LastInjectionTime; last != nil && current >= *last && current-*last < interval {
				return decision, nil
			}
		}
		previous := state.LastTurnInjectionTime
		if payload.Step == 1 {
			previous = state.LastMessageTime
		}
		browser, err := DeriveBrowserTimeZoneContext(decision.Messages, state.BrowserTimeZones)
		if err != nil {
			return decision, err
		}
		selected := fallbackTimeZone
		if browser.Kind == BrowserResolved {
			selected = browser.TimeZone
		}
		formatter, err := formatterFor(selected)
		if err != nil {
			return decision, err
		}
		text := renderText(current, payload.Turn, payload.Step, previous, formatter, selected, browser)
		source := `{"kind":` + jsonString(Name) + `,"form":"snapshot","sections":[{"name":` + jsonString(Name) + `,"text":` + jsonString(text) + `}]}`
		// Every interpolated value is a number or canonical zone name, so the
		// body cannot close the frame.
		message := llm.CreateUserMessage(
			[]llm.ContentBlock{llm.TextBlock("<system-reminder>\n" + text + "\n</system-reminder>")},
			llm.MessageSource{Kind: Name, Raw: json.RawMessage(source)},
		)
		decision.Messages = append(slices.Clone(decision.Messages), message)
		return decision, nil
	})
	return err
}
