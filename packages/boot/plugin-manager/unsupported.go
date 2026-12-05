// Port of the DSH plugin-manager entry points this build answers without a
// package manager: registries, version exemptions, and the installation,
// removal, update, inspection, and detail calls.
//
// HANDOFF §7 D6: this build runs source plugins only, so installation,
// removal, and the marketplace are refused with DSH's own failure shapes —
// the same records (ChangeResult, PluginSpecInspection, PluginVersionList) the
// client already renders, carrying an `operation-error` diagnostic.

package pluginmanager

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
)

// UnsupportedText is the diagnostic every refused package operation carries.
// DSH has no such path: this build installs nothing, so the wording states the
// product decision instead of pretending pnpm failed.
const UnsupportedText = "this build installs no packages: its plugins are compiled in, so only compiled-in plugins can be enabled, disabled, or configured"

// unsupportedError is the management error of a refused package operation.
func unsupportedError() *ManagementError {
	return &ManagementError{Code: CodeOperationError, Diagnostic: UnsupportedText}
}

// inspectAccepted builds an accepted inspection record.
func inspectAccepted(kind string, registry *string, name, version, description string, bundle *bool, host string) PluginSpecInspection {
	return PluginSpecInspection{
		Status: InspectionAccepted, Kind: kind, Bundle: bundle, Registry: registry,
		Host: host, Name: name, Version: version, Description: description,
	}
}

// refusedInspection builds a refusal record.
func refusedInspection(problem, reason string) PluginSpecInspection {
	return PluginSpecInspection{Status: InspectionRefused, Problem: problem, Reason: reason}
}

// Inspect reads what a spec names before installing it.
//
// DSH's spec-level answers are reproduced exactly: a spec neither the package
// manager nor the registry would take is refused `invalid-spec` with the
// parser's reason; a missing local path or tarball is `not-a-package`; a git
// spec, a tarball URL, and a readable local package are accepted with the
// facts the spec itself carries. Only the registry-manifest lookup needs pnpm
// and the network, which this build never performs (HANDOFF §0), so a
// registry name that is not already installed is refused with the product
// diagnostic.
func (m *PluginManager) Inspect(spec string, options *inspectOptions) (PluginSpecInspection, error) {
	parsed, err := ParseInstallSpec(spec)
	if err != nil {
		var invalid *InvalidInstallSpecError
		if !errors.As(err, &invalid) {
			return PluginSpecInspection{}, err
		}
		return refusedInspection(ProblemInvalidSpec, invalid.Reason), nil
	}
	known := m.knownPackageNames()
	registry := m.registryPlan(options)
	switch parsed.Kind {
	case SpecKindGit:
		// A git spec says nothing about a bundle declaration: DSH answers
		// `bundle: null` here, not `false`.
		return inspectAccepted(SpecKindGit, registry, "", "", "", nil, parsed.Host), nil
	case SpecKindTarball:
		if parsed.Path != "" && !statPath(parsed.Path) {
			return refusedInspection(ProblemNotPackage, "the tarball does not exist"), nil
		}
		return inspectAccepted(SpecKindTarball, registry, "", "", "", nil, parsed.Host), nil
	case SpecKindPath:
		if !statPath(parsed.Path) {
			return refusedInspection(ProblemNotPackage, "the path does not exist"), nil
		}
		manifest, err := readPackageManifest(filepath.Join(parsed.Path, "package.json"))
		if err != nil {
			return refusedInspection(ProblemNotPackage, "no readable package.json at the path: "+messageOf(err)), nil
		}
		name, _ := manifest["name"].(string)
		if name == "" {
			return refusedInspection(ProblemNotPackage, "the package.json names no package"), nil
		}
		if known[name] {
			return refusedInspection(ProblemInstalled, name+" is already installed"), nil
		}
		inspection := inspectionOf(SpecKindPath, manifest, registry)
		if inspection.Bundle == nil || !*inspection.Bundle {
			return refusedInspection(ProblemNotBundle, name+" declares no dsh.bundle"), nil
		}
		return inspection, nil
	default:
		if known[parsed.Name] {
			return refusedInspection(ProblemInstalled, parsed.Name+" is already installed"), nil
		}
		return refusedInspection(ProblemUnknown, UnsupportedText), nil
	}
}

// ListVersions reads the published versions newer than an installed registry
// package's version.
//
// DSH's pre-pnpm refusal is reproduced exactly: a name that is not a
// third-party package installed in this profile, a read-only management
// bundle, or a source that is not one registry spec is `not-updatable` with
// DSH's own reason. Asking a registry for the versions needs pnpm and the
// network, which this build never performs.
func (m *PluginManager) ListVersions(name string, options *inspectOptions) (PluginVersionList, error) {
	listing, err := m.readBundles(map[string]bool{name: true})
	if err != nil {
		return PluginVersionList{}, err
	}
	var bundle *BundleInfo
	for index := range listing {
		if listing[index].Name == name {
			bundle = &listing[index]
		}
	}
	refusal := updateRefusal(bundle, name)
	if refusal.reason != "" {
		return PluginVersionList{Status: InspectionRefused, Problem: ProblemNotUpdatable, Reason: refusal.reason, Attempts: []RegistryAttempt{}}, nil
	}
	if refusal.git {
		return PluginVersionList{Status: InspectionRefused, Problem: ProblemNotUpdatable,
			Reason: name + " is installed from Git, which lists no versions", Attempts: []RegistryAttempt{}}, nil
	}
	return PluginVersionList{Status: InspectionRefused, Problem: ProblemUnknown, Reason: UnsupportedText, Attempts: []RegistryAttempt{}}, nil
}

// InstallBundle installs a package through pnpm.
//
// DSH's pre-pnpm rejections are reproduced exactly: an empty spec or one that
// starts with `-` is `invalid-spec`, thrown before the registry loop and so
// before any progress is announced. Everything past that needs pnpm, so the
// result is the product decision as `operation-error`, announced the way DSH
// announces an installer that cannot run: the first registry attempt
// (`install-state` with `installing`), then one failing run carrying the
// diagnostic (`install-log`, `stderr`, no exit code). The answer names the
// registry it asked, so the client's attempt list is the announced one.
func (m *PluginManager) InstallBundle(spec string, options *InstallBundleOptions) (ChangeResult, error) {
	enabled := true
	if options != nil && options.Enabled != nil {
		enabled = *options.Enabled
	}
	result := ChangeResult{
		Changed:     false,
		Application: ApplicationFailed,
		Stage:       StageInstall,
		Target:      spec,
		Enabled:     &enabled,
	}
	if strings.TrimSpace(spec) == "" || strings.HasPrefix(spec, "-") {
		result.Error = &ManagementError{Code: CodeInvalidSpec}
		return result, nil
	}
	requestID := ""
	if options != nil {
		requestID = options.RequestID
	}
	plan, err := m.installRegistryPlan(options)
	if err != nil {
		// An unusable configured registry fails the installation before the
		// registry loop, so nothing is announced (DSH's `normalizeRegistry`
		// throw reaches `managementError` the same way).
		result.Error = &ManagementError{Code: CodeOperationError, Diagnostic: err.Error()}
		return result, nil
	}
	registry := plan[0]
	m.emitInstallState(PluginInstallProgress{
		RequestID: requestID,
		Phase:     InstallPhaseInstalling,
		Attempt:   &InstallAttempt{Registry: registry, Index: 1, Total: len(plan)},
	})
	m.emitInstallLog(PluginInstallLogChunk{
		RequestID:   requestID,
		JobID:       newJobID(),
		Argv:        installRunArgs(spec, options, registry),
		Cwd:         m.profile.Dir,
		Stream:      StreamStderr,
		Text:        UnsupportedText,
		ExitCodeSet: true,
	})
	result.Registries = []*string{registry}
	result.Error = unsupportedError()
	return result, nil
}

// UpdateBundle replaces an installed bundle with a newer version.
//
// DSH's pre-pnpm rejections are reproduced exactly: a target that cannot be
// updated is `invalid-spec` with DSH's reason, and a version that is not newer
// than the installed one is `invalid-spec` with DSH's text. DSH announces
// `checking` before either check, so this does too; the later steps
// (`removing`/`installing`/`restoring`) need pnpm, so a valid target is refused
// with the product decision and no further step.
func (m *PluginManager) UpdateBundle(name, version string, options *UpdateBundleOptions) (PluginUpdateResult, error) {
	requestID := ""
	if options != nil {
		requestID = options.RequestID
	}
	m.emitUpdateState(PluginUpdateProgress{RequestID: requestID, Step: UpdateStepChecking})
	from := ""
	refusedBefore := func(management *ManagementError) (PluginUpdateResult, error) {
		return PluginUpdateResult{
			From: from, To: version, Step: "check",
			Result: ChangeResult{Changed: false, Application: ApplicationFailed, Stage: StageInstall, Target: name, Error: management},
		}, nil
	}
	listing, err := m.readBundles(map[string]bool{name: true})
	if err != nil {
		return PluginUpdateResult{}, err
	}
	var bundle *BundleInfo
	for index := range listing {
		if listing[index].Name == name {
			bundle = &listing[index]
		}
	}
	refusal := updateRefusal(bundle, name)
	if refusal.reason != "" {
		return refusedBefore(&ManagementError{Code: CodeInvalidSpec, Diagnostic: refusal.reason})
	}
	if bundle != nil && bundle.Version != "" {
		from = bundle.Version
	}
	if !isNewerVersion(version, from) {
		return refusedBefore(&ManagementError{Code: CodeInvalidSpec,
			Diagnostic: version + " is not a version newer than the installed " + from})
	}
	return refusedBefore(unsupportedError())
}

// RemoveBundle unloads and removes a profile-owned bundle dependency.
//
// DSH's pre-pnpm rejection is reproduced exactly: a name no bundle holds, or
// one the profile may not drop, is `not-removable`. The removal itself needs
// pnpm, so a removable dependency is refused with the product decision.
func (m *PluginManager) RemoveBundle(name string) (ChangeResult, error) {
	result := ChangeResult{
		Changed:     false,
		Application: ApplicationFailed,
		Stage:       StageRemove,
		Target:      name,
		Error:       &ManagementError{Code: CodeNotRemovable},
	}
	listing, err := m.readBundles(map[string]bool{name: true})
	if err != nil {
		return ChangeResult{}, err
	}
	for _, bundle := range listing {
		if bundle.Name == name && bundle.Removable {
			result.Error = unsupportedError()
			return result, nil
		}
	}
	return result, nil
}

// updateRefusal is DSH `updateRefusal`: the target an update can replace, or
// the reason it cannot.
type updateRefusalResult struct {
	reason string
	git    bool
}

func updateRefusal(bundle *BundleInfo, name string) updateRefusalResult {
	if bundle == nil || !bundle.Installed || bundle.Availability != AvailabilityProfile || bundle.Official ||
		bundle.Source == "" {
		return updateRefusalResult{reason: name + " is not a third-party package installed in this profile"}
	}
	if bundle.ReadOnlyReason != nil {
		return updateRefusalResult{reason: bundle.Name + " carries plugin management and cannot be removed"}
	}
	if bundle.Version == "" || !exactVersion.MatchString(bundle.Version) {
		return updateRefusalResult{reason: bundle.Name + " declares no semver version"}
	}
	if PinnedGitOrigin(bundle.Source) != "" {
		return updateRefusalResult{git: true}
	}
	parsed := ParsedForRegistry(bundle.Source)
	if parsed.Kind != SpecKindRegistry || parsed.Name != bundle.Name ||
		(parsed.Range != nil && strings.Contains(*parsed.Range, ":")) {
		return updateRefusalResult{reason: bundle.Name + " is installed neither from a registry under its own name nor from a Git commit"}
	}
	return updateRefusalResult{}
}

// WaitForInstall recovers the result of an active installation without
// cancelling it. No installation ever runs here, so DSH's answer for an
// unknown request id is exact: null.
func (m *PluginManager) WaitForInstall(requestID string) (*ChangeResult, error) {
	return nil, nil
}

// CancelInstall stops an installation this manager owns. No installation ever
// runs here, so the answer is DSH's `not-running`.
func (m *PluginManager) CancelInstall(requestID string) (PluginInstallCancellation, error) {
	return PluginInstallCancellation{Status: CancellationNotRunning}, nil
}

// Registries reads the registries this manager asks: the configured first one
// and its fallbacks. DSH also reports what pnpm's own configuration names;
// this build runs no pnpm, so `resolved` is null, exactly as DSH reports it
// when pnpm could not be read.
func (m *PluginManager) Registries() (PluginRegistries, error) {
	result := PluginRegistries{FallbackRegistries: []string{}}
	if m.options.Registry != "" {
		normalized, err := normalizeRegistry(m.options.Registry)
		if err != nil {
			return PluginRegistries{}, err
		}
		result.Registry = &normalized
	}
	for _, candidate := range m.options.FallbackRegistries {
		normalized, err := normalizeRegistry(candidate)
		if err != nil {
			return PluginRegistries{}, err
		}
		result.FallbackRegistries = append(result.FallbackRegistries, normalized)
	}
	return result, nil
}

// normalizeRegistry is DSH normalizeRegistry: the form pnpm compares
// registries in, with a lower-case host and a trailing slash.
func normalizeRegistry(value string) (string, error) {
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("a registry must be an http(s) URL: %s", value)
	}
	parsed.Host = strings.ToLower(parsed.Host)
	if !strings.HasSuffix(parsed.Path, "/") {
		parsed.Path += "/"
	}
	return parsed.String(), nil
}

// exactVersion is DSH isExactPluginVersion: a canonical SemVer, including
// build metadata, without a leading `v`, a range, or whitespace.
var exactVersion = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-((?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*))?(?:\+([0-9a-zA-Z-]+(?:\.[0-9a-zA-Z-]+)*))?$`)

// packageName is DSH PACKAGE_NAME: a published or scoped npm package name.
var packageName = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)

// ListVersionExemptions reads exact plugin-version exemptions saved in this
// profile (DSH readProfileCompatibility): a missing file authorizes nothing,
// and a bad record is reported instead of failing.
func (m *PluginManager) ListVersionExemptions() (VersionExemptions, error) {
	result := VersionExemptions{Exemptions: map[string][]string{}, Warnings: []string{}}
	filename := filepath.Join(m.profile.Dir, compatibilityFilename)
	data, err := os.ReadFile(filename)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return result, nil
		}
		result.Warnings = append(result.Warnings, fmt.Sprintf("%s cannot be read (%s); treating the profile as having no exemptions", filename, err.Error()))
		return result, nil
	}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("%s is not valid JSON (%s)", filename, err.Error()))
		return result, nil
	}
	records, ok := decoded.(map[string]any)
	if !ok {
		result.Warnings = append(result.Warnings, fmt.Sprintf("%s must map exact package@version keys to DSH version lists", filename))
		return result, nil
	}
	for key, value := range records {
		separator := strings.LastIndex(key, "@")
		if separator <= 0 || !packageName.MatchString(key[:separator]) || !exactVersion.MatchString(key[separator+1:]) {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s: %q is not an exact package-name@version key; the record is ignored", filename, key))
			continue
		}
		list, ok := value.([]any)
		if !ok {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s: %s must contain a list of exact DSH versions; the record is ignored", filename, key))
			continue
		}
		versions := make([]string, 0, len(list))
		valid := true
		for _, entry := range list {
			version, ok := entry.(string)
			if !ok || !exactVersion.MatchString(version) {
				valid = false
				break
			}
			versions = append(versions, version)
		}
		if !valid {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s: %s must contain a list of exact DSH versions; the record is ignored", filename, key))
			continue
		}
		result.Exemptions[key] = versions
	}
	return result, nil
}

// registryPlan is DSH `registryPlan(...)[0]`: the registry an install asks
// first — the caller's, else the configured one, else none.
func (m *PluginManager) registryPlan(options *inspectOptions) *string {
	if options != nil && options.Registry != nil && *options.Registry != "" {
		if normalized, err := normalizeRegistry(*options.Registry); err == nil {
			return &normalized
		}
	}
	registries, err := m.Registries()
	if err == nil && registries.Registry != nil {
		return registries.Registry
	}
	return nil
}

// installRegistryPlan is DSH `registryPlan(options?.registry, await
// this.registries())`: every registry this installation may ask, first to last.
// The refused installation announces the first attempt from it, so `attempt`'s
// index and total are DSH's. An unusable configured registry is DSH's
// `normalizeRegistry` throw: the installation fails before any attempt.
func (m *PluginManager) installRegistryPlan(options *InstallBundleOptions) ([]*string, error) {
	requested := (*string)(nil)
	if options != nil && options.Registry != nil && *options.Registry != "" {
		normalized, err := normalizeRegistry(*options.Registry)
		if err != nil {
			return nil, err
		}
		requested = &normalized
	}
	registries, err := m.Registries()
	if err != nil {
		return nil, err
	}
	return RegistryPlan(requested, registries), nil
}

// knownPackageNames is DSH's `known` set: the profile's bundle selection, its
// dependencies, and the installation's dependencies.
func (m *PluginManager) knownPackageNames() map[string]bool {
	known := map[string]bool{}
	manifest, err := appboot.ReadProfileManifest(binName, m.profile.Dir)
	if err == nil {
		for _, name := range manifest.Bundles() {
			known[name] = true
		}
		if dependencies, ok := manifest["dependencies"].(map[string]any); ok {
			for name := range dependencies {
				known[name] = true
			}
		}
	}
	if installation, err := appboot.InstallationBundleNames(m.profile.Options); err == nil {
		for _, name := range installation {
			known[name] = true
		}
	}
	return known
}

// readPackageManifest reads one package.json as a plain object.
func readPackageManifest(filename string) (map[string]any, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, err
	}
	if manifest == nil {
		return nil, errors.New("the manifest is not an object")
	}
	return manifest, nil
}

// messageOf is DSH `messageOf`: an error's message.
func messageOf(err error) string { return err.Error() }

// inspectionOf is DSH `inspectionOf`: the accepted record of a manifest read
// from a path or a registry answer.
func inspectionOf(kind string, manifest map[string]any, registry *string) PluginSpecInspection {
	bundle := false
	if declared, ok := manifest["dsh"].(map[string]any); ok {
		if patch, ok := declared["bundle"]; ok && patch != nil {
			if _, isObject := patch.(map[string]any); isObject {
				bundle = true
			}
		}
	}
	name, _ := manifest["name"].(string)
	version, _ := manifest["version"].(string)
	description, _ := manifest["description"].(string)
	return inspectAccepted(kind, registry, name, version, description, &bundle, "")
}

// semverMatch is the exact SemVer split DSH's `semver.valid`/`semver.gt` use.
var semverMatch = exactVersion

// isNewerVersion reports whether version is a valid SemVer greater than from.
func isNewerVersion(version, from string) bool {
	next, ok := parseSemver(version)
	if !ok {
		return false
	}
	current, ok := parseSemver(from)
	if !ok {
		return false
	}
	return compareSemver(next, current) > 0
}

// semver is one parsed version.
type semver struct {
	major, minor, patch int
	prerelease          []string
}

// parseSemver reads a canonical SemVer (build metadata ignored).
func parseSemver(value string) (semver, bool) {
	match := semverMatch.FindStringSubmatch(value)
	if match == nil {
		return semver{}, false
	}
	parsed := semver{}
	var err error
	if parsed.major, err = strconv.Atoi(match[1]); err != nil {
		return semver{}, false
	}
	if parsed.minor, err = strconv.Atoi(match[2]); err != nil {
		return semver{}, false
	}
	if parsed.patch, err = strconv.Atoi(match[3]); err != nil {
		return semver{}, false
	}
	if match[4] != "" {
		parsed.prerelease = strings.Split(match[4], ".")
	}
	return parsed, true
}

// compareSemver orders two versions (SemVer precedence).
func compareSemver(a, b semver) int {
	for _, pair := range [][2]int{{a.major, b.major}, {a.minor, b.minor}, {a.patch, b.patch}} {
		if pair[0] != pair[1] {
			if pair[0] < pair[1] {
				return -1
			}
			return 1
		}
	}
	if len(a.prerelease) == 0 && len(b.prerelease) == 0 {
		return 0
	}
	if len(a.prerelease) == 0 {
		return 1
	}
	if len(b.prerelease) == 0 {
		return -1
	}
	for index := 0; index < len(a.prerelease) && index < len(b.prerelease); index++ {
		left, right := a.prerelease[index], b.prerelease[index]
		if left == right {
			continue
		}
		leftNumber, leftErr := strconv.Atoi(left)
		rightNumber, rightErr := strconv.Atoi(right)
		switch {
		case leftErr == nil && rightErr == nil:
			if leftNumber < rightNumber {
				return -1
			}
			return 1
		case leftErr == nil:
			return -1
		case rightErr == nil:
			return 1
		case left < right:
			return -1
		default:
			return 1
		}
	}
	if len(a.prerelease) < len(b.prerelease) {
		return -1
	}
	if len(a.prerelease) > len(b.prerelease) {
		return 1
	}
	return 0
}
