// Go tests for the ported Host half: invitation and pairing state (DSH
// tests/login.host.spec.ts, tests/pairing-requests.host.spec.ts, selected
// cases) and the Remote methods end to end through the real Gateway, with
// the reference-trace responses of an empty home.

package remoteconnection

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

func TestLoginTickets(t *testing.T) {
	tickets := newLoginTickets()
	now := time.Unix(1000, 0)
	tickets.now = func() time.Time { return now }
	if tickets.State(nil) != StateNone {
		t.Fatal("none")
	}
	ticket, err := tickets.Create("https://host.example/app", 1000)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^https://host\.example/app/\?login=qr#[A-Za-z0-9_-]{43}$`).MatchString(ticket.URL) || ticket.LifetimeMs != 1000 {
		t.Fatal(ticket.URL)
	}
	token := ticket.URL[strings.Index(ticket.URL, "#")+1:]
	if tickets.State(&ticket.ID) != StatePending || tickets.Consume("wrong") {
		t.Fatal("pending")
	}
	if !tickets.Consume(token) || tickets.Consume(token) || tickets.State(&ticket.ID) != StateUsed {
		t.Fatal("consume once")
	}
	second, _ := tickets.Create("https://host.example/", 1000)
	if tickets.State(&ticket.ID) != StateReplaced {
		t.Fatal("replaced")
	}
	tickets.Cancel(ticket.ID)
	if tickets.State(&second.ID) != StatePending {
		t.Fatal("stale cancel")
	}
	now = now.Add(time.Second)
	if tickets.State(&second.ID) != StateExpired {
		t.Fatal("expired")
	}
	if _, err := tickets.Create("https://host.example/"+strings.Repeat("a", 2400), 1000); err == nil || !strings.Contains(err.Error(), "QR code capacity") {
		t.Fatal(err)
	}
}

func TestPairingRequests(t *testing.T) {
	pool := NewPairingRequests(PairingLimits{RequestTTLMs: 10_000, MaxRequests: 2, RequestIntervalMs: 1000, PollIntervalMs: 2000})
	now := time.Unix(1000, 0)
	pool.now = func() time.Time { return now }
	credential := PairingCredential{ID: "r1", Secret: "s1"}
	ticket, ok := pool.Create("http://h", nil, credential)
	if !ok || !regexp.MustCompile(`^[2-9A-HJ-NP-Z]{8}$`).MatchString(ticket.Code) || ticket.ExpiresInMs != 10_000 {
		t.Fatalf("%+v", ticket)
	}
	if again, ok := pool.Create("http://h", nil, credential); !ok || again.Code != ticket.Code {
		t.Fatal("retry")
	}
	if _, ok := pool.Create("http://h", nil, PairingCredential{ID: "r2", Secret: "s2"}); ok {
		t.Fatal("rate limit")
	}
	if got := pool.Poll("r1", "s1", "http://h", false, nil); got.Status != "slow-down" {
		t.Fatal(got)
	}
	if len(pool.List()) != 1 || pool.Decide("r1", "allow") != "approved" || pool.Decide("r1", "deny") != "approved" {
		t.Fatal("decide")
	}
	now = now.Add(2 * time.Second)
	got := pool.Poll("r1", "s1", "http://h", false, func() (string, bool) { return "cookie", true })
	if got.Status != "completed" || got.Cookie != "cookie" || len(pool.List()) != 0 {
		t.Fatal(got)
	}
	if pool.Poll("r1", "bad", "http://h", false, nil).Status != "expired" || pool.Decide("missing", "allow") != "unavailable" {
		t.Fatal("expired")
	}
}

type fakeWebApp struct{ ctx cordis.Context }

func (f fakeWebApp) GetAdvertisedURL() (string, error) {
	server, err := f.ctx.Require(webserver.Key)
	if err != nil {
		return "", err
	}
	return server.GetOrigin()
}

type webAppPlugin struct{}

func (webAppPlugin) Name() string     { return "fake-web-app" }
func (webAppPlugin) Inject() []string { return []string{webserver.ServiceName} }
func (webAppPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(WebAppKey, AdvertisedURL(fakeWebApp{ctx}))
	return err
}

func TestE2EStatusAndLoginURL(t *testing.T) {
	h := gatewaytest.Compose(t, gatewaytest.Step{Plugin: webAppPlugin{}}, gatewaytest.Step{Plugin: &Plugin{}})
	origin := strings.TrimSuffix(h.Info.BaseURL, "/")
	// Reference trace seq 12: an empty home on 127.0.0.1.
	want := fmt.Sprintf(`{"url":%q,"availability":"unreachable-host","loginUrlAllowed":true,"ticket":"none","pollIntervalMs":1000}`, origin)
	if status, body := h.Call(t, "remoteConnection/status", `{"id":null}`); status != 200 || body != gatewaytest.Value(want) {
		t.Fatalf("%d %s", status, body)
	}
	// Reference trace seq 35: the launch-token entry URL.
	status, body := h.Call(t, "remoteConnection/loginUrl", `{}`)
	if status != 200 || !regexp.MustCompile(`^\{"type":"server-response","rpcId":"rpc-e2e","result":\{"ok":true,"value":"`+regexp.QuoteMeta(origin)+`/\?token=[^"]+"\}\}$`).MatchString(body) {
		t.Fatalf("%d %s", status, body)
	}
	// QR invitations need a reachable URL.
	if _, body := h.Call(t, "remoteConnection/create", `{}`); body != `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":false,"error":{"code":"remote-connection/unavailable","message":"Configure a reachable, trusted URL before signing in remotely.","details":{"reason":"unreachable-host"}}}}` {
		t.Fatal(body)
	}
	if _, body := h.Call(t, "remoteConnection/cancel", `{"id":"x"}`); body != gatewaytest.Value(`"replaced"`) {
		t.Fatal(body)
	}
	if _, body := h.Call(t, "remoteConnection/pairingRequests", `{}`); body != gatewaytest.Value(`{"requests":[],"pollIntervalMs":2000}`) {
		t.Fatal(body)
	}
	if _, body := h.Call(t, "remoteConnection/decidePairing", `{"id":"x","decision":"allow"}`); body != gatewaytest.Value(`"unavailable"`) {
		t.Fatal(body)
	}
}
