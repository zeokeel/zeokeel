// Package compactionimageoffload is the Go port of DSH
// packages/compaction/compaction-image-offload
// (@deepseek-ai/dsh-compaction-image-offload): the image offload executor
// for the compaction seam. When an image-capable route fails a request with
// `IMAGE_OFFLOAD_REQUIRED`, it records one `image/offload` decision
// selecting the oldest retained input occurrences and retries through the
// agent or compaction summary error waterfall.
package compactionimageoffload

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-compaction-image-offload"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
