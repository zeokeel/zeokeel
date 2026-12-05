// Port of DSH packages/llm/llm-deepseek/tests/egress.spec.ts: the shipping
// route's Messages request goes through the proxy the launch environment
// installs.
//
// DSH asserts this through the global `fetch` agent; the Go adapter sends
// through net/http's default transport, which packages/util/http-proxy
// replaces, so the observation is the same. The endpoint is `.invalid` and the
// proxy answers 502, so nothing leaves the machine.

package llmdeepseek_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	ext "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	llmdeepseekapikey "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek-api-key"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	httpproxy "github.com/zeokeel/zeokeel/packages/util/http-proxy"
)

type proxyLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *proxyLog) add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, line)
}

func (l *proxyLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = nil
}

func (l *proxyLog) joined() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "|")
}

// startProxy starts an HTTP proxy stand-in recording every request line and
// answering 502 for plain requests and for tunnels.
func startProxy(t *testing.T) (*httptest.Server, *proxyLog) {
	t.Helper()
	records := &proxyLog{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			records.add("CONNECT " + r.Host)
		} else {
			records.add("REQ " + r.RequestURI)
		}
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("fake-proxy"))
	}))
	t.Cleanup(server.Close)
	return server, records
}

// streamOnce drives the shipping adapter's Messages request at an
// unresolvable endpoint; the proxy record is the assertion.
func streamOnce(t *testing.T, baseURL string) {
	t.Helper()
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	t.Setenv("DEEPSEEK_API_KEY", "probe-key")
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, entry := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{llm.Plugin{}, nil},
		{ext.Plugin{}, nil},
		{deepseekauth.Plugin{}, nil},
		{llmdeepseekapikey.Plugin{}, map[string]any{
			"baseURL": baseURL,
			"models":  []any{map[string]any{"id": "m"}},
		}},
	} {
		fiber, err := root.Plugin(entry.plugin, entry.config)
		if err != nil {
			t.Fatalf("%s: %v", entry.plugin.Name(), err)
		}
		if fiber.State() != cordis.Active {
			t.Fatalf("%s: %v (%v)", entry.plugin.Name(), fiber.State(), fiber.Error())
		}
	}
	runtime, ok := cordis.Get(root, llm.Key)
	if !ok || runtime == nil {
		t.Fatal("llm service not live")
	}
	// The endpoint never answers; the proxy record is the assertion.
	for _, err := range runtime.Stream(&llm.GenerateOptions{Provider: "deepseek-official", Model: "m"}) {
		if err != nil {
			break
		}
	}
}

// The launch environment of a user who exported one proxy for both schemes.
func TestSendsTheMessagesRequestThroughTheProxy(t *testing.T) {
	proxy, records := startProxy(t)
	proxyURL := proxy.URL
	env := func(name string) (string, bool) {
		switch name {
		case "HTTP_PROXY", "HTTPS_PROXY":
			return proxyURL, true
		}
		return "", false
	}
	for _, c := range []struct{ name, baseURL, want string }{
		{"http", "http://deepseek-probe.invalid/v1", "REQ http://deepseek-probe.invalid"},
		{"https", "https://deepseek-probe.invalid/v1", "CONNECT deepseek-probe.invalid:443"},
	} {
		t.Run(c.name, func(t *testing.T) {
			records.reset()
			dispose := httpproxy.InstallProxyFromEnvironment(env, func(string) {}, httpproxy.DispatcherOptions{})
			defer dispose()
			streamOnce(t, c.baseURL)
			observed := records.joined()
			if !strings.Contains(observed, c.want) {
				t.Fatalf("proxy saw no %s route: %q", c.name, observed)
			}
		})
	}
}
