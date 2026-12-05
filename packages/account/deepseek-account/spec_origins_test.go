// Port of DSH packages/account/deepseek-account/tests/origins.spec.ts:
// notification APIs use the Harness origin while account APIs, browser pages
// and the private grant stay on the Platform origin.

package deepseekaccount

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/authorization"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	credentialslocal "github.com/zeokeel/zeokeel/packages/credentials/credentials-local"
)

type originRequest struct {
	method, url, token string
	headers            map[string]string
}

// originRecorder records the requests one mock Platform or Harness server got.
type originRecorder struct {
	mu    sync.Mutex
	seen  []originRequest
	body  func(path string) string
	serve *httptest.Server
}

func newOriginRecorder(t *testing.T) *originRecorder {
	t.Helper()
	recorder := &originRecorder{}
	recorder.serve = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		headers := map[string]string{}
		for name := range r.Header {
			headers[strings.ToLower(name)] = r.Header.Get(name)
		}
		recorder.mu.Lock()
		recorder.seen = append(recorder.seen, originRequest{
			method: r.Method, url: r.URL.RequestURI(), token: r.Header.Get(AccountTokenHeader), headers: headers,
		})
		payload := `{"code":0,"data":{"biz_code":0,"biz_data":null}}`
		if recorder.body != nil {
			payload = recorder.body(r.URL.Path)
		}
		recorder.mu.Unlock()
		w.Header().Set("content-type", "application/json")
		_, _ = io.WriteString(w, payload)
	}))
	t.Cleanup(recorder.serve.Close)
	return recorder
}

func (r *originRecorder) origin() string { return r.serve.URL }

func (r *originRecorder) paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, request := range r.seen {
		out = append(out, request.url)
	}
	return out
}

func (r *originRecorder) requests() []originRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]originRequest(nil), r.seen...)
}

// composeAccountWith mounts the account service over the real credentials and
// authorization services; before runs after the provider is live, so the
// fixture can store a grant the way another process would have.
func composeAccountWith(t *testing.T, before func(credentials.CredentialProvider), config map[string]any) (cordis.Context, *DeepSeekAccount, error) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(authorization.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(credentialslocal.Plugin{}, map[string]any{
		"path": filepath.Join(t.TempDir(), "credentials.yaml"), "watch": false,
	}); err != nil {
		t.Fatal(err)
	}
	store, _ := cordis.Get(root, credentials.Key)
	if before != nil {
		before(store)
	}
	fiber, err := root.Plugin(&Plugin{}, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		return root, nil, err
	}
	account, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("account service not live")
	}
	return root, account, nil
}

func storeGrantIssuedBy(issuer string) func(credentials.CredentialProvider) {
	return func(store credentials.CredentialProvider) {
		if _, err := store.ModifyRecord(grantKey, func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
			return &credentials.CredentialRecord{Kind: credentials.KindGrant,
				Payload: map[string]any{"version": 1, "token": "fixture-token", "issuer": issuer}}, nil
		}); err != nil {
			panic(err)
		}
	}
}

func TestRoutesOnlyNotificationAPIsToHarness(t *testing.T) {
	id := "f487920c-a8d5-59b6-90f0-b787adc97980"
	content := `{"id":` + quoteJSON(id) + `,"created_at":"2026-10-28T06:12:11Z","display_until":null,` +
		`"title":"News","body":"Content","actions":[]}`
	platform := newOriginRecorder(t)
	platform.body = func(path string) string {
		switch path {
		case pathCurrentUser:
			return `{"code":0,"data":{"biz_code":0,"biz_data":{"id":"account","email":""}}}`
		case pathUserSummary:
			return `{"code":0,"data":{"biz_code":0,"biz_data":{"normal_wallets":[],"bonus_wallets":[]}}}`
		}
		return `{"code":0,"data":{"biz_code":0,"biz_data":null}}`
	}
	harness := newOriginRecorder(t)
	harness.body = func(path string) string {
		switch {
		case strings.HasSuffix(path, "/list"):
			return `{"code":0,"data":{"biz_code":0,"biz_data":{"notifications":[` + content + `],"next_poll_after":600}}}`
		case strings.HasSuffix(path, "/content"):
			return `{"code":0,"data":{"biz_code":0,"biz_data":` + content + `}}`
		}
		return `{"code":0,"data":{"biz_code":0,"biz_data":{"acked":true}}}`
	}
	_, account, err := composeAccountWith(t, storeGrantIssuedBy(platform.origin()), map[string]any{
		"platformOrigin": platform.origin(), "harnessOrigin": harness.origin(),
		"allowLoopbackHttp": true, "logoutRetryDelayMs": 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	state := mustState(t, account)
	if state.Status != StatusCredentialStored || state.Links.UsageURL != platform.origin()+"/usage" || state.Links.TopUpURL != platform.origin()+"/top_up" {
		t.Fatalf("state %+v", state)
	}
	session, err := account.GetPlatformSession()
	if err != nil || session == nil || session.Origin != platform.origin() || session.Token != "fixture-token" {
		t.Fatalf("session %+v %v", session, err)
	}
	client := AccountClientMetadata{Version: "test", Locale: "en"}
	if profile, err := account.GetProfile(client); err != nil || profile == nil || profile.Status != OutcomeReady {
		t.Fatalf("profile %+v %v", profile, err)
	}
	if balance, err := account.GetBalance(client); err != nil || balance == nil || balance.Status != OutcomeReady {
		t.Fatalf("balance %+v %v", balance, err)
	}
	batch, err := account.GetNotifications(client)
	if err != nil || batch == nil || len(batch.Notifications) != 1 || batch.Notifications[0].ID != id {
		t.Fatalf("notifications %+v %v", batch, err)
	}
	if got, err := account.GetNotificationContent(id, client); err != nil || got == nil || got.ID != id {
		t.Fatalf("content %+v %v", got, err)
	}
	if acked, err := account.ReportNotificationEvent(id, "dismissed", client); err != nil || !acked {
		t.Fatalf("%v %v", acked, err)
	}
	if got, want := platform.paths(), []string{pathCurrentUser, pathUserSummary}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("platform requests %v", got)
	}
	want := []string{
		"/api/v0/users/notifications/list",
		"/api/v0/users/notifications/content?id=" + id,
		"/api/v0/users/notifications/events",
	}
	if got := harness.paths(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("harness requests %v", got)
	}
	for _, request := range harness.requests() {
		if request.token != "fixture-token" {
			t.Fatalf("%s: token %q", request.url, request.token)
		}
	}
}

func TestKeepsTheGrantAndPagesOnPlatformWhileAllowingANotificationOriginOverride(t *testing.T) {
	platform := newOriginRecorder(t)
	private := newOriginRecorder(t).origin()
	if _, rejected, err := composeAccountWith(t, storeGrantIssuedBy(platform.origin()), map[string]any{
		"platformOrigin": private, "harnessOrigin": private, "allowLoopbackHttp": true,
	}); err != nil {
		t.Fatal(err)
	} else if state := mustState(t, rejected); state.Status != StatusSignedOut {
		t.Fatalf("a grant of another environment was kept: %+v", state)
	}
	harness := newOriginRecorder(t)
	harness.body = func(string) string {
		return `{"code":0,"data":{"biz_code":0,"biz_data":{"notifications":[],"next_poll_after":600}}}`
	}
	_, account, err := composeAccountWith(t, storeGrantIssuedBy(private), map[string]any{
		"platformOrigin": private, "harnessOrigin": harness.origin(), "allowLoopbackHttp": true,
		"requestHeaders":        map[string]any{"x-deployment": "base"},
		"accountRequestHeaders": map[string]any{"x-account": "account"},
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := account.GetPlatformSession()
	if err != nil || session == nil || session.Origin != private || session.Token != "fixture-token" {
		t.Fatalf("session %+v %v", session, err)
	}
	if session.RequestHeaders["x-deployment"] != "base" || session.RequestHeaders["x-account"] != "account" {
		t.Fatalf("session headers %v", session.RequestHeaders)
	}
	if _, err := account.GetNotifications(AccountClientMetadata{Version: "test", Locale: "en"}); err != nil {
		t.Fatal(err)
	}
	requests := harness.requests()
	if len(requests) != 1 || requests[0].url != "/api/v0/users/notifications/list" {
		t.Fatalf("harness requests %+v", requests)
	}
	if requests[0].token != "fixture-token" {
		t.Fatalf("harness token %q", requests[0].token)
	}
	if requests[0].headers["x-deployment"] != "base" || requests[0].headers["x-account"] != "account" {
		t.Fatalf("notification headers %v", requests[0].headers)
	}
}

func TestRejectsAnInvalidNotificationOriginDuringInitialization(t *testing.T) {
	for _, harnessOrigin := range []string{"http://remote.example", "https://notifications.example/path"} {
		_, _, err := composeAccountWith(t, nil, map[string]any{
			"platformOrigin": "https://platform.deepseek.com", "harnessOrigin": harnessOrigin,
		})
		if err == nil || !strings.Contains(err.Error(), "harnessOrigin") {
			t.Fatalf("%s: %v", harnessOrigin, err)
		}
	}
}
