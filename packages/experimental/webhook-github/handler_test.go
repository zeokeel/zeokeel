// Port of DSH packages/experimental/webhook-github/tests/handler.spec.ts.
//
// DSH starts a real Node HTTP server on 127.0.0.1; Go starts a real
// httptest.Server on loopback and drives it with a real client. The signature is
// computed here exactly as GitHub documents it (sha256 HMAC of the raw body).

package webhookgithub_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/experimental/webhook"
	webhookgithub "github.com/zeokeel/zeokeel/packages/experimental/webhook-github"
)

// secretRotation is the mutable credential fake: it records the secret the
// handler resolved for each request.
type secretRotation struct {
	mu       sync.Mutex
	secret   string
	err      error
	resolves int
}

func (s *secretRotation) Name() string { return credentials.ServiceName }

func (s *secretRotation) Resolve(credentials.CredentialRef) (*credentials.ResolvedCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resolves++
	if s.err != nil {
		return nil, s.err
	}
	if s.secret == "" {
		return nil, nil
	}
	return &credentials.ResolvedCredential{Value: s.secret, Source: "environment"}, nil
}

func (s *secretRotation) Describe(credentials.CredentialRef) (credentials.CredentialInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return credentials.CredentialInfo{Configured: s.secret != ""}, nil
}

func (s *secretRotation) Set(credentials.CredentialRef, string) error { return nil }
func (s *secretRotation) Unset(credentials.CredentialRef) error       { return nil }
func (s *secretRotation) ReadRecord(credentials.CredentialKey) (*credentials.CredentialRecord, error) {
	return nil, nil
}
func (s *secretRotation) DescribeRecord(credentials.CredentialKey) (credentials.CredentialRecordInfo, error) {
	return credentials.CredentialRecordInfo{}, nil
}
func (s *secretRotation) ListRecords() ([]credentials.CredentialRecordEntry, error) {
	return nil, nil
}
func (s *secretRotation) ModifyRecord(credentials.CredentialKey, credentials.RecordMutation) (*credentials.CredentialRecord, error) {
	return nil, nil
}
func (s *secretRotation) DeleteRecord(credentials.CredentialKey) error { return nil }

func (s *secretRotation) setSecret(value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.secret = value
}

func (s *secretRotation) setError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

// dispatchRecorder is the rule that observes dispatch.
type dispatchRecorder struct {
	mu         sync.Mutex
	deliveries []webhook.VerifiedWebhookDelivery
	fail       bool
}

func (d *dispatchRecorder) record(delivery webhook.VerifiedWebhookDelivery) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.deliveries = append(d.deliveries, delivery)
}

func (d *dispatchRecorder) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.deliveries)
}

func (d *dispatchRecorder) first() webhook.VerifiedWebhookDelivery {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.deliveries[0]
}

// fakeContext builds the handler's context: a real webhookRuntime carrying one
// observing rule plus the credential fake.
type fakeContext struct {
	root       cordis.Context
	secrets    *secretRotation
	dispatched *dispatchRecorder
	runtime    *webhook.WebhookRuntime
	logs       *logCapture
}

func newFakeContext(t *testing.T) *fakeContext {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	secrets := &secretRotation{secret: "fixture-secret"}
	if _, err := root.Provide(credentials.Key, credentials.CredentialProvider(secrets)); err != nil {
		t.Fatalf("provide credentials: %v", err)
	}
	dispatched := &dispatchRecorder{}
	runtime := webhook.NewWebhookRuntime(root, webhook.Deps{})
	if _, err := runtime.Register(webhook.WebhookRule{
		ID: webhook.NewWebhookRuleID("observe"), Kind: "github",
		Run: func(_ context.Context, delivery webhook.VerifiedWebhookDelivery) (*webhook.WebhookSessionRequest, error) {
			dispatched.record(delivery)
			return nil, nil
		},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if _, err := root.Provide(webhook.Key, runtime); err != nil {
		t.Fatalf("provide webhookRuntime: %v", err)
	}
	return &fakeContext{root: root, secrets: secrets, dispatched: dispatched, runtime: runtime, logs: captureLogs(t, root)}
}

// serve starts a real loopback server around the package-owned route handler.
func (f *fakeContext) serve(t *testing.T, maxBodyBytes int) *httptest.Server {
	t.Helper()
	handler := webhookgithub.CreateGitHubWebhookHandler(f.root, webhookgithub.GitHubWebhookHandlerConfig{
		Source:       "primary",
		SecretEnv:    "DSH_GITHUB_WEBHOOK_SECRET",
		MaxBodyBytes: maxBodyBytes,
	})
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		_ = handler(response, request, nil)
	}))
	t.Cleanup(server.Close)
	return server
}

// signature is the HMAC header for one exact UTF-8 body.
func signature(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// postOptions mirrors the spec's request options.
type postOptions struct {
	secret      string
	signature   string
	event       string
	delivery    string
	contentType string
	method      string
}

// post sends one GitHub-shaped request.
func post(t *testing.T, server *httptest.Server, body string, options postOptions) *http.Response {
	t.Helper()
	secret := options.secret
	if secret == "" {
		secret = "fixture-secret"
	}
	method := options.method
	if method == "" {
		method = http.MethodPost
	}
	signed := options.signature
	if signed == "" {
		signed = signature(secret, body)
	}
	event := options.event
	if event == "" {
		event = "pull_request"
	}
	delivery := options.delivery
	if delivery == "" {
		delivery = "delivery-1"
	}
	contentType := options.contentType
	if contentType == "" {
		contentType = "application/json"
	}
	var reader io.Reader
	if method != http.MethodGet {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequest(method, server.URL, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	request.Header.Set("content-type", contentType)
	request.Header.Set("x-hub-signature-256", signed)
	request.Header.Set("x-github-event", event)
	request.Header.Set("x-github-delivery", delivery)
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	t.Cleanup(func() { _ = response.Body.Close() })
	return response
}

func TestVerifiesProjectsDispatchesAndAnswers202(t *testing.T) {
	fake := newFakeContext(t)
	server := fake.serve(t, 1024)
	body := `{"action":"ready_for_review","number":1}`
	response := post(t, server, body, postOptions{contentType: "application/json; charset=utf-8"})
	if response.StatusCode != 202 {
		t.Fatalf("status = %d", response.StatusCode)
	}
	payload, _ := io.ReadAll(response.Body)
	if len(payload) != 0 {
		t.Fatalf("body = %q", payload)
	}
	if got := fake.dispatched.count(); got != 1 {
		t.Fatalf("dispatch calls = %d", got)
	}
	delivery := fake.dispatched.first()
	if delivery.Kind != "github" || delivery.Source != "primary" || delivery.DeliveryID != "delivery-1" {
		t.Fatalf("delivery = %+v", delivery)
	}
	event, decodeErr := webhookgithub.AsGitHubWebhookEvent(delivery.Event)
	if decodeErr != nil {
		t.Fatalf("event: %v", decodeErr)
	}
	if event.Name != "pull_request" {
		t.Fatalf("event name = %q", event.Name)
	}
	if event.Payload["action"] != "ready_for_review" || event.Payload["number"] != float64(1) {
		t.Fatalf("payload = %+v", event.Payload)
	}
	if delivery.ReceivedAt <= 0 {
		t.Fatalf("receivedAt = %v", delivery.ReceivedAt)
	}
}

func TestResolvesTheSecretForEachRequestSoRotationTakesEffectImmediately(t *testing.T) {
	fake := newFakeContext(t)
	fake.secrets.setSecret("first")
	server := fake.serve(t, 1024)
	body := `{"ping":true}`
	if got := post(t, server, body, postOptions{secret: "first", delivery: "first"}).StatusCode; got != 202 {
		t.Fatalf("first status = %d", got)
	}
	fake.secrets.setSecret("second")
	if got := post(t, server, body, postOptions{secret: "first", delivery: "stale"}).StatusCode; got != 401 {
		t.Fatalf("stale status = %d", got)
	}
	if got := post(t, server, body, postOptions{secret: "second", delivery: "second"}).StatusCode; got != 202 {
		t.Fatalf("rotated status = %d", got)
	}
	if got := fake.dispatched.count(); got != 2 {
		t.Fatalf("dispatch calls = %d", got)
	}
}

func TestRejectsAnInvalidRequestBeforeDispatch(t *testing.T) {
	cases := []struct {
		label   string
		options postOptions
		status  int
	}{
		{"method", postOptions{method: http.MethodGet}, 405},
		{"content type", postOptions{contentType: "text/plain"}, 415},
		{"content type parameter", postOptions{contentType: "application/json; boundary=x"}, 415},
		{"content type parameters", postOptions{contentType: "application/json; charset=utf-8; boundary=x"}, 415},
		{"signature", postOptions{signature: "sha256=bad"}, 401},
		{"event header", postOptions{event: ""}, 400},
		{"delivery header", postOptions{delivery: ""}, 400},
	}
	for _, testCase := range cases {
		t.Run(testCase.label, func(t *testing.T) {
			options := testCase.options
			if testCase.label == "event header" || testCase.label == "delivery header" {
				// An explicitly empty required header is the spec's shape; the
				// helper defaults blanks, so send them directly.
				fake := newFakeContext(t)
				server := fake.serve(t, 1024)
				response := postWithEmptyHeader(t, server, "{}", testCase.label)
				if response.StatusCode != testCase.status {
					t.Fatalf("status = %d", response.StatusCode)
				}
				if fake.dispatched.count() != 0 {
					t.Fatal("dispatch happened")
				}
				return
			}
			fake := newFakeContext(t)
			server := fake.serve(t, 1024)
			response := post(t, server, "{}", options)
			if response.StatusCode != testCase.status {
				t.Fatalf("status = %d", response.StatusCode)
			}
			if testCase.status == 405 {
				if got := response.Header.Get("allow"); got != "POST" {
					t.Fatalf("allow = %q", got)
				}
			}
			if fake.dispatched.count() != 0 {
				t.Fatal("dispatch happened")
			}
		})
	}
}

// postWithEmptyHeader sends one request with an explicitly empty required
// header.
func postWithEmptyHeader(t *testing.T, server *httptest.Server, body string, header string) *http.Response {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, server.URL, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	request.Header.Set("content-type", "application/json")
	request.Header.Set("x-hub-signature-256", signature("fixture-secret", body))
	request.Header.Set("x-github-event", "pull_request")
	request.Header.Set("x-github-delivery", "delivery-1")
	// Go's client refuses to send an empty header value on the wire, so send a
	// single space: Node sees a non-empty value that trims to nothing.
	if header == "event header" {
		request.Header["X-Github-Event"] = []string{" "}
	} else {
		request.Header["X-Github-Delivery"] = []string{" "}
	}
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	t.Cleanup(func() { _ = response.Body.Close() })
	return response
}

func TestRejectsAMissingContentTypeBeforeBodyProcessing(t *testing.T) {
	fake := newFakeContext(t)
	handler := webhookgithub.CreateGitHubWebhookHandler(fake.root, webhookgithub.GitHubWebhookHandlerConfig{
		Source: "primary", SecretEnv: "DSH_GITHUB_WEBHOOK_SECRET", MaxBodyBytes: 1024,
	})
	request := httptest.NewRequest(http.MethodPost, "/github", strings.NewReader("{}"))
	request.Header.Del("content-type")
	recorder := httptest.NewRecorder()
	if err := handler(recorder, request, nil); err != nil {
		t.Fatalf("handler: %v", err)
	}
	if recorder.Code != 415 {
		t.Fatalf("status = %d", recorder.Code)
	}
	if fake.dispatched.count() != 0 {
		t.Fatal("dispatch happened")
	}
}

func TestRejectsDuplicateRequiredHeaders(t *testing.T) {
	fake := newFakeContext(t)
	handler := webhookgithub.CreateGitHubWebhookHandler(fake.root, webhookgithub.GitHubWebhookHandlerConfig{
		Source: "primary", SecretEnv: "DSH_GITHUB_WEBHOOK_SECRET", MaxBodyBytes: 1024,
	})
	request := httptest.NewRequest(http.MethodPost, "/github", strings.NewReader("{}"))
	request.Header.Set("content-type", "application/json")
	request.Header["X-Hub-Signature-256"] = []string{"sha256=unused"}
	request.Header["X-Github-Delivery"] = []string{"delivery-1"}
	request.Header["X-Github-Event"] = []string{"pull_request", "ping"}
	recorder := httptest.NewRecorder()
	if err := handler(recorder, request, nil); err != nil {
		t.Fatalf("handler: %v", err)
	}
	if recorder.Code != 400 {
		t.Fatalf("status = %d", recorder.Code)
	}
	if fake.dispatched.count() != 0 {
		t.Fatal("dispatch happened")
	}
}

func TestRejectsASignedBodyThatIsNotALosslessJSONObject(t *testing.T) {
	cases := []struct {
		label string
		body  string
	}{
		{"not JSON", "{"},
		{"array", "[]"},
		{"non-lossless number", `{"value":1e400}`},
	}
	for _, testCase := range cases {
		t.Run(testCase.label, func(t *testing.T) {
			fake := newFakeContext(t)
			server := fake.serve(t, 1024)
			response := post(t, server, testCase.body, postOptions{})
			if response.StatusCode != 400 {
				t.Fatalf("status = %d", response.StatusCode)
			}
			if fake.dispatched.count() != 0 {
				t.Fatal("dispatch happened")
			}
		})
	}
}

func TestRejectsADeclaredBodyOverTheConfiguredCap(t *testing.T) {
	fake := newFakeContext(t)
	server := fake.serve(t, 2)
	response := post(t, server, "{} ", postOptions{})
	if response.StatusCode != 413 {
		t.Fatalf("status = %d", response.StatusCode)
	}
	if fake.dispatched.count() != 0 {
		t.Fatal("dispatch happened")
	}
}

func TestAnswers413ForAChunkedBodyOverTheCap(t *testing.T) {
	fake := newFakeContext(t)
	server := fake.serve(t, 2)
	request, err := http.NewRequest(http.MethodPost, server.URL, strings.NewReader("abc"))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	// No Content-Length: the transfer is chunked, so the cap applies while
	// reading.
	request.ContentLength = -1
	request.Header.Set("content-type", "application/json")
	request.Header.Set("x-hub-signature-256", "sha256=unused")
	request.Header.Set("x-github-event", "pull_request")
	request.Header.Set("x-github-delivery", "chunked-delivery")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != 413 {
		t.Fatalf("status = %d", response.StatusCode)
	}
	body, _ := io.ReadAll(response.Body)
	if string(body) != "request body is too large" {
		t.Fatalf("body = %q", body)
	}
	if fake.dispatched.count() != 0 {
		t.Fatal("dispatch happened")
	}
}

func TestAnswers503WhenTheCredentialOrRuntimeIsUnavailable(t *testing.T) {
	missing := newFakeContext(t)
	missing.secrets.setSecret("")
	missingServer := missing.serve(t, 1024)
	if got := post(t, missingServer, "{}", postOptions{secret: "fixture-secret"}).StatusCode; got != 503 {
		t.Fatalf("missing secret status = %d", got)
	}

	closing := newFakeContext(t)
	if err := closing.root.DisposeAll(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	closingServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		handler := webhookgithub.CreateGitHubWebhookHandler(closing.root, webhookgithub.GitHubWebhookHandlerConfig{
			Source: "primary", SecretEnv: "DSH_GITHUB_WEBHOOK_SECRET", MaxBodyBytes: 1024,
		})
		_ = handler(response, request, nil)
	}))
	t.Cleanup(closingServer.Close)
	if got := post(t, closingServer, "{}", postOptions{}).StatusCode; got != 503 {
		t.Fatalf("closing runtime status = %d", got)
	}
}

func TestDoesNotLeakTheSignedPayloadOrSecretInAnInfrastructureDiagnostic(t *testing.T) {
	fake := newFakeContext(t)
	fake.secrets.setSecret("super-secret")
	fake.secrets.setError(errors.New("credential store unavailable"))
	server := fake.serve(t, 1024)
	body, err := json.Marshal(map[string]any{"private": "payload-secret"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if got := post(t, server, string(body), postOptions{secret: "super-secret"}).StatusCode; got != 503 {
		t.Fatalf("status = %d", got)
	}
	diagnostics := strings.Join(fake.logs.messages(cordis.LogWarn), "\n")
	if diagnostics == "" {
		t.Fatal("no diagnostic was logged")
	}
	for _, secret := range []string{"super-secret", "payload-secret"} {
		if strings.Contains(diagnostics, secret) {
			t.Fatalf("diagnostic leaked %q: %s", secret, diagnostics)
		}
	}
}
