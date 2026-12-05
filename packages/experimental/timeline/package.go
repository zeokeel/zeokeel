// Package timeline ports DSH @deepseek-ai/dsh-timeline (packages/experimental/timeline):
// the host half of experimental Timeline — task trees, discussions, pause and
// continue requests, and interval reports stored as Session plugin records.
// The browser half (src/client/**) is not ported.

package timeline

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH npm package name.
const PackageName = "@deepseek-ai/dsh-timeline"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
