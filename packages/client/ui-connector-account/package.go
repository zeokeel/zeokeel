// Package uiconnectoraccount is the Go port of the Host half of DSH
// packages/client/ui-connector-account
// (@deepseek-ai/dsh-client-ui-connector-account): the `connectorAccounts`
// registry CLI app plugins and MCP connectors register their accounts with,
// served to the Plugins page through the `connectorAccounts` Remote. The
// browser half (src/client/**) ships as the embedded DSH build.
package uiconnectoraccount

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	internal "github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name.
const PackageName = "@deepseek-ai/dsh-client-ui-connector-account"

func init() {
	internal.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
