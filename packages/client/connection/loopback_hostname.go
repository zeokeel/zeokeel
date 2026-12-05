// Port of DSH packages/client/connection/src/loopback-hostname.ts.
//
// Zero-dependency loopback classification shared by the `/api` Host fence and
// the package's connection state. The predicate stays package-internal.

package connection

import "strings"

// isLoopbackHostname reports whether a normalized URL hostname (WHATWG URL
// hostname; IPv6 literals retain brackets) names the local loopback
// authority: localhost, IPv6 loopback, or any IPv4 address in 127/8.
func isLoopbackHostname(hostname string) bool {
	if hostname == "localhost" || hostname == "[::1]" {
		return true
	}
	parts := strings.Split(hostname, ".")
	if len(parts) != 4 || parts[0] != "127" {
		return false
	}
	for _, part := range parts {
		if len(part) < 1 || len(part) > 3 || strings.Trim(part, "0123456789") != "" {
			return false
		}
		value := 0
		for _, digit := range part {
			value = value*10 + int(digit-'0')
		}
		if value > 255 {
			return false
		}
	}
	return true
}
