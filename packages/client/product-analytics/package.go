// Package productanalytics is the Go port of the Host half of DSH
// packages/client/product-analytics (@deepseek-ai/dsh-client-product-analytics):
// the `productAnalytics` Remote service (Desktop product event intake), its
// static environment snapshot, and live compaction collection. Events are
// handed to the `productTelemetry` exporter, which owns the endpoint; with
// no exporter the service never activates, and with an empty endpoint the
// exporter sends nothing. The browser half (src/client/**) ships as the
// embedded DSH build.
package productanalytics

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-product-analytics"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
