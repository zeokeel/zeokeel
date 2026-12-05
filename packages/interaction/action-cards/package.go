// Package actioncards is the Go port of DSH packages/interaction/action-cards
// (@deepseek-ai/dsh-action-cards): optional action cards below an answer —
// the switch, card state, user actions and status notices for registered
// kinds.
package actioncards

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-action-cards"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
