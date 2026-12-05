// The browser login face of the real web profile: the anonymous authentication
// page, its pairing script and the Remote-owned root route are served without a
// browser session (DSH packages/client/remote-connection Host half).

package cli

import (
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
)

func TestWebProfileServesTheAnonymousLoginSurface(t *testing.T) {
	home := t.TempDir()
	var stderr strings.Builder
	session, err := StartWeb(WebOptions{
		Args: []string{"--port", "0", "--no-open"}, Home: home, Stderr: &stderr,
		LookupEnv: func(name string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	t.Cleanup(func() { _ = session.Dispose() })

	anonymous := &http.Client{Jar: mustJar(t)}
	// Without a session the root page is Remote's own 401 document.
	response, body := get(t, anonymous, session.Info.BaseURL)
	if response.StatusCode != http.StatusUnauthorized || !strings.Contains(response.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("anonymous root: %d %v", response.StatusCode, response.Header)
	}
	if !strings.Contains(body, `<h1 id="title">Connect to this Host</h1>`) || strings.Contains(body, "__DSH_BOOT__") {
		t.Fatalf("anonymous root body: %s", body)
	}
	// The QR mode always renders the page, even for an anonymous browser.
	response, body = get(t, anonymous, session.Info.BaseURL+"?login=qr")
	if response.StatusCode != http.StatusOK || !strings.Contains(body, "<dsh-device-pairing>") ||
		!strings.Contains(body, `./pairing/client.js`) {
		t.Fatalf("qr page: %d %s", response.StatusCode, body)
	}
	// The generated pairing script is public.
	response, script := get(t, anonymous, strings.TrimSuffix(session.Info.BaseURL, "/")+"/pairing/client.js")
	if response.StatusCode != http.StatusOK ||
		response.Header.Get("Content-Type") != "text/javascript; charset=utf-8" ||
		!strings.Contains(script, "function mountPairing(") {
		t.Fatalf("pairing script: %d %v", response.StatusCode, response.Header)
	}
	// A Token session still gets the application shell from the same route.
	authenticated := &http.Client{Jar: mustJar(t)}
	if response, _ := get(t, authenticated, session.Info.LoginURL); response.StatusCode != http.StatusOK {
		t.Fatalf("token login: %d", response.StatusCode)
	}
	if response, body := get(t, authenticated, session.Info.BaseURL); response.StatusCode != http.StatusOK ||
		!strings.Contains(body, "__DSH_BOOT__") {
		t.Fatalf("authenticated root: %d", response.StatusCode)
	}
}

func mustJar(t *testing.T) http.CookieJar {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return jar
}
