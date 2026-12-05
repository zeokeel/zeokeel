// Port of DSH packages/telemetry/otel/src/event-transport.ts.
//
// Cancellable ordinary-event HTTP exports, including retry waits and response
// reads.

package otel

import "context"

// createEventLogExporter creates a channel-owned exporter whose cancellation
// (ctx) releases requests and retry timers; shutdown also releases its owned
// HTTP agent.
func createEventLogExporter(options LogExporterOptions, ctx context.Context) LogRecordExporter {
	return newExporterBase(ctx, newHTTPSender(options, modeGot))
}
