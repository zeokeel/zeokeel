// Port of DSH packages/subagent/subagent/src/descriptor.ts.
//
// The durable subagent-child descriptor: the versioned, model-hidden
// `subagent/descriptor` session event that identifies every session-backed
// subagent, including historical one-shot records. The manager appends each
// continuable child's descriptor during unpublished setup. Current records
// contain identity fields; model choices belong to the child's own
// `model/selection` events. Historical continuable records may also carry an
// initial route, persona, and tool restriction that cold resume reapplies.

package subagent

import (
	"fmt"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// EventDescriptor is the durable `subagent/descriptor` Session event type.
const EventDescriptor = "subagent/descriptor"

// SUBAGENT_DESCRIPTOR_VERSION is the current descriptor format version,
// stamped into every appended `subagent/descriptor` event and required
// verbatim by FoldSubagentDescriptor.
const SUBAGENT_DESCRIPTOR_VERSION = 3

// Descriptor modes.
const (
	// DescriptorOneShot is a session-backed subagent that cannot be
	// cold-resumed after its run.
	DescriptorOneShot = "one-shot"
	// DescriptorContinuable is a session-backed subagent that supports cold
	// resume.
	DescriptorContinuable = "continuable"
)

// DescriptorData is the supported durable subagent identity and optional
// continuation composition (DSH `SubagentDescriptorData` union; Mode selects
// the variant).
type DescriptorData struct {
	// Version is the descriptor format version.
	Version int `json:"version"`
	// Mode is `one-shot` or `continuable`.
	Mode string `json:"mode"`
	// Provider is the `ctx.subagents` provider name that established the
	// child.
	Provider string `json:"provider"`
	// Label is the initial delegation's short description; a continuable
	// record always carries one.
	Label string `json:"label,omitempty"`
	// AgentProvider is the resolved child `agentOptions.provider` ("" =
	// absent; historical continuable records only).
	AgentProvider string `json:"agentProvider,omitempty"`
	// AgentModel is the resolved child `agentOptions.model` ("" = absent).
	AgentModel string `json:"agentModel,omitempty"`
	// AgentReasoningEffort is the resolved reasoning effort ("" = absent).
	AgentReasoningEffort llm.ReasoningEffortID `json:"agentReasoningEffort,omitempty"`
	// Persona is the per-child persona that shadows the deployment persona on
	// resume ("" = absent).
	Persona string `json:"persona,omitempty"`
	// ToolFilter is the child tool scoping reapplied on resume (nil =
	// absent).
	ToolFilter *tools.ToolRestriction `json:"toolFilter,omitempty"`
}

// ContinuableSubagentDescriptorData is the continuable variant of
// DescriptorData (the type DSH threads through restoration).
type ContinuableSubagentDescriptorData = DescriptorData

// ContinuableDescriptorInput is the continuable identity fields before the
// writer stamps their format version.
type ContinuableDescriptorInput struct {
	Mode     string
	Provider string
	Label    string
}

var descriptorBaseKeys = []string{"version", "mode", "provider", "label"}

var oneShotDescriptorKeys = map[string]bool{
	"version": true, "mode": true, "provider": true, "label": true,
}

var continuableDescriptorKeys = map[string]bool{
	"version": true, "mode": true, "provider": true, "label": true,
	"agentProvider": true, "agentModel": true, "agentReasoningEffort": true,
	"persona": true, "toolFilter": true,
}

var toolFilterKeys = map[string]bool{"allow": true, "deny": true}

// SnapshotSubagentDescriptor builds the current continuable child identity
// record.
func SnapshotSubagentDescriptor(input ContinuableDescriptorInput) ContinuableSubagentDescriptorData {
	return DescriptorData{
		Version:  SUBAGENT_DESCRIPTOR_VERSION,
		Mode:     input.Mode,
		Provider: input.Provider,
		Label:    input.Label,
	}
}

// FoldSubagentDescriptor folds a persisted child log to its supported
// descriptor. The first `subagent/descriptor` event is authoritative — the
// establishing provider appends exactly one, so a later same-type event
// cannot rewrite the declared composition.
//
// It returns nil when the log has none or its version is not
// SUBAGENT_DESCRIPTOR_VERSION, and an error when a current-version persisted
// payload does not match its complete declared schema.
func FoldSubagentDescriptor(events []session.SessionEvent) (*DescriptorData, error) {
	for _, event := range events {
		if event.Type != EventDescriptor {
			continue
		}
		value, ok := sf.AsObject(event.Data)
		if !ok {
			return nil, fmt.Errorf("persisted subagent descriptor payload must be an object")
		}
		return parseSubagentDescriptor(value)
	}
	return nil, nil
}

// jsonRecord is the subset of an order-preserving JSON object this parser
// needs.
type jsonRecord interface {
	// Get returns the member's raw value and whether it exists.
	Get(key string) (any, bool)
	// Keys returns the member names in document order.
	Keys() []string
}

// parseSubagentDescriptor validates one persisted descriptor payload for the
// current runtime.
func parseSubagentDescriptor(value jsonRecord) (*DescriptorData, error) {
	version, ok := value.Get("version")
	if !ok {
		return nil, fmt.Errorf("persisted subagent descriptor version must be a number")
	}
	versionNumber, isNumber := numericValue(version)
	if !isNumber {
		return nil, fmt.Errorf("persisted subagent descriptor version must be a number")
	}
	if versionNumber != SUBAGENT_DESCRIPTOR_VERSION {
		return nil, nil
	}
	mode, ok := value.Get("mode")
	modeText, isText := mode.(string)
	if !ok || !isText || (modeText != DescriptorOneShot && modeText != DescriptorContinuable) {
		return nil, fmt.Errorf("persisted subagent descriptor mode must be \"one-shot\" or \"continuable\"")
	}
	keys := oneShotDescriptorKeys
	if modeText == DescriptorContinuable {
		keys = continuableDescriptorKeys
	}
	for _, key := range value.Keys() {
		if !keys[key] {
			return nil, fmt.Errorf("persisted subagent descriptor payload has unknown field %q", key)
		}
	}
	provider, ok := value.Get("provider")
	providerText, isProviderText := provider.(string)
	if !ok || !isProviderText {
		return nil, fmt.Errorf("persisted subagent descriptor provider must be a string")
	}
	descriptor := &DescriptorData{Version: SUBAGENT_DESCRIPTOR_VERSION, Mode: modeText, Provider: providerText}
	if modeText == DescriptorOneShot {
		label, err := optionalString(value, "label")
		if err != nil {
			return nil, err
		}
		descriptor.Label = label
		return descriptor, nil
	}
	label, ok := value.Get("label")
	labelText, isLabelText := label.(string)
	if !ok || !isLabelText {
		return nil, fmt.Errorf("persisted subagent descriptor label must be a string")
	}
	descriptor.Label = labelText
	for field, target := range map[string]*string{
		"agentProvider": &descriptor.AgentProvider,
		"agentModel":    &descriptor.AgentModel,
		"persona":       &descriptor.Persona,
	} {
		text, err := optionalString(value, field)
		if err != nil {
			return nil, err
		}
		*target = text
	}
	effort, err := optionalString(value, "agentReasoningEffort")
	if err != nil {
		return nil, err
	}
	descriptor.AgentReasoningEffort = llm.ReasoningEffortID(effort)
	if raw, ok := value.Get("toolFilter"); ok {
		filter, err := parseToolFilter(raw)
		if err != nil {
			return nil, err
		}
		descriptor.ToolFilter = filter
	}
	return descriptor, nil
}

// optionalString reads one optional string field from a persisted descriptor
// record.
func optionalString(value jsonRecord, key string) (string, error) {
	raw, ok := value.Get(key)
	if !ok {
		return "", nil
	}
	text, isText := raw.(string)
	if !isText {
		return "", fmt.Errorf("persisted subagent descriptor %s must be a string", key)
	}
	return text, nil
}

// optionalStringArray reads one optional string-array field from a persisted
// tool restriction.
func optionalStringArray(value jsonRecord, key string) ([]string, bool, error) {
	raw, ok := value.Get(key)
	if !ok {
		return nil, false, nil
	}
	items, isArray := raw.([]any)
	if !isArray {
		return nil, false, fmt.Errorf("persisted subagent descriptor toolFilter.%s must be an array of strings", key)
	}
	out := make([]string, len(items))
	for i, item := range items {
		text, isText := item.(string)
		if !isText {
			return nil, false, fmt.Errorf("persisted subagent descriptor toolFilter.%s must be an array of strings", key)
		}
		out[i] = text
	}
	return out, true, nil
}

// parseToolFilter validates and reconstructs a persisted tool restriction.
func parseToolFilter(raw any) (*tools.ToolRestriction, error) {
	object, ok := raw.(jsonRecord)
	if !ok {
		return nil, fmt.Errorf("persisted subagent descriptor toolFilter must be an object")
	}
	for _, key := range object.Keys() {
		if !toolFilterKeys[key] {
			return nil, fmt.Errorf("persisted subagent descriptor toolFilter has unknown field %q", key)
		}
	}
	allow, hasAllow, err := optionalStringArray(object, "allow")
	if err != nil {
		return nil, err
	}
	deny, hasDeny, err := optionalStringArray(object, "deny")
	if err != nil {
		return nil, err
	}
	if !hasAllow && !hasDeny {
		return nil, fmt.Errorf("persisted subagent descriptor toolFilter must declare allow and/or deny")
	}
	return &tools.ToolRestriction{Allow: allow, Deny: deny}, nil
}

// numericValue reads one JSON number as a float64.
func numericValue(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	}
	return 0, false
}
