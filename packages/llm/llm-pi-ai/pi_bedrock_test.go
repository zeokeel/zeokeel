// Port of pi-ai 1.7.0 api/bedrock-converse-stream.js wire behaviour for the
// parts the stream golden does not carry: SigV4 signing, credential sources,
// region/endpoint resolution and the event-stream decoder.

package llmpiai

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type sigv4Golden struct {
	Vectors []struct {
		Name        string           `json:"name"`
		Credentials sigv4Credentials `json:"credentials"`
		Region      string           `json:"region"`
		Service     string           `json:"service"`
		SigningDate string           `json:"signingDate"`
		Request     struct {
			Method     string            `json:"method"`
			Hostname   string            `json:"hostname"`
			Path       string            `json:"path"`
			Query      map[string]string `json:"query"`
			Headers    map[string]string `json:"headers"`
			BodyBase64 *string           `json:"bodyBase64"`
		} `json:"request"`
		Expected struct {
			Authorization string  `json:"authorization"`
			AmzDate       string  `json:"amzDate"`
			ContentSha256 *string `json:"contentSha256"`
			SecurityToken *string `json:"securityToken"`
		} `json:"expected"`
	} `json:"sigv4Vectors"`
}

type sigv4Credentials struct {
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken"`
}

// TestBedrockSigV4MatchesAWSSDKSigVectors signs the recorded requests with the
// same key and date @smithy/signature-v4 used and requires the same
// Authorization header.
func TestBedrockSigV4MatchesAWSSDKSigVectors(t *testing.T) {
	raw, err := os.ReadFile(wireGoldenPath)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	golden := sigv4Golden{}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("decode golden: %v", err)
	}
	if len(golden.Vectors) == 0 {
		t.Fatal("golden has no sigv4Vectors")
	}
	for _, vector := range golden.Vectors {
		vector := vector
		t.Run(vector.Name, func(t *testing.T) {
			body := []byte{}
			if vector.Request.BodyBase64 != nil {
				decoded, err := base64.StdEncoding.DecodeString(*vector.Request.BodyBase64)
				if err != nil {
					t.Fatalf("body: %v", err)
				}
				body = decoded
			}
			endpoint := "https://" + vector.Request.Hostname + vector.Request.Path
			if len(vector.Request.Query) > 0 {
				values := make([]string, 0, len(vector.Request.Query))
				for name, value := range vector.Request.Query {
					values = append(values, name+"="+value)
				}
				endpoint += "?" + strings.Join(values, "&")
			}
			request, err := http.NewRequest(vector.Request.Method, endpoint, bytes.NewReader(body))
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			request.Host = ""
			for name, value := range vector.Request.Headers {
				if strings.EqualFold(name, "host") {
					request.Host = value
					continue
				}
				request.Header.Set(name, value)
			}
			signingDate, err := time.Parse("2006-01-02T15:04:05Z", vector.SigningDate)
			if err != nil {
				t.Fatalf("signing date: %v", err)
			}
			signBedrockRequestAt(request, bedrockCredentials{
				accessKey:    vector.Credentials.AccessKeyID,
				secretKey:    vector.Credentials.SecretAccessKey,
				sessionToken: vector.Credentials.SessionToken,
			}, body, vector.Region, vector.Service, signingDate)
			if got := request.Header.Get("Authorization"); got != vector.Expected.Authorization {
				t.Errorf("authorization:\n want %s\n  got %s", vector.Expected.Authorization, got)
			}
			if got := request.Header.Get("x-amz-date"); got != vector.Expected.AmzDate {
				t.Errorf("x-amz-date: want %s, got %s", vector.Expected.AmzDate, got)
			}
		})
	}
}

// TestBedrockCredentialsReadLocalSources covers the local credential sources:
// the shared credentials file, static env keys and the bearer token.
func TestBedrockCredentialsReadLocalSources(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "credentials")
	content := "[default]\naws_access_key_id = AKIDDEFAULT\naws_secret_access_key = secret-default\n\n[work]\naws_access_key_id = AKIDWORK\naws_secret_access_key = secret-work\naws_session_token = token-work\n"
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	creds, err := resolveBedrockCredentials(http.DefaultClient, piStreamOptions{Env: map[string]string{
		"AWS_SHARED_CREDENTIALS_FILE": file,
		"AWS_PROFILE":                 "work",
	}})
	if err != nil || creds.accessKey != "AKIDWORK" || creds.secretKey != "secret-work" || creds.sessionToken != "token-work" {
		t.Fatalf("profile credentials = %+v, %v", creds, err)
	}
	creds, err = resolveBedrockCredentials(http.DefaultClient, piStreamOptions{Env: map[string]string{
		"AWS_SHARED_CREDENTIALS_FILE": file,
		"AWS_ACCESS_KEY_ID":           "AKIDENV",
		"AWS_SECRET_ACCESS_KEY":       "secret-env",
	}})
	if err != nil || creds.accessKey != "AKIDENV" {
		t.Fatalf("env credentials = %+v, %v", creds, err)
	}
	bearer := "bedrock-api-key-test"
	creds, err = resolveBedrockCredentials(http.DefaultClient, piStreamOptions{APIKey: &bearer, Env: map[string]string{"AWS_BEARER_TOKEN_BEDROCK": "env-token"}})
	if err != nil || creds.bearer != bearer {
		t.Fatalf("bearer credentials = %+v, %v", creds, err)
	}
	// IMDS is disabled: without it the chain would probe the link-local
	// metadata endpoint (as the AWS SDK does) and wait for its timeout.
	empty, err := resolveBedrockCredentials(http.DefaultClient, piStreamOptions{Env: map[string]string{
		"AWS_SHARED_CREDENTIALS_FILE": filepath.Join(dir, "missing"),
		"AWS_EC2_METADATA_DISABLED":   "1",
	}})
	if err == nil || empty.accessKey != "" {
		t.Fatalf("missing credentials = %+v, %v", empty, err)
	}
}

// TestBedrockEndpointResolvesRegionAndOverride pins the endpoint rules.
func TestBedrockEndpointResolvesRegionAndOverride(t *testing.T) {
	model := &piModel{ID: "anthropic.claude-fable-5", BaseURL: "https://bedrock-runtime.us-east-1.amazonaws.com"}
	endpoint, err := bedrockEndpoint(model, piStreamOptions{Env: map[string]string{"AWS_REGION": "eu-west-1"}})
	if err != nil || endpoint != "https://bedrock-runtime.eu-west-1.amazonaws.com" {
		t.Fatalf("endpoint = %q, %v", endpoint, err)
	}
	endpoint, err = bedrockEndpoint(model, piStreamOptions{Env: map[string]string{}})
	if err != nil || endpoint != "https://bedrock-runtime.us-east-1.amazonaws.com" {
		t.Fatalf("catalog endpoint = %q, %v", endpoint, err)
	}
	custom := &piModel{ID: "m", BaseURL: "https://vpce-1.bedrock-runtime.us-east-1.vpce.amazonaws.com"}
	endpoint, err = bedrockEndpoint(custom, piStreamOptions{Env: map[string]string{"AWS_REGION": "us-east-1"}})
	if err != nil || endpoint != custom.BaseURL {
		t.Fatalf("custom endpoint = %q, %v", endpoint, err)
	}
	if region := bedrockRegion(&piModel{ID: "arn:aws:bedrock:ap-northeast-1:123:inference-profile/x"}, piStreamOptions{}); region != "ap-northeast-1" {
		t.Fatalf("ARN region = %q", region)
	}
}

// TestBedrockEventStreamRejectsCorruptFrames requires the CRC checks.
func TestBedrockEventStreamRejectsCorruptFrames(t *testing.T) {
	frame := testEventStreamFrame(map[string]string{
		":message-type": "event", ":event-type": "messageStart", ":content-type": "application/json",
	}, []byte(`{"role":"assistant"}`))
	var frames []bedrockFrame
	if err := readBedrockEventStream(bytes.NewReader(frame), func(f bedrockFrame) bool {
		frames = append(frames, f)
		return true
	}); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(frames) != 1 || frames[0].eventType != "messageStart" || string(frames[0].payload) != `{"role":"assistant"}` {
		t.Fatalf("frames = %+v", frames)
	}
	corrupt := append([]byte{}, frame...)
	corrupt[len(corrupt)-1] ^= 0xff
	if err := readBedrockEventStream(bytes.NewReader(corrupt), func(bedrockFrame) bool { return true }); err == nil {
		t.Fatal("corrupt frame decoded without error")
	}
	// A frame whose declared length runs past the body is an error, not EOF.
	truncated := frame[:len(frame)-4]
	if err := readBedrockEventStream(bytes.NewReader(truncated), func(bedrockFrame) bool { return true }); err == nil {
		t.Fatal("truncated frame decoded without error")
	}
}

// testEventStreamFrame encodes one AWS event-stream frame.
func testEventStreamFrame(headers map[string]string, payload []byte) []byte {
	var encoded bytes.Buffer
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	// Deterministic order.
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	for _, name := range names {
		value := headers[name]
		encoded.WriteByte(byte(len(name)))
		encoded.WriteString(name)
		encoded.WriteByte(7)
		encoded.WriteByte(byte(len(value) >> 8))
		encoded.WriteByte(byte(len(value) & 0xff))
		encoded.WriteString(value)
	}
	total := 12 + encoded.Len() + len(payload) + 4
	prelude := make([]byte, 8)
	prelude[0] = byte(total >> 24)
	prelude[1] = byte(total >> 16)
	prelude[2] = byte(total >> 8)
	prelude[3] = byte(total)
	prelude[4] = byte(encoded.Len() >> 24)
	prelude[5] = byte(encoded.Len() >> 16)
	prelude[6] = byte(encoded.Len() >> 8)
	prelude[7] = byte(encoded.Len())
	message := append([]byte{}, prelude...)
	preludeCRC := crc32.ChecksumIEEE(prelude)
	message = append(message, byte(preludeCRC>>24), byte(preludeCRC>>16), byte(preludeCRC>>8), byte(preludeCRC))
	message = append(message, encoded.Bytes()...)
	message = append(message, payload...)
	messageCRC := crc32.ChecksumIEEE(message)
	message = append(message, byte(messageCRC>>24), byte(messageCRC>>16), byte(messageCRC>>8), byte(messageCRC))
	return message
}

// TestBedrockRequestCarriesEncodedPathAndSignature exercises the production
// request path: the model id stays percent-encoded and a SigV4 request signs
// the host and the escaped path.
func TestBedrockRequestCarriesEncodedPathAndSignature(t *testing.T) {
	var captured *http.Request
	var capturedBody []byte
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		captured = request
		capturedBody = []byte(readAllString(request.Body))
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
			Body: io.NopCloser(bytes.NewReader(testEventStreamFrame(
				map[string]string{":message-type": "event", ":event-type": "messageStop", ":content-type": "application/json"},
				[]byte(`{"stopReason":"end_turn"}`),
			))),
			Request: request,
		}, nil
	})
	model := &piModel{
		ID:        "arn:aws:bedrock:us-east-1:123456789012:inference-profile/us.anthropic.claude-fable-5",
		API:       "bedrock-converse-stream",
		Provider:  "amazon-bedrock",
		BaseURL:   "https://bedrock-runtime.us-east-1.amazonaws.com",
		MaxTokens: 128000,
	}
	messages := []*piMessage{{Role: roleUser, UserText: strPtr("hi")}}
	options := piStreamOptions{
		Env: map[string]string{
			"AWS_REGION":            "us-east-1",
			"AWS_ACCESS_KEY_ID":     "AKIDEXAMPLE",
			"AWS_SECRET_ACCESS_KEY": "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY",
		},
	}
	for range streamBedrockConverse(&http.Client{Transport: transport}, model, messages, options) {
	}
	if captured == nil {
		t.Fatal("no request sent")
	}
	if !strings.Contains(captured.URL.EscapedPath(), "%3A") || !strings.Contains(captured.URL.EscapedPath(), "%2Fus.anthropic") {
		t.Fatalf("escaped path = %q", captured.URL.EscapedPath())
	}
	authorization := captured.Header.Get("Authorization")
	if !strings.HasPrefix(authorization, "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/") ||
		!strings.Contains(authorization, "SignedHeaders=content-type;host;x-amz-content-sha256;x-amz-date") {
		t.Fatalf("authorization = %q", authorization)
	}
	if !bytes.Contains(capturedBody, []byte(`"messages":[{"role":"user","content":[{"text":"hi"},{"cachePoint":{"type":"default"}}]}]`)) {
		t.Fatalf("body = %s", capturedBody)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }
