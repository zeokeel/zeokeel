// Port of DSH packages/experimental/webhook-github/tests/loader-composition.spec.ts.
//
// The spec mounts the real host WebServer plus fixture services and posts one
// signed request. Go mounts the same rows through third_party/loader (entry
// options instead of a cordis.yml document, which third_party/loader does not
// parse) and drives the real loopback listener with a real client.

package webhookgithub_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/experimental/webhook"
	webhookgithub "github.com/zeokeel/zeokeel/packages/experimental/webhook-github"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// fixtureDependencies provides the credential fake the spec's
// `fixture-dependencies` row supplies.
type fixtureDependencies struct {
	provider *secretRotation
}

func (*fixtureDependencies) Name() string { return "fixture-dependencies" }

func (f *fixtureDependencies) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(credentials.Key, credentials.CredentialProvider(f.provider))
	return err
}

func TestRegistersOnARealWebServerAndDispatchesASignedRequest(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })

	secrets := &secretRotation{secret: "loader-secret"}
	dispatched := &dispatchRecorder{}
	deps := &fixtureDependencies{provider: secrets}
	webhookDeps := webhook.Deps{}
	webhookRuntime := webhook.NewWebhookRuntime(root, webhookDeps)
	if _, err := webhookRuntime.Register(webhook.WebhookRule{
		ID: webhook.NewWebhookRuleID("observe"), Kind: "github",
		Run: func(_ context.Context, delivery webhook.VerifiedWebhookDelivery) (*webhook.WebhookSessionRequest, error) {
			dispatched.record(delivery)
			return nil, nil
		},
	}); err != nil {
		t.Fatalf("register rule: %v", err)
	}

	l, _, err := loader.Start(root, loader.Options{
		Lookup: func(name string) (registry.Factory, bool) {
			switch name {
			case "fixture-dependencies":
				return func() cordis.Plugin { return deps }, true
			case webserver.PackageName:
				return func() cordis.Plugin { return &webserver.Plugin{} }, true
			case webhook.PackageName:
				return func() cordis.Plugin { return &fixtureWebhookPlugin{runtime: webhookRuntime} }, true
			case webhookgithub.PackageName:
				return func() cordis.Plugin { return &webhookgithub.Plugin{} }, true
			}
			return nil, false
		},
	})
	if err != nil {
		t.Fatalf("start loader: %v", err)
	}
	if err := l.Mount([]loader.EntryOptions{
		{"id": "fixture-dependencies", "name": "fixture-dependencies"},
		{"id": "webserver", "name": webserver.PackageName, "config": map[string]any{"host": "127.0.0.1", "port": float64(0)}},
		{"id": "webhook", "name": webhook.PackageName},
		{"id": "webhook-github", "name": webhookgithub.PackageName, "config": map[string]any{
			"source":       "loader",
			"path":         "/github",
			"secretEnv":    "DSH_GITHUB_WEBHOOK_SECRET",
			"maxBodyBytes": float64(1024),
		}},
	}); err != nil {
		t.Fatalf("mount: %v", err)
	}
	for _, entry := range l.Entries() {
		if !entry.Active() {
			t.Fatalf("row %s did not activate: %v", entry.LocalID(), entry.ActivationError())
		}
	}

	server, ok := root.Get(webserver.Key)
	if !ok || server == nil {
		t.Fatal("ctx.webServer is not provided")
	}
	port, listening := server.Port()
	if !listening {
		t.Fatal("the web server is not listening")
	}

	body := `{"action":"ready_for_review"}`
	mac := hmac.New(sha256.New, []byte("loader-secret"))
	mac.Write([]byte(body))
	signed := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	request, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:"+itoa(port)+"/github", strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	request.Header.Set("content-type", "application/json")
	request.Header.Set("x-hub-signature-256", signed)
	request.Header.Set("x-github-event", "pull_request")
	request.Header.Set("x-github-delivery", "loader-delivery")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != 202 {
		t.Fatalf("status = %d", response.StatusCode)
	}
	deadline := 0
	for dispatched.count() != 1 && deadline < 1000 {
		deadline++
	}
	if dispatched.count() != 1 {
		t.Fatalf("dispatch calls = %d", dispatched.count())
	}
}

// fixtureWebhookPlugin provides the runtime the composition test built.
type fixtureWebhookPlugin struct{ runtime *webhook.WebhookRuntime }

func (*fixtureWebhookPlugin) Name() string { return "webhook" }

func (f *fixtureWebhookPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(webhook.Key, f.runtime)
	return err
}

// itoa renders a small port number.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := []byte{}
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
