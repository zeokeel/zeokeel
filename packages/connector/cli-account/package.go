// Package cliaccount is the Go port of DSH packages/connector/cli-account
// (@deepseek-ai/dsh-cli-account): the Host Service of CLI app plugins. Each
// plugin registers its third-party CLI and account once; the Service tells the
// model the CLI's absolute path in runtime context, runs the plugin's account
// operations one at a time, and shows the account on the Plugins page.
package cliaccount

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-cli-account"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
