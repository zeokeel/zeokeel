// Port of DSH packages/account/deepseek-account/tests/notifications.spec.ts
// (selected cases).

package deepseekaccount

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

const order = "order-notice"

type notificationRequest struct {
	method, url, token, locale, body string
}

type notificationHarness struct {
	mu            sync.Mutex
	list          any
	content       any
	ackBizCode    int
	ackStatus     int
	requests      []notificationRequest
	account       *DeepSeekAccount
	store         credentials.CredentialProvider
	origin        string
	listBizCode   int
	listErrorCode int
}

func wire(id string, overrides ...map[string]any) map[string]any {
	value := map[string]any{"id": id, "created_at": "2026-10-21T08:00:00Z", "display_until": nil,
		"title": "Product news", "body": "New features are available.", "actions": []any{}}
	for _, o := range overrides {
		for k, v := range o {
			if v == nil && k == "body" {
				delete(value, k)
				continue
			}
			value[k] = v
		}
	}
	return value
}

func newNotificationHarness(t *testing.T) *notificationHarness {
	t.Helper()
	h := &notificationHarness{ackStatus: 200, list: []any{wire(order), wire("second-order")}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		h.requests = append(h.requests, notificationRequest{r.Method, r.URL.RequestURI(), r.Header.Get(AccountTokenHeader), r.Header.Get("x-client-locale"), string(body)})
		list, content, ackBiz, ackStatus, listCode := h.list, h.content, h.ackBizCode, h.ackStatus, h.listErrorCode
		h.mu.Unlock()
		reply := func(biz int, data any) {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"biz_code": biz, "biz_data": data}})
		}
		switch r.URL.Path {
		case "/api/v0/users/notifications/list":
			if listCode != 0 {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": listCode, "data": nil})
				return
			}
			reply(0, map[string]any{"next_poll_after": 300, "notifications": list})
		case "/api/v0/users/notifications/content":
			reply(0, content)
		case "/api/v0/users/notifications/events":
			if ackStatus != 200 {
				w.WriteHeader(ackStatus)
				return
			}
			reply(ackBiz, map[string]any{"acked": true})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(server.Close)
	h.origin = server.URL
	host := composeAccount(t, map[string]any{"platformOrigin": server.URL, "harnessOrigin": server.URL, "allowLoopbackHttp": true})
	h.account, _ = cordis.Get(host.Root, Key)
	h.store, _ = cordis.Get(host.Root, credentials.Key)
	return h
}

func (h *notificationHarness) grant(t *testing.T, token string) {
	t.Helper()
	if _, err := h.store.ModifyRecord(grantKey, func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		return &credentials.CredentialRecord{Kind: credentials.KindGrant, Payload: map[string]any{"version": 1, "issuer": h.origin, "token": token}}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestReadsNotificationsInServerOrder(t *testing.T) {
	h := newNotificationHarness(t)
	h.grant(t, "test-account-token")
	result, err := h.account.GetNotifications(clientMetadata("zh-CN"))
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(result)
	want := `{"nextPollAfterSeconds":300,"notifications":[` +
		`{"id":"order-notice","createdAt":"2026-10-21T08:00:00Z","displayUntil":null,"title":"Product news","body":"New features are available.","actions":[]},` +
		`{"id":"second-order","createdAt":"2026-10-21T08:00:00Z","displayUntil":null,"title":"Product news","body":"New features are available.","actions":[]}]}`
	if string(encoded) != want {
		t.Fatalf("%s", encoded)
	}
	if got := h.requests; len(got) != 1 || got[0] != (notificationRequest{"GET", "/api/v0/users/notifications/list", "test-account-token", "zh_CN", ""}) {
		t.Fatalf("requests %+v", got)
	}
}

func TestPreservesStringNotificationIDs(t *testing.T) {
	for _, id := range []string{"notice", "123", "", "产品公告/one?lang=zh&part=2#latest%"} {
		h := newNotificationHarness(t)
		h.grant(t, "test-account-token")
		h.list = []any{wire(id)}
		h.content = wire(id)
		batch, err := h.account.GetNotifications(clientMetadata())
		if err != nil || len(batch.Notifications) != 1 || batch.Notifications[0].ID != id {
			t.Fatalf("%q list: %+v %v", id, batch, err)
		}
		content, err := h.account.GetNotificationContent(id, clientMetadata())
		if err != nil || content == nil || content.ID != id {
			t.Fatalf("%q content: %+v %v", id, content, err)
		}
		if acked, err := h.account.ReportNotificationEvent(id, "dismissed", clientMetadata()); err != nil || !acked {
			t.Fatalf("%q event: %v %v", id, acked, err)
		}
		contentURL, _ := url.Parse("https://fixture.invalid" + h.requests[1].url)
		if contentURL.Path != "/api/v0/users/notifications/content" || !reflect.DeepEqual(contentURL.Query()["id"], []string{id}) || len(contentURL.Query()) != 1 {
			t.Fatalf("%q content url %s", id, h.requests[1].url)
		}
		body, _ := json.Marshal(map[string]string{"notification_id": id, "type": "dismissed"})
		if last := h.requests[len(h.requests)-1]; last.url != "/api/v0/users/notifications/events" || last.body != string(body) {
			t.Fatalf("%q event request %+v", id, last)
		}
	}
}

func TestKeepsActionTargetsAndBusinessData(t *testing.T) {
	h := newNotificationHarness(t)
	h.grant(t, "test-account-token")
	actions := []any{
		map[string]any{"label": "View balance", "style": "primary", "target": map[string]any{"type": "app_route", "name": "account"}},
		map[string]any{"label": "Got it", "style": "secondary", "target": map[string]any{"type": "dismiss"}},
	}
	h.list = []any{wire(order, map[string]any{"display_until": "2026-10-28T08:00:00Z", "actions": actions,
		"data": map[string]any{"order_id": "business-order", "expires_at": "2026-11-21T08:00:00Z", "amount": "5.00"}})}
	batch, err := h.account.GetNotifications(clientMetadata())
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(batch.Notifications[0])
	if want := `{"id":"order-notice","createdAt":"2026-10-21T08:00:00Z","displayUntil":"2026-10-28T08:00:00Z","title":"Product news","body":"New features are available.","actions":[{"label":"View balance","style":"primary","target":{"type":"app_route","name":"account"}},{"label":"Got it","style":"secondary","target":{"type":"dismiss"}}],"data":{"amount":"5.00","expires_at":"2026-11-21T08:00:00Z","order_id":"business-order"}}`; string(encoded) != want {
		t.Fatalf("%s", encoded)
	}
}

func TestSkipsMalformedNotifications(t *testing.T) {
	for name, entry := range map[string]map[string]any{
		"a non-string title":          wire(order, map[string]any{"title": 42}),
		"a non-string ID":             wire(order, map[string]any{"id": 42}),
		"an invalid display deadline": wire(order, map[string]any{"display_until": ""}),
		"an invalid creation time":    wire(order, map[string]any{"created_at": "yesterday"}),
		"a missing body":              wire(order, map[string]any{"body": nil}),
		"a non-array actions field":   wire(order, map[string]any{"actions": "x"}),
		"an unsupported action style": wire(order, map[string]any{"actions": []any{map[string]any{"label": "Open", "style": "danger", "target": map[string]any{"type": "dismiss"}}}}),
		"an unsupported route":        wire(order, map[string]any{"actions": []any{map[string]any{"label": "Open", "style": "primary", "target": map[string]any{"type": "app_route", "name": "other"}}}}),
		"an unsupported target":       wire(order, map[string]any{"actions": []any{map[string]any{"label": "Open", "style": "primary", "target": map[string]any{"type": "url", "url": "https://example.invalid"}}}}),
	} {
		logged := silence(t)
		h := newNotificationHarness(t)
		h.grant(t, "test-account-token")
		h.list = []any{wire("before"), entry, wire("after")}
		batch, err := h.account.GetNotifications(clientMetadata())
		if err != nil || len(batch.Notifications) != 2 || batch.Notifications[0].ID != "before" || batch.Notifications[1].ID != "after" || batch.NextPollAfterSeconds != 300 {
			t.Fatalf("%s: %+v %v", name, batch, err)
		}
		if len(*logged) != 1 || !strings.HasPrefix((*logged)[0], `[deepseek-account] skipping unsupported notification {"index":1,`) {
			t.Fatalf("%s: logged %v", name, *logged)
		}
	}
}

func TestRejectsNotificationPayloadThatIsNotAList(t *testing.T) {
	silence(t)
	h := newNotificationHarness(t)
	h.grant(t, "test-account-token")
	h.list = map[string]any{}
	if _, err := h.account.GetNotifications(clientMetadata()); err == nil || err.Error() != "account: protocol" {
		t.Fatalf("%v", err)
	}
}

func TestAcknowledgementFailures(t *testing.T) {
	silence(t)
	for _, tc := range []struct {
		biz, status int
		message     string
	}{{1, 200, "account: protocol"}, {0, 500, "account: network"}} {
		h := newNotificationHarness(t)
		h.grant(t, "test-account-token")
		h.ackBizCode, h.ackStatus = tc.biz, tc.status
		if _, err := h.account.ReportNotificationEvent(order, "displayed", clientMetadata("en")); err == nil || err.Error() != tc.message {
			t.Fatalf("%v", err)
		}
		if state := mustState(t, h.account); state.Status != StatusCredentialStored {
			t.Fatal("grant removed")
		}
	}
}

func TestReturnsSignedOutOutcomesWithoutRequests(t *testing.T) {
	h := newNotificationHarness(t)
	batch, err1 := h.account.GetNotifications(clientMetadata())
	content, err2 := h.account.GetNotificationContent(order, clientMetadata())
	acked, err3 := h.account.ReportNotificationEvent(order, "displayed", clientMetadata())
	if batch != nil || content != nil || acked || err1 != nil || err2 != nil || err3 != nil || len(h.requests) != 0 {
		t.Fatal("signed-out notification request")
	}
}

func TestExpiresGrantRejectedByNotifications(t *testing.T) {
	silence(t)
	h := newNotificationHarness(t)
	h.grant(t, "test-account-token")
	h.listErrorCode = 40003
	if batch, err := h.account.GetNotifications(clientMetadata()); batch != nil || err != nil {
		t.Fatalf("%+v %v", batch, err)
	}
	if state := mustState(t, h.account); state.Status != StatusSignedOut {
		t.Fatal("rejected grant kept")
	}
}
