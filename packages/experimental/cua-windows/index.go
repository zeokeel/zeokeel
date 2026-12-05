// Port of DSH packages/experimental/cua-windows/src/index.ts: the Windows C#
// provider for the shared Computer Use application and window API.

package cuawindows

import (
	"context"
	"errors"
	"path/filepath"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

// Name is the Loader plugin identity.
const Name = "cua-windows"

// Inject lists the services required by shared CUA execution and managed
// native preparation.
var Inject = []string{"computerUse", "tools", "systemPrompt", "subprocess", "agents"}

// Capabilities are the Windows startup capabilities.
var Capabilities = cua.CuaStartupCapabilities{
	Platform: "windows",
	Methods: []string{
		"getCapabilities", "listApps", "findApps", "getApp", "launchApp", "activate", "show", "listWindows", "getState",
		"listActions", "getActionSchema", "performAction", "invoke", "mouseMove", "toggleMouse", "click", "setValue", "selectText",
		"typeText", "paste", "pressKey", "sendKeyEvent", "scroll", "drag", "screenshot",
	},
	AppLevelAccessibility: false,
	Keyboard:              []string{"window"},
	Browser:               false,
	CoordinateSpace:       "screenshot-pixels",
}

// Plugin is the Loader row `@deepseek-ai/dsh-cua-windows`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the DSH `inject`.
func (*Plugin) Inject() []string { return append([]string(nil), Inject...) }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// nativeRuntime is the connector Activate installs (WindowsNativeRuntime).
type nativeRuntime interface {
	ConnectWindows(config WindowsClientConfig) (cua.NativeChannel, error)
	Dispose() error
}

// Activation seams: the module boundaries DSH's provider-lifecycle spec
// replaces with `vi.mock`. Production values are the real implementations.
var (
	resolveHost      = func() (WindowsHost, error) { return WindowsHostOf(nativecommand.HostEnvironmentFacts{}) }
	prepareWSL       = PrepareWSL
	retainWSLHelper  = RetainWSLHelper
	prepareNative    = PrepareNativeExecutable
	hostArchitecture = func() (NativeArchitecture, error) {
		return NativeHostArchitecture(HostPlatform(), HostArchitecture())
	}
	packageRoot = PackageRoot
	newRuntime  = func(owner Spawner, pollIntervalMs, launchWaitMs float64, transport WindowsTransport) nativeRuntime {
		return NewWindowsNativeRuntime(owner, pollIntervalMs, launchWaitMs, transport)
	}
	installCua = cua.InstallCua
)

// Activate prepares the Windows payload, then installs the shared authorized
// operation pipeline.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ParseConfig(value)
	if err != nil {
		return err
	}
	host, err := resolveHost()
	if err != nil {
		return err
	}
	if config.HelperPath != "" && !filepath.IsAbs(config.HelperPath) {
		return errors.New("Windows CUA helperPath must be absolute")
	}
	service, ok := cordis.Get(ctx, subprocess.Key)
	if !ok || service == nil {
		return errors.New("cua-windows: the subprocess service is unavailable")
	}
	controller, abort := context.WithCancelCause(context.Background())
	var (
		helperPath string
		prepareErr error
	)
	prepared := make(chan struct{})
	go func() {
		defer close(prepared)
		helperPath, prepareErr = prepare(host, config, service, controller)
	}()
	if _, err := ctx.EffectLabeled("cua-windows.native-preparation", func() cordis.Effect {
		return cordis.Effect{func() {
			abort(errors.New("This operation was aborted"))
			// Activation owns preparation failures; disposal joins the same
			// operation.
			<-prepared
		}}
	}); err != nil {
		abort(err)
		<-prepared
		return err
	}
	<-prepared
	if prepareErr != nil {
		return prepareErr
	}
	if controller.Err() != nil {
		return context.Cause(controller)
	}
	transport := TransportPipe
	if host == HostWSL {
		transport = TransportStdio
	}
	runtime := newRuntime(service, config.PollIntervalMs, config.TimeoutMs, transport)
	maxDiffNotifications := config.MaxDiffNotifications
	return installCua(ctx, config.CuaConfig, cua.CuaBackend{
		HelperPath: helperPath,
		CreateChannel: func(_ cordis.Context, native cua.NativeClientConfig) (cua.NativeChannel, error) {
			return runtime.ConnectWindows(WindowsClientConfig{NativeClientConfig: native, MaxDiffNotifications: maxDiffNotifications})
		},
		DisposeNative:  runtime.Dispose,
		GetGuidance:    func(string) string { return GUIDANCE },
		Capabilities:   Capabilities,
		HeldInputState: true,
		PermissionParameters: func(_ string, permission cua.CuaSystemPermission, _ string) map[string]any {
			return map[string]any{"permission": string(permission)}
		},
	})
}

// prepare resolves the helper for native Windows or WSL.
func prepare(host WindowsHost, config Config, service subprocess.Runtime, signal context.Context) (string, error) {
	var wsl *WSLResult
	if host == HostWSL {
		result, err := prepareWSL(WSLPreparation{
			Subprocess: service, Signal: signal, TimeoutMs: config.TimeoutMs, GraceMs: config.GraceMs,
			PowerShellPath: config.WindowsPowerShellPath,
		})
		if err != nil {
			return "", err
		}
		wsl = &result
	}
	helperPath := config.HelperPath
	if helperPath == "" {
		var architecture NativeArchitecture
		if wsl != nil {
			architecture = wsl.Architecture
		} else {
			resolved, err := hostArchitecture()
			if err != nil {
				return "", err
			}
			architecture = resolved
		}
		root, err := packageRoot()
		if err != nil {
			return "", err
		}
		helperPath, err = prepareNative(NativeBuildSpec{
			PackageRoot: root, Architecture: architecture, Subprocess: service,
			TimeoutMs: config.BuildTimeoutMs, GraceMs: config.GraceMs, Signal: signal,
		})
		if err != nil {
			return "", err
		}
	}
	if wsl != nil {
		return retainWSLHelper(helperPath, wsl.CacheDirectory, signal)
	}
	return helperPath, nil
}
