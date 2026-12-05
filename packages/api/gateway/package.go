// Package gateway is the Go port of DSH packages/api/gateway
// (@deepseek-ai/dsh-api-gateway): live Typert Remote dispatch of registered
// Remote methods, the shared `/api` unary interceptor, the `/api/remote.mux`
// WebSocket stream carrier and the forwarded Remote event machinery
// (`$events`, `$events/result`). The Typert decorators/registry it consumes
// are replaced by the Go registration API in remote.go. Browser code under
// src/client/** is not ported.
package gateway

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-api-gateway"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

// Inject lists the services required before providing the Gateway. DSH
// injects `typert` and `remoteAccess`; the Go registry is in-package and
// `remoteAccess` is optional (absent = every non-owner request is denied
// with `no-allow`, DSH's answer without policies).
var Inject = []string{}

// Plugin provides `typertGateway`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ParseConfig(value)
	if err != nil {
		return err
	}
	service, err := NewTypertGatewayService(ctx, config)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}
