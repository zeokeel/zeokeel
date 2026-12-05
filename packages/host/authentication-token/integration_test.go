// End-to-end composition test (Go-only): home-paths + webserver +
// authentication-token + frontend-static on one kernel root with a MapFS
// shell, driven over real HTTP. Mirrors DSH's Web composition specs
// (packages/host/authentication-token/tests/*.host.spec.ts).

package authenticationtoken

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	cordis "github.com/zeokeel/zeokeel-kernel"

	frontendstatic "github.com/zeokeel/zeokeel/packages/host/frontend-static"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

type composition struct {
	root       cordis.Context
	store      *RecordCredentials
	connection *fixtureConnection
	info       webserver.LaunchInfo
	injected   atomic.Int32
}

func compose(t *testing.T) *composition {
	t.Helper()
	home := homepaths.ResolveDshHome("", homepaths.MapEnv(map[string]string{homepaths.DshHomeEnv: t.TempDir()}))
	stateDir := homepaths.DshPathIn(homepaths.DshPathLocation{Category: homepaths.CategoryState, DshHome: home}, "webserver")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stateDir, home) || filepath.Base(filepath.Dir(stateDir)) != string(homepaths.CategoryState) {
		t.Fatalf("state dir %s outside %s", stateDir, home)
	}
	c := &composition{root: cordis.Root(), store: &RecordCredentials{}, connection: &fixtureConnection{}}
	t.Cleanup(func() { _ = c.root.DisposeAll() })
	shell := fstest.MapFS{
		"dist/web/index.html": {Data: []byte("<!doctype html><html><head><title>dsh</title></head><body><main id=app></main></body></html>")},
		"dist/web/app.js":     {Data: []byte("console.log('app')")},
	}
	if _, err := webserver.OnIndexInject(c.root, func(table *webserver.IndexInjectionTable, peer webserver.PeerScope) {
		c.injected.Add(1)
		principal := ""
		if peer != nil {
			principal = string(peer.Principal().Kind)
		}
		table.Push(
			webserver.GlobalRow("__DSH_TEST__", map[string]any{"principal": principal}),
			webserver.StyleRow("body{margin:0}"),
			webserver.ScriptSrcRow(webserver.PlacementBody, "./app.js"),
			webserver.HTMLRow(webserver.PlacementBody, `<div id="injected-row"></div>`),
		)
	}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{credentialsPlugin{store: c.store}, nil},
		{webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}},
		{c.connection, nil},
		{Plugin{}, nil},
		{&frontendstatic.Plugin{FS: shell}, map[string]any{"distIndex": "dist/web/index.html"}},
	} {
		fiber, err := c.root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	info, err := webserver.Launch(c.root)
	if err != nil {
		t.Fatal(err)
	}
	c.info = info
	return c
}

func noRedirect() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func fetch(t *testing.T, client *http.Client, method, target string, header http.Header) (*http.Response, string) {
	t.Helper()
	request, _ := http.NewRequestWithContext(context.Background(), method, target, nil)
	for name, values := range header {
		if strings.EqualFold(name, "Host") {
			request.Host = values[0]
			continue
		}
		request.Header[name] = values
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response, string(body)
}

func TestWebCompositionLogsInWithTheLaunchTokenAndRendersInjectedRows(t *testing.T) {
	c := compose(t)
	base := c.info.BaseURL
	if c.info.Addr == "" || !strings.HasPrefix(c.info.LoginURL, base+"?token=") || len(c.info.Entries) != 1 || c.info.Entries[0].Label != "dsh web" {
		t.Fatalf("launch %+v", c.info)
	}
	client := noRedirect()

	// Unauthenticated index: Connection's 401 without content type.
	response, body := fetch(t, client, "GET", base, nil)
	if response.StatusCode != 401 || body != "unauthorized" || response.Header.Get("Cache-Control") != "no-store" ||
		response.Header.Get("Content-Type") != "" || c.injected.Load() != 0 {
		t.Fatalf("unauthenticated: %d %q %v", response.StatusCode, body, response.Header)
	}
	// Assets stay public; an untrusted Host is fenced before any policy.
	if response, body = fetch(t, client, "GET", base+"app.js", nil); response.StatusCode != 200 || body != "console.log('app')" {
		t.Fatalf("asset: %d %q", response.StatusCode, body)
	}
	if response, body = fetch(t, client, "GET", base+"app.js", http.Header{"Host": {"evil.example"}}); response.StatusCode != 403 || body != "forbidden" {
		t.Fatalf("untrusted host: %d %q", response.StatusCode, body)
	}
	// A wrong token is the token provider's own 401.
	if response, body = fetch(t, client, "GET", base+"?token=wrong", nil); response.StatusCode != 401 || body != unauthorizedBody {
		t.Fatalf("wrong token: %d %q", response.StatusCode, body)
	}

	// Token exchange: 303 to ./ with the session cookie.
	response, _ = fetch(t, client, "GET", c.info.LoginURL, nil)
	setCookie := response.Header.Get("Set-Cookie")
	if response.StatusCode != 303 || response.Header.Get("Location") != "./" || !strings.HasPrefix(setCookie, "dsh-auth-") ||
		!strings.Contains(setCookie, "; HttpOnly; SameSite=Strict") {
		t.Fatalf("exchange: %d %v", response.StatusCode, response.Header)
	}
	cookie := strings.SplitN(setCookie, ";", 2)[0]
	response, body = fetch(t, client, "GET", base, http.Header{"Cookie": {cookie}})
	if response.StatusCode != 200 || response.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("index: %d %q", response.StatusCode, body)
	}
	for _, want := range []string{`<head><base href="./">`, `"principal":"owner"`, "body{margin:0}", `src="./app.js"`, `<div id="injected-row"></div>`, `<main id=app></main>`} {
		if !strings.Contains(body, want) {
			t.Fatalf("index missing %q:\n%s", want, body)
		}
	}
	if c.injected.Load() != 1 {
		t.Fatalf("injected %d times", c.injected.Load())
	}

	// A browser-like client following the redirect lands on the rendered index.
	jar, _ := cookiejar.New(nil)
	response, body = fetch(t, &http.Client{Jar: jar}, "GET", c.info.LoginURL, nil)
	if response.StatusCode != 200 || !strings.Contains(body, `<div id="injected-row"></div>`) || response.Request.URL.String() != base {
		t.Fatalf("browser login: %d %s", response.StatusCode, response.Request.URL)
	}
}

func TestWebCompositionConnectExchangeIssuesAnAPICookieBehindTheSourceFence(t *testing.T) {
	c := compose(t)
	client := noRedirect()
	launch, _ := url.Parse(c.info.LoginURL)
	connect := c.info.BaseURL + "connect?" + launch.RawQuery
	for _, header := range []http.Header{
		{"Host": {"evil.example"}},
		{"Origin": {"http://evil.example"}},
		{"Sec-Fetch-Site": {"cross-site"}},
	} {
		if response, body := fetch(t, client, "GET", connect, header); response.StatusCode != 403 || body != "forbidden" {
			t.Fatalf("%v: %d %q", header, response.StatusCode, body)
		}
	}
	if len(c.connection.createdPeers) != 1 {
		t.Fatalf("fenced requests created peers: %d", len(c.connection.createdPeers))
	}
	response, _ := fetch(t, client, "GET", connect+"&interactions=bogus", nil)
	if response.StatusCode != 400 || len(c.connection.createdPeers) != 1 {
		t.Fatalf("invalid interactions: %d", response.StatusCode)
	}
	response, _ = fetch(t, client, "GET", connect, nil)
	if response.StatusCode != 302 || response.Header.Get("Location") != "./api/remote.mux" || len(c.connection.createdPeers) != 2 {
		t.Fatalf("connect: %d %v", response.StatusCode, response.Header)
	}
	apiCookie := strings.SplitN(response.Header.Get("Set-Cookie"), ";", 2)[0]
	// The provider admits the API cookie as its own API Peer (DSH index.ts
	// authenticate: browser cookie, then API cookie).
	if response, body := fetch(t, client, "GET", c.info.BaseURL, http.Header{"Cookie": {apiCookie}}); response.StatusCode != 200 || !strings.Contains(body, `"principal":"owner"`) {
		t.Fatalf("API cookie on the index: %d %q", response.StatusCode, body)
	}
}

func TestWebCompositionUnloadRemovesEntryURLProviderAndRoutes(t *testing.T) {
	c := compose(t)
	if c.connection.providerCount() != 1 {
		t.Fatalf("providers %d", c.connection.providerCount())
	}
	fiber, err := c.root.Plugin(Plugin{}, map[string]any{"cookieMaxAgeDays": 2})
	if err != nil || fiber.State() != cordis.Active {
		t.Fatal(err, fiber.Error())
	}
	if c.connection.providerCount() != 2 {
		t.Fatalf("providers %d", c.connection.providerCount())
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if c.connection.providerCount() != 1 {
		t.Fatalf("providers after unload %d", c.connection.providerCount())
	}
	if _, err := ParseConfig(map[string]any{"cookieMaxAgeDays": 0}); err == nil {
		t.Fatal("cookieMaxAgeDays 0 accepted")
	}
	if _, err := ParseConfig(map[string]any{"cookieMaxAgeDays": 1.5}); err == nil {
		t.Fatal("fractional cookieMaxAgeDays accepted")
	}
	// A non-root token query passes through to the fallback (public asset).
	response, body := fetch(t, noRedirect(), "GET", c.info.BaseURL+"app.js?token=x", nil)
	if response.StatusCode != 200 || body != "console.log('app')" {
		t.Fatalf("non-root token: %d %q", response.StatusCode, body)
	}
}
