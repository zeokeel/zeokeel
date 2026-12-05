// Port of DSH apps/desktop/src/main.ts (protocol registration and the
// `open-url` handler) and src/single-instance.ts (launch routing).
//
// DSH registers the `dsh` scheme and acts on exactly one deep link,
// `dsh://open`, by focusing the primary window; every other URL is ignored.
// A later launch that carries no URL is still a "bring the window back"
// request, so the second-instance path and the deep-link path share one action
// set.

package main

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// LaunchAction is what one launch request asks of the running shell.
type LaunchAction string

// Launch actions.
const (
	// ActionIgnore is a launch that carries nothing the shell acts on.
	ActionIgnore LaunchAction = "ignore"
	// ActionFocus brings the primary window back (open, unminimized, focused).
	ActionFocus LaunchAction = "focus"
)

// ErrUnsupportedDeepLink reports a `zeokeel:` URL the shell does not act on.
// DSH ignores such URLs silently; the error exists for diagnostics and tests.
var ErrUnsupportedDeepLink = errors.New("desktop: unsupported deep link")

// ParseDeepLink classifies one deep-link URL.
//
// Only the exact `zeokeel://open` form (optionally with a trailing slash and a
// query or fragment) focuses the window; DSH accepts `dsh://open` and
// `dsh://open/` and nothing else.
func ParseDeepLink(raw string) (LaunchAction, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ActionIgnore, fmt.Errorf("%w: %v", ErrUnsupportedDeepLink, err)
	}
	if !strings.EqualFold(parsed.Scheme, Scheme) {
		return ActionIgnore, fmt.Errorf("%w: scheme %q", ErrUnsupportedDeepLink, parsed.Scheme)
	}
	if !strings.EqualFold(parsed.Host, "open") {
		return ActionIgnore, fmt.Errorf("%w: host %q", ErrUnsupportedDeepLink, parsed.Host)
	}
	if path := strings.Trim(parsed.EscapedPath(), "/"); path != "" {
		return ActionIgnore, fmt.Errorf("%w: path %q", ErrUnsupportedDeepLink, path)
	}
	return ActionFocus, nil
}

// ClassifyLaunch maps one process launch to the actions it requests.
//
// A launch is a focus request whenever it names the application at all — DSH
// treats "second instance with no URL" as focus too — and each recognized deep
// link adds its own action. Unsupported deep links are reported alongside the
// actions that do apply, so a shell can log them without refusing the launch.
func ClassifyLaunch(args []string) (actions []LaunchAction, warnings []error) {
	seen := map[LaunchAction]bool{}
	add := func(action LaunchAction) {
		if !seen[action] {
			seen[action] = true
			actions = append(actions, action)
		}
	}
	add(ActionFocus)
	for _, arg := range args {
		if !strings.HasPrefix(strings.ToLower(arg), Scheme+":") {
			continue
		}
		action, err := ParseDeepLink(arg)
		if err != nil {
			warnings = append(warnings, err)
			continue
		}
		add(action)
	}
	return actions, warnings
}
