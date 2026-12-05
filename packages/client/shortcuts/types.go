// Port of DSH packages/client/shortcuts/src/types.ts.

package shortcuts

import "github.com/zeokeel/zeokeel/third_party/cosmokit"

// ShortcutsConfig is the fixed shortcut sequence timing; the browser receives
// it through its synced Config.
type ShortcutsConfig struct {
	// StopSequenceMs is the maximum interval between independent Escape
	// presses for stopping a reply, in milliseconds.
	StopSequenceMs *cosmokit.Volatile `json:"stopSequenceMs"`
}
