// Port of DSH packages/host/authentication-desktop/tests/plugin.host.spec.ts.

package authenticationdesktop

import (
	"net/http"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/client/connection"
)

func TestOwnsTheProviderAndSharedPeerWhileRetainingOnlyAnInMemoryCredentialReaderInConfig(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(connection.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	secret := strings.Repeat("A", 43)
	fiber, err := root.Plugin(Plugin{}, Config{ReadSecret: func() string { return secret }})
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	service, _ := cordis.Get(root, connection.Key)
	auth, _ := cordis.Get(root, connection.AuthenticationKey)
	request := func(cookies ...string) *connection.ConnectionTrustRequest {
		h := http.Header{}
		for _, c := range cookies {
			h.Add("Cookie", c)
		}
		return &connection.ConnectionTrustRequest{Headers: h}
	}
	first := auth.Authenticate(request(CookieName + "=" + secret))
	if first.Peer == nil {
		t.Fatalf("Desktop provider did not activate: %d", first.Rejection)
	}
	if first.Peer == service.BrowserPeer() {
		t.Fatal("desktop peer is the browser peer")
	}
	if again := auth.Authenticate(request("a=b; " + CookieName + "=" + secret)); again.Peer != first.Peer {
		t.Fatal("peer is not shared")
	}
	for _, cookies := range [][]string{nil, {CookieName + "=wrong"}, {CookieName + "=" + secret + "; " + CookieName + "=" + secret}} {
		if got := auth.Authenticate(request(cookies...)); got.Peer != nil || got.Rejection != 401 {
			t.Fatalf("%v: %+v", cookies, got)
		}
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if first.Peer.Signal().Err() == nil {
		t.Fatal("peer not aborted")
	}
	if got := auth.Authenticate(request(CookieName + "=" + secret)); got.Rejection != 401 {
		t.Fatalf("%+v", got)
	}
}

func TestRejectsAMissingSecretReader(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(connection.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(Plugin{}, map[string]any{})
	if err == nil {
		err = fiber.Error()
	}
	if err == nil || !strings.Contains(err.Error(), "readSecret") {
		t.Fatalf("%v", err)
	}
}
