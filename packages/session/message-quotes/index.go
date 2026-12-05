// Port of DSH packages/session/message-quotes/src/index.ts: the Host entry
// for the browser quotation plugin, which registers nothing on the host.

package messagequotes

import cordis "github.com/zeokeel/zeokeel-kernel"

// Plugin is the empty Host entry (DSH `export function apply(): void {}`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Activate implements cordis.Plugin; the Host half registers nothing.
func (Plugin) Activate(cordis.Context, cordis.Value) error { return nil }
