// Port of DSH packages/util/http-proxy/src/install.ts.
//
// Proxy installation: the transport half of this package. It owns the
// process default transport (http.DefaultTransport; DSH: undici's global
// dispatcher) and the process-wide record of which policy is active.

package httpproxy

import (
	"crypto/tls"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
)

var (
	mu sync.Mutex
	// active is the active policy, or nil until one is installed.
	active *ProxyPolicy
	// inheritedProxyEnv is the proxy environment as the user exported it, or
	// nil when no policy is installed. Owned by the OUTERMOST install.
	inheritedProxyEnv map[string]*string
	// installed is the transport installed with active.
	installed *http.Transport
)

// baseTransport is a pristine copy of net/http's default transport, captured
// before any install, from which every policy transport is cloned.
var baseTransport = http.DefaultTransport.(*http.Transport).Clone()

// ProxyRoute is how this process must send one request. The proxied arm
// carries the transport already routing by this policy: it is process-wide
// and long-lived, so a caller uses it and never closes it.
type ProxyRoute struct {
	Proxied bool
	// Proxy is the proxy URL; empty for a direct route.
	Proxy string
	// Transport is the installed transport; nil for a direct route.
	Transport *http.Transport
}

// DispatcherOptions are optional transport choices shared by global
// installation and per-request construction.
type DispatcherOptions struct {
	// AllowH2 says whether the transport may negotiate HTTP/2. Nil keeps the
	// net/http default; false pins the transport to HTTP/1.1.
	AllowH2 *bool
}

// ProxyRouteFor decides how to send one request and hands back the transport
// that decision assumed.
func ProxyRouteFor(u *url.URL) ProxyRoute {
	mu.Lock()
	policy, transport := active, installed
	mu.Unlock()
	if policy == nil || transport == nil {
		return ProxyRoute{}
	}
	proxy, ok := ProxyForURL(*policy, u)
	if !ok {
		return ProxyRoute{}
	}
	return ProxyRoute{Proxied: true, Proxy: proxy, Transport: transport}
}

func policyField(policy ProxyPolicy, field string) *string {
	var value string
	switch field {
	case "httpProxy":
		value = policy.HTTPProxy
	case "httpsProxy":
		value = policy.HTTPSProxy
	case "noProxy":
		value = policy.NoProxy
	}
	if value == "" {
		// DSH publishes `undefined` for an absent field; an empty noProxy is
		// only ever a direct policy's, which publishes nothing.
		return nil
	}
	return &value
}

// applyPolicyEnv publishes a policy through the proxy environment variables
// (what spawned children read) and returns a function restoring every name it
// changed. Called with mu held.
func applyPolicyEnv(policy ProxyPolicy) func() {
	previousInherited := inheritedProxyEnv
	if previousInherited == nil {
		inheritedProxyEnv = snapshotProxyEnv()
	}
	published := map[string]*string{}
	for _, entry := range policyEnvFields {
		value := policyField(policy, entry.field)
		for _, name := range entry.names {
			published[name] = value
		}
	}
	restore := writeProxyEnv(published)
	return func() {
		restore()
		inheritedProxyEnv = previousInherited
	}
}

// snapshotProxyEnv reads every published proxy name; nil marks an absent name.
func snapshotProxyEnv() map[string]*string {
	snapshot := map[string]*string{}
	for _, entry := range policyEnvFields {
		for _, name := range entry.names {
			if value, ok := os.LookupEnv(name); ok {
				snapshot[name] = &value
			} else {
				snapshot[name] = nil
			}
		}
	}
	return snapshot
}

// writeProxyEnv sets every proxy name to the value values holds for it,
// removing a name whose value is nil, and returns a restorer. EVERY name is
// snapshotted before any write: Windows folds environment names.
func writeProxyEnv(values map[string]*string) func() {
	previous := snapshotProxyEnv()
	for _, entry := range policyEnvFields {
		for _, name := range entry.names {
			setEnv(name, values[name])
		}
	}
	return func() {
		for _, entry := range policyEnvFields {
			for _, name := range entry.names {
				setEnv(name, previous[name])
			}
		}
	}
}

func setEnv(name string, value *string) {
	if value == nil {
		_ = os.Unsetenv(name)
	} else {
		_ = os.Setenv(name, *value)
	}
}

// newTransport clones the pristine default transport with a proxy function
// and the HTTP/2 choice.
func newTransport(proxy func(*http.Request) (*url.URL, error), options DispatcherOptions) *http.Transport {
	transport := baseTransport.Clone()
	transport.Proxy = proxy
	if options.AllowH2 != nil {
		transport.ForceAttemptHTTP2 = *options.AllowH2
		if !*options.AllowH2 {
			// A non-nil empty map disables HTTP/2 negotiation.
			transport.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
		}
	}
	return transport
}

// createPolicyDispatcher builds the transport for one policy. Routing runs
// through ProxyForURL per request, so the transport and every caller that
// asks where a URL goes read the same answer from the same matcher.
func createPolicyDispatcher(policy ProxyPolicy, options DispatcherOptions) *http.Transport {
	return newTransport(func(request *http.Request) (*url.URL, error) {
		proxy, ok := ProxyForURL(policy, request.URL)
		if !ok {
			return nil, nil
		}
		return url.Parse(proxy)
	}, options)
}

// installGlobalProxy routes this process's outbound HTTP through policy by
// replacing http.DefaultTransport (what http.DefaultClient and every client
// with a nil Transport resolve). It returns a disposer restoring the previous
// transport, policy, and environment, then closing the transport's idle
// connections (in-flight requests finish).
func installGlobalProxy(policy ProxyPolicy, options DispatcherOptions) func() {
	mu.Lock()
	defer mu.Unlock()
	previousPolicy := active
	previousInstalled := installed
	previousDefault := http.DefaultTransport
	policyCopy := policy
	if policy.Source == SourceNone {
		// GO DEVIATION (PARITY.md): net/http's default transport proxies from
		// the environment, while Node's fetch is direct, so a direct policy
		// always installs a direct transport — also with nothing installed.
		var restoreEnv func()
		if inheritedProxyEnv != nil {
			// The install underneath published its normalized policy; the
			// user's own values return for this window.
			restoreEnv = writeProxyEnv(inheritedProxyEnv)
		}
		direct := newTransport(nil, options)
		http.DefaultTransport = direct
		active = &policyCopy
		installed = nil
		return func() {
			mu.Lock()
			defer mu.Unlock()
			http.DefaultTransport = previousDefault
			active = previousPolicy
			installed = previousInstalled
			if restoreEnv != nil {
				restoreEnv()
			}
			direct.CloseIdleConnections()
		}
	}
	restoreEnv := applyPolicyEnv(policy)
	agent := createPolicyDispatcher(policy, options)
	http.DefaultTransport = agent
	active = &policyCopy
	installed = agent
	return func() {
		mu.Lock()
		defer mu.Unlock()
		http.DefaultTransport = previousDefault
		active = previousPolicy
		installed = previousInstalled
		restoreEnv()
		agent.CloseIdleConnections()
	}
}

// ProxyEnvironmentForChild returns the proxy environment a spawned child
// needs: names to apply to the child environment, where a nil value means
// remove, or an empty map when no proxy is active.
//
// Each proxy name the user exported is restored to what they wrote; a scheme
// the user named in neither casing carries the resolved value; the bypass list
// is always the resolved one. NODE_USE_ENV_PROXY=1 is included unless an
// http(s) proxy value the child receives is one this package refused (Node
// would refuse to start under the flag).
func ProxyEnvironmentForChild() map[string]*string {
	mu.Lock()
	policy, inherited := active, inheritedProxyEnv
	mu.Unlock()
	if policy == nil || policy.Source == SourceNone || inherited == nil {
		return map[string]*string{}
	}
	one := "1"
	overlay := map[string]*string{"NODE_USE_ENV_PROXY": &one}
	for _, entry := range policyEnvFields {
		resolved := policyField(*policy, entry.field)
		named := false
		if entry.field != "noProxy" {
			for _, name := range entry.names {
				if inherited[name] != nil {
					named = true
				}
			}
		}
		for _, name := range entry.names {
			if named {
				overlay[name] = inherited[name]
			} else {
				overlay[name] = resolved
			}
		}
	}
	for _, name := range []string{"http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY"} {
		if value := overlay[name]; value != nil && !IsSupportedProxyURL(*value) {
			delete(overlay, "NODE_USE_ENV_PROXY")
			break
		}
	}
	return overlay
}

// InstallProxyFromEnvironment resolves this process's proxy policy from env
// and installs it. A value the environment supplies but this package cannot use
// is reported (one message per rejected value, in order) and skipped rather
// than failing. It returns a disposer restoring the previous transport,
// policy, and environment.
func InstallProxyFromEnvironment(env EnvLookup, report func(message string), options DispatcherOptions) func() {
	resolution := ResolveProxyPolicy(env)
	for _, diagnostic := range resolution.Diagnostics {
		report(diagnostic.Message)
	}
	return installGlobalProxy(resolution.Policy, options)
}

// CreateRouteDispatcher builds a transport for callers that need their own
// transport choices without replacing the process default. It routes by the
// environment's resolved policy with the same matcher the global install
// uses. The caller owns it (CloseIdleConnections when done).
func CreateRouteDispatcher(env EnvLookup, options DispatcherOptions) *http.Transport {
	policy := ResolveProxyPolicy(env).Policy
	if policy.Source == SourceNone {
		return newTransport(nil, options)
	}
	return createPolicyDispatcher(policy, options)
}

// ClearedProxyEnv is the environment overlay that removes every proxy name
// from a spawned child: one entry per ProxyEnvNames name, each nil.
func ClearedProxyEnv() map[string]*string {
	cleared := make(map[string]*string, len(ProxyEnvNames))
	for _, name := range ProxyEnvNames {
		cleared[name] = nil
	}
	return cleared
}

// ApplyEnvOverlay applies an overlay (nil value = remove) to an os.Environ()
// style list, for exec.Cmd.Env. Go glue: Node's spawn takes the overlay merged
// into an env object directly. Names compare case-insensitively on Windows.
func ApplyEnvOverlay(environ []string, overlay map[string]*string) []string {
	fold := func(name string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(name)
		}
		return name
	}
	keys := map[string]bool{}
	for name := range overlay {
		keys[fold(name)] = true
	}
	out := make([]string, 0, len(environ)+len(overlay))
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		if !keys[fold(name)] {
			out = append(out, entry)
		}
	}
	for _, entry := range policyEnvOrder(overlay) {
		if value := overlay[entry]; value != nil {
			out = append(out, entry+"="+*value)
		}
	}
	return out
}

// policyEnvOrder lists overlay names deterministically: proxy names in
// ProxyEnvNames order, then any others sorted.
func policyEnvOrder(overlay map[string]*string) []string {
	var names []string
	seen := map[string]bool{}
	for _, name := range ProxyEnvNames {
		if _, ok := overlay[name]; ok {
			names = append(names, name)
			seen[name] = true
		}
	}
	var rest []string
	for name := range overlay {
		if !seen[name] {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	return append(names, rest...)
}
