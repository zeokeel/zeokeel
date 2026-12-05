// Port of DSH packages/mcp/mcp-client/src/types.ts, plus the transport-level
// failure vocabulary of @modelcontextprotocol/client that this package maps
// (Go has no SDK: the wire client lives in jsonrpc.go and reports these).

package mcpclient

import "encoding/json"

// McpAuthorizationReason explains why a passive OAuth connection must await
// explicit authorization: `missing` — no grant is saved at the credential
// key; `expired` — the access token expired and the grant has no refresh
// token; `binding` — the saved grant or client registration no longer matches
// the endpoint URL, `clientId`, `scope`, or issuer; `rejected` — the server or
// authorization server rejected the token or refresh; `scope` — the server
// requires a scope the grant lacks.
const (
	ReasonMissing  = "missing"
	ReasonExpired  = "expired"
	ReasonBinding  = "binding"
	ReasonRejected = "rejected"
	ReasonScope    = "scope"
)

// McpCloseResult: transport closure and local cleanup are reported
// independently.
type McpCloseResult struct {
	// CloseConfirmed is transport closure, or no transport was created.
	CloseConfirmed bool `json:"closeConfirmed"`
	// CleanupError is the cleanup failure or budget expiry, if any.
	CleanupError string `json:"cleanupError,omitempty"`
}

// Connection states (McpConnectionStatus['state']).
const (
	StateClosed               = "closed"
	StateWaitingCredentials   = "waiting-credentials"
	StateWaitingAuthorization = "waiting-authorization"
	StateConnecting           = "connecting"
	StateConnected            = "connected"
	StateReconnecting         = "reconnecting"
	StateFailed               = "failed"
)

// Terminal `failed` reasons produced by the supervisor.
const (
	FailedGaveUp             = "gave-up"
	FailedReconnectDisabled  = "reconnect-disabled"
	FailedUnclosedGeneration = "unclosed-generation"
)

// McpConnectionStatus is the runtime state of one MCP instance and its
// current connection generation (DSH McpConnectionStatus union; the state
// discriminant selects the fields that are present).
type McpConnectionStatus struct {
	State string `json:"state"`
	// Closed.
	Result *McpCloseResult `json:"result,omitempty"`
	// WaitingCredentials / WaitingAuthorization / Reconnecting (LastError) and
	// Failed (optional LastError).
	LastError string `json:"lastError,omitempty"`
	// WaitingAuthorization.
	Reason string `json:"reason,omitempty"`
	// Connecting / Reconnecting.
	Attempt int `json:"attempt,omitempty"`
	// Connected.
	ToolCount   int     `json:"toolCount,omitempty"`
	ConnectedAt float64 `json:"connectedAt,omitempty"`
	// Reconnecting.
	MaxAttempts int     `json:"maxAttempts,omitempty"`
	NextRetryAt float64 `json:"nextRetryAtMs,omitempty"`
	// Cancelled marks a connection attempt interrupted by disposal; it is not
	// published (DSH resolves readiness without a status transition).
	cancelled bool
}

// MarshalJSON writes the fields the state discriminant selects, in DSH order.
func (s McpConnectionStatus) MarshalJSON() ([]byte, error) {
	out := map[string]any{"state": s.State}
	switch s.State {
	case StateClosed:
		if s.Result != nil {
			out["result"] = s.Result
		} else {
			out["result"] = McpCloseResult{CloseConfirmed: true}
		}
	case StateWaitingCredentials, StateWaitingAuthorization:
		if s.State == StateWaitingAuthorization {
			out["reason"] = s.Reason
		}
		out["lastError"] = s.LastError
	case StateConnecting:
		out["attempt"] = s.Attempt
	case StateConnected:
		out["toolCount"] = s.ToolCount
		out["connectedAt"] = s.ConnectedAt
	case StateReconnecting:
		out["attempt"] = s.Attempt
		out["maxAttempts"] = s.MaxAttempts
		out["nextRetryAtMs"] = s.NextRetryAt
		out["lastError"] = s.LastError
	case StateFailed:
		out["reason"] = s.Reason
		if s.LastError != "" {
			out["lastError"] = s.LastError
		}
	}
	return marshalOrdered(s.order(), out)
}

// order is the DSH key order of the status object (state first, then the
// state's own fields in declaration order).
func (s McpConnectionStatus) order() []string {
	switch s.State {
	case StateClosed:
		return []string{"state", "result"}
	case StateWaitingCredentials:
		return []string{"state", "lastError"}
	case StateWaitingAuthorization:
		return []string{"state", "reason", "lastError"}
	case StateConnecting:
		return []string{"state", "attempt"}
	case StateConnected:
		return []string{"state", "toolCount", "connectedAt"}
	case StateReconnecting:
		return []string{"state", "attempt", "maxAttempts", "nextRetryAtMs", "lastError"}
	case StateFailed:
		return []string{"state", "reason", "lastError"}
	}
	return []string{"state"}
}

// McpProbeStage is the probe phase a failure is attributed to.
const (
	ProbeStageConnect = "connect"
	ProbeStageList    = "list"
)

// McpServerInfo is the server-reported identity from `initialize`.
type McpServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// McpProbeSuccess is a successful probe: negotiation and any advertised tool
// listing completed.
type McpProbeSuccess struct {
	OK         bool           `json:"ok"`
	ServerInfo *McpServerInfo `json:"serverInfo,omitempty"`
	ToolNames  []string       `json:"toolNames"`
	Truncated  bool           `json:"truncated"`
	DurationMs float64        `json:"durationMs"`
}

// McpProbeFailure is a failed probe, attributed to the stage that raised it.
type McpProbeFailure struct {
	OK         bool    `json:"ok"`
	Stage      string  `json:"stage"`
	Message    string  `json:"message"`
	DurationMs float64 `json:"durationMs"`
}

// McpProbeResult is one probe outcome with the independent cleanup result.
type McpProbeResult struct {
	Success *McpProbeSuccess
	Failure *McpProbeFailure
	Close   McpCloseResult
}

// MarshalJSON flattens the outcome and the cleanup result into the DSH wire
// object.
func (r McpProbeResult) MarshalJSON() ([]byte, error) {
	out := map[string]any{"closeConfirmed": r.Close.CloseConfirmed}
	order := []string{}
	if r.Close.CleanupError != "" {
		out["cleanupError"] = r.Close.CleanupError
	}
	if r.Success != nil {
		out["ok"] = true
		order = append(order, "ok")
		if r.Success.ServerInfo != nil {
			out["serverInfo"] = r.Success.ServerInfo
			order = append(order, "serverInfo")
		}
		out["toolNames"] = nonNilStrings(r.Success.ToolNames)
		out["truncated"] = r.Success.Truncated
		out["durationMs"] = r.Success.DurationMs
		order = append(order, "toolNames", "truncated", "durationMs")
	} else if r.Failure != nil {
		out["ok"] = false
		out["stage"] = r.Failure.Stage
		out["message"] = r.Failure.Message
		out["durationMs"] = r.Failure.DurationMs
		order = append(order, "ok", "stage", "message", "durationMs")
	}
	order = append(order, "closeConfirmed")
	if r.Close.CleanupError != "" {
		order = append(order, "cleanupError")
	}
	return marshalOrdered(order, out)
}

// OAUTH attempt phases.
const (
	PhaseStarting       = "starting"
	PhaseWaitingBrowser = "waiting-browser"
	PhaseExchanging     = "exchanging"
	PhaseCommitting     = "committing"
	PhaseAuthorized     = "authorized"
	PhaseCancelled      = "cancelled"
	PhaseFailed         = "failed"
)

// McpOAuthAttemptID identifies one authorization attempt.
type McpOAuthAttemptID string

// McpOAuthAttemptView is observable authorization state without tokens,
// client secrets, or the PKCE verifier.
type McpOAuthAttemptView struct {
	ID               McpOAuthAttemptID `json:"id"`
	Phase            string            `json:"phase"`
	AuthorizationURL string            `json:"authorizationUrl,omitempty"`
	LastError        string            `json:"lastError,omitempty"`
}

// marshalOrdered encodes the fields named by order, then any leftover keys in
// stable order. It keeps the JSON byte shape deterministic (DSH object key
// order) without a per-type encoder for every union.
func marshalOrdered(order []string, values map[string]any) ([]byte, error) {
	out := make(map[string]json.RawMessage, len(values))
	for key, value := range values {
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		out[key] = encoded
	}
	buf := make([]byte, 0, 128)
	buf = append(buf, '{')
	seen := make(map[string]bool, len(out))
	first := true
	emit := func(key string) {
		raw, ok := out[key]
		if !ok {
			return
		}
		if !first {
			buf = append(buf, ',')
		}
		first = false
		encodedKey, _ := json.Marshal(key)
		buf = append(buf, encodedKey...)
		buf = append(buf, ':')
		buf = append(buf, raw...)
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
	sortStrings(leftovers)
	for _, key := range leftovers {
		emit(key)
	}
	buf = append(buf, '}')
	return buf, nil
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
