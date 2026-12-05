// Package commands is the Go port of DSH packages/interaction/commands
// (@deepseek-ai/dsh-commands): the plugin-owned human-command registry shared
// by interactive UI adapters (`ctx.commands`), its `command/run` /
// `command/done` lifecycle records, and the first-party builtin identities
// (`@deepseek-ai/dsh-commands/builtin`, builtin.go).
package commands

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-commands"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
