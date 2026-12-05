// Port of DSH packages/experimental/text-to-speech-deepseek/src/request.ts.
//
// One HTTP request to the DeepSeek speech synthesis API and the
// classification of its response head.

package texttospeechdeepseek

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf16"

	texttospeech "github.com/zeokeel/zeokeel/packages/experimental/text-to-speech"
)

// SynthesisCall is the text, voice, endpoint, and authentication headers of
// one request.
type SynthesisCall struct {
	Endpoint string
	Headers  map[string]string
	Text     string
	Voice    string
}

// Opened kinds.
const (
	OpenedAudio               = "audio"
	OpenedCredentialsRejected = "credentials-rejected"
	OpenedFailed              = "failed"
)

// Opened is the classified response head; diagnostics carry the status and
// the service's message, never credentials or text. Body is set for `audio`,
// Code for `failed`, Diagnostic for the other two.
type Opened struct {
	Kind       string
	Body       io.ReadCloser
	Code       texttospeech.SynthesisFailureCode
	Diagnostic string
}

// statusFailures are the failure classes of the documented error statuses;
// any other status is `service-error`.
var statusFailures = map[int]texttospeech.SynthesisFailureCode{
	400: texttospeech.FailureTextRejected, 402: texttospeech.FailureQuotaExceeded, 404: texttospeech.FailureServiceUnavailable,
	408: texttospeech.FailureTimeout, 413: texttospeech.FailureTextRejected, 429: texttospeech.FailureRateLimited,
	503: texttospeech.FailureRateLimited, 504: texttospeech.FailureTimeout,
}

// errorBodyLimit is the most bytes of an error body that are read; a larger
// body is reported by its status alone.
const errorBodyLimit = 16 * 1024

// messageLimit is the longest service message kept in a diagnostic.
const messageLimit = 200

// FetchError is the transport failure of a request (Node's `fetch failed`
// TypeError), carrying the underlying cause.
type FetchError struct{ Cause error }

func (e *FetchError) Error() string { return "fetch failed" }

// Unwrap exposes the cause.
func (e *FetchError) Unwrap() error { return e.Cause }

// client refuses redirects (DSH `redirect: 'error'`).
var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
	return errors.New("unexpected redirect")
}}

// requestBody is the JSON body in DSH's member order.
type requestBody struct {
	Text           string `json:"text"`
	VoiceID        string `json:"voice_id"`
	Format         string `json:"format"`
	FilterMarkdown bool   `json:"filter_markdown"`
}

// OpenSynthesis sends the request and classifies the response head. Raw PCM
// is requested, and Markdown filtering is off because the caller sends text
// that is already plain. Transport failures and cancellation fail; the
// caller classifies them. ctx also ends the audio body returned for a
// success.
func OpenSynthesis(ctx context.Context, call SynthesisCall) (Opened, error) {
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(requestBody{Text: call.Text, VoiceID: call.Voice, Format: "pcm", FilterMarkdown: false}); err != nil {
		return Opened{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, call.Endpoint, bytes.NewReader(bytes.TrimSuffix(body.Bytes(), []byte("\n"))))
	if err != nil {
		return Opened{}, &FetchError{Cause: err}
	}
	for name, value := range call.Headers {
		request.Header.Set(name, value)
	}
	request.Header.Set("content-type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return Opened{}, context.Cause(ctx)
		}
		var urlError *url.Error
		if errors.As(err, &urlError) {
			err = urlError.Err
		}
		return Opened{}, &FetchError{Cause: err}
	}
	if response.StatusCode == http.StatusUnauthorized {
		// The status already decided the outcome.
		_ = response.Body.Close()
		return Opened{Kind: OpenedCredentialsRejected, Diagnostic: "HTTP 401"}, nil
	}
	// A JSON body under status 200 is an error report, not audio.
	described := strings.HasPrefix(response.Header.Get("content-type"), "application/json")
	if response.StatusCode == http.StatusOK && !described {
		return Opened{Kind: OpenedAudio, Body: response.Body}, nil
	}
	detail, ok := serviceMessage(response)
	code, known := statusFailures[response.StatusCode]
	if !known {
		code = texttospeech.FailureServiceError
	}
	diagnostic := fmt.Sprintf("HTTP %d", response.StatusCode)
	if ok {
		diagnostic += ": " + detail
	}
	return Opened{Kind: OpenedFailed, Code: code, Diagnostic: diagnostic}, nil
}

// serviceMessage reads the service's error message from a bounded body; a
// gateway page or an oversized body yields none.
func serviceMessage(response *http.Response) (string, bool) {
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, errorBodyLimit+1))
	if err != nil || len(data) > errorBodyLimit {
		return "", false
	}
	var parsed struct {
		Error *struct {
			Message *string `json:"message"`
		} `json:"error"`
	}
	// The content of a body that is not the service's JSON stays out of
	// diagnostics.
	if json.Unmarshal(data, &parsed) != nil || parsed.Error == nil || parsed.Error.Message == nil {
		return "", false
	}
	return sliceUTF16(*parsed.Error.Message, messageLimit), true
}

// sliceUTF16 is JavaScript `text.slice(0, limit)` in UTF-16 code units.
func sliceUTF16(text string, limit int) string {
	units := utf16.Encode([]rune(text))
	if len(units) <= limit {
		return text
	}
	return string(utf16.Decode(units[:limit]))
}

// DescribeTransport names a transport failure with its underlying cause,
// which fetch wraps as `fetch failed`.
func DescribeTransport(err error) string {
	if err == nil {
		return "undefined"
	}
	if cause := errors.Unwrap(err); cause != nil {
		var fetch *FetchError
		if errors.As(err, &fetch) && fetch == err {
			return fmt.Sprintf("%s (%s)", err.Error(), cause.Error())
		}
	}
	return err.Error()
}
