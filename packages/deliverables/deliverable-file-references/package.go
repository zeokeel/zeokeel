// Package deliverablefilereferences is the Go port of DSH
// packages/deliverables/deliverable-file-references
// (@deepseek-ai/dsh-deliverable-file-references): shared model guidance for
// file links and deliverables across hosts.
package deliverablefilereferences

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-deliverable-file-references"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
