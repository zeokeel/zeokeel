// Port of DSH packages/api/session-controller/src/types.ts, restricted to the
// browser-safe request, result and lifecycle vocabulary of the Remote methods
// this package implements: `session/list`, `session/control` and
// `session/modelCatalog`. The request/result types of the not-yet-ported
// methods (`create`, `prompt`, `page`, ...) are not declared until their
// Remote methods land; see PARITY.md.

package sessioncontroller

import (
	"bytes"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// SessionListRequest is the Session list request (DSH `SessionListRequest`).
// `cursor` is reserved for a future paged listing and ignored by the Host.
type SessionListRequest struct {
	Cursor *string `json:"cursor,omitempty"`
}

// SessionListValue is one Session list response (DSH `SessionListValue`).
type SessionListValue struct {
	Items []SessionSummary `json:"items"`
}

// SessionSummary is one Session list entry. Member order is DSH's object
// literal order in `summaryFor`/`summarizeCold`.
type SessionSummary struct {
	// SessionID is the Session identity.
	SessionID session.SessionID `json:"sessionId"`
	// UpdatedAt is max(createdAt, last human prompt time) in epoch
	// milliseconds.
	UpdatedAt int64 `json:"updatedAt"`
	// AgentAvailable reports whether this Session currently owns a live
	// Agent.
	AgentAvailable bool `json:"agentAvailable"`
	// FormatStatus is `current` for attached Sessions, otherwise the
	// persistence format status when reported.
	FormatStatus string `json:"formatStatus,omitempty"`
	// Running reports whether the owning Agent is running.
	Running bool `json:"running"`
	// Blank reports whether the conversation has not started.
	Blank bool `json:"blank"`
	// ParentSessionID is the direct creator of a subagent Session or the
	// source of a side conversation ("" = absent).
	ParentSessionID session.SessionID `json:"parentSessionId,omitempty"`
	// Origin is the coarse product classification ("" = ordinary Session).
	Origin session.SessionOrigin `json:"origin,omitempty"`
	// Cwd is the recorded working directory ("" = absent).
	Cwd string `json:"cwd,omitempty"`
	// Projections are the summary projection hints when a source served
	// them.
	Projections *SessionProjectionHints `json:"projections,omitempty"`
}

// ProjectionHintsKind names the sequence space of a hints block's watermark.
type ProjectionHintsKind string

// Hints block kinds (DSH `SessionProjectionHints['kind']`).
const (
	// HintsSequenced: the live registry produced the block for an attached
	// Session.
	HintsSequenced ProjectionHintsKind = "sequenced"
	// HintsCached: a header-only listing viewed the block from the persisted
	// projection cache.
	HintsCached ProjectionHintsKind = "cached"
)

// SessionProjectionHints is the summary wire values a Session list row
// carries. `kind` and `asOfSeq` are independent facts: `kind` says which
// sequence space `asOfSeq` belongs to, and therefore how a client may merge
// the block; `asOfSeq` is the producer's watermark in that space.
type SessionProjectionHints struct {
	// Kind is the sequence space of AsOfSeq.
	Kind ProjectionHintsKind `json:"kind"`
	// AsOfSeq is the watermark of the block in the space named by Kind.
	AsOfSeq int `json:"asOfSeq"`
	// Values are the provider-validated summary values in the block; omitted
	// keys remain unknown. Members keep projection registration order.
	Values SessionProjectionValues `json:"values"`
}

// SessionProjectionBaseline is the complete projection values at an exact
// Session event cursor (DSH `SessionProjectionBaseline`).
type SessionProjectionBaseline struct {
	// AsOfSeq is the seq of the last event every value reflects.
	AsOfSeq int `json:"asOfSeq"`
	// Values are the provider-validated values; omitted keys are absent
	// capabilities at this cut.
	Values SessionProjectionValues `json:"values"`
}

// SessionProjectionValues is an ordered map of projection key to
// provider-validated wire value. DSH carries a plain object whose member
// order is projection registration order; a Go map has no order, so this
// type encodes its members in the order they were added (see
// `orderedProjectionValues`).
type SessionProjectionValues struct {
	members []projectionMember
}

type projectionMember struct {
	key   sp.ProjectionKey
	value any
}

// Set appends one member, replacing an existing key in place.
func (v *SessionProjectionValues) Set(key sp.ProjectionKey, value any) {
	for i := range v.members {
		if v.members[i].key == key {
			v.members[i].value = value
			return
		}
	}
	v.members = append(v.members, projectionMember{key: key, value: value})
}

// Get reads one member.
func (v SessionProjectionValues) Get(key sp.ProjectionKey) (any, bool) {
	for _, member := range v.members {
		if member.key == key {
			return member.value, true
		}
	}
	return nil, false
}

// Len is the number of members.
func (v SessionProjectionValues) Len() int { return len(v.members) }

// Keys lists the member keys in wire order.
func (v SessionProjectionValues) Keys() []sp.ProjectionKey {
	keys := make([]sp.ProjectionKey, len(v.members))
	for i, member := range v.members {
		keys[i] = member.key
	}
	return keys
}

// MarshalJSON writes the object with members in insertion order
// (`JSON.stringify`).
func (v SessionProjectionValues) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, member := range v.members {
		if i > 0 {
			out.WriteByte(',')
		}
		key, err := marshalJSText(string(member.key))
		if err != nil {
			return nil, err
		}
		out.Write(key)
		out.WriteByte(':')
		value, err := marshalJSValue(member.value)
		if err != nil {
			return nil, err
		}
		out.Write(value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// mapSessionProjectionValues projects a registry snapshot's values into wire
// order: every member of `values`, ordered by `order` (the registry's
// registration order), with members unknown to `order` appended in map-sorted
// order for determinism.
func mapSessionProjectionValues(values sp.SessionProjectionValues, order []sp.ProjectionKey) SessionProjectionValues {
	out := SessionProjectionValues{}
	if values == nil {
		return out
	}
	seen := map[sp.ProjectionKey]bool{}
	for _, key := range order {
		value, ok := values[key]
		if !ok {
			continue
		}
		out.Set(key, value)
		seen[key] = true
	}
	if len(seen) == len(values) {
		return out
	}
	rest := make([]sp.ProjectionKey, 0, len(values)-len(seen))
	for key := range values {
		if !seen[key] {
			rest = append(rest, key)
		}
	}
	sortProjectionKeys(rest)
	for _, key := range rest {
		out.Set(key, values[key])
	}
	return out
}

// SessionProjectionUpdateChange is one entry of a projection change: a
// client-visible key whose view the event changed, with its new value.
type SessionProjectionUpdateChange struct {
	// Key is the projection key.
	Key sp.ProjectionKey `json:"key"`
	// Val is the key's new schema-validated value.
	Val any `json:"val"`
}

// SessionControlBaseline is the opening frame's value (DSH
// `SessionControlBaseline`).
type SessionControlBaseline struct {
	// Projections is one block per live Session, in Session store order.
	Projections SessionProjectionBlocks `json:"projections"`
}

// SessionProjectionBlocks is an ordered map of Session identity to projection
// baseline. DSH builds it with `Object.create(null)` and assigns in Session
// order; the order is preserved here.
type SessionProjectionBlocks struct {
	members []sessionBlockMember
}

type sessionBlockMember struct {
	id    session.SessionID
	value SessionProjectionBaseline
}

// Set appends one Session block, replacing an existing identity in place.
func (b *SessionProjectionBlocks) Set(id session.SessionID, value SessionProjectionBaseline) {
	for i := range b.members {
		if b.members[i].id == id {
			b.members[i].value = value
			return
		}
	}
	b.members = append(b.members, sessionBlockMember{id: id, value: value})
}

// Len is the number of blocks.
func (b SessionProjectionBlocks) Len() int { return len(b.members) }

// Keys lists the Session identities in wire order.
func (b SessionProjectionBlocks) Keys() []session.SessionID {
	keys := make([]session.SessionID, len(b.members))
	for i, member := range b.members {
		keys[i] = member.id
	}
	return keys
}

// Get reads one Session's block.
func (b SessionProjectionBlocks) Get(id session.SessionID) (SessionProjectionBaseline, bool) {
	for _, member := range b.members {
		if member.id == id {
			return member.value, true
		}
	}
	return SessionProjectionBaseline{}, false
}

// Delete removes one Session's block, keeping the order of the rest.
func (b *SessionProjectionBlocks) Delete(id session.SessionID) {
	members := b.members[:0]
	for _, member := range b.members {
		if member.id != id {
			members = append(members, member)
		}
	}
	b.members = members
}

// MarshalJSON writes the object in insertion order.
func (b SessionProjectionBlocks) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, member := range b.members {
		if i > 0 {
			out.WriteByte(',')
		}
		key, err := marshalJSText(string(member.id))
		if err != nil {
			return nil, err
		}
		out.Write(key)
		out.WriteByte(':')
		value, err := marshalJSValue(member.value)
		if err != nil {
			return nil, err
		}
		out.Write(value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// SessionControlFrame is one frame of the Host-wide live control stream:
// exactly one `baseline` followed by `projection` replacements.
type SessionControlFrame interface{ controlFrame() }

// SessionControlBaselineFrame opens a control generation.
type SessionControlBaselineFrame struct {
	// Type is always `baseline`.
	Type string `json:"type"`
	// Value is the complete baseline.
	Value SessionControlBaseline `json:"value"`
}

// SessionControlProjectionFrame is one projection change set.
type SessionControlProjectionFrame struct {
	// Type is always `projection`.
	Type string `json:"type"`
	// SessionID is the Session whose event caused the changes.
	SessionID session.SessionID `json:"sessionId"`
	// Seq is the seq of the committed event.
	Seq int `json:"seq"`
	// Changes are one entry per changed client-visible key, in registration
	// order.
	Changes []SessionProjectionUpdateChange `json:"changes"`
}

func (SessionControlBaselineFrame) controlFrame()   {}
func (SessionControlProjectionFrame) controlFrame() {}

// NewControlBaselineFrame builds the opening frame.
func NewControlBaselineFrame(value SessionControlBaseline) SessionControlFrame {
	return SessionControlBaselineFrame{Type: "baseline", Value: value}
}

// NewControlProjectionFrame builds one replacement frame.
func NewControlProjectionFrame(id session.SessionID, seq int, changes []SessionProjectionUpdateChange) SessionControlFrame {
	return SessionControlProjectionFrame{Type: "projection", SessionID: id, Seq: seq, Changes: changes}
}

// ModelSelection is the complete model selection for one Session (DSH
// `ModelSelection`).
type ModelSelection struct {
	// Provider is the registered provider route.
	Provider string `json:"provider"`
	// Model is the provider-owned model id.
	Model string `json:"model"`
	// ReasoningEffort is the adapter-owned reasoning effort; "" means
	// provider/default behavior (DSH: absent).
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
}

// ModelReasoningEffort is one adapter-owned reasoning effort for an exact
// model route.
type ModelReasoningEffort struct {
	// ID is the effort identity.
	ID string `json:"id"`
	// Name is the display name.
	Name string `json:"name"`
	// Description is the optional routing explanation.
	Description string `json:"description,omitempty"`
}

// ModelReasoning is selectable reasoning metadata for one exact model route.
type ModelReasoning struct {
	// Efforts are the selectable efforts, least to greatest.
	Efforts []ModelReasoningEffort `json:"efforts"`
	// DefaultEffort is the adapter-owned default effort ("" = absent).
	DefaultEffort string `json:"defaultEffort,omitempty"`
}

// ModelCatalogModel is one model displayed inside its provider group.
type ModelCatalogModel struct {
	// ID is the provider-owned model id.
	ID string `json:"id"`
	// Name is the display name.
	Name string `json:"name"`
	// Description is the optional model description.
	Description string `json:"description,omitempty"`
	// Reasoning is the optional reasoning metadata.
	Reasoning *ModelReasoning `json:"reasoning,omitempty"`
	// Badge is the provider-authored label shown beside the name.
	Badge *llm.LlmModelBadge `json:"badge,omitempty"`
}

// ModelProviderGroup is one provider and its successfully loaded model
// catalog.
type ModelProviderGroup struct {
	// ID is the provider route.
	ID string `json:"id"`
	// Name is the provider display name.
	Name string `json:"name"`
	// Models are the provider's catalog models.
	Models []ModelCatalogModel `json:"models"`
}

// ModelCatalogFailure is one provider whose model catalog lookup failed.
type ModelCatalogFailure struct {
	// ID is the provider route.
	ID string `json:"id"`
	// Name is the provider display name.
	Name string `json:"name"`
	// Message is the failure text.
	Message string `json:"message"`
}

// ModelCatalog is the Host-generation model catalog and the default used by
// unconfigured Sessions.
type ModelCatalog struct {
	// Default is the deployment default model selection.
	Default ModelSelection `json:"default"`
	// RoutableProviders are the provider routes with at least one currently
	// available catalog model.
	RoutableProviders []string `json:"routableProviders"`
	// Groups are the successful non-empty provider groups.
	Groups []ModelProviderGroup `json:"groups"`
	// Failures are the isolated provider failures.
	Failures []ModelCatalogFailure `json:"failures"`
}
