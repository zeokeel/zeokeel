// Go-only seam: the plugin manager and subagent operations this package uses.
//
// DSH calls `ctx.pluginManager` and `ctx.subagents` directly. Go's manager and
// subagent runtime are concrete services whose profile listing or activation
// need a real profile and model, so this package resolves the untyped service
// and asserts it to these interfaces (which both concrete types satisfy). See
// PARITY.md.

package creationrecommendations

import (
	"context"
	"encoding/json"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// Manager is the slice of `pluginManager` this package drives.
type Manager interface {
	// ListBundles lists the profile's bundles and the Official catalog.
	ListBundles() ([]pluginmanager.BundleInfo, error)
	// InstallBundle installs one package spec.
	InstallBundle(spec string, options *pluginmanager.InstallBundleOptions) (pluginmanager.ChangeResult, error)
	// RemoveBundle removes one installed bundle.
	RemoveBundle(name string) (pluginmanager.ChangeResult, error)
}

// Creators is the slice of `subagents` this package drives.
type Creators interface {
	// StartActivation starts one delegated creation run.
	StartActivation(spec subagent.ActivationSpec) (*subagent.Activation, error)
}

// managerOf resolves the live `pluginManager` service.
func managerOf(ctx cordis.Context) (Manager, error) {
	value, ok := ctx.GetNamed("pluginManager")
	if !ok || value == nil {
		return nil, fmt.Errorf("creation-recommendations: ctx.pluginManager is not available")
	}
	manager, ok := value.(Manager)
	if !ok {
		return nil, fmt.Errorf("creation-recommendations: ctx.pluginManager is not a plugin manager")
	}
	return manager, nil
}

// creatorsOf resolves the live `subagents` service.
func creatorsOf(ctx cordis.Context) (Creators, error) {
	value, ok := ctx.GetNamed("subagents")
	if !ok || value == nil {
		return nil, fmt.Errorf("creation-recommendations: ctx.subagents is not available")
	}
	creators, ok := value.(Creators)
	if !ok {
		return nil, fmt.Errorf("creation-recommendations: ctx.subagents is not a subagent runtime")
	}
	return creators, nil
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
