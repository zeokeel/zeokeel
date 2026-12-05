// Go-only port of pi-ai 1.7.0 api/google-vertex.js over the Vertex AI REST
// surface @google/genai calls: the google-generative-ai request on
// {baseUrl}/{apiVersion}[/projects/{project}/locations/{location}]
// /publishers/google/models/{id}:streamGenerateContent?alt=sse, authenticated
// with an API key or Application Default Credentials. DSH reaches it through
// @earendil-works/pi-ai; no DSH file.

package llmpiai

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"iter"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// vertexCredentialsMarker is GCP_VERTEX_CREDENTIALS_MARKER: a stored credential
// that means "use Application Default Credentials".
const vertexCredentialsMarker = "gcp-vertex-credentials"

// vertexADCFile is VERTEX_ADC_PATH.
const vertexADCFile = "~/.config/gcloud/application_default_credentials.json"

// streamGoogleVertex is google-vertex.js streamSimple.
func streamGoogleVertex(client *http.Client, model *piModel, messages []*piMessage, options piStreamOptions) iter.Seq[piEvent] {
	if _, err := googleVertexAuthHeader(model, options); err != nil {
		return setupError(model, err, options.Signal)
	}
	maxTokens := buildBaseMaxTokens(model, messages, options)
	thinking := googleThinking{}
	if options.Reasoning != "" {
		if clamped := clampThinkingLevel(model, options.Reasoning); clamped != "off" {
			resolved, err := resolveGoogleThinkingLevel(model, clamped)
			if err != nil {
				return setupError(model, err, options.Signal)
			}
			thinking.enabled = true
			if usesGoogleThinkingLevel(model) {
				thinking.level = strings.ToUpper(resolved)
			} else {
				budget := googleBudget(model, resolved, options.ThinkingBudgets)
				thinking.budgetTokens = &budget
			}
		}
	}
	return googleStreamWire(client, model, messages, options, maxTokens, thinking, vertexWire)
}

// vertexWire is google-vertex.js's request surface.
var vertexWire = googleWire{
	api:         "google-vertex",
	promptLabel: "Google Vertex",
	endpoint:    googleVertexEndpoint,
	body: func(model *piModel, context []*piMessage, options piStreamOptions, maxTokens int, thinking googleThinking) *jsObject {
		return googleBodyFor(model, context, options, maxTokens, thinking, false)
	},
	headers: func(model *piModel, options piStreamOptions) (*headerList, error) {
		auth, err := googleVertexAuthHeader(model, options)
		if err != nil {
			return nil, err
		}
		headers := newHeaderList().set("Content-Type", "application/json").set("User-Agent", userAgent())
		if auth.apiKey != "" {
			headers.set("x-goog-api-key", auth.apiKey)
		} else {
			headers.set("Authorization", "Bearer "+auth.token)
		}
		return headers.mergeMap(model.Headers).merge(options.Headers), nil
	},
}

// googleVertexEndpoint is the @google/genai vertex URL for
// models/{model}:streamGenerateContent.
func googleVertexEndpoint(model *piModel, options piStreamOptions) (string, error) {
	auth, err := googleVertexAuthHeader(model, options)
	if err != nil {
		return "", err
	}
	// An API-key client carries no project or location: @google/genai only
	// builds the projects/{project}/locations/{location} path for ADC clients.
	location, project := "", ""
	if auth.apiKey == "" {
		location = googleVertexLocation(model, options)
		project = googleVertexProject(model, options)
	}
	baseURL := strings.TrimSpace(model.BaseURL)
	custom := baseURL != "" && !strings.Contains(baseURL, "{location}")
	if !custom {
		if location != "" {
			baseURL = "https://" + location + "-aiplatform.googleapis.com"
		} else {
			baseURL = "https://aiplatform.googleapis.com"
		}
	}
	versionPath := apiVersionOfBaseURL(baseURL)
	if project != "" && location != "" {
		versionPath += "/projects/" + project + "/locations/" + location
	}
	return strings.TrimRight(baseURL, "/") + "/" + versionPath + "/publishers/google/models/" + model.ID + ":streamGenerateContent?alt=sse", nil
}

// apiVersionOfBaseURL is the @google/genai API_VERSION ("v1"), unless the
// custom base URL already carries one (baseUrlIncludesApiVersion).
func apiVersionOfBaseURL(baseURL string) string {
	parsed, err := parseURL(baseURL)
	if err != nil {
		return "v1"
	}
	for _, part := range strings.Split(parsed.Path, "/") {
		part = strings.ToLower(part)
		if len(part) > 1 && part[0] == 'v' && isDigitString(part[1:]) {
			return part
		}
		if strings.HasPrefix(part, "v") && strings.HasPrefix(part[1:], "beta") && isDigitString(part[5:]) {
			return part
		}
	}
	return "v1"
}

func isDigitString(text string) bool {
	if text == "" {
		return false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func googleVertexProject(model *piModel, options piStreamOptions) string {
	for _, name := range []string{"GOOGLE_CLOUD_PROJECT", "GCLOUD_PROJECT"} {
		if value := providerEnv(name, options.Env); value != "" {
			return value
		}
	}
	return ""
}

func googleVertexLocation(model *piModel, options piStreamOptions) string {
	return providerEnv("GOOGLE_CLOUD_LOCATION", options.Env)
}

// vertexAuthHeader is the resolved Vertex credential: an API key, or a bearer
// token from Application Default Credentials.
type vertexAuthHeader struct {
	apiKey string
	token  string
}

// googleVertexAuthHeader implements resolveApiKey plus the ADC token path.
func googleVertexAuthHeader(model *piModel, options piStreamOptions) (vertexAuthHeader, error) {
	if options.APIKey != nil {
		key := strings.TrimSpace(*options.APIKey)
		if key != "" && key != vertexCredentialsMarker && !isPlaceholderAPIKey(key) {
			return vertexAuthHeader{apiKey: key}, nil
		}
	}
	if key := strings.TrimSpace(providerEnv("GOOGLE_CLOUD_API_KEY", options.Env)); key != "" && !isPlaceholderAPIKey(key) {
		return vertexAuthHeader{apiKey: key}, nil
	}
	project := googleVertexProject(model, options)
	location := googleVertexLocation(model, options)
	if project == "" {
		return vertexAuthHeader{}, fmt.Errorf("Vertex AI requires a project ID. Set GOOGLE_CLOUD_PROJECT/GCLOUD_PROJECT or pass project in options.")
	}
	if location == "" {
		return vertexAuthHeader{}, fmt.Errorf("Vertex AI requires a location. Set GOOGLE_CLOUD_LOCATION or pass location in options.")
	}
	token, err := googleApplicationDefaultToken(options.Env)
	if err != nil {
		return vertexAuthHeader{}, err
	}
	return vertexAuthHeader{token: token}, nil
}

// isPlaceholderAPIKey is isPlaceholderApiKey: `<...>` markers are not keys.
func isPlaceholderAPIKey(key string) bool {
	return len(key) >= 2 && key[0] == '<' && key[len(key)-1] == '>' && !strings.Contains(key[1:len(key)-1], ">")
}

// googleADCCredentials is the part of a Google credentials file this build
// reads: authorized_user and service_account.
type googleADCCredentials struct {
	Type         string `json:"type"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
	TokenURI     string `json:"token_uri"`
	ClientEmail  string `json:"client_email"`
	PrivateKey   string `json:"private_key"`
	QuotaProject string `json:"quota_project_id"`
}

type googleADCTokenCacheEntry struct {
	token   string
	expires time.Time
}

var (
	googleADCTokenCache   = map[string]googleADCTokenCacheEntry{}
	googleADCTokenCacheMu sync.Mutex
)

// googleApplicationDefaultToken acquires an ADC access token. It is a local
// credential source: GOOGLE_OAUTH_ACCESS_TOKEN wins when set (the fake
// credential source used by tests), then GOOGLE_APPLICATION_CREDENTIALS (or the
// gcloud well-known file) is read and exchanged at its token_uri.
func googleApplicationDefaultToken(env map[string]string) (string, error) {
	if token := strings.TrimSpace(providerEnv("GOOGLE_OAUTH_ACCESS_TOKEN", env)); token != "" {
		return token, nil
	}
	path := providerEnv("GOOGLE_APPLICATION_CREDENTIALS", env)
	if path == "" {
		home, err := os.UserHomeDir()
		if err == nil {
			path = filepath.Join(home, strings.TrimPrefix(vertexADCFile, "~/"))
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("Could not load the default credentials. Browse to https://cloud.google.com/docs/authentication/getting-started for more information.")
	}
	var credentials googleADCCredentials
	if err := json.Unmarshal(raw, &credentials); err != nil {
		return "", fmt.Errorf("Could not load the default credentials. Browse to https://cloud.google.com/docs/authentication/getting-started for more information.")
	}
	key := path + "|" + credentials.ClientEmail + "|" + credentials.ClientID
	googleADCTokenCacheMu.Lock()
	if entry, ok := googleADCTokenCache[key]; ok && time.Now().Before(entry.expires) {
		googleADCTokenCacheMu.Unlock()
		return entry.token, nil
	}
	googleADCTokenCacheMu.Unlock()
	token, expires, err := exchangeGoogleCredentials(credentials)
	if err != nil {
		return "", err
	}
	googleADCTokenCacheMu.Lock()
	googleADCTokenCache[key] = googleADCTokenCacheEntry{token: token, expires: expires}
	googleADCTokenCacheMu.Unlock()
	return token, nil
}

// googleTokenResponse is the OAuth2 token endpoint answer.
type googleTokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
	TokenType   string `json:"token_type"`
}

// exchangeGoogleCredentials performs the authorized_user refresh_token grant or
// the service_account JWT-bearer grant at the credential's token_uri.
func exchangeGoogleCredentials(credentials googleADCCredentials) (string, time.Time, error) {
	tokenURI := credentials.TokenURI
	if tokenURI == "" {
		tokenURI = "https://oauth2.googleapis.com/token"
	}
	form := map[string]string{"grant_type": "refresh_token"}
	switch credentials.Type {
	case "authorized_user":
		form["client_id"] = credentials.ClientID
		form["client_secret"] = credentials.ClientSecret
		form["refresh_token"] = credentials.RefreshToken
	case "service_account":
		assertion, err := googleServiceAccountAssertion(credentials, tokenURI)
		if err != nil {
			return "", time.Time{}, err
		}
		form = map[string]string{"grant_type": "urn:ietf:params:oauth:grant-type:jwt-bearer", "assertion": assertion}
	default:
		return "", time.Time{}, fmt.Errorf("Unsupported Google credential type %q: expected authorized_user or service_account", credentials.Type)
	}
	response, err := http.PostForm(tokenURI, url.Values{
		"grant_type":    {form["grant_type"]},
		"client_id":     {form["client_id"]},
		"client_secret": {form["client_secret"]},
		"refresh_token": {form["refresh_token"]},
		"assertion":     {form["assertion"]},
	})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("Could not acquire Google credentials: %v", err)
	}
	defer response.Body.Close()
	body := readAllString(response.Body)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", time.Time{}, fmt.Errorf("Could not acquire Google credentials: %d %s", response.StatusCode, body)
	}
	var token googleTokenResponse
	if err := json.Unmarshal([]byte(body), &token); err != nil || token.AccessToken == "" {
		return "", time.Time{}, fmt.Errorf("Could not acquire Google credentials: unexpected token response")
	}
	expires := time.Now().Add(time.Duration(token.ExpiresIn) * time.Second)
	if token.ExpiresIn == 0 {
		expires = time.Now().Add(30 * time.Minute)
	}
	return token.AccessToken, expires, nil
}

// googleServiceAccountAssertion builds the RS256-signed JWT-bearer assertion
// a service-account ADC exchange uses.
func googleServiceAccountAssertion(credentials googleADCCredentials, audience string) (string, error) {
	block, _ := pem.Decode([]byte(credentials.PrivateKey))
	if block == nil {
		return "", fmt.Errorf("Could not acquire Google credentials: invalid service account private key")
	}
	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if rsaKey, ok := key.(*rsa.PrivateKey); ok {
			return signGoogleJWT(rsaKey, credentials, audience)
		}
	}
	rsaKey, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("Could not acquire Google credentials: invalid service account private key")
	}
	return signGoogleJWT(rsaKey, credentials, audience)
}

func signGoogleJWT(key *rsa.PrivateKey, credentials googleADCCredentials, audience string) (string, error) {
	now := time.Now().Unix()
	header := map[string]string{"alg": "RS256", "typ": "JWT"}
	claims := map[string]any{
		"iss":   credentials.ClientEmail,
		"scope": "https://www.googleapis.com/auth/cloud-platform",
		"aud":   audience,
		"iat":   now,
		"exp":   now + 3600,
	}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	unsigned := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}
