// Go-only: AWS credentials, region/endpoint resolution and SigV4 signing for
// the Bedrock protocol (api/bedrock-converse-stream.js's client configuration
// and @aws-sdk/signature-v4). Credential sources are local: a bearer token, the
// AWS_* environment variables or a shared credentials/profile file.

package llmpiai

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// bedrockCredentials is the resolved credential for one request.
type bedrockCredentials struct {
	bearer       string
	accessKey    string
	secretKey    string
	sessionToken string
}

// resolveBedrockCredentials mirrors the Bedrock auth resolution: an explicit
// key is the bearer token; then AWS_BEDROCK_SKIP_AUTH's dummies, the bearer
// environment variable, and otherwise the SDK credential chain (environment,
// profile with SSO / assume-role / web-identity, web-identity environment,
// container endpoint, IMDS) — see pi_bedrock_credentials.go.
func resolveBedrockCredentials(client *http.Client, options piStreamOptions) (bedrockCredentials, error) {
	skipAuth := providerEnv("AWS_BEDROCK_SKIP_AUTH", options.Env) == "1"
	bearer := ""
	if options.APIKey != nil {
		bearer = *options.APIKey
	}
	if bearer == "" {
		bearer = providerEnv("AWS_BEARER_TOKEN_BEDROCK", options.Env)
	}
	if skipAuth {
		return bedrockCredentials{accessKey: "dummy-access-key", secretKey: "dummy-secret-key"}, nil
	}
	if bearer != "" {
		return bedrockCredentials{bearer: bearer}, nil
	}
	credential, err := resolveAWSChain(options.Env, client)
	if err != nil {
		// pi-ai's catch reports the credential chain's own error text (the SDK's
		// message is what a caller sees in DSH); the golden's `mfa-profile`
		// scenario pins it.
		return bedrockCredentials{}, err
	}
	return bedrockCredentials{
		accessKey: credential.AccessKey, secretKey: credential.SecretKey, sessionToken: credential.SessionToken,
	}, nil
}

// bedrockRegion is getConfiguredBedrockRegion plus the model/endpoint
// fallbacks.
func bedrockRegion(model *piModel, options piStreamOptions) string {
	if match := bedrockARNRegion.FindStringSubmatch(model.ID); match != nil {
		return match[1]
	}
	for _, name := range []string{"AWS_REGION", "AWS_DEFAULT_REGION"} {
		if value := providerEnv(name, options.Env); value != "" {
			return value
		}
	}
	if region := bedrockEndpointRegion(model.BaseURL); region != "" {
		return region
	}
	return "us-east-1"
}

var bedrockARNRegion = regexp.MustCompile(`^arn:aws(?:-[a-z0-9-]+)?:bedrock:([a-z0-9-]+):`)

// bedrockEndpointRegion is getStandardBedrockEndpointRegion.
func bedrockEndpointRegion(baseURL string) string {
	parsed, err := parseURL(baseURL)
	if err != nil {
		return ""
	}
	match := bedrockStandardEndpoint.FindStringSubmatch(strings.ToLower(parsed.Hostname()))
	if match == nil {
		return ""
	}
	return match[1]
}

var bedrockStandardEndpoint = regexp.MustCompile(`^bedrock-runtime(?:-fips)?\.([a-z0-9-]+)\.amazonaws\.com(?:\.cn)?$`)

// bedrockEndpoint is the client endpoint: a custom model baseUrl, or the
// regional Bedrock runtime endpoint.
func bedrockEndpoint(model *piModel, options piStreamOptions) (string, error) {
	baseURL := strings.TrimSpace(model.BaseURL)
	region := bedrockRegion(model, options)
	standard := bedrockEndpointRegion(baseURL) != ""
	if baseURL != "" && (!standard || (providerEnv("AWS_REGION", options.Env) == "" && providerEnv("AWS_DEFAULT_REGION", options.Env) == "")) {
		return strings.TrimRight(baseURL, "/"), nil
	}
	if region == "" {
		return "", fmt.Errorf("Bedrock region is required")
	}
	return "https://bedrock-runtime." + region + ".amazonaws.com", nil
}

// signBedrockRequest applies SigV4 (service "bedrock") to the request.
func signBedrockRequest(request *http.Request, creds bedrockCredentials, payload []byte, region string) {
	now := time.Now().UTC()
	signBedrockRequestAt(request, creds, payload, region, "bedrock", now)
}

// signBedrockRequestAt signs with an explicit time (the golden vectors pin it).
func signBedrockRequestAt(request *http.Request, creds bedrockCredentials, payload []byte, region, service string, now time.Time) {
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	payloadHash := sha256Hex(payload)
	request.Header.Set("x-amz-date", amzDate)
	request.Header.Set("x-amz-content-sha256", payloadHash)
	if creds.sessionToken != "" {
		request.Header.Set("x-amz-security-token", creds.sessionToken)
	}
	canonicalURI := sigv4CanonicalURI(request.URL)
	canonicalQuery := canonicalQueryString(request.URL)
	type headerPair struct{ name, value string }
	var pairs []headerPair
	for name, values := range request.Header {
		lower := strings.ToLower(name)
		switch lower {
		case "authorization", "user-agent", "content-length", "transfer-encoding", "connection":
			continue
		}
		pairs = append(pairs, headerPair{lower, strings.Join(strings.Fields(strings.Join(values, ",")), " ")})
	}
	if request.Host != "" {
		pairs = append(pairs, headerPair{"host", request.Host})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].name < pairs[j].name })
	var canonicalHeaders strings.Builder
	names := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		canonicalHeaders.WriteString(pair.name)
		canonicalHeaders.WriteString(":")
		canonicalHeaders.WriteString(pair.value)
		canonicalHeaders.WriteString("\n")
		names = append(names, pair.name)
	}
	signedHeaders := strings.Join(names, ";")
	canonicalRequest := strings.Join([]string{
		request.Method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")
	scope := dateStamp + "/" + region + "/" + service + "/aws4_request"
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonicalRequest)),
	}, "\n")
	key := hmacSHA256([]byte("AWS4"+creds.secretKey), dateStamp)
	key = hmacSHA256(key, region)
	key = hmacSHA256(key, service)
	key = hmacSHA256(key, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(key, stringToSign))
	authorization := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		creds.accessKey, scope, signedHeaders, signature)
	request.Header.Set("Authorization", authorization)
}

// sigv4CanonicalURI is @smithy/signature-v4 getCanonicalPath: the request's
// *escaped* path is URI-escaped again ("%" becomes "%25"), then %2F becomes
// "/". Callers pass the URI-encoded path, so a model id's ":" arrives as %3A
// and is signed as %253A, exactly as the AWS SDK signs it.
func sigv4CanonicalURI(u *url.URL) string {
	escaped := u.EscapedPath()
	if escaped == "" {
		return "/"
	}
	normalized := ""
	if strings.HasPrefix(escaped, "/") {
		normalized = "/"
	}
	segments := []string{}
	for _, segment := range strings.Split(escaped, "/") {
		switch segment {
		case "", ".":
			continue
		case "..":
			if len(segments) > 0 {
				segments = segments[:len(segments)-1]
			}
		default:
			segments = append(segments, segment)
		}
	}
	normalized += strings.Join(segments, "/")
	if len(segments) > 0 && strings.HasSuffix(escaped, "/") {
		normalized += "/"
	}
	return strings.ReplaceAll(sigv4Escape(normalized), "%2F", "/")
}

// canonicalQueryString is SigV4's canonical (sorted, encoded) query string.
func canonicalQueryString(u *url.URL) string {
	if u.RawQuery == "" {
		return ""
	}
	values, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return u.RawQuery
	}
	type pair struct{ name, value string }
	var pairs []pair
	for name, entries := range values {
		for _, entry := range entries {
			pairs = append(pairs, pair{sigv4Escape(name), sigv4Escape(entry)})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].name == pairs[j].name {
			return pairs[i].value < pairs[j].value
		}
		return pairs[i].name < pairs[j].name
	})
	var b strings.Builder
	for i, entry := range pairs {
		if i > 0 {
			b.WriteString("&")
		}
		b.WriteString(entry.name)
		b.WriteString("=")
		b.WriteString(entry.value)
	}
	return b.String()
}

// sigv4Escape is the SigV4 URI encoding (unreserved characters stay).
func sigv4Escape(text string) string {
	var b strings.Builder
	for _, r := range []byte(text) {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
			r == '-' || r == '_' || r == '.' || r == '~' {
			b.WriteByte(r)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", r)
	}
	return b.String()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}
