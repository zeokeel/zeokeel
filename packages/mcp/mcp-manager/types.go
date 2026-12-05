// Port of DSH packages/mcp/mcp-manager/src/types.ts: per-server runtime
// status, list views, and the manager's Cordis event.

package mcpmanager

import (
	"encoding/json"
	"sort"

	mcpclient "github.com/zeokeel/zeokeel/packages/mcp/mcp-client"
)

// McpManagedServerStatus is the status of one managed server: the mcp-client
// connection status extended with manager-owned conditions — `disabled` when
// the entry requests no live instance, `failed/load` when plugin activation
// failed, and `failed/cleanup` when an instance or probe could not confirm
// closure.
type McpManagedServerStatus struct {
	State string `json:"state"`
	// Reason is set for `waiting-authorization` and for manager-owned `failed`.
	Reason string `json:"reason,omitempty"`
	// LastError is the diagnostic of the waiting/failed states.
	LastError string `json:"lastError,omitempty"`
	// Result is set for `closed` and `failed/cleanup`.
	Result *mcpclient.McpCloseResult `json:"result,omitempty"`
	// Connecting / reconnecting.
	Attempt     int     `json:"attempt,omitempty"`
	MaxAttempts int     `json:"maxAttempts,omitempty"`
	NextRetryAt float64 `json:"nextRetryAtMs,omitempty"`
	// Connected.
	ToolCount   int     `json:"toolCount,omitempty"`
	ConnectedAt float64 `json:"connectedAt,omitempty"`
}

// Manager-owned status reasons.
const (
	ReasonLoad    = "load"
	ReasonCleanup = "cleanup"
)

// StatusDisabled is the status of an entry that asks for no live instance.
var StatusDisabled = McpManagedServerStatus{State: "disabled"}

// FromConnectionStatus converts one mcp-client status into the managed union.
func FromConnectionStatus(status mcpclient.McpConnectionStatus) McpManagedServerStatus {
	converted := McpManagedServerStatus{
		State: status.State, Reason: status.Reason, LastError: status.LastError, Result: status.Result,
		Attempt: status.Attempt, MaxAttempts: status.MaxAttempts, NextRetryAt: status.NextRetryAt,
		ToolCount: status.ToolCount, ConnectedAt: status.ConnectedAt,
	}
	return converted
}

// MarshalJSON writes the fields the state discriminant selects, in DSH order.
func (s McpManagedServerStatus) MarshalJSON() ([]byte, error) {
	out := map[string]any{"state": s.State}
	order := []string{"state"}
	switch s.State {
	case "closed":
		if s.Result == nil {
			out["result"] = mcpclient.McpCloseResult{CloseConfirmed: true}
		} else {
			out["result"] = s.Result
		}
		order = append(order, "result")
	case "waiting-credentials":
		out["lastError"] = s.LastError
		order = append(order, "lastError")
	case "waiting-authorization":
		out["reason"] = s.Reason
		out["lastError"] = s.LastError
		order = append(order, "reason", "lastError")
	case "connecting":
		out["attempt"] = s.Attempt
		order = append(order, "attempt")
	case "connected":
		out["toolCount"] = s.ToolCount
		out["connectedAt"] = s.ConnectedAt
		order = append(order, "toolCount", "connectedAt")
	case "reconnecting":
		out["attempt"] = s.Attempt
		out["maxAttempts"] = s.MaxAttempts
		out["nextRetryAtMs"] = s.NextRetryAt
		out["lastError"] = s.LastError
		order = append(order, "attempt", "maxAttempts", "nextRetryAtMs", "lastError")
	case "failed":
		out["reason"] = s.Reason
		if s.Reason == ReasonCleanup && s.Result != nil {
			out["result"] = s.Result
			order = append(order, "reason", "result")
			break
		}
		if s.LastError != "" {
			out["lastError"] = s.LastError
			order = append(order, "reason", "lastError")
			break
		}
		order = append(order, "reason")
	case "disabled":
	}
	return marshalOrdered(order, out)
}

// McpManagedServerView is one managed server as a management surface lists it.
type McpManagedServerView struct {
	// Authorization is the latest explicit authorization attempt, if any.
	Authorization *mcpclient.McpOAuthAttemptView `json:"authorization,omitempty"`
	// Name is the configured `servers` key or registered name; also the
	// instance's `serverName` tool namespace.
	Name string `json:"name"`
	// Configured reports whether a configured or registered entry still exists.
	Configured bool `json:"configured"`
	// Status is the current runtime status.
	Status McpManagedServerStatus `json:"status"`
}

// MarshalJSON writes name, configured, status, then authorization (DSH order).
func (v McpManagedServerView) MarshalJSON() ([]byte, error) {
	out := map[string]any{"name": v.Name, "configured": v.Configured, "status": v.Status}
	order := []string{"name", "configured", "status"}
	if v.Authorization != nil {
		out["authorization"] = v.Authorization
		order = append(order, "authorization")
	}
	return marshalOrdered(order, out)
}

// EventStatus is `mcp-manager/status(name, status)`.
const EventStatus = "mcp-manager/status"

// marshalOrdered encodes the named fields in order, then leftovers sorted.
func marshalOrdered(order []string, values map[string]any) ([]byte, error) {
	out := make(map[string]json.RawMessage, len(values))
	for key, value := range values {
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		out[key] = encoded
	}
	buffer := make([]byte, 0, 128)
	buffer = append(buffer, '{')
	seen := map[string]bool{}
	first := true
	emit := func(key string) {
		raw, ok := out[key]
		if !ok {
			return
		}
		if !first {
			buffer = append(buffer, ',')
		}
		first = false
		encodedKey, _ := json.Marshal(key)
		buffer = append(buffer, encodedKey...)
		buffer = append(buffer, ':')
		buffer = append(buffer, raw...)
		seen[key] = true
	}
	for _, key := range order {
		emit(key)
	}
	leftovers := make([]string, 0, len(out))
	for key := range out {
		if !seen[key] {
			leftovers = append(leftovers, key)
		}
	}
	sort.Strings(leftovers)
	for _, key := range leftovers {
		emit(key)
	}
	buffer = append(buffer, '}')
	return buffer, nil
}
