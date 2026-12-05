// Port of DSH packages/experimental/speech-to-text-sensevoice/tests/download-error.spec.ts:
// download diagnostics distinguish actionable causes without publishing raw
// network errors.

package speechtotextsensevoice

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/url"
	"syscall"
	"testing"

	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

func TestClassifiesNestedCodes(t *testing.T) {
	for _, row := range []struct{ code, reason string }{
		{"ENOTFOUND", "dns"}, {"EAI_AGAIN", "dns"}, {"ETIMEDOUT", "timeout"}, {"UND_ERR_CONNECT_TIMEOUT", "timeout"},
		{"CERT_HAS_EXPIRED", "certificate"}, {"SELF_SIGNED_CERT_IN_CHAIN", "certificate"},
		{"ENOSPC", "storage"}, {"EACCES", "storage"}, {"ECONNREFUSED", "network"}, {"UND_ERR_SOCKET", "network"},
	} {
		cause := &CodedError{Code: row.code, Message: "private details"}
		failure := &url.Error{Op: "Get", URL: "https://example.invalid", Err: errors.Join(errors.New("unknown"), cause)}
		if got := ClassifyDownloadFailure(failure); got != (FailureKind{Reason: row.reason, Code: row.code}) {
			t.Fatalf("%s: got %+v", row.code, got)
		}
	}
}

func TestRecognizesDeadlinesAndPreservesGenericClassificationsWhenACauseIsUnavailable(t *testing.T) {
	expect := func(err error, want FailureKind) {
		t.Helper()
		if got := ClassifyDownloadFailure(err); got != want {
			t.Fatalf("%v: got %+v, want %+v", err, got, want)
		}
	}
	expect(timeout.NewTimeoutReason("SPEECH_PREPARE_TIMEOUT", 1000), FailureKind{Reason: "timeout"})
	expect(context.DeadlineExceeded, FailureKind{Reason: "timeout"})
	expect(&url.Error{Op: "Get", URL: "https://example.invalid", Err: errors.New("fetch failed")}, FailureKind{Reason: "network"})
	expect(&CodedError{Code: "PRIVATE_DATA", Message: "unknown"}, FailureKind{Reason: "unknown"})
	expect(errors.New("unknown rejection"), FailureKind{Reason: "unknown"})
	cyclic := &cyclicError{}
	cyclic.cause = cyclic
	expect(cyclic, FailureKind{Reason: "unknown"})
}

type cyclicError struct{ cause error }

func (e *cyclicError) Error() string { return "unknown" }
func (e *cyclicError) Unwrap() error { return e.cause }

// Go-only: the transport's own failures map onto the same Node codes.
func TestClassifiesGoTransportFailuresByTheirNodeCodes(t *testing.T) {
	for _, row := range []struct {
		err  error
		want FailureKind
	}{
		{&net.DNSError{Err: "no such host", Name: "example.invalid", IsNotFound: true}, FailureKind{"dns", "ENOTFOUND"}},
		{&net.DNSError{Err: "server misbehaving", Name: "example.invalid", IsTemporary: true}, FailureKind{"dns", "EAI_AGAIN"}},
		{&net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, FailureKind{"network", "ECONNREFUSED"}},
		{&net.OpError{Op: "read", Err: syscall.ECONNRESET}, FailureKind{"network", "ECONNRESET"}},
		{x509.CertificateInvalidError{Reason: x509.Expired}, FailureKind{"certificate", "CERT_HAS_EXPIRED"}},
		{x509.UnknownAuthorityError{}, FailureKind{"certificate", "UNABLE_TO_GET_ISSUER_CERT_LOCALLY"}},
		{x509.HostnameError{Host: "example.invalid", Certificate: &x509.Certificate{}}, FailureKind{"certificate", "ERR_TLS_CERT_ALTNAME_INVALID"}},
		{syscall.ENOSPC, FailureKind{"storage", "ENOSPC"}},
	} {
		if got := ClassifyDownloadFailure(&url.Error{Op: "Get", URL: "https://example.invalid", Err: row.err}); got != row.want {
			t.Fatalf("%v: got %+v, want %+v", row.err, got, row.want)
		}
	}
}

func TestDownloadErrorMessagesCarryOnlySafeDiagnostics(t *testing.T) {
	status := 503
	err := NewSpeechDownloadError(downloadFailure("model.bin", "https://example.invalid", "http", "", &status), errors.New("private"))
	if err.Error() != "Unable to prepare model.bin from https://example.invalid: http (HTTP 503)" {
		t.Fatalf("message %q", err.Error())
	}
}
