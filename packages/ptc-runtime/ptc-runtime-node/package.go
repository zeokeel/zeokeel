// Package ptcruntimenode is the Go port of DSH
// packages/ptc-runtime/ptc-runtime-node (@deepseek-ai/dsh-ptc-runtime-node):
// the Node `ctx.ptcRuntime` provider. The host side (configuration, launch,
// sandbox confinement, the newline-JSON birpc control channel, binding
// bridging, output accounting, deadlines, cancellation and retained
// environments) is Go; the child is DSH's own published runtime script
// (`lib/process.js`, embedded verbatim) run by the user's `node` found on
// PATH (PORTING.md §7). Without a supported Node the provider takes the
// PTC_RUNTIME_UNAVAILABLE path.
package ptcruntimenode

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-ptc-runtime-node"

// PackageVersion is the DSH release whose runtime script is embedded.
const PackageVersion = "0.2.3-alpha.3"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
