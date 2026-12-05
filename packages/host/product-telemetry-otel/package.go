// Package producttelemetryotel is the Go port of DSH
// packages/host/product-telemetry-otel
// (@deepseek-ai/dsh-host-product-telemetry-otel): the `productTelemetry`
// Service, a product-analytics policy adapter that exports explicitly
// selected product usage events through the shared `otel` service's
// ordinary-event channel (OTLP/HTTP logs). Mounting alone sends nothing.
package producttelemetryotel

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-host-product-telemetry-otel"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
