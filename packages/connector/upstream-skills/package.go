// Package upstreamskills is the Go port of DSH
// packages/connector/upstream-skills (@deepseek-ai/dsh-upstream-skills): the
// Host Service `ctx.upstreamSkills` that downloads the files a CLI app
// plugin's entry skill indexes from one directory of the vendor's GitHub
// repository at a pinned commit, verifies them, publishes them in the DSH
// cache, and lists the entry skill over them once they are there.
package upstreamskills

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-upstream-skills"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
