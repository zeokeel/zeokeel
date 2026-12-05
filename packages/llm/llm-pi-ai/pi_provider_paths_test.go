// Port of pi-ai 1.7.0 api/{google-vertex,azure-openai-config,pi-messages,
// mistral-conversations}.js behaviour that the stream golden does not reach:
// credential acquisition (ADC), endpoint resolution, error text and event
// validation.

package llmpiai

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// TestVertexADCRefreshTokenPath streams through a local fake ADC token
// endpoint: the fixture is an authorized_user credential whose token_uri is
// the test server.
func TestVertexADCRefreshTokenPath(t *testing.T) {
	tokenCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenCalls++
		if err := r.ParseForm(); err != nil {
			t.Errorf("token form: %v", err)
		}
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "refresh-1" {
			t.Errorf("token form = %v", r.Form)
		}
		io.WriteString(w, `{"access_token":"fake-access-token","expires_in":3600,"token_type":"Bearer"}`)
	}))
	defer server.Close()
	dir := t.TempDir()
	adcPath := filepath.Join(dir, "adc.json")
	adc := map[string]any{
		"type": "authorized_user", "client_id": "client-1", "client_secret": "secret-1",
		"refresh_token": "refresh-1", "token_uri": server.URL,
	}
	raw, _ := json.Marshal(adc)
	if err := os.WriteFile(adcPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var captured *http.Request
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		captured = request
		body := "data: " + `{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":1,"totalTokenCount":3}}` + "\n\n"
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
	})
	model := &piModel{ID: "gemini-2.5-flash", API: "google-vertex", Provider: "google-vertex", MaxTokens: 65536, Reasoning: true}
	options := piStreamOptions{
		Env: map[string]string{
			"GOOGLE_CLOUD_PROJECT":           "proj-1",
			"GOOGLE_CLOUD_LOCATION":          "us-central1",
			"GOOGLE_APPLICATION_CREDENTIALS": adcPath,
		},
	}
	var final *piMessage
	for event := range streamGoogleVertex(&http.Client{Transport: transport}, model, []*piMessage{{Role: roleUser, UserText: strPtr("hi")}}, options) {
		if event.Message != nil {
			final = event.Message
		}
	}
	if captured == nil || final == nil || final.StopReason != "stop" {
		t.Fatalf("captured=%v final=%+v", captured, final)
	}
	want := "https://us-central1-aiplatform.googleapis.com/v1/projects/proj-1/locations/us-central1/publishers/google/models/gemini-2.5-flash:streamGenerateContent?alt=sse"
	if captured.URL.String() != want {
		t.Fatalf("url = %s", captured.URL)
	}
	if got := captured.Header.Get("Authorization"); got != "Bearer fake-access-token" {
		t.Fatalf("authorization = %q", got)
	}
	if captured.Header.Get("x-goog-api-key") != "" {
		t.Fatalf("ADC request carried an api key header")
	}
	// The token is cached for later requests in the same process.
	if _, err := googleApplicationDefaultToken(options.Env); err != nil {
		t.Fatalf("second token: %v", err)
	}
	if tokenCalls != 1 {
		t.Fatalf("token endpoint calls = %d", tokenCalls)
	}
}

// TestVertexServiceAccountJWTGrant signs the assertion with an RSA key and
// verifies it at the local token endpoint.
func TestVertexServiceAccountJWTGrant(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encoded})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("token form: %v", err)
		}
		if r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
			t.Errorf("grant_type = %q", r.Form.Get("grant_type"))
		}
		assertion := r.Form.Get("assertion")
		parts := strings.Split(assertion, ".")
		if len(parts) != 3 {
			t.Fatalf("assertion = %q", assertion)
		}
		signature, err := base64.RawURLEncoding.DecodeString(parts[2])
		if err != nil {
			t.Fatalf("signature: %v", err)
		}
		digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if err := rsa.VerifyPKCS1v15(&key.PublicKey, 5, digest[:], signature); err != nil {
			t.Fatalf("assertion signature: %v", err)
		}
		claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
		if !strings.Contains(string(claims), `"iss":"sa@proj.iam.gserviceaccount.com"`) {
			t.Errorf("claims = %s", claims)
		}
		io.WriteString(w, `{"access_token":"sa-token","expires_in":3600}`)
	}))
	defer server.Close()
	dir := t.TempDir()
	adcPath := filepath.Join(dir, "adc.json")
	adc := map[string]any{
		"type": "service_account", "client_email": "sa@proj.iam.gserviceaccount.com",
		"private_key": string(pemKey), "token_uri": server.URL,
	}
	raw, _ := json.Marshal(adc)
	if err := os.WriteFile(adcPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	token, err := googleApplicationDefaultToken(map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": adcPath})
	if err != nil || token != "sa-token" {
		t.Fatalf("token = %q, %v", token, err)
	}
}

// TestVertexAdvertisedPlaceholderUsesADC requires the "<...>" credential
// marker to select ADC rather than being sent as a key.
func TestVertexAdvertisedPlaceholderUsesADC(t *testing.T) {
	marker := "<gcp-vertex-credentials>"
	options := piStreamOptions{APIKey: &marker, Env: map[string]string{
		"GOOGLE_OAUTH_ACCESS_TOKEN": "local-token",
		"GOOGLE_CLOUD_PROJECT":      "proj-1",
		"GOOGLE_CLOUD_LOCATION":     "us-central1",
	}}
	auth, err := googleVertexAuthHeader(&piModel{ID: "m", Provider: "google-vertex"}, options)
	if err != nil || auth.apiKey != "" || auth.token != "local-token" {
		t.Fatalf("auth = %+v, %v", auth, err)
	}
	key := "explicit-key"
	auth, err = googleVertexAuthHeader(&piModel{ID: "m"}, piStreamOptions{APIKey: &key})
	if err != nil || auth.apiKey != "explicit-key" {
		t.Fatalf("api key auth = %+v, %v", auth, err)
	}
}

// TestAzureBaseURLNormalization is normalizeAzureBaseUrl plus the deployment
// map.
func TestAzureBaseURLNormalization(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://res.openai.azure.com", "https://res.openai.azure.com/openai/v1"},
		{"https://res.openai.azure.com/", "https://res.openai.azure.com/openai/v1"},
		{"https://res.cognitiveservices.azure.com/openai", "https://res.cognitiveservices.azure.com/openai/v1"},
		{"https://res.ai.azure.com/openai/v1/responses", "https://res.ai.azure.com/openai/v1"},
		{"https://gateway.example.com/azure", "https://gateway.example.com/azure"},
	}
	for _, c := range cases {
		got, err := normalizeAzureBaseURL(c.in)
		if err != nil || got != c.want {
			t.Errorf("normalize(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	if _, err := normalizeAzureBaseURL("not a url"); err == nil {
		t.Error("invalid URL accepted")
	}
	model := &piModel{ID: "gpt-4o"}
	options := responsesOptions{piStreamOptions: piStreamOptions{Env: map[string]string{
		"AZURE_OPENAI_DEPLOYMENT_NAME_MAP": "gpt-4o=prod-gpt4o, other=prod-other",
	}}}
	if got := resolveDeploymentName(model, options); got != "prod-gpt4o" {
		t.Errorf("deployment = %q", got)
	}
	if got := resolveDeploymentName(&piModel{ID: "unmapped"}, options); got != "unmapped" {
		t.Errorf("unmapped deployment = %q", got)
	}
	config, err := resolveAzureConfig(&piModel{ID: "gpt-4o", BaseURL: "https://res.openai.azure.com"}, responsesOptions{piStreamOptions: piStreamOptions{Env: map[string]string{"AZURE_OPENAI_API_VERSION": "2026-01-01"}}})
	if err != nil || config.apiVersion != "2026-01-01" || config.baseURL != "https://res.openai.azure.com/openai/v1" {
		t.Fatalf("config = %+v, %v", config, err)
	}
}

// TestMistralToolCallIDDerivation pins deriveMistralToolCallId.
func TestMistralToolCallIDDerivation(t *testing.T) {
	// Nine alphanumerics survive unchanged; anything else is hashed to nine.
	if got := deriveMistralToolCallID("call_12345", 0); got != "call12345" {
		t.Fatalf("short id = %q", got)
	}
	if got := deriveMistralToolCallID("call|with|pipes", 0); len(got) != mistralToolCallIDLength || strings.ContainsAny(got, "|_") {
		t.Fatalf("derived = %q", got)
	}
	if first, second := deriveMistralToolCallID("same", 0), deriveMistralToolCallID("same", 1); first == second {
		t.Fatalf("attempt suffix ignored: %q", first)
	}
	if got := deriveMistralToolCallID("abcdefghi", 0); got != "abcdefghi" {
		t.Fatalf("exact length = %q", got)
	}
}

// TestMistralErrorFormatting is formatMistralError.
func TestMistralErrorFormatting(t *testing.T) {
	err := formatMistralError(&mistralHTTPError{status: 422, body: `{"message":"Invalid model"}`, statusText: "Unprocessable Entity"})
	if err != `Mistral API error (422): {"message":"Invalid model"}` {
		t.Fatalf("error = %q", err)
	}
	err = formatMistralError(&mistralHTTPError{status: 503, statusText: "Service Unavailable"})
	if err != "Mistral API error (503): Service Unavailable" {
		t.Fatalf("empty body error = %q", err)
	}
	if err := formatMistralError(&piError{message: "boom"}); err != "boom" {
		t.Fatalf("plain error = %q", err)
	}
}

// TestPiMessagesRejectsInvalidContentIndex requires the wire event index
// validation (a start may append; anything else needs an existing block).
func TestPiMessagesRejectsInvalidContentIndex(t *testing.T) {
	model := &piModel{ID: "balanced", API: "pi-messages", Provider: "radius"}
	partial := emptyAssistant(model, "pending")
	event := newJSObject().set("type", "text_delta").set("contentIndex", float64(3)).set("delta", "x")
	if _, err := convertPiMessagesEvent(partial, event, map[int]*toolCallArgumentText{}); err == nil {
		t.Fatal("out-of-range contentIndex accepted")
	}
	start := newJSObject().set("type", "text_start").set("contentIndex", float64(0))
	if _, err := convertPiMessagesEvent(partial, start, map[int]*toolCallArgumentText{}); err != nil {
		t.Fatalf("start rejected: %v", err)
	}
	negative := newJSObject().set("type", "text_delta").set("contentIndex", float64(-1)).set("delta", "x")
	if _, err := convertPiMessagesEvent(partial, negative, map[int]*toolCallArgumentText{}); err == nil {
		t.Fatal("negative contentIndex accepted")
	}
}

// TestCodexCredentialGrantFile covers the local ChatGPT OAuth grant source and
// the account-id extraction.
func TestCodexCredentialGrantFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	token := "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_account_id":"acct-file"}}`)) + ".sig"
	raw, _ := json.Marshal(map[string]any{"tokens": map[string]any{"access_token": token}})
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_AUTH_FILE", path)
	auth := codexAuth("OpenAI (ChatGPT Plus/Pro)")
	t.Setenv("OPENAI_CODEX_ACCESS_TOKEN", "")
	result, err := auth.resolve(staticAuthContext{}, nil)
	if err != nil || result == nil || result.APIKey != token {
		t.Fatalf("resolve = %+v, %v", result, err)
	}
	account, err := extractCodexAccountID(token)
	if err != nil || account != "acct-file" {
		t.Fatalf("account = %q, %v", account, err)
	}
	if _, err := extractCodexAccountID("not-a-jwt"); err == nil {
		t.Fatal("invalid token accepted")
	}
	if got := resolveCodexURL("https://chatgpt.com/backend-api"); got != "https://chatgpt.com/backend-api/codex/responses" {
		t.Fatalf("url = %q", got)
	}
	if got := resolveCodexURL("https://gateway.example.com/codex"); got != "https://gateway.example.com/codex/responses" {
		t.Fatalf("url = %q", got)
	}
	if got := resolveCodexURL("https://gateway.example.com/codex/responses/"); got != "https://gateway.example.com/codex/responses" {
		t.Fatalf("url = %q", got)
	}
}

type staticAuthContext struct{}

func (staticAuthContext) env(string) (string, bool) {
	value := os.Getenv("OPENAI_CODEX_ACCESS_TOKEN")
	return value, value != ""
}

// TestBedrockAuthConfiguredFromAmbientSources pins providers/amazon-bedrock.js
// resolve: ambient AWS keys count as configured, nothing else does.
func TestBedrockAuthConfiguredFromAmbientSources(t *testing.T) {
	auth := bedrockAuth()
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "")
	t.Setenv("AWS_PROFILE", "")
	if result, err := auth.resolve(nil, nil); err != nil || result != nil {
		t.Fatalf("unconfigured = %+v, %v", result, err)
	}
	key := "bedrock-api-key-test"
	result, err := auth.resolve(nil, &piCredential{Type: "api_key", Key: key})
	if err != nil || result == nil || result.APIKey != key {
		t.Fatalf("stored key = %+v, %v", result, err)
	}
	result, err = auth.resolve(envAuthContext{"AWS_ACCESS_KEY_ID": "AKID", "AWS_SECRET_ACCESS_KEY": "secret"}, nil)
	if err != nil || result == nil || result.APIKey != "" {
		t.Fatalf("ambient keys = %+v, %v", result, err)
	}
}

type envAuthContext map[string]string

func (c envAuthContext) env(name string) (string, bool) {
	value, ok := c[name]
	return value, ok
}

// TestVertexAuthConfiguredFromADCFile pins providers/google-vertex.js resolve.
func TestVertexAuthConfiguredFromADCFile(t *testing.T) {
	dir := t.TempDir()
	adcPath := filepath.Join(dir, "adc.json")
	if err := os.WriteFile(adcPath, []byte(`{"type":"authorized_user"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	auth := vertexAuth()
	ctx := envAuthContext{
		"GOOGLE_APPLICATION_CREDENTIALS": adcPath,
		"GOOGLE_CLOUD_PROJECT":           "proj-1",
		"GOOGLE_CLOUD_LOCATION":          "us-central1",
	}
	result, err := auth.resolve(ctx, nil)
	if err != nil || result == nil {
		t.Fatalf("adc = %+v, %v", result, err)
	}
	if _, err := auth.resolve(envAuthContext{"GOOGLE_APPLICATION_CREDENTIALS": adcPath, "GOOGLE_CLOUD_PROJECT": "proj-1"}, nil); err != nil {
		t.Fatalf("missing location: %v", err)
	}
	if result, _ := auth.resolve(envAuthContext{"GOOGLE_APPLICATION_CREDENTIALS": adcPath, "GOOGLE_CLOUD_PROJECT": "proj-1"}, nil); result != nil {
		t.Fatalf("ADC without location configured: %+v", result)
	}
	result, err = auth.resolve(envAuthContext{"GOOGLE_CLOUD_API_KEY": "gcp-key"}, nil)
	if err != nil || result == nil || result.APIKey != "gcp-key" {
		t.Fatalf("api key = %+v, %v", result, err)
	}
}

// TestAdapterStreamsProviderSpecificProtocols drives each newly served
// provider-specific protocol through PiAiAdapter (catalog provider → dispatch
// → wire → chunk mapping) against a local httptest server.
func TestAdapterStreamsProviderSpecificProtocols(t *testing.T) {
	openAIText := "data: " + `{"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"Hello"}}]}` + "\n\n" +
		"data: " + `{"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}` + "\n\ndata: [DONE]\n\n"
	responsesText := "data: " + `{"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}` + "\n\n" +
		"data: " + `{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","content":[]}}` + "\n\n" +
		"data: " + `{"type":"response.output_text.delta","output_index":0,"item_id":"msg_1","delta":"Hello"}` + "\n\n" +
		"data: " + `{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Hello"}]}}` + "\n\n" +
		"data: " + `{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":1,"input_tokens_details":{"cached_tokens":0},"output_tokens_details":{"reasoning_tokens":0},"total_tokens":4}}}` + "\n\n"
	googleText := "data: " + `{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1,"totalTokenCount":4}}` + "\n\n"
	piMessagesText := "data: " + `{"type":"start"}` + "\n\ndata: " + `{"type":"text_start","contentIndex":0}` + "\n\ndata: " +
		`{"type":"text_delta","contentIndex":0,"delta":"Hello"}` + "\n\ndata: " + `{"type":"text_end","contentIndex":0,"content":"Hello"}` + "\n\ndata: " +
		`{"type":"done","reason":"stop","usage":{"input":3,"output":1,"cacheRead":0,"cacheWrite":0,"totalTokens":4,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}}` + "\n\n"
	bedrockText := testEventStreamFrame(map[string]string{
		":message-type": "event", ":event-type": "messageStart", ":content-type": "application/json",
	}, []byte(`{"role":"assistant"}`))
	bedrockText = append(bedrockText, testEventStreamFrame(map[string]string{
		":message-type": "event", ":event-type": "contentBlockDelta", ":content-type": "application/json",
	}, []byte(`{"contentBlockIndex":0,"delta":{"text":"Hello"}}`))...)
	bedrockText = append(bedrockText, testEventStreamFrame(map[string]string{
		":message-type": "event", ":event-type": "contentBlockStop", ":content-type": "application/json",
	}, []byte(`{"contentBlockIndex":0}`))...)
	bedrockText = append(bedrockText, testEventStreamFrame(map[string]string{
		":message-type": "event", ":event-type": "messageStop", ":content-type": "application/json",
	}, []byte(`{"stopReason":"end_turn"}`))...)
	bedrockText = append(bedrockText, testEventStreamFrame(map[string]string{
		":message-type": "event", ":event-type": "metadata", ":content-type": "application/json",
	}, []byte(`{"usage":{"inputTokens":3,"outputTokens":1,"totalTokens":4}}`))...)

	cases := []struct {
		provider string
		model    string
		config   map[string]any
		content  string
		kind     string
	}{
		{"mistral", "mistral-large-latest", map[string]any{}, openAIText, "text/event-stream"},
		{"radius", "balanced", map[string]any{}, piMessagesText, "text/event-stream"},
		{"azure", "gpt-4.1", map[string]any{}, responsesText, "text/event-stream"},
		{"google-vertex", "gemini-2.5-flash", map[string]any{}, googleText, "text/event-stream"},
		// openai-codex needs a ChatGPT OAuth JWT, which a route config cannot
		// carry in this build; its wire behaviour is pinned by the golden and
		// its credential source by TestCodexCredentialGrantFile.
		{"amazon-bedrock", "anthropic.claude-fable-5", map[string]any{}, string(bedrockText), "application/vnd.amazon.eventstream"},
	}
	for _, c := range cases {
		c := c
		t.Run(c.provider, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", c.kind)
				io.WriteString(w, c.content)
			}))
			defer server.Close()
			c.config["baseURL"] = server.URL
			adapter := testAdapter(t, map[string]any{c.provider: c.config}, server.Client())
			model := c.model
			if model == "" {
				models, err := adapter.ListModels(c.provider)
				if err != nil || len(models) == 0 {
					t.Fatalf("models: %v %v", models, err)
				}
				model = models[0].ID
			}
			chunks, err := drain(t, adapter.Stream(&llm.GenerateOptions{Provider: c.provider, Model: model, Messages: []llm.Message{userMessage("hi")}}))
			if err != nil {
				t.Fatalf("stream: %v", err)
			}
			finish := finishOf(t, chunks)
			if finish.Reason.Kind != llm.FinishStop {
				t.Fatalf("finish = %+v (chunks %+v)", finish.Reason, chunks)
			}
		})
	}
}
