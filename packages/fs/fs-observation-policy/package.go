// Package fsobservationpolicy is the Go port of DSH
// packages/fs/fs-observation-policy (@deepseek-ai/dsh-fs-observation-policy):
// the event-only filesystem observation policy — observed-state,
// read-before-edit, and version-guarded write/edit/delete decided over the
// `fs/*` event gate. It registers no service.
package fsobservationpolicy

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-fs-observation-policy"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
