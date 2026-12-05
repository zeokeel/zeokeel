// Port of DSH packages/host/authentication-token/src/browser-auth.ts.
//
// Browser-session authentication for the Host Connection carrier: the process
// launch token, the persistent signing secret, and the authority-bound
// signed Cookies (v1 browser, v2 API).

package authenticationtoken

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

var authRecordKey = credentialKey("client-connection", "browser-session")

const (
	dayMilliseconds      = 24 * 60 * 60 * 1000
	secretBytes          = 32
	tokenQuery           = "token"
	cookiePrefix         = "dsh-auth-"
	cookiePayloadVersion = 1
	storedSecretVersion  = 1
	maxSafeInteger       = 1<<53 - 1
	// retainedOtherCookies is how many other authorities' cookies a browser
	// sign-in leaves in place (see DSH's note on Node's 16,384-byte header
	// limit).
	retainedOtherCookies = 16
	unauthorizedBody     = "dsh web authentication required; reopen the URL printed by dsh web.\n"
	placeholderBase      = "http://dsh.invalid"
)

// generatedCookieName matches exactly the names cookieName generates.
var (
	generatedCookieName = regexp.MustCompile(`^` + cookiePrefix + `[A-Za-z0-9_-]{43}$`)
	base64URLPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]*$`)
)

// processLaunchTokens retains one launch token per process owner (DSH: a
// WeakMap keyed by the root Context).
var processLaunchTokens sync.Map

// now is the clock (milliseconds since the epoch); tests replace it.
var now = func() int64 { return time.Now().UnixMilli() }

func encodeBase64URL(value []byte) string { return base64.RawURLEncoding.EncodeToString(value) }

func decodeBase64URL(value string) ([]byte, bool) {
	if !base64URLPattern.MatchString(value) || len(value)%4 == 1 {
		return nil, false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || encodeBase64URL(decoded) != value {
		return nil, false
	}
	return decoded, true
}

func randomBase64URL() string {
	buf := make([]byte, secretBytes)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return encodeBase64URL(buf)
}

func processLaunchToken(owner any) string {
	if existing, ok := processLaunchTokens.Load(owner); ok {
		return existing.(string)
	}
	created, _ := processLaunchTokens.LoadOrStore(owner, randomBase64URL())
	return created.(string)
}

func header(headers http.Header, name string) (string, bool) {
	values := headers.Values(name)
	if len(values) == 0 {
		return "", false
	}
	if strings.EqualFold(name, "cookie") {
		return strings.Join(values, "; "), true
	}
	return values[0], true
}

// requestAudience is the protocol-scoped cookie audience; HTTP retains its
// authority-only spelling, HTTPS uses the origin.
func requestAudience(headers http.Header, secure bool) (string, bool) {
	host, ok := header(headers, "host")
	if !ok {
		return "", false
	}
	scheme := "http"
	if secure {
		scheme = "https"
	}
	authority, ok := normalizeAuthority(host, scheme)
	if !ok {
		return "", false
	}
	if secure {
		return scheme + "://" + authority, true
	}
	return authority, true
}

// normalizeAuthority is `new URL(`${scheme}://${host}`).host`: hostname
// lowercased, IPv6 compressed, the scheme-default port removed.
func normalizeAuthority(host, scheme string) (string, bool) {
	if host == "" || strings.ContainsAny(host, " \t\r\n/\\?#@") {
		return "", false
	}
	parsed, err := url.Parse(scheme + "://" + host)
	if err != nil || parsed.Host == "" {
		return "", false
	}
	hostname, port := parsed.Hostname(), parsed.Port()
	if hostname == "" {
		return "", false
	}
	hostname = strings.ToLower(hostname)
	if strings.Contains(hostname, ":") {
		addr, err := netip.ParseAddr(hostname)
		if err != nil {
			return "", false
		}
		hostname = "[" + addr.String() + "]"
	}
	if port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number > 65535 {
			return "", false
		}
		port = strconv.Itoa(number)
	}
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port == "" {
		return hostname, true
	}
	return hostname + ":" + port, true
}

func canonicalSecret(value any) ([]byte, bool) {
	text, ok := value.(string)
	if !ok {
		return nil, false
	}
	decoded, ok := decodeBase64URL(text)
	if !ok || len(decoded) != secretBytes {
		return nil, false
	}
	return decoded, true
}

func numberValue(value any) (float64, bool) {
	switch v := value.(type) {
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint64:
		return float64(v), true
	case float64:
		return v, true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	}
	return 0, false
}

func safeInteger(value any) (int64, bool) {
	f, ok := numberValue(value)
	if !ok || f != math.Trunc(f) || math.Abs(f) > maxSafeInteger {
		return 0, false
	}
	return int64(f), true
}

func payloadMap(payload any) (map[string]any, bool) {
	switch v := payload.(type) {
	case *credentials.OrderedObject:
		if v == nil {
			return nil, false
		}
		return v.Map(), true
	case map[string]any:
		return v, true
	case map[any]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			key, ok := k.(string)
			if !ok {
				return nil, false
			}
			out[key] = item
		}
		return out, true
	}
	return nil, false
}

func storedSecret(record *CredentialRecord) ([]byte, error) {
	if record == nil {
		return nil, nil
	}
	payload, isRecord := payloadMap(record.Payload)
	version, _ := numberValue(payload["version"])
	if record.Kind != "grant" || !isRecord || version != storedSecretVersion {
		return nil, errors.New("host-authentication-token: browser-session credential record has an unsupported format")
	}
	secret, ok := canonicalSecret(payload["secret"])
	if !ok {
		return nil, errors.New("host-authentication-token: browser-session credential record has an invalid secret")
	}
	return secret, nil
}

func tokenMatches(actual, expected string) bool {
	return len(actual) == len(expected) && subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) == 1
}

func cookieName(authority string) string {
	digest := sha256.Sum256([]byte(authority))
	return cookiePrefix + encodeBase64URL(digest[:])
}

type cookiePair struct{ name, value string }

// cookiePairs splits a Cookie header into name and value pairs without
// implementing general Cookie decoding.
func cookiePairs(headerValue string) []cookiePair {
	var pairs []cookiePair
	for _, segment := range strings.Split(headerValue, ";") {
		at := strings.IndexByte(segment, '=')
		if at != -1 {
			pairs = append(pairs, cookiePair{strings.TrimSpace(segment[:at]), strings.TrimSpace(segment[at+1:])})
		}
	}
	return pairs
}

// cookieValue reads the exact generated cookie; the first pair of that name wins.
func cookieValue(headerValue, name string) (string, bool) {
	for _, pair := range cookiePairs(headerValue) {
		if pair.name == name {
			return pair.value, true
		}
	}
	return "", false
}

func decodeJSON(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if decoder.More() {
		return nil, errors.New("trailing data")
	}
	return value, nil
}

// claimedIssuedAt is the issue time a cookie value claims, read without
// checking its signature. An unreadable value counts as issued at time zero.
func claimedIssuedAt(value string) int64 {
	parts := strings.Split(value, ".")
	body := ""
	if len(parts) > 1 {
		body = parts[1]
	}
	bytes, ok := decodeBase64URL(body)
	if !ok {
		return 0
	}
	decoded, err := decodeJSON(bytes)
	if err != nil {
		return 0
	}
	record, ok := decoded.(map[string]any)
	if !ok {
		return 0
	}
	issued, ok := safeInteger(record["issuedAt"])
	if !ok {
		return 0
	}
	return issued
}

// supersededCookieNames selects the other authorities' cookies a sign-in
// expires: every generated-name cookie in the request except ownName and the
// retainedOtherCookies with the latest claimed issue time. Equal times keep
// request order.
func supersededCookieNames(headerValue string, present bool, ownName string) []string {
	if !present {
		return nil
	}
	type entry struct {
		name   string
		issued int64
	}
	var order []*entry
	index := map[string]*entry{}
	for _, pair := range cookiePairs(headerValue) {
		if pair.name == ownName || !generatedCookieName.MatchString(pair.name) {
			continue
		}
		if existing, ok := index[pair.name]; ok {
			existing.issued = claimedIssuedAt(pair.value)
			continue
		}
		item := &entry{pair.name, claimedIssuedAt(pair.value)}
		index[pair.name] = item
		order = append(order, item)
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].issued > order[j].issued })
	var names []string
	for i := retainedOtherCookies; i < len(order); i++ {
		names = append(names, order[i].name)
	}
	return names
}

// sessionCookie serializes the fixed browser-session attributes. An empty
// value with a zero lifetime makes the browser delete the cookie.
func sessionCookie(name, value string, expiresAt, maxAgeSeconds int64, secure bool) string {
	attributes := name + "=" + value + "; Max-Age=" + strconv.FormatInt(maxAgeSeconds, 10) + "; Path=/; Expires=" +
		time.UnixMilli(expiresAt).UTC().Format(http.TimeFormat) + "; HttpOnly; SameSite=Strict"
	if secure {
		return attributes + "; Secure"
	}
	return attributes
}

func signature(secret []byte, body string) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(body))
	return mac.Sum(nil)
}

type browserCookiePayload struct {
	Version   int    `json:"version"`
	Authority string `json:"authority"`
	IssuedAt  int64  `json:"issuedAt"`
	ExpiresAt int64  `json:"expiresAt"`
}

type apiCookiePayload struct {
	Version   int    `json:"version"`
	Authority string `json:"authority"`
	ID        string `json:"id"`
	IssuedAt  int64  `json:"issuedAt"`
	ExpiresAt int64  `json:"expiresAt"`
}

// cookiePayload is the decoded union of both payload versions.
type cookiePayload struct {
	version   int
	authority string
	issuedAt  int64
	expiresAt int64
	id        webserver.PeerID
}

func encodeCookie(version int, payload any, secret []byte) string {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(payload)
	body := encodeBase64URL(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
	return "v" + strconv.Itoa(version) + "." + body + "." + encodeBase64URL(signature(secret, body))
}

func decodeCookie(value string, secret []byte) (*cookiePayload, bool) {
	parts := strings.Split(value, ".")
	if len(parts) != 3 || (parts[0] != "v1" && parts[0] != "v2") {
		return nil, false
	}
	version, body, encodedSignature := parts[0], parts[1], parts[2]
	actual, ok := decodeBase64URL(encodedSignature)
	if !ok {
		return nil, false
	}
	expected := signature(secret, body)
	if len(actual) != len(expected) || subtle.ConstantTimeCompare(actual, expected) != 1 {
		return nil, false
	}
	bodyBytes, ok := decodeBase64URL(body)
	if !ok {
		return nil, false
	}
	decoded, err := decodeJSON(bodyBytes)
	if err != nil {
		return nil, false
	}
	record, ok := decoded.(map[string]any)
	if !ok {
		return nil, false
	}
	payloadVersion, ok := numberValue(record["version"])
	if !ok || (payloadVersion != cookiePayloadVersion && payloadVersion != 2) || version != "v"+strconv.Itoa(int(payloadVersion)) {
		return nil, false
	}
	authority, ok := record["authority"].(string)
	if !ok {
		return nil, false
	}
	issuedAt, ok := safeInteger(record["issuedAt"])
	if !ok {
		return nil, false
	}
	expiresAt, ok := safeInteger(record["expiresAt"])
	if !ok {
		return nil, false
	}
	payload := &cookiePayload{version: int(payloadVersion), authority: authority, issuedAt: issuedAt, expiresAt: expiresAt}
	if payload.version == cookiePayloadVersion {
		return payload, true
	}
	id, ok := record["id"].(string)
	if !ok || id == "" {
		return nil, false
	}
	payload.id = webserver.PeerID(id)
	return payload, true
}

func initializeSecret(store CredentialProvider) ([]byte, error) {
	// DSH writes `{version, secret}` in this order; a Go map has none.
	generated := &credentials.OrderedObject{Fields: []credentials.OrderedField{
		{Key: "version", Value: storedSecretVersion},
		{Key: "secret", Value: randomBase64URL()},
	}}
	record, err := store.ModifyRecord(authRecordKey, func(current *CredentialRecord) (*CredentialRecord, error) {
		if current != nil {
			if _, err := storedSecret(current); err != nil {
				return nil, err
			}
			return nil, nil
		}
		return &CredentialRecord{Kind: "grant", Payload: generated}, nil
	})
	if err != nil {
		return nil, err
	}
	secret, err := storedSecret(record)
	if err != nil {
		return nil, err
	}
	if secret == nil {
		return nil, errors.New("host-authentication-token: browser-session credential record was not created")
	}
	return secret, nil
}

// BrowserAuth is the process launch-token exchange and persistent
// signed-cookie verification. The plugin loads the credential provider's
// signing secret during activation and retains it for synchronous request
// authentication.
type BrowserAuth struct {
	launchToken        string
	secret             []byte
	maxAgeMilliseconds int64
}

// CreateBrowserAuth initializes browser authentication and creates its
// durable signing secret when this harness home has none. processOwner (the
// root application context's identity) retains one launch token across
// plugin reloads.
func CreateBrowserAuth(processOwner any, credentials CredentialProvider, maxAgeDays int64) (*BrowserAuth, error) {
	secret, err := initializeSecret(credentials)
	if err != nil {
		return nil, err
	}
	if maxAgeDays > maxSafeInteger/dayMilliseconds || now()+maxAgeDays*dayMilliseconds > maxSafeInteger {
		return nil, errors.New("host-authentication-token: cookieMaxAgeDays exceeds the safe timestamp range")
	}
	return &BrowserAuth{
		launchToken:        processLaunchToken(processOwner),
		secret:             secret,
		maxAgeMilliseconds: maxAgeDays * dayMilliseconds,
	}, nil
}

// parseRequestTarget is `new URL(target ?? '/', 'http://dsh.invalid')`.
func parseRequestTarget(target string) (*url.URL, error) {
	if target == "" {
		target = "/"
	}
	base, _ := url.Parse(placeholderBase)
	ref, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	return base.ResolveReference(ref), nil
}

// searchParamsGetAll is URLSearchParams#getAll over a raw query.
func searchParamsGetAll(rawQuery, name string) []string {
	var values []string
	for _, pair := range searchParams(rawQuery) {
		if pair[0] == name {
			values = append(values, pair[1])
		}
	}
	return values
}

func formDecode(text string) string {
	text = strings.ReplaceAll(text, "+", " ")
	if decoded, err := url.PathUnescape(text); err == nil {
		return decoded
	}
	return text
}

func searchParams(rawQuery string) [][2]string {
	var pairs [][2]string
	for _, segment := range strings.Split(rawQuery, "&") {
		if segment == "" {
			continue
		}
		name, value, _ := strings.Cut(segment, "=")
		pairs = append(pairs, [2]string{formDecode(name), formDecode(value)})
	}
	return pairs
}

// AuthenticatedURL adds this process's launch token to the caller's
// application URL, preserving its authority, mount, and other query fields.
func (a *BrowserAuth) AuthenticatedURL(baseURL string) (string, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	if u.Path == "" && (u.Scheme == "http" || u.Scheme == "https") {
		u.Path = "/"
	}
	pairs := searchParams(u.RawQuery)
	var out []string
	set := false
	for _, pair := range pairs {
		if pair[0] == tokenQuery {
			if set {
				continue
			}
			pair[1], set = a.launchToken, true
		}
		out = append(out, url.QueryEscape(pair[0])+"="+url.QueryEscape(pair[1]))
	}
	if !set {
		out = append(out, tokenQuery+"="+url.QueryEscape(a.launchToken))
	}
	u.RawQuery = strings.Join(out, "&")
	u.ForceQuery = false
	return u.String(), nil
}

func writeHeaders(w http.ResponseWriter, status int, headers map[string][]string) {
	for name, values := range headers {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	if _, set := w.Header()["Content-Type"]; !set {
		w.Header()["Content-Type"] = nil
	}
	w.WriteHeader(status)
}

// AuthorizeIndex authenticates an index request. A valid root query token
// mints the cookie and redirects to the directory-relative clean `./`; a
// valid cookie lets the caller serve the index; every other request receives
// the same minimal 401 response. The minting response also expires the other
// authorities' generated-name cookies its request carries, except the 16 with
// the latest claimed issue time. secure reports whether the receiving
// listener serves TLS. It returns true only when the caller may serve
// index.html.
func (a *BrowserAuth) AuthorizeIndex(req *ConnectionIndexRequest, w http.ResponseWriter, secure bool) bool {
	target, err := parseRequestTarget(req.URL)
	if err != nil {
		a.writeUnauthorized(req, w)
		return false
	}
	tokens := searchParamsGetAll(target.RawQuery, tokenQuery)
	if len(tokens) > 0 {
		authority, hasAuthority := requestAudience(req.Headers, secure)
		if req.Method == http.MethodGet && target.Path == "/" && len(tokens) == 1 &&
			hasAuthority && tokenMatches(strings.Join(tokens, ""), a.launchToken) {
			issuedAt := now()
			expiresAt := issuedAt + a.maxAgeMilliseconds
			value := encodeCookie(cookiePayloadVersion, browserCookiePayload{
				Version: cookiePayloadVersion, Authority: authority, IssuedAt: issuedAt, ExpiresAt: expiresAt,
			}, a.secret)
			name := cookieName(authority)
			cookies := []string{sessionCookie(name, value, expiresAt, a.maxAgeMilliseconds/1000, secure)}
			cookieHeader, present := header(req.Headers, "cookie")
			for _, other := range supersededCookieNames(cookieHeader, present, name) {
				cookies = append(cookies, sessionCookie(other, "", 0, 0, secure))
			}
			writeHeaders(w, http.StatusSeeOther, map[string][]string{
				"Cache-Control":   {"no-store"},
				"Location":        {"./"},
				"Referrer-Policy": {"no-referrer"},
				"Set-Cookie":      cookies,
			})
			return false
		}
		if req.Method == http.MethodGet && target.Path == "/" && a.IsAuthenticated(req, secure) {
			writeHeaders(w, http.StatusSeeOther, map[string][]string{
				"Cache-Control":   {"no-store"},
				"Location":        {"./"},
				"Referrer-Policy": {"no-referrer"},
			})
			return false
		}
		a.writeUnauthorized(req, w)
		return false
	}
	if a.IsAuthenticated(req, secure) {
		return true
	}
	a.writeUnauthorized(req, w)
	return false
}

// AuthorizeConnect exchanges the launch token for an independent API
// operator; omitted interactions default to none. publish synchronously
// creates the operator before its signed credential is exposed.
func (a *BrowserAuth) AuthorizeConnect(
	req *ConnectionIndexRequest, w http.ResponseWriter, secure bool,
	publish func(interactions ConnectionInteractions) (webserver.PeerID, error),
) error {
	target, err := parseRequestTarget(req.URL)
	if err != nil {
		a.writeUnauthorized(req, w)
		return nil
	}
	declarations := searchParamsGetAll(target.RawQuery, "interactions")
	interactions := "none"
	if len(declarations) > 0 {
		interactions = declarations[0]
	}
	if len(declarations) > 1 || (interactions != "answer" && interactions != "none") {
		writeHeaders(w, http.StatusBadRequest, map[string][]string{
			"Cache-Control": {"no-store"},
			"Content-Type":  {"text/plain; charset=utf-8"},
		})
		_, _ = w.Write([]byte("interactions must be declared once as answer or none\n"))
		return nil
	}
	tokens := searchParamsGetAll(target.RawQuery, tokenQuery)
	authority, hasAuthority := requestAudience(req.Headers, secure)
	if req.URL == "" || req.Method != http.MethodGet || target.Path != ConnectPath || len(tokens) != 1 ||
		!hasAuthority || !tokenMatches(strings.Join(tokens, ""), a.launchToken) {
		a.writeUnauthorized(req, w)
		return nil
	}
	issuedAt := now()
	expiresAt := issuedAt + a.maxAgeMilliseconds
	id, err := publish(interactions)
	if err != nil {
		return err
	}
	value := encodeCookie(2, apiCookiePayload{
		Version: 2, Authority: authority, ID: string(id), IssuedAt: issuedAt, ExpiresAt: expiresAt,
	}, a.secret)
	writeHeaders(w, http.StatusFound, map[string][]string{
		"Cache-Control":   {"no-store"},
		"Location":        {"./api/remote.mux"},
		"Referrer-Policy": {"no-referrer"},
		"Set-Cookie":      {sessionCookie(cookieName(authority), value, expiresAt, a.maxAgeMilliseconds/1000, secure)},
	})
	return nil
}

// IsAuthenticated verifies the authority-bound browser cookie on a Host
// request: true only for an unexpired v1 cookie signed by this activation's
// loaded secret.
func (a *BrowserAuth) IsAuthenticated(request *ConnectionTrustRequest, secure bool) bool {
	payload, ok := a.authenticate(request, secure)
	return ok && payload.version == cookiePayloadVersion
}

// AuthenticateAPI verifies an API credential without creating or reviving its
// operator: the signed operator id, or false for invalid, expired, or browser
// cookies.
func (a *BrowserAuth) AuthenticateAPI(request *ConnectionTrustRequest, secure bool) (webserver.PeerID, bool) {
	payload, ok := a.authenticate(request, secure)
	if !ok || payload.version != 2 {
		return "", false
	}
	return payload.id, true
}

func (a *BrowserAuth) authenticate(request *ConnectionTrustRequest, secure bool) (*cookiePayload, bool) {
	if request == nil {
		return nil, false
	}
	authority, ok := requestAudience(request.Headers, secure)
	if !ok {
		return nil, false
	}
	rawCookie, ok := header(request.Headers, "cookie")
	if !ok {
		return nil, false
	}
	value, ok := cookieValue(rawCookie, cookieName(authority))
	if !ok {
		return nil, false
	}
	payload, ok := decodeCookie(value, a.secret)
	if !ok || payload.authority != authority {
		return nil, false
	}
	current := now()
	if payload.issuedAt > current || payload.expiresAt <= current || payload.expiresAt <= payload.issuedAt ||
		payload.expiresAt-payload.issuedAt > a.maxAgeMilliseconds {
		return nil, false
	}
	return payload, true
}

func (a *BrowserAuth) writeUnauthorized(req *ConnectionIndexRequest, w http.ResponseWriter) {
	writeHeaders(w, http.StatusUnauthorized, map[string][]string{
		"Cache-Control": {"no-store"},
		"Content-Type":  {"text/plain; charset=utf-8"},
	})
	if req.Method != http.MethodHead {
		_, _ = w.Write([]byte(unauthorizedBody))
	}
}
