// Port of DSH packages/account/deepseek-account/tests/remote.spec.ts,
// client-headers.spec.ts, details.spec.ts, authorization-response.spec.ts and
// logout.spec.ts, plus end-to-end calls of every `account` Remote method
// through the real gateway (reference trace testdata/dsh/boot-empty-home.ndjson).

package deepseekaccount

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/credentials/authorization"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

func TestPlatformClientHeaders(t *testing.T) {
	for platform, expected := range map[string]string{"darwin": "desktop-mac", "win32": "desktop-win", "": "web"} {
		got := PlatformClientHeaders(platform, AccountClientMetadata{Version: "1.2.3", Locale: "zh-CN", TimezoneOffsetSeconds: 28_800})
		want := map[string]string{"x-client-bundle-id": "", "x-client-platform": expected, "x-client-version": "1.2.3",
			"x-client-locale": "zh_CN", "x-client-timezone-offset": "28800"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: %v", platform, got)
		}
	}
	locale := func(value string) string {
		return PlatformClientHeaders("", AccountClientMetadata{Version: "v", Locale: value})["x-client-locale"]
	}
	if locale("zh") != "zh_CN" || locale("ZH_hans") != "zh_CN" {
		t.Fatal("zh not selected")
	}
	for _, value := range []string{"ja", "ja-JP", "en", "en-US", "fr-FR", "English", "", "zhx"} {
		if locale(value) != "en_US" {
			t.Fatalf("%q", value)
		}
	}
}

func TestProfileProjection(t *testing.T) {
	for _, picture := range []string{`null`, `""`, `"https://example.test/avatar.png"`, ``} {
		raw := `{"id":"user","email":"masked@example.test","id_profile":{"name":"User"` + map[bool]string{true: "", false: `,"picture":` + picture}[picture == ""] + `}}`
		got, err := profile(json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		if picture == `"https://example.test/avatar.png"` {
			if got.AvatarURL == nil || *got.AvatarURL != "https://example.test/avatar.png" {
				t.Fatalf("%s: %v", picture, got.AvatarURL)
			}
		} else if got.AvatarURL != nil {
			t.Fatalf("%s: %v", picture, *got.AvatarURL)
		}
	}
	got, err := profile(json.RawMessage(`{"email":""}`))
	if encoded, _ := json.Marshal(got); err != nil || string(encoded) != `{"id":null,"name":null,"contact":null,"avatarUrl":null}` {
		t.Fatalf("%s %v", encoded, err)
	}
	if got, _ := profile(json.RawMessage(`{"email":"","id_profile":{"name":""}}`)); got.Name != nil {
		t.Fatal("empty name kept")
	}
}

func withPlatformResponse(t *testing.T, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	t.Cleanup(server.Close)
	return server.URL
}

func TestRecognizesInvalidAuthorization(t *testing.T) {
	silence(t)
	for _, data := range []string{`null`, ``} {
		body := `{"code":40003}`
		if data != "" {
			body = `{"code":40003,"data":null}`
		}
		origin := withPlatformResponse(t, body)
		if _, err := requestAccount(context.Background(), origin, pathCurrentUser, "fixture-token", map[string]string{}); !IsAccountUnauthorized(err) {
			t.Fatalf("%q: %v", data, err)
		}
	}
	origin := withPlatformResponse(t, `{"code":40003,"data":null}`)
	if _, err := requestPlatform(context.Background(), origin, "auth_exchange", map[string]any{}, map[string]string{}); err == nil || err.Error() != "account: protocol" || IsAccountUnauthorized(err) {
		t.Fatalf("exchange: %v", err)
	}
}

func TestRevokeAccountRetries(t *testing.T) {
	var calls atomic.Int32
	var failing atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get(AccountTokenHeader) != "old-token" || r.Header.Get("cookie") != "test-gate" {
			t.Errorf("headers %v", r.Header)
		}
		if failing.Load() > 0 {
			failing.Add(-1)
			w.WriteHeader(503)
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"biz_code":0,"biz_data":null}}`))
	}))
	defer server.Close()
	policy := LogoutRetryPolicy{MaxRetries: 5, DelayMs: 1, RequestTimeoutMs: 30_000}
	headers := map[string]string{"cookie": "test-gate"}
	silence(t)
	revokeAccount(context.Background(), server.URL, "old-token", policy, headers)
	if calls.Load() != 1 {
		t.Fatalf("success: %d calls", calls.Load())
	}
	calls.Store(0)
	failing.Store(100)
	revokeAccount(context.Background(), server.URL, "old-token", policy, headers)
	if calls.Load() != 6 {
		t.Fatalf("exhaustion: %d calls", calls.Load())
	}
	calls.Store(0)
	failing.Store(1)
	revokeAccount(context.Background(), server.URL, "old-token", policy, headers)
	if calls.Load() != 2 {
		t.Fatalf("recovery: %d calls", calls.Load())
	}
	calls.Store(0)
	failing.Store(100)
	revokeAccount(context.Background(), server.URL, "old-token", LogoutRetryPolicy{MaxRetries: 0, DelayMs: 1, RequestTimeoutMs: 30_000}, headers)
	if calls.Load() != 1 {
		t.Fatalf("disabled retries: %d calls", calls.Load())
	}
	calls.Store(0)
	closed, cancel := context.WithCancel(context.Background())
	cancel()
	revokeAccount(closed, server.URL, "old-token", policy, headers)
	if calls.Load() != 0 {
		t.Fatal("closed provider started work")
	}
	// A pending delay is cancelled and never starts another request.
	calls.Store(0)
	lifetime, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		revokeAccount(lifetime, server.URL, "old-token", LogoutRetryPolicy{MaxRetries: 5, DelayMs: 60_000, RequestTimeoutMs: 30_000}, headers)
		close(done)
	}()
	for calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	stop()
	<-done
	if calls.Load() != 1 {
		t.Fatalf("after cancelled delay: %d calls", calls.Load())
	}
}

func composeAccount(t *testing.T, config map[string]any) *gatewaytest.Host {
	t.Helper()
	return gatewaytest.Compose(t, gatewaytest.Step{Plugin: authorization.Plugin{}}, gatewaytest.Step{Plugin: &Plugin{}, Config: config})
}

func TestWatchStreamsInitialStateAndCredentialChanges(t *testing.T) {
	h := composeAccount(t, map[string]any{})
	account, _ := cordis.Get(h.Root, Key)
	ctx, cancel := context.WithCancel(context.Background())
	updates := make(chan AccountUpdate, 4)
	done := make(chan error, 1)
	go func() {
		done <- account.Watch(ctx, false, func(update AccountUpdate) error { updates <- update; return nil })
	}()
	if first := <-updates; first.Type != UpdateSnapshot || first.State.Status != StatusSignedOut {
		t.Fatalf("first %+v", first)
	}
	store, _ := cordis.Get(h.Root, credentials.Key)
	if _, err := store.ModifyRecord(grantKey, func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		return &credentials.CredentialRecord{Kind: credentials.KindGrant, Payload: map[string]any{"version": 1, "token": "fixture-token", "issuer": "https://platform.deepseek.com"}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if next := <-updates; next.Type != UpdateCredentialsChanged || next.State.Status != StatusCredentialStored {
		t.Fatalf("next %+v", next)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestWatchExpiryDeliversOnlyToCurrentSubscribers(t *testing.T) {
	h := composeAccount(t, map[string]any{})
	account, _ := cordis.Get(h.Root, Key)
	h.Root.Emit(EventSessionExpired)
	ctx, cancel := context.WithCancel(context.Background())
	items := make(chan string, 4)
	subscribed := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = account.WatchExpiry(ctx, func(item string) error { items <- item; return nil })
	}()
	go func() {
		// The listener registers before the loop waits; emit until observed.
		for {
			select {
			case <-subscribed:
				return
			default:
				h.Root.Emit(EventSessionExpired)
				time.Sleep(5 * time.Millisecond)
			}
		}
	}()
	if got := <-items; got != "session-expired" {
		t.Fatal(got)
	}
	close(subscribed)
	cancel()
	<-done
	// Provider disposal ends an open subscription.
	reopened := make(chan struct{})
	go func() {
		defer close(reopened)
		_ = account.WatchExpiry(context.Background(), func(string) error { return nil })
	}()
	_ = h.Root.DisposeAll()
	select {
	case <-reopened:
	case <-time.After(10 * time.Second):
		t.Fatal("subscription outlived the provider")
	}
}

func TestReportsRunningAccountWork(t *testing.T) {
	h := composeAccount(t, map[string]any{})
	account, _ := cordis.Get(h.Root, Key)
	if account.HasRunningAccountTasks() {
		t.Fatal("running without reports")
	}
	var running atomic.Bool
	idle := account.RegisterRunningTaskReport(func() bool { return false })
	dispose := account.RegisterRunningTaskReport(running.Load)
	if account.HasRunningAccountTasks() {
		t.Fatal("idle reports running")
	}
	running.Store(true)
	if !account.HasRunningAccountTasks() {
		t.Fatal("running not reported")
	}
	dispose()
	if account.HasRunningAccountTasks() {
		t.Fatal("disposed report kept")
	}
	idle()
}

// TestE2EAccountRemote drives every `account` Remote method through the real
// gateway on an empty home.
func TestE2EAccountRemote(t *testing.T) {
	h := composeAccount(t, map[string]any{})
	mux := h.Dial(t)
	// Reference trace seq 21/28.
	mux.Open("94222a40-7d88-4690-b368-6c70d66eaa0a", "account/watch", `{}`)
	if got := mux.Read(); got != `{"type":"item","streamId":"94222a40-7d88-4690-b368-6c70d66eaa0a","value":{"type":"snapshot","state":{"status":"signed-out","attempt":null,"links":{"usageUrl":"https://platform.deepseek.com/usage","topUpUrl":"https://platform.deepseek.com/top_up"}}}}` {
		t.Fatal(got)
	}
	signedOut := `{"status":"signed-out","attempt":null,"links":{"usageUrl":"https://platform.deepseek.com/usage","topUpUrl":"https://platform.deepseek.com/top_up"}}`
	client := `{"version":"1.2.3","locale":"en","timezoneOffsetSeconds":28800}`
	for _, call := range []struct{ endpoint, args, want string }{
		{"account/getState", `{}`, gatewaytest.Value(signedOut)},
		{"account/getProfile", `{"client":` + client + `}`, gatewaytest.Value(`null`)},
		{"account/getBalance", `{"client":` + client + `}`, gatewaytest.Value(`null`)},
		{"account/getNotifications", `{"client":` + client + `}`, gatewaytest.Value(`null`)},
		{"account/getNotificationContent", `{"id":"n1","client":` + client + `}`, gatewaytest.Value(`null`)},
		{"account/reportNotificationEvent", `{"id":"n1","event":"displayed","client":` + client + `}`, gatewaytest.Value(`false`)},
		{"account/cancelSignIn", `{"attemptId":"none"}`, gatewaytest.Value(signedOut)},
		{"account/signOut", `{"client":` + client + `}`, gatewaytest.Value(signedOut)},
		{"account/hasRunningAccountTasks", `{}`, gatewaytest.Value(`false`)},
	} {
		status, body := h.Call(t, call.endpoint, call.args)
		if status != 200 || body != call.want {
			t.Fatalf("%s: %d %s", call.endpoint, status, body)
		}
	}
	// Strict codecs: an extra client field and an unknown event are refused.
	for _, call := range []struct{ endpoint, args string }{
		{"account/getProfile", `{"client":{"version":"1","locale":"en","timezoneOffsetSeconds":0,"extra":1}}`},
		{"account/reportNotificationEvent", `{"id":"n1","event":"opened","client":` + client + `}`},
		{"account/startSignIn", `{"client":` + client + `,"callbackOrigin":"http://127.0.0.1:1","loginSource":"cli"}`},
	} {
		if _, body := h.Call(t, call.endpoint, call.args); !strings.Contains(body, `"ok":false`) {
			t.Fatalf("%s accepted: %s", call.endpoint, body)
		}
	}
	// startSignIn begins an attempt; a remote callback origin is refused.
	if _, body := h.Call(t, "account/startSignIn", `{"client":`+client+`,"callbackOrigin":"http://example.com:80","loginSource":"web"}`); !strings.Contains(body, `"ok":false`) {
		t.Fatalf("remote callback origin accepted: %s", body)
	}
	silence(t)
	status, body := h.Call(t, "account/startSignIn", `{"client":`+client+`,"callbackOrigin":"`+strings.TrimSuffix(h.Info.BaseURL, "/")+`","loginSource":"web"}`)
	if status != 200 || !strings.Contains(body, `"phase":"initializing"`) {
		t.Fatalf("startSignIn: %d %s", status, body)
	}
	// The snapshot of the new attempt reaches the open watch.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if frame := mux.Read(); strings.Contains(frame, `"attempt":{`) {
			break
		}
	}
	mux.Open("expiry", "account/watchExpiry", `{}`)
	h.Root.Emit(EventSessionExpired)
	for time.Now().Before(deadline) {
		frame := mux.Read()
		if strings.Contains(frame, `"streamId":"expiry"`) {
			if frame != `{"type":"item","streamId":"expiry","value":"session-expired"}` {
				t.Fatal(frame)
			}
			return
		}
		h.Root.Emit(EventSessionExpired)
	}
	t.Fatal("no expiry frame")
}
