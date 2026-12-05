// Port of DSH packages/extensions/cordis-host-runner/src/types.ts — only the
// wire shapes the stub's two Remote methods carry.
//
// The dynamic runtime types (definition requests, run attempts, invocation
// results, receipts) belong to the runner body this port does not include
// (decision D5).

package cordishostrunner

import (
	"encoding/json"
	"errors"
	"fmt"
)

// InspectMethodManifest is one model-callable read-only query exposed by an
// inspect provider.
type InspectMethodManifest struct {
	// Name is unique within its provider.
	Name string `json:"name"`
	// Description says what the query returns and when to use it.
	Description string `json:"description"`
	// InputSchema is the JSON Schema accepted by the query.
	InputSchema json.RawMessage `json:"inputSchema"`
	// OutputSchema is the JSON Schema produced by the query.
	OutputSchema json.RawMessage `json:"outputSchema"`
}

// InspectProviderManifest is the serializable directory entry for one inspect
// provider.
type InspectProviderManifest struct {
	// ID is unique within one platform.
	ID string `json:"id"`
	// Description is the capability this provider describes.
	Description string `json:"description"`
	// Methods are the provider's explicit read-only queries.
	Methods []InspectMethodManifest `json:"methods"`
}

// CordisInspectQueryRequest is the Host broadcast asking for one live Client
// inspect result (`cordis/inspect-query`, `CordisInspectQueryRequest`).
type CordisInspectQueryRequest struct {
	// RequestID is the correlation identity.
	RequestID string `json:"requestId"`
	// AgentID is the Session whose model requested the query.
	AgentID string `json:"agentId"`
	// Provider is selected from the Client manifest.
	Provider string `json:"provider"`
	// Method is selected from the provider manifest.
	Method string `json:"method"`
	// Input is the JSON query input, omitted when the method has no fields.
	Input json.RawMessage `json:"input,omitempty"`
}

// CordisInspectQueryResolved notifies every Client that a query left the
// answerable state (`cordis/inspect-query-resolved`).
type CordisInspectQueryResolved struct {
	// RequestID is the query that left the pending state.
	RequestID string `json:"requestId"`
}

// CordisInspectQueryResolution is the answer a Client sends for one pending
// query (`CordisInspectQueryResolution`): a result or a structured refusal.
type CordisInspectQueryResolution struct {
	// OK distinguishes a provider result from a refusal.
	OK bool `json:"ok"`
	// Data is the provider result, present when OK.
	Data json.RawMessage `json:"data,omitempty"`
	// Reason classifies a refusal.
	Reason string `json:"reason,omitempty"`
	// Message is the refusal text.
	Message string `json:"message,omitempty"`
}

// validate applies DSH's strict `resolution` union: a refusal names exactly one
// of five reasons.
func (r CordisInspectQueryResolution) validate() error {
	if r.OK {
		return nil
	}
	switch r.Reason {
	case InspectResolutionCancelled, InspectResolutionProviderMissing,
		InspectResolutionMethodMissing, InspectResolutionInvalidInput,
		InspectResolutionProviderError:
		return nil
	}
	if r.Reason == "" {
		return errors.New("resolution must name a refusal reason")
	}
	return fmt.Errorf("%q is not a refusal reason", r.Reason)
}

// UnmarshalJSON is DSH's strict `resolution` codec at the wire boundary
// (`CordisInspectQueryResolution`'s generated oneOf: both arms set
// `additionalProperties: false`). The success arm requires `data` and allows
// nothing else; the refusal arm requires a known `reason` and a `message` and
// allows nothing else. A member a strict codec would refuse therefore fails
// here, before any query state is consulted — decodeWire reports it as the
// same `wire field "resolution" failed boundary validation` failure.
func (r *CordisInspectQueryResolution) UnmarshalJSON(raw []byte) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil || members == nil {
		return errors.New("resolution must be a JSON object")
	}
	ok, present := members["ok"]
	if !present {
		return errors.New(`resolution must carry "ok"`)
	}
	var success bool
	if err := json.Unmarshal(ok, &success); err != nil {
		return errors.New(`"ok" must be a boolean`)
	}
	if success {
		if err := onlyMembers(members, "ok", "data"); err != nil {
			return err
		}
		data, present := members["data"]
		if !present {
			return errors.New(`a resolution result must carry "data"`)
		}
		*r = CordisInspectQueryResolution{OK: true, Data: data}
		return nil
	}
	if err := onlyMembers(members, "ok", "reason", "message"); err != nil {
		return err
	}
	var reason string
	if raw, present := members["reason"]; !present {
		return errors.New(`a resolution refusal must carry "reason"`)
	} else if err := json.Unmarshal(raw, &reason); err != nil {
		return errors.New(`"reason" must be a string`)
	}
	var message string
	if raw, present := members["message"]; !present {
		return errors.New(`a resolution refusal must carry "message"`)
	} else if err := json.Unmarshal(raw, &message); err != nil {
		return errors.New(`"message" must be a string`)
	}
	*r = CordisInspectQueryResolution{Reason: reason, Message: message}
	return r.validate()
}

// onlyMembers refuses a member the strict arm does not declare.
func onlyMembers(members map[string]json.RawMessage, allowed ...string) error {
	for key := range members {
		known := false
		for _, name := range allowed {
			if key == name {
				known = true
				break
			}
		}
		if !known {
			return fmt.Errorf("unexpected resolution member %q", key)
		}
	}
	return nil
}

// Client refusal reasons (`CordisInspectQueryResolution` failure arm).
const (
	InspectResolutionCancelled       = "cancelled"
	InspectResolutionProviderMissing = "provider-missing"
	InspectResolutionMethodMissing   = "method-missing"
	InspectResolutionInvalidInput    = "invalid-input"
	InspectResolutionProviderError   = "provider-error"
)

// CordisInspectResolveAck reports whether a Client answer claimed the
// still-pending query (`CordisInspectResolveAck`).
type CordisInspectResolveAck struct {
	// Accepted is true only for a valid success that settles the query.
	Accepted bool `json:"accepted"`
}

// InventoryRow is one stable Plugin row in the frame-wide inventory. No row is
// ever produced without the runner (D5); the type mirrors the wire shape the
// frontend's generated schema validates.
type InventoryRow struct {
	// PluginID is the stable plugin instance.
	PluginID string `json:"pluginId"`
	// AgentID is the Session that owns this plugin.
	AgentID string `json:"agentId"`
	// Packages are the immutable versions in define order.
	Packages []InventoryPackage `json:"packages"`
	// CurrentPackageID is the last package that completed activation
	// successfully.
	CurrentPackageID string `json:"currentPackageId,omitempty"`
	// NextPackageID is the package selected for a failed or in-progress
	// transition.
	NextPackageID string `json:"nextPackageId,omitempty"`
	// ActiveRun is the current activation, absent while stopped.
	ActiveRun *InventoryActiveRun `json:"activeRun,omitempty"`
	// LatestRun is the latest activation attempt, including pending approval
	// and diagnostics.
	LatestRun *RunAttempt `json:"latestRun,omitempty"`
}

// InventoryPackage is one immutable package version named by an inventory row.
type InventoryPackage struct {
	// PackageID is the immutable package version.
	PackageID string `json:"packageId"`
	// Name is the package label.
	Name string `json:"name"`
	// Purpose is the user-facing purpose.
	Purpose string `json:"purpose"`
	// HasHostHalf reports whether this version contains Host code.
	HasHostHalf bool `json:"hasHostHalf"`
	// HasClientHalf reports whether this version contains Client code.
	HasClientHalf bool `json:"hasClientHalf"`
}

// InventoryActiveRun is the activation a plugin currently runs.
type InventoryActiveRun struct {
	PluginRunID string `json:"pluginRunId"`
	PackageID   string `json:"packageId"`
}

// RunAttempt is one activation attempt (`DynamicCordisRunAttempt`).
type RunAttempt struct {
	PluginRunID string `json:"pluginRunId"`
	PackageID   string `json:"packageId"`
	// Mode is the explicit run/update intent.
	Mode string `json:"mode"`
	// Status is the current attempt state.
	Status string `json:"status"`
	// ApprovalRequestID is a pending Client activation request.
	ApprovalRequestID string `json:"approvalRequestId,omitempty"`
	// RequiresApproval reports whether the pending Client activation requires a
	// user decision.
	RequiresApproval *bool `json:"requiresApproval,omitempty"`
	// Host is the Host-half state.
	Host HalfState `json:"host"`
	// Client is the Client-half state.
	Client HalfState `json:"client"`
	// Error is the most recent failure.
	Error *RunDiagnostic `json:"error,omitempty"`
}

// HalfState is one platform half within an activation attempt.
type HalfState struct {
	// Status is the lifecycle state of this half.
	Status string `json:"status"`
	// WaitingFor lists the services still needed by a successfully created
	// Fiber.
	WaitingFor []string `json:"waitingFor"`
	// Error is the failure text for this half.
	Error string `json:"error,omitempty"`
}

// RunDiagnostic is the structured failure of an activation attempt.
type RunDiagnostic struct {
	// Phase is the stage that failed.
	Phase string `json:"phase"`
	// Message is the original failure text.
	Message string `json:"message"`
	// Stack is the original failure stack when available.
	Stack string `json:"stack,omitempty"`
	// PluginID is the stable Plugin identity.
	PluginID string `json:"pluginId"`
	// PackageID is the immutable Package identity.
	PackageID string `json:"packageId"`
	// PluginRunID is the exact attempt identity.
	PluginRunID string `json:"pluginRunId"`
}
