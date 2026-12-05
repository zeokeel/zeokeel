// Package computerusecuadrivernative is the Go port of DSH
// packages/experimental/computer-use-cua-driver-native
// (@deepseek-ai/dsh-experimental-computer-use-cua-driver-native): computer use
// through the in-process Cua Driver runtime.
//
// DSH embeds Cua Driver's native npm SDK. ZeoKeel has no Node and forbids cgo,
// so the host behaviour (catalog, tool semantics, MCP results, durable
// screenshots, cancellation, lifecycle) is kept and only the platform base is
// replaced by a Go `Backend` (see backend.go).
package computerusecuadrivernative

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-computer-use-cua-driver-native"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
