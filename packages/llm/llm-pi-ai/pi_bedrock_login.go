// Go-only: the `aws login` credential provider Bedrock's profile chain reaches
// (@aws-sdk/credential-provider-login). A profile with `login_session` names a
// sign-in session whose token the AWS CLI caches at
// $AWS_LOGIN_CACHE_DIRECTORY (default ~/.aws/login/cache)/<sha256(session)>.json.
// The cached token carries the temporary access key; within five minutes of
// expiry it is refreshed against the sign-in service (`POST /v1/token`,
// grant_type=refresh_token) with a DPoP proof signed by the session's EC key,
// and the refreshed token is written back.
//
// The endpoint is the SDK's: AWS_ENDPOINT_URL_SIGNIN / AWS_ENDPOINT_URL when
// set (which is how the golden test points it at a local server), else the
// sign-in service's regional host for the partition.

package llmpiai

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// awsLoginRefreshThreshold is REFRESH_THRESHOLD: a token this close to expiry
// is refreshed before use.
const awsLoginRefreshThreshold = 5 * time.Minute

// awsLoginTokenPath is the cache path: <dir>/<sha256(login_session)>.json.
func awsLoginTokenPath(session string, env map[string]string) string {
	dir := providerEnv("AWS_LOGIN_CACHE_DIRECTORY", env)
	if dir == "" {
		home, err := awsHomeDir(env)
		if err != nil {
			home = "."
		}
		dir = filepath.Join(home, ".aws", "login", "cache")
	}
	digest := sha256.Sum256([]byte(session))
	return filepath.Join(dir, hex.EncodeToString(digest[:])+".json")
}

// awsLoginAccessToken is one cached token's access-key half.
type awsLoginAccessToken struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	AccountID       string
	ExpiresAt       string
}

// awsLoginCredential is the credential toCredentials builds.
func awsLoginCredential(token *jsObject) (awsCredential, bool) {
	access, ok := jsObjectOf(mustField(token, "accessToken"))
	if !ok {
		return awsCredential{}, false
	}
	credential := awsCredential{}
	credential.AccessKey, _ = strField(access, "accessKeyId")
	credential.SecretKey, _ = strField(access, "secretAccessKey")
	credential.SessionToken, _ = strField(access, "sessionToken")
	if expiresAt, ok := strField(access, "expiresAt"); ok {
		if parsed, err := awsParseTime(expiresAt); err == nil {
			credential.Expiration = parsed
		}
	}
	return credential, true
}

func mustField(obj *jsObject, name string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.get(name)
	return value
}

// awsLoginTokenExpiry is Date.parse(accessToken.expiresAt) in milliseconds;
// a missing or unparseable value is treated as already expired.
func awsLoginTokenExpiry(token *jsObject) time.Time {
	access, ok := jsObjectOf(mustField(token, "accessToken"))
	if !ok {
		return time.Time{}
	}
	expiresAt, _ := strField(access, "expiresAt")
	parsed, err := awsParseTime(expiresAt)
	if err != nil {
		return time.Time{}
	}
	return parsed
}

// awsLoadLoginToken reads and validates one cached token, keeping the file's
// member order so a rewrite produces the same document.
func awsLoadLoginToken(path string) (*jsObject, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		// pi-ai interpolates String(error), whose text is the runtime's own
		// (Node: "Error: ENOENT: no such file or directory, open '<path>'").
		return nil, fmt.Errorf("Failed to load token from %s: %v", path, err)
	}
	parsed, err := jsParse(raw)
	if err != nil {
		return nil, fmt.Errorf("Failed to load token from %s: %v", path, err)
	}
	token, ok := jsObjectOf(parsed)
	if !ok {
		return nil, fmt.Errorf("Failed to load token from %s: token is not an object", path)
	}
	var missing []string
	for _, name := range []string{"accessToken", "clientId", "refreshToken", "dpopKey"} {
		if value, present := token.get(name); !present || !jsTruthyValue(value) {
			missing = append(missing, name)
		}
	}
	access, _ := jsObjectOf(mustField(token, "accessToken"))
	accountID, _ := strField(access, "accountId")
	if accountID == "" {
		missing = append(missing, "accountId")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("Token validation failed, missing fields: %s", strings.Join(missing, ", "))
	}
	return token, nil
}

func jsTruthyValue(value any) bool {
	switch v := value.(type) {
	case nil, undefinedValue:
		return false
	case string:
		return v != ""
	case bool:
		return v
	case float64:
		return v != 0
	}
	return true
}

// awsLoginCredentials is credential-provider-login's loadCredentials.
func awsLoginCredentials(name, session string, profile awsProfile, env map[string]string, client *http.Client) (awsCredential, error) {
	path := awsLoginTokenPath(session, env)
	token, err := awsLoadLoginToken(path)
	if err != nil {
		return awsCredential{}, err
	}
	expiry := awsLoginTokenExpiry(token)
	if time.Until(expiry) <= awsLoginRefreshThreshold {
		return awsRefreshLoginToken(name, session, path, token, profile, env, client)
	}
	if credential, ok := awsLoginCredential(token); ok {
		return credential, nil
	}
	return awsCredential{}, fmt.Errorf("Failed to load a token for session %s, please re-authenticate using aws login", session)
}

// awsRefreshLoginToken is refresh(): re-read the cache (another process may
// have rotated the token), skip the exchange when the freshest token is still
// good, otherwise exchange the refresh token and persist the result.
func awsRefreshLoginToken(name, session, path string, token *jsObject, profile awsProfile, env map[string]string, client *http.Client) (awsCredential, error) {
	fresh := token
	if diskToken, err := awsLoadLoginToken(path); err == nil {
		now := time.Now()
		if awsLoginTokenExpiry(diskToken).After(now) || !awsLoginTokenExpiry(token).After(now) {
			fresh = diskToken
		}
	}
	if time.Until(awsLoginTokenExpiry(fresh)) > awsLoginRefreshThreshold {
		if credential, ok := awsLoginCredential(fresh); ok {
			return credential, nil
		}
	}
	region := awsLoginRegion(fresh, profile, env)
	updated, err := awsLoginTokenExchange(fresh, region, env, client)
	if err != nil {
		// An unexpired token is still usable when the exchange fails.
		if awsLoginTokenExpiry(fresh).After(time.Now()) {
			if credential, ok := awsLoginCredential(fresh); ok {
				return credential, nil
			}
		}
		return awsCredential{}, err
	}
	if credential, ok := awsLoginCredential(updated); ok {
		if saveErr := awsSaveLoginToken(path, updated); saveErr != nil {
			return awsCredential{}, saveErr
		}
		return credential, nil
	}
	return awsCredential{}, fmt.Errorf("Failed to refresh token. Please re-authenticate using aws login")
}

// awsLoginRegion is the sign-in region: the token's own, then the profile's,
// then the environment's.
func awsLoginRegion(token *jsObject, profile awsProfile, env map[string]string) string {
	if region, ok := strField(token, "signInRegion"); ok && region != "" {
		return region
	}
	if region := profile["region"]; region != "" {
		return region
	}
	return awsRegion(env)
}

// awsSigninEndpoint is the sign-in service's endpoint for a region: the
// configured override, else the regional host of the partition.
func awsSigninEndpoint(region string, env map[string]string) string {
	if endpoint := awsEndpointOverride(env, "signin"); endpoint != "" {
		return endpoint
	}
	suffix := "signin.aws.amazon.com"
	switch {
	case strings.HasPrefix(region, "cn-"):
		suffix = "signin.amazonaws.cn"
	case strings.HasPrefix(region, "us-gov-"):
		suffix = "signin.amazonaws-us-gov.com"
	case strings.HasPrefix(region, "us-iso-"):
		suffix = "signin.c2shome.ic.gov"
	}
	return "https://" + region + "." + suffix
}

// awsLoginTokenExchange posts the refresh token and returns the updated cache
// object (the SDK's CreateOAuth2Token round trip).
func awsLoginTokenExchange(token *jsObject, region string, env map[string]string, client *http.Client) (*jsObject, error) {
	access, _ := jsObjectOf(mustField(token, "accessToken"))
	clientID, _ := strField(token, "clientId")
	refreshToken, _ := strField(token, "refreshToken")
	dpopKey, _ := strField(token, "dpopKey")
	endpoint := awsSigninEndpoint(region, env) + "/v1/token"
	body := newJSObject().set("clientId", clientID).set("grantType", "refresh_token").set("refreshToken", refreshToken)
	proof, err := awsLoginDPoP(dpopKey, http.MethodPost, endpoint)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(jsStringify(body)))
	if err != nil {
		return nil, fmt.Errorf("Failed to refresh token: %v. Please re-authenticate using aws login", err)
	}
	request.Header.Set("content-type", "application/json")
	request.Header.Set("dpop", proof)
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("Failed to refresh token: %v. Please re-authenticate using aws login", err)
	}
	defer response.Body.Close()
	text := readAllString(response.Body)
	if response.StatusCode != http.StatusOK {
		return nil, awsLoginRefreshFailure(response, text)
	}
	parsed, err := jsParse([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("Failed to refresh token: %v. Please re-authenticate using aws login", err)
	}
	responseObject, _ := jsObjectOf(parsed)
	output, _ := jsObjectOf(mustField(responseObject, "tokenOutput"))
	if output == nil {
		output = responseObject
	}
	newAccess, _ := jsObjectOf(mustField(output, "accessToken"))
	accessKey, _ := strField(newAccess, "accessKeyId")
	secretKey, _ := strField(newAccess, "secretAccessKey")
	sessionToken, _ := strField(newAccess, "sessionToken")
	newRefresh, _ := strField(output, "refreshToken")
	if accessKey == "" || secretKey == "" || sessionToken == "" || newRefresh == "" {
		return nil, fmt.Errorf("Token refresh response missing required fields")
	}
	expiresIn := 900.0
	if value, ok := numField(output, "expiresIn"); ok {
		expiresIn = value
	}
	expiration := time.Now().Add(time.Duration(expiresIn * float64(time.Second)))

	// The spread keeps every member (and its position) and replaces only the
	// access token's key material and the refresh token.
	updatedAccess := newJSObject()
	if access != nil {
		for _, key := range access.ordered() {
			updatedAccess.set(key, access.values[key])
		}
	}
	updatedAccess.set("accessKeyId", accessKey).
		set("secretAccessKey", secretKey).
		set("sessionToken", sessionToken).
		set("expiresAt", awsFormatTime(expiration))
	updated := newJSObject()
	for _, key := range token.ordered() {
		switch key {
		case "accessToken":
			updated.set(key, updatedAccess)
		case "refreshToken":
			updated.set(key, newRefresh)
		default:
			updated.set(key, token.values[key])
		}
	}
	return updated, nil
}

// awsLoginRefreshFailure maps the sign-in service's AccessDeniedException.
func awsLoginRefreshFailure(response *http.Response, text string) error {
	code := ""
	if parsed, err := jsParse([]byte(text)); err == nil {
		if obj, ok := jsObjectOf(parsed); ok {
			code, _ = strField(obj, "error")
		}
	}
	switch code {
	case "TOKEN_EXPIRED":
		return fmt.Errorf("Your session has expired. Please reauthenticate.")
	case "USER_CREDENTIALS_CHANGED":
		return fmt.Errorf("Unable to refresh credentials because of a change in your password. Please reauthenticate with your new password.")
	case "INSUFFICIENT_PERMISSIONS":
		return fmt.Errorf("Unable to refresh credentials due to insufficient permissions. You may be missing permission for the 'CreateOAuth2Token' action.")
	}
	if code != "" {
		return fmt.Errorf("%s", code)
	}
	return fmt.Errorf("Failed to refresh token: %d %s. Please re-authenticate using aws login", response.StatusCode, strings.TrimSpace(text))
}

// awsSaveLoginToken rewrites the cache file the way the CLI does:
// JSON.stringify(token, null, 2).
func awsSaveLoginToken(path string, token *jsObject) error {
	if dir := filepath.Dir(path); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	return os.WriteFile(path, []byte(jsStringifyIndent(token)), 0o644)
}

// awsLoginDPoP builds the DPoP proof: an ES256 JWT whose JWK is the session
// key's public half, bound to the request's method and full URL.
func awsLoginDPoP(keyPEM, method, endpoint string) (string, error) {
	proof, err := awsLoginDPoPProof(keyPEM, method, endpoint)
	if err != nil {
		return "", fmt.Errorf("Failed to generate Dpop proof: %v", err)
	}
	return proof, nil
}

func awsLoginDPoPProof(keyPEM, method, endpoint string) (string, error) {
	block, _ := pem.Decode([]byte(keyPEM))
	if block == nil {
		return "", fmt.Errorf("no PEM block in the session key")
	}
	privateKey, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil {
		return "", err
	}
	curve := privateKey.Curve.Params()
	size := (curve.BitSize + 7) / 8
	header := newJSObject().set("alg", "ES256").set("typ", "dpop+jwt").set("jwk",
		newJSObject().set("kty", "EC").set("crv", "P-256").
			set("x", base64URL(awsPadBytes(privateKey.X.Bytes(), 32))).
			set("y", base64URL(awsPadBytes(privateKey.Y.Bytes(), 32))))
	payload := newJSObject().set("jti", awsRandomUUID()).
		set("htm", method).
		set("htu", endpoint).
		set("iat", float64(time.Now().Unix()))
	message := base64URL([]byte(jsStringify(header))) + "." + base64URL([]byte(jsStringify(payload)))
	digest := sha256.Sum256([]byte(message))
	r, s, err := ecdsa.Sign(rand.Reader, privateKey, digest[:])
	if err != nil {
		return "", err
	}
	signature := append(awsPadBytes(r.Bytes(), size), awsPadBytes(s.Bytes(), size)...)
	return message + "." + base64URL(signature), nil
}

func awsPadBytes(value []byte, size int) []byte {
	if len(value) >= size {
		return value
	}
	padded := make([]byte, size)
	copy(padded[size-len(value):], value)
	return padded
}

func base64URL(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

// awsRandomUUID is crypto.randomUUID(): a version-4 UUID.
func awsRandomUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "00000000-0000-4000-8000-000000000000"
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// awsFormatTime is Date.prototype.toISOString: milliseconds, always UTC.
func awsFormatTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}
