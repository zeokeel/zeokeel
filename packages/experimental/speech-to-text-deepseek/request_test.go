// Port of DSH packages/experimental/speech-to-text-deepseek/tests/request.spec.ts:
// one request's status classification, bounds, timeouts, credential
// withdrawal, and caller cancellation.

package speechtotextdeepseek

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func attempt(endpoint string, overrides ...func(*AttemptRequest)) AttemptRequest {
	request := AttemptRequest{Endpoint: endpoint, Body: make([]byte, 4), ContentType: "application/octet-stream",
		Headers: map[string]string{"x-dsh-auth-token": "t"}, TimeoutMs: 2000, MaxResponseBytes: 64 * 1024}
	for _, override := range overrides {
		override(&request)
	}
	return request
}

func outcome(t *testing.T, reply reply, overrides ...func(*AttemptRequest)) AttemptOutcome {
	t.Helper()
	d := serviceDouble(t, reply)
	result, err := AttemptTranscription(attempt(d.endpoint, overrides...), context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func expectOutcome(t *testing.T, got, want AttemptOutcome) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func ms(value float64) *float64 { return &value }

func TestReturnsRecognizedTextWithTheDurationTheServiceMeasured(t *testing.T) {
	expectOutcome(t, outcome(t, recognized("你好", 3200)), AttemptOutcome{Kind: OutcomeText, Text: "你好", DurationMs: ms(3200)})
	expectOutcome(t, outcome(t, recognized("")), AttemptOutcome{Kind: OutcomeText, Text: ""})
}

func TestMapsTheDocumentedErrorStatusesAndKeepsTheServiceMessage(t *testing.T) {
	for _, row := range []struct {
		status int
		code   string
	}{{400, "invalid-audio"}, {402, "quota-exceeded"}, {404, "service-unavailable"}, {408, "timeout"},
		{413, "invalid-audio"}, {429, "rate-limited"}, {503, "rate-limited"}, {504, "timeout"}, {500, "service-error"},
		{418, "service-error"}} {
		expectOutcome(t, outcome(t, failed(row.status, fmt.Sprintf("failure %d", row.status))),
			AttemptOutcome{Kind: OutcomeFailed, Code: row.code, Diagnostic: fmt.Sprintf("HTTP %d: failure %d", row.status, row.status)})
	}
	expectOutcome(t, outcome(t, failed(400, strings.Repeat("x", 300))),
		AttemptOutcome{Kind: OutcomeFailed, Code: "invalid-audio", Diagnostic: "HTTP 400: " + strings.Repeat("x", 200)})
}

func TestOmitsBodiesThatAreNotTheServiceErrorFormat(t *testing.T) {
	expectOutcome(t, outcome(t, raw(404, "<html>secret</html>")), AttemptOutcome{Kind: OutcomeFailed, Code: "service-unavailable", Diagnostic: "HTTP 404"})
	expectOutcome(t, outcome(t, jsonReply(500, map[string]any{"message": "other"})), AttemptOutcome{Kind: OutcomeFailed, Code: "service-error", Diagnostic: "HTTP 500"})
	expectOutcome(t, outcome(t, raw(204, "")), AttemptOutcome{Kind: OutcomeFailed, Code: "service-error", Diagnostic: "HTTP 204"})
	expectOutcome(t, outcome(t, raw(200, "<html>secret</html>")), AttemptOutcome{Kind: OutcomeFailed, Code: "service-error", Diagnostic: "recognition result is invalid"})
	expectOutcome(t, outcome(t, jsonReply(200, map[string]any{"text": 1})), AttemptOutcome{Kind: OutcomeFailed, Code: "service-error", Diagnostic: "recognition result is invalid"})
}

func TestClassifiesHTTP401FromTheStatusBeforeReadingABodyOfAnySize(t *testing.T) {
	rejected := AttemptOutcome{Kind: OutcomeCredentialsRejected, Diagnostic: "HTTP 401"}
	expectOutcome(t, outcome(t, raw(401, strings.Repeat("x", 4096)), func(r *AttemptRequest) { r.MaxResponseBytes = 100 }), rejected)
	expectOutcome(t, outcome(t, func(_ recordedRequest, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }), rejected)
}

func TestBoundsTheResponseBodyAndStopsReadingAtTheLimit(t *testing.T) {
	expectOutcome(t, outcome(t, recognized(strings.Repeat("x", 200)), func(r *AttemptRequest) { r.MaxResponseBytes = 100 }),
		AttemptOutcome{Kind: OutcomeFailed, Code: "service-error", Diagnostic: "response exceeds 100 bytes"})
}

func TestReportsDeadlinesDroppedConnectionsAndBrokenBodiesWithoutRetrying(t *testing.T) {
	expectOutcome(t, outcome(t, silent, func(r *AttemptRequest) { r.TimeoutMs = 50 }),
		AttemptOutcome{Kind: OutcomeFailed, Code: "timeout", Diagnostic: "no response within 50 ms"})
	d := serviceDouble(t, dropped)
	closed, err := AttemptTranscription(attempt(d.endpoint), context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if closed.Kind != OutcomeFailed || closed.Code != "service-unavailable" || !strings.HasPrefix(closed.Diagnostic, "request failed: fetch failed (") {
		t.Fatalf("closed %+v", closed)
	}
	if len(d.recorded()) != 1 {
		t.Fatalf("requests %d", len(d.recorded()))
	}
	broken := outcome(t, func(_ recordedRequest, w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		w.Header().Set("content-length", "100")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"text"`))
		w.(http.Flusher).Flush()
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	})
	if broken.Kind != OutcomeFailed || broken.Code != "service-unavailable" {
		t.Fatalf("broken %+v", broken)
	}
}

func TestReportsATransportFailureThatCarriesNoCauseByItsMessage(t *testing.T) {
	d := serviceDouble(t, silent)
	original := send
	t.Cleanup(func() { send = original })
	send = func(*http.Request) (*http.Response, error) { return nil, errors.New("socket hang up") }
	got, err := AttemptTranscription(attempt(d.endpoint), context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	expectOutcome(t, got, AttemptOutcome{Kind: OutcomeFailed, Code: "service-unavailable", Diagnostic: "request failed: socket hang up"})
	// DSH also covers fetch rejecting with a non-Error reason ('offline'); a
	// Go transport always fails with an error value, whose message is used.
	send = func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") }
	got, err = AttemptTranscription(attempt(d.endpoint), context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	expectOutcome(t, got, AttemptOutcome{Kind: OutcomeFailed, Code: "service-unavailable", Diagnostic: "request failed: offline"})
}

func TestEndsWithTheWithdrawnCredentialWhenItsOwnerRevokesItMidRequest(t *testing.T) {
	d := serviceDouble(t, silent)
	revoked, revoke := context.WithCancel(context.Background())
	done := make(chan AttemptOutcome)
	go func() {
		got, _ := AttemptTranscription(attempt(d.endpoint), context.Background(), revoked)
		done <- got
	}()
	eventually(t, func() bool { return len(d.recorded()) == 1 })
	revoke()
	select {
	case got := <-done:
		expectOutcome(t, got, AttemptOutcome{Kind: OutcomeRevoked})
	case <-time.After(5 * time.Second):
		t.Fatal("request did not end")
	}
}

func TestPropagatesCallerCancellationInsteadOfClassifyingIt(t *testing.T) {
	d := serviceDouble(t, silent)
	caller, cancel := context.WithCancelCause(context.Background())
	done := make(chan error)
	go func() {
		_, err := AttemptTranscription(attempt(d.endpoint), caller, context.Background())
		done <- err
	}()
	cancel(errors.New("dictation cancelled"))
	select {
	case err := <-done:
		if err == nil || err.Error() != "dictation cancelled" {
			t.Fatalf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("request did not end")
	}
}
