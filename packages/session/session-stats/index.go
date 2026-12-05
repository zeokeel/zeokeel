// Port of DSH packages/session/session-stats/src/index.ts.
//
// Function plugin registering the `sessionStats` projection unit; the
// registration is an effect on this plugin's fiber, so unloading removes the key.

package sessionstats

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// Name is the Cordis plugin name.
const Name = "session-stats"

// Plugin registers the `sessionStats` unit (inject sessionProjections).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements the DSH `inject`.
func (Plugin) Inject() []string { return []string{sp.ServiceName} }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := sp.Register(ctx, SessionStatsProjectionDefinition)
	return err
}
