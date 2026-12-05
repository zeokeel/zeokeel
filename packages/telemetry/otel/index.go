// Port of DSH packages/telemetry/otel/src/index.ts.
//
// Cordis entry for independent ordinary-event and Session-log OTLP channels.

package otel

import (
	cordis "github.com/zeokeel/zeokeel-kernel"
)

// ServiceName is the Cordis service name (`ctx.otel`).
const ServiceName = "otel"

// Key resolves `ctx.otel`.
var Key = cordis.NewServiceKey[*OTel](ServiceName)

// OTel is the shared transport provider. Mounting creates no queue, identity,
// or network connection.
type OTel struct{}

// CreateEventReporter creates an independent ordinary-event channel with
// count-based batching. The injected consumer must drain it during its fiber
// disposal.
func (*OTel) CreateEventReporter(options EventLogOptions) (*EventLogReporter, error) {
	return NewEventLogReporter(options)
}

// CreateSessionLogReporter creates an independent byte-bounded Session-log
// channel. Authorization and redaction precede reporting; the consumer owns
// shutdown and its outer deadline.
func (*OTel) CreateSessionLogReporter(options SessionLogOptions) (*SessionLogReporter, error) {
	return NewSessionLogReporter(options)
}

// Plugin mounts OTel as `ctx.otel` (DSH default-exports the service class).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return ServiceName }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, &OTel{})
	return err
}
