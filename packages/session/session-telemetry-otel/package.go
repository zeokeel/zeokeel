// Package sessiontelemetryotel is the Go port of DSH
// packages/session/session-telemetry-otel
// (@deepseek-ai/dsh-session-telemetry-otel): the OpenTelemetry
// `sessionTelemetry` backend. It authorizes feedback-bounded capture and
// hands records to the otel Session-log reporter, one OTLP record per event
// or one per contiguous delivery batch. Nothing is sent unless a collector
// endpoint is configured (PORTING.md §7; see PARITY.md).
package sessiontelemetryotel

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-telemetry-otel"

// PackageVersion is the DSH package.json version, the OTLP scope version.
const PackageVersion = "0.2.3-alpha.3"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
