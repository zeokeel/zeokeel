// Port of the wire-level half of DSH packages/llm/llm-pi-ai/tests
// (adapter.spec.ts / convert.spec.ts don't reach the provider bytes; the
// provider cases in provider-apis.e2e.ts need real endpoints).
//
// The specification here is the published @earendil-works/pi-ai build itself:
// tools/dshgolden/pi-ai-wire.mjs runs pi-ai's own `streamSimple` for each
// protocol against a fake fetch and records the request bytes and the
// assistant-message events. This test replays each scenario through the Go
// protocol implementation and requires the same request bytes, the same event
// sequence, and the same final message.

package llmpiai

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const wireGoldenPath = "testdata/pi-ai-wire.json"

type wireGolden struct {
	PiAiVersion string        `json:"piAiVersion"`
	Catalog     []wireCatalog `json:"catalog"`
	// ClassifierModels is pi-ai's classifier inventory per provider (the
	// "system one" decision APIs), recorded so the build can prove it serves
	// none of them.
	ClassifierModels []wireClassifierProvider `json:"classifierModels"`
	Scenarios        []wireScenario           `json:"scenarios"`
}

// wireClassifierProvider is one provider's classifier models.
type wireClassifierProvider struct {
	ID     string `json:"id"`
	Models []struct {
		ID  string `json:"id"`
		API string `json:"api"`
	} `json:"models"`
}

type wireCatalog struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	APIs   []string `json:"apis"`
	Models int      `json:"models"`
}

type wireScenario struct {
	API      string          `json:"api"`
	Name     string          `json:"name"`
	Provider string          `json:"provider"`
	Model    json.RawMessage `json:"model"`
	Context  json.RawMessage `json:"context"`
	Options  struct {
		APIKey              *string           `json:"apiKey"`
		SessionID           *string           `json:"sessionId"`
		Reasoning           *string           `json:"reasoning"`
		MaxTokens           *int              `json:"maxTokens"`
		Temperature         *float64          `json:"temperature"`
		CacheRetention      *string           `json:"cacheRetention"`
		AzureBaseURL        *string           `json:"azureBaseUrl"`
		AzureDeploymentName *string           `json:"azureDeploymentName"`
		AzureAPIVersion     *string           `json:"azureApiVersion"`
		Project             *string           `json:"project"`
		Location            *string           `json:"location"`
		Env                 map[string]string `json:"env"`
		Transport           *string           `json:"transport"`
		Credential          json.RawMessage   `json:"credential"`
	} `json:"options"`
	// Via is empty for a scenario replayed through one protocol module and
	// "models" for one replayed through the `Models` collection (provider
	// auth resolution plus the provider's stream wrapper).
	Via string `json:"via"`
	// AbsentHeaders must not reach the wire (Cloudflare AI Gateway suppresses
	// the SDK's own auth headers; Copilot uses a bearer instead of x-api-key).
	AbsentHeaders []string `json:"absentHeaders"`
	// Fixtures are written into a temp directory the scenario's env reaches
	// through `{dir}` (Anthropic federation's identity token file).
	Fixtures     map[string]string `json:"fixtures"`
	Status       int               `json:"status"`
	Unported     bool              `json:"unported"`
	PatchedModel bool              `json:"patchedModel"`
	Requests     []wireRequest     `json:"requests"`
	Responses    []wireResponse    `json:"responses"`
	Events       []wireEvent       `json:"events"`
	Final        json.RawMessage   `json:"final"`
	Error        *string           `json:"error"`
}

type wireRequest struct {
	URL               string            `json:"url"`
	Method            string            `json:"method"`
	Headers           map[string]string `json:"headers"`
	Body              *string           `json:"body"`
	BodyBase64        *string           `json:"bodyBase64"`
	ComparableHeaders map[string]string `json:"comparableHeaders"`
	// BodyZstd marks a request pi-ai compressed: the recorded bytes are a zstd
	// frame and Body is the document it decodes to. A frame is
	// implementation-defined byte for byte, so the replay compares the document
	// behind it (and requires the content-encoding header).
	BodyZstd bool `json:"bodyZstd"`
}

type wireResponse struct {
	Status     int               `json:"status"`
	Headers    map[string]string `json:"headers"`
	Body       string            `json:"body"`
	BodyBase64 *string           `json:"bodyBase64"`
}

// bytes is the response body (binary bodies from AWS event streams arrive
// base64-encoded).
func (r wireResponse) bytes() []byte {
	if r.BodyBase64 != nil {
		decoded, err := base64.StdEncoding.DecodeString(*r.BodyBase64)
		if err == nil {
			return decoded
		}
	}
	return []byte(r.Body)
}

type wireEvent struct {
	Type         string          `json:"type"`
	ContentIndex *int            `json:"contentIndex"`
	Delta        *string         `json:"delta"`
	Content      *string         `json:"content"`
	ToolCall     json.RawMessage `json:"toolCall"`
}

func loadWireGolden(t *testing.T) *wireGolden {
	t.Helper()
	raw, err := os.ReadFile(wireGoldenPath)
	if err != nil {
		t.Fatalf("read %s: %v (run: node tools/dshgolden/pi-ai-wire.mjs)", wireGoldenPath, err)
	}
	golden := &wireGolden{}
	if err := json.Unmarshal(raw, golden); err != nil {
		t.Fatalf("decode golden: %v", err)
	}
	return golden
}

// captureTransport records the request and answers from the recorded response.
type captureTransport struct {
	responses []wireResponse
	requests  []capturedRequest
}

type capturedRequest struct {
	method  string
	url     string
	headers http.Header
	body    string
}

func (c *captureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	raw, _ := io.ReadAll(req.Body)
	c.requests = append(c.requests, capturedRequest{method: req.Method, url: req.URL.String(), headers: req.Header.Clone(), body: string(raw)})
	index := len(c.requests) - 1
	response := wireResponse{Status: http.StatusOK, Body: ""}
	if index < len(c.responses) {
		response = c.responses[index]
	}
	header := http.Header{}
	for name, value := range response.Headers {
		header.Set(name, value)
	}
	return &http.Response{
		StatusCode: response.Status,
		Header:     header,
		Body:       io.NopCloser(bytes.NewReader(response.bytes())),
		Request:    req,
	}, nil
}

func (c *captureTransport) client() *http.Client { return &http.Client{Transport: c} }

// wireContext decodes a pi-ai Context literal from the golden.
type wireContext struct {
	SystemPrompt *string           `json:"systemPrompt"`
	Messages     []json.RawMessage `json:"messages"`
	Tools        []piTool          `json:"tools"`
}

func decodeWireContext(t *testing.T, raw json.RawMessage) *piContext {
	t.Helper()
	decoded := wireContext{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode context: %v", err)
	}
	context := &piContext{SystemPrompt: decoded.SystemPrompt, Tools: decoded.Tools}
	for _, message := range decoded.Messages {
		parsed, err := jsParse(message)
		if err != nil {
			t.Fatalf("parse message: %v", err)
		}
		obj, ok := parsed.(*jsObject)
		if !ok {
			t.Fatalf("message is not an object: %s", message)
		}
		decodedMessage, err := decodeWireMessage(obj)
		if err != nil {
			t.Fatalf("decode message: %v", err)
		}
		context.Messages = append(context.Messages, decodedMessage)
	}
	return context
}

func decodeWireMessage(obj *jsObject) (*piMessage, error) {
	role, _ := strField(obj, "role")
	message := &piMessage{Role: role}
	if timestamp, ok := numField(obj, "timestamp"); ok {
		message.Timestamp = int64(timestamp)
	}
	if content, ok := obj.get("content"); ok {
		if text, ok := content.(string); ok {
			message.UserText = strPtr(text)
		} else if blocks, ok := content.([]any); ok {
			for _, block := range blocks {
				decoded, err := decodeWireContent(block)
				if err != nil {
					return nil, err
				}
				message.Content = append(message.Content, decoded)
			}
		}
	}
	switch role {
	case roleToolResult:
		message.ToolCallID, _ = strField(obj, "toolCallId")
		message.ToolName, _ = strField(obj, "toolName")
		if isError, ok := obj.get("isError"); ok {
			flag, _ := isError.(bool)
			message.IsError = flag
		}
	case roleSystem:
		message.SystemText = message.UserTextString()
		if tools, ok := arrField(obj, "toolsAdded"); ok {
			for _, tool := range tools {
				decoded, err := decodeWireTool(tool)
				if err != nil {
					return nil, err
				}
				message.ToolsAdded = append(message.ToolsAdded, decoded)
			}
		}
		if removed, ok := arrField(obj, "toolsRemoved"); ok {
			for _, entry := range removed {
				if name, ok := strField(entry, "name"); ok {
					message.ToolsRemoved = append(message.ToolsRemoved, name)
				}
			}
		}
	case roleAssistant:
		message.API, _ = strField(obj, "api")
		message.Provider, _ = strField(obj, "provider")
		message.Model, _ = strField(obj, "model")
		message.StopReason, _ = strField(obj, "stopReason")
		if usage, ok := obj.get("usage"); ok {
			if usageObj, isObj := usage.(*jsObject); isObj {
				message.Usage = decodeWireUsage(usageObj)
			}
		}
	}
	return message, nil
}

// UserTextString is the system-message text (stored in UserText by the
// decoder above).
func (m *piMessage) UserTextString() string {
	if m.UserText == nil {
		return ""
	}
	return *m.UserText
}

func decodeWireTool(value any) (piTool, error) {
	obj, ok := value.(*jsObject)
	if !ok {
		return piTool{}, io.ErrUnexpectedEOF
	}
	name, _ := strField(obj, "name")
	description, _ := strField(obj, "description")
	parameters, _ := obj.get("parameters")
	return piTool{Name: name, Description: description, Parameters: json.RawMessage(jsStringify(parameters))}, nil
}

func decodeWireContent(value any) (piContent, error) {
	obj, ok := value.(*jsObject)
	if !ok {
		return piContent{}, io.ErrUnexpectedEOF
	}
	kind, _ := strField(obj, "type")
	block := piContent{Type: kind}
	switch kind {
	case piText:
		block.Text, _ = strField(obj, "text")
		block.TextSignature = optionalWireString(obj, "textSignature")
	case piThinking:
		block.Thinking, _ = strField(obj, "thinking")
		block.ThinkingSignature = optionalWireString(obj, "thinkingSignature")
	case piImage:
		block.Data, _ = strField(obj, "data")
		block.MimeType, _ = strField(obj, "mimeType")
	case piToolCall:
		block.ID, _ = strField(obj, "id")
		block.Name, _ = strField(obj, "name")
		if arguments, ok := obj.get("arguments"); ok {
			parsed, _ := arguments.(*jsObject)
			block.Arguments = parsed
		}
		block.ThoughtSignature = optionalWireString(obj, "thoughtSignature")
	}
	return block, nil
}

func optionalWireString(obj *jsObject, key string) *string {
	value, ok := obj.get(key)
	if !ok || value == nil {
		return nil
	}
	text, ok := value.(string)
	if !ok {
		return nil
	}
	return strPtr(text)
}

// wireRequestOptions maps the golden options onto piStreamOptions.
func wireRequestOptions(s *wireScenario) piStreamOptions {
	options := piStreamOptions{APIKey: s.Options.APIKey, Env: s.Options.Env}
	if s.Options.SessionID != nil {
		options.SessionID = *s.Options.SessionID
	}
	if s.Options.Reasoning != nil {
		options.Reasoning = *s.Options.Reasoning
	}
	if s.Options.MaxTokens != nil {
		options.MaxTokens = s.Options.MaxTokens
	}
	options.Temperature = s.Options.Temperature
	if s.Options.CacheRetention != nil {
		options.CacheRetention = *s.Options.CacheRetention
	}
	return options
}

// TestPiAiWireMatchesPiAiBytes replays every recorded pi-ai scenario through
// the Go protocol implementation and requires byte-identical requests, the
// same streamed event sequence, and the same final assistant message.
func TestPiAiWireMatchesPiAiBytes(t *testing.T) {
	golden := loadWireGolden(t)
	if golden.PiAiVersion == "" {
		t.Fatal("golden has no pi-ai version")
	}
	seen := map[string]bool{}
	for _, scenario := range golden.Scenarios {
		scenario := scenario
		if scenario.Via != "" {
			// Provider-path and WebSocket scenarios replay through their own
			// tests (TestPiAiWireMatchesPiAiProviderPaths,
			// TestCodexWebSocketMatchesPiAiFrames).
			continue
		}
		name := scenario.API + "/" + scenario.Name
		seen[scenario.API] = true
		t.Run(name, func(t *testing.T) {
			implementation := piProtocols[scenario.API]
			if scenario.Unported {
				// The golden still records what pi-ai would send; this build
				// refuses the protocol, which the PARITY 未移植 section lists.
				if implementation != nil {
					t.Fatalf("api %q is recorded as unported but has a Go implementation", scenario.API)
				}
				return
			}
			if implementation == nil {
				t.Fatalf("no Go implementation for api %q", scenario.API)
			}
			var modelEntry piModelJSON
			if err := json.Unmarshal(scenario.Model, &modelEntry); err != nil {
				t.Fatalf("decode model: %v", err)
			}
			model, err := modelEntry.model()
			if err != nil {
				t.Fatalf("model: %v", err)
			}
			context := decodeWireContext(t, scenario.Context)
			options := wireRequestOptions(&scenario)
			if len(scenario.Fixtures) > 0 {
				dir := t.TempDir()
				for name, content := range scenario.Fixtures {
					path := filepath.Join(dir, name)
					if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				options.Env = map[string]string{}
				for name, value := range scenario.Options.Env {
					options.Env[name] = strings.ReplaceAll(value, "{dir}", dir)
				}
			}
			// The federation access token is cached per config; each replay
			// starts from an empty cache so the exchange is exercised again.
			resetAnthropicFederationTokens()
			// Fallback tool-call ids carry a process-wide sequence number;
			// every replay starts a fresh one so the recorded `_1` id matches
			// regardless of test order or -count.
			resetGoogleToolCallCounter()
			transport := &captureTransport{responses: scenario.Responses}
			var events []piEvent
			for event := range implementation(transport.client(), model, normalizeContext(context), options) {
				events = append(events, event)
			}
			compareRequests(t, scenario.Requests, transport.requests)
			compareAbsentHeaders(t, scenario.AbsentHeaders, transport.requests)
			compareEvents(t, scenario.Events, events)
			compareFinal(t, scenario.Final, events)
		})
	}
	// Every implemented protocol must be covered by the golden.
	for api := range piProtocols {
		if !seen[api] {
			t.Errorf("api %q has no scenario in %s", api, wireGoldenPath)
		}
	}
}

// TestPiAiWireMatchesPiAiProviderPaths replays the scenarios recorded through a
// pi-ai `Models` collection: credential resolution (ambient env, stored key),
// the provider's stream wrapper (Cloudflare's endpoint placeholders, Copilot's
// dynamic headers and bearer auth) and the protocol bytes after both.
func TestPiAiWireMatchesPiAiProviderPaths(t *testing.T) {
	golden := loadWireGolden(t)
	covered := 0
	for _, scenario := range golden.Scenarios {
		scenario := scenario
		if scenario.Via != "models" {
			continue
		}
		covered++
		t.Run(scenario.Provider+"/"+scenario.Name, func(t *testing.T) {
			catalog := catalogProvider(scenario.Provider)
			if catalog == nil {
				t.Fatalf("no catalog provider %q", scenario.Provider)
			}
			var modelEntry piModelJSON
			if err := json.Unmarshal(scenario.Model, &modelEntry); err != nil {
				t.Fatalf("decode model: %v", err)
			}
			model, err := modelEntry.model()
			if err != nil {
				t.Fatalf("model: %v", err)
			}
			provider := &piProvider{ID: catalog.ID, Name: catalog.Name, Auth: catalog.auth(), Models: catalogModels(catalog.ID), Catalog: catalog}
			if catalog.BaseURL != nil {
				provider.BaseURL = *catalog.BaseURL
			}
			transport := &captureTransport{responses: scenario.Responses}
			models := &piModels{
				providers:   map[string]*piProvider{catalog.ID: provider},
				credentials: &staticCredentialStore{credential: decodeWireCredential(t, scenario.Options.Credential)},
				authContext: &mapAuthContext{values: scenario.Options.Env},
				client:      transport.client(),
			}
			options := piStreamOptions{Env: scenario.Options.Env}
			if scenario.Options.SessionID != nil {
				options.SessionID = *scenario.Options.SessionID
			}
			if scenario.Options.Reasoning != nil {
				options.Reasoning = *scenario.Options.Reasoning
			}
			if scenario.Options.Transport != nil {
				options.Transport = *scenario.Options.Transport
			}
			context := decodeWireContext(t, scenario.Context)
			var events []piEvent
			for event := range models.streamSimple(model, context, options) {
				events = append(events, event)
			}
			compareRequests(t, scenario.Requests, transport.requests)
			compareAbsentHeaders(t, scenario.AbsentHeaders, transport.requests)
			compareEvents(t, scenario.Events, events)
			compareFinal(t, scenario.Final, events)
		})
	}
	if covered == 0 {
		t.Fatalf("%s records no provider-path scenario", wireGoldenPath)
	}
}

// decodeWireCredential maps the golden credential onto the stored credential a
// provider's auth resolver reads.
func decodeWireCredential(t *testing.T, raw json.RawMessage) *piCredential {
	t.Helper()
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var decoded struct {
		Type  string            `json:"type"`
		Key   string            `json:"key"`
		Env   map[string]string `json:"env"`
		Token string            `json:"token"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode credential: %v", err)
	}
	if decoded.Type == "" {
		t.Fatalf("credential has no type: %s", raw)
	}
	return &piCredential{Type: decoded.Type, Key: decoded.Key, Env: decoded.Env}
}

// staticCredentialStore is a pi-ai CredentialStore holding one credential.
type staticCredentialStore struct{ credential *piCredential }

func (s *staticCredentialStore) read(string) (*piCredential, error) { return s.credential, nil }

func (s *staticCredentialStore) modify(_ string, mutate func(*piCredential) (*piCredential, error)) (*piCredential, error) {
	next, err := mutate(s.credential)
	if err != nil || next == nil {
		return s.credential, err
	}
	s.credential = next
	return next, nil
}

// mapAuthContext is an AuthContext answering from one env map (no files).
type mapAuthContext struct{ values map[string]string }

func (m *mapAuthContext) env(name string) (string, bool) {
	value, ok := m.values[name]
	return value, ok
}

func compareRequests(t *testing.T, want []wireRequest, got []capturedRequest) {
	t.Helper()
	if len(want) != len(got) {
		t.Fatalf("request count: want %d, got %d", len(want), len(got))
	}
	for index := range want {
		expected, actual := want[index], got[index]
		if expected.Method != actual.method {
			t.Errorf("request %d method: want %s, got %s", index, expected.Method, actual.method)
		}
		if expected.URL != actual.url {
			t.Errorf("request %d url:\n want %s\n  got %s", index, expected.URL, actual.url)
		}
		if expected.BodyZstd && expected.Body != nil {
			if got := actual.headers.Get("content-encoding"); !strings.EqualFold(got, "zstd") {
				t.Errorf("request %d content-encoding: want zstd, got %q", index, got)
			}
			if document := decodeZstd(t, []byte(actual.body)); document != *expected.Body {
				t.Errorf("request %d body document differs:\n want %s\n  got %s", index, *expected.Body, document)
			}
		} else if expected.BodyBase64 != nil {
			want, err := base64.StdEncoding.DecodeString(*expected.BodyBase64)
			if err != nil {
				t.Fatalf("request %d golden body: %v", index, err)
			}
			if string(want) != actual.body {
				t.Errorf("request %d body differs:\n want %s\n  got %s", index, string(want), actual.body)
			}
		} else if expected.Body != nil && *expected.Body != actual.body {
			t.Errorf("request %d body differs:\n want %s\n  got %s", index, *expected.Body, actual.body)
		}
		for name, want := range expected.ComparableHeaders {
			got := actual.headers.Get(name)
			if !strings.EqualFold(got, want) {
				t.Errorf("request %d header %s: want %q, got %q", index, name, want, got)
			}
		}
	}
}

// compareAbsentHeaders requires the named headers to be off the wire.
func compareAbsentHeaders(t *testing.T, absent []string, got []capturedRequest) {
	t.Helper()
	for index, request := range got {
		for _, name := range absent {
			if value := request.headers.Get(name); value != "" {
				t.Errorf("request %d must not carry %s, got %q", index, name, value)
			}
		}
	}
}

func eventFingerprint(event wireEvent) string {
	var b strings.Builder
	b.WriteString(event.Type)
	if event.ContentIndex != nil {
		b.WriteString(" index=")
		b.WriteString(itoa(*event.ContentIndex))
	}
	if event.Delta != nil {
		b.WriteString(" delta=")
		b.WriteString(jsStringify(*event.Delta))
	}
	if event.ToolCall != nil {
		parsed, err := jsParse(event.ToolCall)
		if err == nil {
			if obj, ok := parsed.(*jsObject); ok {
				id, _ := strField(obj, "id")
				name, _ := strField(obj, "name")
				arguments, _ := obj.get("arguments")
				b.WriteString(" call=" + normalizeToolID(id) + "|" + name + "|" + jsStringify(arguments))
			}
		}
	}
	return b.String()
}

func goEventFingerprint(event piEvent) string {
	var b strings.Builder
	b.WriteString(event.Type)
	switch event.Type {
	case "text_start", "thinking_start", "toolcall_start", "text_delta", "thinking_delta", "toolcall_delta", "text_end", "thinking_end":
		if event.Type == "toolcall_start" {
			b.WriteString(" index=" + itoa(event.ContentIndex))
			return b.String()
		}
		b.WriteString(" index=" + itoa(event.ContentIndex))
		if strings.HasSuffix(event.Type, "_delta") {
			b.WriteString(" delta=" + jsStringify(event.Delta))
		}
	}
	if event.Type == "toolcall_end" {
		b.WriteString(" index=" + itoa(event.ContentIndex))
		if event.ToolCall != nil {
			b.WriteString(" call=" + normalizeToolID(event.ToolCall.ID) + "|" + event.ToolCall.Name + "|")
			if event.ToolCall.Arguments != nil {
				b.WriteString(jsStringify(event.ToolCall.Arguments))
			} else {
				b.WriteString("undefined")
			}
		}
	}
	return b.String()
}

func compareEvents(t *testing.T, want []wireEvent, got []piEvent) {
	t.Helper()
	wantFingerprints := make([]string, 0, len(want))
	for _, event := range want {
		wantFingerprints = append(wantFingerprints, eventFingerprint(event))
	}
	gotFingerprints := make([]string, 0, len(got))
	for _, event := range got {
		gotFingerprints = append(gotFingerprints, goEventFingerprint(event))
	}
	if len(wantFingerprints) != len(gotFingerprints) {
		t.Errorf("event count: want %d, got %d\n want: %v\n  got: %v", len(wantFingerprints), len(gotFingerprints), wantFingerprints, gotFingerprints)
		return
	}
	for index := range wantFingerprints {
		if wantFingerprints[index] != gotFingerprints[index] {
			t.Errorf("event %d:\n want %s\n  got %s", index, wantFingerprints[index], gotFingerprints[index])
		}
	}
}

// compareFinal projects the pi-ai assistant message and the Go message onto
// the fields the harness consumes (content blocks, usage counters, stop
// reason, error text, response ids) and compares them.
func compareFinal(t *testing.T, want json.RawMessage, events []piEvent) {
	t.Helper()
	var expected map[string]any
	if len(want) > 0 {
		if err := json.Unmarshal(want, &expected); err != nil {
			t.Fatalf("decode final: %v", err)
		}
	}
	var message *piMessage
	for _, event := range events {
		if event.Type == "done" || event.Type == "error" {
			message = event.Message
		}
	}
	if message == nil {
		t.Fatalf("no done/error event; want final %v", expected)
	}
	if expected == nil {
		return
	}
	if reason, _ := expected["stopReason"].(string); reason != "" && reason != message.StopReason {
		t.Errorf("stopReason: want %s, got %s", reason, message.StopReason)
	}
	compareUsage(t, expected["usage"], message.Usage)
	compareContent(t, expected["content"], message.Content)
	if expectedError, ok := expected["errorMessage"].(string); ok {
		if message.ErrorMessage == nil || *message.ErrorMessage != expectedError {
			t.Errorf("errorMessage: want %q, got %v", expectedError, message.ErrorMessage)
		}
	}
	if responseID, ok := expected["responseId"].(string); ok && responseID != "" {
		if message.ResponseID == nil || *message.ResponseID != responseID {
			t.Errorf("responseId: want %q, got %v", responseID, message.ResponseID)
		}
	}
	if responseModel, ok := expected["responseModel"].(string); ok && responseModel != "" {
		if message.ResponseModel == nil || *message.ResponseModel != responseModel {
			t.Errorf("responseModel: want %q, got %v", responseModel, message.ResponseModel)
		}
	}
}

func compareUsage(t *testing.T, want any, got piUsage) {
	t.Helper()
	usage, ok := want.(map[string]any)
	if !ok {
		return
	}
	fields := map[string]struct {
		expected float64
		actual   int
	}{
		"input":       {0, got.Input},
		"output":      {0, got.Output},
		"cacheRead":   {0, got.CacheRead},
		"cacheWrite":  {0, got.CacheWrite},
		"totalTokens": {0, got.TotalTokens},
	}
	for name, entry := range fields {
		value, ok := usage[name].(float64)
		if !ok {
			continue
		}
		entry.expected = value
		if entry.expected != float64(entry.actual) {
			t.Errorf("usage.%s: want %v, got %d", name, entry.expected, entry.actual)
		}
	}
}

func compareContent(t *testing.T, want any, got []piContent) {
	t.Helper()
	blocks, ok := want.([]any)
	if !ok {
		return
	}
	if len(blocks) != len(got) {
		t.Errorf("content blocks: want %d, got %d (%v)", len(blocks), len(got), got)
		return
	}
	for index, raw := range blocks {
		expected, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		actual := got[index]
		if kind, _ := expected["type"].(string); kind != actual.Type {
			t.Errorf("block %d type: want %s, got %s", index, kind, actual.Type)
			continue
		}
		switch actual.Type {
		case piText:
			if text, ok := expected["text"].(string); ok && text != actual.Text {
				t.Errorf("block %d text: want %q, got %q", index, text, actual.Text)
			}
			if signature, ok := expected["textSignature"].(string); ok {
				if actual.TextSignature == nil || *actual.TextSignature != signature {
					t.Errorf("block %d textSignature: want %q, got %v", index, signature, actual.TextSignature)
				}
			}
		case piThinking:
			if text, ok := expected["thinking"].(string); ok && text != actual.Thinking {
				t.Errorf("block %d thinking: want %q, got %q", index, text, actual.Thinking)
			}
			if signature, ok := expected["thinkingSignature"].(string); ok {
				if actual.ThinkingSignature == nil || *actual.ThinkingSignature != signature {
					t.Errorf("block %d thinkingSignature: want %q, got %v", index, signature, actual.ThinkingSignature)
				}
			}
		case piToolCall:
			if id, ok := expected["id"].(string); ok && normalizeToolID(id) != normalizeToolID(actual.ID) {
				t.Errorf("block %d tool id: want %q, got %q", index, id, actual.ID)
			}
			if name, ok := expected["name"].(string); ok && name != actual.Name {
				t.Errorf("block %d tool name: want %q, got %q", index, name, actual.Name)
			}
			if arguments, ok := expected["arguments"]; ok {
				wantArguments := jsStringify(arguments)
				gotArguments := "undefined"
				if actual.Arguments != nil {
					gotArguments = jsStringify(actual.Arguments)
				}
				if wantArguments != gotArguments {
					t.Errorf("block %d arguments: want %s, got %s", index, wantArguments, gotArguments)
				}
			}
		}
	}
}

// synthesizedToolID replaces the Date.now() stamp pi-ai bakes into the tool
// call id it invents for providers that send none (google).
var synthesizedToolID = regexp.MustCompile(`^(.*)_\d{13,}_(\d+)$`)

func normalizeToolID(id string) string {
	if match := synthesizedToolID.FindStringSubmatch(id); match != nil {
		return match[1] + "_<ts>_" + match[2]
	}
	return id
}

func itoa(value int) string {
	return strconv.Itoa(value)
}

// catalogFile is the embedded catalog in its on-disk shape.
type catalogFile struct {
	Providers []struct {
		ID        string        `json:"id"`
		Name      string        `json:"name"`
		AllModels int           `json:"allModels"`
		Models    []piModelJSON `json:"models"`
	} `json:"providers"`
}

func readCatalogFile(t *testing.T) catalogFile {
	t.Helper()
	parsed := catalogFile{}
	if err := json.Unmarshal(catalogJSON, &parsed); err != nil {
		t.Fatalf("decode embedded catalog: %v", err)
	}
	return parsed
}

// TestPiAiCatalogMatchesPiAiBuiltins pins the embedded catalog
// (catalog.generated.json) to the installed pi-ai build: same provider set,
// same per-provider model count, same protocols per provider.
func TestPiAiCatalogMatchesPiAiBuiltins(t *testing.T) {
	golden := loadWireGolden(t)
	if len(golden.Catalog) == 0 {
		t.Fatal("golden has no catalog dump")
	}
	catalog := readCatalogFile(t)
	index := map[string]int{}
	for position, provider := range catalog.Providers {
		index[provider.ID] = position
	}
	for _, entry := range golden.Catalog {
		position, ok := index[entry.ID]
		if !ok {
			t.Errorf("catalog is missing pi-ai provider %q", entry.ID)
			continue
		}
		provider := catalog.Providers[position]
		if provider.Name != entry.Name {
			t.Errorf("%s name: want %q, got %q", entry.ID, entry.Name, provider.Name)
		}
		if len(provider.Models) != entry.Models || provider.AllModels < entry.Models {
			t.Errorf("%s models: want %d, got %d (allModels %d)", entry.ID, entry.Models, len(provider.Models), provider.AllModels)
		}
		apis := map[string]bool{}
		for _, model := range provider.Models {
			apis[model.API] = true
		}
		if len(apis) != len(entry.APIs) {
			t.Errorf("%s protocols: want %v, got %v", entry.ID, entry.APIs, sortedKeys(apis))
			continue
		}
		for _, api := range entry.APIs {
			if !apis[api] {
				t.Errorf("%s is missing protocol %q", entry.ID, api)
			}
		}
	}
	listed := map[string]bool{}
	for _, provider := range catalog.Providers {
		listed[provider.ID] = true
	}
	for _, id := range catalogProviderIDs() {
		if !listed[id] {
			t.Errorf("served catalog provider %q is absent from the embedded catalog", id)
		}
	}
	for _, entry := range golden.Catalog {
		// providers with no chat model are not served (as in DSH).
		if !listed[entry.ID] || entry.Models == 0 {
			continue
		}
		if catalogProvider(entry.ID) == nil {
			t.Errorf("pi-ai provider %q is not served by catalogProvider", entry.ID)
		}
	}
}

// TestPiAiCatalogModelEntriesMatchPiAiBuiltins compares every catalog model a
// wire scenario names with the model object pi-ai served that scenario from.
func TestPiAiCatalogModelEntriesMatchPiAiBuiltins(t *testing.T) {
	golden := loadWireGolden(t)
	catalog := readCatalogFile(t)
	checked := 0
	for _, scenario := range golden.Scenarios {
		var expected piModelJSON
		if err := json.Unmarshal(scenario.Model, &expected); err != nil {
			t.Fatalf("%s: decode model: %v", scenario.Name, err)
		}
		var actual *piModelJSON
		for providerIndex := range catalog.Providers {
			if catalog.Providers[providerIndex].ID != scenario.Provider {
				continue
			}
			for modelIndex := range catalog.Providers[providerIndex].Models {
				if catalog.Providers[providerIndex].Models[modelIndex].ID == expected.ID {
					actual = &catalog.Providers[providerIndex].Models[modelIndex]
					break
				}
			}
		}
		if actual == nil {
			t.Errorf("%s: catalog lacks %s/%s", scenario.Name, scenario.Provider, expected.ID)
			continue
		}
		wantJSON, _ := json.Marshal(expected)
		gotJSON, _ := json.Marshal(*actual)
		var wantValue, gotValue any
		_ = json.Unmarshal(wantJSON, &wantValue)
		_ = json.Unmarshal(gotJSON, &gotValue)
		if scenario.PatchedModel {
			// the scenario overrides baseUrl to give Azure an endpoint.
			for _, value := range []any{wantValue, gotValue} {
				if record, ok := value.(map[string]any); ok {
					delete(record, "baseUrl")
				}
			}
		}
		want, err := json.Marshal(wantValue)
		if err != nil {
			t.Fatalf("marshal want: %v", err)
		}
		got, _ := json.Marshal(gotValue)
		if string(want) != string(got) {
			t.Errorf("%s: catalog entry %s/%s differs from pi-ai:\n want %s\n  got %s",
				scenario.Name, scenario.Provider, expected.ID, want, got)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no catalog entry compared")
	}
}
