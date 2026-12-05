// Go-only: the presets' "row has no plugin yet" skip lists must not rot.
//
// `pendingPortRows` / `notPortedRows` (packages/preset/agent-preset-registry/
// mount.go) let a preset mount while a row names a package this build does not
// resolve. Once such a package is linked into apps/cli/plugins.go the row
// resolves and this test fails, prompting the entry's removal: a stale entry
// would hide a genuinely missing plugin again.

package cli

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/registry"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
)

func TestAgentPresetSkipListsDoNotRot(t *testing.T) {
	for label, rows := range map[string][]string{
		"pendingPortRows": agentpresetregistry.PendingPortRows(),
		"notPortedRows":   agentpresetregistry.NotPortedRows(),
	} {
		for _, name := range rows {
			if _, ok := registry.Lookup(name); ok {
				t.Errorf("%s is linked into this build now: remove it from %s in packages/preset/agent-preset-registry/mount.go and from the deviation table in packages/preset/agent-preset/PARITY.md", name, label)
			}
		}
	}
}
