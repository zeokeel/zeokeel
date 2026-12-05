// Port of DSH packages/experimental/frame-forwarding/src/types.ts.
//
// Browser-safe frame-forwarding values: channel identity and state, viewports,
// frame metadata, and the `frameForwarding` Remote. Union types are structs
// with a discriminating field and a MarshalJSON that writes exactly the keys
// of the active variant, in DSH's declaration order.

package frameforwarding

import (
	"bytes"
	"encoding/json"
)

// FrameRxID is the Host-issued identity of one receive channel; valid until
// the channel closes (DSH `FrameRxId`).
type FrameRxID string

// FrameConnectionID is the identity of a channel's producer connection (DSH
// `FrameConnectionId`, a JSON number).
type FrameConnectionID int64

// FrameForwardingViewport is the physical size and display state of one
// viewport version; frames of another `version` are discarded. Numbers stay
// JSON numbers until validated (DSH receives untrusted values over Remote).
type FrameForwardingViewport struct {
	Version           float64 `json:"version"`
	Width             float64 `json:"width"`
	Height            float64 `json:"height"`
	DeviceScaleFactor float64 `json:"deviceScaleFactor"`
	Visible           bool    `json:"visible"`
}

// FrameForwardingFrameMetadata is the identity of one delivered frame, carried
// as the Desktop shared-texture metadata; `generation` is the viewport version
// the producer rendered for, and `connectionId` the producer connection that
// rendered it.
type FrameForwardingFrameMetadata struct {
	Rx           FrameRxID         `json:"rx"`
	ConnectionID FrameConnectionID `json:"connectionId"`
	// RequestID is the producer-echoed correlation identifier chosen by the
	// requesting feature.
	RequestID  string  `json:"requestId"`
	FrameID    float64 `json:"frameId"`
	Generation float64 `json:"generation"`
	Revision   float64 `json:"revision"`
	Width      float64 `json:"width"`
	Height     float64 `json:"height"`
}

// FrameForwardingCapabilities is the native frame support of the running
// Host. Reason explains `supported: false` for diagnostics; its values are not
// a closed set, so consumers branch only on Supported.
type FrameForwardingCapabilities struct {
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty"`
}

// FrameChannelCloseCause is why a channel closed: `closed` (its owner closed
// it, or its producer disconnected with a goodbye), `lost` (Desktop could no
// longer account for a presented frame), or `failed` (its receiver stopped
// accepting producers, or its producer connection ended without a goodbye).
type FrameChannelCloseCause string

// The close causes.
const (
	CauseClosed FrameChannelCloseCause = "closed"
	CauseLost   FrameChannelCloseCause = "lost"
	CauseFailed FrameChannelCloseCause = "failed"
)

// FrameChannelState is the producer state of one channel: `idle` (no producer
// has connected yet), `connected` (connection ConnectionID serves the channel,
// and ViewportVersion is the newest viewport it acknowledged), or `closed`
// (terminal, with its cause).
type FrameChannelState struct {
	// State is `idle`, `connected`, or `closed`.
	State        string
	ConnectionID FrameConnectionID
	// ViewportVersion is nil until the connection acknowledged a viewport.
	ViewportVersion *float64
	Cause           FrameChannelCloseCause
	Reason          string
}

// MarshalJSON writes the keys of the active variant.
func (s FrameChannelState) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(`{"state":`)
	writeJSON(&b, s.State)
	switch s.State {
	case "connected":
		b.WriteString(`,"connectionId":`)
		writeJSON(&b, s.ConnectionID)
		if s.ViewportVersion != nil {
			b.WriteString(`,"viewportVersion":`)
			writeJSON(&b, *s.ViewportVersion)
		}
	case "closed":
		b.WriteString(`,"cause":`)
		writeJSON(&b, s.Cause)
		b.WriteString(`,"reason":`)
		writeJSON(&b, s.Reason)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// UnmarshalJSON reads any variant.
func (s *FrameChannelState) UnmarshalJSON(data []byte) error {
	var wire struct {
		State           string                 `json:"state"`
		ConnectionID    FrameConnectionID      `json:"connectionId"`
		ViewportVersion *float64               `json:"viewportVersion"`
		Cause           FrameChannelCloseCause `json:"cause"`
		Reason          string                 `json:"reason"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*s = FrameChannelState{State: wire.State, ConnectionID: wire.ConnectionID, ViewportVersion: wire.ViewportVersion,
		Cause: wire.Cause, Reason: wire.Reason}
	return nil
}

// FrameFailureSource is where a frame failed: `producer` (the producer
// reported a rendering failure or sent an invalid message or frame) or
// `presentation` (Desktop could not present a frame the producer delivered).
type FrameFailureSource string

// The failure sources.
const (
	SourceProducer     FrameFailureSource = "producer"
	SourcePresentation FrameFailureSource = "presentation"
)

// FrameChannelSnapshot is one channel's state with the Host sequence number it
// was published under.
type FrameChannelSnapshot struct {
	Rx FrameRxID `json:"rx"`
	// Sequence increases with every state the Host publishes; within one
	// subscription a higher number is newer.
	Sequence int64             `json:"sequence"`
	Channel  FrameChannelState `json:"channel"`
}

// FrameForwardingEvent is one item of the `frameForwarding` event stream:
// `snapshot` (the state of each channel), `state` (one channel's state), or
// `error` (a frame of connection ConnectionID failed at Source).
type FrameForwardingEvent struct {
	// Kind is `snapshot`, `state`, or `error`.
	Kind string
	// Channels are the snapshot entries.
	Channels []FrameChannelSnapshot
	// Rx, Sequence and Channel describe a `state`; Rx also names an `error`'s
	// channel.
	Rx       FrameRxID
	Sequence int64
	Channel  FrameChannelState
	// ConnectionID, Source, RequestID and Error describe an `error`.
	ConnectionID FrameConnectionID
	Source       FrameFailureSource
	// RequestID names the frame's request when the failure concerns one frame.
	RequestID *string
	Error     string
}

// StateEvent is the `state` event of one snapshot entry.
func StateEvent(entry FrameChannelSnapshot) FrameForwardingEvent {
	return FrameForwardingEvent{Kind: "state", Rx: entry.Rx, Sequence: entry.Sequence, Channel: entry.Channel}
}

// MarshalJSON writes the keys of the active variant.
func (e FrameForwardingEvent) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(`{"kind":`)
	writeJSON(&b, e.Kind)
	switch e.Kind {
	case "snapshot":
		b.WriteString(`,"channels":`)
		channels := e.Channels
		if channels == nil {
			channels = []FrameChannelSnapshot{}
		}
		writeJSON(&b, channels)
	case "state":
		b.WriteString(`,"rx":`)
		writeJSON(&b, e.Rx)
		b.WriteString(`,"sequence":`)
		writeJSON(&b, e.Sequence)
		b.WriteString(`,"channel":`)
		writeJSON(&b, e.Channel)
	case "error":
		b.WriteString(`,"rx":`)
		writeJSON(&b, e.Rx)
		b.WriteString(`,"connectionId":`)
		writeJSON(&b, e.ConnectionID)
		b.WriteString(`,"source":`)
		writeJSON(&b, e.Source)
		if e.RequestID != nil {
			b.WriteString(`,"requestId":`)
			writeJSON(&b, *e.RequestID)
		}
		b.WriteString(`,"error":`)
		writeJSON(&b, e.Error)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// FrameViewportResult is the outcome of one renderer viewport: applied by
// connection ConnectionID, or not applied for Reason `no-producer` or
// `stale-viewport` (with the Host's retained CurrentVersion).
type FrameViewportResult struct {
	Applied        bool
	ConnectionID   FrameConnectionID
	Reason         string
	CurrentVersion float64
}

// MarshalJSON writes the keys of the active variant.
func (r FrameViewportResult) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	if r.Applied {
		b.WriteString(`{"applied":true,"connectionId":`)
		writeJSON(&b, r.ConnectionID)
	} else {
		b.WriteString(`{"applied":false,"reason":`)
		writeJSON(&b, r.Reason)
		if r.Reason == "stale-viewport" {
			b.WriteString(`,"currentVersion":`)
			writeJSON(&b, r.CurrentVersion)
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func writeJSON(b *bytes.Buffer, value any) {
	encoded, err := json.Marshal(value)
	if err != nil {
		b.WriteString("null")
		return
	}
	b.Write(encoded)
}
