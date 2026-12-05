// End-to-end: the Desktop login over a real loopback HTTP server.
//
// DSH's proof of the private credential path is that the Host admits
// `dsh-desktop-session` before it publishes `ready` and that the shell can then
// load the application through that Host. This test boots the shipped web
// profile, presents the credential the Host accepted, and requires the real
// index document; it also proves the refusal sides (no cookie, forged cookie)
// and that the credential is neither logged nor written to the Host's home.

package desktophost

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// getWithCookie performs one real HTTP GET against the Host.
func getWithCookie(t *testing.T, target, cookie string) (*http.Response, string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cookie != "" {
		request.Header.Set("Cookie", cookie)
	}
	client := &http.Client{Timeout: 30 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	return response, string(body)
}

// countSecretInTree reports how many files under root contain secret.
func countSecretInTree(t *testing.T, root, secret string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		if strings.Contains(string(data), secret) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestHostAdmitsTheDesktopCredentialOverRealHTTP(t *testing.T) {
	home := t.TempDir()
	var stderr strings.Builder
	credential, err := NewDesktopCredential()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(credential.Clear)
	if err := credential.Deliver(); err != nil {
		t.Fatal(err)
	}
	host, err := Start(Options{
		Home:       home,
		Stderr:     &stderr,
		Credential: credential,
		LookupEnv:  func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	t.Cleanup(func() { _ = host.Stop() })

	secret := credential.Secret()
	cookie := host.DesktopCookie()
	if secret == "" || cookie != DesktopSessionCookie+"="+secret {
		t.Fatalf("Desktop cookie = %q; want %q", cookie, DesktopSessionCookie+"=<secret>")
	}
	// The shell's URL carries no launcher token: the credential is the only
	// way in, and the token URL is never published.
	if strings.Contains(host.URL(), "token") || strings.Contains(host.URL(), "?") {
		t.Fatalf("host URL = %q; the credential path must not publish a token URL", host.URL())
	}

	// The credential admits the shell: the real index document comes back
	// through the real Host, rendered for an Owner peer.
	response, document := getWithCookie(t, host.URL(), cookie)
	if response.StatusCode != http.StatusOK || !strings.Contains(document, "__DSH_BOOT__") {
		t.Fatalf("authorized root = %d %q", response.StatusCode, first60(document))
	}

	// No cookie, a cookie in the wrong shape, and a well-formed but foreign
	// credential are all refused.
	for _, refused := range []string{"", DesktopSessionCookie + "=short", otherSecretCookie(t)} {
		response, body := getWithCookie(t, host.URL(), refused)
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("cookie %q: status = %d; want 401", refused, response.StatusCode)
		}
		if strings.Contains(body, "__DSH_BOOT__") {
			t.Fatalf("cookie %q served the application document", refused)
		}
	}

	// A second, still-valid credential (the same Host accepts one login only)
	// is already covered above: the Desktop verifier registered exactly one.

	// 不落盘、不进日志：the credential appears in no file under the Host's home
	// and in no diagnostic line.
	if leaked := countSecretInTree(t, home, secret); len(leaked) > 0 {
		t.Fatalf("the credential was written to disk: %v", leaked)
	}
	if strings.Contains(stderr.String(), secret) {
		t.Fatal("the credential was printed to stderr")
	}

	// Shutdown drops the login: the Host closes its tree and answers no
	// cookie afterwards.
	if err := host.Stop(); err != nil {
		t.Fatal(err)
	}
	if host.DesktopCookie() != "" {
		t.Fatal("a stopped Host still answers the Desktop cookie")
	}
	credential.Clear()
	if leftover := countSecretInTree(t, home, secret); len(leftover) > 0 {
		t.Fatalf("the credential reached the disk during shutdown: %v", leftover)
	}
}

// otherSecretCookie returns a well-formed credential Cookie that this Host
// never accepted.
func otherSecretCookie(t *testing.T) string {
	t.Helper()
	foreign, err := NewDesktopCredential()
	if err != nil {
		t.Fatal(err)
	}
	defer foreign.Clear()
	if err := foreign.Deliver(); err != nil {
		t.Fatal(err)
	}
	return foreign.Cookie()
}

// first60 keeps failure output readable.
func first60(text string) string {
	if len(text) > 60 {
		return text[:60] + "…"
	}
	return text
}

func TestHostRefusesAStartWithoutAnAcceptedCredential(t *testing.T) {
	credential, err := NewDesktopCredential()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(credential.Clear)
	// The shell went away before delivering: the receipt ends immediately
	// instead of starting a Host no shell can authenticate to.
	credential.Channel().(*credentialChannel).Close()
	var stderr strings.Builder
	home := t.TempDir()
	started := time.Now()
	host, err := Start(Options{
		Home:       home,
		Stderr:     &stderr,
		Credential: credential,
		LookupEnv:  func(string) (string, bool) { return "", false },
	})
	if err == nil {
		_ = host.Stop()
		t.Fatal("Start accepted a credential that was never delivered")
	}
	if host != nil {
		t.Fatal("Start returned a Host without a credential")
	}
	if !strings.Contains(err.Error(), "disconnected") {
		t.Fatalf("error = %v; want the channel-disconnected end", err)
	}
	if time.Since(started) > 5*time.Second {
		t.Fatal("Start waited for a credential that can never arrive")
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(stderr.String(), "secret") {
		t.Fatal("the failure mentioned credential material")
	}
}
