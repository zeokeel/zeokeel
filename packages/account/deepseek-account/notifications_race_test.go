// Port of the remaining notifications.spec.ts cases: the notification grammar
// boundaries, the credential-change races, and the signed-out / error outcomes
// over the real Host HTTP path with the real credentials and authorization
// services. The fixture mirrors notifications.spec.ts: one mock Platform
// server, scriptable responses and per-request hooks.

package deepseekaccount

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

type raceRequest struct {
	method, url, token, locale, bundleID, platform, version, timezoneOffset, contentType, body string
}

type raceHarness struct {
	mu            sync.Mutex
	origin        string
	account       *DeepSeekAccount
	store         credentials.CredentialProvider
	root          cordis.Context
	requests      []raceRequest
	profileStatus int
	profileBiz    int
	profileData   string
	listStatus    int
	listBiz       int
	listData      string
	contentStatus int
	contentBiz    int
	contentData   string
	ackStatus     int
	ackBiz        int
	ackData       string
	beforeList    func()
	beforeContent func()
	beforeAck     func()
	beforeProfile func()
}

func newRaceHarness(t *testing.T) *raceHarness {
	t.Helper()
	h := &raceHarness{
		profileStatus: 200, listStatus: 200, contentStatus: 200, ackStatus: 200,
		profileData: `{"id":"test-user","email":"t***@example.invalid","id_profile":{"name":"Test","picture":null}}`,
		listData:    `{"next_poll_after":300,"notifications":[` + notificationJSON(order) + `,` + notificationJSON("second-order") + `]}`,
		contentData: notificationJSON(order),
		ackData:     `{"acked":true}`,
	}
	server := httptest.NewServer(http.HandlerFunc(h.handle))
	t.Cleanup(server.Close)
	h.origin = server.URL
	host := composeAccount(t, map[string]any{"platformOrigin": server.URL, "harnessOrigin": server.URL, "allowLoopbackHttp": true})
	h.root = host.Root
	h.account, _ = cordis.Get(host.Root, Key)
	h.store, _ = cordis.Get(host.Root, credentials.Key)
	return h
}

// notificationJSON is one complete wire notification.
func notificationJSON(id string) string {
	return `{"id":` + quoteJSON(id) + `,"created_at":"2026-10-21T08:00:00Z","display_until":null,` +
		`"title":"Product news","body":"New features are available.","actions":[]}`
}

func quoteJSON(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func (h *raceHarness) set(list, content string) {
	h.mu.Lock()
	h.listData, h.contentData = list, content
	h.mu.Unlock()
}

func (h *raceHarness) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	h.mu.Lock()
	h.requests = append(h.requests, raceRequest{
		method: r.Method, url: r.URL.RequestURI(), token: r.Header.Get(AccountTokenHeader),
		locale: r.Header.Get("x-client-locale"), bundleID: r.Header.Get("x-client-bundle-id"),
		platform: r.Header.Get("x-client-platform"), version: r.Header.Get("x-client-version"),
		timezoneOffset: r.Header.Get("x-client-timezone-offset"),
		contentType:    r.Header.Get("content-type"), body: string(body),
	})
	h.mu.Unlock()
	envelope := func(status, biz int, data string) {
		w.Header().Set("content-type", "application/json")
		if status != 200 {
			w.WriteHeader(status)
			if data == "" {
				return
			}
		}
		code := 0
		if status != 200 {
			code = 1
		}
		_, _ = io.WriteString(w, `{"code":`+itoa(code)+`,"data":{"biz_code":`+itoa(biz)+`,"biz_data":`+data+`}}`)
	}
	switch r.URL.Path {
	case pathCurrentUser:
		h.mu.Lock()
		hook, status, biz, data := h.beforeProfile, h.profileStatus, h.profileBiz, h.profileData
		h.mu.Unlock()
		if hook != nil {
			hook()
		}
		envelope(status, biz, data)
	case "/api/v0/users/notifications/list":
		h.mu.Lock()
		hook, status, biz, data := h.beforeList, h.listStatus, h.listBiz, h.listData
		h.mu.Unlock()
		if hook != nil {
			hook()
		}
		envelope(status, biz, data)
	case "/api/v0/users/notifications/content":
		h.mu.Lock()
		hook, status, biz, data := h.beforeContent, h.contentStatus, h.contentBiz, h.contentData
		h.mu.Unlock()
		if hook != nil {
			hook()
		}
		envelope(status, biz, data)
	case "/api/v0/users/notifications/events":
		h.mu.Lock()
		hook, status, biz, data := h.beforeAck, h.ackStatus, h.ackBiz, h.ackData
		h.mu.Unlock()
		if hook != nil {
			hook()
		}
		envelope(status, biz, data)
	default:
		w.WriteHeader(404)
	}
}

func itoa(value int) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func (h *raceHarness) grant(t *testing.T, token string) {
	t.Helper()
	if _, err := h.store.ModifyRecord(grantKey, func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		return &credentials.CredentialRecord{Kind: credentials.KindGrant,
			Payload: map[string]any{"version": 1, "issuer": h.origin, "token": token}}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func (h *raceHarness) received() []raceRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]raceRequest(nil), h.requests...)
}

func (h *raceHarness) urls() []string {
	var out []string
	for _, request := range h.received() {
		out = append(out, request.url)
	}
	return out
}

func TestRejectsAnInvalidNextPollAfterValue(t *testing.T) {
	silence(t)
	for name, value := range map[string]string{
		"missing":  ``,
		"null":     `null`,
		"zero":     `0`,
		"negative": `-1`,
		"string":   `"300"`,
		"too big":  `2147483.648`,
	} {
		h := newRaceHarness(t)
		h.grant(t, "test-account-token")
		field := `"next_poll_after":` + value + `,`
		if value == "" {
			field = ""
		}
		h.set(`{`+field+`"notifications":[]}`, h.contentData)
		if batch, err := h.account.GetNotifications(clientMetadata()); batch != nil || err == nil || err.Error() != "account: protocol" {
			t.Fatalf("%s: %+v %v", name, batch, err)
		}
	}
}

func TestPreservesTheServerPollingDelayInSeconds(t *testing.T) {
	for _, delay := range []string{"0.5", "300", "2147483.647"} {
		h := newRaceHarness(t)
		h.grant(t, "test-account-token")
		h.set(`{"next_poll_after":`+delay+`,"notifications":[]}`, h.contentData)
		batch, err := h.account.GetNotifications(clientMetadata())
		if err != nil || batch == nil {
			t.Fatalf("%s: %v", delay, err)
		}
		encoded, _ := json.Marshal(batch.NextPollAfterSeconds)
		if string(encoded) != delay {
			t.Fatalf("%s: %s", delay, encoded)
		}
	}
}

func TestSendsClientIdentityHeadersWithoutAProfilePreflight(t *testing.T) {
	h := newRaceHarness(t)
	h.grant(t, "test-account-token")
	client := AccountClientMetadata{Version: "3.0.0", Locale: "zh-TW", TimezoneOffsetSeconds: -18_000}
	if _, err := h.account.GetNotifications(client); err != nil {
		t.Fatal(err)
	}
	if _, err := h.account.ReportNotificationEvent(order, "displayed", client); err != nil {
		t.Fatal(err)
	}
	var got [][]string
	for _, request := range h.received() {
		got = append(got, []string{request.url, request.bundleID, request.platform, request.version, request.locale, request.timezoneOffset})
	}
	want := [][]string{
		{"/api/v0/users/notifications/list", "", "web", "3.0.0", "zh_CN", "-18000"},
		{"/api/v0/users/notifications/events", "", "web", "3.0.0", "zh_CN", "-18000"},
	}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for index := range want {
		if strings.Join(got[index], "\x00") != strings.Join(want[index], "\x00") {
			t.Fatalf("%v", got)
		}
	}
}

func TestDoesNotQueryTheIdentityAcrossRepeatedNotificationReads(t *testing.T) {
	h := newRaceHarness(t)
	h.grant(t, "test-account-token")
	for range 2 {
		if _, err := h.account.GetNotifications(clientMetadata("en")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.account.ReportNotificationEvent(order, "displayed", clientMetadata("en")); err != nil {
		t.Fatal(err)
	}
	for _, url := range h.urls() {
		if url == pathCurrentUser {
			t.Fatal("a notification request queried the account identity")
		}
	}
}

func TestDoesNotReuseACachedIdentityFromAnotherGrant(t *testing.T) {
	h := newRaceHarness(t)
	h.grant(t, "test-account-token")
	profile, err := h.account.GetProfile(clientMetadata())
	if err != nil || profile == nil || profile.Status != OutcomeReady {
		t.Fatalf("%+v %v", profile, err)
	}
	h.grant(t, "rotated-token")
	if _, err := h.account.GetNotifications(clientMetadata("en")); err != nil {
		t.Fatal(err)
	}
	var identity [][]string
	for _, request := range h.received() {
		identity = append(identity, []string{request.url, request.token})
	}
	want := [][]string{{pathCurrentUser, "test-account-token"}, {"/api/v0/users/notifications/list", "rotated-token"}}
	if len(identity) != len(want) {
		t.Fatalf("%v", identity)
	}
	for index := range want {
		if strings.Join(identity[index], "\x00") != strings.Join(want[index], "\x00") {
			t.Fatalf("%v", identity)
		}
	}
}

func TestLeavesTheProfileIdentityUnknownWhenOnlyNotificationsWereQueried(t *testing.T) {
	h := newRaceHarness(t)
	h.grant(t, "test-account-token")
	if _, err := h.account.GetNotifications(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	session, err := h.account.GetPlatformSession()
	if err != nil || session == nil || session.UserID != nil || session.Token != "test-account-token" {
		t.Fatalf("%+v %v", session, err)
	}
	if urls := h.urls(); len(urls) != 1 || urls[0] != "/api/v0/users/notifications/list" {
		t.Fatalf("%v", urls)
	}
}

func TestAcceptsANotificationWithoutABusinessClassification(t *testing.T) {
	for _, operation := range []string{"list", "content"} {
		h := newRaceHarness(t)
		h.grant(t, "test-account-token")
		h.set(`{"next_poll_after":300,"notifications":[`+notificationJSON(order)+`]}`, notificationJSON(order))
		var encoded []byte
		if operation == "list" {
			batch, err := h.account.GetNotifications(clientMetadata())
			if err != nil || batch == nil || len(batch.Notifications) != 1 {
				t.Fatalf("%s: %+v %v", operation, batch, err)
			}
			encoded, _ = json.Marshal(batch.Notifications[0])
		} else {
			content, err := h.account.GetNotificationContent(order, clientMetadata())
			if err != nil || content == nil {
				t.Fatalf("%s: %+v %v", operation, content, err)
			}
			encoded, _ = json.Marshal(content)
		}
		if strings.Contains(string(encoded), `"type"`) {
			t.Fatalf("%s: %s", operation, encoded)
		}
	}
}

func TestReturnsAnEmptyBatchWhenEveryNotificationIsUnsupported(t *testing.T) {
	logged := silence(t)
	h := newRaceHarness(t)
	h.grant(t, "test-account-token")
	h.set(`{"next_poll_after":300,"notifications":[{"id":"order-notice","created_at":"2026-10-21T08:00:00Z",`+
		`"display_until":null,"title":"Product news","body":"New features are available.",`+
		`"actions":[{"label":"Open","style":"primary","target":{"type":"future"}}]}]}`, h.contentData)
	batch, err := h.account.GetNotifications(clientMetadata())
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(batch)
	if string(encoded) != `{"nextPollAfterSeconds":300,"notifications":[]}` {
		t.Fatalf("%s", encoded)
	}
	if len(*logged) != 1 {
		t.Fatalf("logged %v", *logged)
	}
}

func TestReportsEachNotificationEventWithTheGrantLocaleAndJSONBody(t *testing.T) {
	for _, event := range []string{"displayed", "cta_clicked", "dismissed"} {
		h := newRaceHarness(t)
		h.grant(t, "test-account-token")
		acked, err := h.account.ReportNotificationEvent(order, event, clientMetadata("zh-CN"))
		if err != nil || !acked {
			t.Fatalf("%s: %v %v", event, acked, err)
		}
		requests := h.received()
		if len(requests) != 1 {
			t.Fatalf("%s: %v", event, requests)
		}
		got := requests[0]
		want := raceRequest{method: "POST", url: "/api/v0/users/notifications/events", token: "test-account-token",
			locale: "zh_CN", bundleID: "", platform: "web", version: "1.2.3", timezoneOffset: "28800",
			contentType: "application/json", body: `{"notification_id":` + quoteJSON(order) + `,"type":` + quoteJSON(event) + `}`}
		if got != want {
			t.Fatalf("%s: %+v", event, got)
		}
	}
}

func TestExpiresTheRejectedGrantOnNotificationReads(t *testing.T) {
	cases := []struct {
		name   string
		run    func(*raceHarness) (any, error)
		expect any
	}{
		{"the unnotified read", func(h *raceHarness) (any, error) {
			h.mu.Lock()
			h.listStatus = 401
			h.listData = ``
			h.mu.Unlock()
			batch, err := h.account.GetNotifications(clientMetadata("en"))
			if batch == nil {
				return nil, err
			}
			return batch, err
		}, nil},
		{"the acknowledgement", func(h *raceHarness) (any, error) {
			h.mu.Lock()
			h.ackStatus = 401
			h.ackData = ``
			h.mu.Unlock()
			return h.account.ReportNotificationEvent(order, "displayed", clientMetadata("en"))
		}, false},
	}
	for _, tc := range cases {
		silence(t)
		h := newRaceHarness(t)
		h.grant(t, "test-account-token")
		var expired int
		if _, err := h.root.On(EventSessionExpired, func([]cordis.Value) cordis.EventResult {
			expired++
			return cordis.Continue()
		}); err != nil {
			t.Fatal(err)
		}
		outcome, err := tc.run(h)
		if err != nil || outcome != tc.expect {
			t.Fatalf("%s: %v %v", tc.name, outcome, err)
		}
		if state := mustState(t, h.account); state.Status != StatusSignedOut {
			t.Fatalf("%s: %+v", tc.name, state)
		}
		if expired != 1 {
			t.Fatalf("%s: published %d", tc.name, expired)
		}
	}
}

func TestIgnoresARejectionWhoseCredentialReplacementOverlapsTheResponse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		run    func(*raceHarness) (any, error)
		expect any
	}{
		{"read", func(h *raceHarness) (any, error) {
			batch, err := h.account.GetNotifications(clientMetadata("en"))
			if batch == nil {
				return nil, err
			}
			return batch, err
		}, nil},
		{"acknowledgement", func(h *raceHarness) (any, error) {
			return h.account.ReportNotificationEvent(order, "displayed", clientMetadata("en"))
		}, false},
	} {
		silence(t)
		h := newRaceHarness(t)
		h.grant(t, "test-account-token")
		if _, err := h.account.GetProfile(clientMetadata()); err != nil {
			t.Fatal(err)
		}
		var expired int
		if _, err := h.root.On(EventSessionExpired, func([]cordis.Value) cordis.EventResult {
			expired++
			return cordis.Continue()
		}); err != nil {
			t.Fatal(err)
		}
		// A credential change can arrive while a rejected response is being
		// released.
		replace := func() { h.grant(t, "replacement-token") }
		h.mu.Lock()
		h.listStatus, h.listData = 401, ``
		h.ackStatus, h.ackData = 401, ``
		h.beforeList, h.beforeAck = replace, replace
		h.mu.Unlock()
		outcome, err := tc.run(h)
		if err != nil || outcome != tc.expect {
			t.Fatalf("%s: %v %v", tc.name, outcome, err)
		}
		if expired != 0 {
			t.Fatalf("%s: expired the replaced grant", tc.name)
		}
		record, err := h.store.ReadRecord(grantKey)
		if err != nil || record == nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if parsed, ok := parseGrant(record.Payload); !ok || parsed.Token != "replacement-token" {
			t.Fatalf("%s: %+v", tc.name, record.Payload)
		}
		if state := mustState(t, h.account); state.Status != StatusCredentialStored {
			t.Fatalf("%s: %+v", tc.name, state)
		}
	}
}

func TestRetainsTheGrantWhenAnAcknowledgementReturnsHTTP500(t *testing.T) {
	silence(t)
	h := newRaceHarness(t)
	h.grant(t, "test-account-token")
	h.mu.Lock()
	h.ackStatus, h.ackData = 500, ``
	h.mu.Unlock()
	if acked, err := h.account.ReportNotificationEvent(order, "displayed", clientMetadata("en")); acked || err == nil || err.Error() != "account: network" {
		t.Fatalf("%v %v", acked, err)
	}
	if state := mustState(t, h.account); state.Status != StatusCredentialStored {
		t.Fatalf("%+v", state)
	}
}

func TestRejectsTheNotificationNotFoundEnvelopeAsABusinessFailure(t *testing.T) {
	silence(t)
	h := newRaceHarness(t)
	h.grant(t, "test-account-token")
	h.mu.Lock()
	h.ackBiz = 1
	h.mu.Unlock()
	if acked, err := h.account.ReportNotificationEvent(order, "displayed", clientMetadata("en")); acked || err == nil || err.Error() != "account: protocol" {
		t.Fatalf("%v %v", acked, err)
	}
	requests := h.received()
	if len(requests) != 1 || requests[0].method != "POST" || requests[0].url != "/api/v0/users/notifications/events" ||
		requests[0].locale != "en_US" || requests[0].body != `{"notification_id":`+quoteJSON(order)+`,"type":"displayed"}` {
		t.Fatalf("%+v", requests)
	}
}

func TestAcceptsAnUnacknowledgedResponseWithoutARetryableFailure(t *testing.T) {
	h := newRaceHarness(t)
	h.grant(t, "test-account-token")
	h.mu.Lock()
	h.ackData = `{"acked":false}`
	h.mu.Unlock()
	if acked, err := h.account.ReportNotificationEvent(order, "dismissed", clientMetadata()); err != nil || !acked {
		t.Fatalf("%v %v", acked, err)
	}
	if urls := h.urls(); len(urls) != 1 || urls[0] != "/api/v0/users/notifications/events" {
		t.Fatalf("%v", urls)
	}
	if state := mustState(t, h.account); state.Status != StatusCredentialStored {
		t.Fatalf("%+v", state)
	}
}

func TestDiscardsAListResponseInvalidatedByACredentialChange(t *testing.T) {
	h := newRaceHarness(t)
	h.grant(t, "test-account-token")
	h.mu.Lock()
	h.beforeList = func() { h.grant(t, "rotated-token") }
	h.mu.Unlock()
	if batch, err := h.account.GetNotifications(clientMetadata()); batch != nil || err != nil {
		t.Fatalf("%+v %v", batch, err)
	}
	var got [][]string
	for _, request := range h.received() {
		got = append(got, []string{request.url, request.token})
	}
	if len(got) != 1 || strings.Join(got[0], "\x00") != strings.Join([]string{"/api/v0/users/notifications/list", "test-account-token"}, "\x00") {
		t.Fatalf("%v", got)
	}
}

func TestDiscardsContentInvalidatedByACredentialChange(t *testing.T) {
	h := newRaceHarness(t)
	h.grant(t, "test-account-token")
	h.mu.Lock()
	h.beforeContent = func() { h.grant(t, "replacement-token") }
	h.mu.Unlock()
	if content, err := h.account.GetNotificationContent(order, clientMetadata()); content != nil || err != nil {
		t.Fatalf("%+v %v", content, err)
	}
	record, err := h.store.ReadRecord(grantKey)
	if err != nil || record == nil {
		t.Fatal(err)
	}
	if parsed, ok := parseGrant(record.Payload); !ok || parsed.Token != "replacement-token" {
		t.Fatalf("%+v", record.Payload)
	}
}

func TestDiscardsASuccessfulResponseWhoseCredentialChangedDuringTheResponse(t *testing.T) {
	for _, operation := range []string{"list", "content", "display"} {
		h := newRaceHarness(t)
		h.grant(t, "test-account-token")
		if _, err := h.account.GetProfile(clientMetadata()); err != nil {
			t.Fatal(err)
		}
		replace := func() { h.grant(t, "replacement-token") }
		h.mu.Lock()
		h.beforeList, h.beforeContent, h.beforeAck = replace, replace, replace
		h.mu.Unlock()
		switch operation {
		case "list":
			if batch, err := h.account.GetNotifications(clientMetadata()); batch != nil || err != nil {
				t.Fatalf("%s: %+v %v", operation, batch, err)
			}
		case "content":
			if content, err := h.account.GetNotificationContent(order, clientMetadata()); content != nil || err != nil {
				t.Fatalf("%s: %+v %v", operation, content, err)
			}
		default:
			if acked, err := h.account.ReportNotificationEvent(order, "displayed", clientMetadata()); acked || err != nil {
				t.Fatalf("%s: %v %v", operation, acked, err)
			}
		}
		record, err := h.store.ReadRecord(grantKey)
		if err != nil || record == nil {
			t.Fatalf("%s: %v", operation, err)
		}
		if parsed, ok := parseGrant(record.Payload); !ok || parsed.Token != "replacement-token" {
			t.Fatalf("%s: %+v", operation, record.Payload)
		}
	}
}

func TestQueriesNotificationsAndReportsEventsWhileProfileDataIsUnavailable(t *testing.T) {
	h := newRaceHarness(t)
	h.grant(t, "test-account-token")
	h.mu.Lock()
	h.profileStatus, h.profileBiz, h.profileData = 503, 17, ``
	h.mu.Unlock()
	batch, err := h.account.GetNotifications(clientMetadata())
	if err != nil || batch == nil || len(batch.Notifications) != 2 {
		t.Fatalf("%+v %v", batch, err)
	}
	if content, err := h.account.GetNotificationContent(order, clientMetadata()); err != nil || content == nil || content.ID != order {
		t.Fatalf("%+v %v", content, err)
	}
	if acked, err := h.account.ReportNotificationEvent(order, "displayed", clientMetadata()); err != nil || !acked {
		t.Fatalf("%v %v", acked, err)
	}
	want := []string{"/api/v0/users/notifications/list", "/api/v0/users/notifications/content?id=" + order, "/api/v0/users/notifications/events"}
	got := h.urls()
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("%v", got)
		}
	}
}

func TestReusesACachedIdentityForTheSameCredentialAfterAFailedQuery(t *testing.T) {
	h := newRaceHarness(t)
	h.grant(t, "test-account-token")
	profile, err := h.account.GetProfile(clientMetadata())
	if err != nil || profile == nil || profile.Status != OutcomeReady {
		t.Fatalf("%+v %v", profile, err)
	}
	h.mu.Lock()
	h.profileStatus, h.profileData = 503, ``
	h.mu.Unlock()
	if acked, err := h.account.ReportNotificationEvent(order, "displayed", clientMetadata("en")); err != nil || !acked {
		t.Fatalf("%v %v", acked, err)
	}
}

func TestQueriesNotificationsIndependentlyOfAProfileWithoutAUserID(t *testing.T) {
	h := newRaceHarness(t)
	h.grant(t, "test-account-token")
	h.mu.Lock()
	h.profileData = `{"id":null,"email":"t***@example.invalid","id_profile":{"name":"Test","picture":null}}`
	h.mu.Unlock()
	profile, err := h.account.GetProfile(clientMetadata())
	if err != nil || profile == nil || profile.Status != OutcomeReady {
		t.Fatalf("%+v %v", profile, err)
	}
	h.mu.Lock()
	h.profileStatus, h.profileData = 503, ``
	h.mu.Unlock()
	if acked, err := h.account.ReportNotificationEvent(order, "displayed", clientMetadata()); err != nil || !acked {
		t.Fatalf("%v %v", acked, err)
	}
	if urls := h.urls(); urls[len(urls)-1] != "/api/v0/users/notifications/events" {
		t.Fatalf("%v", urls)
	}
}

func TestReadsLocalizedContentOfAConsumedNotificationWithoutListingIt(t *testing.T) {
	h := newRaceHarness(t)
	h.grant(t, "test-account-token")
	h.mu.Lock()
	h.listData = `{"next_poll_after":300,"notifications":[]}`
	h.contentData = `{"id":` + quoteJSON(order) + `,"created_at":"2026-10-21T08:00:00Z","display_until":null,` +
		`"title":"产品公告","body":"新功能已上线","actions":[{"label":"知道了","style":"secondary","target":{"type":"dismiss"}}]}`
	h.mu.Unlock()
	content, err := h.account.GetNotificationContent(order, clientMetadata("zh"))
	if err != nil || content == nil {
		t.Fatalf("%+v %v", content, err)
	}
	encoded, _ := json.Marshal(content)
	if !strings.Contains(string(encoded), `"title":"产品公告"`) || !strings.Contains(string(encoded), `"label":"知道了"`) {
		t.Fatalf("%s", encoded)
	}
	requests := h.received()
	if len(requests) != 1 || requests[0].url != "/api/v0/users/notifications/content?id="+order {
		t.Fatalf("%+v", requests)
	}
	if requests[0].method != "GET" || requests[0].token != "test-account-token" || requests[0].locale != "zh_CN" {
		t.Fatalf("%+v", requests[0])
	}
}

func TestRejectsAMismatchedOrMalformedContentResponse(t *testing.T) {
	silence(t)
	for name, payload := range map[string]string{
		"a mismatched ID":   notificationJSON("second-order"),
		"malformed content": `{"title":"private-content"}`,
	} {
		h := newRaceHarness(t)
		h.grant(t, "test-account-token")
		h.mu.Lock()
		h.contentData = payload
		h.mu.Unlock()
		if content, err := h.account.GetNotificationContent(order, clientMetadata()); content != nil || err == nil || err.Error() != "account: protocol" {
			t.Fatalf("%s: %+v %v", name, content, err)
		}
		if state := mustState(t, h.account); state.Status != StatusCredentialStored {
			t.Fatalf("%s: %+v", name, state)
		}
	}
}

func TestHandlesContentHTTPFailuresWithoutDiscardingAUsableGrant(t *testing.T) {
	for _, status := range []int{401, 500} {
		silence(t)
		h := newRaceHarness(t)
		h.grant(t, "test-account-token")
		h.mu.Lock()
		h.contentStatus, h.contentData = status, ``
		h.mu.Unlock()
		content, err := h.account.GetNotificationContent(order, clientMetadata())
		if status == 401 {
			if content != nil || err != nil {
				t.Fatalf("%d: %+v %v", status, content, err)
			}
			if state := mustState(t, h.account); state.Status != StatusSignedOut {
				t.Fatalf("%d: %+v", status, state)
			}
			continue
		}
		if content != nil || err == nil || err.Error() != "account: network" {
			t.Fatalf("%d: %+v %v", status, content, err)
		}
		if state := mustState(t, h.account); state.Status != StatusCredentialStored {
			t.Fatalf("%d: %+v", status, state)
		}
	}
}
