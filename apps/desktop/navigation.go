// Port of DSH apps/desktop/src/main.ts (window navigation policy) and
// src/web-document.ts (origin check).
//
// The application window owns exactly one origin: the shell's loopback
// document server. Navigating anywhere else is prevented, except that plain
// http(s) destinations open in the system browser (DSH
// `webContents.setWindowOpenHandler` and the `will-navigate` handler).

package main

import (
	"fmt"
	"net/url"
	"strings"
)

// Navigation is the decision for one navigation attempt inside the window.
type Navigation string

// Navigation decisions.
const (
	// AllowInternal keeps the navigation in the application window.
	AllowInternal Navigation = "internal"
	// OpenExternal prevents the navigation and opens the URL in the system
	// browser instead.
	OpenExternal Navigation = "external"
	// DenyNavigation prevents the navigation with no external handoff.
	DenyNavigation Navigation = "deny"
)

// SupportedExternalSchemes are the only schemes the shell hands to the system
// browser (DSH checks the same two).
var SupportedExternalSchemes = map[string]bool{"http": true, "https": true}

// DecideNavigation classifies one navigation request from the window.
//
// currentOrigin is the shell origin the window currently shows (`scheme://
// host:port`). Same-origin http(s) navigation and any URL in the application
// scheme stay in the window; other http(s) URLs open externally; everything
// else (file:, javascript:, data:, …) is denied.
func DecideNavigation(rawURL, currentOrigin string) (Navigation, error) {
	destination, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || destination.Scheme == "" {
		return DenyNavigation, fmt.Errorf("desktop: unparseable navigation %q", rawURL)
	}
	if strings.EqualFold(destination.Scheme, Scheme) {
		return AllowInternal, nil
	}
	if !SupportedExternalSchemes[strings.ToLower(destination.Scheme)] {
		return DenyNavigation, nil
	}
	current, err := url.Parse(strings.TrimSpace(currentOrigin))
	if err == nil && strings.EqualFold(destination.Scheme, current.Scheme) &&
		strings.EqualFold(destination.Host, current.Host) {
		return AllowInternal, nil
	}
	return OpenExternal, nil
}

// ShouldOpenWindowTarget reports whether a `window.open` target is handed to
// the system browser (DSH answers `{action:'deny'}` for every target and opens
// only http/https).
func ShouldOpenWindowTarget(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	return SupportedExternalSchemes[strings.ToLower(parsed.Scheme)]
}
