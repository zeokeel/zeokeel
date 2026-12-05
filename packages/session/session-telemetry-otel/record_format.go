// Port of DSH packages/session/session-telemetry-otel/src/record-format.ts.

package sessiontelemetryotel

// SessionLogRecordFormat is the OTLP record granularity selected by the
// recordFormat Config field: "per-event" or "per-batch".
type SessionLogRecordFormat = string

// Record formats.
const (
	RecordFormatPerEvent SessionLogRecordFormat = "per-event"
	RecordFormatPerBatch SessionLogRecordFormat = "per-batch"
)

// DefaultRecordFormat is one OTLP record per canonical Session event.
const DefaultRecordFormat = RecordFormatPerEvent
