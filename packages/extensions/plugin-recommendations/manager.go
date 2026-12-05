// Go-only seam: the plugin manager operations this package uses.
//
// DSH reads `ctx.pluginManager` as a concrete service. Go's plugin manager is
// a concrete struct too, but a test needs to control the profile listing and
// the change outcomes without a real profile directory, so this package reads
// the service named `pluginManager` and type-asserts it to this interface
// (which `*pluginmanager.PluginManager` satisfies). See PARITY.md.

package pluginrecommendations

import (
	"context"
	"encoding/json"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
)

// Manager is the slice of `pluginManager` this package drives.
type Manager interface {
	// ListBundles lists the profile's bundles and the Official catalog.
	ListBundles() ([]pluginmanager.BundleInfo, error)
	// SetBundleEnabled selects or deselects one bundle in the profile.
	SetBundleEnabled(name string, enabled bool) (pluginmanager.ChangeResult, error)
	// InstallBundle installs one package spec.
	InstallBundle(spec string, options *pluginmanager.InstallBundleOptions) (pluginmanager.ChangeResult, error)
}

// managerOf resolves the live `pluginManager` service.
func managerOf(ctx cordis.Context) (Manager, error) {
	value, ok := ctx.GetNamed("pluginManager")
	if !ok || value == nil {
		return nil, fmt.Errorf("plugin-recommendations: ctx.pluginManager is not available")
	}
	manager, ok := value.(Manager)
	if !ok {
		return nil, fmt.Errorf("plugin-recommendations: ctx.pluginManager is not a plugin manager")
	}
	return manager, nil
}

// contextCause reports the cancellation cause of one optional signal.
func contextCause(signal context.Context) error {
	if signal == nil {
		return nil
	}
	return context.Cause(signal)
}

// marshalCatalog encodes the catalog rows compactly.
func marshalCatalog(rows []any) (string, error) {
	encoded, err := json.Marshal(rows)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}
