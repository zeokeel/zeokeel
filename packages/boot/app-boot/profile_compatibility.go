// Port of DSH packages/boot/app-boot/src/profile-compatibility.ts (the reader
// half: the profile's compatibility permissions, readable before any Cordis
// plugins load).
//
// The writer (`setProfileVersionExemption`, an interactive grant) belongs to
// plugin-manager's management surface and stays there.

package appboot

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// ProfileCompatibilityFilename is DSH PROFILE_COMPATIBILITY_FILENAME:
// independent profile metadata; neither package manifests nor Cordis patches
// carry grants.
const ProfileCompatibilityFilename = "compatibility.json"

// profilePackageName is DSH PACKAGE_NAME: a published or scoped npm package
// name.
var profilePackageName = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)

// ProfileCompatibility is what one profile's compatibility file currently
// authorizes, and what is wrong with it (DSH `ProfileCompatibility`).
type ProfileCompatibility struct {
	// Exemptions are accepted exact package-name@version keys mapped to their
	// allowed DSH versions.
	Exemptions map[string][]string
	// Warnings are human-readable problems; empty when every record was
	// accepted.
	Warnings []string
	// Rewritable is whether the file holds nothing this reader rejected.
	Rewritable bool
}

// IsExactPluginVersion is DSH `isExactPluginVersion`: a canonical exact SemVer,
// including build metadata; false for ranges, prefixes, whitespace and
// malformed versions.
func IsExactPluginVersion(value string) bool {
	parsed, ok := parseSemver(value)
	if !ok {
		return false
	}
	canonical := strconv.FormatInt(parsed.major, 10) + "." +
		strconv.FormatInt(parsed.minor, 10) + "." + strconv.FormatInt(parsed.patch, 10)
	if len(parsed.prerelease) > 0 {
		canonical += "-" + strings.Join(parsed.prerelease, ".")
	}
	if len(parsed.build) > 0 {
		canonical += "+" + strings.Join(parsed.build, ".")
	}
	return value == canonical
}

// ReadProfileCompatibility is DSH `readProfileCompatibility`: a missing file
// authorizes nothing; an unreadable or unparsable file authorizes nothing and
// is reported instead of failing, so a bad file can never make the profile
// unusable; rejected records are skipped while the remaining valid ones still
// apply.
func ReadProfileCompatibility(profileDir string) ProfileCompatibility {
	filename := filepath.Join(profileDir, ProfileCompatibilityFilename)
	unreadable := func(reason string) ProfileCompatibility {
		return ProfileCompatibility{
			Exemptions: map[string][]string{},
			Warnings:   []string{filename + " " + reason + "; treating the profile as having no exemptions"},
		}
	}
	data, err := os.ReadFile(filename)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ProfileCompatibility{Exemptions: map[string][]string{}, Warnings: []string{}, Rewritable: true}
		}
		return unreadable("cannot be read (" + err.Error() + ")")
	}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return unreadable("is not valid JSON (" + err.Error() + ")")
	}
	records, ok := decoded.(map[string]any)
	if !ok {
		return unreadable("must map exact package@version keys to DSH version lists")
	}
	exemptions := map[string][]string{}
	warnings := []string{}
	for key, value := range records {
		separator := strings.LastIndex(key, "@")
		if separator <= 0 || !profilePackageName.MatchString(key[:separator]) ||
			!IsExactPluginVersion(key[separator+1:]) {
			warnings = append(warnings, filename+": "+quoteJSON(key)+
				" is not an exact package-name@version key; the record is ignored")
			continue
		}
		versions, ok := versionListOf(value)
		if !ok {
			warnings = append(warnings, filename+": "+key+
				" must contain a list of exact DSH versions; the record is ignored")
			continue
		}
		exemptions[key] = versions
	}
	return ProfileCompatibility{Exemptions: exemptions, Warnings: warnings, Rewritable: len(warnings) == 0}
}

// versionListOf validates one exemption value.
func versionListOf(value any) ([]string, bool) {
	list, ok := value.([]any)
	if !ok {
		return nil, false
	}
	versions := make([]string, 0, len(list))
	for _, item := range list {
		version, ok := item.(string)
		if !ok || !IsExactPluginVersion(version) {
			return nil, false
		}
		versions = append(versions, version)
	}
	return versions, true
}

// quoteJSON renders a value the way `JSON.stringify(value)` spells a string.
func quoteJSON(value string) string { return MarshalJSONText(value) }
