// Port of DSH packages/experimental/speech-to-text-sensevoice/src/download-error.ts.
//
// Download failures retain their cause locally and expose only safe,
// structured diagnostics to clients.

package speechtotextsensevoice

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"reflect"
	"regexp"
	"syscall"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// FailureKind is the reason and recognized diagnostic code of a download
// failure.
type FailureKind struct {
	Reason string
	Code   string
}

var codes = []struct {
	reason  string
	pattern *regexp.Regexp
}{
	{"dns", regexp.MustCompile(`^(ENOTFOUND|EAI_AGAIN)$`)},
	{"timeout", regexp.MustCompile(`^(ETIMEDOUT|ERR_SOCKET_CONNECTION_TIMEOUT|UND_ERR_(CONNECT|HEADERS|BODY)_TIMEOUT)$`)},
	{"certificate", regexp.MustCompile(`^(CERT_[A-Z_]+|ERR_TLS_CERT_ALTNAME_INVALID|DEPTH_ZERO_SELF_SIGNED_CERT|SELF_SIGNED_CERT_IN_CHAIN|UNABLE_TO_VERIFY_LEAF_SIGNATURE|UNABLE_TO_GET_ISSUER_CERT_LOCALLY)$`)},
	{"storage", regexp.MustCompile(`^(ENOSPC|EDQUOT|EACCES|EPERM|EROFS)$`)},
	{"network", regexp.MustCompile(`^(ECONNREFUSED|ECONNRESET|ENETUNREACH|EHOSTUNREACH|EPIPE|UND_ERR_SOCKET)$`)},
}

// CodedError is an error carrying a Node-style diagnostic `code`, the shape
// DSH classifies; Go failures are mapped to the same codes by errorCode.
type CodedError struct {
	Code    string
	Message string
	Cause   error
}

func (e *CodedError) Error() string { return e.Message }
func (e *CodedError) Unwrap() error { return e.Cause }

// errnoCodes names the errno values whose Node codes the table classifies.
var errnoCodes = []struct {
	errno syscall.Errno
	code  string
}{
	{syscall.ETIMEDOUT, "ETIMEDOUT"}, {syscall.ENOSPC, "ENOSPC"}, {syscall.EDQUOT, "EDQUOT"}, {syscall.EACCES, "EACCES"},
	{syscall.EPERM, "EPERM"}, {syscall.EROFS, "EROFS"}, {syscall.ECONNREFUSED, "ECONNREFUSED"}, {syscall.ECONNRESET, "ECONNRESET"},
	{syscall.ENETUNREACH, "ENETUNREACH"}, {syscall.EHOSTUNREACH, "EHOSTUNREACH"}, {syscall.EPIPE, "EPIPE"},
}

// errorCode is the Node-style code of one error node: an explicit code, an
// errno, a resolver failure, or a certificate verification failure.
func errorCode(err error) string {
	switch e := err.(type) {
	case *CodedError:
		return e.Code
	case syscall.Errno:
		for _, entry := range errnoCodes {
			if e == entry.errno {
				return entry.code
			}
		}
		return platformErrnoCode(e)
	case *net.DNSError:
		if e.IsTemporary || e.IsTimeout {
			return "EAI_AGAIN"
		}
		return "ENOTFOUND"
	case x509.CertificateInvalidError:
		if e.Reason == x509.Expired {
			return "CERT_HAS_EXPIRED"
		}
		return "CERT_INVALID"
	case x509.UnknownAuthorityError:
		return "UNABLE_TO_GET_ISSUER_CERT_LOCALLY"
	case x509.HostnameError:
		return "ERR_TLS_CERT_ALTNAME_INVALID"
	}
	return ""
}

// timedOut reports a deadline: a TimeoutReason, a context deadline, or a
// network timeout (DSH `TimeoutError`).
func timedOut(err error) bool {
	if _, ok := err.(*timeout.TimeoutReason); ok {
		return true
	}
	if err == context.DeadlineExceeded {
		return true
	}
	var netError net.Error
	if e, ok := err.(net.Error); ok {
		netError = e
	}
	_, dns := err.(*net.DNSError)
	return netError != nil && !dns && netError.Timeout()
}

// ClassifyDownloadFailure inspects transport causes, including joined
// connection attempts, without publishing their messages: an actionable
// category and recognized diagnostic code, or a generic failure.
func ClassifyDownloadFailure(failure error) FailureKind {
	pending := []error{failure}
	visited := map[error]bool{}
	reason := "unknown"
	for steps := 0; len(pending) > 0 && steps < 1000; steps++ {
		err := pending[0]
		pending = pending[1:]
		if err == nil {
			continue
		}
		if reflect.TypeOf(err).Comparable() {
			if visited[err] {
				continue
			}
			visited[err] = true
		}
		if timedOut(err) {
			return FailureKind{Reason: "timeout"}
		}
		if code := errorCode(err); code != "" {
			for _, entry := range codes {
				if entry.pattern.MatchString(code) {
					return FailureKind{Reason: entry.reason, Code: code}
				}
			}
		}
		// A failed request or a body cut short is DSH's `fetch failed`.
		if _, ok := err.(*url.Error); ok || err == io.ErrUnexpectedEOF {
			reason = "network"
		}
		switch e := err.(type) {
		case interface{ Unwrap() []error }:
			pending = append(pending, e.Unwrap()...)
		case interface{ Unwrap() error }:
			pending = append(pending, e.Unwrap())
		}
	}
	return FailureKind{Reason: reason}
}

// SpeechDownloadError is a preparation error whose public details exclude raw
// causes, credentials, signed URLs and local paths.
type SpeechDownloadError struct {
	Download speechtotext.SpeechDownloadFailure
	Cause    error
}

// NewSpeechDownloadError builds a download failure retaining its local cause.
func NewSpeechDownloadError(download speechtotext.SpeechDownloadFailure, cause error) *SpeechDownloadError {
	return &SpeechDownloadError{Download: download, Cause: cause}
}

func (e *SpeechDownloadError) Error() string {
	message := fmt.Sprintf("Unable to prepare %s from %s: %s", e.Download.Resource, e.Download.Source, e.Download.Reason)
	if e.Download.Code != "" {
		message += fmt.Sprintf(" (%s)", e.Download.Code)
	}
	if e.Download.Status != nil {
		message += fmt.Sprintf(" (HTTP %d)", *e.Download.Status)
	}
	return message
}

// Unwrap returns the local cause.
func (e *SpeechDownloadError) Unwrap() error { return e.Cause }

func asDownloadError(err error) (*SpeechDownloadError, bool) {
	var download *SpeechDownloadError
	ok := errors.As(err, &download)
	return download, ok
}
