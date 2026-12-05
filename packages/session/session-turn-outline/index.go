// Port of DSH packages/session/session-turn-outline/src/index.ts.

package sessionturnoutline

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// Name is the Cordis plugin name.
const Name = "session-turn-outline"

// Plugin registers the `turnOutline` unit (inject sessionProjections).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements the DSH `inject`.
func (Plugin) Inject() []string { return []string{sp.ServiceName} }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := sp.Register(ctx, TurnOutlineProjectionDefinition)
	return err
}
