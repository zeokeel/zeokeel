// Port of DSH packages/experimental/text-to-speech-deepseek/tests/request.spec.ts:
// request fields and response-head classification of one speech synthesis
// call, against an httptest double.

package texttospeechdeepseek

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"

	texttospeech "github.com/zeokeel/zeokeel/packages/experimental/text-to-speech"
)

func call(endpoint string) SynthesisCall {
	return SynthesisCall{Endpoint: endpoint, Headers: map[string]string{"authorization": "Bearer sk-key"}, Text: "你好", Voice: "tide"}
}

func open(t *testing.T, endpoint string) Opened {
	t.Helper()
	opened, err := OpenSynthesis(context.Background(), call(endpoint))
	if err != nil {
		t.Fatal(err)
	}
	return opened
}

func TestRequestsRawPCMForPlainTextAndReturnsTheAudioBodyOfASuccess(t *testing.T) {
	pcm := []byte{1, 2, 3, 4}
	d := serviceDouble(t, audio(pcm))
	opened := open(t, d.endpoint)
	if opened.Kind != OpenedAudio {
		t.Fatalf("expected audio, got %s", opened.Kind)
	}
	body, _ := io.ReadAll(opened.Body)
	_ = opened.Body.Close()
	if !reflect.DeepEqual(body, pcm) {
		t.Fatal(body)
	}
	sent := d.all()[0]
	if sent.path != "/v1/tools/tts" || sent.headers.Get("authorization") != "Bearer sk-key" || sent.headers.Get("content-type") != "application/json" {
		t.Fatalf("%s %v", sent.path, sent.headers)
	}
	if want := map[string]any{"text": "你好", "voice_id": "tide", "format": "pcm", "filter_markdown": false}; !reflect.DeepEqual(sent.body, want) {
		t.Fatal(sent.body)
	}
}

func TestClassifiesARejectedCredentialFromTheStatusAlone(t *testing.T) {
	d := serviceDouble(t, failed(401, "Authentication Fails (invalid dsh token)"))
	if got := open(t, d.endpoint); got != (Opened{Kind: OpenedCredentialsRejected, Diagnostic: "HTTP 401"}) {
		t.Fatalf("%+v", got)
	}
}

func TestMapsEachDocumentedErrorStatusToItsFailureClassAndKeepsTheServiceMessage(t *testing.T) {
	classes := []struct {
		status int
		code   string
	}{{400, "text-rejected"}, {402, "quota-exceeded"}, {404, "service-unavailable"}, {408, "timeout"}, {413, "text-rejected"},
		{429, "rate-limited"}, {503, "rate-limited"}, {504, "timeout"}, {500, "service-error"}}
	for _, class := range classes {
		d := serviceDouble(t, failed(class.status, "Content Exists Risk"))
		want := Opened{Kind: OpenedFailed, Code: class.code, Diagnostic: fmt.Sprintf("HTTP %d: Content Exists Risk", class.status)}
		if got := open(t, d.endpoint); got != want {
			t.Fatalf("%+v, want %+v", got, want)
		}
	}
}

func TestReportsAJSONBodyUnderStatus200AsAFailureAndBoundsWhatItKeepsOfAnErrorBody(t *testing.T) {
	described := serviceDouble(t, failed(200, strings.Repeat("x", 300)))
	if got := open(t, described.endpoint); got != (Opened{Kind: OpenedFailed, Code: "service-error", Diagnostic: "HTTP 200: " + strings.Repeat("x", 200)}) {
		t.Fatalf("%+v", got)
	}
	page := serviceDouble(t, raw(502, "<html>bad gateway</html>"))
	if got := open(t, page.endpoint); got != (Opened{Kind: OpenedFailed, Code: "service-error", Diagnostic: "HTTP 502"}) {
		t.Fatalf("%+v", got)
	}
	shapeless := serviceDouble(t, jsonReply(503, map[string]any{"detail": "busy"}))
	if got := open(t, shapeless.endpoint); got != (Opened{Kind: OpenedFailed, Code: "rate-limited", Diagnostic: "HTTP 503"}) {
		t.Fatalf("%+v", got)
	}
	bodiless := serviceDouble(t, func(_ *recordedRequest, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	if got := open(t, bodiless.endpoint); got != (Opened{Kind: OpenedFailed, Code: "service-error", Diagnostic: "HTTP 204"}) {
		t.Fatalf("%+v", got)
	}
	huge := serviceDouble(t, raw(500, strings.Repeat("y", 17*1024)))
	if got := open(t, huge.endpoint); got != (Opened{Kind: OpenedFailed, Code: "service-error", Diagnostic: "HTTP 500"}) {
		t.Fatalf("%+v", got)
	}
}

func TestRejectsWithTheTransportFailureWhenTheServiceCannotBeReached(t *testing.T) {
	d := serviceDouble(t, destroy)
	_, err := OpenSynthesis(context.Background(), call(d.endpoint))
	if !regexp.MustCompile(`^fetch failed \(.+\)$`).MatchString(DescribeTransport(err)) {
		t.Fatal(DescribeTransport(err))
	}
	if got := DescribeTransport(errors.New("plain")); got != "plain" {
		t.Fatal(got)
	}
	var classified error = texttospeech.NewSpeechSynthesisError("timeout", "text", nil)
	if got := DescribeTransport(classified); got != "text" {
		t.Fatal(got)
	}
}
