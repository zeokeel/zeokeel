// Port of DSH packages/client/remote-connection/tests/remote-auth.host.spec.ts:
// Remote browser credentials retain their own durable key and fixed
// authority-scoped expiry.

package remoteconnection

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

const testDay = 86_400_000

// grantRecord is one well-formed Remote credential record.
func grantRecord(secret string) *credentials.CredentialRecord {
	return &credentials.CredentialRecord{
		Kind: credentials.KindGrant,
		Payload: &credentials.OrderedObject{Fields: []credentials.OrderedField{
			{Key: "version", Value: 1},
			{Key: "secret", Value: secret},
		}},
	}
}

func randomSecret() string {
	raw := make([]byte, remoteAuthSecretBytes)
	_, _ = rand.Read(raw)
	return encodeBase64URL(raw)
}

// issued is one Set-Cookie's parts.
type issued struct {
	setCookie string
	pair      string
	name      string
}

func issue(t *testing.T, auth *RemoteBrowserAuth, host string, secure bool) issued {
	t.Helper()
	setCookie, ok := auth.CreateSessionCookie(trustRequestFor(host), secure)
	if !ok {
		t.Fatalf("expected %q to identify an audience", host)
	}
	pair := strings.SplitN(setCookie, ";", 2)[0]
	return issued{setCookie: setCookie, pair: pair, name: pair[:strings.Index(pair, "=")]}
}

func trustRequestFor(host string) *connection.ConnectionTrustRequest {
	return &connection.ConnectionTrustRequest{Headers: http.Header{"Host": {host}}}
}

func cookieRequest(host, cookie string) *connection.ConnectionTrustRequest {
	return &connection.ConnectionTrustRequest{Headers: http.Header{"Host": {host}, "Cookie": {cookie}}}
}

// signWith signs one raw body the way the issuer does.
func signWith(secret []byte, name, body string) string {
	signed := "v1." + body
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(signed))
	return name + "=" + signed + "." + encodeBase64URL(mac.Sum(nil))
}

func storeSecret(t *testing.T, store *memoryStore) []byte {
	t.Helper()
	secret, err := readSecret(store.record())
	if err != nil || secret == nil {
		t.Fatalf("stored secret: %v", err)
	}
	return secret
}

func signedPayload(t *testing.T, store *memoryStore, name string, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return signWith(storeSecret(t, store), name, encodeBase64URL(encoded))
}

func TestRemoteBrowserAuthReusesTheDurableKey(t *testing.T) {
	store := newMemoryStore()
	first, err := CreateRemoteBrowserAuth(store, 30)
	if err != nil {
		t.Fatal(err)
	}
	firstCookie := issue(t, first, "remote.example", false)
	if !strings.Contains(firstCookie.setCookie, "; Max-Age=2592000; Path=/; Expires=") ||
		!strings.HasSuffix(firstCookie.setCookie, "; HttpOnly; SameSite=Strict") {
		t.Fatalf("attributes: %s", firstCookie.setCookie)
	}
	if !strings.HasPrefix(firstCookie.pair, "dsh-remote-") || !strings.Contains(firstCookie.pair, "=v1.") {
		t.Fatalf("cookie: %s", firstCookie.pair)
	}
	record := store.record()
	if record == nil || record.Kind != "grant" {
		t.Fatalf("record: %+v", record)
	}
	if version, _ := record.Payload.(*credentials.OrderedObject).Get("version"); version != 1 {
		t.Fatalf("version: %v", version)
	}
	saved := storeSecret(t, store)
	restarted, err := CreateRemoteBrowserAuth(store, 30)
	if err != nil {
		t.Fatal(err)
	}
	if !restarted.IsAuthenticated(cookieRequest("remote.example", firstCookie.pair), false) {
		t.Fatal("restarted instance rejected its own credential")
	}
	if string(storeSecret(t, store)) != string(saved) {
		t.Fatal("restart replaced the stored key")
	}
	if store.modifyCount() != 2 || store.writeCount() != 1 {
		t.Fatalf("modifies %d writes %d", store.modifyCount(), store.writeCount())
	}
	keys := store.touchedKeys()
	if len(keys) != 2 || keys[0] != remoteAuthRecordKey || keys[1] != remoteAuthRecordKey {
		t.Fatalf("keys: %v", keys)
	}
}

func TestRemoteBrowserAuthAtomicallyCommittedKeyWins(t *testing.T) {
	store := newMemoryStore()
	var wg sync.WaitGroup
	created := make([]*RemoteBrowserAuth, 2)
	errors := make([]error, 2)
	for i := range created {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			created[index], errors[index] = CreateRemoteBrowserAuth(store, 30)
		}(i)
	}
	wg.Wait()
	for _, err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	if store.writeCount() != 1 {
		t.Fatalf("writes: %d", store.writeCount())
	}
	cookie := issue(t, created[0], "remote.example", false)
	if !created[1].IsAuthenticated(cookieRequest("remote.example", cookie.pair), false) {
		t.Fatal("the overlapping instance did not adopt the committed key")
	}

	// A store that reports the record another activation committed, after
	// running this activation's mutation against nothing.
	committed := randomSecret()
	competing := newMemoryStore()
	competing.forceReturn = grantRecord(committed)
	winner, err := CreateRemoteBrowserAuth(newMemoryStore(grantRecord(committed)), 30)
	if err != nil {
		t.Fatal(err)
	}
	loser, err := CreateRemoteBrowserAuth(competing, 30)
	if err != nil {
		t.Fatal(err)
	}
	if !winner.IsAuthenticated(cookieRequest("remote.example", issue(t, loser, "remote.example", false).pair), false) {
		t.Fatal("the loser issued a cookie under its own ephemeral key")
	}
}

// TestRemoteBrowserAuthOverlappingCreationAdoptsTheCommittedKey widens the
// read→commit window of one activation deterministically: the store's record
// hook runs exactly between reading the current record and committing the
// mutation, so the overlapping activation always commits first. The activation
// that lost the race must adopt that key instead of overwriting it.
func TestRemoteBrowserAuthOverlappingCreationAdoptsTheCommittedKey(t *testing.T) {
	store := newMemoryStore()
	var mu sync.Mutex
	reads := 0
	release := make(chan struct{})
	store.hook = func() {
		mu.Lock()
		reads++
		position := reads
		mu.Unlock()
		if position == 1 {
			// Hold the first activation inside the read→commit window until the
			// overlapping one has committed.
			<-release
			return
		}
		close(release)
	}
	var wg sync.WaitGroup
	created := make([]*RemoteBrowserAuth, 2)
	for i := range created {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			auth, err := CreateRemoteBrowserAuth(store, 30)
			if err != nil {
				t.Error(err)
				return
			}
			created[index] = auth
		}(i)
	}
	wg.Wait()
	if created[0] == nil || created[1] == nil {
		t.Fatal("an overlapping activation failed")
	}
	if store.writeCount() != 1 {
		t.Fatalf("writes: %d", store.writeCount())
	}
	cookie := issue(t, created[0], "remote.example", false)
	if !created[1].IsAuthenticated(cookieRequest("remote.example", cookie.pair), false) {
		t.Fatal("the activation that lost the race kept its own ephemeral key")
	}
}

func TestRemoteBrowserAuthKeepsTheAbsoluteExpiry(t *testing.T) {
	now := int64(1_760_000_000_000)
	store := newMemoryStore()
	auth, err := CreateRemoteBrowserAuth(store, 1)
	if err != nil {
		t.Fatal(err)
	}
	auth.now = func() int64 { return now }
	cookie := issue(t, auth, "remote.example", false)
	wantExpires := "Expires=" + httpTimeAt(now+testDay)
	if !strings.Contains(cookie.setCookie, wantExpires) {
		t.Fatalf("expires: %s", cookie.setCookie)
	}
	body := strings.Split(cookie.pair, ".")[1]
	decoded, ok := decodeBase64URL(body)
	if !ok {
		t.Fatalf("body: %s", body)
	}
	if string(decoded) != `{"version":1,"authority":"http://remote.example","issuedAt":1760000000000,"expiresAt":1760086400000}` {
		t.Fatalf("payload: %s", decoded)
	}
	clock := now + testDay/2
	auth.now = func() int64 { return clock }
	restarted, err := CreateRemoteBrowserAuth(store, 1)
	if err != nil {
		t.Fatal(err)
	}
	restarted.now = func() int64 { return clock }
	request := cookieRequest("remote.example", cookie.pair)
	if !restarted.IsAuthenticated(request, false) {
		t.Fatal("mid-life credential rejected")
	}
	clock = now + testDay - 1
	if !restarted.IsAuthenticated(request, false) {
		t.Fatal("credential rejected one millisecond before expiry")
	}
	clock = now + testDay
	if restarted.IsAuthenticated(request, false) {
		t.Fatal("expired credential accepted")
	}
}

func TestRemoteBrowserAuthBindsAudienceToSchemeAndHost(t *testing.T) {
	auth, err := CreateRemoteBrowserAuth(newMemoryStore(), 30)
	if err != nil {
		t.Fatal(err)
	}
	plain := issue(t, auth, "Remote.Example:80", false)
	secure := issue(t, auth, "Remote.Example:443", true)
	if !auth.IsAuthenticated(cookieRequest("remote.example", plain.pair), false) {
		t.Fatal("normalized HTTP credential rejected")
	}
	if !auth.IsAuthenticated(&connection.ConnectionTrustRequest{Headers: http.Header{
		"Host": {"REMOTE.EXAMPLE:443"}, "Cookie": {secure.pair},
	}}, true) {
		t.Fatal("normalized HTTPS credential rejected")
	}
	if !strings.HasSuffix(secure.setCookie, "; Secure") {
		t.Fatalf("secure attribute: %s", secure.setCookie)
	}
	if secure.name == plain.name {
		t.Fatal("HTTP and HTTPS share one cookie name")
	}
	for _, host := range []string{"other.example", "remote.example:8080"} {
		if auth.IsAuthenticated(cookieRequest(host, plain.pair), false) {
			t.Fatalf("%s accepted another authority's cookie", host)
		}
	}
	if auth.IsAuthenticated(cookieRequest("remote.example", plain.pair), true) {
		t.Fatal("HTTP credential accepted over HTTPS")
	}
	if auth.IsAuthenticated(cookieRequest("remote.example", strings.Replace(plain.pair, plain.name, secure.name, 1)), true) {
		t.Fatal("renamed credential accepted")
	}
	ipv6 := issue(t, auth, "[::1]:3080", false)
	if !auth.IsAuthenticated(cookieRequest("[0:0:0:0:0:0:0:1]:3080", ipv6.pair), false) {
		t.Fatal("IPv6 credential not bound to its compressed authority")
	}
}

func TestRemoteBrowserAuthRejectsAmbiguousCookies(t *testing.T) {
	auth, err := CreateRemoteBrowserAuth(newMemoryStore(), 30)
	if err != nil {
		t.Fatal(err)
	}
	cookie := issue(t, auth, "remote.example", false)
	if !auth.IsAuthenticated(cookieRequest("remote.example", "unrelated=value; "+cookie.pair+"; ignored"), false) {
		t.Fatal("unrelated cookies broke an authentic credential")
	}
	for _, value := range []string{
		cookie.pair + "; " + cookie.pair,
		cookie.name + "=; " + cookie.pair,
		cookie.pair + "; " + cookie.name + "=invalid",
		"unrelated=value",
	} {
		if auth.IsAuthenticated(cookieRequest("remote.example", value), false) {
			t.Fatalf("accepted %q", value)
		}
	}
	if auth.IsAuthenticated(&connection.ConnectionTrustRequest{Headers: http.Header{"Host": {"remote.example"}}}, false) {
		t.Fatal("accepted a request with no Cookie header")
	}
}

func TestRemoteBrowserAuthRefusesNonAuthorityHosts(t *testing.T) {
	auth, err := CreateRemoteBrowserAuth(newMemoryStore(), 30)
	if err != nil {
		t.Fatal(err)
	}
	cookie := issue(t, auth, "remote.example", false)
	for _, host := range []string{
		"", "remote.example/path", "remote.example?x", "remote.example#x",
		"user@remote.example", " remote.example", "remote.example\\path", "[::1",
	} {
		if _, ok := auth.CreateSessionCookie(trustRequestFor(host), false); ok {
			t.Fatalf("issued for %q", host)
		}
		if auth.IsAuthenticated(cookieRequest(host, cookie.pair), false) {
			t.Fatalf("accepted %q", host)
		}
	}
	if _, ok := auth.CreateSessionCookie(&connection.ConnectionTrustRequest{Headers: http.Header{}}, false); ok {
		t.Fatal("issued without a Host header")
	}
	if auth.IsAuthenticated(&connection.ConnectionTrustRequest{Headers: http.Header{"Cookie": {cookie.pair}}}, false) {
		t.Fatal("authenticated without a Host header")
	}
}

func TestRemoteBrowserAuthRejectsTampering(t *testing.T) {
	store := newMemoryStore()
	auth, err := CreateRemoteBrowserAuth(store, 30)
	if err != nil {
		t.Fatal(err)
	}
	cookie := issue(t, auth, "remote.example", false)
	name, pair := cookie.name, cookie.pair
	for _, value := range []string{
		pair + "!",
		strings.Replace(pair, "=v1.", "=v2.", 1),
		pair + ".extra",
		name + "=v1",
		name + "=v1.e30",
		name + "=v1.e30.AA",
		name + "=v1.e30.",
		pair + "=",
		strings.Replace(pair, "=v1.", "=v1.x", 1),
		signWith(storeSecret(t, store), name, "a"),
		signWith(storeSecret(t, store), name, "e30="),
		signWith(storeSecret(t, store), name, "e31"),
		signWith(storeSecret(t, store), name, encodeBase64URL([]byte("not JSON"))),
	} {
		if auth.IsAuthenticated(cookieRequest("remote.example", value), false) {
			t.Fatalf("accepted %q", value)
		}
	}
	other, err := CreateRemoteBrowserAuth(newMemoryStore(), 30)
	if err != nil {
		t.Fatal(err)
	}
	if other.IsAuthenticated(cookieRequest("remote.example", pair), false) {
		t.Fatal("a different signing key accepted the credential")
	}
}

func TestRemoteBrowserAuthValidatesSignedPayload(t *testing.T) {
	now := int64(1_760_000_000_000)
	store := newMemoryStore()
	auth, err := CreateRemoteBrowserAuth(store, 1)
	if err != nil {
		t.Fatal(err)
	}
	auth.now = func() int64 { return now }
	name := issue(t, auth, "remote.example", false).name
	valid := map[string]any{
		"version": 1, "authority": "http://remote.example", "issuedAt": now, "expiresAt": now + testDay,
	}
	with := func(key string, value any) map[string]any {
		out := map[string]any{}
		for field, item := range valid {
			out[field] = item
		}
		out[key] = value
		return out
	}
	payloads := []any{
		nil, []any{}, true, 1, "credential", map[string]any{},
		with("extra", true), with("version", 2), with("authority", 1),
		with("authority", "http://other.example"),
		with("issuedAt", "now"), with("issuedAt", -1), with("issuedAt", now+1),
		with("issuedAt", float64(now)+0.5), with("issuedAt", int64(1)<<53),
		with("expiresAt", "later"), with("expiresAt", nil), with("expiresAt", now),
		with("expiresAt", now-1), with("expiresAt", now+testDay+1),
		with("expiresAt", float64(now)+0.5), with("expiresAt", int64(8_640_000_000_000_001)),
	}
	for _, payload := range payloads {
		if auth.IsAuthenticated(cookieRequest("remote.example", signedPayload(t, store, name, payload)), false) {
			t.Fatalf("accepted payload %v", payload)
		}
	}
	// A credential issued under a longer lifetime cannot be replayed against a
	// shorter one.
	shorter, err := CreateRemoteBrowserAuth(store, 1)
	if err != nil {
		t.Fatal(err)
	}
	shorter.now = func() int64 { return now }
	longer, err := CreateRemoteBrowserAuth(store, 2)
	if err != nil {
		t.Fatal(err)
	}
	longer.now = func() int64 { return now }
	if shorter.IsAuthenticated(cookieRequest("remote.example", issue(t, longer, "remote.example", false).pair), false) {
		t.Fatal("a longer lifetime was accepted by a shorter issuer")
	}
}

func TestRemoteBrowserAuthRefusesCorruptRecords(t *testing.T) {
	raw := []string{randomSecret(), "x", "AA", randomSecret() + "=", ""}
	cases := []*credentials.CredentialRecord{
		{Kind: credentials.KindAPIKey, Key: "unrelated"},
		{Kind: credentials.KindGrant},
		{Kind: credentials.KindGrant, Payload: []any{}},
		{Kind: credentials.KindGrant, Payload: map[string]any{}},
		{Kind: credentials.KindGrant, Payload: map[string]any{"version": 2, "secret": raw[0]}},
		{Kind: credentials.KindGrant, Payload: map[string]any{"version": 1, "secret": raw[0], "extra": true}},
		{Kind: credentials.KindGrant, Payload: map[string]any{"version": 1, "secret": 1}},
		{Kind: credentials.KindGrant, Payload: map[string]any{"version": 1, "secret": raw[4]}},
		{Kind: credentials.KindGrant, Payload: map[string]any{"version": 1, "secret": raw[1]}},
		{Kind: credentials.KindGrant, Payload: map[string]any{"version": 1, "secret": raw[2]}},
		{Kind: credentials.KindGrant, Payload: map[string]any{"version": 1, "secret": raw[3]}},
	}
	for _, record := range cases {
		store := newMemoryStore(record)
		_, err := CreateRemoteBrowserAuth(store, 30)
		if err == nil {
			t.Fatalf("accepted record %+v", record)
		}
		if code, _ := dsherror.CodeOf(err); code != CodeRemoteAuthCredentialCorrupt {
			t.Fatalf("record %+v: %v", record, err)
		}
		if store.writeCount() != 0 {
			t.Fatalf("record %+v was replaced", record)
		}
		if store.record() == nil {
			t.Fatalf("record %+v was deleted", record)
		}
	}
}

func TestRemoteBrowserAuthReportsStorageFailures(t *testing.T) {
	unavailable := newMemoryStore()
	unavailable.discard = true
	if _, err := CreateRemoteBrowserAuth(unavailable, 30); err == nil {
		t.Fatal("unavailable storage accepted")
	} else if code, _ := dsherror.CodeOf(err); code != CodeRemoteAuthCredentialUnavailable {
		t.Fatalf("unavailable: %v", err)
	}
	failed := newMemoryStore()
	cause := errOutsideFixture
	failed.fail = cause
	_, err := CreateRemoteBrowserAuth(failed, 30)
	if err == nil {
		t.Fatal("provider failure accepted")
	}
	if code, _ := dsherror.CodeOf(err); code != CodeRemoteAuthCredentialFailed {
		t.Fatalf("failed: %v", err)
	}
	if unwrapped := errorsUnwrap(err); unwrapped != cause {
		t.Fatalf("cause: %v", unwrapped)
	}
	structured := newMemoryStore()
	structuredError := dsherror.New("storage refused the write", "CREDENTIAL_PERMISSION_DENIED", nil)
	structured.fail = structuredError
	if _, err := CreateRemoteBrowserAuth(structured, 30); err != structuredError {
		t.Fatalf("structured failure: %v", err)
	}
}

func TestRemoteBrowserAuthRefusesUnsupportedLifetimes(t *testing.T) {
	for _, days := range []int64{0, -1, 1 << 40} {
		store := newMemoryStore()
		_, err := CreateRemoteBrowserAuth(store, days)
		if err == nil {
			t.Fatalf("accepted lifetime %d", days)
		}
		if code, _ := dsherror.CodeOf(err); code != CodeRemoteAuthInvalidLifetime {
			t.Fatalf("lifetime %d: %v", days, err)
		}
		if len(store.touchedKeys()) != 0 {
			t.Fatalf("lifetime %d touched persistent credentials", days)
		}
	}
}
