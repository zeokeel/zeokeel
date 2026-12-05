// Port of DSH packages/host/authentication-token/tests/browser-auth.host.spec.ts.

package authenticationtoken

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

func useClock(t *testing.T, at int64) *int64 {
	t.Helper()
	current := at
	previous := now
	now = func() int64 { return current }
	t.Cleanup(func() { now = previous })
	return &current
}

func signedBodyCookie(t *testing.T, store *RecordCredentials, name, body string) string {
	t.Helper()
	payload, _ := payloadMap(store.record.Payload)
	secret, _ := base64.RawURLEncoding.DecodeString(payload["secret"].(string))
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(body))
	return name + "=v1." + body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func signedCookie(t *testing.T, store *RecordCredentials, name string, payload any) string {
	t.Helper()
	var raw []byte
	if text, ok := payload.(string); ok {
		raw = []byte(text)
	} else {
		raw, _ = json.Marshal(payload)
	}
	return signedBodyCookie(t, store, name, base64.RawURLEncoding.EncodeToString(raw))
}

func createAuth(t *testing.T, store *RecordCredentials, maxAgeDays int64, owner any) *BrowserAuth {
	t.Helper()
	if owner == nil {
		owner = new(int)
	}
	auth, err := CreateBrowserAuth(owner, store, maxAgeDays)
	if err != nil {
		t.Fatal(err)
	}
	return auth
}

func indexRequest(target, authority, cookie, method string) *ConnectionIndexRequest {
	if method == "" {
		method = http.MethodGet
	}
	headers := http.Header{"Host": {authority}}
	if cookie != "" {
		headers.Set("Cookie", cookie)
	}
	return &ConnectionIndexRequest{Method: method, URL: target, Headers: headers}
}

type exchanged struct {
	cookie    string
	launchURL string
	recorder  *httptest.ResponseRecorder
}

func exchange(t *testing.T, auth *BrowserAuth, authority string, secure bool, cookie string) exchanged {
	t.Helper()
	launchURL, _ := auth.AuthenticatedURL("http://" + authority)
	target, _ := url.Parse(launchURL)
	recorder := httptest.NewRecorder()
	if auth.AuthorizeIndex(indexRequest(target.RequestURI(), authority, cookie, ""), recorder, secure) {
		t.Fatal("token exchange returned true")
	}
	cookies := recorder.Header().Values("Set-Cookie")
	if len(cookies) == 0 {
		t.Fatalf("token exchange did not set a cookie (status %d)", recorder.Code)
	}
	return exchanged{cookie: strings.SplitN(cookies[0], ";", 2)[0], launchURL: launchURL, recorder: recorder}
}

func cookieNameOf(pair string) string { return pair[:strings.IndexByte(pair, '=')] }

func expired(pair string, secure bool) string {
	out := cookieNameOf(pair) + "=; Max-Age=0; Path=/; Expires=Thu, 01 Jan 1970 00:00:00 GMT; HttpOnly; SameSite=Strict"
	if secure {
		out += "; Secure"
	}
	return out
}

func TestRefusesARequestWithoutAURLBeforePublishingAnAPIOperator(t *testing.T) {
	auth := createAuth(t, &RecordCredentials{}, 30, nil)
	published := false
	recorder := httptest.NewRecorder()
	err := auth.AuthorizeConnect(&ConnectionIndexRequest{Method: "GET", Headers: http.Header{"Host": {"localhost"}}}, recorder, false, func(string) (webserver.PeerID, error) {
		published = true
		return "api-operator", nil
	})
	if err != nil || published || recorder.Code != 401 || recorder.Body.String() != unauthorizedBody ||
		recorder.Header().Get("Cache-Control") != "no-store" || recorder.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("got %d %q %v", recorder.Code, recorder.Body.String(), recorder.Header())
	}
}

func TestSignsThePublishedIDAndRejectsBrowserConfusionTamperingAudienceMismatchAndExpiry(t *testing.T) {
	clock := useClock(t, time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC).UnixMilli())
	store := &RecordCredentials{}
	auth := createAuth(t, store, 30, nil)
	authority := "127.0.0.1:3080"
	issuedAt := *clock
	var interactionsSeen []string
	recorder := httptest.NewRecorder()
	launch, _ := auth.AuthenticatedURL("http://" + authority + "/connect")
	target, _ := url.Parse(launch)
	if err := auth.AuthorizeConnect(indexRequest(target.RequestURI(), authority, "", ""), recorder, false, func(interactions string) (webserver.PeerID, error) {
		interactionsSeen = append(interactionsSeen, interactions)
		return "api-operator", nil
	}); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != 302 || recorder.Header().Get("Location") != "./api/remote.mux" || strings.Join(interactionsSeen, ",") != "none" {
		t.Fatalf("got %d %v %v", recorder.Code, recorder.Header(), interactionsSeen)
	}
	cookie := strings.SplitN(recorder.Header().Get("Set-Cookie"), ";", 2)[0]
	name, value, _ := strings.Cut(cookie, "=")
	body, _ := base64.RawURLEncoding.DecodeString(strings.Split(value, ".")[1])
	want := fmt.Sprintf(`{"version":2,"authority":%q,"id":"api-operator","issuedAt":%d,"expiresAt":%d}`, authority, issuedAt, issuedAt+30*86_400_000)
	if string(body) != want {
		t.Fatalf("payload %s", body)
	}
	api := func(authority, cookie string, secure bool) (webserver.PeerID, bool) {
		return auth.AuthenticateAPI(indexRequest("/", authority, cookie, ""), secure)
	}
	if id, ok := api(authority, cookie, false); !ok || id != "api-operator" {
		t.Fatal("API cookie rejected")
	}
	if auth.IsAuthenticated(indexRequest("/", authority, cookie, ""), false) {
		t.Fatal("API cookie authenticated a browser")
	}
	if _, ok := api(authority, exchange(t, auth, authority, false, "").cookie, false); ok {
		t.Fatal("browser cookie authenticated an API operator")
	}
	if auth.IsAuthenticated(indexRequest("/", authority, strings.Replace(cookie, "=v2.", "=v1.", 1), ""), false) {
		t.Fatal("version confusion accepted")
	}
	for _, row := range []struct {
		authority, cookie string
		secure            bool
	}{
		{authority, cookie[:len(cookie)-1] + "!", false},
		{"localhost:3080", cookie, false},
		{"127.0.0.1:3081", cookie, false},
		{authority, cookie, true},
	} {
		if _, ok := api(row.authority, row.cookie, row.secure); ok {
			t.Fatalf("accepted %+v", row)
		}
	}
	payload := map[string]any{"version": 2, "authority": authority, "id": "api-operator", "issuedAt": issuedAt, "expiresAt": issuedAt + 30*86_400_000}
	with := func(key string, value any) map[string]any {
		out := map[string]any{}
		for k, v := range payload {
			out[k] = v
		}
		if value == nil {
			delete(out, key)
		} else {
			out[key] = value
		}
		return out
	}
	for _, invalid := range []map[string]any{
		with("version", 3), with("authority", "localhost:3080"), with("id", ""), with("id", 42), with("id", nil),
		with("issuedAt", issuedAt+1), with("issuedAt", 0.5), with("expiresAt", "later"), with("expiresAt", issuedAt-1),
	} {
		invalidCookie := strings.Replace(signedCookie(t, store, name, invalid), "=v1.", "=v2.", 1)
		if _, ok := api(authority, invalidCookie, false); ok {
			t.Fatalf("accepted %v", invalid)
		}
		if auth.IsAuthenticated(indexRequest("/", authority, invalidCookie, ""), false) {
			t.Fatalf("browser accepted %v", invalid)
		}
	}
	shorter := createAuth(t, store, 1, nil)
	if _, ok := shorter.AuthenticateAPI(indexRequest("/", authority, cookie, ""), false); ok {
		t.Fatal("longer lifetime accepted")
	}
	*clock = issuedAt + 30*86_400_000
	if _, ok := api(authority, cookie, false); ok {
		t.Fatal("expired cookie accepted")
	}
}

func TestMintsOneProcessTokenAndAPersistentAuthorityBoundCookie(t *testing.T) {
	store := &RecordCredentials{}
	owner := new(int)
	first := createAuth(t, store, 30, owner)
	login := exchange(t, first, "127.0.0.1:3080", false, "")
	h := login.recorder.Header()
	if login.recorder.Code != 303 || h.Get("Cache-Control") != "no-store" || h.Get("Location") != "./" || h.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("got %d %v", login.recorder.Code, h)
	}
	setCookie := h.Get("Set-Cookie")
	if !regexp.MustCompile(`; Max-Age=2592000; Path=/; Expires=.*; HttpOnly; SameSite=Strict$`).MatchString(setCookie) || strings.Contains(setCookie, "Secure") {
		t.Fatalf("cookie %q", setCookie)
	}
	ok := func(auth *BrowserAuth, authority, cookie string) bool {
		return auth.IsAuthenticated(indexRequest("/", authority, cookie, ""), false)
	}
	if !ok(first, "127.0.0.1:3080", login.cookie) || first.IsAuthenticated(&ConnectionTrustRequest{Headers: http.Header{}}, false) ||
		ok(first, "localhost:3080", login.cookie) || ok(first, "127.0.0.1:3081", login.cookie) {
		t.Fatal("authority binding broken")
	}
	reloaded := createAuth(t, store, 30, owner)
	if again, _ := reloaded.AuthenticatedURL("http://127.0.0.1:3080"); again != login.launchURL || !ok(reloaded, "127.0.0.1:3080", login.cookie) {
		t.Fatalf("reload changed the launch token: %s vs %s", again, login.launchURL)
	}
	restarted := createAuth(t, store, 30, nil)
	restartedURL, _ := restarted.AuthenticatedURL("http://127.0.0.1:3080")
	if restartedURL == login.launchURL || !ok(restarted, "127.0.0.1:3080", login.cookie) {
		t.Fatal("restart kept the token or lost the secret")
	}
	stale, _ := url.Parse(login.launchURL)
	recorder := httptest.NewRecorder()
	if restarted.AuthorizeIndex(indexRequest(stale.RequestURI(), "127.0.0.1:3080", login.cookie, ""), recorder, false) {
		t.Fatal("stale token served the index")
	}
	if recorder.Code != 303 || recorder.Header().Get("Location") != "./" || recorder.Header().Get("Set-Cookie") != "" {
		t.Fatalf("got %d %v", recorder.Code, recorder.Header())
	}
}

func TestKeepsHTTPSPort443DistinctFromHTTPPort80WithOneSigningSecret(t *testing.T) {
	auth := createAuth(t, &RecordCredentials{}, 30, nil)
	plain := exchange(t, auth, "harness.example", false, "")
	tls := exchange(t, auth, "harness.example", true, "")
	check := func(authority, cookie string, secure, want bool) {
		if auth.IsAuthenticated(indexRequest("/", authority, cookie, ""), secure) != want {
			t.Fatalf("%s %v want %v", authority, secure, want)
		}
	}
	check("harness.example", plain.cookie, true, false)
	check("harness.example", tls.cookie, true, true)
	check("harness.example:443", tls.cookie, true, true)
	check("harness.example", tls.cookie, false, false)
}

func TestRejectsHTTPCookieReplayAfterEnablingTLSOnTheSameAuthority(t *testing.T) {
	store := &RecordCredentials{}
	authority := "harness.example:3080"
	plain := exchange(t, createAuth(t, store, 30, nil), authority, false, "")
	restarted := createAuth(t, store, 30, nil)
	denied := httptest.NewRecorder()
	if restarted.AuthorizeIndex(indexRequest("/", authority, plain.cookie, ""), denied, true) || denied.Code != 401 {
		t.Fatalf("got %d", denied.Code)
	}
	tls := exchange(t, restarted, authority, true, "")
	if !strings.Contains(tls.recorder.Header().Get("Set-Cookie"), "; Secure") {
		t.Fatal("Secure missing")
	}
	if !restarted.IsAuthenticated(indexRequest("/", authority, tls.cookie, ""), true) || restarted.IsAuthenticated(indexRequest("/", authority, tls.cookie, ""), false) {
		t.Fatal("TLS cookie scope broken")
	}
	mixed := cookieNameOf(tls.cookie) + "=" + plain.cookie[strings.IndexByte(plain.cookie, '=')+1:]
	if restarted.IsAuthenticated(indexRequest("/", authority, mixed, ""), true) {
		t.Fatal("HTTP value accepted under the TLS name")
	}
}

func TestPreservesTheCallerAuthorityAndMountWhileAddingOnlyThisProcessToken(t *testing.T) {
	auth := createAuth(t, &RecordCredentials{}, 30, nil)
	raw, _ := auth.AuthenticatedURL("https://gateway.example/tools/dsh/")
	mounted, _ := url.Parse(raw)
	if mounted.Scheme+"://"+mounted.Host != "https://gateway.example" || mounted.Path != "/tools/dsh/" || len(mounted.Query()) != 1 {
		t.Fatalf("mounted %s", raw)
	}
	raw, _ = auth.AuthenticatedURL("http://127.0.0.1:3080/")
	loopback, _ := url.Parse(raw)
	if loopback.Path != "/" || loopback.Query().Get("token") != mounted.Query().Get("token") {
		t.Fatalf("loopback %s", raw)
	}
	raw, _ = auth.AuthenticatedURL("http://localhost:3080/mount/?other=1")
	if !regexp.MustCompile(`^http://localhost:3080/mount/\?other=1&token=[A-Za-z0-9_-]{43}$`).MatchString(raw) {
		t.Fatalf("order %s", raw)
	}
	recorder := httptest.NewRecorder()
	auth.AuthorizeIndex(indexRequest("/?token="+mounted.Query().Get("token"), "gateway.example", "", ""), recorder, false)
	cookie := strings.SplitN(recorder.Header().Get("Set-Cookie"), ";", 2)[0]
	if !auth.IsAuthenticated(indexRequest("/", "gateway.example", cookie, ""), false) {
		t.Fatal("mount exchange cookie rejected")
	}
}

func TestAcceptsTheCookieForIndexServingAndGivesEveryUnauthenticatedRequestOneResponse(t *testing.T) {
	auth := createAuth(t, &RecordCredentials{}, 30, nil)
	login := exchange(t, auth, "127.0.0.1:3080", false, "")
	allowed := httptest.NewRecorder()
	if !auth.AuthorizeIndex(indexRequest("/index.html", "127.0.0.1:3080", login.cookie, ""), allowed, false) || len(allowed.Header()) != 0 {
		t.Fatal("cookie not accepted for the index")
	}
	launch, _ := auth.AuthenticatedURL("http://127.0.0.1:3080")
	launchTarget, _ := url.Parse(launch)
	for _, candidate := range []*ConnectionIndexRequest{
		indexRequest("/", "127.0.0.1:3080", "", ""),
		indexRequest("/?token=wrong", "127.0.0.1:3080", "", ""),
		indexRequest("/?token=wrong&token=again", "127.0.0.1:3080", "", ""),
		indexRequest("/index.html?token=wrong", "127.0.0.1:3080", "", ""),
		indexRequest(launchTarget.RequestURI(), "127.0.0.1:3080", "", "HEAD"),
	} {
		denied := httptest.NewRecorder()
		if auth.AuthorizeIndex(candidate, denied, false) || denied.Code != 401 ||
			denied.Header().Get("Cache-Control") != "no-store" || denied.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Fatalf("%s: %d %v", candidate.URL, denied.Code, denied.Header())
		}
		wantBody := unauthorizedBody
		if candidate.Method == "HEAD" {
			wantBody = ""
		}
		if denied.Body.String() != wantBody {
			t.Fatalf("%s: body %q", candidate.URL, denied.Body.String())
		}
	}
}

func TestRejectsTamperingExpiryFutureIssuanceAndALongerLifetimeThanConfigured(t *testing.T) {
	clock := useClock(t, time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC).UnixMilli())
	store := &RecordCredentials{}
	auth := createAuth(t, store, 30, nil)
	cookie := exchange(t, auth, "127.0.0.1:3080", false, "").cookie
	name, value, _ := strings.Cut(cookie, "=")
	rejected := func(request *ConnectionTrustRequest) {
		t.Helper()
		if auth.IsAuthenticated(request, false) {
			t.Fatalf("accepted %v", request.Headers)
		}
	}
	for _, bad := range []string{name + "=broken", name + "=" + value[:len(value)-1] + "x", name + "=%", signedBodyCookie(t, store, name, "a")} {
		rejected(indexRequest("/", "127.0.0.1:3080", bad, ""))
	}
	rejected(&ConnectionTrustRequest{Headers: http.Header{}})
	rejected(&ConnectionTrustRequest{Headers: http.Header{"Host": {"bad host"}, "Cookie": {cookie}}})
	rejected(&ConnectionTrustRequest{Headers: http.Header{"Host": {"127.0.0.1:3080"}}})
	n := *clock
	for _, payload := range []any{
		"not json", nil,
		map[string]any{"version": 2, "authority": "127.0.0.1:3080", "issuedAt": n, "expiresAt": n + 1000},
		map[string]any{"version": 1, "authority": 42, "issuedAt": n, "expiresAt": n + 1000},
		map[string]any{"version": 1, "authority": "127.0.0.1:3080", "issuedAt": "now", "expiresAt": n + 1000},
		map[string]any{"version": 1, "authority": "127.0.0.1:3080", "issuedAt": n, "expiresAt": "later"},
	} {
		rejected(indexRequest("/", "127.0.0.1:3080", signedCookie(t, store, name, payload), ""))
	}
	if createAuth(t, store, 1, nil).IsAuthenticated(indexRequest("/", "127.0.0.1:3080", cookie, ""), false) {
		t.Fatal("longer lifetime accepted")
	}
	*clock = time.Date(2026, 9, 24, 0, 0, 0, 0, time.UTC).UnixMilli()
	rejected(indexRequest("/", "127.0.0.1:3080", cookie, ""))
	*clock = time.Date(2026, 8, 23, 0, 0, 0, 0, time.UTC).UnixMilli()
	rejected(indexRequest("/", "127.0.0.1:3080", cookie, ""))
}

func signedInPorts(t *testing.T, auth *BrowserAuth, clock *int64, startPort, count int) []string {
	out := make([]string, count)
	for i := range count {
		*clock += 1000
		out[i] = exchange(t, auth, fmt.Sprintf("127.0.0.1:%d", startPort+i), false, "").cookie
	}
	return out
}

func TestExpiresAllButThe16MostRecentlyIssuedCookiesOfOtherPortsWhenItSignsIn(t *testing.T) {
	clock := useClock(t, time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC).UnixMilli())
	auth := createAuth(t, &RecordCredentials{}, 30, nil)
	previous := exchange(t, auth, "127.0.0.1:3080", false, "").cookie
	others := signedInPorts(t, auth, clock, 40_000, 19)
	*clock += 1000
	within := exchange(t, auth, "127.0.0.1:3080", false, strings.Join(append([]string{previous}, others[3:]...), "; "))
	if len(within.recorder.Header().Values("Set-Cookie")) != 1 {
		t.Fatal("expired cookies within the limit")
	}
	reversed := make([]string, len(others))
	for i := range others {
		reversed[len(others)-1-i] = others[i]
	}
	crowdedHeader := append([]string{"theme=dark"}, reversed...)
	crowdedHeader = append(crowdedHeader, previous, "dsh-auth-fixture=signed", "flag")
	crowded := exchange(t, auth, "127.0.0.1:3080", false, strings.Join(crowdedHeader, "; "))
	cookies := crowded.recorder.Header().Values("Set-Cookie")
	if len(cookies) != 4 || !regexp.MustCompile(`^`+regexp.QuoteMeta(cookieNameOf(previous))+`=v1\..*; Max-Age=2592000; Path=/; `).MatchString(cookies[0]) ||
		cookies[1] != expired(others[2], false) || cookies[2] != expired(others[1], false) || cookies[3] != expired(others[0], false) {
		t.Fatalf("cookies %q", cookies)
	}
	if !auth.IsAuthenticated(indexRequest("/", "127.0.0.1:3080", crowded.cookie, ""), false) {
		t.Fatal("crowded sign-in cookie rejected")
	}
	tls := exchange(t, auth, "127.0.0.1:3080", true, strings.Join(others[:17], "; "))
	if got := tls.recorder.Header().Values("Set-Cookie")[1:]; len(got) != 1 || got[0] != expired(others[0], true) {
		t.Fatalf("tls %q", got)
	}
}

func TestOrdersOtherPortsByTheIssueTimeTheirCookiesClaimUnreadableValuesFirst(t *testing.T) {
	clock := useClock(t, time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC).UnixMilli())
	elsewhere := signedInPorts(t, createAuth(t, &RecordCredentials{}, 30, nil), clock, 41_000, 16)
	auth := createAuth(t, &RecordCredentials{}, 30, nil)
	claim := func(payload any) string {
		raw, _ := json.Marshal(payload)
		return "v1." + base64.RawURLEncoding.EncodeToString(raw) + ".unverified"
	}
	values := []string{
		"broken", "v1.%.unverified", "v1." + base64.RawURLEncoding.EncodeToString([]byte("not json")) + ".unverified",
		claim(nil), claim(map[string]any{"issuedAt": "now"}), "v1." + base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"issuedAt":%d.5}`, *clock))) + ".unverified",
	}
	unreadable := make([]string, len(values))
	for i, value := range values {
		unreadable[i] = cookieNameOf(exchange(t, auth, fmt.Sprintf("127.0.0.1:%d", 42_000+i), false, "").cookie) + "=" + value
	}
	repeated := cookieNameOf(elsewhere[0]) + "=" + claim(map[string]any{"issuedAt": *clock + 60_000})
	signedIn := exchange(t, auth, "127.0.0.1:3080", false, strings.Join(append(append([]string{}, unreadable...), elsewhere...), "; "))
	got := signedIn.recorder.Header().Values("Set-Cookie")[1:]
	if len(got) != len(unreadable) {
		t.Fatalf("got %q", got)
	}
	for i, pair := range unreadable {
		if got[i] != expired(pair, false) {
			t.Fatalf("%d: %q", i, got[i])
		}
	}
	header := append(append([]string{unreadable[0]}, elsewhere...), repeated)
	repeatedName := exchange(t, auth, "127.0.0.1:3080", false, strings.Join(header, "; "))
	if got := repeatedName.recorder.Header().Values("Set-Cookie")[1:]; len(got) != 1 || got[0] != expired(unreadable[0], false) {
		t.Fatalf("repeated %q", got)
	}
}

func TestLoadsOneSecretPerActivationAndReplacesItAfterDeletionOnTheNextActivation(t *testing.T) {
	store := &RecordCredentials{}
	auth := createAuth(t, store, 30, nil)
	first := exchange(t, auth, "127.0.0.1:3080", false, "")
	if store.modifies != 1 {
		t.Fatalf("modifies %d", store.modifies)
	}
	store.deleteRecord()
	if !auth.IsAuthenticated(indexRequest("/", "127.0.0.1:3080", first.cookie, ""), false) {
		t.Fatal("activation lost its secret")
	}
	same := exchange(t, auth, "127.0.0.1:3080", false, "")
	if !auth.IsAuthenticated(indexRequest("/", "127.0.0.1:3080", same.cookie, ""), false) || store.modifies != 1 {
		t.Fatal("same activation changed")
	}
	reactivated := createAuth(t, store, 30, nil)
	second := exchange(t, reactivated, "127.0.0.1:3080", false, "")
	if second.cookie == first.cookie || reactivated.IsAuthenticated(indexRequest("/", "127.0.0.1:3080", first.cookie, ""), false) ||
		!reactivated.IsAuthenticated(indexRequest("/", "127.0.0.1:3080", second.cookie, ""), false) || store.modifies != 2 {
		t.Fatal("reactivation did not replace the secret")
	}
}

func TestFailsLoudOnAnInvalidOwnerRecordInsteadOfReplacingIt(t *testing.T) {
	for _, row := range []struct {
		store *RecordCredentials
		days  int64
		want  string
	}{
		{&RecordCredentials{record: &CredentialRecord{Kind: "api-key", Key: "not-a-cookie-secret"}}, 30, "host-authentication-token: browser-session credential record has an unsupported format"},
		{&RecordCredentials{record: &CredentialRecord{Kind: "grant", Payload: map[string]any{"version": 1, "secret": "short"}}}, 30, "host-authentication-token: browser-session credential record has an invalid secret"},
		{&RecordCredentials{record: &CredentialRecord{Kind: "grant", Payload: map[string]any{"version": 1, "secret": 42}}}, 30, "host-authentication-token: browser-session credential record has an invalid secret"},
		{&RecordCredentials{discardWrites: true}, 30, "host-authentication-token: browser-session credential record was not created"},
		{&RecordCredentials{}, math.MaxInt64 / 2, "host-authentication-token: cookieMaxAgeDays exceeds the safe timestamp range"},
	} {
		if _, err := CreateBrowserAuth(new(int), row.store, row.days); err == nil || err.Error() != row.want {
			t.Fatalf("want %q, got %v", row.want, err)
		}
	}
}
