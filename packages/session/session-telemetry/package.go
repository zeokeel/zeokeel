// Package sessiontelemetry is the Go port of DSH
// packages/session/session-telemetry (@deepseek-ai/dsh-session-telemetry):
// the capture side of session-event reporting — the `sessionTelemetry`
// backend Service Definition, the `session-telemetry/record` redaction
// waterfall, and the SessionTelemetryCoordinator that mirrors the session
// ledger one record per event. It is a library: DSH ships no Loader entry
// for it (a backend such as session-telemetry-otel composes it).
package sessiontelemetry

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-telemetry"
