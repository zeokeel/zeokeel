// Port of DSH packages/experimental/liveshare/src/host/relay-url.ts.
//
// Normalizing a public Relay base URL by removing query, hash, and trailing
// slashes. (host/relay-* is a next-wave module; this one function is a
// dependency of the owner state file, the share operations, and the plugin
// assembly, so it is ported here.)

package liveshare

import (
	"errors"
	"net/url"
	"strings"
)

// NormalizeRelayURL normalizes a public Relay base URL (DSH normalizeRelayUrl).
func NormalizeRelayURL(value string) (string, error) {
	if value == "" {
		return "", errors.New("liveshare relayUrl must not be empty")
	}
	parsed, err := url.Parse(value)
	if err != nil || !parsed.IsAbs() {
		return "", errors.New("liveshare relayUrl must be an absolute URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", errors.New("liveshare relayUrl must use http or https")
	}
	if parsed.User != nil && parsed.User.Username() != "" {
		return "", errors.New("liveshare relayUrl must not include credentials")
	}
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawPath = ""
	normalized := parsed.String()
	return strings.TrimSuffix(normalized, "/"), nil
}

// RelayEndpoint splits one Relay base URL into its origin and base path.
func RelayEndpoint(relay string) (origin, basePath string, err error) {
	normalized, err := NormalizeRelayURL(relay)
	if err != nil {
		return "", "", err
	}
	parsed, err := url.Parse(normalized)
	if err != nil {
		return "", "", err
	}
	return parsed.Scheme + "://" + parsed.Host, strings.TrimRight(parsed.Path, "/"), nil
}
