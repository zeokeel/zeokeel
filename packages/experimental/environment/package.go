// Package environment is the Go port of DSH
// packages/experimental/environment (@deepseek-ai/dsh-environment): the
// execution environment service that runs tool-owned functions inside a
// long-lived daemon, its transport vocabulary, and the wire protocol shared
// with that daemon.
//
// DSH's default export is the EnvironmentRegistry service class, so this
// package's Loader row provides `ctx.environments` under the plugin name
// `EnvironmentRegistry`.
package environment

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-environment"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
