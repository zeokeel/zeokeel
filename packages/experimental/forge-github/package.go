// Package forgegithub is the Go port of DSH
// packages/experimental/forge-github
// (@deepseek-ai/dsh-experimental-forge-github): the GitHub provider of
// `ctx.forge`, reading pull requests and GitHub Enterprise pull requests
// through the GitHub CLI on the host, and the `gh` command rule that binds pull
// requests to a Session.
package forgegithub

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-forge-github"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
