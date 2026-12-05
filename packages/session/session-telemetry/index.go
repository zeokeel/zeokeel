// Port of DSH packages/session/session-telemetry/src/index.ts: the
// SessionTelemetryBackend Service Definition and its outbound record
// vocabulary. Everything downstream of Emit — batching, retry, queueing, and
// loss policy — is the backend's responsibility.

package sessiontelemetry

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ServiceName is the Cordis service name (`ctx.sessionTelemetry`).
const ServiceName = "sessionTelemetry"

// Key resolves `ctx.sessionTelemetry`.
var Key = cordis.NewServiceKey[SessionTelemetryBackend](ServiceName)

// EventRecord is the `session-telemetry/record` waterfall: transform one
// outbound record before it reaches the backend. It ships NO rules of its
// own; the innermost next() passes the record through unchanged. Listeners
// stack by transforming next()'s return value; returning without next()
// replaces everything beneath. A panicking listener withholds that one record
// (fail-closed). Redaction applies to the exported copy only. Args:
// [*SessionTelemetryRecord]; listeners return a (possibly new)
// *SessionTelemetryRecord and must not mutate the one they receive.
const EventRecord = "session-telemetry/record"

// SessionTelemetrySeverity is the pre-mapped alerting severity of a record:
// "info", "warn", or "error".
type SessionTelemetrySeverity = string

// Severities.
const (
	SeverityInfo  SessionTelemetrySeverity = "info"
	SeverityWarn  SessionTelemetrySeverity = "warn"
	SeverityError SessionTelemetrySeverity = "error"
)

// Record channels.
const (
	// ChannelLedger is the session-log mirror.
	ChannelLedger = "ledger"
	// ChannelOps is an operational signal (`agent-error`, `shutdown`).
	ChannelOps = "ops"
)

// Attribute is one identity attribute; Value is a string or a number (int).
type Attribute struct {
	Key   string
	Value any
}

// Attributes are the record's identity attributes in DSH insertion order
// (JS `Record<string, string | number>`).
type Attributes []Attribute

// Get reads one attribute.
func (a Attributes) Get(key string) (any, bool) {
	for _, attribute := range a {
		if attribute.Key == key {
			return attribute.Value, true
		}
	}
	return nil, false
}

// With returns a copy with key set (replaced in place, or appended).
func (a Attributes) With(key string, value any) Attributes {
	out := make(Attributes, 0, len(a)+1)
	replaced := false
	for _, attribute := range a {
		if attribute.Key == key {
			attribute.Value = value
			replaced = true
		}
		out = append(out, attribute)
	}
	if !replaced {
		out = append(out, Attribute{Key: key, Value: value})
	}
	return out
}

// SessionTelemetrySourceEvent is the canonical envelope without data; the
// record body carries the separately redacted payload.
type SessionTelemetrySourceEvent struct {
	SessionID session.SessionID
	// Envelope is a detached copy of the event envelope (DSH member order)
	// without its `data` member.
	Envelope *sf.Object
}

// SessionTelemetryRecord is one logical record handed to a backend — the
// capture contract's whole outbound vocabulary. Ledger records mirror
// session-log events one-to-one; operational records (Channel "ops") carry
// `agent-error` and `shutdown` and have no SourceEvent.
type SessionTelemetryRecord struct {
	// SourceEvent is absent (nil) for operational records.
	SourceEvent *SessionTelemetrySourceEvent
	// Channel is ChannelLedger or ChannelOps.
	Channel string
	// Time is Unix epoch milliseconds — the source event's append time for
	// ledger records, the emission time for ops records.
	Time int64
	// Severity is the pre-mapped alerting severity.
	Severity SessionTelemetrySeverity
	// Attributes are deliberately minimal identity attributes: ledger records
	// carry session.id, session.format_version, event.type, event.seq, plus
	// optional session.cwd / session.parent_id / session.seed_length; ops
	// records carry telemetry.op, session.id, and (for agent-error) agent.id,
	// error.name, turn, step.
	Attributes Attributes
	// Body is a deep copy of the event's data (lossless JSON) for ledger
	// records, or the op payload for ops records. Never mutated after handoff.
	Body any
}

// SessionTelemetrySink is the minimum backend contract the coordinator
// requires.
type SessionTelemetrySink interface {
	// Emit hands one record to the backend's pipeline. It MUST be a
	// non-blocking enqueue: the coordinator calls it synchronously from the
	// `session/event` hot path. Panics are contained by the coordinator.
	Emit(record *SessionTelemetryRecord)
	// Shutdown forwards the fiber's disposal to the SDK: flush whatever is
	// queued and reach quiescence. Everything emitted before this call must
	// still be delivered. An error is logged as a warning and never fails
	// application teardown.
	Shutdown(c context.Context) error
}

// SessionTelemetryFlusher is the optional turn-end hint (DSH `flush?()`): a
// backend may forward it to its SDK's flush. Called fire-and-forget; it must
// not block.
type SessionTelemetryFlusher interface {
	Flush()
}

// SessionTelemetrySharingStatus is the deployment-selected session-sharing
// mode, not confirmation of SDK delivery.
type SessionTelemetrySharingStatus = string

// Sharing statuses.
const (
	SharingFull         SessionTelemetrySharingStatus = "full"
	SharingFeedbackOnly SessionTelemetrySharingStatus = "feedback-only"
	SharingDisabled     SessionTelemetrySharingStatus = "disabled"
)

// SessionTelemetryBackend is the loadable form of the backend contract: one
// implementation per context, registered under `sessionTelemetry` with
// ProvideBackend (a duplicate registration fails, Cordis' standard
// behavior). A backend composes a SessionTelemetryCoordinator to install the
// capture side.
type SessionTelemetryBackend interface {
	SessionTelemetrySink
	// Sharing is the deployment-selected sharing mode, independent of SDK
	// delivery.
	Sharing() SessionTelemetrySharingStatus
}

// ProvideBackend registers backend as `ctx.sessionTelemetry` (the DSH
// abstract Service constructor).
func ProvideBackend(ctx cordis.Context, backend SessionTelemetryBackend) (*cordis.Disposer, error) {
	return cordis.Provide(ctx, Key, backend)
}

// OnRecord registers one `session-telemetry/record` waterfall listener owned
// by ctx's fiber. next runs the rest of the chain; returning without calling
// it replaces everything beneath.
func OnRecord(ctx cordis.Context, listener func(record *SessionTelemetryRecord, next func() *SessionTelemetryRecord) *SessionTelemetryRecord) (*cordis.Disposer, error) {
	return ctx.OnWaterfall(EventRecord, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		var record *SessionTelemetryRecord
		if len(args) > 0 {
			record, _ = args[0].(*SessionTelemetryRecord)
		}
		return listener(record, func() *SessionTelemetryRecord {
			result, _ := next.Next().(*SessionTelemetryRecord)
			return result
		})
	})
}
