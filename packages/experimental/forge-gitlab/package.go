// Package forgegitlab is the Go port of DSH packages/experimental/forge-gitlab
// (@deepseek-ai/dsh-forge-gitlab): the GitLab provider of the experimental forge
// registry, read and written through the GitLab CLI on the host.
package forgegitlab

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-forge-gitlab"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
