// Port of DSH packages/host/directory-picker-auto/src/index.ts.
//
// Adaptive chooser of the directory-picker seam: resolves the host's
// situation once at boot (remote-authority trust, bind host, SSH launch,
// display session, chooser binary) and mounts the matching interaction —
// `native` or `browse` — as real Loader entries in the in-memory root tree.
// Each interaction is a pair: the Host backend serving the seam capability
// and the client surface occupying ui-workspace's directory-flow holes.

package directorypickerauto

import (
	"fmt"
	"os"
	"runtime"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// Name is the Cordis plugin name.
const Name = "directory-picker-auto"

// Inject lists the required services: HTTP deployment settings
// (`webServer`), the Connection trust policy (`connection`), and the entry
// tree the backend mounts into (`loader`).
var Inject = []string{webserver.ServiceName, connection.ServiceName, "loader"}

// BackendPackages is the Host backend package per resolved kind.
var BackendPackages = map[DirectoryPickerBackendKind]string{
	BackendNative: "@deepseek-ai/dsh-host-directory-picker-native",
	BackendBrowse: "@deepseek-ai/dsh-host-directory-picker-browse",
}

// SurfacePackages is the Client surface package per resolved kind, mounted
// with its backend so one resolved interaction still composes both faces.
var SurfacePackages = map[DirectoryPickerBackendKind]string{
	BackendNative: "@deepseek-ai/dsh-client-ui-directory-picker-native",
	BackendBrowse: "@deepseek-ai/dsh-client-ui-directory-picker-browse",
}

// Plugin is the Cordis plugin.
type Plugin struct{}

// Name is the plugin name.
func (Plugin) Name() string { return Name }

// Inject implements the cordis injection declaration.
func (Plugin) Inject() []string { return Inject }

func hostPlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// Activate resolves the interaction from one boot-time sample and mounts its
// backend and surface as Loader entries; the effect's disposer removes both
// entries and joins their fibers' teardown.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	server, err := cordis.Require(ctx, webserver.Key)
	if err != nil {
		return err
	}
	conn, err := cordis.Require(ctx, connection.Key)
	if err != nil {
		return err
	}
	l, err := cordis.Require(ctx, loader.ServiceKey)
	if err != nil {
		return err
	}
	backend := ResolveDirectoryPickerBackend(DirectoryPickerHostFacts{
		BindHost:                server.Host(),
		AllowsRemoteAuthorities: conn.AllowsRemoteAuthorities(),
		Platform:                hostPlatform(),
		SSH:                     launchenvironment.LaunchedThroughSsh(launchenvironment.LaunchEnvironmentOf(ctx)),
		Env:                     DirectoryPickerEnv{"DISPLAY": os.Getenv("DISPLAY"), "WAYLAND_DISPLAY": os.Getenv("WAYLAND_DISPLAY")},
		LinuxChooser:            HasLinuxChooserBinary(os.Getenv("PATH"), CanExecute),
	})
	unmount, err := Mount(l, backend)
	if err != nil {
		return err
	}
	_, err = ctx.EffectLabeled("directory-picker-auto: interaction entries", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(unmount)}
	})
	return err
}

// Mount creates the backend then the surface entry in l's root tree (the
// backend lands first: the surface drives the capability it registers). On
// failure it removes the entries it created. The returned disposer removes
// both entries in reverse order and joins their fibers' teardown.
func Mount(l *loader.Loader, backend DirectoryPickerBackendKind) (func(), error) {
	var ids []string
	unmount := func() {
		for i := len(ids) - 1; i >= 0; i-- {
			// Tree teardown can have removed the entry already.
			entry, ok := l.Store(ids[i])
			if !ok {
				continue
			}
			fiber := entry.Fiber()
			_ = l.Remove(ids[i])
			if fiber != nil {
				_ = fiber.Dispose()
			}
		}
	}
	for _, name := range []string{BackendPackages[backend], SurfacePackages[backend]} {
		id, err := l.Create(loader.EntryOptions{"name": name}, "", -1)
		if err != nil {
			unmount()
			return nil, err
		}
		ids = append(ids, id)
		entry, err := l.Resolve(id)
		if err != nil {
			unmount()
			return nil, err
		}
		fiber := entry.Fiber()
		if fiber == nil {
			// DEVIATION (PARITY.md): a client-only surface package has no Go
			// plugin; it stays an unresolved entry that clientModules serves.
			if _, registered := registry.Lookup(name); !registered && name == SurfacePackages[backend] {
				continue
			}
			unmount()
			return nil, fmt.Errorf("directory-picker-auto: failed to load %s", name)
		}
		if err := fiber.AwaitSettled(); err != nil {
			unmount()
			return nil, err
		}
	}
	return unmount, nil
}
