// Port of DSH packages/api/remotes/src/remote-events.ts.
//
// The one home of this application's forwarded-Host-event allowlist.

package remotes

import (
	"encoding/json"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
)

// Forwarded event modes.
const (
	ModeEmit      = "emit"
	ModeWaterfall = "waterfall"
)

// ForwardedEventEntry is one allowlisted Host event (TypertForwardableEventEntry).
type ForwardedEventEntry struct {
	Event string
	Mode  string
	// Resources are readers of the resources an `emit` payload carries; nil
	// touches the built-in `global` resource.
	Resources map[string]gateway.ResourceReader
}

// sessionIDArg reads the session id carried directly as the first argument.
func sessionIDArg(args ...any) (any, error) {
	if len(args) == 0 {
		return nil, nil
	}
	return args[0], nil
}

// sessionIDField reads `summary.sessionId` from the first argument.
func sessionIDField(args ...any) (any, error) {
	if len(args) == 0 {
		return nil, nil
	}
	switch summary := args[0].(type) {
	case map[string]any:
		return summary["sessionId"], nil
	case nil:
		return nil, fmt.Errorf("summary is undefined")
	default:
		encoded, err := json.Marshal(summary)
		if err != nil {
			return nil, err
		}
		var fields map[string]any
		if err := json.Unmarshal(encoded, &fields); err != nil {
			return nil, err
		}
		return fields["sessionId"], nil
	}
}

func session(reader gateway.ResourceReader) map[string]gateway.ResourceReader {
	return map[string]gateway.ResourceReader{"session": reader}
}

// APIRemoteForwardedEvents are the Host events this application forwards
// without renaming. An `emit` entry reaches a non-owner Peer only when access
// control allows it.
var APIRemoteForwardedEvents = []ForwardedEventEntry{
	{Event: "agent-preset/selected", Mode: ModeEmit},
	{Event: "approval/request", Mode: ModeWaterfall},
	{Event: "api-session/activity", Mode: ModeEmit, Resources: session(sessionIDArg)},
	{Event: "api-session/added", Mode: ModeEmit, Resources: session(sessionIDField)},
	{Event: "api-session/error", Mode: ModeEmit, Resources: session(sessionIDArg)},
	{Event: "api-session/removed", Mode: ModeEmit, Resources: session(sessionIDArg)},
	{Event: "api-session/status", Mode: ModeEmit, Resources: session(sessionIDArg)},
	{Event: "commands/change", Mode: ModeEmit},
	{Event: "deepseek-account/session-expired", Mode: ModeEmit},
	{Event: "deepseek-account/model-sign-in-required", Mode: ModeEmit},
	{Event: "credentials/record-updated", Mode: ModeEmit},
	{Event: "credentials/reference-updated", Mode: ModeEmit},
	{Event: "goal/activation-changed", Mode: ModeEmit},
	{Event: "cordis/request-run", Mode: ModeEmit},
	{Event: "cordis/request-run-resolved", Mode: ModeEmit},
	{Event: "cordis/dynamic-package", Mode: ModeEmit},
	{Event: "cordis/dynamic-retract", Mode: ModeEmit},
	{Event: "cordis/inspect-query", Mode: ModeEmit},
	{Event: "cordis/inspect-query-resolved", Mode: ModeEmit},
	{Event: "llm/adapters-updated", Mode: ModeEmit},
	{Event: "llm/models-updated", Mode: ModeEmit},
	{Event: "permission-presets/catalog-changed", Mode: ModeEmit},
	{Event: "plugin-manager/changed", Mode: ModeEmit},
	{Event: "plugin-manager/install-log", Mode: ModeEmit},
	{Event: "plugin-manager/install-state", Mode: ModeEmit},
	{Event: "plugin-manager/update-state", Mode: ModeEmit},
	{Event: "plugin-market/changed", Mode: ModeEmit},
	{Event: "settings/document-updated", Mode: ModeEmit},
	{Event: "schedule/changed", Mode: ModeEmit},
	{Event: "user-questions/request", Mode: ModeWaterfall},
	{Event: "web/providers-changed", Mode: ModeEmit},
}
