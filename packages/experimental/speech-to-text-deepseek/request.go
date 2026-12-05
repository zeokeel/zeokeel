// Port of DSH packages/experimental/speech-to-text-deepseek/src/request.ts.
//
// One HTTP request to the DeepSeek speech recognition API and the
// classification of its outcome.

package speechtotextdeepseek

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

// Outcome kinds.
const (
	OutcomeText                = "text"
	OutcomeCredentialsRejected = "credentials-rejected"
	OutcomeRevoked             = "revoked"
	OutcomeFailed              = "failed"
)

// AttemptOutcome is the classified result of one request; diagnostics carry
// the status and the service's message, never credentials or audio.
type AttemptOutcome struct {
	Kind string
	// Text and DurationMs (text); DurationMs is nil when the service did not
	// measure the recording.
	Text       string
	DurationMs *float64
	// Code (failed) and Diagnostic (credentials-rejected, failed).
	Code       speechtotext.SpeechFailureCode
	Diagnostic string
}

// AttemptRequest is one request's endpoint, encoded body, and authentication
// headers.
type AttemptRequest struct {
	Endpoint         string
	Body             []byte
	ContentType      string
	Headers          map[string]string
	TimeoutMs        float64
	MaxResponseBytes int64
}

// statusFailures are the failure classes of the documented error statuses;
// any other status is `service-error`.
var statusFailures = map[int]speechtotext.SpeechFailureCode{
	400: "invalid-audio", 402: "quota-exceeded", 404: "service-unavailable", 408: "timeout", 413: "invalid-audio",
	429: "rate-limited", 503: "rate-limited", 504: "timeout",
}

// messageLimit is the longest service message kept in a diagnostic.
const messageLimit = 200

type responseTooLarge struct{ limit int64 }

func (e responseTooLarge) Error() string { return fmt.Sprintf("response exceeds %d bytes", e.limit) }

// client sends with `redirect: 'error'`.
var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
	return errors.New("unexpected redirect")
}}

// send is fetch; tests replace it to fail without a transport cause.
var send = func(request *http.Request) (*http.Response, error) { return client.Do(request) }

var errTimeout = errors.New("timeout")

// AttemptTranscription sends one request. The caller's cancellation
// propagates as the returned error; a timeout, a withdrawn credential, and a
// transport failure become outcomes. HTTP 401 is classified from the status
// alone, before any body read can fail. revoked, when non-nil, is done when
// the credential's owner withdraws it, as an account sign-out does.
func AttemptTranscription(request AttemptRequest, signal context.Context, revoked context.Context) (AttemptOutcome, error) {
	deadline, stopDeadline := context.WithTimeoutCause(context.Background(), time.Duration(request.TimeoutMs*float64(time.Millisecond)), errTimeout)
	defer stopDeadline()
	combined, cancel := context.WithCancelCause(signal)
	defer cancel(nil)
	stopTimeout := context.AfterFunc(deadline, func() { cancel(errTimeout) })
	defer stopTimeout()
	if revoked != nil {
		stopRevoked := context.AfterFunc(revoked, func() { cancel(context.Cause(revoked)) })
		defer stopRevoked()
	}
	interrupted := func(err error) (AttemptOutcome, error) {
		if signal.Err() != nil {
			return AttemptOutcome{}, context.Cause(signal)
		}
		if revoked != nil && revoked.Err() != nil {
			return AttemptOutcome{Kind: OutcomeRevoked}, nil
		}
		if deadline.Err() != nil {
			return AttemptOutcome{Kind: OutcomeFailed, Code: "timeout",
				Diagnostic: fmt.Sprintf("no response within %s ms", speechtotext.JSNumber(request.TimeoutMs))}, nil
		}
		return AttemptOutcome{Kind: OutcomeFailed, Code: "service-unavailable", Diagnostic: "request failed: " + DescribeTransport(err)}, nil
	}
	httpRequest, err := http.NewRequestWithContext(combined, http.MethodPost, request.Endpoint, bytes.NewReader(request.Body))
	if err != nil {
		return interrupted(err)
	}
	for name, value := range request.Headers {
		httpRequest.Header.Set(name, value)
	}
	httpRequest.Header.Set("content-type", request.ContentType)
	response, err := send(httpRequest)
	if err != nil {
		return interrupted(err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized {
		return AttemptOutcome{Kind: OutcomeCredentialsRejected, Diagnostic: "HTTP 401"}, nil
	}
	text, err := readBounded(response.Body, request.MaxResponseBytes)
	if err != nil {
		var tooLarge responseTooLarge
		if errors.As(err, &tooLarge) {
			return AttemptOutcome{Kind: OutcomeFailed, Code: "service-error", Diagnostic: tooLarge.Error()}, nil
		}
		return interrupted(err)
	}
	return classify(response.StatusCode, text), nil
}

// DescribeTransport names a transport failure with its underlying cause, as
// DSH names fetch's `fetch failed (<cause>)`.
func DescribeTransport(err error) string {
	var urlError *url.Error
	if errors.As(err, &urlError) && urlError.Err != nil {
		return "fetch failed (" + urlError.Err.Error() + ")"
	}
	return err.Error()
}

// readBounded reads the body up to limit bytes; stopping early leaves the
// rest unread and the deferred close cancels it.
func readBounded(body io.Reader, limit int64) (string, error) {
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > limit {
		return "", responseTooLarge{limit}
	}
	return string(data), nil
}

func classify(status int, text string) AttemptOutcome {
	if status == http.StatusOK {
		var recognized struct {
			Text       *string  `json:"text"`
			DurationMs *float64 `json:"duration_ms"`
		}
		// A gateway page or truncated body is no service answer; its content
		// stays out of diagnostics.
		if json.Unmarshal([]byte(text), &recognized) == nil && recognized.Text != nil && isObject(text) {
			return AttemptOutcome{Kind: OutcomeText, Text: *recognized.Text, DurationMs: recognized.DurationMs}
		}
		return AttemptOutcome{Kind: OutcomeFailed, Code: "service-error", Diagnostic: "recognition result is invalid"}
	}
	detail := ""
	var failure struct {
		Error *struct {
			Message *string `json:"message"`
		} `json:"error"`
	}
	if isObject(text) && json.Unmarshal([]byte(text), &failure) == nil && failure.Error != nil && failure.Error.Message != nil {
		detail = ": " + sliceUTF16(*failure.Error.Message, messageLimit)
	}
	code, ok := statusFailures[status]
	if !ok {
		code = "service-error"
	}
	return AttemptOutcome{Kind: OutcomeFailed, Code: code, Diagnostic: fmt.Sprintf("HTTP %d%s", status, detail)}
}

// isObject reports a JSON object body (zod `z.object` rejects arrays and
// primitives).
func isObject(text string) bool {
	var value map[string]any
	return json.Unmarshal([]byte(text), &value) == nil && value != nil
}

// sliceUTF16 is String.prototype.slice(0, limit) in UTF-16 code units.
func sliceUTF16(text string, limit int) string {
	units := 0
	for index, r := range text {
		width := 1
		if r > 0xFFFF {
			width = 2
		}
		if units+width > limit {
			return text[:index]
		}
		units += width
	}
	return text
}
