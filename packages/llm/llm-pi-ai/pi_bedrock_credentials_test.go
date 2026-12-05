// Replays the recorded Bedrock credential-source scenarios (testdata/pi-ai-wire.json,
// `via: "bedrock-credentials"`): the AWS SDK's own credential exchanges against
// local servers, replayed through this build's credential chain.
//
// The recorded env names the recorder's temp directory and its ephemeral
// ports; the replay rewrites those to this test's temp directory and servers
// and requires the same exchange (method, path+query, selected headers, form
// body) and the same Bedrock request afterwards (temporary keys in
// x-amz-security-token, unchanged body bytes).

package llmpiai

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type wireBedrockCredentialScenario struct {
	Name    string          `json:"name"`
	Via     string          `json:"via"`
	Model   json.RawMessage `json:"model"`
	Context json.RawMessage `json:"context"`
	Options struct {
		Env map[string]string `json:"env"`
	} `json:"options"`
	Fixtures           map[string]string                  `json:"fixtures"`
	CredentialRequests map[string][]wireCredentialRequest `json:"credentialRequests"`
	Requests           []wireRequest                      `json:"requests"`
	Events             []wireEvent                        `json:"events"`
	Final              json.RawMessage                    `json:"final"`
	After              struct {
		// TokenAfter is the aws-login cache file pi-ai rewrote after a refresh,
		// with the wall-clock expiry replaced by `{refreshedAt}`.
		TokenAfter string `json:"tokenAfter"`
	} `json:"after"`
}

// wireCredentialRequest is one recorded credential-source request.
type wireCredentialRequest struct {
	Method   string            `json:"method"`
	URL      string            `json:"url"`
	Headers  map[string]string `json:"headers"`
	Body     string            `json:"body"`
	Dpop     string            `json:"dpop"`
	Response struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	} `json:"response"`
}

func bedrockCredentialGoldens(t *testing.T) []wireBedrockCredentialScenario {
	t.Helper()
	raw, err := os.ReadFile(wireGoldenPath)
	if err != nil {
		t.Fatalf("read %s: %v", wireGoldenPath, err)
	}
	var golden struct {
		Scenarios []wireBedrockCredentialScenario `json:"scenarios"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("decode golden: %v", err)
	}
	out := make([]wireBedrockCredentialScenario, 0, len(golden.Scenarios))
	for _, scenario := range golden.Scenarios {
		if scenario.Via == "bedrock-credentials" {
			out = append(out, scenario)
		}
	}
	return out
}

// credentialServerReplay is one recorded credential source as a local server.
type credentialServerReplay struct {
	t    *testing.T
	url  string
	seen []string
	// dpops are the DPoP proofs this build sent (aws-login only).
	dpops []string
}

func (s *credentialServerReplay) handler(entries []wireCredentialRequest) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		target := r.URL.Path
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		s.seen = append(s.seen, r.Method+" "+target)
		if proof := r.Header.Get("DPoP"); proof != "" {
			s.dpops = append(s.dpops, proof)
		}
		index := len(s.seen) - 1
		if index >= len(entries) {
			s.t.Errorf("%s: unexpected request %s %s", s.url, r.Method, target)
			http.Error(w, "unexpected", http.StatusBadRequest)
			return
		}
		want := entries[index]
		if want.Method != r.Method || want.URL != target {
			s.t.Errorf("%s: request %d = %s %s, want %s %s", s.url, index, r.Method, target, want.Method, want.URL)
		}
		for name, value := range want.Headers {
			if got := r.Header.Get(name); !strings.EqualFold(got, value) {
				s.t.Errorf("%s: request %d header %s = %q, want %q", s.url, index, name, got, value)
			}
		}
		if want.Body != "" {
			got := string(body)
			if got != want.Body {
				// The only volatile member is the SDK's timestamped default
				// session name, which the recording pins explicitly, so a
				// difference here is a real one.
				s.t.Errorf("%s: request %d body:\n want %s\n  got %s", s.url, index, want.Body, got)
			}
		}
		status := want.Response.Status
		if status == 0 {
			status = http.StatusOK
		}
		w.Header().Set("content-type", "text/plain")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, want.Response.Body)
	}
}

func TestBedrockCredentialSourcesMatchPiAiExchange(t *testing.T) {
	scenarios := bedrockCredentialGoldens(t)
	if len(scenarios) == 0 {
		t.Fatal("no bedrock-credentials scenario in the golden")
	}
	for _, scenario := range scenarios {
		scenario := scenario
		t.Run(scenario.Name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range scenario.Fixtures {
				// A fixture may name the directory it is written into (`{dir}`),
				// which the recorded config then reaches the same way.
				content = strings.ReplaceAll(content, "{dir}", dir)
				path := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// Local servers stand in for the recorded endpoints.
			servers := map[string]*httptest.Server{}
			replays := map[string]*credentialServerReplay{}
			defer func() {
				for _, server := range servers {
					server.Close()
				}
			}()
			endpoints := map[string]string{}
			for source, entries := range scenario.CredentialRequests {
				replay := &credentialServerReplay{t: t, url: source}
				servers[source] = httptest.NewServer(replay.handler(entries))
				endpoints[source] = servers[source].URL
				replays[source] = replay
			}
			// Rewrite the recorded env: `{dir}` plus the recorder's endpoints.
			env := map[string]string{}
			for name, value := range scenario.Options.Env {
				for source, endpoint := range endpoints {
					value = strings.ReplaceAll(value, recordedEndpoint(scenario, source), endpoint)
				}
				env[name] = strings.ReplaceAll(value, "{dir}", dir)
			}

			// The Bedrock request itself is answered by the fake transport.
			var captured []capturedRequest
			var modelEntry piModelJSON
			if err := json.Unmarshal(scenario.Model, &modelEntry); err != nil {
				t.Fatalf("decode model: %v", err)
			}
			model, err := modelEntry.model()
			if err != nil {
				t.Fatalf("model: %v", err)
			}
			stream := testEventStreamFrame(map[string]string{
				":message-type": "event", ":event-type": "messageStart", ":content-type": "application/json",
			}, []byte(`{"role":"assistant"}`))
			frames := append(stream,
				testEventStreamFrame(map[string]string{
					":message-type": "event", ":event-type": "contentBlockDelta", ":content-type": "application/json",
				}, []byte(`{"contentBlockIndex":0,"delta":{"text":"Hello"}}`))...)
			frames = append(frames, testEventStreamFrame(map[string]string{
				":message-type": "event", ":event-type": "messageStop", ":content-type": "application/json",
			}, []byte(`{"stopReason":"end_turn"}`))...)
			transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
				body := []byte(nil)
				if request.Body != nil {
					body, _ = io.ReadAll(request.Body)
					request.Body = io.NopCloser(bytes.NewReader(body))
				}
				captured = append(captured, capturedRequest{method: request.Method, url: request.URL.String(), headers: request.Header.Clone(), body: string(body)})
				for _, server := range servers {
					if strings.HasPrefix(request.URL.String(), server.URL) {
						response, err := http.DefaultTransport.RoundTrip(request)
						return response, err
					}
				}
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
					Body:       io.NopCloser(strings.NewReader(string(frames))),
					Request:    request,
				}, nil
			})
			context := decodeWireContext(t, scenario.Context)
			client := &http.Client{Transport: transport}
			var events []piEvent
			for event := range streamBedrockConverse(client, model, normalizeContext(context), piStreamOptions{Env: env}) {
				events = append(events, event)
			}
			var wantFinal struct {
				StopReason   string  `json:"stopReason"`
				ErrorMessage *string `json:"errorMessage"`
			}
			if err := json.Unmarshal(scenario.Final, &wantFinal); err != nil {
				t.Fatalf("decode final: %v", err)
			}
			// The credential exchange happened as recorded.
			for source, entries := range scenario.CredentialRequests {
				if got, want := len(replays[source].seen), len(entries); got != want {
					t.Errorf("%s: %d credential requests, want %d (%v)", source, got, want, replays[source].seen)
				}
			}
			// Exactly one Bedrock request, with the temporary keys the exchange
			// produced, and the recorded body bytes.
			bedrockRequests := make([]capturedRequest, 0, len(captured))
			for _, request := range captured {
				isCredential := false
				for _, server := range servers {
					if strings.HasPrefix(request.url, server.URL) {
						isCredential = true
					}
				}
				if !isCredential {
					bedrockRequests = append(bedrockRequests, request)
				}
			}
			if len(bedrockRequests) != len(scenario.Requests) {
				t.Fatalf("bedrock requests = %d, want %d", len(bedrockRequests), len(scenario.Requests))
			}
			for index, want := range scenario.Requests {
				got := bedrockRequests[index]
				for name, value := range want.ComparableHeaders {
					if name == "x-amz-date" || name == "x-amz-content-sha256" {
						continue
					}
					if gotValue := got.headers.Get(name); !strings.EqualFold(gotValue, value) {
						t.Errorf("bedrock request %d header %s = %q, want %q", index, name, gotValue, value)
					}
				}
				if want.Body != nil && *want.Body != got.body {
					t.Errorf("bedrock request %d body differs:\n want %s\n  got %s", index, *want.Body, got.body)
				}
			}
			if len(events) == 0 {
				t.Fatal("no events")
			}
			final := events[len(events)-1]
			if final.Message == nil || final.Message.StopReason != wantFinal.StopReason {
				t.Fatalf("final = %+v, want stopReason %q", final, wantFinal.StopReason)
			}
			if wantFinal.ErrorMessage != nil {
				got := ""
				if final.Message.ErrorMessage != nil {
					got = *final.Message.ErrorMessage
				}
				if got != *wantFinal.ErrorMessage {
					t.Errorf("error message = %q, want %q", got, *wantFinal.ErrorMessage)
				}
			}
			// This build's own DPoP proof must verify against the session key too.
			for _, replay := range replays {
				for _, proof := range replay.dpops {
					// Minted by this build, so the wall-clock iat assertion applies.
					verifyDPoP(t, proof, dir, scenario, true)
				}
			}
			if replay := replays["signin"]; replay != nil {
				if len(replay.dpops) != len(replay.seen) {
					t.Errorf("%d DPoP proofs for %d sign-in requests", len(replay.dpops), len(replay.seen))
				}
			}
			checkLoginExchange(t, scenario, dir)
		})
	}
}

// recordedEndpoint finds the recorded local endpoint for one source in the
// scenario's env (the recorder's ephemeral port).
func recordedEndpoint(scenario wireBedrockCredentialScenario, source string) string {
	names := map[string][]string{
		"imds":   {"AWS_EC2_METADATA_SERVICE_ENDPOINT"},
		"sts":    {"AWS_ENDPOINT_URL_STS", "AWS_ENDPOINT_URL"},
		"sso":    {"AWS_ENDPOINT_URL_SSO", "AWS_ENDPOINT_URL"},
		"signin": {"AWS_ENDPOINT_URL_SIGNIN", "AWS_ENDPOINT_URL"},
	}
	for _, name := range names[source] {
		if value := scenario.Options.Env[name]; strings.HasPrefix(value, "http://127.0.0.1:") {
			return value
		}
	}
	return ""
}

// checkLoginExchange verifies the aws-login halves that cannot be compared byte
// for byte: the DPoP proof is per-request (a fresh jti, the current time and an
// ECDSA signature) and the rewritten token carries the wall-clock expiry.
func checkLoginExchange(t *testing.T, scenario wireBedrockCredentialScenario, dir string) {
	t.Helper()
	if entries := scenario.CredentialRequests["signin"]; len(entries) == 1 {
		proof := entries[0].Dpop
		if proof == "" {
			t.Fatal("recorded sign-in request carries no DPoP proof")
		}
		// A recorded proof was minted when the fixture was captured, so its iat
		// is not the current time; only structure and signature apply here.
		verifyDPoP(t, proof, dir, scenario, false)
	}
	if scenario.After.TokenAfter == "" {
		return
	}
	// The replay rewrote its own cache file: same document, real expiry.
	for name, content := range scenario.Fixtures {
		if !strings.HasPrefix(name, ".aws/login/cache/") {
			continue
		}
		path := filepath.Join(dir, name)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read rewritten token: %v", err)
		}
		parsed, err := jsParse(raw)
		if err != nil {
			t.Fatalf("parse rewritten token: %v", err)
		}
		token, ok := jsObjectOf(parsed)
		if !ok {
			t.Fatalf("rewritten token is not an object")
		}
		access, _ := jsObjectOf(mustField(token, "accessToken"))
		expiresAt, _ := strField(access, "expiresAt")
		_ = access
		expiration, err := awsParseTime(expiresAt)
		if err != nil {
			t.Fatalf("rewritten expiresAt %q: %v", expiresAt, err)
		}
		remaining := time.Until(expiration)
		if remaining < 10*time.Minute || remaining > 16*time.Minute {
			t.Errorf("rewritten expiresAt is %v away, want the recorded expiresIn (900s)", remaining)
		}
		// Mask the one wall-clock member in the file's own text and compare the
		// rest byte for byte, so key order, indentation and the missing trailing
		// newline are all pinned.
		masked := strings.Replace(string(raw), expiresAt, "{refreshedAt}", 1)
		if masked != scenario.After.TokenAfter {
			t.Errorf("rewritten token file\n want %s\n  got %s", scenario.After.TokenAfter, masked)
		}
		_ = content
	}
}

// verifyDPoP checks a proof against the session key in the fixtures: the JWK is
// that key's public half, the payload names the recorded request, and the ES256
// signature verifies over the header and payload. mintedNow gates the iat claim
// against the wall clock, which only holds for proofs this build minted.
func verifyDPoP(t *testing.T, proof string, dir string, scenario wireBedrockCredentialScenario, mintedNow bool) {
	t.Helper()
	parts := strings.Split(proof, ".")
	if len(parts) != 3 {
		t.Fatalf("proof has %d segments, want 3", len(parts))
	}
	headerRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("proof header: %v", err)
	}
	payloadRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("proof payload: %v", err)
	}
	header, err := jsParse(headerRaw)
	if err != nil {
		t.Fatalf("proof header JSON: %v", err)
	}
	headerObject, _ := jsObjectOf(header)
	if alg, _ := strField(headerObject, "alg"); alg != "ES256" {
		t.Errorf("proof alg = %q, want ES256", alg)
	}
	if typ, _ := strField(headerObject, "typ"); typ != "dpop+jwt" {
		t.Errorf("proof typ = %q, want dpop+jwt", typ)
	}
	payload, err := jsParse(payloadRaw)
	if err != nil {
		t.Fatalf("proof payload JSON: %v", err)
	}
	payloadObject, _ := jsObjectOf(payload)
	if htm, _ := strField(payloadObject, "htm"); htm != http.MethodPost {
		t.Errorf("proof htm = %q, want POST", htm)
	}
	htu, _ := strField(payloadObject, "htu")
	if !strings.HasSuffix(htu, "/v1/token") {
		t.Errorf("proof htu = %q, want the token endpoint", htu)
	}
	iat, ok := numField(payloadObject, "iat")
	if !ok {
		t.Errorf("proof carries no iat claim")
	} else if mintedNow && math.Abs(float64(time.Now().Unix())-iat) > 600 {
		t.Errorf("proof iat = %v, want the current time", iat)
	}
	// The key half comes from the fixture the scenario wrote.
	var keyPEM string
	for name, content := range scenario.Fixtures {
		if !strings.HasPrefix(name, ".aws/login/cache/") {
			continue
		}
		parsed, err := jsParse([]byte(content))
		if err != nil {
			t.Fatalf("fixture token: %v", err)
		}
		token, _ := jsObjectOf(parsed)
		keyPEM, _ = strField(token, "dpopKey")
	}
	block, _ := pem.Decode([]byte(keyPEM))
	if block == nil {
		t.Fatal("fixture has no DPoP key")
	}
	privateKey, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil {
		t.Fatalf("fixture key: %v", err)
	}
	jwk, _ := jsObjectOf(mustField(headerObject, "jwk"))
	x, _ := strField(jwk, "x")
	y, _ := strField(jwk, "y")
	if x != base64URL(awsPadBytes(privateKey.X.Bytes(), 32)) || y != base64URL(awsPadBytes(privateKey.Y.Bytes(), 32)) {
		t.Errorf("proof JWK does not match the session key")
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("proof signature: %v", err)
	}
	if len(signature) != 64 {
		t.Fatalf("proof signature is %d bytes, want 64", len(signature))
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r := new(big.Int).SetBytes(signature[:32])
	s := new(big.Int).SetBytes(signature[32:])
	if !ecdsa.Verify(&privateKey.PublicKey, digest[:], r, s) {
		t.Error("proof signature does not verify against the session key")
	}
}
