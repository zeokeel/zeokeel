// Port of DSH packages/session/session-log-deepseek/src/types.ts: wire types
// for lossless incremental DeepSeek session-log upload.

package sessionlogdeepseek

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// EventDeliveryAccepted is the log event recording that the configured
// endpoint accepted one delivery through `throughSeq` (DSH SessionEventMap
// `session-log-deepseek/delivery-accepted`).
const EventDeliveryAccepted = "session-log-deepseek/delivery-accepted"

// DeliveryAcceptedData is the EventDeliveryAccepted payload (DSH member order).
type DeliveryAcceptedData struct {
	// SessionID is the Session identity the accepted delivery carried;
	// inherited fork markers retain the parent's id.
	SessionID session.SessionID `json:"sessionId"`
	// SessionFormatVersion is the accepted Session format generation;
	// absence identifies version 0.
	SessionFormatVersion int `json:"sessionFormatVersion"`
	// ThroughSeq is the last canonical event included in the accepted request.
	ThroughSeq session.SessionSeq `json:"throughSeq"`
}

// SessionLogUploadRequest is the request identity inspected before preparing
// a Session-log contribution.
type SessionLogUploadRequest struct {
	// SessionID is the live Session whose canonical log would be contributed.
	SessionID session.SessionID
	// Purpose is the auxiliary request classification; "" for ordinary
	// conversation requests.
	Purpose string
}

// SessionLogUploadExclusion is a synchronous, side-effect-free upload
// exclusion owned by its registering plugin: true omits the log field and its
// acceptance callback. An error (DSH: a throw) fails this contribution.
type SessionLogUploadExclusion func(request SessionLogUploadRequest) (bool, error)

// DeepSeekSessionLogWireHeader is the Session header serialized as raw JSON
// primitives on the external request wire. Empty strings / nil pointers are
// absent members.
type DeepSeekSessionLogWireHeader struct {
	Version       int
	ID            string
	CreatedAt     int64
	Cwd           string
	ParentSession string
	// SeedLength is the exact inherited prefix length; nil for an unseeded Session.
	SeedLength      *int
	Origin          string
	DelegationDepth *int
	AgentPreset     string
}

// Value is the header in DSH member order.
func (h DeepSeekSessionLogWireHeader) Value() *sf.Object {
	o := sf.NewObject("version", float64(h.Version), "id", h.ID, "createdAt", float64(h.CreatedAt))
	if h.Cwd != "" {
		o.Set("cwd", h.Cwd)
	}
	if h.ParentSession != "" {
		o.Set("parentSession", h.ParentSession)
	}
	if h.SeedLength != nil {
		o.Set("seedLength", float64(*h.SeedLength))
	}
	if h.Origin != "" {
		o.Set("origin", h.Origin)
	}
	if h.DelegationDepth != nil {
		o.Set("delegationDepth", float64(*h.DelegationDepth))
	}
	if h.AgentPreset != "" {
		o.Set("agentPreset", h.AgentPreset)
	}
	return o
}

// DeepSeekSessionLogWireEvent is one canonical event translated to raw JSON
// primitives. Surface events carry SurfaceOp (`"append"` or
// `{op:"replace",startSeq,endSeq}`); system, user, developer and tool events
// may cite SourceEventSeqs. Unrecognized ignorable records retain their opaque
// metadata verbatim (any JSON value, including null).
type DeepSeekSessionLogWireEvent struct {
	Type      string
	Seq       int
	Time      int64
	Data      sf.Value
	Ignorable bool
	// SurfaceOp is the wire surface operation (or an opaque value); meaningful
	// only when HasSurfaceOp.
	SurfaceOp    sf.Value
	HasSurfaceOp bool
	// SourceEventSeqs is the cited sources (or an opaque value); meaningful
	// only when HasSourceEventSeqs.
	SourceEventSeqs    sf.Value
	HasSourceEventSeqs bool
}

// Value is the event in DSH member order (`{...common, type, surfaceOp?,
// sourceEventSeqs?}` with common = seq, time, data, ignorable?).
func (e DeepSeekSessionLogWireEvent) Value() *sf.Object {
	o := sf.NewObject("seq", float64(e.Seq), "time", float64(e.Time), "data", e.Data)
	if e.Ignorable {
		o.Set("ignorable", true)
	}
	o.Set("type", e.Type)
	if e.HasSurfaceOp {
		o.Set("surfaceOp", e.SurfaceOp)
	}
	if e.HasSourceEventSeqs {
		o.Set("sourceEventSeqs", e.SourceEventSeqs)
	}
	return o
}

// MarshalJSON writes the event exactly as DSH JSON.stringify would.
func (e DeepSeekSessionLogWireEvent) MarshalJSON() ([]byte, error) { return sf.MarshalJS(e.Value()) }

// DeepSeekSessionLogExtension is the versioned incremental session-log field
// (`dsh_session_log`) carried by an official DeepSeek request.
type DeepSeekSessionLogExtension struct {
	// Version is always 1.
	Version int
	// SessionFormatVersion is the Session format generation represented by
	// this suffix.
	SessionFormatVersion int
	Session              DeepSeekSessionLogWireHeader
	// AfterSeq is the highest sequence durably recorded as accepted before
	// this request, or -1.
	AfterSeq int
	// ThroughSeq is the highest sequence represented by Events.
	ThroughSeq int
	// Events are the complete canonical envelopes for every sequence from
	// AfterSeq+1 through ThroughSeq.
	Events []DeepSeekSessionLogWireEvent
}

// Value is the field in DSH member order.
func (x DeepSeekSessionLogExtension) Value() *sf.Object {
	events := make([]sf.Value, len(x.Events))
	for i, event := range x.Events {
		events[i] = event.Value()
	}
	return sf.NewObject(
		"version", float64(x.Version),
		"sessionFormatVersion", float64(x.SessionFormatVersion),
		"session", x.Session.Value(),
		"afterSeq", float64(x.AfterSeq),
		"throughSeq", float64(x.ThroughSeq),
		"events", events,
	)
}

// MarshalJSON writes the field exactly as DSH JSON.stringify would.
func (x DeepSeekSessionLogExtension) MarshalJSON() ([]byte, error) { return sf.MarshalJS(x.Value()) }
