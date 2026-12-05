// Ports of DSH packages/util/http-proxy/tests/install.spec.ts,
// tests/install-http1.spec.ts, and tests/matcher-parity.spec.ts.

package httpproxy

import (
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// recorder is the fake proxy: it answers absolute-form requests with
// VIA-PROXY and records every request target, including CONNECT.
type recorder struct {
	mu      sync.Mutex
	proxied []string
}

func (r *recorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.proxied = append(r.proxied, req.Method+" "+req.RequestURI)
	r.mu.Unlock()
	if req.Method == http.MethodConnect {
		if hijacker, ok := w.(http.Hijacker); ok {
			if conn, _, err := hijacker.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
		return
	}
	w.Header().Set("content-type", "text/plain")
	_, _ = io.WriteString(w, "VIA-PROXY")
}

func (r *recorder) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.proxied
	r.proxied = nil
	return out
}

func listen(t *testing.T, handler http.Handler) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return "http://" + listener.Addr().String()
}

type fixture struct {
	rec       *recorder
	proxyURL  string
	originURL string
}

func newFixture(t *testing.T) *fixture {
	rec := &recorder{}
	proxyURL := listen(t, rec)
	originURL := listen(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "DIRECT") })) + "/probe"
	return &fixture{rec, proxyURL, originURL}
}

const proxyTarget = "http://origin.test/probe"
const nestedURL = "http://127.0.0.1:9"

// fetch issues a request through http.DefaultTransport as it stands now.
func fetch(raw string) (string, error) {
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	response, err := client.Get(raw)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	return string(body), err
}

func plainEnv(values map[string]string) EnvLookup { return EnvFromMap(values) }

func (f *fixture) proxyAll(noProxy string) EnvLookup {
	values := map[string]string{"HTTP_PROXY": f.proxyURL, "HTTPS_PROXY": f.proxyURL}
	if noProxy != "" {
		values["NO_PROXY"] = noProxy
	}
	return plainEnv(values)
}

func install(lookup EnvLookup) (func(), []string) {
	var reported []string
	dispose := InstallProxyFromEnvironment(lookup, func(message string) { reported = append(reported, message) }, DispatcherOptions{})
	return dispose, reported
}

// withCleanProxyEnv runs one case from a known-empty proxy environment, then
// restores what the machine had.
func withCleanProxyEnv(t *testing.T, run func()) {
	saved := map[string]*string{}
	for _, name := range ProxyEnvNames {
		if value, ok := os.LookupEnv(name); ok {
			saved[name] = &value
		} else {
			saved[name] = nil
		}
		_ = os.Unsetenv(name)
	}
	defer func() {
		for name, value := range saved {
			setEnv(name, value)
		}
	}()
	run()
}

func lookup(name string) *string {
	if value, ok := os.LookupEnv(name); ok {
		return &value
	}
	return nil
}

func deref(value *string) string {
	if value == nil {
		return "<unset>"
	}
	return *value
}

func TestMain(m *testing.M) {
	for _, name := range ProxyEnvNames {
		_ = os.Unsetenv(name)
	}
	os.Exit(m.Run())
}

func TestInstallRoutesDefaultTransport(t *testing.T) {
	f := newFixture(t)
	dispose, _ := install(f.proxyAll(""))
	defer dispose()
	if body, err := fetch(proxyTarget); err != nil || body != "VIA-PROXY" {
		t.Fatalf("%q %v", body, err)
	}
	if got := f.rec.take(); !slices.Equal(got, []string{"GET " + proxyTarget}) {
		t.Fatal(got)
	}
}

func TestInstallBypassListDirect(t *testing.T) {
	f := newFixture(t)
	dispose, _ := install(plainEnv(map[string]string{"HTTP_PROXY": f.proxyURL, "NO_PROXY": "origin.test"}))
	defer dispose()
	if _, err := fetch(proxyTarget); err == nil {
		t.Fatal("expected direct failure")
	}
	if got := f.rec.take(); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestInstallReportsUnusableValue(t *testing.T) {
	f := newFixture(t)
	dispose, reported := install(plainEnv(map[string]string{"HTTP_PROXY": f.proxyURL, "HTTPS_PROXY": "socks5://127.0.0.1:1080"}))
	defer dispose()
	if len(reported) != 1 || !strings.Contains(reported[0], "HTTPS_PROXY") || !strings.Contains(reported[0], "SOCKS") || strings.Contains(reported[0], "1080") {
		t.Fatal(reported)
	}
	if body, _ := fetch(proxyTarget); body != "VIA-PROXY" {
		t.Fatal(body)
	}
}

func TestInstallPublishesBothCasings(t *testing.T) {
	f := newFixture(t)
	dispose, _ := install(f.proxyAll("example.com"))
	defer dispose()
	if os.Getenv("http_proxy") != f.proxyURL || os.Getenv("HTTP_PROXY") != f.proxyURL ||
		!strings.Contains(os.Getenv("no_proxy"), "example.com") || !strings.Contains(os.Getenv("NO_PROXY"), "example.com") {
		t.Fatal("not published")
	}
}

func TestInstallRemovesUnsetName(t *testing.T) {
	f := newFixture(t)
	_ = os.Setenv("HTTPS_PROXY", "http://stale.example")
	defer os.Unsetenv("HTTPS_PROXY")
	dispose, _ := install(plainEnv(map[string]string{"HTTP_PROXY": f.proxyURL, "HTTPS_PROXY": "socks5://127.0.0.1:1080"}))
	if lookup("HTTPS_PROXY") != nil {
		t.Fatal("HTTPS_PROXY should be removed")
	}
	dispose()
	if os.Getenv("HTTPS_PROXY") != "http://stale.example" {
		t.Fatal("not restored")
	}
}

func TestDisposeRestores(t *testing.T) {
	f := newFixture(t)
	before := http.DefaultTransport
	beforeEnv := lookup("HTTP_PROXY")
	dispose, _ := install(f.proxyAll(""))
	if http.DefaultTransport == before {
		t.Fatal("transport not replaced")
	}
	if !ProxyRouteFor(mustURL(t, proxyTarget)).Proxied {
		t.Fatal("not proxied")
	}
	dispose()
	if http.DefaultTransport != before {
		t.Fatal("transport not restored")
	}
	if ProxyRouteFor(mustURL(t, proxyTarget)).Proxied {
		t.Fatal("still proxied")
	}
	if deref(lookup("HTTP_PROXY")) != deref(beforeEnv) {
		t.Fatal("env not restored")
	}
	if body, _ := fetch(f.originURL); body != "DIRECT" {
		t.Fatal(body)
	}
}

func TestInstallNoneTouchesNoEnvironment(t *testing.T) {
	before := http.DefaultTransport
	_ = os.Setenv("HTTP_PROXY", "http://untouched.example")
	defer os.Unsetenv("HTTP_PROXY")
	dispose, reported := install(plainEnv(map[string]string{}))
	// GO DEVIATION: a direct transport is installed (net/http's default reads the environment).
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok || transport.Proxy != nil {
		t.Fatal("expected a direct transport")
	}
	if os.Getenv("HTTP_PROXY") != "http://untouched.example" || len(reported) != 0 {
		t.Fatal("env touched")
	}
	if ProxyRouteFor(mustURL(t, proxyTarget)) != (ProxyRoute{}) {
		t.Fatal("route")
	}
	dispose()
	if http.DefaultTransport != before {
		t.Fatal("not restored")
	}
}

func TestRefusedSchemeDirectAtTransport(t *testing.T) {
	f := newFixture(t)
	dispose, _ := install(plainEnv(map[string]string{"HTTP_PROXY": f.proxyURL, "HTTPS_PROXY": "socks5://127.0.0.1:1080"}))
	defer dispose()
	if _, err := fetch("https://refused-scheme.invalid/"); err == nil {
		t.Fatal("expected failure")
	}
	if got := f.rec.take(); len(got) != 0 {
		t.Fatal(got)
	}
	if body, _ := fetch(proxyTarget); body != "VIA-PROXY" {
		t.Fatal(body)
	}
	if got := f.rec.take(); !slices.Equal(got, []string{"GET " + proxyTarget}) {
		t.Fatal(got)
	}
}

func TestRouteCarriesInstalledTransport(t *testing.T) {
	f := newFixture(t)
	dispose, _ := install(f.proxyAll(""))
	route := ProxyRouteFor(mustURL(t, proxyTarget))
	if !route.Proxied || route.Proxy != f.proxyURL || route.Transport != http.DefaultTransport {
		t.Fatalf("%+v", route)
	}
	dispose()
	// The transport stays usable after disposal (idle connections closed only).
	response, err := (&http.Client{Transport: route.Transport, Timeout: 1500 * time.Millisecond}).Get(proxyTarget)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if string(body) != "VIA-PROXY" {
		t.Fatal(string(body))
	}
}

func TestRouteDirectCases(t *testing.T) {
	f := newFixture(t)
	dispose, _ := install(f.proxyAll("origin.test"))
	if ProxyRouteFor(mustURL(t, proxyTarget)) != (ProxyRoute{}) {
		t.Fatal("bypassed")
	}
	dispose()
	if ProxyRouteFor(mustURL(t, proxyTarget)) != (ProxyRoute{}) {
		t.Fatal("nothing installed")
	}
	dispose, _ = install(f.proxyAll(""))
	defer dispose()
	if ProxyRouteFor(mustURL(t, f.originURL)) != (ProxyRoute{}) {
		t.Fatal("loopback")
	}
}

func TestChildEnvironmentEmpty(t *testing.T) {
	if len(ProxyEnvironmentForChild()) != 0 {
		t.Fatal("no policy")
	}
	dispose, _ := install(plainEnv(map[string]string{}))
	defer dispose()
	if len(ProxyEnvironmentForChild()) != 0 {
		t.Fatal("direct policy")
	}
}

func TestChildEnvironmentUserValues(t *testing.T) {
	f := newFixture(t)
	withCleanProxyEnv(t, func() {
		_ = os.Setenv("HTTP_PROXY", f.proxyURL)
		_ = os.Setenv("https_proxy", "socks5://127.0.0.1:1080")
		dispose, _ := install(plainEnv(map[string]string{"HTTP_PROXY": f.proxyURL, "https_proxy": "socks5://127.0.0.1:1080", "NO_PROXY": "example.com"}))
		defer dispose()
		child := ProxyEnvironmentForChild()
		https := []string{deref(child["https_proxy"]), deref(child["HTTPS_PROXY"])}
		if !slices.Contains(https, "socks5://127.0.0.1:1080") || slices.Contains(https, f.proxyURL) {
			t.Fatal(https)
		}
		if deref(child["HTTP_PROXY"]) != f.proxyURL {
			t.Fatal("HTTP_PROXY")
		}
		for _, name := range []string{"no_proxy", "NO_PROXY"} {
			if deref(child[name]) != "example.com,localhost,127.0.0.1,::1,[::1]" {
				t.Fatal(name, deref(child[name]))
			}
		}
		if _, ok := child["NODE_USE_ENV_PROXY"]; ok {
			t.Fatal("flag should be withheld")
		}
	})
}

func TestChildEnvironmentFillsUnnamedScheme(t *testing.T) {
	f := newFixture(t)
	withCleanProxyEnv(t, func() {
		_ = os.Setenv("ALL_PROXY", f.proxyURL)
		dispose, _ := install(plainEnv(map[string]string{"ALL_PROXY": f.proxyURL}))
		defer dispose()
		child := ProxyEnvironmentForChild()
		for _, name := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
			if deref(child[name]) != f.proxyURL {
				t.Fatal(name)
			}
		}
		if deref(child["NODE_USE_ENV_PROXY"]) != "1" {
			t.Fatal("flag")
		}
	})
}

func TestChildEnvironmentWithholdsFlag(t *testing.T) {
	f := newFixture(t)
	for _, refused := range []string{"socks4://127.0.0.1:1080", "ftp://p:1", "not a url"} {
		withCleanProxyEnv(t, func() {
			_ = os.Setenv("HTTP_PROXY", f.proxyURL)
			_ = os.Setenv("HTTPS_PROXY", refused)
			dispose, _ := install(plainEnv(map[string]string{"HTTP_PROXY": f.proxyURL, "HTTPS_PROXY": refused}))
			defer dispose()
			child := ProxyEnvironmentForChild()
			if deref(child["HTTPS_PROXY"]) != refused || deref(child["HTTP_PROXY"]) != f.proxyURL {
				t.Fatal(refused)
			}
			if _, ok := child["NODE_USE_ENV_PROXY"]; ok {
				t.Fatal("flag for", refused)
			}
		})
	}
}

func TestChildEnvironmentOutermostRecord(t *testing.T) {
	f := newFixture(t)
	withCleanProxyEnv(t, func() {
		_ = os.Setenv("HTTP_PROXY", f.proxyURL)
		outer, _ := install(plainEnv(map[string]string{"HTTP_PROXY": f.proxyURL, "HTTPS_PROXY": f.proxyURL, "NO_PROXY": "example.com"}))
		defer outer()
		inner, _ := install(plainEnv(map[string]string{"HTTP_PROXY": nestedURL, "HTTPS_PROXY": nestedURL}))
		child := ProxyEnvironmentForChild()
		if deref(child["https_proxy"]) != nestedURL || deref(child["HTTPS_PROXY"]) != nestedURL {
			t.Fatal("inner https")
		}
		inner()
		if deref(ProxyEnvironmentForChild()["HTTP_PROXY"]) != f.proxyURL || deref(ProxyEnvironmentForChild()["https_proxy"]) != f.proxyURL {
			t.Fatal("outer record lost")
		}
	})
}

func TestDirectOverProxyStopsProxying(t *testing.T) {
	f := newFixture(t)
	outer, _ := install(f.proxyAll(""))
	defer outer()
	if body, _ := fetch(proxyTarget); body != "VIA-PROXY" {
		t.Fatal(body)
	}
	off, _ := install(plainEnv(map[string]string{}))
	if body, _ := fetch(f.originURL); body != "DIRECT" {
		t.Fatal(body)
	}
	if ProxyRouteFor(mustURL(t, proxyTarget)) != (ProxyRoute{}) {
		t.Fatal("route under off")
	}
	off()
	if body, _ := fetch(proxyTarget); body != "VIA-PROXY" {
		t.Fatal(body)
	}
	if !ProxyRouteFor(mustURL(t, proxyTarget)).Proxied {
		t.Fatal("outer route not restored")
	}
}

func TestDirectOverProxyEnvironmentWindow(t *testing.T) {
	f := newFixture(t)
	withCleanProxyEnv(t, func() {
		_ = os.Setenv("HTTP_PROXY", f.proxyURL)
		_ = os.Setenv("https_proxy", "socks5://127.0.0.1:1080")
		outer, _ := install(plainEnv(map[string]string{"HTTP_PROXY": f.proxyURL, "https_proxy": "socks5://127.0.0.1:1080"}))
		defer outer()
		if lookup("HTTPS_PROXY") != nil || lookup("https_proxy") != nil {
			t.Fatal("outer should clear https")
		}
		off, _ := install(plainEnv(map[string]string{}))
		if os.Getenv("HTTP_PROXY") != f.proxyURL || !slices.Contains([]string{deref(lookup("HTTPS_PROXY")), deref(lookup("https_proxy"))}, "socks5://127.0.0.1:1080") {
			t.Fatal("user env not back")
		}
		if len(ProxyEnvironmentForChild()) != 0 {
			t.Fatal("child overlay under off")
		}
		off()
		if lookup("HTTPS_PROXY") != nil || lookup("https_proxy") != nil || os.Getenv("HTTP_PROXY") != f.proxyURL {
			t.Fatal("outer normalization not re-applied")
		}
	})
}

func TestNoneOverNoneTouchesNothing(t *testing.T) {
	_ = os.Setenv("HTTP_PROXY", "http://untouched.example")
	defer os.Unsetenv("HTTP_PROXY")
	outer, _ := install(plainEnv(map[string]string{}))
	inner, _ := install(plainEnv(map[string]string{}))
	if os.Getenv("HTTP_PROXY") != "http://untouched.example" {
		t.Fatal("touched")
	}
	inner()
	outer()
	if os.Getenv("HTTP_PROXY") != "http://untouched.example" {
		t.Fatal("touched after")
	}
}

func TestRestoreFromOneSnapshot(t *testing.T) {
	f := newFixture(t)
	_ = os.Setenv("http_proxy", "http://before.example")
	_ = os.Setenv("HTTP_PROXY", "http://before.example")
	defer os.Unsetenv("http_proxy")
	defer os.Unsetenv("HTTP_PROXY")
	dispose, _ := install(f.proxyAll(""))
	if os.Getenv("HTTP_PROXY") != f.proxyURL {
		t.Fatal("not published")
	}
	dispose()
	if os.Getenv("http_proxy") != "http://before.example" || os.Getenv("HTTP_PROXY") != "http://before.example" {
		t.Fatal("not restored")
	}
}

func TestClearedProxyEnv(t *testing.T) {
	cleared := ClearedProxyEnv()
	if len(cleared) != len(ProxyEnvNames) {
		t.Fatal(cleared)
	}
	for _, name := range ProxyEnvNames {
		if value, ok := cleared[name]; !ok || value != nil {
			t.Fatal(name)
		}
	}
}

func TestApplyEnvOverlay(t *testing.T) {
	value := "http://p:1"
	got := ApplyEnvOverlay([]string{"PATH=/bin", "HTTP_PROXY=old", "NO_PROXY=x"}, map[string]*string{"HTTP_PROXY": &value, "NO_PROXY": nil})
	if !slices.Equal(got, []string{"PATH=/bin", "HTTP_PROXY=http://p:1"}) {
		t.Fatal(got)
	}
}

// --- install-http1.spec.ts: HTTP/2 is opt-out, not the default ---

func isH1Pinned(transport *http.Transport) bool {
	return !transport.ForceAttemptHTTP2 && transport.TLSNextProto != nil && len(transport.TLSNextProto) == 0
}

func TestH2DefaultKeptOnInstall(t *testing.T) {
	dispose := InstallProxyFromEnvironment(plainEnv(map[string]string{"HTTP_PROXY": nestedURL}), func(string) {}, DispatcherOptions{})
	defer dispose()
	transport := http.DefaultTransport.(*http.Transport)
	if isH1Pinned(transport) || transport.ForceAttemptHTTP2 != baseTransport.ForceAttemptHTTP2 {
		t.Fatal("default h2 choice not kept")
	}
}

func TestInstallPinnedToHTTP1(t *testing.T) {
	no := false
	dispose := InstallProxyFromEnvironment(plainEnv(map[string]string{"HTTPS_PROXY": nestedURL}), func(string) {}, DispatcherOptions{AllowH2: &no})
	defer dispose()
	if !isH1Pinned(http.DefaultTransport.(*http.Transport)) {
		t.Fatal("not pinned")
	}
}

func TestRouteDispatcherH2Choices(t *testing.T) {
	no, yes := false, true
	if !isH1Pinned(CreateRouteDispatcher(plainEnv(map[string]string{"HTTPS_PROXY": nestedURL}), DispatcherOptions{AllowH2: &no})) {
		t.Fatal("proxied not pinned")
	}
	proxied := CreateRouteDispatcher(plainEnv(map[string]string{"HTTPS_PROXY": nestedURL}), DispatcherOptions{AllowH2: &yes})
	if !proxied.ForceAttemptHTTP2 || proxied.Proxy == nil {
		t.Fatal("proxied h2")
	}
	direct := CreateRouteDispatcher(plainEnv(map[string]string{}), DispatcherOptions{AllowH2: &yes})
	if !direct.ForceAttemptHTTP2 || direct.Proxy != nil {
		t.Fatal("direct h2")
	}
	if !isH1Pinned(CreateRouteDispatcher(plainEnv(map[string]string{}), DispatcherOptions{AllowH2: &no})) {
		t.Fatal("direct not pinned")
	}
	defaults := CreateRouteDispatcher(plainEnv(map[string]string{}), DispatcherOptions{})
	if defaults.ForceAttemptHTTP2 != baseTransport.ForceAttemptHTTP2 || defaults.TLSNextProto != nil {
		t.Fatal("direct defaults")
	}
}

func TestLayeredDirectPinned(t *testing.T) {
	outer := InstallProxyFromEnvironment(plainEnv(map[string]string{"HTTP_PROXY": nestedURL}), func(string) {}, DispatcherOptions{})
	defer outer()
	no := false
	layered := InstallProxyFromEnvironment(plainEnv(map[string]string{}), func(string) {}, DispatcherOptions{AllowH2: &no})
	defer layered()
	transport := http.DefaultTransport.(*http.Transport)
	if !isH1Pinned(transport) || transport.Proxy != nil {
		t.Fatal("layered direct")
	}
}

// --- matcher-parity.spec.ts ---

func TestMatcherParity(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct {
		noProxy, path string
		bypassed      bool
	}{
		{"", "/plain", false},
		{"probe.invalid", "/exact", true},
		{".probe.invalid", "/dot-suffix", true},
		{"*.probe.invalid", "/star-suffix", true},
		{"other.invalid", "/miss", false},
		{"*", "/all", true},
		{"probe.invalid:80", "/with-default-port", true},
		{"probe.invalid:8443", "/wrong-port", false},
		{"a.invalid, probe.invalid", "/comma-list", true},
	} {
		f.rec.take()
		target, _ := url.Parse("http://probe.invalid" + c.path)
		lookup := plainEnv(map[string]string{"HTTP_PROXY": f.proxyURL, "HTTPS_PROXY": f.proxyURL, "NO_PROXY": c.noProxy})
		policy := ResolveProxyPolicy(lookup).Policy
		dispose := InstallProxyFromEnvironment(lookup, func(string) {}, DispatcherOptions{})
		_, _ = fetch(target.String())
		agentProxied := len(f.rec.take()) > 0
		dispose()
		_, ours := ProxyForURL(policy, target)
		if ours != !c.bypassed || agentProxied != !c.bypassed {
			t.Errorf("%q %s: ours=%v agent=%v", c.noProxy, c.path, ours, agentProxied)
		}
	}
}
