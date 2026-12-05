// Port of DSH packages/util/http-proxy/src/policy.ts.
//
// Proxy policy resolution: the pure, transport-free half of this package. It
// turns the launch environment into one ProxyPolicy, and answers which proxy
// (if any) a given URL goes through.

package httpproxy

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// EnvLookup is the one thing resolution needs from an environment: a name in,
// the winning value out (ok=false when nothing supplies it). The launcher's
// launch-environment snapshot adapts with
// `func(n string) (string, bool) { e, ok := snap.Get(n); return e.Value, ok }`.
type EnvLookup func(name string) (value string, ok bool)

// EnvFromMap adapts a map to EnvLookup (a test convenience mirroring DSH's
// object-literal lookups).
func EnvFromMap(values map[string]string) EnvLookup {
	return func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	}
}

// LoopbackNoProxy lists the loopback entries merged into every policy's
// NoProxy. `::1` and `[::1]` are both listed because the resolved string is
// also handed to children whose matchers read a bare `::1` differently.
var LoopbackNoProxy = []string{"localhost", "127.0.0.1", "::1", "[::1]"}

// PolicyEnvNames are the environment names each policy field owns, lowercase
// first, so both casings are always written or cleared together.
var PolicyEnvNames = struct {
	HTTPProxy, HTTPSProxy, NoProxy [2]string
}{
	HTTPProxy:  [2]string{"http_proxy", "HTTP_PROXY"},
	HTTPSProxy: [2]string{"https_proxy", "HTTPS_PROXY"},
	NoProxy:    [2]string{"no_proxy", "NO_PROXY"},
}

// policyEnvFields is PolicyEnvNames in DSH's field order.
var policyEnvFields = []struct {
	field string
	names [2]string
}{
	{"httpProxy", PolicyEnvNames.HTTPProxy},
	{"httpsProxy", PolicyEnvNames.HTTPSProxy},
	{"noProxy", PolicyEnvNames.NoProxy},
}

// ProxyEnvNames is every environment name that carries proxy configuration,
// including the ALL_PROXY fallback this package resolves but never writes
// back. A caller that must isolate a child from the machine's network policy
// clears exactly these.
var ProxyEnvNames = []string{
	"http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY", "no_proxy", "NO_PROXY",
	"all_proxy", "ALL_PROXY",
}

// Proxy URL schemes this package routes through (URL protocol form).
var supportedProtocols = map[string]bool{"http:": true, "https:": true}

// Schemes recognised well enough to name in a diagnostic.
var socksProtocols = map[string]bool{"socks:": true, "socks4:": true, "socks4a:": true, "socks5:": true, "socks5h:": true}

// Policy sources.
const (
	SourceEnv  = "env"
	SourceNone = "none"
)

// ProxyPolicy is one resolved outbound proxy policy: plain data, so it can be
// handed across goroutines or serialized unchanged. An empty HTTPProxy or
// HTTPSProxy means a direct connection for that scheme.
type ProxyPolicy struct {
	// HTTPProxy is the proxy for `http:` origins; always a validated http(s) URL.
	HTTPProxy string `json:"httpProxy,omitempty"`
	// HTTPSProxy is the proxy for `https:` origins; always a validated http(s) URL.
	HTTPSProxy string `json:"httpsProxy,omitempty"`
	// NoProxy is the bypass list, already merged with LoopbackNoProxy. Empty
	// when nothing is bypassed.
	NoProxy string `json:"noProxy"`
	// Source is "env" when either proxy came from the environment, else "none".
	Source string `json:"source"`
}

// DirectPolicy proxies nothing (DSH DIRECT_POLICY).
var DirectPolicy = ProxyPolicy{NoProxy: "", Source: SourceNone}

// ProxyDiagnostic says why one candidate proxy value was not used.
type ProxyDiagnostic struct {
	// Kind is "socks" for a SOCKS URL this package cannot route; "invalid" for
	// anything unparseable or of another scheme.
	Kind string `json:"kind"`
	// Origin is the environment variable that supplied the rejected value.
	Origin string `json:"origin"`
	// Message is an operator-facing sentence; it carries no credential.
	Message string `json:"message"`
}

// ProxyResolution is a resolved policy plus every candidate value rejected on
// the way to it, in the order the candidates were considered.
type ProxyResolution struct {
	Policy      ProxyPolicy
	Diagnostics []ProxyDiagnostic
}

type envValue struct {
	value string
	name  string
}

// readEnv reads one name lowercase first, uppercase as the fallback, treating
// a blank value as unset.
func readEnv(env EnvLookup, lower string) (envValue, bool) {
	for _, name := range []string{lower, strings.ToUpper(lower)} {
		value, ok := env(name)
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if value != "" {
			return envValue{value, name}, true
		}
	}
	return envValue{}, false
}

type candidateKind int

const (
	candidateAbsent candidateKind = iota
	candidateAccepted
	candidateRejected
)

type proxyCandidate struct {
	kind  candidateKind
	value string
}

var schemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.\-]*:`)

// specialSchemes are the WHATWG special schemes, which require a host.
var specialSchemes = map[string]bool{"http": true, "https": true, "ws": true, "wss": true, "ftp": true}

// parseProtocol approximates WHATWG `URL.parse(value)?.protocol`: a value with
// no scheme, or a special-scheme URL without a valid host, fails.
func parseProtocol(value string) (string, bool) {
	scheme := schemePattern.FindString(value)
	if scheme == "" {
		return "", false
	}
	protocol := strings.ToLower(scheme)
	if specialSchemes[strings.TrimSuffix(protocol, ":")] {
		parsed, err := url.Parse(value)
		if err != nil || parsed.Host == "" || strings.ContainsAny(parsed.Host, " <>^|") {
			return "", false
		}
	}
	return protocol, true
}

func acceptProxyURL(candidate envValue, present bool, diagnostics *[]ProxyDiagnostic) proxyCandidate {
	if !present {
		return proxyCandidate{}
	}
	protocol, ok := parseProtocol(candidate.value)
	if !ok {
		*diagnostics = append(*diagnostics, ProxyDiagnostic{
			Kind:    "invalid",
			Origin:  candidate.name,
			Message: candidate.name + " is not a valid URL; connecting directly",
		})
		return proxyCandidate{kind: candidateRejected}
	}
	if socksProtocols[protocol] {
		*diagnostics = append(*diagnostics, ProxyDiagnostic{
			Kind:    "socks",
			Origin:  candidate.name,
			Message: candidate.name + " names a SOCKS proxy, which is not supported; connecting directly for that scheme — set an http:// or https:// proxy URL instead",
		})
		return proxyCandidate{kind: candidateRejected}
	}
	if !supportedProtocols[protocol] {
		*diagnostics = append(*diagnostics, ProxyDiagnostic{
			Kind:    "invalid",
			Origin:  candidate.name,
			Message: candidate.name + " uses the unsupported " + protocol + "// scheme; connecting directly for that scheme — set an http:// or https:// proxy URL instead",
		})
		return proxyCandidate{kind: candidateRejected}
	}
	return proxyCandidate{kind: candidateAccepted, value: candidate.value}
}

// IsSupportedProxyURL reports whether a proxy URL is one this package
// accepts: parseable, with an `http:` or `https:` scheme.
func IsSupportedProxyURL(value string) bool {
	protocol, ok := parseProtocol(value)
	return ok && supportedProtocols[protocol]
}

// resolveScheme resolves one scheme's proxy from its own slot, then the
// fallbacks — only when its own slot was empty.
func resolveScheme(own proxyCandidate, fallbacks ...string) string {
	switch own.kind {
	case candidateAccepted:
		return own.value
	case candidateRejected:
		return ""
	}
	for _, value := range fallbacks {
		if value != "" {
			return value
		}
	}
	return ""
}

var listSeparators = regexp.MustCompile(`[,\s]+`)

// withLoopback merges LoopbackNoProxy into a bypass list, preserving the
// caller's entries and order. A list containing `*` returns "*".
func withLoopback(noProxy string) string {
	var entries []string
	for _, entry := range listSeparators.Split(noProxy, -1) {
		if entry = strings.TrimSpace(entry); entry != "" {
			entries = append(entries, entry)
		}
	}
	present := map[string]bool{}
	for _, entry := range entries {
		if entry == "*" {
			return "*"
		}
		present[strings.ToLower(entry)] = true
	}
	for _, entry := range LoopbackNoProxy {
		if !present[entry] {
			entries = append(entries, entry)
		}
	}
	return strings.Join(entries, ",")
}

// splitHostPort splits one bypass entry into host and optional port; only a
// single-colon entry splits, and a bracketed literal takes its port from after
// the bracket.
func splitHostPort(entry string) (host, port string, hasPort bool) {
	if strings.HasPrefix(entry, "[") {
		if end := strings.Index(entry, "]"); end != -1 {
			rest := entry[end+1:]
			host = entry[1:end]
			if strings.HasPrefix(rest, ":") {
				return host, rest[1:], true
			}
			return host, "", false
		}
	}
	colon := strings.Index(entry, ":")
	if colon != -1 && !strings.Contains(entry[colon+1:], ":") {
		return entry[:colon], entry[colon+1:], true
	}
	return entry, "", false
}

const octet = `(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)`

// loopbackIPv4 matches the whole 127.0.0.0/8 block.
var loopbackIPv4 = regexp.MustCompile(`^127\.` + octet + `\.` + octet + `\.` + octet + `$`)

var mappedHex = regexp.MustCompile(`^::ffff:([0-9a-f]{1,4}):[0-9a-f]{1,4}$`)

// normalizeHost strips IPv6 brackets and one trailing dot, then lowercases.
func normalizeHost(hostname string) string {
	host := strings.TrimPrefix(hostname, "[")
	host = strings.TrimSuffix(host, "]")
	host = strings.TrimSuffix(host, ".")
	return strings.ToLower(host)
}

// IsLoopbackHost reports whether a host names this machine: localhost (and
// `*.localhost`), any 127.0.0.0/8 address, `::1`, `::`, `0.0.0.0`, or the
// IPv4-mapped spelling of a 127/8 address. Brackets are accepted.
func IsLoopbackHost(hostname string) bool {
	host := normalizeHost(hostname)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if host == "::1" || host == "::" || host == "0.0.0.0" {
		return true
	}
	if match := mappedHex.FindStringSubmatch(host); match != nil {
		high, _ := strconv.ParseUint(match[1], 16, 32)
		return high>>8 == 127
	}
	return loopbackIPv4.MatchString(strings.TrimPrefix(host, "::ffff:"))
}

// urlPort is WHATWG url.port with the scheme default filled in as DSH does.
func urlPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

// BypassesProxy decides whether a bypass list exempts one URL. An entry names
// a host and matches it together with every subdomain under it; a leading `.`
// or `*.` is accepted as the same thing; an entry may carry a `:port`; and `*`
// bypasses everything. CIDR notation is not matched.
func BypassesProxy(noProxy string, u *url.URL) bool {
	host := normalizeHost(u.Hostname())
	port := urlPort(u)
	for _, raw := range listSeparators.Split(noProxy, -1) {
		entry := strings.ToLower(strings.TrimSpace(raw))
		if entry == "" {
			continue
		}
		if entry == "*" {
			return true
		}
		entryHost, entryPort, hasPort := splitHostPort(entry)
		if hasPort && entryPort != port {
			continue
		}
		candidate := strings.TrimPrefix(entryHost, "*")
		if strings.HasPrefix(candidate, ".") {
			candidate = candidate[1:]
		} else {
			candidate = entryHost
		}
		candidate = strings.TrimSuffix(candidate, ".")
		if candidate == "" {
			continue
		}
		if host == candidate || strings.HasSuffix(host, "."+candidate) {
			return true
		}
	}
	return false
}

// ResolveProxyPolicy resolves the outbound proxy policy for this process. A
// scheme's own variable wins, then ALL_PROXY, then — for HTTPS only — the HTTP
// proxy; a rejected own value keeps that scheme direct.
func ResolveProxyPolicy(env EnvLookup) ProxyResolution {
	diagnostics := []ProxyDiagnostic{}
	allValue := ""
	allRaw, allOK := readEnv(env, "all_proxy")
	if all := acceptProxyURL(allRaw, allOK, &diagnostics); all.kind == candidateAccepted {
		allValue = all.value
	}
	httpValue, httpOK := readEnv(env, "http_proxy")
	envHTTP := acceptProxyURL(httpValue, httpOK, &diagnostics)
	httpsValue, httpsOK := readEnv(env, "https_proxy")
	envHTTPS := acceptProxyURL(httpsValue, httpsOK, &diagnostics)
	httpProxy := resolveScheme(envHTTP, allValue)
	httpsProxy := resolveScheme(envHTTPS, allValue, httpProxy)
	if httpProxy == "" && httpsProxy == "" {
		return ProxyResolution{Policy: DirectPolicy, Diagnostics: diagnostics}
	}
	noProxy, _ := readEnv(env, "no_proxy")
	return ProxyResolution{
		Policy: ProxyPolicy{
			HTTPProxy:  httpProxy,
			HTTPSProxy: httpsProxy,
			NoProxy:    withLoopback(noProxy.value),
			Source:     SourceEnv,
		},
		Diagnostics: diagnostics,
	}
}

// ProxyForURL resolves which proxy one URL goes through under a policy; ok is
// false for a direct connection (non-http(s) scheme, loopback, or bypassed).
func ProxyForURL(policy ProxyPolicy, u *url.URL) (string, bool) {
	proxy := ""
	switch strings.ToLower(u.Scheme) {
	case "https":
		proxy = policy.HTTPSProxy
	case "http":
		proxy = policy.HTTPProxy
	}
	if proxy == "" {
		return "", false
	}
	if IsLoopbackHost(u.Hostname()) {
		return "", false
	}
	if BypassesProxy(policy.NoProxy, u) {
		return "", false
	}
	return proxy, true
}
