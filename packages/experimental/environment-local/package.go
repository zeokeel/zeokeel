// Package environmentlocal is the Go port of DSH
// packages/experimental/environment-local (@deepseek-ai/dsh-environment-local):
// the provider that contributes one local execution environment to the shared
// registry.
//
// DSH starts a managed Node daemon process; Go has no Node process to start, so
// the daemon runs in this process (PARITY.md).
package environmentlocal

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-environment-local"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
