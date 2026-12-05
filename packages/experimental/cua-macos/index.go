// Port of DSH packages/experimental/cua-macos/src/index.ts: the macOS native
// provider.

package cuamacos

import (
	"context"
	"errors"
	"path/filepath"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// Name is the Loader plugin identity.
const Name = "cua-macos"

// Inject is the DSH service list.
var Inject = []string{"computerUse", "tools", "systemPrompt", "subprocess", "agents"}

// Capabilities are the macOS startup capabilities.
var Capabilities = cua.CuaStartupCapabilities{
	Platform: "macos", SystemInput: true,
	Methods: []string{
		"activate", "click", "drag", "findApps", "getActionSchema", "getApp", "getCapabilities", "getState", "invoke", "launchApp",
		"listActions", "listApps", "listWindows", "mouseMove", "paste", "performAction", "pressKey", "screenshot", "scroll",
		"selectText", "sendKeyEvent", "setValue", "show", "toggleMouse", "typeText",
	},
	AppLevelAccessibility: true,
	Keyboard:              []string{"app"},
	Browser:               false,
	CoordinateSpace:       "screenshot-pixels",
}

// Activation seams: the host check, native preparation and the per-Agent
// channel. Tests replace them the way DSH's provider specs mock
// `native-build.ts` and `shared-native.ts`.
var (
	hostArchitecture = func() (NativeArchitecture, error) {
		return NativeHostArchitecture(HostPlatform(), HostArchitecture())
	}
	prepareNative = PrepareNativeExecutable
	createChannel = func(owner cordis.Context, native cua.NativeClientConfig, recentActivityWindowMs any) cua.NativeChannel {
		return NewSharedNativeChannel(owner, native, recentActivityWindowMs)
	}
)

// Plugin is the Loader row `@deepseek-ai/dsh-cua-macos`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the DSH `inject`.
func (*Plugin) Inject() []string { return append([]string(nil), Inject...) }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate prepares the native helper and installs the shared CUA pipeline
// with separate Agent connections to the shared helper.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ParseConfig(value)
	if err != nil {
		return err
	}
	backend := cua.CuaBackend{
		CreateChannel: func(owner cordis.Context, native cua.NativeClientConfig) (cua.NativeChannel, error) {
			return createChannel(owner, native, config.RecentActivityWindowMs), nil
		},
		GetGuidance:          func(kind string) string { return Guidance(kind, config.ActivityEnabled()) },
		Capabilities:         Capabilities,
		AcceptsPidSelector:   true,
		HeldInputState:       true,
		PermissionParameters: CreatePermissionParameters(config.PermissionPollIntervalMs),
	}
	if config.ActivityEnabled() {
		backend.WindowRead = WatchWindowActivity(ctx)
	}
	if config.HelperPath != "" {
		if !filepath.IsAbs(config.HelperPath) {
			return errors.New("macOS CUA helperPath must be absolute")
		}
		backend.HelperPath = config.HelperPath
		return cua.InstallCua(ctx, config.CuaConfig, backend)
	}
	architecture, err := hostArchitecture()
	if err != nil {
		return err
	}
	service, _ := cordis.Get(ctx, subprocess.Key)
	root, err := PackageRoot()
	if err != nil {
		return err
	}
	preparation, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	var (
		preparedPath string
		preparedErr  error
	)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		preparedPath, preparedErr = prepareNative(NativeBuildSpec{
			PackageRoot: root, Architecture: architecture, SourceSigning: config.SourceSigning,
			Subprocess: service, Signal: preparation, TimeoutMs: config.BuildTimeoutMs, GraceMs: config.GraceMs,
		})
	}()
	if _, err := ctx.EffectLabeled("cua-macos.native-preparation", func() cordis.Effect {
		return cordis.Effect{func() {
			cancel(errors.New("This operation was aborted"))
			// The Loader receives preparation failures through Activate;
			// disposal only awaits quiescence.
			<-finished
		}}
	}); err != nil {
		cancel(errors.New("This operation was aborted"))
		<-finished
		return err
	}
	<-finished
	if preparedErr != nil {
		return preparedErr
	}
	if preparation.Err() != nil {
		return context.Cause(preparation)
	}
	backend.HelperPath = preparedPath
	return cua.InstallCua(ctx, config.CuaConfig, backend)
}
