// Port of the sign-in (login flow) cases of DSH
// packages/account/deepseek-account/tests/account.spec.ts that the shared
// fixture in account_test.go can drive: the total sign-in deadline, the
// delayed exchange, the captured client identity, and the callback/storage
// error paths.

package deepseekaccount

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

func TestExpiresTheAttemptAtTheTotalSignInDeadline(t *testing.T) {
	f := newFixture(t, fixtureOptions{attemptTimeoutMs: 60})
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	state := f.wait(PhaseExpired)
	if state.Status != StatusSignedOut {
		t.Fatalf("status %q", state.Status)
	}
	if state.Attempt == nil || state.Attempt.ErrorCode != ErrorExpired {
		t.Fatalf("attempt %+v", state.Attempt)
	}
	if state.Attempt.AuthorizeURL != "" {
		t.Fatalf("authorize url kept: %q", state.Attempt.AuthorizeURL)
	}
	if f.count() != 0 {
		t.Fatalf("exchanged %d times after the deadline", f.count())
	}
	select {
	case <-f.platform.cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("no remote cancellation after the deadline")
	}
	f.platform.mu.Lock()
	cancellations := append([]map[string]string{}, f.platform.cancellations...)
	f.platform.mu.Unlock()
	if len(cancellations) != 1 {
		t.Fatalf("cancellations %v", cancellations)
	}
	if cancellations[0]["authorize_id"] != "test" {
		t.Fatalf("cancellation %v", cancellations[0])
	}
}

func TestDoesNotStoreAnExchangeResultReceivedAfterTheDeadline(t *testing.T) {
	f := newFixture(t, fixtureOptions{attemptTimeoutMs: 150})
	f.platform.hold = true
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if response, err := noRedirect.Get(f.callback()); err == nil {
			response.Body.Close()
		}
	}()
	<-f.platform.exchanged
	state := f.wait(PhaseExpired)
	if state.Status != StatusSignedOut {
		t.Fatalf("status %q", state.Status)
	}
	f.platform.releaseAll()
	<-done
	if session, err := f.account.GetPlatformSession(); err != nil || session != nil {
		t.Fatalf("session after the deadline: %+v %v", session, err)
	}
	if mustState(t, f.account).Status != StatusSignedOut {
		t.Fatal("a late exchange was stored")
	}
}

func TestKeepsTheAttemptOnTheIdentityCapturedByItsInitiatingCall(t *testing.T) {
	f := newFixture(t)
	zh := AccountClientMetadata{Version: "1.0.0", Locale: "zh-CN", TimezoneOffsetSeconds: 28_800}
	en := AccountClientMetadata{Version: "9.9.9", Locale: "en-US", TimezoneOffsetSeconds: -18_000}
	if _, err := f.account.StartSignIn(zh, f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	waiting := f.wait(PhaseWaitingBrowser)
	// A joining call supplies other metadata; the attempt keeps the identity it captured.
	joined, err := f.account.StartSignIn(en, f.callbackOrigin, "desktop")
	if err != nil || joined.Attempt == nil || joined.Attempt.ID != waiting.Attempt.ID {
		t.Fatalf("joined %+v %v", joined.Attempt, err)
	}
	if _, err := f.account.CancelSignIn(waiting.Attempt.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-f.platform.cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("no remote cancellation")
	}
	if _, err := f.account.StartSignIn(en, f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	if response := get(t, f.callback()); response.StatusCode != 302 {
		t.Fatalf("callback status %d", response.StatusCode)
	}
	f.wait(PhaseSucceeded)
	type header struct{ path, bundleID, platform, version, locale, timezoneOffset string }
	f.platform.mu.Lock()
	got := make([]header, 0, len(f.platform.receivedHeaders))
	for _, h := range f.platform.receivedHeaders {
		got = append(got, header{h.path, h.bundleID, h.clientPlatform, h.version, h.locale, h.timezoneOffset})
	}
	f.platform.mu.Unlock()
	want := []header{
		{"/auth-api/v0/dsh/auth_init", "", "web", "1.0.0", "zh_CN", "28800"},
		{"/auth-api/v0/dsh/auth_cancel", "", "web", "1.0.0", "zh_CN", "28800"},
		{"/auth-api/v0/dsh/auth_init", "", "web", "9.9.9", "en_US", "-18000"},
		{"/auth-api/v0/dsh/auth_exchange", "", "web", "9.9.9", "en_US", "-18000"},
	}
	if len(got) != len(want) {
		t.Fatalf("requests %+v", got)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("request %d = %+v, want %+v (all %+v)", index, got[index], want[index], got)
		}
	}
}

func TestRejectsADeviceRecordOfTheWrongKindBeforeExchanging(t *testing.T) {
	f := newFixture(t)
	if _, err := f.store().ModifyRecord(deviceKey, func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		return &credentials.CredentialRecord{Kind: credentials.KindAPIKey, Key: "wrong"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	if response := get(t, f.callback()); response.StatusCode != 204 {
		t.Fatalf("callback status %d", response.StatusCode)
	}
	state := f.wait(PhaseFailed)
	if state.Attempt == nil || state.Attempt.ErrorCode != ErrorStorage {
		t.Fatalf("attempt %+v", state.Attempt)
	}
	if f.count() != 0 {
		t.Fatalf("exchanged %d times with a wrong device record", f.count())
	}
}

func TestRejectsCallbacksWithMissingStateAndCallbacksDuringExchange(t *testing.T) {
	f := newFixture(t)
	f.platform.hold = true
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "web"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	f.platform.mu.Lock()
	redirectURI := f.platform.init["redirect_uri"]
	f.platform.mu.Unlock()
	if response := get(t, redirectURI+"?code=test"); response.StatusCode != 400 {
		t.Fatalf("callback without state: %d", response.StatusCode)
	}
	done := make(chan *int, 1)
	go func() {
		status := get(t, f.callback()).StatusCode
		done <- &status
	}()
	<-f.platform.exchanged
	if response := get(t, f.callback()); response.StatusCode != 410 {
		t.Fatalf("second callback: %d", response.StatusCode)
	}
	f.platform.releaseAll()
	if status := <-done; status == nil || *status != 302 {
		t.Fatalf("first callback: %v", status)
	}
	if mustState(t, f.account).Status != StatusCredentialStored {
		t.Fatal("grant not stored")
	}
}

func TestUsesTheInitializationPayloadIDForCancellation(t *testing.T) {
	f := newFixture(t)
	f.platform.mu.Lock()
	f.platform.initOverride = map[string]any{
		"authorize_id": "payload-id", "authorize_url": f.origin + "/dsh/authorize?opaque=value",
	}
	f.platform.mu.Unlock()
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	state := f.wait(PhaseWaitingBrowser)
	if _, err := f.account.CancelSignIn(state.Attempt.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-f.platform.cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("no remote cancellation")
	}
	f.platform.mu.Lock()
	cancellations := append([]map[string]string{}, f.platform.cancellations...)
	f.platform.mu.Unlock()
	if len(cancellations) != 1 || cancellations[0]["authorize_id"] != "payload-id" {
		t.Fatalf("cancellations %v", cancellations)
	}
}

func TestRejectsAnInvalidInitializationAuthorizeID(t *testing.T) {
	for name, value := range map[string]any{"empty": "", "number": 123, "null": nil} {
		f := newFixture(t)
		f.platform.mu.Lock()
		f.platform.initOverride = map[string]any{"authorize_id": value}
		f.platform.mu.Unlock()
		if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
			t.Fatal(err)
		}
		state := f.wait(PhaseFailed)
		if state.Status != StatusSignedOut || state.Attempt == nil || state.Attempt.ErrorCode != ErrorProtocol {
			t.Fatalf("%s: %+v", name, state)
		}
		if f.count() != 0 {
			t.Fatalf("%s: exchanged %d times", name, f.count())
		}
	}
}

// fetchPage returns one response with its body instead of draining it.
func fetchPage(t *testing.T, target string) (*http.Response, string) {
	t.Helper()
	response, err := noRedirect.Get(target)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	return response, string(body)
}

func TestClosesTheFailedWebTabWithANonceBoundPolicyAndKeepsTheServerAlive(t *testing.T) {
	silence(t)
	f := newFixture(t)
	f.platform.mu.Lock()
	f.platform.exchange = map[string]any{"authorized_url": "https://other.example/dsh/authorized"}
	f.platform.mu.Unlock()
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "web"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	response, page := fetchPage(t, f.callback())
	if response.StatusCode != 200 || response.Header.Get("location") != "" || !strings.Contains(page, "window.close()") {
		t.Fatalf("%d %v", response.StatusCode, response.Header)
	}
	nonce := regexp.MustCompile(`nonce="([^"]+)"`).FindStringSubmatch(page)
	if nonce == nil {
		t.Fatal("no script nonce")
	}
	if policy := response.Header.Get("content-security-policy"); !strings.Contains(policy, "script-src 'nonce-"+nonce[1]+"'") {
		t.Fatalf("policy %q", policy)
	}
	if state := f.wait(PhaseFailed); state.Attempt.ErrorCode != ErrorProtocol || state.Status != StatusSignedOut {
		t.Fatalf("%+v", state)
	}
	// The shared server is still serving: a retry completes normally.
	f.platform.mu.Lock()
	f.platform.exchange = nil
	f.platform.mu.Unlock()
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "web"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	if status := get(t, f.callback()).StatusCode; status != 302 {
		t.Fatalf("retry status %d", status)
	}
}

func TestSettlesTheAttemptAfterTheBrowserCallbackConnectionCloses(t *testing.T) {
	f := newFixture(t)
	f.platform.mu.Lock()
	f.platform.hold = true
	f.platform.mu.Unlock()
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "web"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	host := strings.TrimPrefix(f.callbackOrigin, "http://")
	conn, err := net.Dial("tcp", host)
	if err != nil {
		t.Fatal(err)
	}
	callback := f.callback()
	request, _ := http.NewRequest(http.MethodGet, callback, nil)
	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", request.URL.RequestURI(), host); err != nil {
		t.Fatal(err)
	}
	<-f.platform.exchanged
	// The browser tab closes while the exchange is still running.
	conn.Close()
	f.platform.releaseAll()
	state := f.wait(PhaseSucceeded)
	if state.Status != StatusCredentialStored {
		t.Fatalf("%+v", state)
	}
	// The shared server keeps serving after the abandoned response. The
	// callback route is released by the attempt's teardown, which runs after
	// the settled phase is published (begin: publish, then wait for the held
	// response, then dispose the middleware); poll the route until it stops
	// answering instead of assuming the phase change already released it.
	deadline := time.Now().Add(10 * time.Second)
	for {
		status := get(t, f.callbackOrigin+"/oauth/callback").StatusCode
		if status == http.StatusNotFound {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("callback route after settlement: %d", status)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRejectsInvalidInitializationAndExchangePayloadFields(t *testing.T) {
	validInit := json.RawMessage(`{"authorize_url":"https://platform.deepseek.com/dsh/authorize?x=1","authorize_id":"id","expires_in":600}`)
	if _, issues := parseInitialization(validInit); issues != nil {
		t.Fatalf("valid initialization rejected: %+v", issues)
	}
	for name, raw := range map[string]string{
		"a null payload":            `null`,
		"an array payload":          `[]`,
		"a non-string URL":          `{"authorize_url":42,"authorize_id":"id","expires_in":600}`,
		"an unparseable URL":        `{"authorize_url":"not-a-url","authorize_id":"id","expires_in":600}`,
		"a missing authorize_id":    `{"authorize_url":"https://p.example/dsh/authorize","authorize_id":"","expires_in":600}`,
		"a non-string authorize_id": `{"authorize_url":"https://p.example/dsh/authorize","authorize_id":1,"expires_in":600}`,
		"a zero expiry":             `{"authorize_url":"https://p.example/dsh/authorize","authorize_id":"id","expires_in":0}`,
		"a string expiry":           `{"authorize_url":"https://p.example/dsh/authorize","authorize_id":"id","expires_in":"600"}`,
	} {
		_, issues := parseInitialization(json.RawMessage(raw))
		if issues == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	validExchange := json.RawMessage(`{"token":"dsh_mock_test","authorized_url":"https://platform.deepseek.com/dsh/authorized"}`)
	if _, issues := parseExchange(validExchange); issues != nil {
		t.Fatalf("valid exchange rejected: %+v", issues)
	}
	for name, raw := range map[string]string{
		"a null payload":          `null`,
		"a non-string token":      `{"token":42,"authorized_url":"https://p.example/dsh/authorized"}`,
		"an empty token":          `{"token":"","authorized_url":"https://p.example/dsh/authorized"}`,
		"a token with spaces":     `{"token":"a b","authorized_url":"https://p.example/dsh/authorized"}`,
		"an unparseable callback": `{"token":"t","authorized_url":"nope"}`,
	} {
		_, issues := parseExchange(json.RawMessage(raw))
		if issues == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	// Optional exchange user data is not a condition of a valid authorization.
	if _, issues := parseExchange(json.RawMessage(`{"token":"t","authorized_url":"https://p.example/dsh/authorized","user":null}`)); issues != nil {
		t.Fatalf("optional user rejected: %+v", issues)
	}
	logged := silence(t)
	if err := rejectPayload("auth_exchange", []payloadIssue{{Path: []any{"token"}, Code: "invalid_format"}}); err == nil || err.Error() != "account: protocol" {
		t.Fatalf("%v", err)
	}
	if len(*logged) != 1 || !strings.HasPrefix((*logged)[0], "[deepseek-account] payload rejected ") {
		t.Fatalf("logged %v", *logged)
	}
}
