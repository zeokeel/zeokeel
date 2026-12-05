// Package uideliverables is the Go port of the Host half of DSH
// packages/client/ui-deliverables (@deepseek-ai/dsh-client-ui-deliverables):
// the authenticated Connection routes that serve one turn's change summary
// and one listed file's comparison, report the serving desktop's file-action
// metadata, and open declared (`deliverables/presented`) or changed workspace
// files natively after the viewed Session's filesystem verified them.
//
// The browser half (src/client/**) — the changed-files card, the delivery
// cards, the review tab, and the inline file mentions — ships unchanged as
// the embedded DSH build and enters the boot graph through
// packages/client/modules.
package uideliverables

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-ui-deliverables"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
