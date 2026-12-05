// Port of DSH packages/web/web-fetch-http/tests/proxy.spec.ts: requests go
// through the process default transport, which packages/util/http-proxy
// replaces with the installed policy (DSH: undici's global dispatcher).
// These cases mutate process-wide state and must not run in parallel.

package webfetchhttp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	httpproxy "github.com/zeokeel/zeokeel/packages/util/http-proxy"
)

// proxyTarget is the target for every assertion about a tunnelled hop. The
// host never resolves; the proxy answers the absolute-form request.
const proxyTarget = "http://origin.test/page"

type proxyFixture struct {
	mu      sync.Mutex
	proxied []string
	handler http.HandlerFunc
	proxy   *httptest.Server
	origin  *httptest.Server
}

func newProxyFixture(t *testing.T) *proxyFixture {
	f := &proxyFixture{}
	f.handler = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("via-proxy"))
	}
	f.proxy = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.proxied = append(f.proxied, r.RequestURI)
		handler := f.handler
		f.mu.Unlock()
		handler(w, r)
	}))
	f.origin = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("direct"))
	}))
	t.Cleanup(f.proxy.Close)
	t.Cleanup(f.origin.Close)
	return f
}

func (f *proxyFixture) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.proxied...)
}

// installProxy installs the policy of a user who exported one proxy for both
// schemes; the test disposes it.
func installProxy(t *testing.T, proxyURL string) {
	dispose := httpproxy.InstallProxyFromEnvironment(httpproxy.EnvFromMap(map[string]string{
		"HTTP_PROXY": proxyURL, "HTTPS_PROXY": proxyURL,
	}), func(string) {}, httpproxy.DispatcherOptions{})
	t.Cleanup(dispose)
}

func TestFetchingThroughAProxy(t *testing.T) {
	t.Run("tunnels the request through the installed proxy", func(t *testing.T) {
		f := newProxyFixture(t)
		installProxy(t, f.proxy.URL)
		result := fetch(t, provider(), proxyTarget)
		if result.Body.Content != "via-proxy" || strings.Join(f.seen(), ",") != proxyTarget {
			t.Fatal(result, f.seen())
		}
	})

	t.Run("connects directly to a host the policy does not proxy", func(t *testing.T) {
		f := newProxyFixture(t)
		// A resolved policy never routes loopback through a proxy.
		installProxy(t, f.proxy.URL)
		result := fetch(t, provider(), f.origin.URL+"/page")
		if result.Body.Content != "direct" || len(f.seen()) != 0 {
			t.Fatal(result, f.seen())
		}
	})

	t.Run("still refuses a cross-origin redirect on the proxied path", func(t *testing.T) {
		f := newProxyFixture(t)
		f.handler = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "http://elsewhere.example/next")
			w.WriteHeader(302)
		}
		installProxy(t, f.proxy.URL)
		expectCode(t, fetchErr(provider(), proxyTarget), "WEB_REDIRECT_BLOCKED")
	})

	t.Run("still refuses a URL the transport policy rejects before any hop", func(t *testing.T) {
		f := newProxyFixture(t)
		installProxy(t, f.proxy.URL)
		expectCode(t, fetchErr(provider(), "ftp://example.com/x"), "WEB_INVALID_URL")
		if len(f.seen()) != 0 {
			t.Fatal(f.seen())
		}
	})

	t.Run("names a proxy transport failure without the proxy credentials", func(t *testing.T) {
		f := newProxyFixture(t)
		f.handler = func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
		}
		installProxy(t, strings.Replace(f.proxy.URL, "http://", "http://proxy-user:proxy-secret@", 1))
		expectCode(t, fetchErr(provider(), proxyTarget), "WEB_FETCH_CONNECTION_INTERRUPTED",
			"web fetch failed: the connection was interrupted (UND_ERR_SOCKET): other side closed")
	})
}
