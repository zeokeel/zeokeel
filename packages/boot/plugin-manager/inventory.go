// Port of DSH packages/host/plugin-inventory/src/index.ts#readPluginInventory
// (the entries half; the agent-preset roster of that package is a later
// stage) plus the `listPlugins` projection of
// packages/boot/plugin-manager/src/index.ts.
//
// Read-only projection of the current Loader plugin entries.

package pluginmanager

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// fiberPhases maps the kernel's FiberState to the wire phase strings DSH
// publishes; DSH maps DISPOSED to null.
var fiberPhases = map[cordis.FiberState]*string{
	cordis.Pending:   ptr("pending"),
	cordis.Loading:   ptr("loading"),
	cordis.Active:    ptr("active"),
	cordis.Failed:    ptr("failed"),
	cordis.Unloading: ptr("unloading"),
}

func ptr[T any](v T) *T { return &v }

// readPluginInventory reads the Loader directly on every call; the kernel's
// own entry and fiber state are the single lifecycle truth. Display metadata
// comes from the package lookup, and is absent when the package's files are
// not available (`packages` nil).
func readPluginInventory(l *loader.Loader, packages *appboot.PluginPackages) []PluginInfo {
	entries := []PluginInfo{}
	for _, entry := range l.Entries() {
		if entry.IsGroup() {
			continue
		}
		info := PluginInfo{
			EntryID:    entry.ID(),
			ModuleName: entry.Name(),
			Enabled:    !entry.Disabled(),
		}
		if packages != nil {
			info.Meta = metaOf(packages, entry.Name())
		}
		if fiber := entry.Fiber(); fiber != nil {
			info.FiberPhase = fiberPhases[fiber.State()]
			if fiber.State() == cordis.Failed {
				info.Diagnostic = failureText(entry)
			}
		}
		entries = append(entries, info)
	}
	return entries
}

// failureText is DSH's `(await fiber.await()).message`: the plugin's own
// activation error when the kernel kept it.
func failureText(entry *loader.Entry) string {
	if err := entry.ActivationError(); err != nil {
		return err.Error()
	}
	if fiber := entry.Fiber(); fiber != nil {
		if err := fiber.Error(); err != nil {
			return err.Error()
		}
	}
	return ""
}

// metaOf reads one module's local display metadata, or nil when the package
// files are not available or declare none.
func metaOf(packages *appboot.PluginPackages, moduleName string) *Meta {
	if packages == nil {
		return nil
	}
	read := packages.MetaOf(moduleName, "")
	if read == nil {
		return nil
	}
	return &Meta{Title: read.Title, Description: read.Description,
		Icon: read.Icon, Error: read.Error}
}
