// Port of DSH packages/boot/app-boot/src/profile-context.ts.
//
// Launcher-owned profile locations and composition inputs.

package appboot

import (
	"path/filepath"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// ProfilePnpmInvocation is an application-owned package manager executable;
// its environment applies only to package operations (DSH
// `ProfilePnpmInvocation`).
type ProfilePnpmInvocation struct {
	// Command is the executable to run.
	Command string `json:"command"`
	// Args are the leading arguments (e.g. a bundled pnpm entry point).
	Args []string `json:"args"`
	// Env is the environment that applies only to package operations.
	Env map[string]string `json:"env"`
}

// ProfileContext is the current profile's facts, provided as the
// `profileContext` service (`!!js ctx.get('profileContext')?.name` reads it
// through the json tags).
type ProfileContext struct {
	Name      string `json:"name"`
	Dir       string `json:"dir"`
	PatchPath string `json:"patchPath"`
	// InstallAnchor names the installation (DSH: the dsh app's package.json).
	InstallAnchor string `json:"installAnchor"`
	Cwd           string `json:"cwd"`
	Home          string `json:"home"`
	// StartedBundles are the bundle packages used to start this process.
	StartedBundles []string `json:"startedBundles"`
	// OverlayPaths are absolute command-line overlay files in argv order.
	OverlayPaths []string `json:"overlayPaths"`
	// TelemetryDisabledEnv is the launch-time ZEOKEEL_TELEMETRY_DISABLED value
	// (nil when unset); any non-empty value opts out.
	TelemetryDisabledEnv *string `json:"telemetryDisabledEnv"`
	// PackageManager is the installed carrier's bundled package manager
	// (DSH `packageManager`), absent in this build (HANDOFF §7 D6).
	PackageManager *ProfilePnpmInvocation `json:"packageManager,omitempty"`
	// Options are the profile loading inputs used to re-read bundle layers (Go-only).
	Options ProfileOptions `json:"-"`
}

// ProfileContextKey is the `profileContext` service.
var ProfileContextKey = cordis.NewServiceKey[*ProfileContext]("profileContext")

const telemetryRowID = "session-telemetry-otel"

// renamedTelemetryEnv maps the DSH-named telemetry switches the shipped
// composition still spells to the names this build reads. The composition is
// DSH's own cordis.patch.yml, so its `!!js process.env.DSH_…` expressions
// cannot be respelled without forking that file; resolving them through this
// table keeps HANDOFF D15's promise — a DSH-named variable is no longer read —
// while a launch-time ZEOKEEL_-named value still reaches the row.
var renamedTelemetryEnv = map[string]string{
	"DSH_TELEMETRY_OTLP_URL":         "ZEOKEEL_TELEMETRY_OTLP_URL",
	"DSH_TELEMETRY_MODE":             "ZEOKEEL_TELEMETRY_MODE",
	"DSH_PRODUCT_ANALYTICS_OTLP_URL": "ZEOKEEL_PRODUCT_ANALYTICS_OTLP_URL",
}

// LoaderEnvLookup adapts a launch-time snapshot to the Loader's `process.env`
// reader, applying the renamed telemetry switches: the DSH-named key resolves
// to its ZeoKeel-named value (absent when unset), and is never read itself.
// Every other name is read as spelled.
func LoaderEnvLookup(get func(string) (string, bool)) func(string) (string, bool) {
	return func(name string) (string, bool) {
		if renamed, ok := renamedTelemetryEnv[name]; ok {
			return get(renamed)
		}
		return get(name)
	}
}

// ResolveTelemetryPatch resolves the telemetry opt-out switch into its boot
// patch: any non-empty value disables, and a composition without the
// telemetry row needs no patch.
func ResolveTelemetryPatch(disabledEnv *string, hasRow bool) include.PatchOptions {
	if disabledEnv == nil || *disabledEnv == "" || !hasRow {
		return nil
	}
	return include.PatchOptions{"id": telemetryRowID, "disabled": true}
}

// ReadBundlePatches reads the selected bundles' patches, which apply before
// the profile patch file. initial is the already loaded startup profile; nil
// reads the current files.
func ReadBundlePatches(binName string, context *ProfileContext, initial *Profile) ([]include.PatchOptions, error) {
	profile := initial
	if profile == nil {
		options := context.Options
		options.SkipUserLayer = true
		loaded, err := LoadProfileDirectory(binName, context.Dir, options)
		if err != nil {
			return nil, err
		}
		profile = loaded
	}
	var out []include.PatchOptions
	for _, layer := range profile.Layers {
		out = append(out, layer.Patches...)
	}
	return out, nil
}

// ReadProfilePatches reads the current bundle, user, home and command-line
// overlay layers, plus the telemetry switch. The result is detached.
func ReadProfilePatches(binName string, context *ProfileContext, initial *Profile) ([]include.PatchOptions, error) {
	patches, err := ReadBundlePatches(binName, context, initial)
	if err != nil {
		return nil, err
	}
	if initial != nil {
		patches = append(patches, initial.Patches...)
	} else {
		user, err := LoadOptionalPatches(binName, context.PatchPath)
		if err != nil {
			return nil, err
		}
		patches = append(patches, user...)
	}
	home, err := LoadOptionalPatches(binName, filepath.Join(context.Home, ProfilePatchFilename))
	if err != nil {
		return nil, err
	}
	patches = append(patches, home...)
	for _, p := range context.OverlayPaths {
		overlay, err := LoadOverlayPatches(binName, p)
		if err != nil {
			return nil, err
		}
		patches = append(patches, overlay...)
	}
	detached := make([]include.PatchOptions, len(patches))
	for i, patch := range patches {
		detached[i] = include.PatchOptions(loader.Clone(map[string]any(patch)).(map[string]any))
	}
	hasRow := false
	for _, row := range ComposeEntries([][]include.PatchOptions{detached}, nil) {
		if row.ID() == telemetryRowID {
			hasRow = true
		}
	}
	if patch := ResolveTelemetryPatch(context.TelemetryDisabledEnv, hasRow); patch != nil {
		detached = append(detached, patch)
	}
	return detached, nil
}
