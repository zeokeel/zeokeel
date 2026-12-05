// Port of DSH packages/account/deepseek-account/tests/diagnostics.spec.ts:
// every diagnostic the protocol, details and notification readers report —
// the browser-destination rules, the request stages, the schema rejections and
// the caller-cancellation silence — asserted on their exact message and fields,
// and asserted never to carry a credential or a response value.

package deepseekaccount

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type scriptedTransport struct {
	handle func(*http.Request) (*http.Response, error)
}

func (s scriptedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return s.handle(request)
}

// scriptHTTP replaces the Platform HTTP client for one test.
func scriptHTTP(t *testing.T, handle func(*http.Request) (*http.Response, error)) {
	t.Helper()
	previous := httpClient
	httpClient = &http.Client{Transport: scriptedTransport{handle}}
	t.Cleanup(func() { httpClient = previous })
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// bodyReader is a response body that reports read as its failure.
type bodyReader struct{ read func([]byte) (int, error) }

func (b bodyReader) Read(buffer []byte) (int, error) { return b.read(buffer) }
func (bodyReader) Close() error                      { return nil }

func loggedLines(logged *[]string) string {
	return strings.Join(*logged, "\n")
}

// loggedFields decodes the fields of one diagnostic line.
func loggedFields(t *testing.T, line string) map[string]any {
	t.Helper()
	index := strings.IndexByte(line, '{')
	if index < 0 {
		t.Fatalf("no fields in %q", line)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(line[index:]), &fields); err != nil {
		t.Fatalf("%q: %v", line, err)
	}
	return fields
}

func TestMapsBrowserPagesToTheDevelopmentOriginAndPreservesQueryBytes(t *testing.T) {
	origin := "http://localhost:8081"
	query := "?authorize_id=fixture&value=a%2Fb&value=two+words&empty="
	for _, path := range []string{"/dsh/authorize", "/dsh/authorized"} {
		url := "https://platform.deepseek.com" + path + query
		silence(t)
		if _, err := BrowserURL(url, origin, path, false); err == nil || err.Error() != "account: protocol" {
			t.Fatalf("%s: %v", path, err)
		}
		if got, err := BrowserURL(url, origin, path, true); err != nil || got != origin+path+query {
			t.Fatalf("%s: %q %v", path, got, err)
		}
		if got, err := BrowserURL(origin+path+query, origin, path, true); err != nil || got != origin+path+query {
			t.Fatalf("%s: %q %v", path, got, err)
		}
		for _, invalid := range []string{
			"http://other.example" + path,
			"javascript:alert(1)",
			"https://platform.deepseek.com/other",
			"https://user:password@platform.deepseek.com" + path,
			"https://platform.deepseek.com" + path + "#fragment",
		} {
			if _, err := BrowserURL(invalid, origin, path, true); err == nil {
				t.Fatalf("%s accepted", invalid)
			}
		}
	}
}

func TestReportsBusinessFailureCodesWithoutCredentialsOrMessages(t *testing.T) {
	logged := silence(t)
	scriptHTTP(t, func(*http.Request) (*http.Response, error) {
		return jsonResponse(200, `{"code":0,"data":{"biz_code":40123,"biz_data":{"token":"response-secret"}},`+
			`"message":"private-message"}`), nil
	})
	if _, err := requestPlatform(context.Background(), "https://platform.deepseek.com", "auth_init",
		map[string]any{"code_verifier": "request-secret"}, map[string]string{"cookie": "cookie-secret"}); err == nil || err.Error() != "account: protocol" {
		t.Fatalf("%v", err)
	}
	if len(*logged) != 1 {
		t.Fatalf("logged %v", *logged)
	}
	lines := loggedLines(logged)
	for _, want := range []string{"/auth-api/v0/dsh/auth_init", "40123", "200"} {
		if !strings.Contains(lines, want) {
			t.Fatalf("missing %q in %s", want, lines)
		}
	}
	for _, secret := range []string{"response-secret", "private-message", "request-secret", "cookie-secret"} {
		if strings.Contains(lines, secret) {
			t.Fatalf("leaked %q in %s", secret, lines)
		}
	}
}

func TestReportsATransportFailureWithoutTheThrownError(t *testing.T) {
	logged := silence(t)
	scriptHTTP(t, func(*http.Request) (*http.Response, error) {
		return nil, errors.New("private-network-detail")
	})
	if _, err := requestPlatform(context.Background(), "https://platform.deepseek.com", "auth_init",
		map[string]any{}, map[string]string{}); err == nil || err.Error() != "account: no-response" {
		t.Fatalf("%v", err)
	}
	lines := loggedLines(logged)
	if !strings.Contains(lines, "no-response") || strings.Contains(lines, "private-network-detail") {
		t.Fatalf("%s", lines)
	}
}

func TestIdentifiesInvalidEnvelopeFieldsWithoutLoggingResponseValues(t *testing.T) {
	logged := silence(t)
	scriptHTTP(t, func(*http.Request) (*http.Response, error) {
		return jsonResponse(200, `{"code":0,"data":{"biz_code":"private-code","biz_data":{"token":"private-token"}}}`), nil
	})
	if _, err := requestPlatform(context.Background(), "https://platform.deepseek.com", "auth_init",
		map[string]any{}, map[string]string{}); err == nil || err.Error() != "account: protocol" {
		t.Fatalf("%v", err)
	}
	lines := loggedLines(logged)
	for _, want := range []string{"envelope", "biz_code", "invalid_type"} {
		if !strings.Contains(lines, want) {
			t.Fatalf("missing %q in %s", want, lines)
		}
	}
	for _, secret := range []string{"private-code", "private-token"} {
		if strings.Contains(lines, secret) {
			t.Fatalf("leaked %q in %s", secret, lines)
		}
	}
}

func TestReportsBrowserURLRejectionRulesWithoutTheDestination(t *testing.T) {
	logged := silence(t)
	_, err := BrowserURL("https://private.example/wrong?code=private-code", "https://platform.deepseek.com", "/dsh/authorize", false)
	if err == nil || err.Error() != "account: protocol" {
		t.Fatalf("%v", err)
	}
	if len(*logged) != 1 || !strings.HasPrefix((*logged)[0], "[deepseek-account] browser URL rejected ") {
		t.Fatalf("logged %v", *logged)
	}
	fields := loggedFields(t, (*logged)[0])
	want := map[string]any{"path": "/dsh/authorize", "originMismatch": true, "pathMismatch": true,
		"hasCredentials": false, "hasFragment": false}
	if len(fields) != len(want) {
		t.Fatalf("fields %v", fields)
	}
	for key, value := range want {
		if fields[key] != value {
			t.Fatalf("%s: %v", key, fields)
		}
	}
	if _, err := BrowserURL("private-invalid-url", "https://platform.deepseek.com", "/dsh/authorize", false); err == nil {
		t.Fatal("invalid URL accepted")
	}
	if strings.Contains(loggedLines(logged), "private-") {
		t.Fatalf("leaked %s", loggedLines(logged))
	}
}

func TestRejectsFailuresWithoutExposingResponseData(t *testing.T) {
	for name, tc := range map[string]struct {
		response func() *http.Response
		code     string
	}{
		"HTTP failure": {func() *http.Response { return jsonResponse(503, "private-error") }, "network"},
		"oversized body": {func() *http.Response {
			return jsonResponse(200, strings.Repeat("x", 65_537))
		}, "protocol"},
		"invalid JSON": {func() *http.Response { return jsonResponse(200, "{private-invalid") }, "protocol"},
		"missing envelope data": {func() *http.Response {
			return jsonResponse(200, `{"code":0}`)
		}, "protocol"},
		"broken response stream": {func() *http.Response {
			response := jsonResponse(200, "")
			response.Body = bodyReader{read: func([]byte) (int, error) { return 0, errors.New("private-stream-error") }}
			return response
		}, "protocol"},
	} {
		logged := silence(t)
		scriptHTTP(t, func(*http.Request) (*http.Response, error) { return tc.response(), nil })
		if _, err := requestPlatform(context.Background(), "https://platform.deepseek.com", "auth_init",
			map[string]any{}, map[string]string{}); err == nil || err.Error() != "account: "+tc.code {
			t.Fatalf("%s: %v", name, err)
		}
		if len(*logged) == 0 {
			t.Fatalf("%s: no diagnostic", name)
		}
		if strings.Contains(loggedLines(logged), "private-") {
			t.Fatalf("%s: leaked %s", name, loggedLines(logged))
		}
	}
}

func TestKeepsSuccessfulRequestsSilent(t *testing.T) {
	logged := silence(t)
	empty := func() (*http.Response, error) {
		return jsonResponse(200, `{"code":0,"data":{"biz_code":0,"biz_data":null}}`), nil
	}
	scriptHTTP(t, func(*http.Request) (*http.Response, error) { return empty() })
	origin := "https://platform.deepseek.com"
	ctx := context.Background()
	for _, method := range []string{"auth_init", "auth_exchange", "auth_cancel"} {
		if _, err := requestPlatform(ctx, origin, method, map[string]any{}, map[string]string{}); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	for _, path := range []string{pathCurrentUser, pathUserSummary} {
		if _, err := requestAccount(ctx, origin, path, "private-token", map[string]string{}); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	if _, err := requestNotifications(ctx, origin, "private-token", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if _, err := requestNotificationEvent(ctx, origin, "private-token", "fixture-order", "displayed", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if err := logoutAccount(ctx, origin, "private-token", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	scriptHTTP(t, func(*http.Request) (*http.Response, error) {
		return jsonResponse(200, `{"code":0,"data":{"biz_code":0,"biz_data":{"email":"private-email"}}}`), nil
	})
	if outcome, err := readProfileDetail(ctx, origin, "private-token", map[string]string{}); err != nil || outcome.Status != OutcomeReady {
		t.Fatalf("%+v %v", outcome, err)
	}
	scriptHTTP(t, func(*http.Request) (*http.Response, error) {
		return jsonResponse(200, `{"code":0,"data":{"biz_code":0,"biz_data":{"normal_wallets":[],"bonus_wallets":[]}}}`), nil
	})
	if outcome, err := readBalanceDetail(ctx, origin, "private-token", map[string]string{}); err != nil || outcome.Status != OutcomeReady {
		t.Fatalf("%+v %v", outcome, err)
	}
	if len(*logged) != 0 {
		t.Fatalf("logged %v", *logged)
	}
}

func TestReportsARejectionOnTheErrorConsoleWithoutTheCredentialOrBody(t *testing.T) {
	for name, tc := range map[string]struct {
		status, code int
	}{
		"HTTP rejection":               {401, 0},
		"authorization code rejection": {200, 40003},
	} {
		logged := silence(t)
		scriptHTTP(t, func(*http.Request) (*http.Response, error) {
			return jsonResponse(tc.status, `{"code":`+itoa(tc.code)+`,"message":"private-body"}`), nil
		})
		if _, err := requestAccount(context.Background(), "https://platform.deepseek.com", pathCurrentUser,
			"private-token", map[string]string{}); err == nil || err.Error() != "account: expired" {
			t.Fatalf("%s: %v", name, err)
		}
		if len(*logged) != 1 {
			t.Fatalf("%s: logged %v", name, *logged)
		}
		fields := loggedFields(t, (*logged)[0])
		if fields["path"] != pathCurrentUser || fields["status"] != float64(tc.status) {
			t.Fatalf("%s: %v", name, fields)
		}
		if strings.Contains(loggedLines(logged), "private-") {
			t.Fatalf("%s: leaked %s", name, loggedLines(logged))
		}
	}
}

func TestReportsSkippedNotificationFieldsWithoutNotificationData(t *testing.T) {
	logged := silence(t)
	scriptHTTP(t, func(*http.Request) (*http.Response, error) {
		return jsonResponse(200, `{"code":0,"data":{"biz_code":0,"biz_data":{"next_poll_after":600,`+
			`"notifications":[{"id":42,"body":"private-message"}]}}}`), nil
	})
	batch, err := readNotifications(context.Background(), "https://platform.deepseek.com", "private-token", map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(batch)
	if string(encoded) != `{"nextPollAfterSeconds":600,"notifications":[]}` {
		t.Fatalf("%s", encoded)
	}
	if len(*logged) != 1 || !strings.HasPrefix((*logged)[0], "[deepseek-account] skipping unsupported notification ") {
		t.Fatalf("logged %v", *logged)
	}
	lines := loggedLines(logged)
	if !strings.Contains(lines, "id") || strings.Contains(lines, "private-") {
		t.Fatalf("%s", lines)
	}
}

func TestKeepsCallerCancellationSilent(t *testing.T) {
	for name, tc := range map[string]struct {
		respond func(context.Context) (*http.Response, error)
		code    string
	}{
		"fetch": {func(ctx context.Context) (*http.Response, error) {
			return nil, context.Cause(ctx)
		}, "no-response"},
		"unauthorized": {func(ctx context.Context) (*http.Response, error) {
			return jsonResponse(401, "private-response"), nil
		}, "expired"},
		"http": {func(ctx context.Context) (*http.Response, error) {
			return jsonResponse(503, "private-response"), nil
		}, "network"},
		"body": {func(ctx context.Context) (*http.Response, error) {
			response := jsonResponse(200, "")
			response.Body = bodyReader{read: func([]byte) (int, error) { return 0, context.Cause(ctx) }}
			return response, nil
		}, "protocol"},
	} {
		logged := silence(t)
		cancellation, cancel := context.WithCancel(context.Background())
		scriptHTTP(t, func(request *http.Request) (*http.Response, error) {
			cancel()
			return tc.respond(request.Context())
		})
		_, err := requestAccount(cancellation, "https://platform.deepseek.com", pathCurrentUser, "private-token", map[string]string{})
		cancel()
		if err == nil || err.Error() != "account: "+tc.code {
			t.Fatalf("%s: %v", name, err)
		}
		if len(*logged) != 0 {
			t.Fatalf("%s: logged %v", name, *logged)
		}
	}
}

func TestKeepsCancellationWithANonErrorReasonSilent(t *testing.T) {
	logged := silence(t)
	cancellation, cancel := context.WithCancel(context.Background())
	cancel()
	scriptHTTP(t, func(*http.Request) (*http.Response, error) {
		return nil, errors.New("private-network-error")
	})
	outcome, err := readProfileDetail(cancellation, "https://platform.deepseek.com", "private-token", map[string]string{})
	if err != nil || outcome.Status != OutcomeFailed {
		t.Fatalf("%+v %v", outcome, err)
	}
	if len(*logged) != 0 {
		t.Fatalf("logged %v", *logged)
	}
}

func TestReportsRequestTimeoutsOnceWithoutTheRawException(t *testing.T) {
	for _, stage := range []string{"fetch", "body"} {
		logged := silence(t)
		expired, cancel := context.WithTimeoutCause(context.Background(), time.Nanosecond, errRequestTimeout)
		time.Sleep(time.Millisecond)
		scriptHTTP(t, func(*http.Request) (*http.Response, error) {
			if stage == "fetch" {
				return nil, context.Cause(expired)
			}
			response := jsonResponse(200, "")
			response.Body = bodyReader{read: func([]byte) (int, error) { return 0, context.Cause(expired) }}
			return response, nil
		})
		outcome, err := readProfileDetail(expired, "https://platform.deepseek.com", "private-token", map[string]string{})
		cancel()
		if err != nil || outcome.Status != OutcomeFailed {
			t.Fatalf("%s: %+v %v", stage, outcome, err)
		}
		if len(*logged) != 1 {
			t.Fatalf("%s: logged %v", stage, *logged)
		}
		if strings.Contains(loggedLines(logged), "private-") || strings.Contains(loggedLines(logged), "TimeoutError") {
			t.Fatalf("%s: %s", stage, loggedLines(logged))
		}
	}
}

func TestReportsInvalidProfileFieldsOnceWithoutProfileValues(t *testing.T) {
	logged := silence(t)
	scriptHTTP(t, func(*http.Request) (*http.Response, error) {
		return jsonResponse(200, `{"code":0,"data":{"biz_code":0,"biz_data":{"email":42,"id":"private-id"}}}`), nil
	})
	outcome, err := readProfileDetail(context.Background(), "https://platform.deepseek.com", "private-token", map[string]string{})
	if err != nil || outcome.Status != OutcomeFailed {
		t.Fatalf("%+v %v", outcome, err)
	}
	if len(*logged) != 1 || !strings.HasPrefix((*logged)[0], "[deepseek-account] profile schema rejected ") {
		t.Fatalf("logged %v", *logged)
	}
	lines := loggedLines(logged)
	if !strings.Contains(lines, "email") || !strings.Contains(lines, "invalid_type") || strings.Contains(lines, "private-") {
		t.Fatalf("%s", lines)
	}
}
