// Package otel is the Go port of DSH packages/telemetry/otel
// (@deepseek-ai/dsh-otel): the shared `otel` service that creates independent
// OTLP/HTTP JSON log channels — count-batched ordinary events and
// byte-bounded Session logs. Mounting creates no queue, identity, or network
// connection and sends nothing; a consumer creates a channel with an explicit
// collector URL.
//
// The OpenTelemetry JS SDK (sdk-logs, otlp-exporter-base, otlp-transformer)
// is not available in Go without a new dependency, so the pieces this package
// uses are hand-written: the OTLP JSON logs serializer (otlp_json.go), the
// batch processors, and a net/http transport. See PARITY.md.
package otel

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-otel"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
