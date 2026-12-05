// Port of DSH packages/util/native-command/src/types.ts.
//
// Browser-safe metadata for native file associations.

package nativecommand

import (
	"errors"
	"regexp"
)

// NativeFileApplication is one OS-registered application capable of opening
// the requested file.
type NativeFileApplication struct {
	// ID is the OS application identifier; callers must revalidate it against
	// the file's current handlers before opening.
	ID      string `json:"id"`
	Name    string `json:"name"`
	Default bool   `json:"default"`
	// Icon is a PNG or SVG data URL, or nil when the desktop supplies no icon.
	Icon *string `json:"icon"`
}

var iconDataURL = regexp.MustCompile(`^data:image/(?:png|svg\+xml);base64,[A-Za-z0-9+/=]+$`)

// ParseNativeFileApplications validates file association metadata received
// from a native process or authenticated Host. value is the decoded JSON
// (`encoding/json` into `any`). It fails for malformed entries or unsupported
// icon URLs.
func ParseNativeFileApplications(value any) ([]NativeFileApplication, error) {
	entries, ok := value.([]any)
	if !ok {
		return nil, errors.New("Invalid native application list")
	}
	applications := make([]NativeFileApplication, 0, len(entries))
	for _, entry := range entries {
		application, err := parseNativeFileApplication(entry)
		if err != nil {
			return nil, err
		}
		applications = append(applications, application)
	}
	return applications, nil
}

func parseNativeFileApplication(entry any) (NativeFileApplication, error) {
	invalid := errors.New("Invalid native application entry")
	object, ok := entry.(map[string]any)
	if !ok {
		return NativeFileApplication{}, invalid
	}
	id, idOK := object["id"].(string)
	name, nameOK := object["name"].(string)
	preferred, defaultOK := object["default"].(bool)
	icon, iconPresent := object["icon"]
	if !idOK || id == "" || !nameOK || !defaultOK || !iconPresent {
		return NativeFileApplication{}, invalid
	}
	application := NativeFileApplication{ID: id, Name: name, Default: preferred}
	if icon != nil {
		text, ok := icon.(string)
		if !ok || !iconDataURL.MatchString(text) {
			return NativeFileApplication{}, invalid
		}
		application.Icon = &text
	}
	return application, nil
}
