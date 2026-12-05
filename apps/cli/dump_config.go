// Port of DSH apps/cli/src/dump-config.ts: config-dump entry for
// `zeokeel --profile <name> --dump-config` (and `--dump-default-config`).
//
// The dump composes the profile's patch layers through the include plugin's
// patch algorithm without booting and without evaluating `!!js`, with one
// source layer per bundle, the profile's own patch file, the home-level patch
// file, and each `--patch` overlay.

package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

// homePatchPath is the home-level user patch layer (`$ZEOKEEL_HOME/cordis.patch.yml`),
// applied over every profile's own layer. It is resolved per call, not once:
// the Harness home may be set after import.
func homePatchPath(home string) string {
	return filepath.Join(home, appboot.ProfilePatchFilename)
}

// collectConfigDumpLayers reads dump layers in bundle, profile, home, then
// argv order without composing them. defaultOnly omits the profile, home, and
// argv layers without reading their files.
func collectConfigDumpLayers(
	profile *appboot.Profile,
	home string,
	defaultOnly bool,
	patches []string,
) ([]appboot.ConfigDumpLayer, error) {
	layers := make([]appboot.ConfigDumpLayer, 0, len(profile.Layers)+len(patches)+2)
	for _, layer := range profile.Layers {
		layers = append(layers, appboot.ConfigDumpLayer{Label: layer.PackageName, Patches: layer.Patches})
	}
	if defaultOnly {
		return layers, nil
	}
	if exists(profile.PatchPath) {
		layers = append(layers, appboot.ConfigDumpLayer{Label: profile.PatchPath, Patches: profile.Patches})
	}
	homePatchFile := homePatchPath(home)
	homePatches, err := appboot.LoadOptionalPatches(Name, homePatchFile)
	if err != nil {
		return nil, err
	}
	if homePatches != nil {
		layers = append(layers, appboot.ConfigDumpLayer{Label: homePatchFile, Patches: homePatches})
	}
	for _, file := range patches {
		absolute, err := filepath.Abs(file)
		if err != nil {
			return nil, err
		}
		overlay, err := appboot.LoadOverlayPatches(Name, absolute)
		if err != nil {
			return nil, err
		}
		layers = append(layers, appboot.ConfigDumpLayer{Label: absolute, Patches: overlay})
	}
	return layers, nil
}

// profileRootConfig is the empty root entry list every profile tree patches
// over (DSH PROFILE_ROOT_CONFIG).
const profileRootConfig = "# dsh profile root — an empty entry list. The tree is composed as patches:\n" +
	"# each bundle in package.json's dsh.profile.bundles, then cordis.patch.yml, then any\n" +
	"# --patch overlays. Edit cordis.patch.yml, not this file.\n" +
	"[]\n"

// prepareProfile loads a resolved profile for name and (re)writes the empty root
// config. The root is always rewritten: the whole composition is patch layers,
// and the Loader's tree write-back can bake composed rows into this file, which
// would duplicate every bundle insert on the next boot.
func prepareProfile(name, home, fromDefaultProfile string, userLayer bool, stderr io.Writer) (*appboot.Profile, error) {
	if fromDefaultProfile != "" {
		if err := InitializeProfileFromDefault(name, fromDefaultProfile, home); err != nil {
			return nil, err
		}
	}
	profile, err := appboot.LoadProfile(Name, name, home, appboot.ProfileOptions{SkipUserLayer: !userLayer})
	if err != nil {
		return nil, err
	}
	io.WriteString(stderr, appboot.ReportSkippedBundles(Name, profile))
	rootConfig := filepath.Join(profile.Dir, profileRootFilename)
	if err := os.WriteFile(rootConfig, []byte(profileRootConfig), 0o644); err != nil {
		return nil, err
	}
	return profile, nil
}

// runDumpConfig prints a profile composition with comments naming each source
// file and patch layer, and returns the process exit code.
func runDumpConfig(profileName string, defaultOnly bool, patches []string, fromDefaultProfile string, home string, stdout, stderr io.Writer) int {
	profile, err := prepareProfile(profileName, home, fromDefaultProfile, !defaultOnly, stderr)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	layers, err := collectConfigDumpLayers(profile, home, defaultOnly, patches)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	dump, err := appboot.RenderConfigDump(Name, filepath.Join(profile.Dir, profileRootFilename), layers, func(line string) {
		fmt.Fprintln(stderr, line)
	})
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	io.WriteString(stdout, dump)
	return 0
}

// ResolveHome resolves the Harness home the launcher uses: $ZEOKEEL_HOME, then
// ~/.zeokeel.
func ResolveHome(lookupEnv func(string) (string, bool)) string {
	return homepaths.ResolveDshHome("", homepaths.Env(lookupEnv))
}

// exists reports a path's presence.
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
