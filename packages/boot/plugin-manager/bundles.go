// Port of DSH packages/boot/plugin-manager/src/index.ts#readBundles,
// #listing, #setBundleEnabled, #selectBundle, #bundleRows and
// #declaredRows, plus operations.ts#bundleManifest and #saveManifest.
//
// Bundle layers are the profile's `dsh.profile.bundles` selection: this build
// can list them, select or deselect them, and show the rows they declare. It
// never installs, removes, or updates a package (HANDOFF §7 D6), so the
// registry-backed update eligibility of DSH (`update`) is not reported.

package pluginmanager

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	atomicwrite "github.com/zeokeel/zeokeel/packages/util/atomic-write"
	officialbundles "github.com/zeokeel/zeokeel/packages/util/official-bundles"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// Bundle availability values (DSH BundleInfo['availability']).
const (
	AvailabilityInstallation = "installation"
	AvailabilityProfile      = "profile"
	AvailabilityMissing      = "missing"
)

// ListBundles reads installed, installation-provided, and offline Official
// catalog bundles, plus the bundle names the profile selects.
func (m *PluginManager) ListBundles() ([]BundleInfo, error) {
	return m.readBundles(nil)
}

// readBundles is DSH readBundles: each name is read independently of the
// others, so one unreadable package cannot fail the listing.
func (m *PluginManager) readBundles(only map[string]bool) ([]BundleInfo, error) {
	var manifest appboot.ProfileManifest
	var installation []string
	err := readProfileState(func() error {
		read, err := appboot.ReadProfileManifest(binName, m.profile.Dir)
		if err != nil {
			return err
		}
		manifest = read
		installation, err = appboot.InstallationBundleNames(m.profile.Options)
		return err
	})
	if err != nil {
		return nil, err
	}
	selected := manifest.Bundles()
	recorded := map[string]any{}
	if dependencies, ok := manifest["dependencies"].(map[string]any); ok {
		recorded = dependencies
	}
	dependencies := make([]string, 0, len(recorded))
	for name := range recorded {
		dependencies = append(dependencies, name)
	}
	slices.Sort(dependencies)
	// DSH keeps manifest order; Go maps have none, so dependency order is
	// sorted (PARITY.md).
	shipped := map[string]bool{}
	for _, name := range installation {
		shipped[name] = true
	}
	catalog := map[string]officialbundles.OfficialBundleCatalogEntry{}
	catalogOrder := make([]string, 0, len(officialbundles.OfficialOnDemandCatalog))
	for _, entry := range officialbundles.OfficialOnDemandCatalog {
		if _, seen := catalog[entry.PackageName]; seen {
			continue
		}
		catalog[entry.PackageName] = entry
		catalogOrder = append(catalogOrder, entry.PackageName)
	}
	var names []string
	seen := map[string]bool{}
	add := func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		names = append(names, name)
	}
	for _, name := range selected {
		add(name)
	}
	for _, name := range dependencies {
		add(name)
	}
	for _, name := range installation {
		add(name)
	}
	for _, name := range catalogOrder {
		add(name)
	}
	platform, facts := m.hostPlatform()
	bundles := []BundleInfo{}
	for _, name := range names {
		if only != nil && !only[name] {
			continue
		}
		installed := slices.Contains(dependencies, name)
		optional := slices.Contains(officialbundles.OptionalBundles, name)
		enabled := slices.Contains(selected, name)
		isShipped := shipped[name]
		offered, hasOffered := catalog[name]
		official := optional || hasOffered
		var catalogMeta *Meta
		if hasOffered {
			catalogMeta = &Meta{Title: &offered.Meta.Title, Description: &offered.Meta.Description, Icon: offered.Meta.Icon}
		}
		var targetError *ManagementError
		if hasOffered && !installed && !isShipped {
			var platformError *ManagementError
			if err := appboot.AssertBundlePlatform(platformList(offered.Platforms), platform, facts); err != nil {
				platformError = managementError(err)
			}
			bundle := BundleInfo{
				Name: name, Official: official, Availability: AvailabilityMissing, Meta: catalogMeta,
				Enabled: enabled, Installed: installed, Optional: optional, Removable: enabled,
				Rows: []BundleRowInfo{}, Overrides: []string{},
			}
			if platformError != nil && platformError.Code == CodeUnsupportedPlatform {
				bundle.ListedByDefault = ptr(false)
			}
			switch {
			case platformError != nil:
				bundle.Error = platformError
			case targetError != nil:
				bundle.Error = targetError
			case enabled:
				bundle.Error = &ManagementError{Code: CodeNotBundle}
			}
			bundles = append(bundles, bundle)
			continue
		}
		owned := installed && !isShipped
		removable := owned || (enabled && !installed && !isShipped)
		var readOnlyReason *ReadOnlyReason
		if m.protectsManager(name) {
			readOnlyReason = ptr(ReadOnlyManagementRequired)
		}
		read := func() (BundleInfo, error) {
			info, err := m.readLayerManifest(name)
			availability := AvailabilityMissing
			if err == nil {
				if isShipped {
					availability = AvailabilityInstallation
				} else {
					availability = AvailabilityProfile
				}
			} else if isShipped {
				availability = AvailabilityInstallation
			} else if installed {
				availability = AvailabilityProfile
			}
			bundle := BundleInfo{
				Name: name, Official: official, Availability: availability, Meta: catalogMeta,
				Enabled: enabled, Installed: installed, Optional: optional,
				Removable: removable && readOnlyReason == nil, ReadOnlyReason: readOnlyReason,
				Rows: []BundleRowInfo{}, Overrides: []string{},
			}
			if errors.Is(err, errNotSelected) {
				// A bundle the profile never selected: the row reports that it is
				// installed and off, and stays switchable. The metadata comes from
				// the shipped copy, which the package lookup already reads.
				bundle.Availability = AvailabilityInstallation
				if bundle.Meta == nil {
					bundle.Meta = metaOf(m.packages, name)
				}
				return bundle, nil
			}
			if err != nil {
				return bundle, err
			}
			if owned {
				if spec, ok := dependencySpec(name, stringField(recorded[name]), m.profile.Dir); ok {
					bundle.Source = spec
				}
			}
			declared, hasBundle := info.Bundle()
			if !hasBundle {
				if enabled || hasOffered {
					bundle.Error = targetError
					if bundle.Error == nil {
						bundle.Error = &ManagementError{Code: CodeNotBundle}
					}
					return bundle, nil
				}
				return bundle, errNoBundles
			}
			if version := stringField(info["version"]); version != "" {
				bundle.Version = version
			}
			// The launcher ignores this display field, so an invalid value is a
			// metadata diagnostic, not a load error.
			listedByDefault, listingDiagnostic := listedByDefaultOf(declared)
			if listingDiagnostic == "" {
				bundle.ListedByDefault = listedByDefault
			}
			// An offered catalog entry ships its metadata; an installed bundle's
			// metadata is read from its package files.
			if bundle.Meta == nil {
				bundle.Meta = metaOf(m.packages, manifestName(info, name))
			}
			if listingDiagnostic != "" {
				meta := Meta{}
				if bundle.Meta != nil {
					meta = *bundle.Meta
				}
				if meta.Error == "" {
					meta.Error = listingDiagnostic
				} else {
					meta.Error += "; " + listingDiagnostic
				}
				bundle.Meta = &meta
			}
			if err := appboot.AssertBundlePlatform(declared["platforms"], platform, facts); err != nil {
				if failure := managementError(err); failure.Code == CodeUnsupportedPlatform {
					bundle.ListedByDefault = ptr(false)
					bundle.Error = failure
				} else {
					bundle.Error = failure
				}
			} else if targetError != nil {
				bundle.Error = targetError
			}
			if description := stringField(info["description"]); description != "" {
				bundle.Description = description
			}
			rows, overrides, err := m.declaredRows(name)
			if err != nil {
				return bundle, err
			}
			bundle.Rows, bundle.Overrides = rows, overrides
			return bundle, nil
		}
		bundle, err := read()
		if err != nil {
			if errors.Is(err, errNoBundles) {
				continue
			}
			if enabled || installed || optional || hasOffered {
				bundle.Error = targetError
				if bundle.Error == nil {
					bundle.Error = managementError(err)
				}
				bundles = append(bundles, bundle)
			}
			continue
		}
		bundles = append(bundles, bundle)
	}
	return bundles, nil
}

// errNoBundles reports a listed name the profile neither selects nor needs: it
// is dropped from the listing, as DSH drops a package without bundle metadata.
var errNoBundles = errors.New("no dsh.bundle")

// manifestName is the package name a manifest declares, or the listing name
// (DSH `info.name ?? name`).
func manifestName(info appboot.ProfileManifest, fallback string) string {
	if name := stringField(info["name"]); name != "" {
		return name
	}
	return fallback
}

// stringField is one string field of a manifest, when it carries one.
func stringField(value any) string {
	text, _ := value.(string)
	return text
}

// listedByDefaultOf reads `dsh.bundle.listedByDefault`, reporting an invalid
// value as a metadata diagnostic (DSH's listingDiagnostic).
func listedByDefaultOf(bundle map[string]any) (*bool, string) {
	value, present := bundle["listedByDefault"]
	if !present {
		return nil, ""
	}
	if listed, ok := value.(bool); ok {
		return &listed, ""
	}
	return nil, "dsh.bundle.listedByDefault must be a boolean"
}

// readLayerManifest reads the manifest of the layer the profile names for one
// bundle, or an error when no layer names it.
//
// The layer is read where it is declared, not through the bundle resolver:
// resolution asks "where can this package be loaded from", while a listed
// bundle has already been named by a layer (embedded, or a profile directory),
// and a shipped bundle has no file behind its `embedded:` root. Asking the
// resolver made shipped bundles fail their listing on Windows (the marker was
// opened as a path).
func (m *PluginManager) readLayerManifest(name string) (appboot.ProfileManifest, error) {
	// The profile's own copy first: a bundle the profile installed is read from
	// the package it declared a dependency on.
	if dir := filepath.Join(m.profile.Dir, "node_modules", filepath.FromSlash(name)); isDirectory(dir) {
		if pkg := appboot.PackageIn(dir, name); pkg != nil {
			return pkg.Manifest, nil
		}
	}
	// Then the layer the profile named for it — this build's shipped bundles
	// are an `embedded:dist/bundles/<name>` layer with no file behind the root.
	for _, layer := range m.layers(name) {
		if pkg := appboot.PackageIn(layer.PackageDir, name); pkg != nil {
			return pkg.Manifest, nil
		}
	}
	// Nothing on this machine names it: a bundle the profile never selected is
	// not an error, it is simply not selected — the listing then reports the
	// selection state and leaves the row switchable. (Only a selected bundle
	// that cannot be read is a failure, and a selected one is a layer by
	// definition, so this branch is the "not selected" case.)
	_, _, err := appboot.ReadBundleManifest(binName, name, m.profile.Dir, m.profile.Options)
	if err != nil && !isNotSelected(err) {
		return nil, err
	}
	return nil, errNotSelected
}

// errNotSelected is the listing's "this bundle has no layer of its own": the
// caller reports the bundle without a rows/overrides body rather than as a
// failed operation.
var errNotSelected = errors.New("plugin-manager: bundle is not selected")

// isNotSelected reports the resolver failure that means "no layer names it".
func isNotSelected(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no layer of profile")
}

// layers are the profile layers that name one bundle, in the order the
// profile composed them.
func (m *PluginManager) layers(name string) []appboot.ProfileLayer {
	profile, err := appboot.LoadProfileDirectory(binName, m.profile.Dir, m.profile.Options)
	if err != nil {
		return nil
	}
	var matched []appboot.ProfileLayer
	for _, layer := range profile.Layers {
		if layer.PackageName == name {
			matched = append(matched, layer)
		}
	}
	return matched
}

// isDirectory reports whether dir is a real directory on this machine.
func isDirectory(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

// declaredRows is DSH declaredRows: the rows a bundle's patch inserts and the
// existing rows it changes; an unreadable patch returns an error.
func (m *PluginManager) declaredRows(name string) ([]BundleRowInfo, []string, error) {
	pkg, err := appboot.LoadBundlePackage(binName, name, m.profile.Dir, m.profile.Options)
	if err != nil {
		return nil, nil, err
	}
	var inserts []include.PatchOptions
	var others []include.PatchOptions
	for _, patch := range pkg.Patches {
		if _, ok := patch["insert"]; ok {
			inserts = append(inserts, patch)
		} else {
			others = append(others, patch)
		}
	}
	// One entry per row id: the Loader keeps a single entry for an id,
	// whichever layer declared it last.
	live := map[string]string{}
	for _, entry := range m.loader.Entries() {
		if id := entry.LocalID(); id != "" {
			live[id] = entry.ID()
		}
	}
	rows := []BundleRowInfo{}
	for _, row := range flattenRows(appboot.ComposeEntries([][]include.PatchOptions{inserts}, nil)) {
		// Group rows are containers without a plugin inventory entry; their
		// children carry the switches.
		if row.ID() == "" || row.Name() == "" || row.IsGroup() {
			continue
		}
		info := BundleRowInfo{RowID: row.ID(), ModuleName: row.Name()}
		if entryID, ok := live[row.ID()]; ok {
			info.EntryID = &entryID
		}
		info.Meta = metaOf(m.packages, row.Name())
		rows = append(rows, info)
	}
	declaredIDs := map[string]bool{}
	for _, row := range rows {
		declaredIDs[row.RowID] = true
	}
	overrides := []string{}
	seen := map[string]bool{}
	for _, patch := range others {
		id := stringField(patch["id"])
		if id == "" || declaredIDs[id] || seen[id] {
			continue
		}
		seen[id] = true
		overrides = append(overrides, id)
	}
	return rows, overrides, nil
}

// SetBundleEnabled selects or removes a bundle layer while retaining
// installed dependencies.
func (m *PluginManager) SetBundleEnabled(name string, enabled bool) (ChangeResult, error) {
	return m.change(func(result *ChangeResult) (string, error) {
		if err := m.selectBundle(name, enabled); err != nil {
			return "", err
		}
		// A selected bundle's own rows must start (DSH reload's required ids).
		var required []string
		if enabled {
			rows, err := m.bundleRows(name)
			if err != nil {
				return "", err
			}
			for _, row := range rows {
				required = append(required, row.ID())
			}
		}
		if err := m.reloadInto(result, required); err != nil {
			return "", err
		}
		return "", nil
	}, changeRequest{Stage: StageEnable, Target: name, Enabled: &enabled}, "bundle")
}

// selectBundle is DSH selectBundle: validate the bundle, then save the
// selection in the profile manifest.
func (m *PluginManager) selectBundle(name string, enabled bool) error {
	manifest, err := appboot.ReadProfileManifest(binName, m.profile.Dir)
	if err != nil {
		return &pluginManagerError{message: "plugin-manager: failed to read the profile: " + err.Error(), code: ErrorProfileReadFailed}
	}
	previous := manifest.Bundles()
	if enabled || !slices.Contains(previous, name) {
		// An unresolvable package reports the resolver's own diagnostic
		// (operation-error); a resolvable package without `dsh.bundle` is
		// `not-bundle`.
		info, _, err := appboot.ReadBundleManifest(binName, name, m.profile.Dir, m.profile.Options)
		if err != nil {
			return err
		}
		declared, ok := info.Bundle()
		if !ok {
			return fail(CodeNotBundle)
		}
		if enabled {
			platform, facts := m.hostPlatform()
			if err := appboot.AssertBundlePlatform(declared["platforms"], platform, facts); err != nil {
				return err
			}
			if _, err := m.bundleRows(name); err != nil {
				return err
			}
		}
	}
	if !enabled && slices.Contains(previous, name) && m.protectsManager(name) {
		return fail(CodeManagementRequired)
	}
	bundles := previous
	if enabled {
		if !slices.Contains(previous, name) {
			bundles = append(slices.Clone(previous), name)
		}
	} else {
		bundles = make([]string, 0, len(previous))
		for _, entry := range previous {
			if entry != name {
				bundles = append(bundles, entry)
			}
		}
	}
	if slices.Equal(previous, bundles) {
		return nil
	}
	next := withBundles(manifest, bundles)
	if err := saveManifest(m.profile.Dir, next); err != nil {
		return err
	}
	if enabled {
		m.protectsManager(name)
	}
	return nil
}

// bundleRows is DSH bundleRows: the composed rows a bundle's patch declares.
func (m *PluginManager) bundleRows(name string) ([]loader.EntryOptions, error) {
	pkg, err := appboot.LoadBundlePackage(binName, name, m.profile.Dir, m.profile.Options)
	if err != nil {
		return nil, err
	}
	return flattenRows(appboot.ComposeEntries([][]include.PatchOptions{pkg.Patches}, nil)), nil
}

// protectsManager is DSH protectsManager: a bundle that carries plugin
// management stays selected, even if its files later become unreadable.
func (m *PluginManager) protectsManager(name string) bool {
	m.mu.Lock()
	if m.managementBundles[name] {
		m.mu.Unlock()
		return true
	}
	m.mu.Unlock()
	rows, err := m.bundleRows(name)
	if err != nil {
		// Unreadable bundles contribute no new rows; listBundles reports
		// their diagnostics.
		return false
	}
	owner := m.ownerEntryID()
	for _, row := range rows {
		if officialbundles.ProtectedPlugins[row.Name()] || "include:"+row.ID() == owner {
			m.mu.Lock()
			if m.managementBundles == nil {
				m.managementBundles = map[string]bool{}
			}
			m.managementBundles[name] = true
			m.mu.Unlock()
			return true
		}
	}
	return false
}

// platformList spells a decoded string list as the JSON value
// appboot.AssertBundlePlatform validates (a `[]any`).
func platformList(values []string) any {
	if values == nil {
		return nil
	}
	out := make([]any, len(values))
	for index, value := range values {
		out[index] = value
	}
	return out
}

// hostPlatform is `process.platform` for this Host, with the facts that admit
// `wsl` bundles.
func (m *PluginManager) hostPlatform() (string, appboot.HostEnvironmentFacts) {
	options := m.profile.Options
	platform := options.Platform
	if platform == "" {
		platform = loader.DefaultEnv().Platform
	}
	return platform, options.Facts
}

// withBundles returns manifest with `dsh.profile.bundles` replaced, keeping
// every other field.
func withBundles(manifest appboot.ProfileManifest, bundles []string) appboot.ProfileManifest {
	out := appboot.ProfileManifest{}
	for key, value := range manifest {
		out[key] = value
	}
	dsh := map[string]any{}
	if existing, ok := manifest["dsh"].(map[string]any); ok {
		for key, value := range existing {
			dsh[key] = value
		}
	}
	profile := map[string]any{}
	if existing, ok := dsh["profile"].(map[string]any); ok {
		for key, value := range existing {
			profile[key] = value
		}
	}
	list := make([]any, len(bundles))
	for index, name := range bundles {
		list[index] = name
	}
	profile["bundles"] = list
	dsh["profile"] = profile
	out["dsh"] = dsh
	return out
}

// saveManifest is DSH saveManifest: write the manifest atomically (2-space
// JSON, trailing newline, 0600). Go maps have no key order, so keys are
// written sorted (PARITY.md).
func saveManifest(dir string, manifest appboot.ProfileManifest) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return atomicwrite.WriteFileAtomic(filepath.Join(dir, "package.json"), append(data, '\n'), atomicwrite.WriteFileAtomicOptions{Mode: 0o600})
}

// dependencySpec is DSH install-spec.ts#dependencySpec: the spec an
// installation would use for a saved profile dependency.
func dependencySpec(name, recorded, profileDir string) (string, bool) {
	if recorded == "" {
		return "", false
	}
	for _, prefix := range []string{"file:", "link:"} {
		if strings.HasPrefix(recorded, prefix) {
			path := strings.TrimPrefix(recorded, prefix)
			if strings.HasPrefix(path, "~/") {
				if home, err := os.UserHomeDir(); err == nil {
					path = filepath.Join(home, path[2:])
				}
			}
			if !filepath.IsAbs(path) {
				path = filepath.Join(profileDir, path)
			}
			return prefix + path, true
		}
	}
	if isNonRegistryValue(recorded) {
		return stripHTTPUserInfo(recorded), true
	}
	return fmt.Sprintf("%s@%s", name, recorded), true
}

// isNonRegistryValue is DSH NON_REGISTRY_VALUE: a saved Git URL or tarball URL.
func isNonRegistryValue(recorded string) bool {
	lower := strings.ToLower(recorded)
	if strings.Contains(lower, "://") && !strings.HasPrefix(lower, "http") {
		return true
	}
	return strings.HasPrefix(lower, "git+") || strings.HasPrefix(lower, "github:") ||
		strings.HasPrefix(lower, "gitlab:") || strings.HasPrefix(lower, "bitbucket:")
}

// stripHTTPUserInfo is DSH HTTP_USER_INFO: drop `user:password@` from an
// http(s) URL, which would otherwise leak a credential into the listing.
func stripHTTPUserInfo(value string) string {
	scheme := ""
	rest := value
	for _, prefix := range []string{"http://", "https://"} {
		if strings.HasPrefix(value, prefix) {
			scheme, rest = prefix, value[len(prefix):]
			break
		}
	}
	if scheme == "" {
		return value
	}
	at := strings.LastIndex(rest, "@")
	slash := strings.Index(rest, "/")
	if at < 0 || (slash >= 0 && at > slash) {
		return value
	}
	return scheme + rest[at+1:]
}
