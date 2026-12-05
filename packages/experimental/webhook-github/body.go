// Port of DSH packages/experimental/webhook-github/src/body.ts.
//
// Bounded raw HTTP body intake for GitHub signature verification.

package webhookgithub

import (
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// HTTP refusal statuses (DSH `WebhookHttpError`'s status union).
const (
	StatusBadRequest         = 400
	StatusUnauthorized       = 401
	StatusMethodNotAllowed   = 405
	StatusRequestTooLarge    = 413
	StatusUnsupportedMedia   = 415
	StatusServiceUnavailable = 503
)

// HTTPError is an HTTP refusal whose message is safe to return without request
// data.
type HTTPError struct {
	Status  int
	Message string
}

// Error implements error.
func (e *HTTPError) Error() string { return e.Message }

func newHTTPError(status int, message string) *HTTPError {
	return &HTTPError{Status: status, Message: message}
}

// contentLength parses a decimal Content-Length or rejects an ambiguous header.
// It returns (length, present, error).
func contentLength(value string) (int64, bool, *HTTPError) {
	if value == "" {
		return 0, false, nil
	}
	if !isDecimalContentLength(value) {
		return 0, true, newHTTPError(400, "invalid Content-Length")
	}
	length, err := strconv.ParseInt(value, 10, 64)
	if err != nil || length < 0 {
		return 0, true, newHTTPError(413, "request body is too large")
	}
	if length > 1<<53-1 {
		return 0, true, newHTTPError(413, "request body is too large")
	}
	return length, true, nil
}

// isDecimalContentLength matches `^(0|[1-9]\d*)$`.
func isDecimalContentLength(value string) bool {
	if value == "" {
		return false
	}
	if value == "0" {
		return true
	}
	if value[0] < '1' || value[0] > '9' {
		return false
	}
	for _, digit := range value {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

// ReadBoundedUTF8Body reads one request body as exact, bounded UTF-8 text.
// declaredLength is the raw Content-Length header ("" when absent). It returns
// DSH's WebhookHttpError for an invalid length, excessive bytes, invalid UTF-8,
// or an aborted stream. On a size refusal the remaining stream is drained so
// the connection is not reset.
func ReadBoundedUTF8Body(body io.Reader, declaredLength string, maxBodyBytes int) (string, *HTTPError) {
	declared, present, lengthErr := contentLength(declaredLength)
	if lengthErr != nil {
		drain(body)
		return "", lengthErr
	}
	if present && declared > int64(maxBodyBytes) {
		drain(body)
		return "", newHTTPError(413, "request body is too large")
	}

	var builder strings.Builder
	buffer := make([]byte, 32*1024)
	for {
		read, err := body.Read(buffer)
		if read > 0 {
			if builder.Len()+read > maxBodyBytes {
				drain(body)
				return "", newHTTPError(413, "request body is too large")
			}
			builder.Write(buffer[:read])
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			// A stream that fails before EOF is DSH's aborted body.
			return "", newHTTPError(400, "request body was aborted")
		}
		if read == 0 {
			// A reader that is neither EOF nor productive would spin forever;
			// treat it as an aborted body (Node's stream would have errored).
			return "", newHTTPError(400, "request body was aborted")
		}
	}
	text := builder.String()
	if !utf8.ValidString(text) {
		// GitHub JSON must be valid UTF-8 (TextDecoder fatal).
		return "", newHTTPError(400, "request body is not valid UTF-8")
	}
	return text, nil
}

// drain consumes the rest of an oversized or malformed body (DSH
// `request.resume()`).
func drain(body io.Reader) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, 1<<20))
}

// maxBodyBytesCeiling is `Number.MAX_SAFE_INTEGER`, the schema's upper bound.
const maxBodyBytesCeiling = 1<<53 - 1

// validateMaxBodyBytes is the schema's `positive safe integer` check.
func validateMaxBodyBytes(value float64) bool {
	return value >= 1 && value <= maxBodyBytesCeiling && math.Trunc(value) == value
}
