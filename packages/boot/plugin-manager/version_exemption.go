// Port of DSH packages/boot/app-boot/src/profile-compatibility.ts's writer
// (`setProfileVersionExemption`, `validatePluginVersionExemption`), owned by
// the management surface: only the plugin manager grants or revokes a
// profile's compatibility exemptions.
//
// The reader half lives in app-boot (`ReadProfileCompatibility`), and the
// startup preflight consults exactly this file, so a grant changes whether an
// incompatible plugin row is admitted.

package pluginmanager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
	atomicwrite "github.com/zeokeel/zeokeel/packages/util/atomic-write"
)

// SetVersionExemption grants or revokes one exact plugin/runtime exemption
// (DSH `setProfileVersionExemption` through `change`): an incompatible
// plugin@version may then run under exactly this DSH runtime version.
func (m *PluginManager) SetVersionExemption(packageVersion, runtimeVersion string, enabled, acceptRisk bool) (ChangeResult, error) {
	return m.change(func(result *ChangeResult) (string, error) {
		if err := setProfileVersionExemption(m.profile.Dir, packageVersion, runtimeVersion, enabled, acceptRisk); err != nil {
			return "", err
		}
		if err := m.reloadInto(result, nil); err != nil {
			return "", err
		}
		return "", nil
	}, changeRequest{Stage: StageEnable, Target: packageVersion, Enabled: &enabled}, "bundle",
		exemptionOperationIdentity(packageVersion, runtimeVersion))
}

// validatePluginVersionExemption is DSH `validatePluginVersionExemption`: an
// exact npm package-name@version plus an exact DSH runtime version.
func validatePluginVersionExemption(packageVersion, runtimeVersion string) error {
	separator := strings.LastIndex(packageVersion, "@")
	if separator <= 0 || !packageName.MatchString(packageVersion[:separator]) ||
		!appboot.IsExactPluginVersion(packageVersion[separator+1:]) ||
		!appboot.IsExactPluginVersion(runtimeVersion) {
		return errors.New("Version exemptions require an exact npm package-name@version and an exact DSH runtime version")
	}
	return nil
}

// exemptionOperationIdentity is DSH `exemptionOperationIdentity`: the
// canonical package identity an operation record carries, never the raw
// request. An invalid request records a null target and lets the operation
// report the validation failure.
func exemptionOperationIdentity(packageVersion, runtimeVersion string) changeIdentity {
	if validatePluginVersionExemption(packageVersion, runtimeVersion) != nil {
		return changeIdentity{}
	}
	separator := strings.LastIndex(packageVersion, "@")
	name := packageVersion[:separator]
	return changeIdentity{Target: &name, Version: packageVersion[separator+1:]}
}

// setProfileVersionExemption is DSH `setProfileVersionExemption`: validate,
// then rewrite the profile's compatibility file under its own file lock, in
// the file's own key order.
func setProfileVersionExemption(profileDir, packageVersion, runtimeVersion string, enabled, acceptRisk bool) error {
	if err := validatePluginVersionExemption(packageVersion, runtimeVersion); err != nil {
		return err
	}
	if enabled && !acceptRisk {
		return errors.New("Incompatible plugins may cause crashes or data loss. To grant this exact-version exemption, explicitly acknowledge the risk with --accept-risk (acceptRisk: true).")
	}
	current := appboot.DshRuntimeVersion
	if enabled && runtimeVersion != current {
		return fmt.Errorf("Cannot approve DSH %s: this application runs DSH %s. Use --dsh-version %s.", runtimeVersion, current, current)
	}
	if err := os.MkdirAll(profileDir, 0o777); err != nil {
		return err
	}
	filename := filepath.Join(profileDir, appboot.ProfileCompatibilityFilename)
	_, err := atomicwrite.WithFileLock(context.Background(), filename, func() (struct{}, error) {
		read := appboot.ReadProfileCompatibility(profileDir)
		if !read.Rewritable {
			return struct{}{}, fmt.Errorf("%s must be repaired before exemptions change:\n%s",
				appboot.ProfileCompatibilityFilename, strings.Join(read.Warnings, "\n"))
		}
		exemptions, err := readCompatibilityObject(filename)
		if err != nil {
			return struct{}{}, err
		}
		if enabled {
			exemptions.Set(packageVersion, exemptionVersions(append(
				stringValues(exemptions, packageVersion), runtimeVersion)))
		} else {
			retained := make([]string, 0, 4)
			for _, version := range stringValues(exemptions, packageVersion) {
				if version != runtimeVersion {
					retained = append(retained, version)
				}
			}
			if len(retained) > 0 {
				exemptions.Set(packageVersion, exemptionVersions(retained))
			} else {
				exemptions.Delete(packageVersion)
			}
		}
		return struct{}{}, atomicwrite.WriteFileAtomic(filename,
			[]byte(sessionformat.StringifyIndent(exemptions, "  ")+"\n"),
			atomicwrite.WriteFileAtomicOptions{Mode: 0o600})
	}, atomicwrite.FileLockOptions{})
	return err
}

// readCompatibilityObject parses the present compatibility file into an
// order-preserving object; a missing file is an empty object. Only called
// after the reader accepted every record, so the parsed members are the exact
// package@version keys the writer may rewrite.
func readCompatibilityObject(filename string) (*sessionformat.Object, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return sessionformat.NewObject(), nil
		}
		return nil, err
	}
	value, err := sessionformat.ParseJSON(data)
	if err != nil {
		return nil, err
	}
	object, ok := value.(*sessionformat.Object)
	if !ok {
		return nil, fmt.Errorf("%s must hold a JSON object", appboot.ProfileCompatibilityFilename)
	}
	return object, nil
}

// stringValues reads one member's string list, tolerating a record the reader
// left out (only reachable for a hand-edited file between the two reads).
func stringValues(object *sessionformat.Object, key string) []string {
	value, ok := object.Get(key)
	if !ok {
		return nil
	}
	list, ok := value.([]sessionformat.Value)
	if !ok {
		return nil
	}
	versions := make([]string, 0, len(list))
	for _, item := range list {
		if version, ok := item.(string); ok {
			versions = append(versions, version)
		}
	}
	return versions
}

// exemptionVersions renders one version list. DSH dedups with
// `[...new Set([...versions, runtimeVersion])]`, keeping the first occurrence
// so the existing order survives.
func exemptionVersions(versions []string) []sessionformat.Value {
	seen := map[string]bool{}
	values := make([]sessionformat.Value, 0, len(versions))
	for _, version := range versions {
		if seen[version] {
			continue
		}
		seen[version] = true
		values = append(values, version)
	}
	return values
}
