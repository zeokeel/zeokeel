// Port of DSH packages/util/http-proxy/tests/policy.spec.ts.

package httpproxy

import (
	"net/url"
	"runtime"
	"strings"
	"testing"
)

// foldsEnvCase: Windows folds environment names case-insensitively.
var foldsEnvCase = runtime.GOOS == "windows"

const (
	proxyA = "http://127.0.0.1:7897"
	proxyB = "http://127.0.0.1:8080"
)

func env(values map[string]string) EnvLookup {
	folded := values
	if foldsEnvCase {
		folded = map[string]string{}
		for name, value := range values {
			folded[strings.ToUpper(name)] = value
		}
	}
	return func(name string) (string, bool) {
		if foldsEnvCase {
			name = strings.ToUpper(name)
		}
		value, ok := folded[name]
		return value, ok
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func proxyOf(t *testing.T, policy ProxyPolicy, raw string) string {
	t.Helper()
	proxy, ok := ProxyForURL(policy, mustURL(t, raw))
	if !ok {
		return "<direct>"
	}
	return proxy
}

func TestLoopbackNeverProxied(t *testing.T) {
	proxied := ProxyPolicy{HTTPProxy: proxyA, HTTPSProxy: proxyA, NoProxy: "", Source: SourceEnv}
	for _, host := range []string{"127.0.0.1", "127.0.0.2", "127.0.0.53", "127.255.255.254", "localhost", "app.localhost", "[::1]", "[::ffff:127.0.0.1]", "0.0.0.0"} {
		if got := proxyOf(t, proxied, "http://"+host+":8080/"); got != "<direct>" {
			t.Errorf("%s routed through %s", host, got)
		}
	}
	for _, host := range []string{"128.0.0.1", "10.0.0.5", "[::ffff:10.0.0.1]", "notlocalhost", "example.com"} {
		if got := proxyOf(t, proxied, "http://"+host+":8080/"); got != proxyA {
			t.Errorf("%s not routed: %s", host, got)
		}
	}
}

func TestIsLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"127.999.1.1": false, "1270.0.0.1": false,
		"::ffff:127.0.0.1": true, "::ffff:7f00:1": true, "::ffff:10.0.0.1": false, "::ffff:a00:1": false,
	} {
		if got := IsLoopbackHost(host); got != want {
			t.Errorf("IsLoopbackHost(%q) = %v", host, got)
		}
	}
}

func TestResolveNothing(t *testing.T) {
	resolution := ResolveProxyPolicy(env(map[string]string{}))
	if resolution.Policy != DirectPolicy || len(resolution.Diagnostics) != 0 {
		t.Fatalf("%+v", resolution)
	}
}

func TestResolveBothSchemes(t *testing.T) {
	policy := ResolveProxyPolicy(env(map[string]string{"HTTP_PROXY": proxyA, "HTTPS_PROXY": proxyB, "NO_PROXY": "example.com"})).Policy
	want := ProxyPolicy{HTTPProxy: proxyA, HTTPSProxy: proxyB, NoProxy: "example.com,localhost,127.0.0.1,::1,[::1]", Source: SourceEnv}
	if policy != want {
		t.Fatalf("%+v", policy)
	}
}

func TestResolvePrefersLowercase(t *testing.T) {
	policy := ResolveProxyPolicy(env(map[string]string{"http_proxy": proxyA, "HTTP_PROXY": proxyB})).Policy
	want := proxyA
	if foldsEnvCase {
		// Map iteration decides which spelling survives the fold; either is the one variable.
		want = policy.HTTPProxy
	}
	if policy.HTTPProxy != want {
		t.Fatalf("%+v", policy)
	}
}

func TestResolveBlankLowercase(t *testing.T) {
	if foldsEnvCase {
		t.Skip("one variable on Windows")
	}
	policy := ResolveProxyPolicy(env(map[string]string{"http_proxy": "   ", "HTTP_PROXY": proxyA})).Policy
	if policy.HTTPProxy != proxyA {
		t.Fatalf("%+v", policy)
	}
}

func TestResolveHTTPSOnly(t *testing.T) {
	policy := ResolveProxyPolicy(env(map[string]string{"HTTPS_PROXY": proxyA})).Policy
	if policy.HTTPProxy != "" || policy.HTTPSProxy != proxyA {
		t.Fatalf("%+v", policy)
	}
	if proxyOf(t, policy, "http://example.com/") != "<direct>" || proxyOf(t, policy, "https://example.com/") != proxyA {
		t.Fatal("routing")
	}
}

func TestResolveAllProxy(t *testing.T) {
	policy := ResolveProxyPolicy(env(map[string]string{"ALL_PROXY": proxyA})).Policy
	if policy.HTTPProxy != proxyA || policy.HTTPSProxy != proxyA {
		t.Fatalf("%+v", policy)
	}
	policy = ResolveProxyPolicy(env(map[string]string{"ALL_PROXY": proxyA, "HTTPS_PROXY": proxyB})).Policy
	if policy.HTTPProxy != proxyA || policy.HTTPSProxy != proxyB {
		t.Fatalf("%+v", policy)
	}
}

func TestResolveHTTPSFallsBackToHTTP(t *testing.T) {
	if got := ResolveProxyPolicy(env(map[string]string{"HTTP_PROXY": proxyA})).Policy.HTTPSProxy; got != proxyA {
		t.Fatal(got)
	}
}

func TestResolveNoProxyStarAndDedup(t *testing.T) {
	if got := ResolveProxyPolicy(env(map[string]string{"HTTP_PROXY": proxyA, "NO_PROXY": "*"})).Policy.NoProxy; got != "*" {
		t.Fatal(got)
	}
	if got := ResolveProxyPolicy(env(map[string]string{"HTTP_PROXY": proxyA, "NO_PROXY": "localhost, 127.0.0.1"})).Policy.NoProxy; got != "localhost,127.0.0.1,::1,[::1]" {
		t.Fatal(got)
	}
}

func TestRefusedSchemeStaysDirect(t *testing.T) {
	resolution := ResolveProxyPolicy(env(map[string]string{"HTTPS_PROXY": "socks5://127.0.0.1:1080", "HTTP_PROXY": proxyA}))
	if resolution.Policy.HTTPProxy != proxyA || resolution.Policy.HTTPSProxy != "" {
		t.Fatalf("%+v", resolution.Policy)
	}
	if proxyOf(t, resolution.Policy, "https://example.com/") != "<direct>" {
		t.Fatal("https should be direct")
	}
	if !strings.Contains(resolution.Diagnostics[0].Message, "connecting directly for that scheme") {
		t.Fatal(resolution.Diagnostics[0].Message)
	}
	policy := ResolveProxyPolicy(env(map[string]string{"HTTPS_PROXY": "not a url", "ALL_PROXY": proxyA})).Policy
	if policy.HTTPProxy != proxyA || policy.HTTPSProxy != "" {
		t.Fatalf("%+v", policy)
	}
}

func TestReportsSocks(t *testing.T) {
	resolution := ResolveProxyPolicy(env(map[string]string{"HTTP_PROXY": "socks5://127.0.0.1:7890"}))
	if resolution.Policy != DirectPolicy || len(resolution.Diagnostics) != 1 || resolution.Diagnostics[0].Kind != "socks" ||
		!strings.Contains(resolution.Diagnostics[0].Message, "SOCKS proxy, which is not supported") {
		t.Fatalf("%+v", resolution)
	}
}

func TestReportsUnparseable(t *testing.T) {
	resolution := ResolveProxyPolicy(env(map[string]string{"HTTP_PROXY": "not a url"}))
	wantOrigin := "HTTP_PROXY"
	if foldsEnvCase {
		wantOrigin = "http_proxy"
	}
	if resolution.Policy != DirectPolicy || resolution.Diagnostics[0].Kind != "invalid" || resolution.Diagnostics[0].Origin != wantOrigin {
		t.Fatalf("%+v", resolution)
	}
	if resolution.Diagnostics[0].Message != "HTTP_PROXY is not a valid URL; connecting directly" && !foldsEnvCase {
		t.Fatal(resolution.Diagnostics[0].Message)
	}
}

func TestReportsOtherScheme(t *testing.T) {
	resolution := ResolveProxyPolicy(env(map[string]string{"HTTP_PROXY": "ftp://proxy.example"}))
	if !strings.Contains(resolution.Diagnostics[0].Message, "unsupported ftp:// scheme") {
		t.Fatal(resolution.Diagnostics[0].Message)
	}
}

func TestBypassesProxy(t *testing.T) {
	for _, c := range []struct {
		noProxy, url string
		want         bool
	}{
		{"example.com", "http://example.com/a", true},
		{"example.com", "http://sub.example.com/a", true},
		{"example.com", "http://notexample.com/a", false},
		{".example.com", "http://sub.example.com/a", true},
		{"*.example.com", "http://sub.example.com/a", true},
		{"example.com", "http://example.com./a", true},
		{"*", "http://anything.example/a", true},
		{"example.com:8080", "http://example.com:8080/a", true},
		{"example.com:8080", "http://example.com:9090/a", false},
		{"example.com:80", "http://example.com/a", true},
		{"example.com:443", "https://example.com/a", true},
		{"EXAMPLE.com", "http://example.COM/a", true},
		{"localhost", "http://localhost:3000/a", true},
		{"127.0.0.1", "http://127.0.0.1:7777/a", true},
		{"::1", "http://[::1]:3000/a", true},
		{"[::1]", "http://[::1]/a", true},
		{"[::1]:3000", "http://[::1]:3000/a", true},
		{"[::1]:3000", "http://[::1]:4000/a", false},
		{"10.0.0.0/8", "http://10.1.2.3/a", false},
		{" , , [ , .", "http://example.com/a", false},
	} {
		if got := BypassesProxy(c.noProxy, mustURL(t, c.url)); got != c.want {
			t.Errorf("BypassesProxy(%q, %q) = %v", c.noProxy, c.url, got)
		}
	}
}

func TestProxyForURL(t *testing.T) {
	policy := ResolveProxyPolicy(env(map[string]string{"HTTP_PROXY": proxyA, "HTTPS_PROXY": proxyB, "NO_PROXY": "direct.example"})).Policy
	for raw, want := range map[string]string{
		"http://example.com/":     proxyA,
		"https://example.com/":    proxyB,
		"https://direct.example/": "<direct>",
		"http://127.0.0.1:9000/":  "<direct>",
		"ws://example.com/":       "<direct>",
	} {
		if got := proxyOf(t, policy, raw); got != want {
			t.Errorf("%s -> %s", raw, got)
		}
	}
	if proxyOf(t, DirectPolicy, "https://example.com/") != "<direct>" {
		t.Fatal("direct policy")
	}
}

func TestIsSupportedProxyURL(t *testing.T) {
	for value, want := range map[string]bool{
		proxyA: true, "https://p.example": true, "socks5://p:1": false, "ftp://p:1": false,
		"not a url": false, "127.0.0.1:8080": false, "http://": false,
	} {
		if got := IsSupportedProxyURL(value); got != want {
			t.Errorf("IsSupportedProxyURL(%q) = %v", value, got)
		}
	}
}
