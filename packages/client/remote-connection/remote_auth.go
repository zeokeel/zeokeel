// Port of DSH packages/client/remote-connection/src/remote-auth.ts.
//
// Persistent Remote browser credentials, independent of Token authentication
// and runtime Peers.

package remoteconnection

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"math"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// RemoteAuthenticationErrorName is DSH's `RemoteAuthenticationError` class
// name; the code is the machine-routable discriminant.
const RemoteAuthenticationErrorName = "RemoteAuthenticationError"

// Authentication error codes (DSH's AuthenticationErrorCode union).
const (
	CodeRemoteAuthCredentialCorrupt     = "REMOTE_AUTH_CREDENTIAL_CORRUPT"
	CodeRemoteAuthCredentialUnavailable = "REMOTE_AUTH_CREDENTIAL_UNAVAILABLE"
	CodeRemoteAuthCredentialFailed      = "REMOTE_AUTH_CREDENTIAL_FAILED"
	CodeRemoteAuthInvalidLifetime       = "REMOTE_AUTH_INVALID_LIFETIME"
)

const (
	remoteAuthVersion       = 1
	remoteAuthSecretBytes   = 32
	dayMilliseconds         = 86_400_000
	maxDateMilliseconds     = 8_640_000_000_000_000
	remoteAuthCookiePrefix  = "dsh-remote-"
	remoteAuthRecordScope   = "client-remote-connection"
	remoteAuthRecordID      = "browser-session"
	maxSafeInteger          = int64(1)<<53 - 1
	remoteAuthSignatureSize = sha256.Size
)

// remoteAuthRecordKey is DSH `credentialKey('client-remote-connection',
// 'browser-session')`.
var remoteAuthRecordKey = credentials.MustCredentialKey(remoteAuthRecordScope, remoteAuthRecordID)

func remoteAuthenticationError(name, message, code string, cause error) error {
	return dsherror.Named(name, message, code, cause)
}

// cookiePayload is the signed body: version, audience, and absolute bounds.
type cookiePayload struct {
	Version   int    `json:"version"`
	Authority string `json:"authority"`
	IssuedAt  int64  `json:"issuedAt"`
	ExpiresAt int64  `json:"expiresAt"`
}

// recordValue reads a credential record payload as a JSON object; DSH's
// `record()` guard rejects arrays and non-objects.
func recordValue(value any) (map[string]any, bool) {
	switch v := value.(type) {
	case nil:
		return nil, false
	case map[string]any:
		return v, true
	case *credentials.OrderedObject:
		if v == nil {
			return nil, false
		}
		return v.Map(), true
	default:
		// A provider may hand back its own decoded map-shaped value.
		encoded, err := json.Marshal(v)
		if err != nil {
			return nil, false
		}
		var out map[string]any
		if err := json.Unmarshal(encoded, &out); err != nil {
			return nil, false
		}
		return out, true
	}
}

// integerValue reads a JSON integer without accepting fractions.
func integerValue(value any) (int64, bool) {
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int64:
		return v, true
	case float64:
		if v != math.Trunc(v) || math.IsInf(v, 0) || math.Abs(v) > float64(maxSafeInteger) {
			return 0, false
		}
		return int64(v), true
	case json.Number:
		parsed, err := v.Int64()
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

// readSecret decodes the retained signing key; a malformed record is corrupt,
// never silently replaced.
func readSecret(value *credentials.CredentialRecord) ([]byte, error) {
	if value == nil {
		return nil, nil
	}
	payload, ok := recordValue(value.Payload)
	if value.Kind != credentials.KindGrant || !ok || len(payload) != 2 {
		return nil, remoteAuthenticationError(RemoteAuthenticationErrorName,
			"Remote browser-session credentials have an unsupported format; restore the credential record before enabling Remote login.",
			CodeRemoteAuthCredentialCorrupt, nil)
	}
	version, versionOK := integerValue(payload["version"])
	if !versionOK || version != remoteAuthVersion {
		return nil, remoteAuthenticationError(RemoteAuthenticationErrorName,
			"Remote browser-session credentials have an unsupported format; restore the credential record before enabling Remote login.",
			CodeRemoteAuthCredentialCorrupt, nil)
	}
	text, ok := payload["secret"].(string)
	if !ok {
		return nil, remoteAuthenticationError(RemoteAuthenticationErrorName,
			"Remote browser-session credentials have an unsupported format; restore the credential record before enabling Remote login.",
			CodeRemoteAuthCredentialCorrupt, nil)
	}
	secret, ok := decodeBase64URL(text)
	if !ok || len(secret) != remoteAuthSecretBytes {
		return nil, remoteAuthenticationError(RemoteAuthenticationErrorName,
			"Remote browser-session credentials contain an invalid signing key; restore the credential record before enabling Remote login.",
			CodeRemoteAuthCredentialCorrupt, nil)
	}
	return secret, nil
}

// initializeSecret loads or atomically creates the durable signing key; an
// existing key is never replaced.
func initializeSecret(provider credentials.CredentialProvider) ([]byte, error) {
	raw := make([]byte, remoteAuthSecretBytes)
	_, _ = rand.Read(raw)
	payload := &credentials.OrderedObject{Fields: []credentials.OrderedField{
		{Key: "version", Value: remoteAuthVersion},
		{Key: "secret", Value: encodeBase64URL(raw)},
	}}
	stored, err := provider.ModifyRecord(remoteAuthRecordKey, func(current *credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		if current != nil {
			if _, err := readSecret(current); err != nil {
				return nil, err
			}
			return nil, nil
		}
		return &credentials.CredentialRecord{Kind: credentials.KindGrant, Payload: payload}, nil
	})
	if err != nil {
		if _, structured := dsherror.CodeOf(err); structured {
			return nil, err
		}
		return nil, remoteAuthenticationError(RemoteAuthenticationErrorName,
			"Remote browser-session credentials could not be loaded; check the credential provider before enabling Remote login.",
			CodeRemoteAuthCredentialFailed, err)
	}
	secret, err := readSecret(stored)
	if err != nil {
		return nil, err
	}
	if secret == nil {
		return nil, remoteAuthenticationError(RemoteAuthenticationErrorName,
			"Remote browser-session credentials were not saved; configure a writable credential provider before enabling Remote login.",
			CodeRemoteAuthCredentialUnavailable, nil)
	}
	return secret, nil
}

// headerValue reads one request header. The value form (a single string) is
// the only accepted shape: DSH's object headers yield arrays for repeated
// names, and a non-string never identifies an audience or a Cookie.
func headerValue(headers map[string][]string, name string) (string, bool) {
	for key, values := range headers {
		if !strings.EqualFold(key, name) {
			continue
		}
		if len(values) != 1 {
			return "", false
		}
		return values[0], true
	}
	return "", false
}

// hasUnsafeAuthorityBytes is DSH's `/[\s/\\?#@]/u` guard.
func hasUnsafeAuthorityBytes(host string) bool {
	for _, r := range host {
		if unicode.IsSpace(r) || r == '/' || r == '\\' || r == '?' || r == '#' || r == '@' {
			return true
		}
	}
	return false
}

// audienceFor is DSH's `new URL(`${scheme}://${host}`).origin`: Hostname
// lowercased, IPv6 compressed, the scheme-default port removed.
func audienceFor(host string, secure bool) (string, bool) {
	scheme := "http"
	if secure {
		scheme = "https"
	}
	if host == "" || hasUnsafeAuthorityBytes(host) {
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
		return scheme + "://" + hostname, true
	}
	return scheme + "://" + hostname + ":" + port, true
}

// requestAudience reads the Host header's origin for this listener scheme.
func requestAudience(request *connection.ConnectionTrustRequest, secure bool) (string, bool) {
	if request == nil {
		return "", false
	}
	host, ok := headerValue(request.Headers, "host")
	if !ok || len(host) == 0 {
		return "", false
	}
	return audienceFor(host, secure)
}

// cookieNameFor hashes the audience into the cookie name.
func cookieNameFor(authority string) string {
	digest := sha256.Sum256([]byte(authority))
	return remoteAuthCookiePrefix + encodeBase64URL(digest[:])
}

// cookieValueFor reads the exact generated cookie. Two entries of that name
// are ambiguous and authenticate nothing.
func cookieValueFor(headerValue string, name string) (string, bool) {
	var found string
	matched := false
	for _, part := range strings.Split(headerValue, ";") {
		at := strings.IndexByte(part, '=')
		if at == -1 || strings.TrimSpace(part[:at]) != name {
			continue
		}
		if matched {
			return "", false
		}
		found, matched = strings.TrimSpace(part[at+1:]), true
	}
	return found, matched
}

// parseCookiePayload validates the signed JSON body.
func parseCookiePayload(body []byte) (*cookiePayload, bool) {
	var value any
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	fields, ok := value.(map[string]any)
	if !ok || len(fields) != 4 {
		return nil, false
	}
	version, ok := integerValue(fields["version"])
	if !ok || version != remoteAuthVersion {
		return nil, false
	}
	authority, ok := fields["authority"].(string)
	if !ok {
		return nil, false
	}
	issuedAt, ok := integerValue(fields["issuedAt"])
	if !ok || issuedAt < 0 {
		return nil, false
	}
	expiresAt, ok := integerValue(fields["expiresAt"])
	if !ok || expiresAt > maxDateMilliseconds {
		return nil, false
	}
	return &cookiePayload{Version: remoteAuthVersion, Authority: authority, IssuedAt: issuedAt, ExpiresAt: expiresAt}, true
}

// RemoteBrowserAuth is a durable signing key and fixed cookie lifetime for
// the Remote authentication provider.
type RemoteBrowserAuth struct {
	secret     []byte
	lifetimeMs int64
	// now is Date.now; tests replace it.
	now func() int64
}

// CreateRemoteBrowserAuth loads or atomically creates Remote's signing key
// without changing an existing key. cookieMaxAgeDays is the positive whole
// day lifetime of each credential.
func CreateRemoteBrowserAuth(provider credentials.CredentialProvider, cookieMaxAgeDays int64) (*RemoteBrowserAuth, error) {
	invalid := remoteAuthenticationError(RemoteAuthenticationErrorName,
		"Remote cookieMaxAgeDays must be positive whole days within the supported timestamp range.",
		CodeRemoteAuthInvalidLifetime, nil)
	if cookieMaxAgeDays <= 0 || cookieMaxAgeDays > math.MaxInt64/dayMilliseconds {
		return nil, invalid
	}
	lifetimeMs := cookieMaxAgeDays * dayMilliseconds
	issuedAt := time.Now().UnixMilli()
	if lifetimeMs > maxDateMilliseconds || issuedAt+lifetimeMs > maxDateMilliseconds {
		return nil, invalid
	}
	secret, err := initializeSecret(provider)
	if err != nil {
		return nil, err
	}
	return &RemoteBrowserAuth{secret: secret, lifetimeMs: lifetimeMs, now: func() int64 { return time.Now().UnixMilli() }}, nil
}

// CreateSessionCookie signs a Remote browser credential after the caller
// validated its invitation or approval. ok is false when Host cannot identify
// an audience. This method does not authenticate the caller.
func (a *RemoteBrowserAuth) CreateSessionCookie(request *connection.ConnectionTrustRequest, secure bool) (string, bool) {
	authority, ok := requestAudience(request, secure)
	if !ok {
		return "", false
	}
	issuedAt := a.now()
	expiresAt := issuedAt + a.lifetimeMs
	body, err := json.Marshal(cookiePayload{Version: remoteAuthVersion, Authority: authority, IssuedAt: issuedAt, ExpiresAt: expiresAt})
	if err != nil {
		return "", false
	}
	signed := "v" + strconv.Itoa(remoteAuthVersion) + "." + encodeBase64URL(body)
	mac := hmac.New(sha256.New, a.secret)
	mac.Write([]byte(signed))
	cookie := cookieNameFor(authority) + "=" + signed + "." + encodeBase64URL(mac.Sum(nil)) +
		"; Max-Age=" + strconv.FormatInt(a.lifetimeMs/1000, 10) +
		"; Path=/; Expires=" + time.UnixMilli(expiresAt).UTC().Format(httpTimeFormat) + "; HttpOnly; SameSite=Strict"
	if secure {
		cookie += "; Secure"
	}
	return cookie, true
}

// IsAuthenticated verifies one Remote credential without changing its fixed
// expiry or allocating a Peer.
func (a *RemoteBrowserAuth) IsAuthenticated(request *connection.ConnectionTrustRequest, secure bool) bool {
	authority, ok := requestAudience(request, secure)
	if !ok {
		return false
	}
	cookies, ok := headerValue(requestHeaders(request), "cookie")
	if !ok {
		return false
	}
	value, ok := cookieValueFor(cookies, cookieNameFor(authority))
	if !ok {
		return false
	}
	parts := strings.Split(value, ".")
	if len(parts) != 3 || parts[0] != "v"+strconv.Itoa(remoteAuthVersion) || parts[1] == "" || parts[2] == "" {
		return false
	}
	supplied, ok := decodeBase64URL(parts[2])
	if !ok {
		return false
	}
	mac := hmac.New(sha256.New, a.secret)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	expected := mac.Sum(nil)
	if len(supplied) != len(expected) || subtle.ConstantTimeCompare(supplied, expected) != 1 {
		return false
	}
	body, ok := decodeBase64URL(parts[1])
	if !ok {
		return false
	}
	payload, ok := parseCookiePayload(body)
	if !ok || payload.Authority != authority {
		return false
	}
	now := a.now()
	return payload.IssuedAt <= now && payload.ExpiresAt > now && payload.ExpiresAt > payload.IssuedAt &&
		payload.ExpiresAt-payload.IssuedAt <= a.lifetimeMs
}

func requestHeaders(request *connection.ConnectionTrustRequest) map[string][]string {
	if request == nil {
		return nil
	}
	return request.Headers
}

// httpTimeFormat is JavaScript's `Date.prototype.toUTCString()` layout, which
// is also net/http's preferred HTTP date format.
const httpTimeFormat = "Mon, 02 Jan 2006 15:04:05 GMT"

// normalizeRemoteAddress is `normalizeBindAddress(socket.remoteAddress)`:
// the IPv6-mapped IPv4 form is reported as its IPv4 spelling.
func normalizeRemoteAddress(address string) string {
	host := address
	if parsed, _, err := net.SplitHostPort(address); err == nil {
		host = parsed
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String()
	}
	return host
}
