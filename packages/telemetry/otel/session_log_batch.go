// Port of DSH packages/telemetry/otel/src/session-log-batch.ts.
//
// Batched Session-log records: one OTLP record per contiguous per-Session
// delivery batch.

package otel

// SessionLogBatchEvent is one canonical event envelope with its separately
// redacted payload: any value that marshals to the event's JSON object (a
// session.SessionEvent, a json.RawMessage, an ordered value). Its `time`
// member supplies the record timestamp.
type SessionLogBatchEvent = any

// SessionLogBatch is one delivery batch reported as one OTLP log record. A
// batch covers a single Session's contiguous sequence range: Events are
// exactly AfterSeq+1 .. ThroughSeq with no hole.
type SessionLogBatch struct {
	// SessionID is the Session the whole range belongs to.
	SessionID string
	// FormatVersion is the Session format generation of the sequence numbers.
	FormatVersion int
	// AfterSeq is the sequence before this batch's first event.
	AfterSeq int
	// ThroughSeq is the highest sequence represented by Events.
	ThroughSeq int
	// Cwd is the Session working directory ("" = omitted).
	Cwd string
	// ParentSessionID is the parent of a seeded Session ("" = omitted).
	ParentSessionID string
	// SeedLength is the inherited prefix length of a seeded Session (nil = omitted).
	SeedLength *int
	// BatchID is the idempotency key, unique to this formed batch.
	BatchID string
	// Purpose is the delivery purpose (`conversation` today).
	Purpose string
	// Events are complete envelopes for AfterSeq+1 .. ThroughSeq.
	Events []SessionLogBatchEvent
	// SeverityNumber is the highest event severity; zero uses INFO.
	SeverityNumber SeverityNumber
}
