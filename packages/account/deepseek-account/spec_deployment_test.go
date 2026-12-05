// Port of the account.spec.ts deployment-header and callback-transport cases:
// the reserved/duplicate/malformed header rules, deployment cookies on every
// Platform request, the account-header cookie overlay, the redirect that must
// not forward cookies, and a login completed through a local TCP forward.

package deepseekaccount

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRejectsReservedDuplicateAndMalformedDeploymentHeaders(t *testing.T) {
	for _, headers := range []map[string]string{
		{"Authorization": "secret-value"}, {"X-DSH-Auth-Token": "secret-value"}, {"HOST": "secret-value"},
		{"Content-Length": "5"}, {"Cookie": "secret-value", "cookie": "other"}, {"bad name": "secret-value"},
		{"Cookie": "secret-value\r\ninjected: x"},
	} {
		_, err := PlatformHeaders(headers)
		if err == nil || !strings.HasPrefix(err.Error(), "account: requestHeaders") {
			t.Fatalf("%v: %v", headers, err)
		}
		if strings.Contains(err.Error(), "secret-value") {
			t.Fatalf("%v: disclosed a header value", headers)
		}
	}
	got, err := PlatformHeaders(map[string]string{"Cookie": "test_gate=synthetic"})
	if err != nil || len(got) != 1 || got["cookie"] != "test_gate=synthetic" {
		t.Fatalf("%v %v", got, err)
	}
}

func TestAddsPrivateDeploymentCookiesToEveryPlatformRequest(t *testing.T) {
	f := newFixture(t, fixtureOptions{requestHeaders: map[string]any{"Cookie": "test_gate=synthetic"}})
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	get(t, f.callback())
	readDetails(t, f.account)
	stateJSON, _ := json.Marshal(mustState(t, f.account))
	if strings.Contains(string(stateJSON), "test_gate") {
		t.Fatalf("state leaked the deployment cookie: %s", stateJSON)
	}
	if _, err := f.account.SignOut(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		f.platform.mu.Lock()
		logouts := f.platform.logoutCount
		f.platform.mu.Unlock()
		if logouts == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no remote logout")
		}
		time.Sleep(time.Millisecond)
	}
	f.platform.mu.Lock()
	headers := append([]receivedHeader(nil), f.platform.receivedHeaders...)
	f.platform.mu.Unlock()
	if len(headers) < 5 {
		t.Fatalf("requests %+v", headers)
	}
	// The profile and wallet queries are independent requests, so their arrival
	// order is scheduler-dependent.
	if headers[0].path != "/auth-api/v0/dsh/auth_init" || headers[1].path != "/auth-api/v0/dsh/auth_exchange" {
		t.Fatalf("paths %+v", headers)
	}
	details := []string{headers[len(headers)-3].path, headers[len(headers)-2].path}
	sort.Strings(details)
	if details[0] != pathUserSummary || details[1] != pathCurrentUser {
		t.Fatalf("detail paths %v", details)
	}
	if last := headers[len(headers)-1]; last.path != "/auth-api/v0/users/logout" {
		t.Fatalf("last %+v", last)
	}
	granted := map[string]bool{pathCurrentUser: true, pathUserSummary: true, "/auth-api/v0/users/logout": true}
	for _, header := range headers {
		if header.cookie != "test_gate=synthetic" {
			t.Fatalf("%s: cookie %q", header.path, header.cookie)
		}
		if granted[header.path] {
			if header.token != "dsh_mock_test" {
				t.Fatalf("%s: token %q", header.path, header.token)
			}
		} else if header.token != "" {
			t.Fatalf("%s: leaked the grant", header.path)
		}
	}
}

func TestOverlaysAccountCookiesWithoutChangingAuthorizationOrLogoutRouting(t *testing.T) {
	f := newFixture(t, fixtureOptions{
		requestHeaders:        map[string]any{"Cookie": "gate=private; route=auth", "x-private": "keep"},
		accountRequestHeaders: map[string]any{"Cookie": "route=account"},
	})
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	get(t, f.callback())
	readDetails(t, f.account)
	session, err := f.account.GetPlatformSession()
	if err != nil || session == nil {
		t.Fatal(err)
	}
	if session.RequestHeaders["cookie"] != "gate=private; route=account" || session.RequestHeaders["x-private"] != "keep" {
		t.Fatalf("session headers %v", session.RequestHeaders)
	}
	if _, err := f.account.SignOut(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		f.platform.mu.Lock()
		logouts := f.platform.logoutCount
		f.platform.mu.Unlock()
		if logouts == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no remote logout")
		}
		time.Sleep(time.Millisecond)
	}
	f.platform.mu.Lock()
	headers := append([]receivedHeader(nil), f.platform.receivedHeaders...)
	f.platform.mu.Unlock()
	for _, header := range headers {
		detail := header.path == pathCurrentUser || header.path == pathUserSummary
		want := "gate=private; route=auth"
		if detail {
			want = "gate=private; route=account"
		}
		if header.cookie != want {
			t.Fatalf("%s: cookie %q, want %q", header.path, header.cookie, want)
		}
	}
	stateJSON, _ := json.Marshal(mustState(t, f.account))
	if strings.Contains(string(stateJSON), "private") {
		t.Fatalf("state leaked a deployment header: %s", stateJSON)
	}
}

func TestMergesAccountCookiesWhenThereAreNoBaseCookies(t *testing.T) {
	f := newFixture(t, fixtureOptions{accountRequestHeaders: map[string]any{"cookie": "account=value"}})
	f.storeAccount()
	session, err := f.account.GetPlatformSession()
	if err != nil || session == nil || session.RequestHeaders["cookie"] != "account=value" {
		t.Fatalf("%+v %v", session, err)
	}
}

func TestDoesNotForwardDeploymentCookiesThroughAPlatformRedirect(t *testing.T) {
	var forwarded atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded.Add(1)
		if r.Header.Get("cookie") != "" {
			t.Errorf("cookie forwarded: %v", r.Header)
		}
		w.WriteHeader(200)
	}))
	defer target.Close()
	var starts atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		starts.Add(1)
		w.Header().Set("location", target.URL+"/redirect-target")
		w.WriteHeader(302)
	}))
	defer origin.Close()
	silence(t)
	if _, err := requestPlatform(context.Background(), origin.URL, "auth_init", map[string]any{},
		map[string]string{"cookie": "test_gate=synthetic"}); err == nil {
		t.Fatal("a redirect was followed")
	}
	if starts.Load() != 1 || forwarded.Load() != 0 {
		t.Fatalf("starts %d, forwarded %d", starts.Load(), forwarded.Load())
	}
}

// tcpForward listens on a loopback port and forwards every connection to
// target, so the browser-visible port differs from the Host listener.
func tcpForward(t *testing.T, target string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			inbound, err := listener.Accept()
			if err != nil {
				return
			}
			upstream, err := net.Dial("tcp", target)
			if err != nil {
				inbound.Close()
				continue
			}
			go func() {
				defer inbound.Close()
				defer upstream.Close()
				_, _ = io.Copy(inbound, upstream)
			}()
			go func() {
				defer inbound.Close()
				defer upstream.Close()
				_, _ = io.Copy(upstream, inbound)
			}()
		}
	}()
	return "http://" + listener.Addr().String()
}

func TestCompletesLoginThroughALocalTCPForward(t *testing.T) {
	f := newFixture(t)
	forwarded := tcpForward(t, strings.TrimPrefix(f.callbackOrigin, "http://"))
	if forwarded == f.callbackOrigin {
		t.Fatal("the forward reuses the Host port")
	}
	if _, err := f.account.StartSignIn(clientMetadata(), forwarded, "web"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	f.platform.mu.Lock()
	redirect := f.platform.init["redirect_uri"]
	f.platform.mu.Unlock()
	if redirect != forwarded+"/oauth/callback" {
		t.Fatalf("redirect_uri %q", redirect)
	}
	response := get(t, f.callback())
	if response.StatusCode != 302 {
		t.Fatalf("callback status %d", response.StatusCode)
	}
	if location := response.Header.Get("location"); location != f.origin+"/dsh/authorized?result=test&locale=zh_CN&login_source=web" {
		t.Fatalf("location %q", location)
	}
	if state := mustState(t, f.account); state.Status != StatusCredentialStored {
		t.Fatalf("state %+v", state)
	}
}

func TestCallerMetadataWinsOverDeploymentIdentityHeaders(t *testing.T) {
	overrides := map[string]any{
		"x-client-bundle-id": "deployment", "x-client-platform": "deployment", "x-client-version": "deployment",
		"x-client-locale": "deployment", "x-client-timezone-offset": "deployment",
	}
	f := newFixture(t, fixtureOptions{
		requestHeaders:        withCookie(overrides),
		accountRequestHeaders: overrides,
	})
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	if response := get(t, f.callback()); response.StatusCode != 302 {
		t.Fatalf("callback %d", response.StatusCode)
	}
	f.wait(PhaseSucceeded)
	readDetails(t, f.account)
	session, err := f.account.GetPlatformSession()
	if err != nil || session == nil {
		t.Fatal(err)
	}
	// The embedded session keeps the deployment values; the consuming client
	// composes its own headers on top.
	for name, want := range map[string]string{
		"cookie": "test_gate=synthetic", "x-client-bundle-id": "deployment", "x-client-platform": "deployment",
		"x-client-version": "deployment", "x-client-locale": "deployment", "x-client-timezone-offset": "deployment",
	} {
		if session.RequestHeaders[name] != want {
			t.Fatalf("session %s=%q, want %q (%v)", name, session.RequestHeaders[name], want, session.RequestHeaders)
		}
	}
	f.platform.mu.Lock()
	headers := append([]receivedHeader(nil), f.platform.receivedHeaders...)
	f.platform.mu.Unlock()
	for _, header := range headers {
		// The caller's metadata always wins for every Host API request.
		if header.clientPlatform != "web" || header.bundleID != "" || header.version != "1.2.3" ||
			header.locale != "en_US" || header.timezoneOffset != "28800" {
			t.Fatalf("%s: %+v", header.path, header)
		}
	}
}

func withCookie(overrides map[string]any) map[string]any {
	out := map[string]any{"Cookie": "test_gate=synthetic"}
	for name, value := range overrides {
		out[name] = value
	}
	return out
}
