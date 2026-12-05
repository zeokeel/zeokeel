// Port of DSH packages/client/connection/src/api-request-trust.ts.
//
// Browser-trust fence for WebServer routes and direct Connection admission.
// Defends the two confused-deputy paths a browser opens against a local HTTP
// API — DNS rebinding (Host names the attacker's domain while the socket
// reaches this server) and cross-site requests fired from a malicious page.
// The Host fence binds every request, browser-looking or not. Non-browser and
// remote clients pass the same fence via loopback, the listener's bind IP
// literal, or a declared `trustedHosts` authority. This fence never
// establishes identity.
//
// DSH parses authorities with the WHATWG URL parser; parsedURL below is a
// port of the parts of that algorithm a special-scheme authority exercises
// (see PARITY.md).

package connection

import (
	"fmt"
	"net/http"
	"strings"
)

func header(headers http.Header, name string) (string, bool) {
	values := headers.Values(name)
	if len(values) == 0 {
		return "", false
	}
	return values[0], true
}

// AssertTrustedAuthority asserts one configured `trustedHosts` entry is a
// bare authority (`host` or `host:port`) in canonical form: it must survive
// WHATWG parsing unchanged (case aside).
func AssertTrustedAuthority(entry string) error {
	if entryURL, ok := parseAuthority(entry, "http:"); ok && canonicalAuthority(entry, entryURL) == strings.ToLower(entry) {
		return nil
	}
	return fmt.Errorf("client-connection: trustedHosts entry %s is not a bare host[:port] authority", jsonString(entry))
}

// canonicalAuthority is `hostname` when no port was written, else
// `hostname:port`; the port is judged from parses under both special schemes.
func canonicalAuthority(entry string, entryURL parsedURL) string {
	port := entryURL.port
	if port == "" {
		other := "http:"
		if entryURL.protocol == "http:" {
			other = "https:"
		}
		if otherURL, ok := parseAuthority(entry, other); ok {
			port = otherURL.port
		}
	}
	if port == "" {
		return entryURL.hostname
	}
	return entryURL.hostname + ":" + port
}

// isTrustedAuthority reports whether the request authority matches a
// `trustedHosts` entry: exact for `host:port`, any port for port-less entries.
func isTrustedAuthority(hostURL parsedURL, trustedHosts []string, protocol string) bool {
	for _, entry := range trustedHosts {
		entryURL, ok := parseAuthority(entry, protocol)
		if !ok {
			continue
		}
		if canonicalAuthority(entry, entryURL) == entryURL.hostname {
			if entryURL.hostname == hostURL.hostname {
				return true
			}
		} else if entryURL.host() == hostURL.host() {
			return true
		}
	}
	return false
}

// IsRemoteAuthority classifies an authority already accepted by
// AssertTrustedAuthority: true unless the entry parses as a loopback hostname.
func IsRemoteAuthority(entry string) bool {
	parsed, ok := parseAuthority(entry, "http:")
	return !ok || !isLoopbackHostname(parsed.hostname)
}

// isBindAddressAuthority reports whether a parsed authority names the
// deployment's own bind address, ignoring the port and any `%zone`.
func isBindAddressAuthority(hostURL parsedURL, bindHost string) bool {
	if bindHost == "" {
		return false
	}
	address := bindHost
	if at := strings.IndexByte(bindHost, '%'); at != -1 {
		address = bindHost[:at]
	}
	if strings.Contains(address, ":") {
		address = "[" + address + "]"
	}
	bindURL, ok := parseAuthority(address, "http:")
	return ok && bindURL.hostname == hostURL.hostname
}

// IsTrustedAPIRequest decides whether one request satisfies the deployment's
// source policy: the Host is ours (loopback, the bind address, or trusted) and
// any attached browser markers are same-origin. bindHost is the listener's
// bind IP literal ("" when none); protocol is "http:" or "https:" ("" = http).
func IsTrustedAPIRequest(request *ConnectionTrustRequest, trustedHosts []string, bindHost, protocol string) bool {
	if protocol == "" {
		protocol = "http:"
	}
	host, ok := header(request.Headers, "host")
	if !ok {
		return false
	}
	hostURL, ok := parseAuthority(host, protocol)
	if !ok {
		return false
	}
	if !isLoopbackHostname(hostURL.hostname) &&
		!isTrustedAuthority(hostURL, trustedHosts, protocol) &&
		!isBindAddressAuthority(hostURL, bindHost) {
		return false
	}
	if site, _ := header(request.Headers, "sec-fetch-site"); site == "cross-site" {
		return false
	}
	origin, ok := header(request.Headers, "origin")
	if !ok {
		return true
	}
	return isSameAuthorityOrigin(origin, host)
}

// isSameAuthorityOrigin compares Host under the Origin's HTTP(S) scheme so
// default ports normalize consistently.
func isSameAuthorityOrigin(origin, host string) bool {
	originURL, ok := parseURL(origin)
	if !ok {
		return false
	}
	if originURL.protocol != "https:" && originURL.protocol != "http:" {
		return false
	}
	hostURL, ok := parseAuthority(host, originURL.protocol)
	return ok && originURL.host() == hostURL.host()
}
