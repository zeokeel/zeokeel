// Port of DSH packages/boot/app-boot/src/profile.ts.
//
// Profile discovery, initialization, and patch-layer composition for the
// profile launcher family.
//
// A profile is a directory under `$ZEOKEEL_HOME/profiles/<name>` holding a
// `package.json` (the profile manifest `dsh.profile` with its ordered
// `bundles` list) and a `cordis.patch.yml` (the user's own patch layer,
// applied after every bundle layer). Bundles declare
// `"dsh": { "bundle": { "patch": "./cordis.patch.yml" } }` (one file, or an
// ordered list of files); the tree is composed by applying each bundle's
// patch lists in `dsh.profile.bundles` order over an empty entry list, then
// the profile's own patches, then any launcher layers.
//
// Go deviation (PARITY.md): bundles resolve first from the installation's
// embedded bundle files (frontend.FS `dist/bundles/<name>`, the analogue of
// DSH's installation anchor), then from `<profile>/node_modules/<name>` on
// disk. npm/pnpm runtime resolution, plugin compatibility, and link
// projections are not ported.

package appboot

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zeokeel/zeokeel/frontend"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// ProfilesDir is the directory under the Harness home holding every profile.
const ProfilesDir = "profiles"

// ProfilePatchFilename is the user patch layer inside a profile directory.
const ProfilePatchFilename = "cordis.patch.yml"

// ProfileManifest is a profile's or bundle's package.json, as read.
type ProfileManifest map[string]any

// dsh returns the manifest's `dsh` object.
func (m ProfileManifest) dsh() map[string]any {
	d, _ := m["dsh"].(map[string]any)
	return d
}

// Bundles returns `dsh.profile.bundles` (nil when absent).
func (m ProfileManifest) Bundles() []string {
	profile, _ := m.dsh()["profile"].(map[string]any)
	list, _ := profile["bundles"].([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	if list == nil {
		return nil
	}
	return out
}

// Bundle returns `dsh.bundle` and whether it is present.
func (m ProfileManifest) Bundle() (map[string]any, bool) {
	value, ok := m.dsh()["bundle"]
	bundle, _ := value.(map[string]any)
	return bundle, ok && value != nil
}

// ProfileTemplate is an installation-owned default used when a shipped
// profile is first opened (DSH @deepseek-ai/dsh-official-bundles).
type ProfileTemplate struct {
	// Bundles is the ordered bundle layer list.
	Bundles []string
}

// ProfileTemplates are the shipped profile templates auto-initialized on
// first use, by name (DSH PROFILE_TEMPLATES).
var ProfileTemplates = map[string]ProfileTemplate{
	"acp":         {Bundles: []string{"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-acp-app"}},
	"web":         {Bundles: []string{"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-web-app"}},
	"headless":    {Bundles: []string{"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-headless"}},
	"sdk":         {Bundles: []string{"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-sdk-app"}},
	"sdk-minimal": {Bundles: []string{"@deepseek-ai/dsh-sdk-minimal"}},
}

// InstallationOwnedProfileTuples are bundle tuples an earlier release wrote
// into a shipped profile; an exact match is replaced by the template.
var InstallationOwnedProfileTuples = map[string][]string{
	"headless": {"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-web-app", "@deepseek-ai/dsh-headless"},
}

// RetiredBundles are bundles an earlier release shipped and the installation
// no longer carries; profiles drop them.
var RetiredBundles = map[string]bool{
	"@deepseek-ai/dsh-experimental-schedule-bundle":    true,
	"@deepseek-ai/dsh-experimental-agent-team-profile": true,
	"@deepseek-ai/dsh-personalized-recommendations":    true,
}

// BundlePatchFiles returns the patch files a bundle declares, as written: one
// file for a string `patch`, the listed files in order for an array.
func BundlePatchFiles(bundle map[string]any) ([]string, error) {
	switch declared := bundle["patch"].(type) {
	case string:
		return []string{declared}, nil
	case []any:
		out := make([]string, len(declared))
		for i, file := range declared {
			s, ok := file.(string)
			if !ok {
				return nil, errors.New("dsh.bundle.patch must be a file path or a list of file paths")
			}
			out[i] = s
		}
		return out, nil
	}
	return nil, errors.New("dsh.bundle.patch must be a file path or a list of file paths")
}

// ProfileLayer is one resolved bundle layer of a profile.
type ProfileLayer struct {
	// PackageName is the bundle's package name, as listed in `dsh.profile.bundles`.
	PackageName string
	// PackageDir is the bundle package directory: an absolute path on disk,
	// or `embedded:<path>` inside the installation's embedded files.
	PackageDir string
	// PatchPaths are the bundle's patch files, in application order.
	PatchPaths []string
	// Embedded marks a layer whose package is compiled into this binary
	// (`PackageDir` is then a marker, not a directory). Nothing reads files
	// through it; the flag exists so callers never have to parse the marker.
	Embedded bool
	// Patches are the parsed patch lists of every file, concatenated.
	Patches []include.PatchOptions
}

// Profile is a loaded profile: resolved bundle layers plus the user's own patch layer.
type Profile struct {
	Name      string
	Dir       string
	Layers    []ProfileLayer
	PatchPath string
	// Patches are the profile's own patches; empty when the file is absent.
	Patches []include.PatchOptions
	// SkippedBundles are selected bundles that contributed no layer, with why.
	SkippedBundles []SkippedBundle
}

// SkippedBundle is a selected bundle the profile could not load.
type SkippedBundle struct {
	PackageName string
	Reason      string
}

// ReportSkippedBundles renders each skipped bundle once (DSH writes to stderr).
func ReportSkippedBundles(binName string, profile *Profile) string {
	var b strings.Builder
	for _, skipped := range profile.SkippedBundles {
		name, _ := json.Marshal(skipped.PackageName)
		fmt.Fprintf(&b, "%s: skipping profile bundle %s: %s\n", binName, name, skipped.Reason)
	}
	return b.String()
}

// ResolveProfileDir resolves a profile's directory under the Harness home.
func ResolveProfileDir(name, home string) (string, error) {
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, `\`) || name == "." || name == ".." ||
		// Node reserves this name for dependency lookup.
		name == "node_modules" {
		quoted, _ := json.Marshal(name)
		return "", fmt.Errorf("dsh: invalid profile name %s", quoted)
	}
	return filepath.Join(home, ProfilesDir, name), nil
}

// ProfilePatchTemplate is the user patch layer a new profile starts with.
const ProfilePatchTemplate = "# Your patch layer for this dsh profile, applied after every bundle layer:\n" +
	"# a top-level YAML array of loader patch entries (id-targeted config\n" +
	"# overrides, disables, and insert lists; `!!js` expressions allowed).\n" +
	"[]\n"

const profilePnpmWorkspace = "packages:\n  - .\n\nnodeLinker: hoisted\nautoInstallPeers: false\n"

// InitProfile initializes a profile directory: manifest, empty user patch
// layer, and the pnpm settings out-of-tree plugins need. Existing files are
// never touched.
func InitProfile(dir string, bundles []string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	manifestPath := filepath.Join(dir, "package.json")
	if !exists(manifestPath) {
		type profileSection struct {
			Bundles []string `json:"bundles"`
		}
		type dshSection struct {
			Profile profileSection `json:"profile"`
		}
		manifest := struct {
			Name         string         `json:"name"`
			Private      bool           `json:"private"`
			Dependencies map[string]any `json:"dependencies"`
			Dsh          dshSection     `json:"dsh"`
		}{"dsh-profile-" + filepath.Base(dir), true, map[string]any{}, dshSection{profileSection{append([]string{}, bundles...)}}}
		data, _ := json.MarshalIndent(manifest, "", "  ")
		if err := os.WriteFile(manifestPath, append(data, '\n'), 0o644); err != nil {
			return err
		}
	}
	patchPath := filepath.Join(dir, ProfilePatchFilename)
	if !exists(patchPath) {
		if err := os.WriteFile(patchPath, []byte(ProfilePatchTemplate), 0o644); err != nil {
			return err
		}
	}
	workspacePath := filepath.Join(dir, "pnpm-workspace.yaml")
	if !exists(workspacePath) {
		if err := os.WriteFile(workspacePath, []byte(profilePnpmWorkspace), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// ReadProfileManifest reads a profile's manifest.
func ReadProfileManifest(binName, dir string) (ProfileManifest, error) {
	p := filepath.Join(dir, "package.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("%s: failed to read profile manifest %s: %v", binName, p, err)
	}
	return parseManifest(binName, p, raw)
}

func parseManifest(binName, p string, raw []byte) (ProfileManifest, error) {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("SyntaxError: %v", err)
	}
	m, ok := parsed.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: profile manifest %s must hold a JSON object", binName, p)
	}
	return ProfileManifest(m), nil
}

// WriteProfileManifest writes a profile's manifest back (2-space JSON,
// trailing newline). Go deviation: object keys are written sorted.
func WriteProfileManifest(dir string, manifest ProfileManifest) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "package.json"), append(data, '\n'), 0o644)
}

// withBundles returns manifest with `dsh.profile.bundles` replaced, preserving all other fields.
func withBundles(manifest ProfileManifest, bundles []string) ProfileManifest {
	out := ProfileManifest{}
	for k, v := range manifest {
		out[k] = v
	}
	dsh := map[string]any{}
	for k, v := range manifest.dsh() {
		dsh[k] = v
	}
	profile := map[string]any{}
	if existing, ok := dsh["profile"].(map[string]any); ok {
		for k, v := range existing {
			profile[k] = v
		}
	}
	list := make([]any, len(bundles))
	for i, b := range bundles {
		list[i] = b
	}
	profile["bundles"] = list
	dsh["profile"] = profile
	out["dsh"] = dsh
	return out
}

// normalizeShippedProfile replaces an exact installation-owned bundle tuple
// with its shipped template, preserving all other manifest fields.
func normalizeShippedProfile(name, dir string, manifest ProfileManifest) (ProfileManifest, error) {
	installationOwned, owned := InstallationOwnedProfileTuples[name]
	template, shipped := ProfileTemplates[name]
	bundles := manifest.Bundles()
	if !shipped || bundles == nil || !owned || !slices.Equal(bundles, installationOwned) {
		return manifest, nil
	}
	normalized := withBundles(manifest, template.Bundles)
	return normalized, WriteProfileManifest(dir, normalized)
}

// dropRetiredBundles removes RetiredBundles from a profile's bundle list,
// writing the manifest back only when it listed one.
func dropRetiredBundles(dir string, manifest ProfileManifest) (ProfileManifest, error) {
	bundles := manifest.Bundles()
	kept := slices.DeleteFunc(slices.Clone(bundles), func(b string) bool { return RetiredBundles[b] })
	if len(kept) == len(bundles) {
		return manifest, nil
	}
	normalized := withBundles(manifest, kept)
	return normalized, WriteProfileManifest(dir, normalized)
}

// ProfileOptions are the Go-only inputs of profile loading.
type ProfileOptions struct {
	// SkipUserLayer skips reading `cordis.patch.yml` (DSH `userLayer: false`).
	SkipUserLayer bool
	// Bundles holds the installation's bundle packages as `<name>/package.json`
	// (DSH's installation anchor). Nil uses frontend.FS `dist/bundles`.
	Bundles fs.FS
	// Platform is the Host platform in Node spelling; empty uses the running one.
	Platform string
	// Facts admit `wsl` bundles on Linux.
	Facts HostEnvironmentFacts
}

const embeddedPrefix = "embedded:"

// embeddedTreePathOK reports whether dir is one of this build's markers.
func embeddedTreePathOK(dir string) bool {
	_, _, ok := embeddedTreePath(dir)
	return ok
}

// NoInstallationAnchor is the installation anchor of a build that has no
// installation directory: every shipped bundle is compiled into the binary, so
// there is no tree to walk for installation-scope packages. Pass it instead of
// spelling a marker a resolver would treat as a path.
const NoInstallationAnchor = ""

// EmbeddedTreeName splits one of this build's `embedded:<tree>/<name>` package
// directories into the embedded tree and the name it addresses. `standIn` is
// the directory a resolved package's path is read against, so the marker is
// re-split from that path rather than from a string a caller parsed by hand:
// Windows spells it with backslashes and every other platform with slashes,
// and a reader must not have to know which.
//
// A directory that is not one of this build's markers, or addresses nothing
// inside its tree, reports ok=false. Trees other than the bundle and browser
// halves are never produced by this build.
func EmbeddedTreeName(standIn string) (tree, name string, ok bool) {
	return embeddedTreePath(standIn)
}

func (o ProfileOptions) bundles() fs.FS {
	if o.Bundles != nil {
		return o.Bundles
	}
	sub, err := fs.Sub(frontend.FS, "dist/bundles")
	if err != nil {
		return frontend.FS
	}
	return sub
}

func (o ProfileOptions) platform() string {
	if o.Platform != "" {
		return o.Platform
	}
	return loader.DefaultEnv().Platform
}

// bundleSource is one resolved bundle package.
type bundleSource struct {
	dir      string
	manifest []byte
	read     func(file string) (string, []byte, error)
}

// resolveBundle resolves one bundle package: installation first, then the
// profile's node_modules.
func resolveBundle(binName, packageName, profileDir string, options ProfileOptions) (*bundleSource, error) {
	installed := options.bundles()
	if data, err := fs.ReadFile(installed, path.Join(packageName, "package.json")); err == nil {
		// The marker is not a path: keep it as the layer names it and join nothing
		// onto it. A `dir + "/package.json"` concatenation under Windows turns
		// every separator into `\` and leaves `embedded:dist\bundles` to be opened
		// as a directory.
		dir := embeddedPrefix + path.Join("dist/bundles", packageName)
		return &bundleSource{dir: dir, manifest: data, read: func(file string) (string, []byte, error) {
			rel := path.Clean(path.Join(packageName, file))
			content, err := fs.ReadFile(installed, rel)
			return path.Join(dir, path.Clean(file)), content, err
		}}, nil
	}
	dir := filepath.Join(profileDir, "node_modules", filepath.FromSlash(packageName))
	if data, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		return &bundleSource{dir: dir, manifest: data, read: func(file string) (string, []byte, error) {
			p := filepath.Join(dir, filepath.FromSlash(file))
			content, err := os.ReadFile(p)
			return p, content, err
		}}, nil
	}
	quoted, _ := json.Marshal(packageName)
	return nil, fmt.Errorf("%s: cannot resolve profile bundle %s from the dsh installation or %s; "+
		"run 'dsh plugin --profile %s install' if its dependency is not installed",
		binName, quoted, profileDir, filepath.Base(profileDir))
}

// LoadProfileDirectory loads an already initialized profile directory.
// Retired bundles are removed from the stored bundle list first. Unreadable
// bundles and unsupported Host platforms are skipped and listed in
// SkippedBundles; nothing is printed.
func LoadProfileDirectory(binName, dir string, options ProfileOptions) (*Profile, error) {
	manifest, err := ReadProfileManifest(binName, dir)
	if err != nil {
		return nil, err
	}
	if manifest, err = dropRetiredBundles(dir, manifest); err != nil {
		return nil, err
	}
	profile := &Profile{Name: filepath.Base(dir), Dir: dir, PatchPath: filepath.Join(dir, ProfilePatchFilename)}
	for _, packageName := range manifest.Bundles() {
		layer, err := loadBundleLayer(binName, packageName, dir, options)
		if err != nil {
			profile.SkippedBundles = append(profile.SkippedBundles, SkippedBundle{PackageName: packageName, Reason: errorString(err)})
			continue
		}
		profile.Layers = append(profile.Layers, *layer)
	}
	if !options.SkipUserLayer && exists(profile.PatchPath) {
		patches, err := LoadOverlayPatches(binName, profile.PatchPath)
		if err != nil {
			return nil, err
		}
		profile.Patches = patches
	}
	return profile, nil
}

// errorString renders an error as JavaScript's String(error) does.
func errorString(err error) string {
	var platform *UnsupportedBundlePlatformError
	if errors.As(err, &platform) {
		return "UnsupportedBundlePlatformError: " + err.Error()
	}
	return "Error: " + err.Error()
}

func loadBundleLayer(binName, packageName, profileDir string, options ProfileOptions) (*ProfileLayer, error) {
	source, err := resolveBundle(binName, packageName, profileDir, options)
	if err != nil {
		return nil, err
	}
	bundleManifest, err := parseManifest(binName, source.dir+"/package.json", source.manifest)
	if err != nil {
		return nil, err
	}
	bundle, ok := bundleManifest.Bundle()
	if !ok {
		quoted, _ := json.Marshal(packageName)
		return nil, fmt.Errorf("%s: profile bundle %s declares no dsh.bundle in its package.json", binName, quoted)
	}
	if err := AssertBundlePlatform(bundle["platforms"], options.platform(), options.Facts); err != nil {
		return nil, err
	}
	files, err := BundlePatchFiles(bundle)
	if err != nil {
		return nil, err
	}
	layer := &ProfileLayer{
		PackageName: packageName, PackageDir: source.dir, Embedded: embeddedTreePathOK(source.dir),
	}
	for _, file := range files {
		label, content, err := source.read(file)
		layer.PatchPaths = append(layer.PatchPaths, label)
		if err != nil {
			return nil, fmt.Errorf("%s: failed to read overlay %s: %v", binName, label, err)
		}
		patches, err := parsePatchList(binName, label, string(content), "overlay")
		if err != nil {
			return nil, err
		}
		layer.Patches = append(layer.Patches, patches...)
	}
	return layer, nil
}

// LoadProfile loads a profile by name: a shipped template initializes a
// missing profile; then every `dsh.profile.bundles` entry is resolved to its
// patch layer and the profile's own patch file parsed.
func LoadProfile(binName, name, home string, options ProfileOptions) (*Profile, error) {
	dir, err := ResolveProfileDir(name, home)
	if err != nil {
		return nil, err
	}
	if !exists(filepath.Join(dir, "package.json")) {
		template, ok := ProfileTemplates[name]
		if !ok {
			quoted, _ := json.Marshal(name)
			return nil, fmt.Errorf("%s: profile %s does not exist; create it with 'dsh plugin --profile %s add <package>'", binName, quoted, name)
		}
		if err := InitProfile(dir, template.Bundles); err != nil {
			return nil, err
		}
	}
	manifest, err := ReadProfileManifest(binName, dir)
	if err != nil {
		return nil, err
	}
	if _, err := normalizeShippedProfile(name, dir, manifest); err != nil {
		return nil, err
	}
	return LoadProfileDirectory(binName, dir, options)
}

// ComposeEntries composes patch layers into the effective entry list over an
// empty root — the same single patch application the boot include makes.
func ComposeEntries(layers [][]include.PatchOptions, warn func(message string)) []loader.EntryOptions {
	return include.ComposeEntries(layers, warn)
}
